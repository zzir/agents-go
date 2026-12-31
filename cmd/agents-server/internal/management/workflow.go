package management

import (
	"fmt"
	"strings"

	"github.com/zzir/agents-go/cmd/agents-server/internal/authz"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// Workflow holds only the editable parts of a definition.
type Workflow struct {
	Name        string               `json:"name"`
	Description string               `json:"description"`
	Steps       []store.WorkflowStep `json:"steps"`
	Budget      store.WorkflowBudget `json:"budget,omitempty"`
}

func (c *change) stepAgents(w *store.Workflow) error {
	for _, step := range w.Steps {
		a, err := store.NewAgentConfigStore(c.tx).Runnable(c.ctx, step.AgentConfigID)
		if err != nil || !store.RefVisible(a.Scope, a.OwnerID, w.Scope, w.OwnerID) {
			return ErrInvalid
		}
		c.pin(a)
	}
	return nil
}

func (c *change) triggers(field string) error {
	var rows []store.Trigger
	if err := c.tx.NewSelect().Model(&rows).Where(field+"=?", c.id).Order("id").Scan(c.ctx); err != nil {
		return err
	}
	for _, t := range rows {
		ok, err := c.tx.NewSelect().Model((*store.Session)(nil)).Where("id=? AND owner_id=?", t.SessionID, c.actor.ID).Exists(c.ctx)
		if err != nil || !ok {
			return ErrInvalid
		}
		c.pin(t)
		c.effect(fmt.Sprintf("Remove %s trigger %s %s", t.Kind, t.ID, t.Schedule))
	}
	return nil
}

func (c *change) workflow() error {
	s := store.NewWorkflowStore(c.tx)
	w := &store.Workflow{ID: c.id, Scope: store.ScopePrivate, OwnerID: c.actor.ID}
	if c.op != authz.Create {
		old, err := s.Get(c.ctx, c.id)
		if err != nil {
			return err
		}
		w = old
		c.pin(*old)
		accounts, err := store.ActiveWorkflowGrants(c.ctx, c.tx, c.id)
		if err != nil {
			return err
		}
		for _, account := range accounts {
			if account.OwnerID != c.actor.ID || c.op == authz.Delete {
				return ErrInvalid
			}
			c.pin(account)
			c.effect("Future Slack tasks on " + account.Name + " use the revised workflow.")
		}
		c.effect("Running and completed executions keep their snapshots.")
	}
	before := Workflow{w.Name, w.Description, w.Steps, w.Budget}
	if c.op == authz.Delete {
		if err := c.triggers("workflow_id"); err != nil {
			return err
		}
		c.show(before, nil)
		return s.DeleteOwnedBy(c.ctx, c.id, c.actor.ID)
	}
	cfg := before
	cfg.Steps = nil
	if err := decode(c.fields, &cfg); err != nil {
		return err
	}
	if cfg.Steps == nil {
		cfg.Steps = before.Steps
	}
	retained := map[string]bool{}
	generated := false
	for i := range cfg.Steps {
		st := &cfg.Steps[i]
		st.ID = strings.TrimSpace(st.ID)
		st.Name = strings.TrimSpace(st.Name)
		if st.ID != "" {
			retained[st.ID] = true
			continue
		}
		for _, prev := range before.Steps {
			if strings.EqualFold(prev.Name, st.Name) && st.Name != "" {
				st.ID = prev.ID
				retained[st.ID] = true
				break
			}
		}
		if st.ID == "" {
			generated = true
			st.ID = fmt.Sprintf("%s-%d", c.preview.ID, i+1)
		}
	}
	// A missing ID must not silently replace a renamed or moved step.
	if generated {
		for _, prev := range before.Steps {
			if !retained[prev.ID] {
				return ErrInvalid
			}
		}
	}
	w.Name, w.Description, w.Steps, w.Budget = cfg.Name, cfg.Description, cfg.Steps, cfg.Budget
	if store.NormalizeWorkflow(w) != nil || c.stepAgents(w) != nil {
		return ErrInvalid
	}
	c.show(before, Workflow{w.Name, w.Description, w.Steps, w.Budget})
	if c.op == authz.Create {
		return s.Create(c.ctx, w)
	}
	return s.Update(c.ctx, c.id, w, nil)
}
