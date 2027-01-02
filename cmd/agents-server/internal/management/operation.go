// Package management implements reviewed configuration operations. Both preview and
// commit use the regular stores, on the same transaction as the authorization checks.
package management

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"

	"github.com/zzir/agents-go/cmd/agents-server/internal/authz"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// ErrInvalid and ErrStale deliberately omit private dependency information.
var (
	ErrInvalid = errors.New("invalid or unavailable configuration. Check fields, IDs, private ownership and dependencies")
	ErrStale   = errors.New("the reviewed configuration or permission changed. Request a new proposal")
	errDryRun  = errors.New("preview complete")
)

// Input describes a resource-specific proposal schema.
type Input[T any] struct {
	Operation authz.Action `json:"operation"`
	ID        string       `json:"id,omitempty"`
	Config    *T           `json:"config,omitempty"`
	Changes   *T           `json:"changes,omitempty"`
}

type command struct {
	Operation authz.Action    `json:"operation"`
	ID        string          `json:"id,omitempty"`
	Config    json.RawMessage `json:"config,omitempty"`
	Changes   json.RawMessage `json:"changes,omitempty"`
}

// Review freezes the normalized change and dependencies at the pause.
type Review struct {
	Credential                                   string `json:"-"`
	Preview                                      store.ManagementPreview
	Digest, Args, Dependencies, Tool, ApprovalID string
	PausedAt, Deadline                           time.Time
}

// LimitDeadline retains the first pause and the strictest observed expiry across siblings.
func (r *Review) LimitDeadline(created time.Time, ttl time.Duration) {
	if r.PausedAt.IsZero() || created.Before(r.PausedAt) {
		r.PausedAt = created
	}
	if end := r.PausedAt.Add(ttl); ttl > 0 && (r.Deadline.IsZero() || end.Before(r.Deadline)) {
		r.Deadline = end
	}
}

// Services holds local validation and post-commit services.
type Services struct {
	DB            *bun.DB
	MCPLive       func(string) bool
	ValidateAgent func(context.Context, bun.Tx, *store.AgentConfig) error
	Sync          func(context.Context, string, string) error
}

type change struct {
	credential   string
	ctx          context.Context
	tx           bun.Tx
	services     Services
	actor        authz.Actor
	binding      *store.ManagementBinding
	op           authz.Action
	id           string
	fields       json.RawMessage
	preview      store.ManagementPreview
	dependencies []any
	revision     string
	sync         bool
}

func (c *change) pin(v any)       { c.dependencies = append(c.dependencies, v) }
func (c *change) effect(s string) { c.preview.Effects = append(c.preview.Effects, s) }
func (c *change) show(before, after any) {
	if c.op != authz.Create {
		c.preview.Before, _ = json.Marshal(before)
	}
	if c.op != authz.Delete {
		c.preview.After, _ = json.Marshal(after)
	}
}

