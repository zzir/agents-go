package bridge

import (
	"context"
	"strings"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

// The agent scope is writable only when the config allows it AND the owner
// may edit the agent; then every write waits for approval. Session memory is
// always the first, writable, approval-free scope.
func TestMemoryScopesFollowTheEditRule(t *testing.T) {
	owner, other := store.NewID(), store.NewID()
	private := &BuildResult{Config: store.AgentConfig{Memory: store.MemoryGroup{Tools: true, AgentWrite: true}, Scope: store.ScopePrivate, OwnerID: owner}}
	global := &BuildResult{Config: store.AgentConfig{Memory: store.MemoryGroup{Tools: true, AgentWrite: true}, Scope: store.ScopeGlobal, OwnerID: owner}}
	off := &BuildResult{Config: store.AgentConfig{Memory: store.MemoryGroup{Tools: true}, Scope: store.ScopePrivate, OwnerID: owner}}
	cases := []struct {
		name     string
		built    *BuildResult
		caller   string
		admin    bool
		writable bool
	}{
		{"owner of a private agent", private, owner, false, true},
		{"another member on a private agent", private, other, false, false},
		{"admin on a private agent", private, other, true, false},
		{"owner of a global agent", global, owner, false, true},
		{"member on a global agent", global, other, false, false},
		{"admin on a global agent", global, other, true, true},
		{"agent writes off", off, owner, false, false},
	}
	for _, c := range cases {
		specs := memoryScopes(c.built, c.caller, c.admin)
		if len(specs) != 2 || specs[0].Name != "session" || !specs[0].Writable || specs[0].Approve {
			t.Fatalf("%s: session spec = %+v", c.name, specs[0])
		}
		agent := specs[1]
		if agent.Name != "agent" || agent.Writable != c.writable || agent.Approve != c.writable {
			t.Fatalf("%s: agent spec = %+v, want writable=%v", c.name, agent, c.writable)
		}
		if !c.writable && agent.Describe == "" {
			t.Fatalf("%s: a read-only scope says why", c.name)
		}
	}
}

// The person's own memory is offered only when the config allows it and the
// run has an owner; then every write waits for approval.
func TestMemoryScopesOfferUserMemoryOnlyWhenAllowed(t *testing.T) {
	owner := store.NewID()
	on := &BuildResult{Config: store.AgentConfig{Memory: store.MemoryGroup{Tools: true, UserWrite: true}, OwnerID: store.NewID()}}
	off := &BuildResult{Config: store.AgentConfig{Memory: store.MemoryGroup{Tools: true}, OwnerID: owner}}
	specs := memoryScopes(on, owner, false)
	if len(specs) != 3 || specs[2].Name != "user" || !specs[2].Writable || !specs[2].Approve {
		t.Fatalf("allowed: %+v", specs)
	}
	if specs := memoryScopes(on, "", false); len(specs) != 2 {
		t.Fatalf("a run with no owner: %+v", specs)
	}
	if specs := memoryScopes(off, owner, false); len(specs) != 2 {
		t.Fatalf("not allowed: %+v", specs)
	}
}

// A person's memory rides in the instructions of their own runs, under a
// heading of its own, and in nobody else's.
func TestUserMemoryIsInjectedForItsOwnerOnly(t *testing.T) {
	ctx := context.Background()
	deps := testRunner(ctx, t, testdb.New(t)).Deps
	alice, bob := store.NewID(), store.NewID()
	for _, m := range []*store.Memory{
		{ScopeKind: store.MemoryScopeGlobal, Key: "house", Content: "Cite sources.", WrittenBy: store.MemoryWrittenByUser},
		{ScopeKind: store.MemoryScopeUser, ScopeID: alice, Key: "language", Content: "Reply in Chinese.", WrittenBy: store.MemoryWrittenByUser},
	} {
		if err := deps.Memories.Upsert(ctx, m, nil); err != nil {
			t.Fatal(err)
		}
	}
	layer := func(ownerID string) (string, int) {
		t.Helper()
		agent := &agents.Agent{Name: "a"}
		var prof store.PromptProfile
		ac := &store.AgentConfig{Name: "a", Behavior: store.BehaviorGroup{OverrideSystemPrompt: true}}
		layerInstructions(ctx, deps, agent, ac, ownerID, &prof)
		text, err := agent.Instructions(ctx, nil, agent)
		if err != nil {
			t.Fatal(err)
		}
		return text, prof.MemoryChars
	}
	const shared, own = "## Memories\n- **house**: Cite sources.\n", "## About this user\n- **language**: Reply in Chinese.\n"
	if text, n := layer(alice); !strings.Contains(text, shared+"\n"+own) || n != len(shared)+1+len(own) {
		t.Fatalf("alice's run: %q (%d chars measured)", text, n)
	}
	for _, other := range []string{bob, ""} {
		if text, _ := layer(other); !strings.Contains(text, shared) || strings.Contains(text, "About this user") {
			t.Fatalf("owner %q: %q", other, text)
		}
	}
}
