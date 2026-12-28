package memory_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/memory"
	"github.com/zzir/agents-go/agents/memory/memorytest"
	"github.com/zzir/agents-go/internal/agentstest"
)

var (
	sessionScope = memory.Scope{Kind: "session", ID: "s1"}
	agentScope   = memory.Scope{Kind: "agent", ID: "a1"}
)

func specs() []memory.ScopeSpec {
	return []memory.ScopeSpec{
		{Scope: sessionScope, Name: "session", Writable: true, Describe: "this conversation's working notes.", MaxBytes: 64, MaxKeys: 2},
		{Scope: agentScope, Name: "agent", Writable: true, Approve: true, Describe: "what future conversations should know."},
		{Scope: memory.Scope{Kind: "global"}, Name: "global", Describe: "shared by every agent."},
	}
}

func toolOutputs(res *agents.RunResult) []string {
	var out []string
	for _, it := range res.NewItems {
		if it.Kind == agents.ItemToolCallOutput {
			out = append(out, fmt.Sprint(it.Output))
		}
	}
	return out
}

func call(name, id, args string) agentstest.Turn {
	return agentstest.Turn{Items: []agents.OutputItem{agentstest.FunctionCallItem("fc_"+id, name, id, args)}}
}

// The model writes, appends, lists, reads a line range and searches its
// session memory; the store holds what it wrote.
func TestMemoryToolsRoundTrip(t *testing.T) {
	ctx := context.Background()
	store := memory.NewInMemoryStore()
	model := agentstest.NewFakeModel(
		call("memory_write", "c1", `{"path":"session/plan.md","text":"one\ntwo"}`),
		call("memory_append", "c2", `{"path":"session/plan.md","text":"\nthree"}`),
		call("memory_view", "c3", `{"path":"session/"}`),
		call("memory_view", "c4", `{"path":"session/plan.md","start_line":2,"end_line":-1,"offset":0,"limit":0}`),
		call("memory_search", "c5", `{"path":"session/","query":"TWO","max_files":0,"max_matches_per_file":0}`),
		call("memory_view", "c6", `{"path":"session/nope","start_line":0,"end_line":0,"offset":0,"limit":0}`),
		agentstest.Turn{Items: []agents.OutputItem{agentstest.MessageItem("m", "done")}},
	)
	agent := &agents.Agent{Name: "a", ModelImpl: model, Tools: memory.Tools(specs(), memory.Static(store))}
	res, err := agents.RunSync(ctx, agent, "go", agents.RunOptions{Exec: agents.ExecOptions{MaxTurns: 10}})
	if err != nil {
		t.Fatal(err)
	}
	outs := toolOutputs(res)
	if len(outs) != 6 {
		t.Fatalf("outputs = %d: %q", len(outs), outs)
	}
	if !strings.HasPrefix(outs[0], "Wrote session/plan.md") {
		t.Fatalf("write: %q", outs[0])
	}
	if !strings.HasPrefix(outs[1], "Appended to session/plan.md") {
		t.Fatalf("append: %q", outs[1])
	}
	if !strings.Contains(outs[2], "session/plan.md (13 bytes)") {
		t.Fatalf("list: %q", outs[2])
	}
	if outs[3] != "Lines 2-3 of 3:\n2: two\n3: three" {
		t.Fatalf("read range: %q", outs[3])
	}
	if !strings.Contains(outs[4], "plan.md:\n  2: two") {
		t.Fatalf("search: %q", outs[4])
	}
	if outs[5] != `No memory at "session/nope".` {
		t.Fatalf("missing: %q", outs[5])
	}
	if text, _ := store.Read(ctx, sessionScope, "plan.md"); text != "one\ntwo\nthree" {
		t.Fatalf("stored = %q", text)
	}
}

