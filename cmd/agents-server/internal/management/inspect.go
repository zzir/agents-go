package management

import (
	"github.com/zzir/agents-go/cmd/agents-server/internal/authz"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func (q query) references(in Lookup) (any, error) {
	if !q.allowed("agents", authz.List) {
		return nil, ErrInvalid
	}
	refs, err := store.ReferencingAgents(q.ctx, q.tx, in.Resource, in.ID)
	if err != nil {
		return nil, err
	}
	out := []summary{}
	for _, a := range refs {
		if !q.actor.Delegated("agents", authz.List, a.Scope, a.OwnerID) {
			return nil, ErrInvalid
		}
		if err := q.remember("agents", authz.List, a.ID); err != nil {
			return nil, err
		}
		out = append(out, summary{a.ID, a.Name, a.Scope})
	}
	return map[string]any{"agents": out}, nil
}

func (q query) agent(a *store.AgentConfig, inspect bool) (any, error) {
	v := agentView(a)
	if inspect {
		return q.references(Lookup{"agents", a.ID})
	}
	check := func(resource, id string) bool {
		return q.allowed(resource, authz.List) && store.AccessStillValid(q.ctx, q.tx, q.actor, resource, authz.List, id) && q.remember(resource, authz.List, id) == nil
	}
	if !check("providers", v.ProviderID) {
		v.ProviderID = ""
	}
	for _, p := range v.Resilience.FallbackModels {
		if !check("providers", p.ProviderID) {
			v.Resilience.FallbackModels = nil
			break
		}
	}
	for _, id := range v.Skills {
		if !check("skills", id) {
			v.Skills = nil
			break
		}
	}
	for _, id := range v.Tools {
		if !check("mcp", id) {
			v.Tools = nil
			break
		}
	}
	for _, id := range v.Handoffs {
		if !check("agents", id) {
			v.Handoffs = nil
			break
		}
	}
	if !q.allowed("guardrails", authz.List) {
		v.Guardrails.Guardrails = nil
	}
	return v, nil
}
