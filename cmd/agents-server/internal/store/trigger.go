package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/driver/pgdriver"
)

// The two ways a trigger fires: on a schedule, or on a signed HTTP call.
const (
	TriggerKindCron    = "cron"
	TriggerKindWebhook = "webhook"
)

// The two things a trigger starts: a workflow execution (a background task
// reporting to the session) or an agent turn (the brief as an ordinary message).
const (
	TriggerTargetWorkflow = "workflow"
	TriggerTargetAgent    = "agent"
)

// Trigger starts work without a conversation asking: a cron schedule or a
// webhook, firing a workflow or an agent turn into the session it names with
// its brief (invariant 30).
type Trigger struct {
	EditVersion int64  `bun:"edit_version,notnull,default:1" json:"-"`
	Revision    string `bun:"-" json:"revision"`

	bun.BaseModel `bun:"table:triggers,alias:trg"`

	ID string `bun:"id,pk,type:uuid" json:"id"`
	// Target says what a fire starts; WorkflowID or AgentConfigID names it, the
	// other stays empty.
	Target        string `bun:"target,notnull"           json:"target"`
	WorkflowID    string `bun:"workflow_id,nullzero,type:uuid" json:"workflow_id,omitempty"`
	AgentConfigID string `bun:"agent_config_id,nullzero,type:uuid" json:"agent_config_id,omitempty"`
	// SessionID is the conversation the work reports to, or for an agent turn
	// happens in.
	SessionID string `bun:"session_id,notnull,type:uuid" json:"session_id"`
	Kind      string `bun:"kind,notnull"       json:"kind"`
	// Brief leads every execution or turn this trigger starts; a webhook's
	// payload is appended.
	Brief string `bun:"brief,notnull" json:"brief"`
	// Schedule is the cron expression (five fields, @hourly, @every 10m),
	// optionally prefixed CRON_TZ=<IANA zone>; cron kind only.
	Schedule string `bun:"schedule,nullzero" json:"schedule,omitempty"`
	// Secret signs a webhook's calls (HMAC-SHA256); the API shows it once, at
	// creation or rotation.
	Secret  string `bun:"secret,nullzero" json:"-"`
	Enabled bool   `bun:"enabled,notnull" json:"enabled"`

	// What the last fire did: the task or run it started, or why it started nothing.
	LastFiredAt   time.Time `bun:"last_fired_at,nullzero"   json:"last_fired_at,omitzero"`
	LastStartedID string    `bun:"last_started_id,nullzero,type:uuid" json:"last_started_id,omitempty"`
	LastError     string    `bun:"last_error,nullzero"      json:"last_error,omitempty"`

	CreatedAt time.Time `bun:"created_at,notnull" json:"created_at"`
	UpdatedAt time.Time `bun:"updated_at,notnull" json:"updated_at"`
}

// BeforeAppendModel stamps the id and timestamps; bun invokes it on insert and update.
func (m *Trigger) BeforeAppendModel(_ context.Context, q bun.Query) error {
	if err := stampOnAppend(q, &m.ID, &m.CreatedAt, &m.UpdatedAt); err != nil {
		return err
	}
	if _, ok := q.(*bun.InsertQuery); ok {
		m.EditVersion = 1
	}
	return m.AfterScanRow(context.Background())
}