func TestMemoryToolsDescribeMountsOnce(t *testing.T) {
	tools := memory.Tools(specs(), memory.Static(memory.NewInMemoryStore()))
	var view string
	for _, tool := range tools {
		if tool.Name == "memory_view" {
			view = tool.Description
		} else if strings.Contains(tool.Description, "Mounts:") {
			t.Errorf("%s repeats the mount list", tool.Name)
		}
	}
	for _, want := range []string{
		"session/ this conversation's working notes.",
		"agent/ what future conversations should know. Changes need approval.",
		"global/ shared by every agent. Read-only.",
	} {
		if strings.Count(view, want) != 1 {
			t.Errorf("memory_view should include %q once, got %q", want, view)
		}
	}
}

// Writes obey the scope: read-only scopes refuse, limits refuse, and only
// an Approve scope asks for approval.
func TestMemoryToolsScopeRules(t *testing.T) {
	ctx := context.Background()
	store := memory.NewInMemoryStore()
	model := agentstest.NewFakeModel(
		call("memory_write", "c1", `{"path":"global/k","text":"x"}`),
		call("memory_write", "c2", `{"path":"nowhere/k","text":"x"}`),
		call("memory_write", "c3", `{"path":"session/../k","text":"x"}`),
		call("memory_write", "c4", `{"path":"session/big","text":"`+strings.Repeat("x", 65)+`"}`),
		call("memory_write", "c5", `{"path":"session/a","text":"x"}`),
		call("memory_write", "c6", `{"path":"session/b","text":"x"}`),
		call("memory_write", "c7", `{"path":"session/c","text":"x"}`),
		agentstest.Turn{Items: []agents.OutputItem{agentstest.MessageItem("m", "done")}},
	)
	tools := memory.Tools(specs(), memory.Static(store))
	agent := &agents.Agent{Name: "a", ModelImpl: model, Tools: tools}
	res, err := agents.RunSync(ctx, agent, "go", agents.RunOptions{Exec: agents.ExecOptions{MaxTurns: 10}})
	if err != nil {
		t.Fatal(err)
	}
	outs := toolOutputs(res)
	want := []string{"global/ is read-only for you", `No memory scope "nowhere"`, "empty, . or .. segment", "limit 64", "Wrote session/a", "Wrote session/b", "already holds 2 files"}
	for i, w := range want {
		if !strings.Contains(outs[i], w) {
			t.Fatalf("output %d = %q, want it to contain %q", i, outs[i], w)
		}
	}

	var write *agents.Tool
	for _, tool := range tools {
		if tool.Name == "memory_write" {
			write = tool
		}
		if tool.Name == "memory_view" || tool.Name == "memory_search" {
			if !tool.ReadOnly {
				t.Fatalf("%s must be read-only", tool.Name)
			}
		}
	}
	for args, want := range map[string]bool{
		`{"path":"agent/k","text":"x"}`:            true,
		`{"path":"session/k","text":"x"}`:          false,
		`{"scope":"agent","key":"old","text":"x"}`: false,
		`{"path":"global/k","text":"x"}`:           false,
		`not json`:                                 false,
	} {
		got, err := write.NeedsApprovalFunc(ctx, nil, args, "c")
		if err != nil || got != want {
			t.Fatalf("NeedsApproval(%s) = %v, %v; want %v", args, got, err, want)
		}
	}
}

