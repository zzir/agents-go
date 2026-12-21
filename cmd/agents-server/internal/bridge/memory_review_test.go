package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func TestMemoryUsesOnlyInstalledReaders(t *testing.T) {
	ctx := context.Background()
	r := testRunner(ctx, t, testdb.New(t))
	owner := store.LocalUserID
	if _, err := r.Deps.Users.EnsureLocalUser(ctx); err != nil {
		t.Fatal(err)
	}
	add := func(name string, targets ...string) *store.AgentConfig {
		a := &store.AgentConfig{OwnerID: owner, Name: name, Model: "gpt-test", Memory: store.MemoryGroup{Tools: true}, Handoffs: targets}
		if err := r.Deps.AgentConfigs.Create(ctx, a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	target := add("target")
	a := add("entry", target.ID)
	put := func(key, text string) {
		if err := r.Deps.Memories.Upsert(ctx, &store.Memory{ScopeKind: "user", ScopeID: owner, Key: key, Content: text, WrittenBy: "user"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	put("z.md", "old body")
	put("a.md", "early body")
	put("MEMORY.md", "short index")
	check := func(agent *agents.Agent, reader bool) {
		t.Helper()
		text, err := agent.Instructions(ctx, nil, agent)
		if err != nil || !strings.Contains(text, "short index") || strings.Count(text, "user/MEMORY.md") != 1 ||
			strings.Index(text, "user/a.md") >= strings.Index(text, "user/z.md") || strings.Contains(text, "old body") == reader {
			t.Fatalf("reader=%v: %v %q", reader, err, text)
		}
	}
	for _, bg := range []bool{false, true} {
		built, err := r.buildFullAgent(ctx, a.ID, "", bg, owner)
		if err != nil {
			t.Fatal(err)
		}
		check(built.Agent, !bg)
		check(built.Agent.Handoffs[0].Target, false)
		if len(built.Profile.MemoryLayers) != 1 || built.Profile.MemoryLayers[0].Indexed == bg {
			t.Fatal(built.Profile)
		}
		built.Release()
	}
	for i := range 103 {
		body := "small"
		if i < 9 {
			body = strings.Repeat("x", 64<<10)
		}
		put(fmt.Sprintf("docs/%03d", i), body)
	}
	for _, reader := range []bool{true, false} {
		text, layers, err := memoryInstructions(ctx, r.Deps.Memories, a.ID, owner, reader, nil)
		if err != nil || layers[0].Omitted == 0 || !strings.Contains(text, "omitted") || strings.Contains(text, "memory_view") != reader || len(text) > maxBodyBytes+maxDirectoryBytes {
			t.Fatalf("reader=%v len=%d layers=%+v err=%v", reader, len(text), layers, err)
		}
	}
}

func TestMemoryPreviewSurvivesPartialDecisionsAndRejectsStaleFiles(t *testing.T) {
	ctx := context.Background()
	r := testRunner(ctx, t, testdb.New(t))
	if _, err := r.Deps.Users.EnsureLocalUser(ctx); err != nil {
		t.Fatal(err)
	}
	sess := &store.Session{ID: store.NewID(), OwnerID: store.LocalUserID, Name: "notes"}
	if err := r.Deps.Sessions.Create(ctx, sess); err != nil {
		t.Fatal(err)
	}
	sc := store.MemoryScope{Kind: "user", ID: sess.OwnerID}
	put := func(key, text string) {
		t.Helper()
		if err := r.Deps.Memories.Upsert(ctx, &store.Memory{ScopeKind: sc.Kind, ScopeID: sc.ID, Key: key, Content: text, WrittenBy: "user"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	put("dir/a", "first")
	put("note", "old")
	calls := []*agents.ToolApprovalItem{
		{ToolName: "memory_edit", CallID: "edit", Arguments: `{"path":"user/note","old_text":"old","new_text":"new"}`},
		{ToolName: "memory_delete", CallID: "delete", Arguments: `{"path":"user/dir/"}`},
		{ToolName: "memory_write", CallID: "write", Arguments: `{"path":"user/fresh","text":"mine"}`},
		{ToolName: "memory_append", CallID: "append", Arguments: `{"path":"user/append","text":"ok"}`},
		{ToolName: "memory_move", CallID: "move", Arguments: `{"path":"user/dir/a","to":"user/moved"}`},
	}
	res := &agents.RunResult{State: pausedState(t), Interruptions: calls}
	reviews, err := r.prepareReviews(ctx, res, sess.ID, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if p := reviews.preview("edit"); p.Before != "old" || p.After != "new" {
		t.Fatalf("edit: %+v", p)
	}
	if p := reviews.preview("delete"); len(p.Paths) != 1 || p.Paths[0] != "user/dir/a" {
		t.Fatalf("delete: %+v", p)
	}
	if p := reviews.preview("move"); p.Destination != "user/moved" {
		t.Fatal(p)
	}
	put("dir/b", "second")
	put("note", "old changed")
	put("fresh", "theirs")
	put("moved", "no overwrite")
	res.Interruptions = calls[1:]
	built := &BuildResult{Config: store.AgentConfig{Memory: store.MemoryGroup{Tools: true, UserWrite: true}}}
	if err := json.Unmarshal(res.State.Extra[reviewKey], &built.memoryReviews); err != nil {
		t.Fatal(err)
	}
	built.memoryReviews, err = r.prepareReviews(ctx, res, sess.ID, "", built.memoryReviews)
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range calls {
		if !perCallApprovals[call.ToolName] {
			t.Fatal(call.ToolName)
		}
		for _, tool := range r.memoryTools(ctx, sess.OwnerID, built) {
			if tool.Name != call.ToolName {
				continue
			}
			tc := &agents.ToolContext{RunContext: &agents.RunContext{Context: sess.ID}, ToolCallID: call.CallID}
			if _, err := tool.OnInvoke(ctx, tc, call.Arguments); err != nil {
				t.Fatalf("%s: %v", tool.Name, err)
			}
		}
	}
	for k, want := range map[string]string{"dir/a": "first", "dir/b": "second", "note": "old changed", "fresh": "theirs", "append": "ok", "moved": "no overwrite"} {
		got, err := r.Deps.Memories.GetByKey(ctx, sc, k)
		if err != nil || got.Content != want {
			t.Fatalf("%q: %v, %v", k, got, err)
		}
	}
}
