package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"time"

	"github.com/uptrace/bun"
	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/authz"
	"github.com/zzir/agents-go/cmd/agents-server/internal/management"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

const managementKey = "workbench_management"

type managementRoute struct{}
type decisionActor struct{}
type managementCredential struct{}

// ErrCredentialOrder prevents dropping an ephemeral key while another call is pending.
var ErrCredentialOrder = errors.New("resolve other pending calls first. Request changes needing separate credentials in separate turns")

// WithManagementCredential carries a one-time owner input outside model and pause state.
func WithManagementCredential(ctx context.Context, value string) context.Context {
	return context.WithValue(ctx, managementCredential{}, value)
}

// WithDecisionActor binds the current authenticated credential to a decision.
func WithDecisionActor(ctx context.Context, user protocol.UserInfo) context.Context {
	return context.WithValue(ctx, decisionActor{}, user)
}

func (r *Runner) managementServices() management.Services {
	return management.Services{DB: r.db,
		Sync: func(ctx context.Context, resource, id string) error {
			if resource != "sandboxes" {
				return nil
			}
			var rows []store.WorkspaceGen
			if err := r.db.NewSelect().Model((*store.Workspace)(nil)).Column("id", "runtime_gen").Where("sandbox_id=?", id).Scan(ctx, &rows); err != nil {
				return err
			}
			for _, row := range rows {
				r.Deps.SandboxManager.RetireWorkspace(row.ID, row.RuntimeGen)
				if r.CloseTerminals != nil {
					r.CloseTerminals(row.ID, row.RuntimeGen)
				}
			}
			return nil
		},
		MCPLive: func(id string) bool { return r.Deps.McpManager.IsConnected(id) || r.Deps.McpManager.IsConnecting(id) },
		ValidateAgent: func(ctx context.Context, tx bun.Tx, ac *store.AgentConfig) error {
			if _, err := DecodeAgentSpec(ac); err != nil {
				return err
			}
			return ValidateAgentToolNames(ctx, store.NewMcpServerStore(tx), ac.Tools)
		},
	}
}

func (r *Runner) prepareManagement(ctx context.Context, sid, owner, agent, run string, direct bool, raw json.RawMessage) (context.Context, *management.Run, error) {
	if !direct && len(raw) == 0 {
		if store.Protected(ctx, r.db, sid) {
			return ctx, nil, store.ErrPrivateContext
		}
		return ctx, nil, nil
	}
	cfg, err := r.Deps.AgentConfigs.Get(ctx, agent)
	if err != nil {
		return ctx, nil, err
	}
	m := &management.Run{RunID: run, Reviews: map[string]*management.Review{}}
	if len(raw) > 0 {
		if json.Unmarshal(raw, m) != nil || m.Binding == nil || m.RunID != run || m.Reviews == nil {
			return ctx, nil, store.ErrPrivateContext
		}
	}
	proof, err := store.BindManagement(ctx, r.db, sid, owner, cfg, direct, m.Binding)
	if err != nil || proof == nil {
		return ctx, nil, err
	}
	m.Binding = proof
	return context.WithValue(ctx, managementRoute{}, proof), m, nil
}

func (r *Runner) attachManagement(ctx context.Context, b *BuildResult, m *management.Run) error {
	if m == nil {
		return nil
	}
	if !reflect.DeepEqual(&m.Binding.Grants, b.Config.Behavior.Management) {
		return store.ErrPrivateContext
	}
	if _, err := m.Binding.Verify(ctx, r.db); err != nil {
		return err
	}
	b.management = m
	b.TraceIncludeSensitive = false
	b.LogSensitive = false
	b.Agent.Handoffs = nil
	mark := len(b.Agent.Tools)
	for _, tool := range m.Tools(r.managementServices()) {
		if tool.ReadOnly && (b.Config.Approval.Mode == store.ApprovalModeAlways || slices.Contains(b.Config.Approval.ApproveTools, tool.Name)) {
			tool = askBeforeCall(tool)
		}
		b.Agent.Tools = append(b.Agent.Tools, tool)
	}
	bucketToolsSince(b.Agent, mark, store.ToolSourceManagement, &b.Profile)
	return nil
}

