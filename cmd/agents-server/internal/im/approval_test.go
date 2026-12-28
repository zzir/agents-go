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

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge/bridgetest"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func TestIMApprovalSummary(t *testing.T) {
	for _, tool := range []string{"exec_command", "write_file", "apply_patch", "private-tool", "submit_plan", "memory_move", "memory_edit", "memory_write", "memory_delete"} {
		call := store.PendingToolCall{ToolCallID: "private-id", ToolName: tool, Arguments: "private-arguments", MemoryPreview: &store.MemoryPreview{Path: "agent/private-name", Before: "private-before", After: "private-after", Version: "a0e1"}}
		text, buttons := approvalSummary(call)
		if strings.Contains(text, "private") || buttons == (strings.HasPrefix(tool, "memory_") || tool == "submit_plan") {
			t.Fatalf("%q %q buttons=%v", tool, text, buttons)
		}
	}
}

func TestIMApprovalFromSlack(t *testing.T) {
	t.Run("approve", func(t *testing.T) { testIMApprovalFromSlack(t, slack.ApproveAction, false) })
	t.Run("reject", func(t *testing.T) { testIMApprovalFromSlack(t, slack.RejectAction, false) })
	t.Run("reject vs workbench approve", func(t *testing.T) { testIMApprovalFromSlack(t, slack.RejectAction, true) })
}