func digest(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// Reject duplicate keys before decoding a patch into existing fields.
func uniqueFields(d *json.Decoder, depth int) bool {
	token, err := d.Token()
	if err != nil || depth > 64 {
		return false
	}
	switch token {
	case json.Delim('{'):
		seen := map[string]bool{}
		for d.More() {
			key, err := d.Token()
			name, ok := key.(string)
			name = strings.ToLower(name)
			if err != nil || !ok || seen[name] || !uniqueFields(d, depth+1) {
				return false
			}
			seen[name] = true
		}
	case json.Delim('['):
		for d.More() {
			if !uniqueFields(d, depth+1) {
				return false
			}
		}
	default:
		return true
	}
	_, err = d.Token()
	return err == nil
}

func decode(data []byte, out any) error {
	if len(data) > 512<<10 || !json.Valid(data) || !bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) {
		return ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil || d.Decode(new(any)) != io.EOF {
		return ErrInvalid
	}
	return nil
}

func parse(raw string) (command, json.RawMessage, error) {
	var in command
	if len(raw) > 512<<10 || !uniqueFields(json.NewDecoder(strings.NewReader(raw)), 0) {
		return in, nil, ErrInvalid
	}
	if err := decode([]byte(raw), &in); err != nil {
		return in, nil, err
	}
	var fields json.RawMessage
	switch {
	case in.Operation == authz.Create && in.ID == "" && in.Changes == nil:
		fields = in.Config
	case in.Operation == authz.Update && in.ID != "" && in.Config == nil:
		fields = in.Changes
	case in.Operation == authz.Delete && in.ID != "" && in.Config == nil && in.Changes == nil:
		return in, nil, nil
	default:
		return in, nil, ErrInvalid
	}
	var kv map[string]json.RawMessage
	if decode(fields, &kv) != nil || len(kv) == 0 {
		return in, nil, ErrInvalid
	}
	for k, v := range kv {
		if k != strings.ToLower(k) || string(v) == "null" {
			return in, nil, ErrInvalid
		}
	}
	return in, fields, nil
}

func (s Services) evaluate(ctx context.Context, tx bun.Tx, b *store.ManagementBinding, resource, tool, args, id, credential string) (*Review, *change, error) {
	if resource == "" || writers[tool] != resource {
		return nil, nil, ErrInvalid
	}
	actor, err := b.Verify(ctx, tx)
	if err != nil {
		return nil, nil, err
	}
	in, fields, err := parse(args)
	if err != nil || !b.Grants.Allows(resource, in.Operation) || !actor.MayGrant(resource, in.Operation) {
		return nil, nil, ErrInvalid
	}
	if in.Operation != authz.Create && !store.AccessStillValid(ctx, tx, actor, resource, in.Operation, in.ID) {
		return nil, nil, ErrInvalid
	}
	c := &change{ctx: ctx, credential: credential, tx: tx, services: s, actor: actor, binding: b, op: in.Operation, id: in.ID, fields: fields,
		preview: store.ManagementPreview{ID: id, Resource: resource, Action: string(in.Operation), Target: in.ID, Scope: "private"}}
	if authz.Site(resource) {
		c.preview.Scope = "site"
	}
	if in.Operation == authz.Create {
		c.id = id
	}
	switch resource {
	case "sandboxes":
		err = c.sandbox()
	case "im_definitions":
		err = c.definition()
	case "im_connections":
		err = c.connection()
	case "guardrails":
		err = c.guardrail()
	case "memory":
		err = c.file()
	case "agents":
		err = c.agent()
	case "skills":
		err = c.skill()
	case "mcp":
		err = c.mcp()
	case "providers":
		err = c.provider()
	case "workflows":
		err = c.workflow()
	default:
		err = ErrInvalid
	}
	if err != nil {
		return nil, nil, ErrInvalid
	}
	deps := digest(c.dependencies)
	review := &Review{Preview: c.preview, Tool: tool, Dependencies: deps, Args: args}
	review.Digest = review.checksum(b)
	if review.Digest == "" || deps == "" {
		return nil, nil, ErrInvalid
	}
	return review, c, nil
}

// Preview exercises all constraints and rolls the transaction back, including cascades.
func (s Services) Preview(ctx context.Context, b *store.ManagementBinding, resource, tool, args string) (*Review, error) {
	var review *Review
	err := s.DB.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var err error
		review, _, err = s.evaluate(ctx, tx, b, resource, tool, args, store.NewID(), "unsaved preview")
		if err != nil {
			return err
		}
		return errDryRun
	})
	if !errors.Is(err, errDryRun) {
		return nil, ErrInvalid
	}
	return review, nil
}

func (r *Review) checksum(b *store.ManagementBinding) string {
	return digest([]any{b, r.Tool, r.Args, r.Preview, r.Dependencies})
}

// Valid checks the exact frozen proposal before a claim or a replay.
func (r *Review) Valid(b *store.ManagementBinding) bool {
	return r != nil && r.Digest != "" && r.ApprovalID != "" && r.Preview.Resource != "" && writers[r.Tool] == r.Preview.Resource && r.Digest == r.checksum(b)
}

// Operation binds a review to one exact decision.
func (r *Review) Operation(b *store.ManagementBinding, run, call string, approved bool) *store.ManagementOperation {
	status := "rejected"
	if approved {
		status = "approved"
	}
	return &store.ManagementOperation{ID: r.Preview.ID, Owner: b.Owner, SessionID: b.SessionID, Gen: b.Gen, Agent: b.Agent, RunID: run, CallID: call, ApprovalID: r.ApprovalID, Resource: r.Preview.Resource, Action: r.Preview.Action, Target: r.Preview.Target, Digest: r.Digest, Status: status}
}

