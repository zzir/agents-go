package im

import (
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

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

// Asking for meeting notes used to pause the entire automatic reply when the
// model tried to keep a copy before answering. No approval appeared in Slack.
func TestIMActiveReplyBeforeMemoryReview(t *testing.T) {
	t.Run("reject session note", func(t *testing.T) {
		testActiveMemoryReview(t, store.MemoryScopeSession, nil, false, "")
	})
	t.Run("approve explicitly gated chat note", func(t *testing.T) {
		testActiveMemoryReview(t, store.MemoryScopeChat, store.StringList{"memory_write"}, true, "")
	})
}

func TestIMMemoryApprovalDM(t *testing.T) {
	for _, mode := range []string{"approve", "approve_agent", "reject", "workbench", "left channel", "nonmember"} {
		t.Run(mode, func(t *testing.T) {
			testActiveMemoryReview(t, store.MemoryScopeChat, nil, mode == "approve" || mode == "approve_agent" || mode == "workbench", mode)
		})
	}
}

func testActiveMemoryReview(t *testing.T, scope string, tools store.StringList, approve bool, review string) {
	t.Helper()
	ctx := t.Context()
	s, a := testDeliveryService(t, testdb.New(t))
	st := s.runner.Deps.Stores
	const (
		meeting  = "Summarize two action items. Alex drafts the guide by Tuesday. Sam tests it by Friday. Keep a note in "
		answer   = "Alex: draft the guide by Tuesday. Sam: test it by Friday."
		followup = "Who tests the guide?"
		file     = "meeting.md"
		root     = "1.001"
	)
	path := scope + "/" + file
	requestText := meeting + path
	var calls, segments, posts atomic.Int32
	s.runner.OnRunAttach = func(string) { segments.Add(1) }
	model := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		input := string(body)
		if strings.Contains(input, "Decide whether a Slack assistant") {
			fakeResponse(w, `{"decision":"reply"}`)
			return
		}
		switch calls.Add(1) {
		case 1:
			if !strings.Contains(input, requestText) || !strings.Contains(input, "memory_write") {
				t.Error("missing meeting or memory tool")
			}
			if !strings.Contains(input, "reply_to_chat") || !strings.Contains(input, "preserve the supplied deadlines and weekdays") ||
				strings.Contains(input, "say the change has not been applied") {
				t.Error("channel instructions must preserve deadlines and omit memory review details")
			}
			fakeOutput(w, []any{map[string]string{
				"type": "function_call", "status": "completed", "id": "fc_notes",
				"call_id": "notes", "name": "memory_write", "arguments": fmt.Sprintf(`{"path":%q,"text":%q}`, path, answer),
			}})
		case 2:
			var request struct {
				Input []struct {
					Type   string `json:"type"`
					Output string `json:"output"`
				} `json:"input"`
			}
			if err := json.Unmarshal(body, &request); err != nil {
				t.Error(err)
			}
			var receipt struct {
				Applied *bool  `json:"applied"`
				Status  string `json:"status"`
				Message string `json:"message"`
			}
			for _, item := range request.Input {
				if item.Type == "function_call_output" {
					if err := json.Unmarshal([]byte(item.Output), &receipt); err != nil {
						t.Error(err)
					}
				}
			}
			if receipt.Applied == nil || *receipt.Applied || receipt.Status != "" ||
				!strings.Contains(receipt.Message, "reply_to_chat") || strings.Contains(receipt.Message, "File unchanged") {
				t.Error("a private review must not supply status copy to the model")
			}
			// Ordinary assistant text in the same turn must stay private.
			fakeOutput(w, []any{map[string]any{"type": "message", "id": "m1", "status": "completed", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": "Review the private draft in " + path}}}, replyCall("reply", answer)})
		case 3:
			if !strings.Contains(input, followup) {
				t.Error("missing follow-up question")
			}
			fakeReply(w, "Sam.")
		default:
			t.Error("unexpected model call")
			fakeResponse(w, "unexpected")
		}
	}))
	defer model.Close()
	old := http.DefaultTransport
	http.DefaultTransport = model.Client().Transport
	defer func() { http.DefaultTransport = old }()
	provider := &store.Provider{Name: "mock", Scope: store.ScopeGlobal, OwnerID: a.OwnerID, APIKey: "test", BaseURL: model.URL}
	if err := st.Providers.Create(ctx, provider); err != nil {
		t.Fatal(err)
	}
	agent, err := st.AgentConfigs.Get(ctx, a.AgentConfigID)
	if err != nil {
		t.Fatal(err)
	}
	agent.ProviderID = provider.ID
	agent.Approval = store.ApprovalGroup{Mode: store.ApprovalModeOnChange, ApproveTools: tools}
	if err := st.AgentConfigs.Update(ctx, agent.ID, agent, nil); err != nil {
		t.Fatal(err)
	}
	a.ResponseMode, a.Description = "active", "Summarize meetings and identify action items."
	a.Channels, a.Members = store.StringList{"C1"}, store.StringList{"U1", "U2"}
	if review != "" {
		a.DMApprover, a.UnifiedApprovals = "U2", true
	}
	applyTestBehavior(t, s.db, a)
	if err := s.db.SaveAccount(ctx, a, "********"); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	var notices, edits atomic.Int32
	var left atomic.Bool
	left.Store(review == "nonmember")
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/users.info":
			_, _ = fmt.Fprintf(w, `{"ok":true,"user":{"id":%q,"team_id":"T","name":"Member","is_bot":false,"is_restricted":false,"is_ultra_restricted":false,"deleted":false}}`, req.FormValue("user"))
		case "/api/conversations.members":
			if req.FormValue("channel") != "C1" {
				t.Error("checked wrong membership")
			}
			if left.Load() {
				_, _ = io.WriteString(w, `{"ok":true,"members":["U1"]}`)
			} else {
				_, _ = io.WriteString(w, `{"ok":true,"members":["U1","U2"]}`)
			}
		case "/api/conversations.open":
			if req.FormValue("users") != "U2" || left.Load() {
				t.Error("wrong DM recipient")
			}
			_, _ = io.WriteString(w, `{"ok":true,"channel":{"id":"D2"}}`)
		case "/api/conversations.info":
			if req.FormValue("channel") == "D2" {
				_, _ = io.WriteString(w, `{"ok":true,"channel":{"id":"D2","user":"U2","is_im":true}}`)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true,"channel":{"id":"C1","name":"team","is_channel":true,"is_member":true,"is_shared":false}}`)
		case "/api/conversations.replies":
			_, _ = fmt.Fprintf(w, `{"ok":true,"messages":[{"ts":%q,"user":"U1","text":%q},{"ts":"1.002","user":"U","bot_id":"B","app_id":"A","text":%q}]}`, root, meeting, answer)
		case "/api/chat.update":
			var edit map[string]any
			want := "Memory proposal rejected."
			if approve {
				want = "Memory updated."
			}
			if err := json.NewDecoder(req.Body).Decode(&edit); err != nil || edit["channel"] != "D2" || edit["ts"] != "7.001" || edit["text"] != want || fmt.Sprint(edit["blocks"]) != "[]" {
				t.Error("wrong memory review edit")
			}
			edits.Add(1)
			_, _ = io.WriteString(w, `{"ok":true}`)
		case "/api/chat.postMessage":
			var payload map[string]any
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Error(err)
			}
			if payload["channel"] == "D2" {
				blocks := fmt.Sprint(payload["blocks"])
				if review == "" || posts.Load() != 1 || payload["thread_ts"] != nil || strings.Contains(fmt.Sprint(payload["text"]), answer) ||
					!strings.Contains(blocks, "Agent draft\n"+answer) || !strings.Contains(blocks, path) || !strings.Contains(blocks, "<#C1>") ||
					!strings.Contains(blocks, "action_id:approve_agent") || !strings.Contains(blocks, "action_id:approve_chat") || !strings.Contains(blocks, "action_id:reject") || strings.Contains(blocks, meeting) {
					t.Error("wrong approval DM content or ordering")
				}
				notices.Add(1)
				_, _ = io.WriteString(w, `{"ok":true,"channel":"D2","ts":"7.001"}`)
				return
			}
			n := posts.Add(1)
			want := answer
			if n == 2 {
				want = "Sam."
			}
			if payload["channel"] != "C1" || payload["thread_ts"] != root ||
				payload["markdown_text"] != want || payload["blocks"] != nil || payload["text"] != nil {
				t.Errorf("unexpected Slack reply %v", payload)
			}
			_, _ = fmt.Fprintf(w, `{"ok":true,"channel":"C1","ts":"1.%03d"}`, 2*n)
		default:
			t.Errorf("unexpected Slack API %s", req.URL.Path)
		}
	}))
	defer remote.Close()
	c := &connection{account: *a, client: slack.NewTestClient("bot", "app", remote.URL), status: "connected"}
	s.accounts[a.ID] = c
	question := func(user, ts, text string) store.IMOutbound {
		t.Helper()
		if err := s.receive(ctx, a, slack.Event{Type: "message", ChannelID: "C1", UserID: user, TS: ts, ThreadTS: root, Text: text, Ordinary: true}); err != nil {
			t.Fatal(err)
		}
		for _, kind := range []string{"candidate", "automatic"} {
			rows, err := s.db.Queue(ctx, a.ID)
			if err != nil || len(rows) != 1 || rows[0].EventType != kind {
				t.Fatalf("expected one %s, got %v, %v", kind, rows, err)
			}
			if kind == "candidate" {
				rows[0].CreatedAt = time.Now().Add(-time.Second)
			}
			if err := s.dispatch(ctx, c, a, &rows[0]); err != nil {
				t.Fatal(err)
			}
			s.wg.Wait()
		}
		var p store.IMOutbound
		awaitIM(t, func() bool {
			runs, err := s.db.OpenRuns(ctx, a.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(runs) == 1 && runs[0].Status == "paused" {
				t.Fatal("automatic reply paused for memory approval")
			}
			next, err := s.db.NextPosts(ctx, a.ID)
			if err != nil || len(next) == 0 {
				return false
			}
			if len(next) != 1 || next[0].Kind != "reply" {
				t.Fatalf("expected only a reply, got %v", next)
			}
			p = next[0]
			return true
		})
		return p
	}
	proposals := func(want int) []store.IMMemoryProposal {
		t.Helper()
		rows, err := s.db.MemoryProposals(ctx, a.OwnerID)
		if err != nil || len(rows) != want {
			t.Fatalf("want %d proposals, got %d: %v", want, len(rows), err)
		}
		return rows
	}
	first := question("U1", root, requestText)
	run, err := s.db.GetRun(ctx, first.RunID)
	if err != nil || !run.Proactive || run.Status != "completed" || run.Pause != 0 {
		t.Fatal("automatic run did not finish without pausing", run, err)
	}
	if first.Text != answer || run.Result != answer {
		t.Fatalf("a private receipt reached the channel result: %q, %q", first.Text, run.Result)
	}
	if paused, err := st.PendingApprovals.ListBySession(ctx, first.SessionID); err != nil || len(paused) != 0 {
		t.Fatal("unexpected blocking approval", paused, err)
	}
	sc := store.MemoryScope{Kind: scope, ID: run.PlaceID}
	if review == "approve_agent" {
		sc = store.MemoryScope{Kind: store.MemoryScopeIMAgent, ID: run.AccountID}
	}
	if scope == store.MemoryScopeSession {
		sc.ID, sc.Gen = run.SessionID, run.SessionGen
	}
	checkMemory := func(written bool) {
		t.Helper()
		row, err := st.Memories.GetByKey(ctx, sc, file)
		if !written {
			if !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("unexpected memory before approval: %v, %v", row, err)
			}
			return
		}
		if err != nil || row.Content != answer || row.WrittenBy != store.MemoryWrittenByModel {
			t.Fatalf("wrong memory after approval: %v, %v", row, err)
		}
	}
	checkMemory(false)
	proposals(0)
	if err := s.send(ctx, c, a, &first); err != nil {
		t.Fatal(err)
	}
	proposal := proposals(1)[0]
	if proposal.AccountID != a.ID || proposal.RunID != run.ID || proposal.SessionID != run.SessionID ||
		proposal.ToolName != "memory_write" || proposal.Preview.Path != path || proposal.Preview.After != answer {
		t.Fatal("wrong memory review", proposal)
	}
	var token string
	if review != "" {
		for range 2 {
			if err := s.db.QueueMemoryReviews(ctx, a); err != nil {
				t.Fatal(err)
			}
		}
		pending, err := s.db.NextPosts(ctx, a.ID)
		if err != nil || len(pending) != 1 || pending[0].Kind != "approval_dm" {
			t.Fatal("expected one review", err)
		}
		token, _, err = s.db.DMApprovalForPost(ctx, &pending[0])
		if err != nil || token == "" {
			t.Fatal("missing DM controls", err)
		}
		if err := s.send(ctx, c, a, &pending[0]); err != nil {
			t.Fatal(err)
		}
		if review == "left channel" {
			left.Store(true)
		}
	}
	// An allowed teammate can continue in the same thread before the owner decides.
	if busy, err := s.db.ThreadBusy(ctx, a.ID, first.ChannelID, root); err != nil || busy {
		t.Fatal("pending review held the thread", err)
	}
	second := question("U2", "1.003", followup)
	if second.SessionID != run.SessionID || second.RunID == run.ID {
		t.Fatal("follow-up did not use the original thread")
	}
	if err := s.send(ctx, c, a, &second); err != nil {
		t.Fatal(err)
	}
	checkMemory(false)
	if review == "approve_agent" || review == "approve" || review == "reject" || review == "left channel" {
		action := "reject"
		if approve || review == "left channel" {
			action = "approve_chat"
			if review == "approve_agent" {
				action = review
			}
		}
		click := &store.IMInbound{AccountID: a.ID, Version: a.Version, EventType: "action", DM: true, ActionID: action, ActionValue: token, MessageTS: "7.001", ChannelID: "D2", ThreadTS: "7.001", TS: "action:8.001", UserID: "U2"}
		if err := s.db.Receive(ctx, click); err != nil {
			t.Fatal(err)
		}
		if err := s.dispatch(ctx, c, a, click); err != nil {
			t.Fatal(err)
		}
		if review == "left channel" {
			proposals(1)
			checkMemory(false)
		} else if err := s.db.DecideMemoryProposal(ctx, a.OwnerID, proposal.ID, !approve, ""); !errors.Is(err, store.ErrNotFound) {
			t.Fatal("accepted second decision", err)
		}
	}
	if review != "approve_agent" && review != "approve" && review != "reject" {
		target := ""
		if approve && scope == store.MemoryScopeChat {
			target = scope
		}
		if err := s.db.DecideMemoryProposal(ctx, a.OwnerID, proposal.ID, approve, target); err != nil {
			t.Fatal(err)
		}
	}
	s.updateApprovalCards(ctx, c.client, a)
	s.updateApprovalCards(ctx, c.client, a)
	wantDM := int32(0)
	if review != "" && review != "nonmember" {
		wantDM = 1
	}
	if notices.Load() != wantDM || edits.Load() != wantDM {
		t.Fatal("wrong private receipts", notices.Load(), edits.Load())
	}
	proposals(0)
	checkMemory(approve)
	deliveries, err := s.db.Deliveries(ctx, a.ID, run.SessionID)
	want := 2
	if review != "" {
		want++
	}
	if err != nil || len(deliveries) != want || posts.Load() != 2 || calls.Load() != 3 || segments.Load() != 2 {
		t.Fatalf("decision resumed a run or sent another message: deliveries=%d posts=%d model=%d segments=%d err=%v",
			len(deliveries), posts.Load(), calls.Load(), segments.Load(), err)
	}
}
