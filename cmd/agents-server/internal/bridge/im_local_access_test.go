package bridge

import (
	"errors"
	"strings"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

// A tool can be discovered before an admin loses their role and invoked
// after the installation is re-enabled. Its original grant must stay dead.
func TestIMLocalToolsAfterOwnerDemotion(t *testing.T) {
	ctx := t.Context()
	r, _, _, configs := newTaskTestRunner(t)
	st := r.Deps
	admin := func(email string) string {
		t.Helper()
		u, err := st.Users.ResolveOAuthLogin(ctx, store.OAuthIdentity{Provider: "test", Subject: email, Email: email}, email)
		if err != nil {
			t.Fatal(err)
		}
		return u.ID
	}
	owner := admin("owner@example.test")
	ac := &store.AgentConfig{Name: "team", OwnerID: admin("other@example.test"), Scope: store.ScopeGlobal,
		Model: "gpt-test", ProviderID: testProvider(t, r.db, "mock", "test", "https://example.invalid"),
		Memory: store.MemoryGroup{Tools: true, AgentWrite: true, UserWrite: true}, Session: store.SessionGroup{SessionTools: true}}
	if err := configs.Create(ctx, ac); err != nil {
		t.Fatal(err)
	}
	a := &store.IMAccount{Name: "reader", OwnerID: owner, AgentConfigID: ac.ID, Enabled: true, BotToken: "bot", AppToken: "app"}
	if err := testdb.CreateIMAccount(ctx, st.IM, a, "********"); err != nil {
		t.Fatal(err)
	}
	a.TeamID, a.AppID, a.BotID, a.BotUserID = "T", "A", "B", "UB"
	if err := st.IM.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	sess, _ := attachIMThread(t, r, a, &store.IMInbound{AccountID: a.ID, Version: a.Version, EventType: "message",
		TS: "10.0", ThreadTS: "10.0", ChannelID: "D1", UserID: "U1", DM: true}, "")
	run := &store.IMRun{ID: store.NewID(), AccountID: a.ID, Version: a.Version, SessionID: sess.ID, SessionGen: sess.Gen, AgentConfigID: ac.ID}
	if err := st.IM.StartLocal(ctx, run); err != nil {
		t.Fatal(err)
	}
	im, err := r.execution(ctx, sess, run.ID, ac.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	built, err := r.buildForRun(ctx, ac.ID, "", false, owner, im)
	if err != nil {
		t.Fatal(err)
	}
	defer built.Release()
	tc := &agents.ToolContext{RunContext: agents.NewRunContext(sess.ID), Agent: built.Agent}
	read := toolNamed(t, built.Agent.Tools, "memory_view")
	mounts, err := read.OnInvoke(ctx, tc, `{"path":""}`)
	text, _ := mounts.ModelOutput().(string)
	if err != nil || !strings.Contains(text, "chat/") || strings.Contains(text, "user/") || strings.Contains(text, "agent/") || strings.Contains(text, "global/") {
		t.Fatalf("unexpected IM mounts: %s, %v", text, err)
	}
	if err := r.previewMemory(ctx, sess.ID, ac.ID, &memoryReview{Tool: "memory_write", Args: `{"path":"agent/index","text":"mine"}`}); !errors.Is(err, store.ErrMemoryForbidden) {
		t.Fatalf("the owner's admin role granted edits on another user's agent: %v", err)
	}
	if err := st.Users.Patch(ctx, owner, store.UserPatch{Role: new(store.RoleMember)}); err != nil {
		t.Fatal(err)
	}
	next, err := st.IM.GetAccount(ctx, a.ID)
	if err != nil || next.Enabled || next.Verified || next.Version <= a.Version {
		t.Fatalf("owner demotion did not revoke the installation: %v", err)
	}
	if _, err := r.imAccess(ctx, sess); !errors.Is(err, store.ErrIMAccess) {
		t.Fatalf("demoted owner still has run access: %v", err)
	}
	if err := st.Users.Patch(ctx, owner, store.UserPatch{Role: new(store.RoleAdmin)}); err != nil {
		t.Fatal(err)
	}
	next.Enabled, next.BotToken, next.AppToken = true, "********", "********"
	if err := st.IM.SaveAccount(ctx, next, "********"); err != nil {
		t.Fatal(err)
	}
	if err := st.IM.Verify(ctx, next); err != nil {
		t.Fatal(err)
	}
	if _, err := r.imAccess(ctx, sess); err != nil {
		t.Fatal("new access should work", err)
	}
	if _, err := r.execution(ctx, sess, run.ID, ac.ID, ""); !errors.Is(err, store.ErrIMAccess) {
		t.Fatalf("old run reused new permissions: %v", err)
	}
	for name, args := range map[string]string{
		"memory_view": `{"path":"chat/"}`, "memory_write": `{"path":"chat/index","text":"late"}`,
		"history_search": `{"query":""}`, "session_list": `{"query":""}`,
	} {
		if _, err := toolNamed(t, built.Agent.Tools, name).OnInvoke(ctx, tc, args); !errors.Is(err, store.ErrIMAccess) {
			t.Fatalf("stale %s after re-enable: %v", name, err)
		}
	}
}