func (r *Runner) managementDecision(ctx context.Context, p *store.PendingApproval, d approvalDecision, m *management.Run) (*store.ManagementOperation, error) {
	call := d.im.Call
	if !management.Writer(call.ToolName) {
		if call.ManagementPreview != nil || m != nil && m.Reviews[call.ToolCallID] != nil {
			return nil, store.ErrManagementAccess
		}
		return nil, nil
	}
	u, _ := ctx.Value(decisionActor{}).(protocol.UserInfo)
	if m == nil || m.Binding == nil || u.ID != m.Binding.Owner || !authz.CanDecide(u.Credential) || d.batch || d.im.Click != nil || d.scope != "" && d.scope != ApprovalOnce {
		return nil, store.ErrManagementAccess
	}
	rev := m.Reviews[call.ToolCallID]
	if !rev.Valid(m.Binding) || rev.Args != call.Arguments || rev.Tool != call.ToolName || rev.ApprovalID != call.ApprovalID || !reflect.DeepEqual(call.ManagementPreview, &rev.Preview) {
		return nil, store.ErrManagementAccess
	}
	if d.im.Approve && rev.Preview.Credential != "" {
		if len(p.ParsedToolCalls()) != 1 {
			return nil, ErrCredentialOrder
		}
		secret, _ := ctx.Value(managementCredential{}).(string)
		if secret == "" || len(secret) > 8192 || secret == "********" {
			return nil, store.ErrManagementAccess
		}
		rev.Credential = secret
	}
	if ttl := r.Deps.SettingReader.Int(ctx, settings.KeyApprovalTTLMinutes); ttl > 0 {
		rev.LimitDeadline(p.CreatedAt, time.Duration(ttl)*time.Minute)
	}
	if !rev.Deadline.IsZero() && !time.Now().Before(rev.Deadline) {
		r.abandonApproval(ctx, p, "expired")
		return nil, store.ErrNotFound
	}
	return rev.Operation(m.Binding, p.RunID, call.ToolCallID, d.im.Approve), nil
}

func (b *BuildResult) saveManagement(state *agents.RunState, items []*agents.ToolApprovalItem, approvalID string, created *time.Time, ttl time.Duration) error {
	if b.management == nil {
		return nil
	}
	seen := map[string]bool{}
	for _, item := range items {
		if seen[item.CallID] {
			return store.ErrManagementAccess
		}
		seen[item.CallID] = true
		if !management.Writer(item.ToolName) {
			continue
		}
		rev := b.management.Reviews[item.CallID]
		if rev == nil || rev.Args != item.Arguments || rev.Tool != item.ToolName || item.Agent != b.Agent {
			return store.ErrManagementAccess
		}
		rev.ApprovalID = approvalID
		rev.LimitDeadline(*created, ttl)
		if rev.PausedAt.Before(*created) {
			*created = rev.PausedAt
		}
	}
	raw, err := json.Marshal(b.management)
	if err != nil {
		return err
	}
	state.Extra[managementKey] = raw
	return nil
}

var errRetired = errors.New("workflow authoring was retired. Enable management permissions and submit a new request")

// discardPause also closes a previously approved sibling still awaiting execution.
func (r *Runner) discardPause(ctx context.Context, p *store.PendingApproval, status string) error {
	var header struct {
		Extra map[string]json.RawMessage `json:"extra"`
	}
	var m management.Run
	var ops []*store.ManagementOperation
	if json.Unmarshal([]byte(p.State), &header) == nil && json.Unmarshal(header.Extra[managementKey], &m) == nil && m.Binding != nil && m.RunID == p.RunID {
		for call, rev := range m.Reviews {
			if rev != nil && rev.ApprovalID != "" {
				ops = append(ops, rev.Operation(m.Binding, p.RunID, call, false))
			}
		}
	}
	return r.Deps.PendingApprovals.Discard(ctx, p, status, ops)
}

// RecoverManagement closes obsolete pauses and reconciles interrupted writes.
func (r *Runner) RecoverManagement(ctx context.Context) error {
	if err := r.managementServices().Recover(ctx); err != nil {
		return err
	}
	pauses, err := r.Deps.PendingApprovals.ListOlderThan(ctx, time.Now().Add(time.Hour))
	if err != nil {
		return err
	}
	for i := range pauses {
		if store.RetiredCall(&pauses[i]) {
			r.abandonApproval(ctx, &pauses[i], errRetired.Error())
		}
	}
	return nil
}