// NewTriggerSecret returns a fresh webhook signing secret (256 bits, hex).
func NewTriggerSecret() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// NormalizeTrigger trims and checks the shape of a trigger; the schedule's
// syntax and the references are checked elsewhere. An empty target is read off
// the id given.
func NormalizeTrigger(t *Trigger) error {
	t.Kind = strings.TrimSpace(t.Kind)
	t.Brief = strings.TrimSpace(t.Brief)
	t.Schedule = strings.TrimSpace(t.Schedule)
	t.Target = strings.TrimSpace(t.Target)
	t.WorkflowID = strings.TrimSpace(t.WorkflowID)
	t.AgentConfigID = strings.TrimSpace(t.AgentConfigID)
	t.SessionID = strings.TrimSpace(t.SessionID)
	if t.Target == "" {
		switch {
		case t.WorkflowID != "":
			t.Target = TriggerTargetWorkflow
		case t.AgentConfigID != "":
			t.Target = TriggerTargetAgent
		}
	}
	switch t.Target {
	case TriggerTargetWorkflow:
		if t.WorkflowID == "" {
			return fmt.Errorf("workflow_id is required for a workflow target")
		}
		t.AgentConfigID = ""
	case TriggerTargetAgent:
		if t.AgentConfigID == "" {
			return fmt.Errorf("agent_config_id is required for an agent target")
		}
		t.WorkflowID = ""
	default:
		return fmt.Errorf("target must be %q or %q", TriggerTargetWorkflow, TriggerTargetAgent)
	}
	if t.SessionID == "" {
		return fmt.Errorf("session_id is required: the session the work reports to")
	}
	switch t.Kind {
	case TriggerKindCron:
		if t.Schedule == "" {
			return fmt.Errorf("schedule is required for a cron trigger")
		}
	case TriggerKindWebhook:
		t.Schedule = ""
	default:
		return fmt.Errorf("kind must be %q or %q", TriggerKindCron, TriggerKindWebhook)
	}
	return nil
}

// TriggerStore persists triggers.
type TriggerStore struct {
	*CrudStore[Trigger]
}

// NewTriggerStore returns a TriggerStore backed by db.
func NewTriggerStore(db *bun.DB) *TriggerStore {
	return &TriggerStore{NewCrudStore[Trigger](db, "trigger").withSecrets(sealTrigger, openTrigger)}
}

// A session deletion reviews every attached trigger, including an empty set.
// Target deletion already owns the agent or workflow, so never wait for the
// opposite lock order of a concurrent session or trigger edit.
func advanceTriggerSession(ctx context.Context, tx bun.Tx, id string, required, cascade bool) error {
	var sess Session
	strength := "UPDATE"
	if cascade {
		strength = "UPDATE NOWAIT"
	}
	if err := readLocked(ctx, tx, &sess, strength, "id=?", id); err != nil {
		if e, ok := errors.AsType[pgdriver.Error](err); ok && e.Field('C') == "55P03" {
			return ErrRevisionConflict
		}
		if errors.Is(err, ErrNotFound) {
			if required {
				return ErrTriggerRef
			}
			return nil
		}
		return err
	}
	if required && (sess.CheckAutomationTarget() != nil || !sess.acceptsTriggerOwner(ctx)) {
		return ErrTriggerRef
	}
	if sess.DeleteClaim != "" {
		return ErrRevisionConflict
	}
	_, err := tx.NewUpdate().Model((*Session)(nil)).Set("set_revision=?", NewID()).Where("id=?", id).Exec(ctx)
	return err
}

func deleteTargetTriggers(ctx context.Context, tx bun.Tx, column, id string) error {
	where := bun.Ident(column)
	var sessions []string
	if err := tx.NewSelect().Model((*Trigger)(nil)).Column("session_id").Distinct().Where("? = ?", where, id).Order("session_id").Scan(ctx, &sessions); err != nil {
		return err
	}
	for _, sid := range sessions {
		if err := advanceTriggerSession(ctx, tx, sid, false, true); err != nil {
			return err
		}
	}
	_, err := tx.NewDelete().Model((*Trigger)(nil)).Where("? = ?", where, id).Exec(ctx)
	return err
}

type triggerOwnerKey struct{}

// ForTriggerOwner keeps the authorized session owner fixed through commit.
func ForTriggerOwner(ctx context.Context, owner string) context.Context {
	return context.WithValue(ctx, triggerOwnerKey{}, owner)
}

// AfterScanRow formats the configuration counter independently of fire history.
func (m *Trigger) AfterScanRow(context.Context) error {
	m.Revision = Revision{m.ID, m.EditVersion}.String()
	return nil
}

