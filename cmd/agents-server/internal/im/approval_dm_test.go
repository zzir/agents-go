package im

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func TestPrivateApproval(t *testing.T) {
	for _, mode := range []string{"approve", "reject", "workbench", "sensitive", "wrong DM", "guest"} {
		t.Run(mode, func(t *testing.T) { testPrivateApproval(t, mode) })
	}
}

func testPrivateApproval(t *testing.T, mode string) {
	t.Helper()
	ctx := t.Context()
	s, a := testDeliveryService(t, testdb.New(t))
	st := s.runner.Deps.Stores
	s.baseURL = "https://workbench.test"
	// U2 can review the notice but cannot ask questions or access U1's DM.
	a.DMApprover = "U2"
	a.Approvers = store.StringList{"U3"}
	blocked := mode == "wrong DM" || mode == "guest"
	var models, notices, edits, replies atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/users.info":
			user := req.FormValue("user")
			_, _ = fmt.Fprintf(w, `{"ok":true,"user":{"id":%q,"team_id":"T","is_bot":false,"deleted":false,"is_restricted":%t,"is_ultra_restricted":false}}`, user, mode == "guest" && user == "U2")
		case "/api/conversations.open":
			if req.FormValue("users") != "U2" || mode == "guest" {
				t.Error("opened an unauthorized DM")
			}
			_, _ = fmt.Fprint(w, `{"ok":true,"channel":{"id":"D2"}}`)
		case "/api/conversations.info":
			channel := req.FormValue("channel")
			user := "U1"
			if channel == "D2" && mode != "wrong DM" {
				user = "U2"
			}
			_, _ = fmt.Fprintf(w, `{"ok":true,"channel":{"id":%q,"is_im":true,"user":%q}}`, channel, user)
		case "/responses", "/v1/responses":
			if models.Add(1) == 1 {
				tool, args := "memory_view", `{"path":"session/secret"}`
				if mode == "sensitive" {
					tool, args = "memory_write", `{"path":"session/secret","text":"secret-value"}`
				}
				fakeOutput(w, []any{map[string]string{"type": "function_call", "status": "completed", "id": "fc_one", "call_id": "one", "name": tool, "arguments": args}})
				return
			}
			fakeResponse(w, "finished")
		case "/api/chat.postMessage", "/api/chat.update":
			var msg map[string]any
			if err := json.NewDecoder(req.Body).Decode(&msg); err != nil {
				t.Error(err)
			}
			body := fmt.Sprint(msg)
			if strings.Contains(body, "secret") {
				t.Error("private proposal disclosed")
			}
			if req.URL.Path == "/api/chat.update" {
				want := "Rejected."
				if mode == "approve" {
					want = "Approved once."
				}
				if msg["text"] != want || fmt.Sprint(msg["blocks"]) != "[]" || msg["ts"] != "102.001" {
					t.Error("wrong card edit", msg)
				}
				edits.Add(1)
				_, _ = fmt.Fprint(w, `{"ok":true}`)
				return
			}
			switch msg["channel"] {
			case "D1":
				if msg["thread_ts"] != "100.001" || strings.Contains(body, "action_id") {
					t.Error("requester gained approval authority")
				}
				if msg["markdown_text"] == "finished" {
					replies.Add(1)
				} else if !strings.Contains(body, "Approval requested") || !strings.Contains(body, "your Slack identity and the type of operation") {
					t.Error("expected the reviewer notice only on the approval request", body)
				}
			case "D2":
				if blocked || msg["thread_ts"] != nil || !strings.Contains(body, "<@U1>") || !strings.Contains(body, "https://workbench.test/#/session/") ||
					strings.Contains(body, "action_id:approve") != (mode != "sensitive") {
					t.Error("wrong private audience or controls")
				}
				notices.Add(1)
			default:
				t.Error("wrong destination")
			}
			_, _ = fmt.Fprintf(w, `{"ok":true,"channel":%q,"ts":"102.001"}`, msg["channel"])
		default:
			t.Error(req.URL.Path)
		}
	}))
	defer remote.Close()
	pv := &store.Provider{Name: "model", OwnerID: a.OwnerID, Scope: store.ScopeGlobal, APIKey: "test", BaseURL: remote.URL}
	if err := st.Providers.Create(ctx, pv); err != nil {
		t.Fatal(err)
	}
	ac, err := st.AgentConfigs.Get(ctx, a.AgentConfigID)
	if err != nil {
		t.Fatal(err)
	}
	ac.Model, ac.ProviderID, ac.Approval.Mode = "gpt-test", pv.ID, store.ApprovalModeAlways
	if err := st.AgentConfigs.Update(ctx, ac.ID, ac, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.db.SaveAccount(ctx, a, "mask"); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	c := &connection{account: *a, client: slack.NewTestClient("bot", "app", remote.URL), status: "connected", wake: make(chan struct{}, 1)}
	s.accounts[a.ID] = c
	in := receiveDM(t, s, a, "100.001", "100.001")
	if err := s.dispatch(ctx, c, a, in); err != nil {
		t.Fatal(err)
	}
	var run store.IMRun
	awaitIM(t, func() bool {
		rows, _ := s.db.OpenRuns(ctx, a.ID)
		if len(rows) == 1 && rows[0].Status == "paused" {
			run = rows[0]
			return true
		}
		return false
	})
	var token string
	for range 2 {
		posts, err := s.db.NextPosts(ctx, a.ID)
		if err != nil {
			t.Fatal(err)
		}
		for i := range posts {
			p := &posts[i]
			if p.Kind == "approval_dm" {
				token, err = s.db.ApprovalToken(ctx, p)
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := s.send(ctx, c, a, p); err != nil {
				t.Fatal(err)
			}
		}
	}
	pending, call, err := st.PendingApprovals.FindCall(ctx, run.ID, "one")
	if err != nil || (mode == "sensitive") != (token == "") {
		t.Fatal("missing pause or incorrect capability", err)
	}
	if mode == "approve" || mode == "reject" {
		click := &store.IMInbound{AccountID: a.ID, Version: a.Version, EventType: "action", DM: true, ActionID: mode, ActionValue: token, MessageTS: "102.001", ChannelID: "D2", ThreadTS: "102.001", TS: "action:103.001", UserID: "U2"}
		if err := s.db.Receive(ctx, click); err != nil {
			t.Fatal(err)
		}
		if err := s.decide(ctx, c.client, a, click); err != nil {
			t.Fatal(err)
		}
	} else if _, _, err := s.runner.ResolveOwnedCall(ctx, pending, call, false, "once", "", nil); err != nil {
		t.Fatal(err)
	}
	awaitIM(t, func() bool {
		current, _ := s.db.GetRun(ctx, run.ID)
		return current != nil && current.Status == "completed" && current.Initiator == "U1"
	})
	s.updateApprovalCards(ctx, c.client, a)
	s.updateApprovalCards(ctx, c.client, a)
	if err := s.send(ctx, c, a, nextDM(t, s, a)); err != nil {
		t.Fatal(err)
	}
	want := int32(1)
	if blocked {
		want = 0
	}
	if notices.Load() != want || edits.Load() != want+1 || replies.Load() != 1 || models.Load() != 2 {
		t.Fatal("unexpected effects", notices.Load(), edits.Load(), replies.Load(), models.Load())
	}
}

func TestIMChannelMemoryReviewsStayPrivate(t *testing.T) {
	ctx := t.Context()
	s, a := testDeliveryService(t, testdb.New(t))
	run := beginDM(t, s, a)
	run.Source, run.Destination, run.ChannelID, run.ThreadTS = "slack", "thread", "C1", "1.002"
	run.Proactive, run.ScheduleRunID = false, ""
	var calls []store.PendingToolCall
	for _, name := range []string{"memory_view", "memory_search", "memory_write", "memory_append", "memory_edit", "memory_move", "memory_delete"} {
		calls = append(calls, store.PendingToolCall{ToolName: name, ApprovalID: store.NewID(), ToolCallID: name})
	}
	raw, err := json.Marshal(calls)
	if err != nil {
		t.Fatal(err)
	}
	p := &store.PendingApproval{RunID: run.ID, SessionID: run.SessionID, State: "{}", ToolCalls: raw}
	if err := s.runner.Deps.PendingApprovals.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	if posts, err := s.approvalPosts(ctx, run); err != nil || len(posts) != 0 {
		t.Fatal("memory review reached a channel without private approvals", posts, err)
	}
	run.ChannelID = "D1"
	if posts, err := s.approvalPosts(ctx, run); err != nil || len(posts) != len(calls) {
		t.Fatal("original DM lost its notices", posts, err)
	}
}

func TestIMUnifiedApprovalRouting(t *testing.T) {
	ctx := t.Context()
	s, a := testDeliveryService(t, testdb.New(t))
	st := s.runner.Deps.Stores
	a.Approvers, a.DMApprover, a.UnifiedApprovals = store.StringList{"U1"}, "U1", true
	if err := s.db.SaveAccount(ctx, a, "mask"); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	r := beginDM(t, s, a)
	read := store.PendingToolCall{ToolCallID: "one", ApprovalID: store.NewID(), ToolName: "memory_view", Arguments: "private-input"}
	raw, _ := json.Marshal([]store.PendingToolCall{read})
	if err := st.PendingApprovals.Save(ctx, &store.PendingApproval{SessionID: r.SessionID, RunID: r.ID, State: "{}", ToolCalls: raw}); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{"slack", "wake", "followup", "peer"} {
		thread := *r
		thread.Source, thread.ChannelID, thread.Destination, thread.ThreadTS = source, "C1", "thread", "1.001"
		for _, active := range []bool{true, false} {
			thread.Proactive = active
			posts, err := s.approvalPosts(ctx, &thread)
			if err != nil || len(posts) != 1 || posts[0].Kind != "approval_dm" || !posts[0].Approval.DMButtons || strings.Contains(posts[0].Text, "private-input") {
				t.Fatalf("%s private routing failed: %v", source, err)
			}
		}
	}
	posts, err := s.approvalPosts(ctx, r)
	if err != nil || len(posts) != 1 || posts[0].Kind != "approval_dm" {
		t.Fatal("schedule did not use private review", err)
	}
	if err := s.db.Settle(ctx, r.ID, "paused", "", posts); err != nil {
		t.Fatal(err)
	}
	post := nextDM(t, s, a)
	if post.Root || post.ScheduleRunID != "" || post.ChannelID != "" || post.Kind != "approval_dm" || post.UserID != "U1" {
		t.Fatal("notice published a schedule")
	}
	token, err := s.db.ApprovalToken(ctx, post)
	if err != nil || token == "" {
		t.Fatal("no token", err)
	}
	post.ChannelID = "D1"
	if err := s.db.Sending(ctx, post, a.Version); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Receipt(ctx, post, "posted", "2.001", "", 0); err != nil {
		t.Fatal(err)
	}
	sess, err := st.Sessions.Get(ctx, r.SessionID)
	if err != nil || !sess.Hidden {
		t.Fatal("DM published a private session", err)
	}
	click := &store.IMInbound{AccountID: a.ID, Version: a.Version, EventType: "action", DM: true, ActionID: "approve", ActionValue: token, MessageTS: "2.001", ChannelID: "D1", ThreadTS: "2.001", TS: "action:3.001", UserID: "U1"}
	if err := s.db.Receive(ctx, click); err != nil {
		t.Fatal(err)
	}
	pending, err := st.PendingApprovals.Get(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	current, err := s.db.GetRun(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.db.Resume(ctx, current, store.IMDecision{Pending: pending, Call: read, Approve: true, Click: click}); err != nil {
		t.Fatal(err)
	}
	current, err = s.db.GetRun(ctx, r.ID)
	if err != nil || current.Status != "running" || current.Destination != "root" || current.Initiator != "U1" {
		t.Fatal("altered scheduled destination", err)
	}
	if _, err := s.db.ApprovalForClick(ctx, a, click); err == nil {
		t.Fatal("accepted repeated schedule decision")
	}
}

func TestIMReviewerSensitiveTools(t *testing.T) {
	for _, tool := range []string{"memory_view", "memory_search", "read_file", "list_files"} {
		text, buttons := reviewerNotice(store.PendingToolCall{ToolName: tool, Arguments: "private-args"}, 1, 1)
		if !buttons || strings.Contains(text, "private-") {
			t.Errorf("unexpected %s notice: %q", tool, text)
		}
	}
	for _, tool := range []string{"memory_write", "memory_edit", "memory_delete", "submit_plan", "exec_command", "apply_patch", "write_file", "unknown-private"} {
		text, buttons := reviewerNotice(store.PendingToolCall{ToolName: tool, Arguments: "private-args", MemoryPreview: &store.MemoryPreview{Path: "session/private-file", Before: "private-note"}}, 1, 1)
		if buttons || strings.Contains(text, "private-") {
			t.Errorf("unsafe %s approval: %q", tool, text)
		}
	}
}

func TestIMScheduledRootLeavesPrivateReceiptIndependent(t *testing.T) {
	ctx := t.Context()
	s, a := testDeliveryService(t, testdb.New(t))
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	a.Approvers, a.DMApprover, a.UnifiedApprovals = store.StringList{"U1"}, "U1", true
	check(s.db.SaveAccount(ctx, a, "mask"))
	check(s.db.Verify(ctx, a))
	r := beginDM(t, s, a)
	call := store.PendingToolCall{ToolCallID: "call", ApprovalID: store.NewID(), ToolName: "memory_view", Arguments: "{}"}
	raw, _ := json.Marshal([]store.PendingToolCall{call})
	pa := s.runner.Deps.PendingApprovals
	check(pa.Save(ctx, &store.PendingApproval{SessionID: r.SessionID, RunID: r.ID, State: "{}", ToolCalls: raw}))
	posts, err := s.approvalPosts(ctx, r)
	check(err)
	check(s.db.Settle(ctx, r.ID, "paused", "", posts))
	dm := nextDM(t, s, a)
	dm.ChannelID = "D1"
	check(s.db.Sending(ctx, dm, a.Version))
	check(s.db.Receipt(ctx, dm, "unknown", "", "lost", 0))
	pending, err := pa.Get(ctx, r.ID)
	check(err)
	current, err := s.db.GetRun(ctx, r.ID)
	check(err)
	check(s.db.Resume(ctx, current, store.IMDecision{Pending: pending, Call: call, Approve: true}))
	check(s.db.Settle(ctx, r.ID, "completed", "news", []store.IMOutbound{{Kind: "reply", Text: "news", Part: 1, Parts: 1}}))
	root := nextDM(t, s, a)
	check(s.db.Sending(ctx, root, a.Version))
	check(s.db.Receipt(ctx, root, "posted", "10.001", "", 0))
	card, err := s.db.GetPost(ctx, dm.ID)
	check(err)
	busy, err := s.db.ThreadBusy(ctx, a.ID, "D1", "10.001")
	check(err)
	if busy || card.ThreadTS != "" || card.Generation != "" || card.Status != "unknown" || card.ScheduleRunID != "" {
		t.Errorf("root delivered but private card status=%q thread=%q; business thread busy=%v", card.Status, card.ThreadTS, busy)
	}

	check(s.db.ResolvePost(ctx, a, card.ID, card.Version, "posted", "9.001"))
	updates, err := s.db.CardUpdates(ctx, a)
	check(err)
	if len(updates) != 1 || !updates[0].Direct || updates[0].PostedTS != "9.001" || updates[0].Status != "approved" {
		t.Fatal("late DM receipt lost the workbench decision", updates)
	}
}
