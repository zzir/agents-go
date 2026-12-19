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
	ctx := t.Context()
	runner := bridgetest.NewRunner(t, testdb.New(t))
	st := runner.Deps.Stores
	if _, err := st.Users.EnsureLocalUser(ctx); err != nil {
		t.Fatal(err)
	}
	var requests, edits, posts atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) > 1 {
			fakeResponse(w, "done")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: response.created\ndata: "+`{"type":"response.created","sequence_number":0,"response":{"id":"resp_1","model":"gpt-test","object":"response","created_at":0,"status":"in_progress","output":[]}}`+"\n\n")
		calls := []map[string]string{
			{"type": "function_call", "status": "completed", "id": "fc_delete", "call_id": "delete", "name": "memory_delete", "arguments": `{"path":"agent/MEMORY.md"}`},
			{"type": "function_call", "status": "completed", "id": "fc_write", "call_id": "write", "name": "memory_write", "arguments": `{"path":"agent/private-name","text":"private-content"}`},
		}
		raw, _ := json.Marshal(calls)
		_, _ = fmt.Fprintf(w, "event: response.completed\ndata: "+`{"type":"response.completed","sequence_number":1,"response":{"id":"resp_1","model":"gpt-test","object":"response","created_at":0,"status":"completed","output":%s}}`+"\n\n", raw)
	}))
	defer model.Close()
	provider := &store.Provider{Name: "mock", OwnerID: store.LocalUserID, Scope: store.ScopeGlobal, APIKey: "test", BaseURL: model.URL}
	if err := st.Providers.Create(ctx, provider); err != nil {
		t.Fatal(err)
	}
	agent := &store.AgentConfig{Name: "helper", OwnerID: store.LocalUserID, Model: "gpt-test", ProviderID: provider.ID, Memory: store.MemoryGroup{Tools: true, AgentWrite: true}}
	if err := st.AgentConfigs.Create(ctx, agent); err != nil {
		t.Fatal(err)
	}
	scope := store.MemoryScope{Kind: "agent", ID: agent.ID}
	if err := st.Memories.Upsert(ctx, &store.Memory{ScopeKind: scope.Kind, ScopeID: scope.ID, Key: "MEMORY.md", Content: "private-index", WrittenBy: "user"}, nil); err != nil {
		t.Fatal(err)
	}
	a := &store.IMAccount{Name: "assistant", OwnerID: store.LocalUserID, AgentConfigID: agent.ID, Enabled: true, BotToken: "bot", AppToken: "app", Members: store.StringList{"U1"}, Approvers: store.StringList{"U2", "U3"}}
	if err := st.IM.SaveAccount(ctx, a, "********"); err != nil {
		t.Fatal(err)
	}
	a.TeamID, a.AppID, a.BotID, a.BotUserID = "T", "A", "B", "UB"
	if err := st.IM.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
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
			if strings.Contains(string(body), "private-") || !strings.Contains(string(body), "https://workbench.test/#/session/") || strings.Contains(string(body), `"action_id":"approve"`) != (n == 1) {
				t.Error("unsafe approval post or missing control", string(body))
			}
			_, _ = fmt.Fprintf(w, `{"ok":true,"channel":"C","ts":"101.%03d"}`, n)
		case "/api/chat.update":
			body, _ := io.ReadAll(req.Body)
			if !strings.Contains(string(body), `"blocks":[]`) || strings.Contains(string(body), "private-") {
				t.Error("unexpected update", string(body))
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
	in := &store.IMInbound{AccountID: a.ID, Version: a.Version, EventType: "message", ChannelID: "C", ThreadTS: "100.001", TS: "100.001", UserID: "U1", Text: "help"}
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
		token, err := st.IM.ApprovalToken(ctx, &rows[0])
		if err != nil {
			t.Fatal(err)
		}
		if err := s.send(ctx, c, a, &rows[0]); err != nil {
			t.Fatal(err)
		}
		return token
	}
	token := send()
	if token == "" || send() != "" {
		t.Fatal("wrong public buttons")
	}
	old, oldCall, err := st.PendingApprovals.FindCall(ctx, run.ID, "write")
	if err != nil {
		t.Fatal(err)
	}
	click := func(user, ts string) {
		t.Helper()
		event := &store.IMInbound{AccountID: a.ID, Version: a.Version, EventType: "action", ActionID: slack.ApproveAction, ActionValue: token, MessageTS: "101.001", ChannelID: "C", ThreadTS: in.ThreadTS, TS: "action:" + ts, UserID: user}
		if err := st.IM.Receive(ctx, event); err != nil {
			t.Fatal(err)
		}
		if err := s.dispatch(ctx, c, a, event); err != nil {
			t.Fatal(err)
		}
	}
	click("U1", "102.001")
	click("U3", "102.002")
	if _, _, err := st.PendingApprovals.FindCall(ctx, run.ID, "delete"); err != nil {
		t.Fatal("initiator or non-member approved", err)
	}
	click("U2", "102.003")
	awaitIM(t, func() bool {
		r, err := st.IM.GetRun(ctx, run.ID)
		return err == nil && r.Status == "paused" && r.Pause == 2 && r.Initiator == "U1"
	})
	s.updateApprovalCards(ctx, c.client, a)
	if edits.Load() != 2 || send() != "" {
		t.Fatal("expected both old notices to be retired")
	}
	click("U2", "102.004")
	if _, _, err := runner.ResolveOwnedCall(ctx, old, oldCall, true, "once", "", nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("old UI took new pause", err)
	}
	current, call, err := st.PendingApprovals.FindCall(ctx, run.ID, "write")
	if err != nil || call.ApprovalID == oldCall.ApprovalID {
		t.Fatal("missing fresh pause", err)
	}
	if _, _, err := runner.ResolveOwnedCall(ctx, current, call, false, "once", "", nil); err != nil {
		t.Fatal(err)
	}
	awaitIM(t, func() bool {
		r, err := st.IM.GetRun(ctx, run.ID)
		return err == nil && r.Status == "completed"
	})
	s.updateApprovalCards(ctx, c.client, a)
	s.updateApprovalCards(ctx, c.client, a)
	if edits.Load() != 3 || posts.Load() != 3 || requests.Load() != 2 {
		t.Fatal("unexpected effects", edits.Load(), posts.Load(), requests.Load())
	}
	for _, key := range []string{"MEMORY.md", "private-name"} {
		if _, err := st.Memories.GetByKey(ctx, scope, key); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("approval not applied correctly to %q: %v", key, err)
		}
	}
}