// CheckReviewed compares the exact snapshot about to be executed.
func (m *Trigger) CheckReviewed(ctx context.Context) error {
	return checkReview(ctx, m.ID, m.EditVersion, "")
}

// Lock sessions, then parents in ID order, then the trigger. Recheck the
// original trigger after taking its locks to catch concurrent moves.
func reviewTrigger(ctx context.Context, tx bun.Tx, id string, next *Trigger) (*Trigger, error) {
	var old *Trigger
	if id != "" {
		var err error
		old, err = getByID[Trigger](ctx, tx, "trigger", id)
		if err != nil {
			return nil, err
		}
	}
	var sessions, workflows, agents []string
	for _, t := range []*Trigger{old, next} {
		if t == nil {
			continue
		}
		sessions = append(sessions, t.SessionID)
		if t.WorkflowID != "" {
			workflows = append(workflows, t.WorkflowID)
		}
		if t.AgentConfigID != "" {
			agents = append(agents, t.AgentConfigID)
		}
	}
	slices.Sort(sessions)
	for _, sid := range slices.Compact(sessions) {
		required := next != nil && next.SessionID == sid || ctx.Value(triggerOwnerKey{}) != nil
		if err := advanceTriggerSession(ctx, tx, sid, required, false); err != nil {
			return nil, err
		}
	}
	owner, _ := ctx.Value(triggerOwnerKey{}).(string)
	slices.Sort(agents)
	for _, aid := range slices.Compact(agents) {
		var agent AgentConfig
		err := lockRow(ctx, tx, &agent, "id = ?", aid)
		if errors.Is(err, ErrNotFound) && (next == nil || next.AgentConfigID != aid) {
			continue
		}
		if err != nil || next != nil && next.AgentConfigID == aid && owner != "" && (!Visible(agent.Scope, agent.OwnerID, owner, false) || agent.IsDecision()) {
			return nil, ErrTriggerRef
		}
		if err := rotateAgentSet(ctx, tx, aid); err != nil {
			return nil, err
		}
	}
	slices.Sort(workflows)
	for _, wid := range slices.Compact(workflows) {
		var wf Workflow
		err := lockRow(ctx, tx, &wf, "id = ?", wid)
		if errors.Is(err, ErrNotFound) && (next == nil || next.WorkflowID != wid) {
			continue
		}
		if err != nil || next != nil && next.WorkflowID == wid && owner != "" && !Visible(wf.Scope, wf.OwnerID, owner, false) {
			return nil, ErrTriggerRef
		}
		if err := rotateTriggerSet(ctx, tx, wid); err != nil {
			return nil, err
		}
	}
	if old == nil {
		return nil, nil
	}
	var locked Trigger
	if err := lockRow(ctx, tx, &locked, "id = ?", id); err != nil {
		return nil, err
	}
	if old.EditVersion != locked.EditVersion {
		return nil, ErrRevisionConflict
	}
	return &locked, locked.CheckReviewed(ctx)
}

func rotateTriggerSet(ctx context.Context, tx bun.Tx, wid string) error {
	_, err := tx.NewUpdate().Model((*Workflow)(nil)).Set("set_revision = ?", NewID()).Where("id = ?", wid).Exec(ctx)
	return err
}

// ErrTriggerRef marks a missing target or an unavailable session.
var ErrTriggerRef = errors.New("trigger reference")

// A delivery keeps the exact agent or workflow it was admitted for.
func (m *Trigger) deliveryTarget() string {
	if m.Target == TriggerTargetAgent {
		return "agent:" + m.AgentConfigID
	}
	return "workflow:" + m.WorkflowID
}

// AcceptsDelivery checks the trigger, session and target verified at admission.
func (m *Trigger) AcceptsDelivery(w *Wakeup) bool {
	return m.Enabled && m.ID == w.SourceID && m.SessionID == w.SessionID && m.deliveryTarget() == w.Inherit
}