func testIMApprovalFromSlack(t *testing.T, action string, race bool) {
	t.Helper()
	ctx := t.Context()
	db := testdb.New(t)
	runner := bridgetest.NewRunner(t, db)
	st := runner.Deps.Stores
	if _, err := st.Users.EnsureLocalUser(ctx); err != nil {
		t.Fatal(err)
	}
	var requests, edits, posts, segments atomic.Int32
	runner.OnRunAttach = func(string) { segments.Add(1) }
	const question = "Translate the release note 'Memory updated' into Chinese."
	const answer = "记忆已更新。"
	model := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if requests.Add(1) > 1 {
			var request struct{ Input json.RawMessage }
			if err := json.NewDecoder(req.Body).Decode(&request); err != nil {
				t.Error(err)
			}
			input := string(request.Input)
			if !strings.Contains(input, question) || !strings.Contains(input, "history_search") ||
				strings.Contains(input, "private-name") || strings.Contains(input, "private-content") {
				t.Error("unexpected work after sibling approvals", input)
			}
			fakeReply(w, answer)
			return
		}
		fakeOutput(w, []any{
			map[string]string{"type": "function_call", "status": "completed", "id": "fc_search", "call_id": "search", "name": "history_search", "arguments": `{"query":"help"}`},
			map[string]string{"type": "function_call", "status": "completed", "id": "fc_write", "call_id": "write", "name": "memory_write", "arguments": fmt.Sprintf(`{"path":"chat/private-name","text":"private-content","source":"summary","work":[%q]}`, question)},
		})
	}))
	defer model.Close()
	transport := http.DefaultTransport
	http.DefaultTransport = model.Client().Transport
	defer func() { http.DefaultTransport = transport }()
	provider := &store.Provider{Name: "mock", OwnerID: store.LocalUserID, Scope: store.ScopeGlobal, APIKey: "test", BaseURL: model.URL}
	if err := st.Providers.Create(ctx, provider); err != nil {
		t.Fatal(err)
	}
	agent := &store.AgentConfig{Name: "helper", OwnerID: store.LocalUserID, Model: "gpt-test", ProviderID: provider.ID, Memory: store.MemoryGroup{Tools: true, HistoryTools: true}, Approval: store.ApprovalGroup{ApproveTools: store.StringList{"history_search", "memory_write"}}}
	if err := st.AgentConfigs.Create(ctx, agent); err != nil {
		t.Fatal(err)
	}
	a := &store.IMAccount{Name: "assistant", OwnerID: store.LocalUserID, AgentConfigID: agent.ID, Enabled: true, BotToken: "bot", AppToken: "app", Members: store.StringList{"U1"}, Approvers: store.StringList{"U2", "U3"}}
	if err := testdb.CreateIMAccount(ctx, st.IM, a, "********"); err != nil {
		t.Fatal(err)
	}
	a.TeamID, a.AppID, a.BotID, a.BotUserID = "T", "A", "B", "UB"
	if err := st.IM.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	place := &store.IMPlace{ID: store.NewID(), AccountID: a.ID, ChannelID: "C", Name: "science"}
	if _, err := db.NewInsert().Model(place).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	scope := store.MemoryScope{Kind: "chat", ID: place.ID}
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/conversations.info":
			_, _ = io.WriteString(w, `{"ok":true,"channel":{"id":"C","name":"science","is_channel":true,"is_member":true,"is_shared":false}}`)
		case "/api/users.info":
			_, _ = fmt.Fprintf(w, `{"ok":true,"user":{"id":%q,"team_id":"T","name":"Ada","is_bot":false,"is_restricted":false,"is_ultra_restricted":false,"deleted":false}}`, req.FormValue("user"))
		case "/api/conversations.members":
			_, _ = io.WriteString(w, `{"ok":true,"members":["U1","U2"]}`)
		case "/api/chat.postMessage":
			body, _ := io.ReadAll(req.Body)
			n := posts.Add(1)
			if n == 2 {
				if !strings.Contains(string(body), "approval from the workbench owner") || !strings.Contains(string(body), `"thread_ts":"100.001"`) ||
					strings.Contains(string(body), "private-") || strings.Contains(string(body), "action_id") || strings.Contains(string(body), "memory") || strings.Contains(string(body), "https://") {
					t.Error("unsafe or missing status", string(body))
				}
			} else if n != 1 || strings.Contains(string(body), "private-") || !strings.Contains(string(body), "https://workbench.test/#/session/") ||
				!strings.Contains(string(body), "Approval requested (1/1)") || !strings.Contains(string(body), `"action_id":"approve"`) {
				t.Error("unsafe approval post or missing control", string(body))
			}
			_, _ = fmt.Fprintf(w, `{"ok":true,"channel":"C","ts":"101.%03d"}`, n)
		case "/api/chat.update":
			body, _ := io.ReadAll(req.Body)
			if !strings.Contains(string(body), `"blocks":[]`) || strings.Contains(string(body), "private-") {
				t.Error("unexpected update", string(body))
			}
			if edits.Load() == 1 && (!strings.Contains(string(body), `"ts":"101.002"`) ||
				!strings.Contains(string(body), "Memory updated") && !strings.Contains(string(body), "not approved")) {
				t.Error("workbench decision did not edit the status", string(body))
			}
			edits.Add(1)
			_, _ = io.WriteString(w, `{"ok":true}`)
		default:
			t.Errorf("unexpected endpoint %s", req.URL.Path)
		}
	}))
	defer remote.Close()
	s := New(runner, "https://workbench.test")
	c := &connection{account: *a, client: slack.NewTestClient("bot", "app", remote.URL), status: "connected", wake: make(chan struct{}, 1)}
	s.accounts[a.ID] = c
	in := &store.IMInbound{AccountID: a.ID, Version: a.Version, EventType: "message", ChannelID: "C", ThreadTS: "100.001", TS: "100.001", UserID: "U1", Text: "Save a summary of the help discussion. " + question}
	if err := st.IM.Receive(ctx, in); err != nil {
		t.Fatal(err)
	}
	if err := s.dispatch(ctx, c, a, in); err != nil {
		t.Fatal(err)
	}
	var run *store.IMRun
	awaitIM(t, func() bool {
		rows, _ := st.IM.OpenRuns(ctx, a.ID)
		if len(rows) == 1 && rows[0].Status == "paused" {
			run = &rows[0]
			return true
		}
		return false
	})
	send := func() string {
		t.Helper()
		rows, err := st.IM.NextPosts(ctx, a.ID)
		if err != nil || len(rows) != 1 {
			t.Fatalf("posts %+v %v", rows, err)
		}
		token, err := st.IM.ThreadApprovalToken(ctx, &rows[0])
		if err != nil {
			t.Fatal(err)
		}
		if err := s.send(ctx, c, a, &rows[0]); err != nil {
			t.Fatal(err)
		}
		return token
	}
	token := send()
	if token == "" {
		t.Fatal("wrong public buttons")
	}
	old, oldCall, err := st.PendingApprovals.FindCall(ctx, run.ID, "write")
	if err != nil {
		t.Fatal(err)
	}
	click := func(user, ts, actionID string) *store.IMInbound {
		t.Helper()
		event := &store.IMInbound{AccountID: a.ID, Version: a.Version, EventType: "action", ActionID: actionID, ActionValue: token, MessageTS: "101.001", ChannelID: "C", ThreadTS: in.ThreadTS, TS: "action:" + ts, UserID: user}
		if err := st.IM.Receive(ctx, event); err != nil {
			t.Fatal(err)
		}
		return event
	}
	dispatch := func(event *store.IMInbound) {
		t.Helper()
		if err := s.dispatch(ctx, c, a, event); err != nil {
			t.Fatal(err)
		}
	}
	dispatch(click("U1", "102.001", action))
	dispatch(click("U3", "102.002", action))
	pending, search, err := st.PendingApprovals.FindCall(ctx, run.ID, "search")
	if err != nil {
		t.Fatal("initiator or non-member approved", err)
	}
	event := click("U2", "102.003", action)
	actor, approved := event.UserID, action == slack.ApproveAction
	if race {
		// Both paths must see the same live pause before either can claim it.
		var arrivals atomic.Int32
		ready := make(chan struct{})
		runner.IMCheck = func(ctx context.Context, r *store.IMRun) error {
			if err := s.checkRun(ctx, r); err != nil {
				return err
			}
			if arrivals.Add(1) == 2 {
				close(ready)
			}
			select {
			case <-ready:
				return nil
			case <-time.After(5 * time.Second):
				return errors.New("approval contenders did not meet")
			}
		}
		result := make(chan error, 1)
		go func() { result <- s.decide(ctx, c.client, a, event) }()
		_, _, ownerErr := runner.ResolveOwnedCall(ctx, pending, search, true, "once", "", nil)
		slackErr := <-result
		if (ownerErr == nil) == (slackErr == nil) {
			t.Fatalf("want one winner, owner=%v Slack=%v", ownerErr, slackErr)
		}
		loser := ownerErr
		if ownerErr == nil {
			actor, approved, loser = a.OwnerID, true, slackErr
		}
		if _, busy := errors.AsType[bridge.ErrSessionBusy](loser); !busy && !errors.Is(loser, store.ErrNotFound) {
			t.Fatalf("unexpected competing decision error: %v", loser)
		}
	} else {
		dispatch(event)
	}
	awaitIM(t, func() bool {
		r, err := st.IM.GetRun(ctx, run.ID)
		return err == nil && r.Status == "paused" && r.Pause == 2 && r.Initiator == "U1"
	})
	if actor == a.OwnerID {
		dispatch(event) // the queued click must now be stale
	}
	var card store.IMApproval
	if err := db.NewSelect().Model(&card).Where("token=?", token).Scan(ctx); err != nil {
		t.Fatal(err)
	}
	if card.DecidedBy != actor || (approved && card.Status != "approved") || (!approved && card.Status != "rejected") {
		t.Fatalf("wrong decision: %s by %s", card.Status, card.DecidedBy)
	}
	s.updateApprovalCards(ctx, c.client, a)
	if rows, err := st.IM.NextPosts(ctx, a.ID); err != nil || edits.Load() != 1 || len(rows) != 1 || rows[0].Kind != "approval_status" {
		t.Fatal("a memory-only pause should show only a status", rows, err)
	}
	if token := send(); token != "" {
		t.Fatal("status granted approval rights")
	}
	dispatch(click("U2", "102.004", slack.ApproveAction))
	if _, _, err := runner.ApproveMemoryAt(ctx, old, oldCall, "chat"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("old UI took new pause", err)
	}
	current, call, err := st.PendingApprovals.FindCall(ctx, run.ID, "write")
	if err != nil || call.ApprovalID == oldCall.ApprovalID {
		t.Fatal("missing fresh pause", err)
	}
	if approved {
		if _, _, err := runner.ResolveOwnedCall(ctx, current, call, true, "once", "", nil); !errors.Is(err, store.ErrIMAccess) {
			t.Fatal("accepted approval without a destination", err)
		}
		if _, _, err := runner.ApproveMemoryAt(ctx, current, call, "user"); !errors.Is(err, store.ErrIMAccess) {
			t.Fatal("accepted invalid target", err)
		}
		if _, _, err := runner.ApproveMemoryAt(ctx, current, call, "agent"); err != nil {
			t.Fatal(err)
		}
		scope = store.MemoryScope{Kind: store.MemoryScopeIMAgent, ID: a.ID}
	} else if _, _, err := runner.ResolveOwnedCall(ctx, current, call, false, "once", "", nil); err != nil {
		t.Fatal(err)
	}
	awaitIM(t, func() bool {
		r, err := st.IM.GetRun(ctx, run.ID)
		return err == nil && r.Status == "completed"
	})
	s.updateApprovalCards(ctx, c.client, a)
	s.updateApprovalCards(ctx, c.client, a)
	if edits.Load() != 2 || posts.Load() != 2 || requests.Load() != 2 || segments.Load() != 3 {
		t.Fatal("unexpected effects", edits.Load(), posts.Load(), requests.Load(), segments.Load())
	}
	if rows, err := st.IM.NextPosts(ctx, a.ID); err != nil || len(rows) != 1 || rows[0].Kind != "reply" || rows[0].Text != answer {
		t.Fatal("expected only the work result after resuming", rows, err)
	}
	note, err := st.Memories.GetByKey(ctx, scope, "private-name")
	if approved && (err != nil || note.Content != "private-content") || !approved && !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("write approved=%v, memory=%v, err=%v", approved, note, err)
	}
}
