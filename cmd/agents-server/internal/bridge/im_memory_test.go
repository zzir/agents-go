package bridge

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/memory"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestIMSavedAdditionOnlySuppressesExactRetries(t *testing.T) {
	ctx := t.Context()
	im := &imExecution{}
	im.recordAddition(additionID(memory.Change{Key: "MEMORY.md", Text: "new note\n"}))
	tool := &agents.Tool{
		Name: "memory_append",
		NeedsApprovalFunc: func(context.Context, *agents.RunContext, string, string) (bool, error) {
			return true, nil
		},
		OnInvoke: func(context.Context, *agents.ToolContext, string) (agents.ToolResult, error) {
			return agents.TextResult("invoked"), nil
		},
	}
	im.guardSavedAddition(tool)
	for _, tc := range []struct {
		args  string
		retry bool
	}{
		{`{"path":"agent/MEMORY.md","text":"new note"}`, true},
		{`{"path":"chat/MEMORY.md","text":"new note"}`, true},
		{`{"path":"session/MEMORY.md","text":"new note"}`, false},
		{`{"path":"agent/MEMORY.md","text":"another note"}`, false},
		{`{"path":"chat/week.md","text":"new note"}`, false},
	} {
		ask, err := tool.NeedsApprovalFunc(ctx, nil, tc.args, "retry")
		if err != nil || ask == tc.retry {
			t.Fatalf("approval for %s = %v, %v", tc.args, ask, err)
		}
		out, err := tool.OnInvoke(ctx, nil, tc.args)
		if err != nil || (out.Text() == "invoked") == tc.retry {
			t.Fatalf("result for %s = %q, %v", tc.args, out.Text(), err)
		}
	}
}

func TestIMChannelMemoryTimeout(t *testing.T) {
	r, _, _, _ := newTaskTestRunner(t)
	for _, tc := range []struct {
		calls   string
		private bool
	}{
		{`[{"tool_name":"memory_view"}]`, true},
		{`[{"tool_name":"memory_write"}]`, true},
		{`[{"tool_name":"exec_command"}]`, false},
	} {
		var outcome *RunOutcome
		r.IM = &imStub{outcome: func(out *RunOutcome) { outcome = out }}
		r.imCancelled(&store.PendingApproval{ToolCalls: []byte(tc.calls)}, "expired")
		if outcome == nil || !outcome.Cancelled || outcome.MemoryReview != tc.private {
			t.Fatalf("expiry of %s: %+v", tc.calls, outcome)
		}
	}
}

func TestIMSeparateMemoryReviewScope(t *testing.T) {
	root := store.IMRun{ID: "parent", Source: "slack", Proactive: true, Destination: "thread", Status: "completed", SessionGen: "current", ThreadTS: "1.1"}
	for _, tc := range []struct {
		name   string
		change func(*imExecution)
		want   bool
	}{
		{"active", func(*imExecution) {}, true},
		{"passive", func(im *imExecution) { im.account.ResponseMode = "passive" }, false},
		{"DM", func(im *imExecution) { im.place.DM = true }, false},
		{"mention", func(im *imExecution) { im.run.Proactive = false }, false},
		{"followup", func(im *imExecution) { im.run.Source = "followup" }, false},
		{"local", func(im *imExecution) { im.run.Destination = "local" }, false},
		{"withheld", func(im *imExecution) { im.run.Withheld = true }, false},
		{"wake", func(im *imExecution) { im.run.Source = "wake" }, true},
		{"wake after schedule", func(im *imExecution) { im.run.Source = "wake"; im.wakeParent.Source = "schedule" }, false},
		{"wake after generation change", func(im *imExecution) { im.run.Source = "wake"; im.wakeParent.SessionGen = "old" }, false},
		{"wake after revocation", func(im *imExecution) { im.run.Source = "wake"; im.wakeParent.Withheld = true }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent, child := root, root
			child.ID, child.ParentID, child.Status = "child", root.ID, "running"
			im := &imExecution{account: &store.IMAccount{ResponseMode: "active"}, place: &store.IMPlace{}, run: &child, wakeParent: &parent}
			tc.change(im)
			if got := im.separateMemoryReview(); got != tc.want {
				t.Fatal(got)
			}
		})
	}
}

