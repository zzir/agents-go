package im

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/followup"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func TestIMRequestedFollowup(t *testing.T) {
	for _, mode := range []string{"cancel while paused", "tiered missing reply", "channel stopped", "tiered recovered", "tiered manual", "tiered reconfigured", "tiered fixed", "tiered cancel", "channel self fixed", "channel self reject", "channel self expire", "channel self late", "guarded fixed", "fixed", "channel fixed", "button", "reject", "cancel by message", "queued", "run", "revoked", "dm", "private review", "channel", "channel cancel", "channel revoked", "channel revoke before send"} {
		t.Run(mode, func(t *testing.T) { testIMRequestedFollowup(t, mode) })
	}
}

func testIMRequestedFollowup(t *testing.T, mode string) {
	t.Helper()
	ctx := t.Context()
	db := testdb.New(t)
	s, a := testDeliveryService(t, db)
	var sourceSession atomic.Value
	var sourceChanges atomic.Int32
	s.runner.OnBroadcast = func(_ context.Context, env *protocol.Envelope, _, sid string) {
		if env.Type != protocol.EventIMChanged || sid != sourceSession.Load() {
			return
		}
		var change protocol.IMChanged
		if err := json.Unmarshal(env.Payload, &change); err != nil || change.SessionID != sid || change.AccountID != a.ID {
			t.Error("incorrect follow-up notification", change, err)
		}
		sourceChanges.Add(1)
	}
	st := s.runner.Deps.Stores
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dm := mode == "dm"
	channel := "C1"
	if dm {
		channel = "D1"
	}
	slackApproval := mode == "button" || mode == "reject"
	const root = "100.001"
	postToChannel := strings.HasPrefix(mode, "channel")
	fixed := strings.HasSuffix(mode, "fixed")
	self := strings.HasPrefix(mode, "channel self")
	auto := strings.HasPrefix(mode, "tiered")
	tiered := auto || self
	reject := strings.HasSuffix(mode, "reject")
	cancelMessage := mode == "cancel by message" || mode == "tiered cancel" || mode == "cancel while paused"
	privateReview := !tiered && (mode == "private review" || mode == "channel" || fixed)
	expected := "Build finished."
	if fixed {
		expected = "Inspect the new build"
	}
	request := "Inspect the new build in 30 minutes. Internal context stays here."
	target, quote, dest := "thread", "", "Reply in the original thread"
	if postToChannel {
		target, quote, dest = "channel", "post a new message in this channel", "New message in this channel"
		request += " Please " + quote + "."
	}
	args := fmt.Sprintf(`{"delay_seconds":1800,"fixed_message":%t,"run_at":"","time_zone":"UTC","brief":"Inspect the new build","silent":false,"destination":%q,"channel_request":%q}`, fixed, target, quote)
	var calls, buttons, edits, denials atomic.Int32
	var revoked atomic.Bool
	var checkID atomic.Value
	call := func(w http.ResponseWriter, name, id, args string) {
		fakeOutput(w, []any{map[string]string{"type": "function_call", "id": "fc_" + id, "call_id": id, "status": "completed", "name": name, "arguments": args}})
	}
	model := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct{ Input, Tools json.RawMessage }
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		tools, input := string(body.Tools), string(body.Input)
		switch calls.Add(1) {
		case 1:
			if !strings.Contains(tools, "schedule_followup") {
				t.Error("missing scheduling tool")
			}
			call(w, "schedule_followup", "add", args)
		case 2:
			if reject {
				fakeReply(w, "No check scheduled.")
				return
			}
			if !strings.Contains(input, "Scheduled once.") || !strings.Contains(input, dest) || !strings.Contains(input, "Asia/Shanghai") {
				t.Errorf("missing schedule receipt: %.900s", input)
			}
			if mode == "tiered missing reply" {
				fakeOutput(w, []any{})
				return
			}
			fakeReply(w, "I will check here in 30 minutes.")
		case 3:
			if cancelMessage {
				id := checkID.Load().(string)
				if !strings.Contains(tools, id) {
					t.Error("missing cancellable check")
				}
				call(w, "cancel_followup", "cancel", fmt.Sprintf(`{"id":%q}`, id))
				return
			}
			if strings.Contains(tools, "schedule_followup") || strings.Contains(tools, "cancel_followup") || !strings.Contains(input, "Slack member U1") {
				t.Error("follow-up can schedule itself or has the wrong requester")
			}
			if postToChannel && (strings.Contains(input, "Internal context stays here") || !strings.Contains(input, "One-time channel post")) {
				t.Error("source thread passed to the new post")
			}
			if strings.Contains(tools, "new top-level channel post") != postToChannel {
				t.Error("reply tool described the wrong delivery mode")
			}
			fakeReply(w, "Build finished.")
		case 4:
			if !strings.Contains(input, "Cancelled the requested follow-up") {
				t.Error("missing cancellation receipt")
			}
			fakeReply(w, "Cancelled.")
		default:
			t.Error("extra call")
			fakeReply(w, "unexpected")
		}
	}))
	defer model.Close()
	old := http.DefaultTransport
	http.DefaultTransport = model.Client().Transport
	defer func() { http.DefaultTransport = old }()
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/conversations.open":
			_, _ = io.WriteString(w, `{"ok":true,"channel":{"id":"D2"}}`)
		case "/api/conversations.info":
			if req.FormValue("channel") == "D2" {
				_, _ = io.WriteString(w, `{"ok":true,"channel":{"id":"D2","is_im":true,"user":"U2"}}`)
				return
			}
			if dm {
				_, _ = io.WriteString(w, `{"ok":true,"channel":{"id":"D1","is_im":true,"user":"U1"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true,"channel":{"id":"C1","name":"build","is_channel":true,"is_member":true,"is_shared":false}}`)
		case "/api/conversations.members":
			if revoked.Load() {
				_, _ = io.WriteString(w, `{"ok":true,"members":["U2"]}`)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true,"members":["U1","U2"]}`)
		case "/api/users.info":
			_, _ = fmt.Fprintf(w, `{"ok":true,"user":{"id":%q,"team_id":"T","name":"Ada","tz":"Asia/Shanghai","is_bot":false,"is_restricted":false,"is_ultra_restricted":false,"deleted":false}}`, req.FormValue("user"))
		case "/api/conversations.replies":
			_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"100.001","text":"root","user":"U1"}]}`)
		case "/api/chat.postMessage":
			raw, _ := io.ReadAll(req.Body)
			body := string(raw)
			if strings.Contains(body, `"channel":"D2"`) {
				if strings.Contains(body, "Fixed reminder") != fixed || strings.Contains(body, "Dynamic follow-up") == fixed {
					t.Error("wrong mode", body)
				}
				if postToChannel != strings.Contains(body, "Channel request · "+quote) {
					t.Error("incorrect channel publication quote", body)
				}
				if !strings.Contains(body, "one-time follow-up") || !strings.Contains(body, `"action_id":"approve"`) ||
					!strings.Contains(body, "Inspect the new build") || !strings.Contains(body, "Asia/Shanghai") || !strings.Contains(body, dest) || strings.Contains(body, "thread_ts") {
					t.Error("wrong private approval", body)
				}
				_, _ = io.WriteString(w, `{"ok":true,"channel":"D2","ts":"200.001"}`)
				return
			}
			if self && strings.Contains(body, "Confirm post") {
				if !strings.Contains(body, "Decline") || !strings.Contains(body, "Inspect the new build") || !strings.Contains(body, "Channel request · "+quote) || !strings.Contains(body, `"thread_ts":"100.001"`) {
					t.Error("wrong requester confirmation", body)
				}
			} else if postToChannel && strings.Contains(body, expected) {
				if revoked.Load() {
					t.Error("delivered to channel after access was revoked")
				}
				if strings.Contains(body, "thread_ts") || !strings.Contains(body, `"channel":"C1"`) || strings.Contains(body, "Cancel follow-up") {
					t.Error("bad channel root", body)
				}
				_, _ = io.WriteString(w, `{"ok":true,"channel":"C1","ts":"300.001"}`)
				return
			}
			if !strings.Contains(body, `"thread_ts":"100.001"`) {
				t.Error("wrong thread", body)
			}
			ts := "100.002"
			if strings.Contains(body, "Cancel follow-up") {
				confirmed := strings.Contains(body, "in 30 minutes")
				if mode == "tiered missing reply" {
					confirmed = strings.Contains(body, "Your follow-up was scheduled.") && strings.Contains(body, dest) &&
						strings.Contains(body, "Asia/Shanghai") && !strings.Contains(body, "try again")
				}
				if !strings.Contains(body, `"action_id":"cancel_followup"`) || !confirmed || strings.Contains(body, "Inspect the new build") {
					t.Error("wrong control", body)
				}
				buttons.Add(1)
				ts = "100.003"
			}
			_, _ = fmt.Fprintf(w, `{"ok":true,"channel":%q,"ts":%q}`, channel, ts)
		case "/api/chat.update":
			raw, _ := io.ReadAll(req.Body)
			if strings.Contains(string(raw), `"ts":"100.003"`) {
				kept := "in 30 minutes"
				if mode == "tiered missing reply" {
					kept = "Your follow-up was scheduled."
				}
				if !strings.Contains(string(raw), kept) || strings.Contains(string(raw), "cancel_followup") ||
					strings.Contains(string(raw), "Follow-up cancelled.") != (!fixed && mode != "run" && mode != "channel" && mode != "tiered reconfigured" && !revoked.Load()) {
					t.Error("bad cancellation edit", string(raw))
				}
				if mode == "tiered reconfigured" && !strings.Contains(string(raw), "Follow-up skipped.") {
					t.Error("missing connection revision notice")
				}
				edits.Add(1)
			}
			_, _ = io.WriteString(w, `{"ok":true}`)
		case "/api/chat.postEphemeral":
			denials.Add(1)
			_, _ = io.WriteString(w, `{"ok":true}`)
		default:
			t.Error(req.URL.Path)
		}
	}))
	defer remote.Close()
	provider := &store.Provider{Name: "model", OwnerID: a.OwnerID, Scope: store.ScopeGlobal, APIKey: "test", BaseURL: model.URL}
	check(st.Providers.Create(ctx, provider))
	agent, err := st.AgentConfigs.Get(ctx, a.AgentConfigID)
	check(err)
	agent.Model, agent.ProviderID, agent.Approval.Mode = "gpt-test", provider.ID, store.ApprovalModeNever
	if mode == "guarded fixed" {
		g := &store.Guardrail{Name: "check-reminder", Mode: "regex", Stages: []string{"output"}, Config: json.RawMessage(`{"pattern":"Inspect the new build"}`)}
		check(st.Guardrails.Create(ctx, g))
		agent.Guardrails.Guardrails = []string{g.Name}
	}
	a.FollowupTools = true
	if slackApproval || tiered {
		a.TieredApprovals = tiered
		agent.Approval.Mode = store.ApprovalModeOnChange
		a.Approvers = store.StringList{"U2"}
	}
	if privateReview || tiered {
		a.DMApprover, a.UnifiedApprovals = "U2", true
	}
	check(st.AgentConfigs.Update(ctx, agent.ID, agent, nil))
	a.Members = store.StringList{"U1", "U2"}
	check(s.db.SaveAccount(ctx, a, "mask"))
	check(s.db.Verify(ctx, a))
	c := &connection{account: *a, client: slack.NewTestClient("bot", "app", remote.URL), status: "connected", wake: make(chan struct{}, 1)}
	s.accounts[a.ID] = c
	dispatch := func(in *store.IMInbound) {
		t.Helper()
		in.AccountID, in.Version, in.ChannelID, in.ThreadTS, in.DM = a.ID, a.Version, channel, root, dm
		check(st.IM.Receive(ctx, in))
		check(s.dispatch(ctx, c, a, in))
	}
	next := func() *store.IMOutbound {
		t.Helper()
		var p store.IMOutbound
		awaitIM(t, func() bool {
			posts, err := s.db.NextPosts(ctx, a.ID)
			check(err)
			if len(posts) == 0 {
				return false
			}
			p = posts[0]
			return true
		})
		return &p
	}
	schedules := func() []store.IMSchedule {
		list, err := s.db.Schedules(ctx, a.OwnerID)
		check(err)
		return list
	}
	decide := func(p *store.IMOutbound, id string) {
		t.Helper()
		check(s.send(ctx, c, a, p))
		if privateReview {
			token, _, err := s.db.DMApprovalForPost(ctx, p)
			check(err)
			if token == "" {
				t.Fatal("missing reviewer buttons")
			}
			in := &store.IMInbound{AccountID: a.ID, Version: a.Version, EventType: "action", DM: true,
				ActionID: slack.ApproveAction, ActionValue: token, MessageTS: "200.001", ChannelID: "D2",
				ThreadTS: "200.001", TS: "action:review", UserID: "U2"}
			check(s.db.Receive(ctx, in))
			check(s.dispatch(ctx, c, a, in))
			return
		}
		if slackApproval || self {
			token, err := s.db.ThreadApprovalToken(ctx, p)
			check(err)
			if token == "" {
				t.Fatal("missing approval buttons")
			}
			action := slack.ApproveAction
			if reject {
				action = slack.RejectAction
			}
			click := func(user string) {
				dispatch(&store.IMInbound{EventType: "action", TS: "action:" + id + user, MessageTS: "100.002", ActionID: action, ActionValue: token, UserID: user})
			}
			click("U2")
			if self {
				if denials.Swap(0) != 1 || len(schedules()) != 0 {
					t.Fatal("another member could confirm")
				}
				pending, item, err := st.PendingApprovals.FindCall(ctx, p.RunID, id)
				check(err)
				if item.FollowupAt == nil || !item.RequesterConfirmation {
					t.Fatal("missing confirmation metadata")
				}
				states, err := s.runner.SessionStatuses(ctx, a.OwnerID, []string{p.SessionID})
				check(err)
				if got := states.Of(p.SessionID); got.Status != "awaiting_requester" || len(got.Pending) != 1 || got.Pending[0].ExpiresAt == nil || !got.Pending[0].ExpiresAt.Equal(*item.FollowupAt) {
					t.Fatal("incorrect waiting status", got)
				}
				if _, _, err = s.runner.ResolveOwnedCall(ctx, pending, item, true, "once", "", nil); !errors.Is(err, store.ErrIMAccess) {
					t.Fatal("owner confirmation", err)
				}
				next, err := s.runner.ReapIMApprovals(ctx)
				check(err)
				if !next.Equal(*item.FollowupAt) {
					t.Fatal("unexpected next deadline", next, item.FollowupAt)
				}
				if mode == "channel self expire" || mode == "channel self late" {
					past := time.Now().UTC().Add(-time.Second)
					item.FollowupAt = &past
					pending.ToolCalls, err = json.Marshal([]store.PendingToolCall{*item})
					check(err)
					check(st.PendingApprovals.Save(ctx, pending))
					if mode == "channel self expire" {
						_, err = s.runner.ReapIMApprovals(ctx)
						check(err)
					}
				}
				click("U1")
			}
			return
		}
		pending, item, err := st.PendingApprovals.FindCall(ctx, p.RunID, id)
		check(err)
		_, _, err = s.runner.ResolveOwnedCall(ctx, pending, item, true, "once", "", nil)
		check(err)
	}
	dispatch(&store.IMInbound{TS: fmt.Sprintf("%d.001", time.Now().Unix()), EventType: "message", UserID: "U1", Text: request})
	p := next()
	if !auto {
		kind := "approval"
		if privateReview {
			if p.Kind != "approval_status" {
				t.Fatal("missing thread status", p)
			}
			check(s.send(ctx, c, a, p))
			p, kind = next(), "approval_dm"
		}
		prompt := "one-time follow-up"
		if self {
			prompt = "Confirm this one-time channel post?"
		}
		if p.Kind != kind || !strings.Contains(p.Text, prompt) || strings.Contains(p.Text, "Inspect the new build") == privateReview || len(schedules()) != 0 {
			t.Fatal("incorrect pause", p)
		}
		decide(p, "add")
		if self {
			want := "confirmed"
			if reject {
				want = "declined"
			}
			if mode == "channel self expire" || mode == "channel self late" {
				want = "expired"
			}
			rows, err := s.db.CardUpdates(ctx, a)
			check(err)
			if len(rows) != 1 || rows[0].Status != want || rows[0].PostedTS != "100.002" {
				t.Fatal("wrong requester update", want, rows)
			}
			if want == "expired" {
				if _, err := st.PendingApprovals.Get(ctx, p.RunID); !errors.Is(err, store.ErrNotFound) || len(schedules()) != 0 || calls.Load() != 1 {
					t.Fatal("late approval", err)
				}
				return
			}
		}
		p = next()
	}
	if p.Kind != "reply" {
		t.Fatal("not a business reply", p)
	}
	if mode == "tiered recovered" || mode == "tiered manual" {
		check(s.db.Sending(ctx, p, a.Version))
		if p.FollowupID == "" {
			t.Fatal("missing button")
		}
		in := &store.IMInbound{AccountID: a.ID, Version: a.Version, ChannelID: channel, ThreadTS: root, EventType: "action",
			TS: "click-early", MessageTS: "100.003", ActionID: slack.CancelFollowupAction, ActionValue: p.FollowupID, UserID: "U1"}
		check(s.db.Receive(ctx, in))
		for _, status := range []string{"sending", "unknown"} {
			if err := s.dispatch(ctx, c, a, in); !errors.Is(err, store.ErrIMConflict) || denials.Load() != 0 {
				t.Fatal("click lost before verified receipt", status, err)
			}
			if status == "sending" {
				check(s.db.Receipt(ctx, p, "unknown", "", "timeout", 0))
				p, err = s.db.GetPost(ctx, p.ID)
				check(err)
			}
		}
		code := "verified"
		if mode == "tiered manual" {
			code = "confirmed"
		}
		check(s.db.Receipt(ctx, p, "posted", "100.003", code, 0))
		check(s.dispatch(ctx, c, a, in))
		followup.RetireControls(ctx, s.db, c.client, a)
		if mode == "tiered manual" {
			if !schedules()[0].Enabled || denials.Load() != 1 || edits.Load() != 0 {
				t.Fatal("manual receipt authorized a button")
			}
		} else if schedules()[0].LastRunStatus != "cancelled" || edits.Load() != 1 {
			t.Fatal("lost cancellation after verified receipt")
		}
		return
	}
	check(s.send(ctx, c, a, p))
	list := schedules()
	if reject {
		if len(list) != 0 || buttons.Load() != 0 {
			t.Fatal("created after rejection", list)
		}
		return
	}
	if len(list) != 1 || buttons.Load() != 1 || list[0].ThreadTS != root || list[0].SessionID != p.SessionID || list[0].DM != dm || list[0].AllowRelay || list[0].Brief != "Inspect the new build" || p.FollowupID != list[0].ID {
		t.Fatal("incorrect follow-up", list, p)
	}
	def := &list[0]
	if def.FixedMessage != fixed || def.PostToChannel != postToChannel || def.TimeZone != "Asia/Shanghai" {
		t.Fatal("wrong destination or clock", def)
	}
	checkID.Store(def.ID)
	click := func(actor, ts, receipt string) {
		dispatch(&store.IMInbound{EventType: "action", TS: ts, MessageTS: receipt, ActionID: slack.CancelFollowupAction, ActionValue: def.ID, UserID: actor})
	}
	switch mode {
	case "tiered reconfigured":
		a.TieredApprovals = false
		check(s.db.SaveAccount(ctx, a, "mask"))
		check(s.db.Verify(ctx, a))
		click("U1", "after-change", "100.003")
		followup.RetireControls(ctx, s.db, c.client, a)
		followup.RetireControls(ctx, s.db, c.client, a)
		if schedules()[0].LastRunStatus != "skipped" || edits.Load() != 1 || denials.Load() != 1 {
			t.Fatal("stale cancellation after connection change")
		}
		return
	case "tiered missing reply", "button", "dm", "private review", "channel cancel":
		if !dm {
			revoked.Store(true)
			click("U1", "departed", "100.003")
			revoked.Store(false)
			if !schedules()[0].Enabled {
				t.Fatal("former channel member cancelled a follow-up")
			}
			click("U2", "click-1", "100.003")
			click("U1", "click-2", "100.999")
			if !schedules()[0].Enabled || denials.Load() != 2 {
				t.Fatal("another user or receipt cancelled a check")
			}
		}
		click("U1", "click-3", "100.003")
		var action store.IMInbound
		check(db.NewSelect().Model(&action).Where("account_id=? AND ts=?", a.ID, "click-3").Scan(ctx))
		if action.Status != "completed" || action.ActionValue != "" || action.RunID != p.RunID || action.SessionID != p.SessionID {
			t.Fatal("incorrect cancellation receipt", action.Status)
		}
	case "cancel while paused", "cancel by message", "tiered cancel":
		dispatch(&store.IMInbound{TS: "100.006", EventType: "message", UserID: "U1", Text: "Cancel my follow-up."})
		p = next()
		if !auto {
			if p.Kind != "approval" || !schedules()[0].Enabled {
				t.Fatal("no cancellation approval", p)
			}
			if mode == "cancel while paused" {
				check(s.send(ctx, c, a, p))
				_, err := s.runner.ReapIMApprovals(ctx)
				check(err)
				pending, item, err := st.PendingApprovals.FindCall(ctx, p.RunID, "cancel")
				check(err)
				click("U1", "cancel-before-decision", "100.003")
				if _, _, err := s.runner.ResolveOwnedCall(ctx, pending, item, true, "once", "", nil); !errors.Is(err, store.ErrNotFound) {
					t.Fatal("approval for an already cancelled check", err)
				}
				_, err = s.runner.ReapIMApprovals(ctx)
				check(err)
				run, err := s.db.GetRun(ctx, p.RunID)
				check(err)
				if _, err := st.PendingApprovals.Get(ctx, p.RunID); !errors.Is(err, store.ErrNotFound) || run.Status != "expired" || calls.Load() != 3 {
					t.Fatal("cancellation pause stayed active", err, run.Status, calls.Load())
				}
				break
			}
			decide(p, "cancel")
			p = next()
		}
		if p.Text != "Cancelled." || p.Kind != "reply" {
			t.Fatal(p)
		}
	case "channel stopped", "tiered fixed", "channel self fixed", "guarded fixed", "fixed", "channel fixed", "run", "revoked", "queued", "channel", "channel revoked", "channel revoke before send":
		due := time.Now().UTC().Truncate(time.Minute)
		_, err = db.ExecContext(ctx, "UPDATE im_followups SET run_at=? WHERE schedule_id=?", due, def.ID)
		check(err)
		tick, created, err := s.db.EnqueueSchedule(ctx, def, due, "", "im_pause_proactive")
		check(err)
		if !created {
			t.Fatal("not queued")
		}
		if mode == "channel stopped" {
			run, err := s.db.BeginSchedule(ctx, tick)
			check(err)
			check(s.db.Settle(ctx, run.ID, "cancelled", "Stopped.", nil))
			check(s.db.SweepSchedules(ctx, time.Now().Add(time.Hour)))
			if _, err := st.Sessions.Get(ctx, run.SessionID); !errors.Is(err, store.ErrNotFound) {
				t.Fatal("cancelled channel session retained", err)
			}
			if _, err := st.Sessions.Get(ctx, def.SessionID); err != nil || schedules()[0].LastRunStatus != "cancelled" {
				t.Fatal("lost source session or execution history", err)
			}
			return
		}
		if mode == "queued" {
			click("U1", "queued-click", "100.003")
			check(s.schedules(ctx, c, a))
			if calls.Load() != 2 {
				t.Fatal("cancelled queued check started")
			}
			break
		}
		revoked.Store(strings.HasSuffix(mode, "revoked"))
		awaitIM(t, func() bool {
			_, active := s.runner.Hub().ActiveRunForSession(def.SessionID)
			return !active
		})
		sourceSession.Store(def.SessionID)
		check(s.schedules(ctx, c, a))
		if revoked.Load() {
			if schedules()[0].LastRunStatus != "skipped" || calls.Load() != 2 {
				t.Fatal("executed after requester lost access")
			}
			return
		}
		if mode == "guarded fixed" {
			awaitIM(t, func() bool { return schedules()[0].LastRunStatus == "failed" })
			posts, err := s.db.NextPosts(ctx, a.ID)
			check(err)
			if len(posts) != 0 || calls.Load() != 2 {
				t.Fatal("guarded reminder was sent or generated", posts, calls.Load())
			}
			return
		}
		post := next()
		if post.ScheduleRunID != tick.ID || post.Text != expected || fixed && calls.Load() != 2 || post.Root != postToChannel || postToChannel && (post.ThreadTS != "" || post.SessionID == def.SessionID) || !postToChannel && post.ThreadTS != root {
			t.Fatal("wrong destination", post)
		}
		// Settlement changes the source receipt. An in-thread run also
		// announces its launch here, while channel posts start elsewhere.
		want := int32(1)
		if !postToChannel {
			want++
		}
		awaitIM(t, func() bool { return sourceChanges.Load() >= want })
		revoked.Store(mode == "channel revoke before send")
		check(s.send(ctx, c, a, post))
		if got := sourceChanges.Load(); got != want+1 {
			t.Fatal("expected one source notification for the receipt", got, want+1)
		}
		if revoked.Load() {
			if status := schedules()[0].LastRunStatus; status != "abandoned" {
				t.Fatal("expected withheld post", status)
			}
			return
		}
		if postToChannel {
			conv, err := s.db.Conversation(ctx, post.SessionID)
			check(err)
			if conv.ThreadTS != "300.001" {
				t.Fatal("new thread missing", conv)
			}
			original, err := s.db.Conversation(ctx, def.SessionID)
			check(err)
			if original.ThreadTS != root {
				t.Fatal("original thread rebound", original)
			}
		}
		click("U1", "late-click", "100.003")
		followup.RetireControls(ctx, s.db, c.client, a)
		if schedules()[0].LastRunStatus != "posted" || buttons.Load() != 1 || denials.Load() != 1 || edits.Load() != 1 {
			t.Fatal("incorrect delivery")
		}
		return
	}
	followup.RetireControls(ctx, s.db, c.client, a)
	followup.RetireControls(ctx, s.db, c.client, a)
	if row := schedules()[0]; row.Enabled || row.LastRunStatus != "cancelled" || edits.Load() != 1 {
		t.Fatal("not cancelled", row, edits.Load())
	}
}