// Receipt is the only result returned to the model after a write.
type Receipt struct {
	ID      string `json:"id"`
	Outcome string `json:"outcome"`
}

// Commit verifies the claimed decision and reruns the exact operation under lock.
// PostgreSQL also needs phantom protection for dependency sets without foreign keys.
func (s Services) Commit(ctx context.Context, b *store.ManagementBinding, run, call string, r *Review) (Receipt, error) {
	if !r.Valid(b) || run == "" || call == "" {
		return Receipt{}, ErrStale
	}
	op := store.ManagementOperation{ID: r.Preview.ID}
	matched := false
	err := s.DB.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := op.Lock(ctx, tx); err != nil {
			return err
		}
		want := r.Operation(b, run, call, true)
		if op.Owner != want.Owner || op.Agent != want.Agent || op.RunID != run || op.SessionID != want.SessionID || op.Gen != want.Gen || op.Digest != want.Digest || op.ApprovalID != want.ApprovalID || op.CallID != call || op.Resource != want.Resource || op.Action != want.Action || op.Status != "committed" && op.Target != want.Target {
			return ErrInvalid
		}
		if op.Status == "committed" {
			actor, err := b.Verify(ctx, tx)
			if err != nil {
				return err
			}
			action := authz.Action(op.Action)
			if action != authz.Delete && !store.AccessStillValid(ctx, tx, actor, op.Resource, action, op.Target) {
				return ErrInvalid
			}
			return nil
		}
		matched = true
		if tx.Dialect().Name() == dialect.PG {
			if _, err := tx.ExecContext(ctx, "LOCK TABLE users, settings, providers, agent_configs, skills, mcp_servers, guardrails, workflows, triggers, im_definitions, im_accounts, im_schedules, memories, sandboxes, workspaces, session_orders IN SHARE ROW EXCLUSIVE MODE"); err != nil {
				return err
			}
		}
		now, c, err := s.evaluate(ctx, tx, b, op.Resource, r.Tool, r.Args, op.ID, r.Credential)
		if err != nil || now.Digest != op.Digest || (!r.Deadline.IsZero() && !time.Now().Before(r.Deadline)) {
			return ErrStale
		}
		op.Status = "committed"
		op.Target = c.id
		op.Revision = c.revision
		if c.sync {
			op.Sync = "pending"
		}
		if _, err := tx.NewUpdate().Model(&op).Column("status", "target", "revision", "sync").WherePK().Exec(ctx); err != nil {
			return err
		}
		return op.Audit(ctx, tx)
	})
	if err != nil {
		if matched {
			_ = store.Invalidate(context.WithoutCancel(ctx), s.DB, op.ID, "conflict")
		}
		return Receipt{}, ErrStale
	}
	outcome := "saved"
	if op.Action == "delete" {
		outcome = "deleted"
	}
	if op.Sync == "pending" && s.reconcile(context.WithoutCancel(ctx), op) != nil {
		outcome = "saved, runtime sync pending. Do not repeat the change"
	}
	return Receipt{op.Target, outcome}, nil
}

func (s Services) reconcile(ctx context.Context, op store.ManagementOperation) error {
	if s.Sync == nil {
		return ErrInvalid
	}
	if err := s.Sync(ctx, op.Resource, op.Target); err != nil {
		return err
	}
	_, err := s.DB.NewUpdate().Model(&op).Set("sync=?", "done").WherePK().Where("sync=?", "pending").Exec(ctx)
	return err
}

// Recover runs after the previous executor has stopped.
func (s Services) Recover(ctx context.Context) error {
	if err := store.Invalidate(ctx, s.DB, "", "invalidated"); err != nil {
		return err
	}
	var rows []store.ManagementOperation
	if err := s.DB.NewSelect().Model(&rows).Where("sync=? AND status=?", "pending", "committed").Scan(ctx); err != nil {
		return err
	}
	for _, op := range rows {
		_ = s.reconcile(ctx, op)
	}
	return nil
}

func writable(g *authz.Grants, resource string) []string {
	var actions []string
	for _, op := range g.For(resource) {
		if slices.Contains([]authz.Action{authz.Create, authz.Update, authz.Delete}, op) {
			actions = append(actions, string(op))
		}
	}
	return actions
}