func TestIMMemoryProposalToolGates(t *testing.T) {
	ctx := t.Context()
	r, _, _, configs := newTaskTestRunner(t)
	ac := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "Meeting assistant", Model: "gpt-test", Memory: store.MemoryGroup{Tools: true}, Approval: store.ApprovalGroup{Mode: store.ApprovalModeAlways, ApproveTools: store.StringList{"memory_write", "memory_view"}}, ProviderID: testProvider(t, r.db, "mock", "test", "https://example.invalid")}
	if err := configs.Create(ctx, ac); err != nil {
		t.Fatal(err)
	}
	sess, row := setupIMThread(t, r, ac.ID, "")
	a, err := r.Deps.IM.GetAccount(ctx, row.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	// Only the build is simulated. The store must refuse this unclaimed run.
	a.ResponseMode = "active"
	row.Proactive, row.CreatedAt = true, time.Now().UTC()
	im := &imExecution{account: a, place: &store.IMPlace{ID: row.PlaceID}, thread: &store.IMConversation{ThreadTS: row.ThreadTS}, run: row}
	b, err := r.buildForRun(ctx, ac.ID, "", false, ac.OwnerID, im)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()
	instructions, err := b.Agent.Instructions(ctx, nil, b.Agent)
	if err != nil || !strings.Contains(instructions, "default to chat/MEMORY.md") ||
		!strings.Contains(instructions, "agent/MEMORY.md") || !strings.Contains(instructions, "Memory tools cannot change files") || strings.Contains(instructions, store.DefaultMemoryGuidance) {
		t.Fatal("automatic channel replies need shared memory guidance and draft-only instructions", err)
	}
	for _, name := range []string{"memory_view", "memory_search", "memory_write", "memory_append"} {
		tool := toolNamed(t, b.Agent.Tools, name)
		props, _ := tool.ParamsJSONSchema["properties"].(map[string]any)
		path, _ := props["path"].(map[string]any)
		desc, _ := path["description"].(string)
		if !strings.Contains(desc, "chat/") || strings.Contains(desc, "session/") ||
			(name == "memory_view" && (!strings.Contains(tool.Description, "Mounts: chat/") || !strings.Contains(tool.Description, "this thread only"))) {
			t.Errorf("%s should distinguish chat memory from thread notes: %q, %q", name, desc, tool.Description)
		}
	}
	if !slices.Equal(b.Agent.ApproveTools, []string{"memory_view"}) {
		t.Fatalf("proposal approvals = %v", b.Agent.ApproveTools)
	}
	tc := &agents.ToolContext{RunContext: agents.NewRunContext(sess.ID), Agent: b.Agent, ToolCallID: "call"}
	reply := toolNamed(t, b.Agent.Tools, chatReplyTool)
	if reply.NeedsApproval || reply.NeedsApprovalFunc != nil || !strings.Contains(instructions, chatReplyTool) {
		t.Fatal("reply must be available without approval even in always mode")
	}
	const args = `{"path":"session/meeting","text":"draft"}`
	write := toolNamed(t, b.Agent.Tools, "memory_write")
	for _, name := range []string{"memory_write", "memory_append", "memory_move", "memory_edit", "memory_delete"} {
		tool := toolNamed(t, b.Agent.Tools, name)
		if tool.NeedsApproval || tool.NeedsApprovalFunc != nil || tool.ReadOnly {
			t.Fatalf("unexpected gate on %s", name)
		}
	}
	read := toolNamed(t, b.Agent.Tools, "memory_view")
	if ask, err := read.NeedsApprovalFunc(ctx, tc.RunContext, `{"path":"session/"}`, "read"); err != nil || !ask {
		t.Fatal("lost always approval on read", err)
	}
	out, err := write.OnInvoke(ctx, tc, args)
	if err != nil || !strings.Contains(out.Summary, "unavailable") ||
		!strings.Contains(out.Text(), "reply_to_chat") || strings.Contains(out.Text(), "unavailable") {
		t.Fatal(out, err)
	}
	if files, err := r.Deps.Memories.ListScope(ctx, store.SessionMemoryScope(sess.Ref())); err != nil || len(files) > 0 {
		t.Fatal(files, err)
	}
}