func TestValidKey(t *testing.T) {
	for _, ok := range []string{"plan.md", "findings/auth.md", "a b", "日本語"} {
		if err := memory.ValidKey(ok); err != nil {
			t.Errorf("ValidKey(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"", "/abs", "a//b", "./x", "a/../b", "x\ny", strings.Repeat("k", 201)} {
		if err := memory.ValidKey(bad); err == nil {
			t.Errorf("ValidKey(%q) accepted", bad)
		}
	}
}

func TestSnapshotFitsThenLists(t *testing.T) {
	ctx := context.Background()
	store := memory.NewInMemoryStore()
	_ = store.Write(ctx, sessionScope, "b.md", "bee")
	_ = store.Write(ctx, sessionScope, "a.md", "ay")
	_ = store.Write(ctx, sessionScope, "c.md", strings.Repeat("c", 100))

	whole, err := memory.Snapshot(ctx, store, sessionScope, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(whole, "## a.md\nay\n\n## b.md\nbee\n\n## c.md\n") || strings.Contains(whole, "Not shown") {
		t.Fatalf("whole = %q", whole)
	}
	cut, err := memory.Snapshot(ctx, store, sessionScope, 100)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cut, "## a.md\nay") || !strings.Contains(cut, "Not shown (read with memory_view)\n- c.md (100 bytes)") || len(cut) > 100 {
		t.Fatalf("cut = %q (%d bytes)", cut, len(cut))
	}
	empty, err := memory.Snapshot(ctx, store, agentScope, 0)
	if err != nil || empty != "" {
		t.Fatalf("empty = %q, %v", empty, err)
	}
}

// The list of what was not shown counts against the bound too: a hundred
// long keys never push the snapshot past maxChars.
func TestSnapshotNeverExceedsTheBound(t *testing.T) {
	ctx := context.Background()
	store := memory.NewInMemoryStore()
	for i := range 100 {
		key := fmt.Sprintf("%03d-%s.md", i, strings.Repeat("k", 190))
		if err := store.Write(ctx, sessionScope, key, strings.Repeat("x", 500)); err != nil {
			t.Fatal(err)
		}
	}
	for _, bound := range []int{20_000, 2_000, 200, 30} {
		snap, err := memory.Snapshot(ctx, store, sessionScope, bound)
		if err != nil {
			t.Fatal(err)
		}
		if len(snap) > bound {
			t.Fatalf("bound %d: snapshot is %d bytes", bound, len(snap))
		}
		if bound >= 200 && !strings.Contains(snap, " more") {
			t.Fatalf("bound %d: the cut list says how many were left out: %q", bound, snap[len(snap)-60:])
		}
	}
}

// A read is a bounded window even over one enormous line, and a search
// match never returns the whole line.
func TestMemoryReadAndSearchAreBounded(t *testing.T) {
	ctx := context.Background()
	store := memory.NewInMemoryStore()
	long := strings.Repeat("x", 30_000) + "needle" + strings.Repeat("y", 30_000)
	if err := store.Write(ctx, sessionScope, "big.md", long); err != nil {
		t.Fatal(err)
	}
	model := agentstest.NewFakeModel(
		call("memory_view", "c1", `{"path":"session/big.md","start_line":0,"end_line":0,"offset":0,"limit":0}`),
		call("memory_view", "c2", `{"path":"session/big.md","start_line":0,"end_line":0,"offset":20000,"limit":100}`),
		call("memory_search", "c3", `{"path":"session/","query":"needle","max_files":0,"max_matches_per_file":0}`),
		agentstest.Turn{Items: []agents.OutputItem{agentstest.MessageItem("m", "done")}},
	)
	specs := []memory.ScopeSpec{{Scope: sessionScope, Name: "session", Writable: true, Describe: "notes."}}
	agent := &agents.Agent{Name: "a", ModelImpl: model, Tools: memory.Tools(specs, memory.Static(store))}
	res, err := agents.RunSync(ctx, agent, "go", agents.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	outs := toolOutputs(res)
	if len(outs) != 3 {
		t.Fatalf("outputs = %d", len(outs))
	}
	if len(outs[0]) > memory.MaxReadChars+120 || !strings.Contains(outs[0], "more characters after offset 20000. Pass offset=20000") {
		t.Fatalf("first read = %d bytes, tail %q", len(outs[0]), outs[0][len(outs[0])-90:])
	}
	if !strings.HasPrefix(outs[1], "1: "+strings.Repeat("x", 100)) || !strings.Contains(outs[1], "after offset 20100") {
		t.Fatalf("second read = %q…", outs[1][:60])
	}
	if len(outs[2]) > memory.MaxMatchChars+200 || !strings.Contains(outs[2], "more characters; memory_view shows the rest") {
		t.Fatalf("search = %d bytes", len(outs[2]))
	}
}

func TestInMemoryStore(t *testing.T) {
	memorytest.Run(t, func(_ *testing.T) (memory.Store, memory.Scope) {
		return memory.NewInMemoryStore(), sessionScope
	})
}

func TestPathTools(t *testing.T) {
	ctx := t.Context()
	store := memory.NewInMemoryStore()
	tools := memory.Tools(specs(), memory.Static(store))
	if len(tools) != 7 {
		t.Fatalf("got %d tools", len(tools))
	}
	for _, call := range []struct {
		name, args, want string
	}{
		{"memory_view", `{"path":""}`, "global/"},
		{"memory_write", `{"path":"session/a/deep/file","text":"one\nTwo"}`, "Wrote"},
		{"memory_append", `{"path":"session/ab","text":"two"}`, "Appended"},
		{"memory_view", `{"path":"session"}`, "session/a/deep/ (7 bytes)"},
		{"memory_view", `{"path":"session/a/"}`, "session/a/deep/file (7 bytes)"},
		{"memory_view", `{"path":"session/a/deep/file"}`, "1: one\n2: Two"},
		{"memory_search", `{"path":"session/a","query":"two","case_sensitive":true}`, "Nothing"},
		{"memory_search", `{"path":"session/a","query":"two"}`, "session/a/deep/file:\n  2: Two"},
		{"memory_edit", `{"path":"session/a/deep/file","old_text":"Two","new_text":"2"}`, "Edited"},
		{"memory_move", `{"path":"session/a/deep/file","to":"agent/secret"}`, "across mounts"},
		{"memory_move", `{"path":"session/a/deep/file","to":"session/other/item.md"}`, "Moved"},
		{"memory_view", `{"path":"session/other/item.md","start_line":-1}`, "2: 2"},
		{"memory_delete", `{"path":"session/"}`, "under a mount"},
		{"memory_delete", `{"path":"session/other/"}`, "Deleted"},
	} {
		var found bool
		for _, tool := range tools {
			if tool.Name != call.name {
				continue
			}
			found = true
			out, err := tool.OnInvoke(ctx, &agents.ToolContext{}, call.args)
			if err != nil || !strings.Contains(out.Text(), call.want) {
				t.Fatalf("%s(%s) = %q, %v, expected %q", call.name, call.args, out.Text(), err, call.want)
			}
			if call.name == "memory_view" && call.args == `{"path":"session"}` && strings.Contains(out.Text(), "deep/file") {
				t.Fatalf("listed more than two levels: %q", out.Text())
			}
		}
		if !found {
			t.Fatalf("missing tool %s", call.name)
		}
	}
	if files, err := store.List(ctx, sessionScope); err != nil || len(files) != 1 || files[0].Key != "ab" {
		t.Fatalf("remaining files: %+v, %v", files, err)
	}
}

func TestChangeArgumentsAndApprovals(t *testing.T) {
	store := memory.NewInMemoryStore()
	args := map[string]string{
		"memory_write":  `{"path":"agent/n","text":"memo"}`,
		"memory_append": `{"path":"agent/n","text":"+"}`,
		"memory_edit":   `{"path":"agent/n","old_text":"memo","new_text":"new"}`,
		"memory_move":   `{"path":"agent/n","to":"agent/d/n"}`,
		"memory_delete": `{"path":"agent/d/"}`,
	}
	for _, tool := range memory.Tools(specs(), memory.Static(store)) {
		raw, change := args[tool.Name]
		if !change {
			if !tool.ReadOnly || tool.NeedsApproval {
				t.Fatalf("%s must be a read tool", tool.Name)
			}
			continue
		}
		if tool.ReadOnly || !tool.NeedsApproval {
			t.Fatalf("%s must be a mutation", tool.Name)
		}
		spec, c, err := memory.ParseChange(tool.Name, raw)
		if err != nil || spec != "agent" || c.Op != strings.TrimPrefix(tool.Name, "memory_") || c.Key == "" {
			t.Fatalf("%s: %s %+v %v", tool.Name, spec, c, err)
		}
		for _, mount := range []string{"agent", "session", "global"} {
			rawArgs := strings.ReplaceAll(raw, "agent/", mount+"/")
			pause, err := tool.NeedsApprovalFunc(t.Context(), nil, rawArgs, "call")
			if err != nil || pause != (mount == "agent") {
				t.Fatalf("%s %s: pause=%t err=%v", tool.Name, rawArgs, pause, err)
			}
		}
		out, err := tool.OnInvoke(t.Context(), &agents.ToolContext{}, strings.ReplaceAll(raw, "agent/", "global/"))
		if err != nil || !strings.Contains(out.Text(), "read-only") {
			t.Fatalf("read-only %s = %q, %v", tool.Name, out.Text(), err)
		}
	}
	for _, tc := range []struct{ name, raw string }{
		{"memory_append", `{"scope":"agent","key":"x","text":"old schema"}`},
		{"memory_write", `{"path":"x"}`},
		{"memory_move", `{"path":"session/x","to":"user/y"}`},
		{"memory_delete", `{"path":"agent/"}`},
		{"memory_edit", `{"path":"session/x","old_text":"","new_text":"new"}`},
		{"memory_delete", `{"path":"session//a"}`},
	} {
		if _, _, err := memory.ParseChange(tc.name, tc.raw); !errors.Is(err, memory.ErrInvalid) {
			t.Errorf("ParseChange(%s, %s): %v", tc.name, tc.raw, err)
		}
	}
}

type legacyStore struct{ memory.Store }

func (legacyStore) List(context.Context, memory.Scope) ([]memory.Info, error) {
	return []memory.Info{{Key: "a", Bytes: 1, Version: "1"}, {Key: "a/b", Bytes: 1, Version: "2"}}, nil
}

func (legacyStore) Read(_ context.Context, _ memory.Scope, key string) (string, error) {
	return key, nil
}

func TestLegacyNameCollision(t *testing.T) {
	store := legacyStore{}
	view := memory.Tools(specs(), memory.Static(store))[0]
	for path, want := range map[string]string{
		"session/":    "also a directory",
		"session/a":   "1: a",
		"session/a/":  "session/a/b",
		"session/a/b": "1: a/b",
	} {
		out, err := view.OnInvoke(t.Context(), &agents.ToolContext{}, `{"path":"`+path+`"}`)
		if err != nil || !strings.Contains(out.Text(), want) {
			t.Errorf("view %s: %q, %v", path, out.Text(), err)
		}
	}
	files, _ := store.List(t.Context(), sessionScope)
	for _, c := range []memory.Change{{Op: "delete", Key: "a"}, {Op: "write", Key: "a"}, {Op: "edit", Key: "a/b", Old: "a", Text: "z"}} {
		if _, err := memory.Plan(c, files, "a"); !errors.Is(err, memory.ErrConflict) {
			t.Errorf("ambiguous change %+v: %v", c, err)
		}
	}
	if m, err := memory.Plan(memory.Change{Op: "move", Key: "a", To: "renamed"}, files, "a"); err != nil || m.Key != "renamed" || len(m.Delete) != 1 || m.Delete[0] != "a" {
		t.Errorf("move legacy file: %+v, %v", m, err)
	}
	if m, err := memory.Plan(memory.Change{Op: "delete", Key: "a/"}, files, ""); err != nil || len(m.Delete) != 1 || m.Delete[0] != "a/b" {
		t.Errorf("explicit directory: %+v, %v", m, err)
	}
}
