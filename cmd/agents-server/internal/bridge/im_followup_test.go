package bridge

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestIMFollowupToolsOptIn(t *testing.T) {
	ctx := t.Context()
	r, _, _, configs := newTaskTestRunner(t)
	ac := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "Assistant", Model: "gpt-test", Memory: store.MemoryGroup{Tools: true}, ProviderID: testProvider(t, r.db, "mock", "test", "https://example.invalid")}
	if err := configs.Create(ctx, ac); err != nil {
		t.Fatal(err)
	}
	_, row := setupIMThread(t, r, ac.ID, "")
	row.CreatedAt = time.Now().UTC()
	a, err := r.Deps.IM.GetAccount(ctx, row.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	im := &imExecution{account: a, place: &store.IMPlace{ID: row.PlaceID, DM: true}, thread: &store.IMConversation{ThreadTS: row.ThreadTS}, run: row}
	for _, tc := range []struct{ enabled, tiered, service, want bool }{
		{false, false, true, false},
		{false, true, true, false},
		{true, false, false, false},
		{true, false, true, true},
	} {
		a.FollowupTools, a.TieredApprovals = tc.enabled, tc.tiered
		r.IMFollowups = nil
		if tc.service {
			r.IMFollowups = struct{ IMFollowups }{}
		}
		b, err := r.buildForRun(ctx, ac.ID, "", false, ac.OwnerID, im)
		if err != nil {
			t.Fatal(err)
		}
		instructions, err := b.Agent.Instructions(ctx, nil, b.Agent)
		b.Release()
		if err != nil || strings.Contains(instructions, followupGuidance) != tc.want {
			t.Errorf("unexpected guidance for %+v: %v", tc, err)
		}
		for _, name := range []string{"schedule_followup", "cancel_followup"} {
			if slices.ContainsFunc(b.Agent.Tools, func(tool *agents.Tool) bool { return tool.Name == name }) != tc.want {
				t.Errorf("unexpected availability of %s for %+v", name, tc)
			}
		}
	}
}

