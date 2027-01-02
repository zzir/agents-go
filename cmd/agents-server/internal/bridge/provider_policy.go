package bridge

import (
	"context"
	"iter"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

type imOwnerKey struct{}

func withIMOwner(ctx context.Context, owner string) context.Context {
	return context.WithValue(ctx, imOwnerKey{}, owner)
}

type policyProvider struct {
	agents.ModelProvider
	check func(context.Context) error
}

func providerCheck(ctx context.Context, deps *AgentDeps, pv store.Provider) func(context.Context) error {
	if b, _ := ctx.Value(managementRoute{}).(*store.ManagementBinding); b != nil {
		return func(ctx context.Context) error { return b.Provider(ctx, deps.AgentConfigs.Database(), pv) }
	}
	if owner, _ := ctx.Value(imOwnerKey{}).(string); owner != "" {
		return func(ctx context.Context) error { return deps.IM.ReserveProvider(ctx, owner, pv) }
	}
	return nil
}

func restrictProvider(ctx context.Context, deps *AgentDeps, pv store.Provider, p agents.ModelProvider) agents.ModelProvider {
	if check := providerCheck(ctx, deps, pv); p != nil && check != nil {
		return policyProvider{p, check}
	}
	return p
}

func (p policyProvider) Model(name string) (agents.Model, error) {
	m, err := p.ModelProvider.Model(name)
	if err != nil || m == nil {
		return m, err
	}
	return policyModel{m, p.check}, nil
}

type policyModel struct {
	agents.Model
	check func(context.Context) error
}

func (m policyModel) Respond(ctx context.Context, req agents.ModelRequest) (*agents.ModelResponse, error) {
	if err := m.check(ctx); err != nil {
		return nil, err
	}
	return m.Model.Respond(ctx, req)
}

func (m policyModel) StreamResponse(ctx context.Context, req agents.ModelRequest) iter.Seq2[*agents.ResponseStreamEvent, error] {
	return func(yield func(*agents.ResponseStreamEvent, error) bool) {
		if err := m.check(ctx); err != nil {
			yield(nil, err)
			return
		}
		m.Model.StreamResponse(ctx, req)(yield)
	}
}