// Create inserts a trigger, checking the workflow and session it names in the
// same transaction. A missing one is ErrTriggerRef.
func (s *TriggerStore) Create(ctx context.Context, t *Trigger) error {
	return writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error {
		if _, err := reviewTrigger(ctx, tx, "", t); err != nil {
			return err
		}
		err := s.sealedWrite(t, func() error {
			_, err := tx.NewInsert().Model(t).Exec(ctx)
			return err
		})
		if err != nil {
			return fmt.Errorf("creating trigger: %w", err)
		}
		return nil
	})
}

// UpdateSettings writes what a client may set (target, brief, schedule,
// switch), the references checked in the same transaction.
func (s *TriggerStore) UpdateSettings(ctx context.Context, id string, t *Trigger) error {
	return writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error {
		old, err := reviewTrigger(ctx, tx, id, t)
		if err != nil {
			return err
		}
		if !t.Enabled || old.SessionID != t.SessionID || old.deliveryTarget() != t.deliveryTarget() {
			if err := retireTriggerDeliveries(ctx, tx, id, t.SessionID); err != nil {
				return err
			}
		}
		res, err := tx.NewUpdate().Model((*Trigger)(nil)).
			Set("edit_version = edit_version + 1").Set("target = ?", t.Target).
			Set("workflow_id = ?", uuidOrNull(t.WorkflowID)).
			Set("agent_config_id = ?", uuidOrNull(t.AgentConfigID)).
			Set("session_id = ?", t.SessionID).
			Set("brief = ?", t.Brief).
			Set("schedule = ?", t.Schedule).
			Set("enabled = ?", t.Enabled).
			Set("updated_at = ?", time.Now().UTC()).
			Where("id = ?", id).
			Exec(ctx)
		if err == nil {
			err = requireRows(res)
		}
		if err != nil {
			return fmt.Errorf("updating trigger %s: %w", id, err)
		}
		if err := tx.NewSelect().Model(t).Where("id = ?", id).Scan(ctx); err != nil {
			return err
		}
		return s.opened(t)
	})
}

// Delete removes a reviewed trigger.
func (s *TriggerStore) Delete(ctx context.Context, id string) error {
	return s.DeleteIfWorkflow(ctx, id, "")
}

// DeleteIfWorkflow also protects self-healing against a concurrent move.
func (s *TriggerStore) DeleteIfWorkflow(ctx context.Context, id, workflowID string) error {
	return writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error {
		old, err := reviewTrigger(ctx, tx, id, nil)
		if err != nil {
			return err
		}
		if workflowID != "" && old.WorkflowID != workflowID {
			return ErrNotFound
		}
		return NewCrudStore[Trigger](tx, s.label).delete(ctx, id)
	})
}

// SetSecret changes only the webhook secret and its configuration version.
func (s *TriggerStore) SetSecret(ctx context.Context, id, secret string) error {
	return writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error {
		if _, err := reviewTrigger(ctx, tx, id, nil); err != nil {
			return err
		}
		res, err := tx.NewUpdate().Model((*Trigger)(nil)).Set("secret = ?", sealSecret(labelTriggerSecret, secret)).Set("edit_version = edit_version + 1").Set("updated_at = ?", time.Now().UTC()).Where("id = ?", id).Exec(ctx)
		if err != nil {
			return err
		}
		return requireRows(res)
	})
}

func (s *TriggerStore) openAll(rows []Trigger) error {
	for i := range rows {
		if err := openTrigger(&rows[i]); err != nil {
			return fmt.Errorf("listing triggers: %w", err)
		}
	}
	return nil
}

