package bridge

import (
	"context"
	"strings"
	"testing"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func TestFallbackProvidersResolveByID(t *testing.T) {
	ctx := context.Background()
	db := testdb.New(t)
	providers := store.NewProviderStore(db)
	runner := testRunner(ctx, t, db)
	deps := runner.Deps
	mk := func(name, typ, baseURL, key, scope, owner string) *store.Provider {
		t.Helper()
		pv := &store.Provider{Name: name, Type: typ, BaseURL: baseURL, APIKey: key, Scope: scope, OwnerID: owner}
		if err := providers.Create(ctx, pv); err != nil {
			t.Fatal(err)
		}
		return pv
	}
	primary := mk("primary", "openai", "", "sk-p", store.ScopePrivate, store.LocalUserID)
	keyed := mk("chat", "chat_completions", "", "sk-a", store.ScopeGlobal, store.LocalUserID)
	foreign := mk("theirs", "openai", "https://x.example/v1", "sk-x", store.ScopePrivate, store.NewID())
	keyless := mk("keyless", "openai", "https://k.example/v1", "", store.ScopeGlobal, store.LocalUserID)
	ac := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "a", Model: "m", ProviderID: primary.ID, Scope: store.ScopePrivate}

	resolve := func(entries ...store.FallbackModel) error {
		t.Helper()
		ac.Resilience.FallbackModels = entries
		spec, err := DecodeAgentSpec(ac)
		if err != nil {
			return err
		}
		_, _, err = resolveProvider(ctx, deps, ac, spec)
		return err
	}
	if err := resolve(store.FallbackModel{ProviderID: keyed.ID, Model: "deepseek-flash"}); err != nil {
		t.Fatalf("a visible keyed provider: %v", err)
	}
	if err := resolve(store.FallbackModel{ProviderID: foreign.ID}); err == nil || !strings.Contains(err.Error(), "scope") {
		t.Fatalf("another user's private provider = %v, want a scope refusal", err)
	}
	if err := resolve(store.FallbackModel{ProviderID: store.NewID()}); err == nil || !strings.Contains(err.Error(), "fallback_models[0]") {
		t.Fatalf("a provider that does not exist = %v, want a loud failure", err)
	}
	if err := resolve(store.FallbackModel{ProviderID: keyless.ID}); err == nil || !strings.Contains(err.Error(), "no API key") {
		t.Fatalf("a keyless provider = %v, want a refusal", err)
	}
	if err := resolve(store.FallbackModel{Model: "gpt-x"}); err == nil {
		t.Fatal("accepted a fallback without a provider ID")
	}
	// Old rows retain their type. Neither a primary nor a fallback may
	// silently reuse those credentials on a default provider.
	old := mk("old", "anthropic", "", "sk-legacy", store.ScopeGlobal, store.LocalUserID)
	if err := resolve(store.FallbackModel{ProviderID: old.ID}); err == nil || !strings.Contains(err.Error(), "unknown provider") {
		t.Fatalf("removed fallback: %v", err)
	}
	ac.ProviderID = old.ID
	if err := resolve(); err == nil || !strings.Contains(err.Error(), "edit the provider") {
		t.Fatalf("removed primary: %v", err)
	}
}