func TestIMFollowupTimeAnchor(t *testing.T) {
	start := time.Date(2026, 1, 1, 15, 45, 30, 0, time.UTC)
	afterReview := start.Add(12 * time.Minute)
	args := scheduleFollowupArgs{Brief: "  Check the deployment  ", DelaySeconds: 1800, TimeZone: "Asia/Shanghai"}
	plan, err := args.schedule(start, afterReview)
	want := time.Date(2026, 1, 1, 16, 15, 30, 0, time.UTC)
	if err != nil || !plan.RunAt.Equal(want) || plan.Brief != "Check the deployment" || plan.Silent || !plan.Enabled {
		t.Fatal("relative delay changed during approval", plan, err)
	}
	if _, err := args.schedule(start, want); err == nil {
		t.Fatal("expired approval moved the deadline")
	}
	args.DelaySeconds = 0
	args.RunAt = "2026-01-02T00:15:30+08:00"
	absolute, err := args.schedule(start, afterReview)
	if err != nil || !absolute.RunAt.Equal(want) {
		t.Fatal("absolute deadline changed", absolute, err)
	}
	run := &store.IMRun{Original: "Check the deployment", CreatedAt: start.Add(6 * time.Second)}
	run.CoveredTS = fmt.Sprintf("%d.125000", start.Unix())
	relative := scheduleFollowupArgs{Brief: run.Original, DelaySeconds: 60, FixedMessage: true}
	anchored, err := relative.plan(run, "BOT", start.Add(44*time.Second))
	if err != nil || !anchored.RunAt.Equal(start.Add(61*time.Second)) {
		t.Fatal("relative delay should start from Slack message time", anchored, err)
	}
	late := scheduleFollowupArgs{Brief: run.Original, RunAt: start.Add(30*24*time.Hour + 10*time.Second).Format(time.RFC3339)}
	if _, err := late.plan(run, "BOT", afterReview); err == nil {
		t.Fatal("generation latency extended the review horizon")
	}
	for _, bad := range []scheduleFollowupArgs{
		{Brief: "x", TimeZone: "UTC", DelaySeconds: 1, FixedMessage: true, Silent: true},
		{Brief: strings.Repeat("x", 1801), TimeZone: "UTC", DelaySeconds: 1, FixedMessage: true},
		{Brief: "x", TimeZone: "UTC"},
		{Brief: "x", TimeZone: "UTC", DelaySeconds: -1},
		{Brief: "x", TimeZone: "UTC", DelaySeconds: 2592001},
		{Brief: "x", TimeZone: "UTC", DelaySeconds: 30, RunAt: args.RunAt},
		{Brief: "x", TimeZone: "UTC", RunAt: args.RunAt},
		{Brief: "x", TimeZone: "Asia/Shanghai", RunAt: "2026-01-02T00:16:22.1+08:00"},
		{Brief: "x", TimeZone: "Asia/Shanghai", RunAt: "2026-01-02T00:16:00"},
		{Brief: " ", TimeZone: "UTC", DelaySeconds: 30},
	} {
		if _, err := bad.schedule(start, start); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestIMFollowupGuard(t *testing.T) {
	r, _, _, _ := newTaskTestRunner(t)
	run := &store.IMRun{ID: store.NewID(), Source: "slack", Destination: "thread", AccountID: store.NewID(), SessionID: store.NewID(), PlaceID: store.NewID(), ThreadTS: "1.001", Initiator: "U1", ChannelID: "C1", InboundID: store.NewID(), CreatedAt: time.Now().UTC()}
	run.Original = "<@BOT> check this in 30 minutes and post a new message in this channel"
	built := &BuildResult{im: &imExecution{run: run, account: &store.IMAccount{BotUserID: "BOT", TieredApprovals: true}}}
	built.Config.Approval.Mode = store.ApprovalModeOnChange
	tools, err := r.followupTools(t.Context(), built)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		tool    int
		input   string
		allowed bool
	}{
		{0, `{"delay_seconds":1800,"run_at":"","time_zone":"UTC","brief":"check","silent":false}`, true},
		{0, `{"delay_seconds":1800,"brief":"check","destination":"channel","channel_request":"post a new message in this channel"}`, true},
		{0, `{"delay_seconds":1800,"brief":"check","destination":"channel"}`, false},
		{0, `{"delay_seconds":1800,"brief":"check","destination":"channel","channel_request":"post to #other"}`, false},
		{0, `{"delay_seconds":1800,"brief":"check","destination":"C2"}`, false},
		{0, `{"delay_seconds":1800,"brief":"tell zzir the result of the check","destination":"thread"}`, false},
		{0, `{"delay_seconds":1800,"time_zone":"UTC","brief":"check","channel_id":"C2"}`, false},
		{0, `{"delay_seconds":1800,"time_zone":"UTC","brief":"check","schedule":"@daily"}`, false},
		{0, `{"delay_seconds":1800,"time_zone":"UTC","brief":"check"}{}`, false},
		{1, `{"id":"` + store.NewID() + `"}`, false},
	} {
		tool := tools[tc.tool]
		got, err := tool.Guardrails[0].Run(t.Context(), nil, agents.GuardrailPayload{ToolName: tool.Name, Arguments: tc.input, ToolCallCount: 1})
		if err != nil || (got.Action == agents.GuardrailAllow) != tc.allowed {
			t.Errorf("guard for %s = %+v, %v", tc.input, got, err)
		}
	}
	guard := tools[0].Guardrails[0]
	for _, tc := range []struct {
		calls, size int
		dest        string
		allowed     bool
	}{
		{2, 10, "channel", false},
		{2, 10, "thread", false},
		{1, store.MaxReminderChars, "channel", true},
		{1, store.MaxReminderChars + 1, "channel", false},
		{1, store.MaxReminderChars + 1, "thread", true},
	} {
		brief := strings.Repeat("例", tc.size)
		quote := ""
		if tc.dest == "channel" {
			quote = "post in this channel"
		}
		run.Original = brief + " " + quote
		input := fmt.Sprintf(`{"brief":%q,"destination":%q,"channel_request":%q,"delay_seconds":60}`, brief, tc.dest, quote)
		got, err := guard.Run(t.Context(), nil, agents.GuardrailPayload{ToolName: tools[0].Name, Arguments: input, ToolCallCount: tc.calls})
		if err != nil || (got.Action == agents.GuardrailAllow) != tc.allowed {
			t.Fatalf("guard for %+v = %+v, %v", tc, got, err)
		}
	}
	run.Original = "check this and post a new message in this channel"
	run.ChannelID = "D1"
	args := scheduleFollowupArgs{Brief: "check", DelaySeconds: 20, Destination: "channel", ChannelRequest: "post a new message in this channel"}
	if _, err := args.plan(run, "BOT", time.Now()); err == nil {
		t.Fatal("allowed DM to publish")
	}
	run.RequestZone = "Asia/Shanghai"
	args.Destination, args.ChannelRequest = "", ""
	plan, err := args.plan(run, "BOT", time.Now())
	if err != nil || plan.PostToChannel || plan.TimeZone != "Asia/Shanghai" {
		t.Fatal("wrong default", plan, err)
	}
}

func TestIMFollowupChannelAnnouncement(t *testing.T) {
	run := &store.IMRun{ChannelID: "C1", Original: "In 2 minutes post a new message in this channel saying “Build complete”.", CreatedAt: time.Now().UTC()}
	args := scheduleFollowupArgs{Destination: "channel", DelaySeconds: 120, FixedMessage: true, ChannelRequest: "post a new message in this channel", Brief: run.Original}
	if _, err := args.plan(run, "BOT", run.CreatedAt); err == nil {
		t.Fatal("accepted publication request as the scheduled task")
	}
	args.Brief = "Build complete"
	plan, err := args.plan(run, "BOT", run.CreatedAt)
	if err != nil || !plan.PostToChannel || !plan.FixedMessage || plan.Brief != args.Brief {
		t.Fatal("lost the actual announcement", plan, err)
	}
}

func TestIMFollowupTiers(t *testing.T) {
	run := &store.IMRun{Source: "slack", InboundID: "in", Destination: "thread", ThreadTS: "1.001", Initiator: "U1"}
	a := &store.IMAccount{}
	b := &BuildResult{im: &imExecution{run: run, account: a}}
	b.Config.Approval.Mode = store.ApprovalModeOnChange
	if b.tieredTool("schedule_followup") {
		t.Fatal("unexpected opt-in")
	}
	a.TieredApprovals = true
	for _, name := range []string{"schedule_followup", "cancel_followup", "memory_view", "memory_search"} {
		if !b.tieredTool(name) {
			t.Fatal("missing tier", name)
		}
		b.Config.Approval.ApproveTools = []string{name}
		if b.tieredTool(name) {
			t.Fatal("overrode explicit approval", name)
		}
		b.Config.Approval.ApproveTools = nil
	}
	for _, name := range []string{"memory_append", "memory_write", "exec_command", "apply_patch", "external"} {
		if b.tieredTool(name) {
			t.Fatal("unexpected exemption", name)
		}
	}
	b.Config.Approval.Mode = store.ApprovalModeAlways
	if b.tieredTool("schedule_followup") {
		t.Fatal("overrode always")
	}
	b.Config.Approval.Mode = store.ApprovalModeOnChange
	run.Source = "followup"
	if b.tieredTool("schedule_followup") || b.tieredTool("cancel_followup") {
		t.Fatal("reused direct grant")
	}
}

func TestIMFollowupBatchExpiry(t *testing.T) {
	now := time.Now().UTC()
	short, long := now.Add(time.Minute), now.Add(time.Hour)
	calls := []store.PendingToolCall{{ToolName: "schedule_followup", FollowupAt: &long}, {ToolName: "schedule_followup", FollowupAt: &short}}
	for ttl, want := range map[time.Duration]time.Time{0: short, time.Second: now.Add(time.Second), time.Hour: short} {
		if got := approvalDeadline(now, ttl, calls); !got.Equal(want) {
			t.Fatal(got, want)
		}
	}
}