// ListByOwner returns the triggers whose session ownerID owns, newest first;
// workflowID, when set, narrows to one workflow's.
func (s *TriggerStore) ListByOwner(ctx context.Context, ownerID, workflowID string) ([]Trigger, error) {
	var out []Trigger
	q := s.db.NewSelect().Model(&out).
		Join("JOIN sessions AS s ON s.id = trg.session_id").
		Where("s.owner_id = ?", ownerID)
	if workflowID != "" {
		q = q.Where("trg.workflow_id = ?", workflowID)
	}
	if err := q.OrderExpr("trg.created_at DESC").Scan(ctx); err != nil {
		return nil, fmt.Errorf("listing triggers: %w", err)
	}
	return out, s.openAll(out)
}

// RecordFire writes what a fire did — the task or run it started, or why it
// started nothing.
func (s *TriggerStore) RecordFire(ctx context.Context, t *Trigger, startedID, fireErr string) error {
	_, err := s.db.NewUpdate().Model((*Trigger)(nil)).
		Set("last_fired_at = ?", time.Now().UTC()).
		Set("last_started_id = ?", uuidOrNull(startedID)).
		Set("last_error = ?", fireErr).
		Set("updated_at = ?", time.Now().UTC()).
		Where("id = ? AND edit_version = ?", t.ID, t.EditVersion).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("recording fire of trigger %s: %w", t.ID, err)
	}
	return nil
}

func rotateAgentSet(ctx context.Context, tx bun.Tx, aid string) error {
	_, err := tx.NewUpdate().Model((*AgentConfig)(nil)).Set("set_revision = ?", NewID()).Where("id = ?", aid).Exec(ctx)
	return err
}

// Keep replay receipts but discard pending inputs when authority changes.
func retireTriggerDeliveries(ctx context.Context, tx bun.Tx, id, sessionID string) error {
	_, err := tx.NewUpdate().Model((*Wakeup)(nil)).
		Set("state = CASE WHEN state = ? THEN ? ELSE state END", WakePending, WakeCancelled).
		Set("inherit = NULL").Set("payload = ''").Set("session_id = ?", sessionID).
		Where("kind = ? AND source_id = ?", WakeKindTrigger, id).Exec(ctx)
	return err
}

func rotateTriggerParents(ctx context.Context, tx bun.Tx, id string) error {
	var agentIDs []string
	if err := tx.NewSelect().Model((*Trigger)(nil)).Column("agent_config_id").Distinct().Where("session_id = ? AND agent_config_id IS NOT NULL", id).Order("agent_config_id").Scan(ctx, &agentIDs); err != nil {
		return err
	}
	for _, aid := range agentIDs {
		if err := rotateAgentSet(ctx, tx, aid); err != nil {
			return err
		}
	}
	var workflows []string
	if err := tx.NewSelect().Model((*Trigger)(nil)).Column("workflow_id").Distinct().Where("session_id = ? AND workflow_id IS NOT NULL", id).Order("workflow_id").Scan(ctx, &workflows); err != nil {
		return err
	}
	for _, wid := range workflows {
		if err := rotateTriggerSet(ctx, tx, wid); err != nil {
			return err
		}
	}
	return nil
}

// A former owner must not retain a working webhook into the new owner's session.
func suspendTransferredTriggers(ctx context.Context, tx bun.Tx, sessionID string) error {
	if err := rotateTriggerParents(ctx, tx, sessionID); err != nil {
		return err
	}
	var rows []Trigger
	if err := tx.NewSelect().Model(&rows).Where("session_id=?", sessionID).Order("id").Scan(ctx); err != nil {
		return err
	}
	for _, t := range rows {
		q := tx.NewUpdate().Model((*Trigger)(nil)).Set("enabled=false").Set("edit_version=edit_version+1").Set("updated_at=?", time.Now().UTC()).Where("id=?", t.ID)
		if t.Kind == TriggerKindWebhook {
			q = q.Set("secret=?", sealSecret(labelTriggerSecret, NewTriggerSecret()))
		}
		if _, err := q.Exec(ctx); err != nil {
			return err
		}
		if err := retireTriggerDeliveries(ctx, tx, t.ID, sessionID); err != nil {
			return err
		}
	}
	return nil
}
