package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/uptrace/bun"
)

func TestNormalizeTrigger(t *testing.T) {
	ok := &Trigger{WorkflowID: " w ", SessionID: " s ", Kind: "cron", Schedule: " @hourly ", Brief: " go "}
	if err := NormalizeTrigger(ok); err != nil {
		t.Fatal(err)
	}
	if ok.WorkflowID != "w" || ok.SessionID != "s" || ok.Schedule != "@hourly" || ok.Brief != "go" {
		t.Fatalf("not trimmed: %+v", ok)
	}
	// A webhook carries no schedule, whatever was sent.
	hook := &Trigger{WorkflowID: "w", SessionID: "s", Kind: "webhook", Schedule: "@hourly", Brief: "go"}
	if err := NormalizeTrigger(hook); err != nil || hook.Schedule != "" {
		t.Fatalf("webhook: err=%v schedule=%q, want accepted with no schedule", err, hook.Schedule)
	}
	// The target is read off the id given when unsaid — a workflow_id alone
	// still means a workflow, as before targets — and the other id is
	// cleared, so a row never names both.
	if ok.Target != TriggerTargetWorkflow {
		t.Fatalf("target = %q, want workflow inferred from workflow_id", ok.Target)
	}
	agent := &Trigger{AgentConfigID: " a ", WorkflowID: "w", Target: "agent", SessionID: "s", Kind: "webhook", Brief: "ask"}
	if err := NormalizeTrigger(agent); err != nil || agent.AgentConfigID != "a" || agent.WorkflowID != "" {
		t.Fatalf("agent target: err=%v agent=%q workflow=%q, want the agent kept and the workflow cleared", err, agent.AgentConfigID, agent.WorkflowID)
	}
	inferred := &Trigger{AgentConfigID: "a", SessionID: "s", Kind: "webhook", Brief: "ask"}
	if err := NormalizeTrigger(inferred); err != nil || inferred.Target != TriggerTargetAgent {
		t.Fatalf("agent inferred: err=%v target=%q", err, inferred.Target)
	}
	for name, bad := range map[string]*Trigger{
		"no target at all":  {SessionID: "s", Kind: "cron", Schedule: "@hourly"},
		"workflow w/o id":   {Target: "workflow", AgentConfigID: "a", SessionID: "s", Kind: "cron", Schedule: "@hourly"},
		"agent w/o id":      {Target: "agent", WorkflowID: "w", SessionID: "s", Kind: "cron", Schedule: "@hourly"},
		"unknown target":    {Target: "email", WorkflowID: "w", SessionID: "s", Kind: "cron", Schedule: "@hourly"},
		"no session":        {WorkflowID: "w", Kind: "cron", Schedule: "@hourly"},
		"cron w/o schedule": {WorkflowID: "w", SessionID: "s", Kind: "cron"},
		"unknown kind":      {WorkflowID: "w", SessionID: "s", Kind: "push"},
	} {
		if err := NormalizeTrigger(bad); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// An agent target is checked like a workflow one: the agent must exist when
// the row is written, in the same transaction.
func TestTriggerAgentTargetIsChecked(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	_, sess := seedRefs(t, db)
	triggers := NewTriggerStore(db)
	ghost := &Trigger{Target: TriggerTargetAgent, AgentConfigID: NewID(), SessionID: sess.ID, Kind: TriggerKindWebhook, Brief: "ask", Enabled: true}
	if err := triggers.Create(ctx, ghost); !errors.Is(err, ErrTriggerRef) {
		t.Fatalf("create with a ghost agent: %v, want ErrTriggerRef", err)
	}
	ac := &AgentConfig{Name: "reviewer", Model: "m", OwnerID: NewID()}
	if err := NewAgentConfigStore(db).Create(ctx, ac); err != nil {
		t.Fatal(err)
	}
	live := &Trigger{Target: TriggerTargetAgent, AgentConfigID: ac.ID, SessionID: sess.ID, Kind: TriggerKindWebhook, Brief: "ask", Enabled: true}
	if err := triggers.Create(ctx, live); err != nil {
		t.Fatalf("create with a real agent: %v", err)
	}
	got, err := triggers.Get(ctx, live.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Target != TriggerTargetAgent || got.AgentConfigID != ac.ID || got.WorkflowID != "" {
		t.Fatalf("round trip: %+v", got)
	}
}

// seedRefs creates a workflow and a session a trigger may name.
func seedRefs(t *testing.T, db *bun.DB) (*Workflow, *Session) {
	t.Helper()
	ctx := context.Background()
	ac := &AgentConfig{Name: "worker", OwnerID: NewID()}
	if err := NewAgentConfigStore(db).Create(ctx, ac); err != nil {
		t.Fatal(err)
	}
	wf := &Workflow{Name: NewID()[:8], Description: "d", OwnerID: ac.OwnerID, Steps: WorkflowSteps{{ID: "a", AgentConfigID: ac.ID, Prompt: "p"}}}
	if err := NewWorkflowStore(db).Create(ctx, wf); err != nil {
		t.Fatal(err)
	}
	sess := &Session{OwnerID: LocalUserID, ID: NewID(), Name: "s"}
	if err := NewSessionStore(db).Create(ctx, sess); err != nil {
		t.Fatal(err)
	}
	return wf, sess
}

// The secret is a column the API never serializes, written by SetSecret alone;
// the fire record by RecordFire alone; the settings by UpdateSettings alone.
func TestTriggerStoreRoundTripAndFireRecord(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	s := NewTriggerStore(db)
	wf, sess := seedRefs(t, db)
	child := &Session{OwnerID: sess.OwnerID, ID: NewID(), Name: "task", Hidden: true}
	if err := NewSessionStore(db).Create(ctx, child); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(ctx, &Trigger{WorkflowID: wf.ID, SessionID: child.ID, Kind: TriggerKindWebhook, Brief: "b"}); !errors.Is(err, ErrTriggerRef) {
		t.Fatalf("trigger targeting a task session: %v, want ErrTriggerRef", err)
	}
	// A trigger names a workflow and a session that exist — checked in the
	// insert's own transaction, so a delete cannot slip between check and write.
	if err := s.Create(ctx, &Trigger{WorkflowID: NewID(), SessionID: sess.ID, Kind: TriggerKindWebhook, Brief: "b"}); !errors.Is(err, ErrTriggerRef) {
		t.Fatalf("create naming no workflow = %v, want ErrTriggerRef", err)
	}
	trg := &Trigger{WorkflowID: wf.ID, SessionID: sess.ID, Kind: TriggerKindWebhook, Brief: "b", Secret: NewTriggerSecret(), Enabled: true}
	if err := s.Create(ctx, trg); err != nil {
		t.Fatal(err)
	}
	// Settings writes touch neither the secret nor the fire record; the secret
	// has its own writer.
	if err := s.UpdateSettings(ctx, trg.ID, &Trigger{WorkflowID: wf.ID, SessionID: sess.ID, Kind: TriggerKindWebhook, Brief: "changed", Enabled: false}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateSettings(ctx, trg.ID, &Trigger{WorkflowID: NewID(), SessionID: sess.ID, Brief: "x"}); !errors.Is(err, ErrTriggerRef) {
		t.Fatalf("update naming no workflow = %v, want ErrTriggerRef", err)
	}
	got, err := s.Get(ctx, trg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Secret != trg.Secret || len(got.Secret) != 64 || got.Brief != "changed" || got.Enabled {
		t.Fatalf("after settings update: %+v — want the secret kept, the settings written", got)
	}
	if err := s.SetSecret(ctx, trg.ID, "new-secret"); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.Get(ctx, trg.ID); got.Secret != "new-secret" || got.Brief != "changed" {
		t.Fatalf("after rotation: %+v — want only the secret changed", got)
	}
	// The fire record and the settings update both write uuid columns by raw
	// SET: an empty id must land as NULL, not "" (a syntax error on PostgreSQL).
	started := NewID()
	if err := s.RecordFire(ctx, got, started, ""); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(ctx, trg.ID)
	if got.LastStartedID != started || got.LastError != "" || time.Since(got.LastFiredAt) > time.Minute {
		t.Fatalf("fire record = %+v", got)
	}
	if err := s.RecordFire(ctx, got, "", "session at its cap"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(ctx, trg.ID)
	if got.LastStartedID != "" || got.LastError != "session at its cap" {
		t.Fatalf("second fire record = %+v, want the failure and no task", got)
	}
}

func TestTriggerDeliveryAcrossConcurrentEdits(t *testing.T) {
	ctx := t.Context()
	db := newTestDB(t)
	triggers, wakeups := NewTriggerStore(db), NewWakeupStore(db)
	wf, sess := seedRefs(t, db)
	other, _ := seedRefs(t, db)
	original := &Trigger{SessionID: sess.ID, Target: TriggerTargetWorkflow, WorkflowID: wf.ID, Kind: TriggerKindWebhook, Enabled: true, Secret: NewTriggerSecret()}
	if err := triggers.Create(ctx, original); err != nil {
		t.Fatal(err)
	}
	save := func(edit *Trigger) {
		t.Helper()
		if err := triggers.UpdateSettings(ctx, original.ID, edit); err != nil {
			t.Fatal(err)
		}
	}
	edited := *original
	edited.WorkflowID = other.ID
	save(&edited)
	// Verification raced a change to another workflow on the same session.
	if _, _, _, err := triggers.QueueDelivery(ctx, original, "x", "sig", 1); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale admission: %v", err)
	}
	_, rows, id, err := triggers.QueueDelivery(ctx, &edited, "x", "sig", 1)
	if err != nil || len(rows) != 1 || !edited.AcceptsDelivery(&rows[0]) {
		t.Fatal("new destination could not accept the retry", err)
	}
	edited.Brief = "updated"
	save(&edited)
	if err := triggers.RecordFire(ctx, &edited, NewID(), ""); err != nil {
		t.Fatal(err)
	}
	if won, err := wakeups.Settle(ctx, id, "sig", WakeDelivered); err != nil || !won {
		t.Fatal("a brief edit or unrelated fire cancelled a valid delivery", err)
	}
	// The session became busy after the claim. A concurrent edit must
	// prevent reopening even when the original destination is restored.
	save(original)
	save(&edited)
	if err := wakeups.ReleaseDelivery(ctx, id, WakePending); err != nil {
		t.Fatal(err)
	}
	if pending, err := wakeups.Pending(ctx, sess.ID); err != nil || len(pending) != 0 {
		t.Fatal("a retired claim reopened", err)
	}
	if _, _, _, err := triggers.QueueDelivery(ctx, &edited, "x", "sig", 1); !errors.Is(err, ErrDeliveryReplayed) {
		t.Fatalf("replay of retired claim: %v", err)
	}
}

func TestRetargetKeepsReplayKeysAfterSessionDeletion(t *testing.T) {
	ctx := t.Context()
	db := newTestDB(t)
	triggers := NewTriggerStore(db)
	wf, old := seedRefs(t, db)
	_, current := seedRefs(t, db)
	trg := &Trigger{SessionID: old.ID, Target: TriggerTargetWorkflow, WorkflowID: wf.ID, Kind: TriggerKindWebhook, Enabled: true}
	if err := triggers.Create(ctx, trg); err != nil {
		t.Fatal(err)
	}
	_, _, id, err := triggers.QueueDelivery(ctx, trg, "private", "sig", 1)
	if err != nil {
		t.Fatal(err)
	}
	trg.SessionID = current.ID
	if err := triggers.UpdateSettings(ctx, trg.ID, trg); err != nil {
		t.Fatal(err)
	}
	if err := NewSessionStore(db).Delete(ctx, old.ID); err != nil {
		t.Fatal(err)
	}
	var receipt Wakeup
	if err := db.NewSelect().Model(&receipt).Where("id = ?", id).Scan(ctx); err != nil {
		t.Fatal(err)
	}
	if receipt.SessionID != current.ID || receipt.State != WakeCancelled || receipt.Inherit != "" || receipt.Payload != "" {
		t.Fatalf("unexpected replay receipt: %+v", receipt)
	}
	if _, _, _, err := triggers.QueueDelivery(ctx, trg, "private", "sig", 1); !errors.Is(err, ErrDeliveryReplayed) {
		t.Fatalf("replay after session deletion: %v", err)
	}
	if _, batch, _, err := triggers.QueueDelivery(ctx, trg, "fresh", "new", 1); err != nil || len(batch) != 1 || batch[0].Payload != "fresh" {
		t.Fatalf("new backlog: %+v, %v", batch, err)
	}
}

type triggerLockBarrier struct {
	moving   chan struct{}
	deleting chan struct{}
}

func (h *triggerLockBarrier) BeforeQuery(ctx context.Context, e *bun.QueryEvent) context.Context {
	// Hold the trigger lock until deletion attempts to lock the original session.
	if e.Operation() == "UPDATE" && strings.Contains(e.Query, "wakeups") {
		close(h.moving)
		select {
		case <-h.deleting:
		case <-ctx.Done():
		}
	}
	if e.Operation() == "SELECT" && strings.Contains(e.Query, "sessions") && strings.Contains(e.Query, "FOR UPDATE") {
		select {
		case <-h.moving:
			select {
			case <-h.deleting:
			default:
				close(h.deleting)
			}
		default:
		}
	}
	return ctx
}

func (*triggerLockBarrier) AfterQuery(context.Context, *bun.QueryEvent) {}

func TestPostgresRetargetDuringSessionDelete(t *testing.T) {
	barrier := &triggerLockBarrier{moving: make(chan struct{}), deleting: make(chan struct{})}
	db := pgTestDB(t).WithQueryHook(barrier)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	wf, old := seedRefs(t, db)
	_, dest := seedRefs(t, db)
	triggers := NewTriggerStore(db)
	trg := &Trigger{SessionID: old.ID, Target: TriggerTargetWorkflow, WorkflowID: wf.ID, Kind: TriggerKindWebhook, Enabled: true}
	if err := triggers.Create(ctx, trg); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := triggers.QueueDelivery(ctx, trg, "sample", "sig", 1); err != nil {
		t.Fatal(err)
	}
	trg.SessionID = dest.ID
	updated := make(chan error, 1)
	go func() { updated <- triggers.UpdateSettings(ctx, trg.ID, trg) }()
	select {
	case <-barrier.moving:
	case err := <-updated:
		t.Fatalf("retarget missed the lock barrier: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	deleted := NewSessionStore(db).Delete(ctx, old.ID)
	if err := <-updated; err != nil || deleted != nil {
		t.Fatalf("retarget: %v, delete: %v", err, deleted)
	}
	if _, _, _, err := triggers.QueueDelivery(ctx, trg, "sample", "sig", 1); !errors.Is(err, ErrDeliveryReplayed) {
		t.Fatalf("replay after concurrent retarget and delete: %v", err)
	}
}

// A trigger goes with the workflow it fires and with the session it fires
// into: neither could be anything but a failing fire without them.
func TestTriggersAreDeletedWithTheirWorkflowAndSession(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	workflows, sessions, triggers := NewWorkflowStore(db), NewSessionStore(db), NewTriggerStore(db)
	a := &AgentConfig{Name: "worker", OwnerID: NewID()}
	if err := NewAgentConfigStore(db).Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	wf := &Workflow{Name: "w", Description: "d", OwnerID: a.OwnerID, Steps: WorkflowSteps{{ID: "a", AgentConfigID: a.ID, Prompt: "p"}}}
	if err := workflows.Create(ctx, wf); err != nil {
		t.Fatal(err)
	}
	sess := &Session{OwnerID: LocalUserID, ID: NewID(), Name: "s"}
	if err := sessions.Create(ctx, sess); err != nil {
		t.Fatal(err)
	}
	otherWf, otherSess := seedRefs(t, db)
	mk := func(wfID, sessID string) string {
		trg := &Trigger{WorkflowID: wfID, SessionID: sessID, Kind: TriggerKindCron, Schedule: "@daily", Brief: "b"}
		if err := triggers.Create(ctx, trg); err != nil {
			t.Fatal(err)
		}
		return trg.ID
	}
	ofWorkflow := mk(wf.ID, otherSess.ID)
	ofSession := mk(otherWf.ID, sess.ID)
	kept := mk(otherWf.ID, otherSess.ID)

	if err := workflows.DeleteOwnedBy(ctx, wf.ID, wf.OwnerID); err != nil {
		t.Fatal(err)
	}
	if _, err := triggers.Get(ctx, ofWorkflow); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the workflow's trigger survived its workflow: %v", err)
	}
	if err := sessions.Delete(ctx, sess.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := triggers.Get(ctx, ofSession); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the session's trigger survived its session: %v", err)
	}
	if _, err := triggers.Get(ctx, kept); err != nil {
		t.Fatalf("an unrelated trigger was deleted: %v", err)
	}
	// Deleting a workflow that is not there is still a not-found.
	if err := workflows.DeleteOwnedBy(ctx, NewID(), LocalUserID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete of an unknown workflow = %v, want ErrNotFound", err)
	}
}

// A budget is non-negative and cannot promise more steps than the ceiling.
func TestNormalizeWorkflowChecksTheBudget(t *testing.T) {
	base := func() *Workflow {
		return &Workflow{Name: "w", Description: "d", OwnerID: NewID(), Steps: WorkflowSteps{{ID: "a", AgentConfigID: "x", Prompt: "p"}}}
	}
	wf := base()
	wf.Budget = WorkflowBudget{MaxSteps: 5, MaxTokens: 1000, MaxMinutes: 30}
	if err := NormalizeWorkflow(wf); err != nil {
		t.Fatal(err)
	}
	wf = base()
	wf.Budget.MaxTokens = -1
	if err := NormalizeWorkflow(wf); err == nil || !strings.Contains(err.Error(), "negative") {
		t.Fatalf("negative budget: %v", err)
	}
	wf = base()
	wf.Budget.MaxSteps = MaxStepRuns + 1
	if err := NormalizeWorkflow(wf); err == nil || !strings.Contains(err.Error(), "max_steps") {
		t.Fatalf("steps past the ceiling: %v", err)
	}
	// The budget's own arithmetic.
	b := WorkflowBudget{MaxSteps: 2, MaxTokens: 10, MaxMinutes: 1}
	if err := b.Exceeded(BudgetSpent{Steps: 1, Tokens: 9, Minutes: 0.9}); err != nil {
		t.Fatalf("under: %v", err)
	}
	if err := b.Exceeded(BudgetSpent{Steps: 2}); err == nil || !strings.Contains(err.Error(), "2 of 2 steps") {
		t.Fatalf("steps: %v", err)
	}
	if err := (WorkflowBudget{}).Exceeded(BudgetSpent{Steps: 99, Tokens: 1 << 30, Minutes: 1e6}); err != nil {
		t.Fatalf("no budget bounds nothing: %v", err)
	}
	// Round trip through the JSON column.
	var scanned WorkflowBudget
	v, _ := b.Value()
	if err := scanned.Scan(v); err != nil || scanned != b {
		t.Fatalf("scan(value) = %+v, %v", scanned, err)
	}
}

// Deleting an agent takes the triggers that fire it; a trigger of another
// target stays.
func TestAgentDeleteCascadesItsTriggers(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	agents := NewAgentConfigStore(db)
	triggers := NewTriggerStore(db)
	sessions := NewSessionStore(db)

	sess := &Session{OwnerID: LocalUserID, ID: NewID(), Name: "s"}
	if err := sessions.Create(ctx, sess); err != nil {
		t.Fatal(err)
	}
	doomed := &AgentConfig{Name: "doomed", Scope: ScopeGlobal, OwnerID: LocalUserID}
	other := &AgentConfig{Name: "other", Scope: ScopeGlobal, OwnerID: LocalUserID}
	for _, ac := range []*AgentConfig{doomed, other} {
		if err := agents.Create(ctx, ac); err != nil {
			t.Fatal(err)
		}
	}
	fires := &Trigger{Target: TriggerTargetAgent, AgentConfigID: doomed.ID, SessionID: sess.ID, Kind: TriggerKindCron, Schedule: "@hourly", Brief: "go"}
	stays := &Trigger{Target: TriggerTargetAgent, AgentConfigID: other.ID, SessionID: sess.ID, Kind: TriggerKindCron, Schedule: "@hourly", Brief: "go"}
	for _, tr := range []*Trigger{fires, stays} {
		if err := triggers.Create(ctx, tr); err != nil {
			t.Fatal(err)
		}
	}

	if err := agents.DeleteOwnedBy(ctx, doomed.ID, LocalUserID); err != nil {
		t.Fatal(err)
	}
	if _, err := triggers.Get(ctx, fires.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the deleted agent's trigger should be gone, got %v", err)
	}
	if _, err := triggers.Get(ctx, stays.ID); err != nil {
		t.Fatalf("the other agent's trigger should stay: %v", err)
	}
}

func TestPGTransfersSuspendAutomationAndInvalidateReviews(t *testing.T) {
	ctx := t.Context()
	db := newTestDB(t)
	wf, sess := seedRefs(t, db)
	sessions, hooks := NewSessionStore(db), NewTriggerStore(db)
	tr := &Trigger{SessionID: sess.ID, Target: TriggerTargetWorkflow, WorkflowID: wf.ID, Kind: TriggerKindWebhook, Enabled: true, Secret: NewTriggerSecret()}
	if err := hooks.Create(ctx, tr); err != nil {
		t.Fatal(err)
	}
	reviewed := WithReview(ctx, Review{Target: Revision{sess.Instance, sess.EditVersion}, Set: sess.SetRevision})
	if _, _, err := sessions.ClaimDeletion(reviewed, sess.ID, false); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("deletion missed a new trigger: %v", err)
	}
	if _, _, _, err := hooks.QueueDelivery(ctx, tr, "old payload", "first", 1); err != nil {
		t.Fatal(err)
	}
	parent, err := NewWorkflowStore(db).Get(ctx, wf.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := sessions.SetOwner(ctx, sess.ID, NewID()); err != nil {
		t.Fatal(err)
	}
	after, err := NewWorkflowStore(db).Get(ctx, wf.ID)
	if err != nil || after.SetRevision == parent.SetRevision {
		t.Fatal("transfer did not invalidate the workflow cascade", err)
	}
	if err := hooks.RecordFire(ctx, tr, NewID(), "prior owner"); err != nil {
		t.Fatal(err)
	}
	got, err := hooks.Get(ctx, tr.ID)
	if err != nil || got.Revision == tr.Revision || got.Enabled || got.Secret == tr.Secret || got.LastError != "" {
		t.Fatalf("transfer did not retire the old authority: %v", err)
	}
	got.Enabled = true
	if err := hooks.UpdateSettings(ctx, tr.ID, got); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := hooks.QueueDelivery(ctx, tr, "late", "late", 1); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("old signature admitted: %v", err)
	}
	if _, batch, _, err := hooks.QueueDelivery(ctx, got, "new", "next", 1); err != nil || len(batch) != 1 || batch[0].Payload != "new" {
		t.Fatalf("old payload survived: %v", err)
	}
	current, err := sessions.Get(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	claim, release, err := sessions.ClaimDeletion(ctx, sess.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := hooks.UpdateSettings(ctx, tr.ID, got); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("edit raced a claim: %v", err)
	}
	if err := NewWorkflowStore(db).DeleteOwnedBy(ctx, wf.ID, wf.OwnerID); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("cascade raced a claim: %v", err)
	}
	if err := sessions.Delete(claim, current.ID); err != nil {
		t.Fatal(err)
	}
}
