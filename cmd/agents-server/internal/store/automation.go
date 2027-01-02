package store

import (
	"context"

	"github.com/uptrace/bun"

	"github.com/zzir/agents-go/agents/session"
)

// Pin the admission snapshot until the task is inserted or the turn reserved.
// In particular, never inherit a later owner's permission to run the target.
type automationKey struct{}
type automation struct {
	session, owner, gen, childGen string
	workflow, trigger, agent      Revision
}

// WithTriggerStart pins the trigger that admitted a manual or scheduled start.
func WithTriggerStart(ctx context.Context, t *Trigger) context.Context {
	return context.WithValue(ctx, automationKey{}, automation{
		session: t.SessionID, trigger: Revision{t.ID, t.EditVersion},
	})
}

// WithWorkflowStart preserves the initial review through binding and task creation.
func WithWorkflowStart(ctx context.Context, s *Session, w *Workflow) (context.Context, error) {
	a, _ := ctx.Value(automationKey{}).(automation)
	if a.session != "" && a.session != s.ID {
		return nil, ErrNotFound
	}
	if a.workflow.ID != "" {
		if a.gen != s.Gen || a.owner != s.OwnerID {
			return nil, ErrNotFound
		}
		if a.workflow != (Revision{w.ID, w.EditVersion}) {
			return nil, ErrRevisionConflict
		}
		return ctx, nil
	}
	generation, err := session.NewGeneration()
	if err != nil {
		return nil, err
	}
	a.session, a.gen, a.owner, a.childGen = s.ID, s.Gen, s.OwnerID, generation
	a.workflow = Revision{w.ID, w.EditVersion}
	return context.WithValue(ctx, automationKey{}, a), nil
}

func checkAutomation(ctx context.Context, tx bun.Tx, sessionID string) error {
	a, ok := ctx.Value(automationKey{}).(automation)
	if !ok {
		return nil
	}
	if a.session != sessionID {
		return ErrRevisionConflict
	}
	var session Session
	if err := shareRow(ctx, tx, &session, "id=?", sessionID); err != nil {
		return err
	}
	if session.Gen != a.gen || session.OwnerID != a.owner ||
		!session.acceptsTriggerOwner(ctx) {
		return ErrNotFound
	}
	if session.DeleteClaim != "" {
		return ErrRevisionConflict
	}
	if a.agent.ID != "" {
		var agent AgentConfig
		if err := shareRow(ctx, tx, &agent, "id=?", a.agent.ID); err != nil {
			return err
		}
		if !Visible(agent.Scope, agent.OwnerID, session.OwnerID, false) || agent.IsDecision() {
			return ErrNotFound
		}
		if agent.EditVersion != a.agent.Counter {
			return ErrRevisionConflict
		}
	}
	if a.workflow.ID != "" {
		var w Workflow
		if err := shareRow(ctx, tx, &w, "id=?", a.workflow.ID); err != nil {
			return err
		}
		if !Visible(w.Scope, w.OwnerID, session.OwnerID, false) {
			return ErrNotFound
		}
		if w.EditVersion != a.workflow.Counter {
			return ErrRevisionConflict
		}
		if err := w.lockSteps(ctx, tx); err != nil {
			return err
		}
	}
	if a.trigger.ID != "" {
		var t Trigger
		if err := shareRow(ctx, tx, &t, "id=?", a.trigger.ID); err != nil {
			return err
		}
		if t.SessionID != sessionID || !t.Enabled || t.EditVersion != a.trigger.Counter {
			return ErrRevisionConflict
		}
	}
	return nil
}

func (s *Session) acceptsTriggerOwner(ctx context.Context) bool {
	owner, _ := ctx.Value(triggerOwnerKey{}).(string)
	return owner == "" || owner == s.OwnerID
}

// CheckTriggerTurn runs under the hub reservation before writing any notes.
func (s *SessionStore) CheckTriggerTurn(ctx context.Context, session *Session, agent *AgentConfig) error {
	a, ok := ctx.Value(automationKey{}).(automation)
	if !ok || a.session != session.ID {
		return ErrRevisionConflict
	}
	a.gen, a.owner = session.Gen, session.OwnerID
	a.agent = Revision{agent.ID, agent.EditVersion}
	ctx = context.WithValue(ctx, automationKey{}, a)
	return writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error {
		return checkAutomation(ctx, tx, session.ID)
	})
}
