package bridge

import (
	"context"
	"fmt"
	"iter"
	"maps"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/providers"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// How an agent config reaches its model: the provider row it names, the key
// that unlocks it, and the retry and fallback decorators around it.

// AgentProvider loads the endpoint an agent reaches its model through. An
// empty provider_id yields the ZERO provider (keyless openai, which fails
// pre-flight — decisions §5.30).
func AgentProvider(ctx context.Context, deps *AgentDeps, ac *store.AgentConfig) (store.Provider, error) {
	if ac.ProviderID == "" {
		return store.Provider{}, nil
	}
	pv, err := deps.Providers.Get(ctx, ac.ProviderID)
	if err != nil {
		return store.Provider{}, fmt.Errorf("agent %q: provider %s: %w", ac.Name, ac.ProviderID, err)
	}
	// Re-checked at run time — decisions §5.29.
	if !store.RefVisible(pv.Scope, pv.OwnerID, ac.Scope, ac.OwnerID) {
		return store.Provider{}, fmt.Errorf("agent %q: provider %s is out of the agent's scope — repoint the agent", ac.Name, ac.ProviderID)
	}
	return *pv, nil
}

// resolveProvider builds the agent's model provider with retry and fallback
// decorators. A provider without credentials resolves to nil.
func resolveProvider(ctx context.Context, deps *AgentDeps, ac *store.AgentConfig, spec *AgentSpec) (agents.ModelProvider, string, error) {
	pv, err := AgentProvider(ctx, deps, ac)
	if err != nil {
		return nil, "", err
	}
	provider, def, err := buildProvider(ctx, deps, ac, pv)
	if err != nil {
		return nil, "", err
	}
	if provider == nil {
		return nil, def.Type, nil
	}
	if ac.Resilience.RetryEnabled {
		policy := spec.RetryPolicy
		policy.RetryIf, policy.RetryAfter = def.RetryIf, def.RetryAfter
		provider = agents.NewRetryProvider(provider, policy)
	}
	// An entry without provider_id names an endpoint, resolved here.
	if len(ac.Resilience.FallbackModels) > 0 {
		fallbacks, err := fallbackProviders(ctx, deps, ac, ac.Resilience.FallbackModels)
		if err != nil {
			return nil, "", err
		}
		provider = agents.NewFallbackProvider(provider, fallbacks...)
	}
	// Outermost: every model, fallbacks included, resolves attachment sentinels
	// (attachment_hydrate.go).
	provider = hydrateAttachments(provider, deps.Attachments, func(ctx context.Context) string {
		return deps.SettingReader.S3Config(ctx).PublicBaseURL
	})
	return provider, def.Type, nil
}

// buildProvider turns a provider row into a model provider; nil (no error)
// when the row reaches no credential.
func buildProvider(ctx context.Context, deps *AgentDeps, ac *store.AgentConfig, pv store.Provider) (agents.ModelProvider, providers.Def, error) {
	if err := providers.Validate(&pv); err != nil {
		return nil, providers.Def{}, fmt.Errorf("agent %q: %w", ac.Name, err)
	}
	def, err := providers.DefFor(pv.Type)
	if err != nil {
		return nil, providers.Def{}, err // unreachable after validation; fail loud, never default
	}
	if def.Type == providers.TypeSystemOne {
		return nil, def, fmt.Errorf("only decision agents can use System One")
	}
	apiKey := pv.APIKey
	var chatgptCreds *providers.ChatGPTCredentials
	if pv.AuthMode == providers.AuthModeChatGPTLogin {
		if creds, err := deps.ChatGPTOAuth.GetCredentials(ctx, pv.ID); err == nil {
			apiKey = creds.AccessToken
			chatgptCreds = creds
		} else {
			logging.Ctx(ctx).Warn("ChatGPT OAuth token unavailable, falling back to api_key", "error", err)
		}
	}
	if apiKey == "" {
		return nil, def, nil
	}
	baseURL := pv.BaseURL
	// The belt to validation's braces: the OAuth token never rides to a custom
	// base_url.
	if chatgptCreds != nil {
		baseURL = providers.ChatGPTBaseURL
	}
	return def.BuildForProvider(pv.ID, apiKey, baseURL, chatgptCreds), def, nil
}

// fallbackProviders resolves each fallback entry to a keyed provider the agent
// may reference, pinned to the entry's model; an entry that resolves to no
// such provider fails the build — decisions §5.69.
func fallbackProviders(ctx context.Context, deps *AgentDeps, ac *store.AgentConfig, entries []store.FallbackModel) ([]agents.ModelProvider, error) {
	fallbacks := make([]agents.ModelProvider, 0, len(entries))
	for i, e := range entries {
		pv, err := fallbackProvider(ctx, deps, ac, i, e)
		if err != nil {
			return nil, err
		}
		fp, _, err := buildProvider(ctx, deps, ac, pv)
		if err != nil {
			return nil, fmt.Errorf("fallback_models[%d]: %w", i, err)
		}
		if fp == nil {
			return nil, fmt.Errorf("agent %q: fallback_models[%d]: provider %q reaches no API key", ac.Name, i, pv.Name)
		}
		if e.Model != "" {
			fp = fixedModelProvider{inner: fp, model: e.Model}
		}
		fallbacks = append(fallbacks, fp)
	}
	return fallbacks, nil
}

// fallbackProvider loads the entry's provider row by id, re-checking the
// reference rule like the primary; an endpoint entry resolves to the first
// provider the agent may reference at it.
func fallbackProvider(ctx context.Context, deps *AgentDeps, ac *store.AgentConfig, i int, e store.FallbackModel) (store.Provider, error) {
	if e.ProviderID != "" {
		pv, err := deps.Providers.Get(ctx, e.ProviderID)
		if err != nil {
			return store.Provider{}, fmt.Errorf("agent %q: fallback_models[%d]: provider %s: %w", ac.Name, i, e.ProviderID, err)
		}
		if !store.RefVisible(pv.Scope, pv.OwnerID, ac.Scope, ac.OwnerID) {
			return store.Provider{}, fmt.Errorf("agent %q: fallback_models[%d]: provider %s is out of the agent's scope — repoint the entry", ac.Name, i, e.ProviderID)
		}
		return *pv, nil
	}
	if _, err := providers.DefFor(e.ProviderType); err != nil {
		return store.Provider{}, fmt.Errorf("agent %q: fallback_models[%d]: %w — reselect a provider by ID", ac.Name, i, err)
	}
	rows, err := deps.Providers.List(ctx)
	if err != nil {
		return store.Provider{}, fmt.Errorf("agent %q: fallback_models[%d]: %w", ac.Name, i, err)
	}
	for _, pv := range rows {
		if providers.SameEndpoint(pv.Type, pv.BaseURL, e.ProviderType, e.BaseURL) && store.RefVisible(pv.Scope, pv.OwnerID, ac.Scope, ac.OwnerID) {
			logging.Ctx(ctx).Warn("fallback entry names an endpoint, not a provider; re-save the agent with provider_id",
				"agent", ac.Name, "index", i, "provider", pv.Name)
			return pv, nil
		}
	}
	return store.Provider{}, fmt.Errorf("agent %q: fallback_models[%d]: no provider at %s %s the agent may reference — add one under Providers and re-save the entry with provider_id",
		ac.Name, i, providers.NormalizeType(e.ProviderType), e.BaseURL)
}

// fixedModelProvider pins a provider to one model name (FallbackProvider asks
// every fallback for the PRIMARY's).
type fixedModelProvider struct {
	inner agents.ModelProvider
	model string
}

func (f fixedModelProvider) Model(string) (agents.Model, error) {
	m, err := f.inner.Model(f.model)
	if err != nil || m == nil {
		return m, err
	}
	return fixedModel{inner: m}, nil
}

type fixedModel struct{ inner agents.Model }

// A body override applies to the primary and unpinned fallbacks only.
// Other attempts and the generation trace share the caller's settings.
func fixedModelRequest(req agents.ModelRequest) agents.ModelRequest {
	if req.Settings != nil {
		if _, ok := req.Settings.ExtraBody["model"]; ok {
			settings := *req.Settings
			settings.ExtraBody = maps.Clone(settings.ExtraBody)
			delete(settings.ExtraBody, "model")
			req.Settings = &settings
		}
	}
	return req
}

func (m fixedModel) Respond(ctx context.Context, req agents.ModelRequest) (*agents.ModelResponse, error) {
	return m.inner.Respond(ctx, fixedModelRequest(req))
}

func (m fixedModel) StreamResponse(ctx context.Context, req agents.ModelRequest) iter.Seq2[*agents.ResponseStreamEvent, error] {
	return m.inner.StreamResponse(ctx, fixedModelRequest(req))
}
