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
	disclosure := nextDM(t, s, a)
	if disclosure.Kind != "disclosure" {
		t.Fatal("missing privacy notice")
	}
	if err := s.db.Receipt(ctx, disclosure, "posted", "100.002", "", 0); err != nil {
		t.Fatal(err)
	}
	queue, err := s.db.Queue(ctx, a.ID)
	if err != nil || len(queue) != 1 {
		t.Fatal("missing queued request", err)
	}
	if err := s.dispatch(ctx, c, a, &queue[0]); err != nil {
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
