package bridge

import (
	"strings"
	"testing"
	"time"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/internal/agentstest"
)

func TestIMChannelMemoryAudience(t *testing.T) {
	call := agentstest.FunctionCallItem("fc", "memory_move", "move", `{"path":"session/draft.md","to":"session/next.md"}`)
	items := []*agents.RunItem{agents.NewModelItem(agents.ItemToolCall, nil, call)}
	const work = "Release approval pending. Read the plan in docs/plan.md."
	const note = "I proposed moving `session/draft.md` to `session/next.md`."
	channel := &imExecution{place: &store.IMPlace{}, run: &store.IMRun{Destination: "thread"}}
	for _, tc := range []struct{ input, want string }{
		{work + "\n\n" + note, work},
		{work + " " + note, work},
		{"Two tasks。" + note, "Two tasks。"},
		{"Memory proposal UI ships Friday.", "Memory proposal UI ships Friday."},
		{work + "\n\nTarget: session/next.md\nFile unchanged.", work},
		{"- First\n- Second\n\nMemory proposal rejected.", "- First\n- Second"},
		{note, ""},
		{"File unchanged.", ""},
		{"<channel_reply>" + work + "</channel_reply>\nPrivate review text.", work},
		{"<channel_reply>Partial text", ""},
		{"周三交稿，周四复核\n\n已提交记忆写入申请，待审批后生效，文件尚未改动。", "周三交稿，周四复核"},
		{"周三交稿，周四复核（已提议写入 session/draft.md）", "周三交稿，周四复核"},
		{"周三交稿，周四复核\n已提议写入 session/draft.md\n文件尚未改动，等待审批。", "周三交稿，周四复核"},
		{work + "\nI submitted a memory change for approval.", work},
		{"First. Memory updated. Last.", "First. Last."},
		{"Note: Release approval pending.", "Note: Release approval pending."},
		{"交付清单（周三）\n版本正在等待审批。", "交付清单（周三）\n版本正在等待审批。"},
		{"\n" + work + "\n", "\n" + work + "\n"},
	} {
		if got := channel.channelAnswer(tc.input, items); got != tc.want {
			t.Errorf("channel answer = %q, want %q", got, tc.want)
		}
	}
	if channel.channelAnswer(note, nil) != note {
		t.Fatal("unrelated answers must not be filtered")
	}
	channel.place.DM = true
	if channel.channelAnswer(note, items) != note {
		t.Fatal("DM changed")
	}
	channel.place.DM, channel.run.Destination = false, "local"
	if channel.channelAnswer(note, items) != note {
		t.Fatal("local transcript changed")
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
		r.IMOutcome = func(out *RunOutcome) { outcome = out }
		r.imCancelled(&store.PendingApproval{ToolCalls: []byte(tc.calls)}, "expired")
		if outcome == nil || !outcome.Cancelled || outcome.OmitChannelReply != tc.private {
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
	ac := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "Meeting assistant", Model: "gpt-test", Memory: store.MemoryGroup{Tools: true}, Approval: store.ApprovalGroup{Mode: store.ApprovalModeAlways}, ProviderID: testProvider(t, r.db, "mock", "test", "https://example.invalid")}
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
	tc := &agents.ToolContext{RunContext: agents.NewRunContext(sess.ID), Agent: b.Agent, ToolCallID: "call"}
	const args = `{"path":"session/meeting","text":"draft"}`
	write := toolNamed(t, b.Agent.Tools, "memory_write")
	out, err := write.OnInvoke(ctx, tc, args)
	if err != nil || !strings.Contains(out.ModelOutput().(string), "disabled while planning") {
		t.Fatal(out, err)
	}
	if err := b.PlanPhase.Unlock(); err != nil {
		t.Fatal(err)
	}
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
	out, err = write.OnInvoke(ctx, tc, args)
	if err != nil || !strings.Contains(out.Summary, "unavailable") ||
		!strings.Contains(out.Text(), "Return only the requested work") || strings.Contains(out.Text(), "unavailable") {
		t.Fatal(out, err)
	}
	if files, err := r.Deps.Memories.ListScope(ctx, store.SessionMemoryScope(sess.Ref())); err != nil || len(files) > 0 {
		t.Fatal(files, err)
	}
}
