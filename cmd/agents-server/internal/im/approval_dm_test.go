package im

import (
	"encoding/json"
	"errors"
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
	for _, mode := range []string{"approve", "reject", "workbench", "sensitive", "save", "wrong DM", "guest", "both"} {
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
	if mode == "both" {
		a.Approvers = append(a.Approvers, "U1")
	}
	blocked := mode == "wrong DM" || mode == "guest"
	write := mode == "sensitive" || mode == "save"
	var models, notices, edits, replies, confirmations atomic.Int32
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
				if write {
					tool, args = "memory_write", `{"path":"session/secret","text":"secret-value","source":"summary","work":[]}`
				}
				fakeOutput(w, []any{map[string]string{"type": "function_call", "status": "completed", "id": "fc_one", "call_id": "one", "name": tool, "arguments": args}})
				return
			}
			fakeReply(w, "finished")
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
				if strings.Contains(body, "Approval requested") {
					if msg["channel"] != "D1" || msg["ts"] != "102.001" || strings.Contains(body, "<@") ||
						!strings.Contains(body, "your Slack identity") || strings.Contains(body, "action_id:approve") != (mode == "both") ||
						strings.Contains(body, "sent a DM to U2") == blocked || strings.Contains(body, "couldn’t notify") != blocked ||
						write && !strings.Contains(body, "workbench owner needs to review") {
						t.Error("wrong notification status or controls", body)
					}
					confirmations.Add(1)
					_, _ = fmt.Fprint(w, `{"ok":true}`)
					return
				}
				want := "Rejected."
				if mode == "approve" || mode == "save" {
					want = "Approved once."
				}
				if mode == "save" && msg["channel"] == "D1" {
					want = "✅ Memory updated."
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
				if msg["thread_ts"] != "100.001" || strings.Contains(body, "action_id") && mode != "both" {
					t.Error("requester gained approval authority")
				}
				if msg["markdown_text"] == "finished" {
					replies.Add(1)
				} else if !strings.Contains(body, "Approval requested") || !strings.Contains(body, "your Slack identity and the type of operation") {
					t.Error("expected the reviewer notice only on the approval request", body)
				}
			case "D2":
				if blocked || msg["thread_ts"] != nil || !strings.Contains(body, "<@U1>") || !strings.Contains(body, "https://workbench.test/#/session/") ||
					strings.Contains(body, "action_id:approve") == write {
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
				token, _, err = s.db.DMApprovalForPost(ctx, p)
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := s.send(ctx, c, a, p); err != nil {
				t.Fatal(err)
			}
		}
	}
	s.updateApprovalCards(ctx, c.client, a)
	s.updateApprovalCards(ctx, c.client, a)
	if confirmations.Load() != 1 {
		t.Fatal("expected one receipt edit on the original disclosure", confirmations.Load())
	}
	pending, call, err := st.PendingApprovals.FindCall(ctx, run.ID, "one")
	if err != nil || write != (token == "") {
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
	} else if _, _, err := s.runner.ResolveOwnedCall(ctx, pending, call, mode == "save", "once", "", nil); err != nil {
		t.Fatal(err)
	}
	awaitIM(t, func() bool {
		current, _ := s.db.GetRun(ctx, run.ID)
		return current != nil && current.Status == "completed" && current.Initiator == "U1"
	})
	s.updateApprovalCards(ctx, c.client, a)
	s.updateApprovalCards(ctx, c.client, a)
	wantReplies := int32(1)
	if write {
		wantReplies = 0
		if posts, err := s.db.NextPosts(ctx, a.ID); err != nil || len(posts) != 0 {
			t.Fatal("memory-only DM should use the existing card", posts, err)
		}
	} else if err := s.send(ctx, c, a, nextDM(t, s, a)); err != nil {
		t.Fatal(err)
	}
	want := int32(1)
	if blocked {
		want = 0
	}
	if notices.Load() != want || edits.Load() != want+1 || replies.Load() != wantReplies || models.Load() != 1+wantReplies {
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

func TestIMPausedChannelMemoryDM(t *testing.T) {
	const question = "How many orders altogether, 17 plus 26?"
	const answer = "43 orders."
	for _, tc := range []struct {
		name, tool, action, before, concurrent, want string
		mixed                                        bool
	}{
		{"create", "memory_write", "approve_chat", "", "", "new note", false},
		{"tiered channel", "memory_write", "approve_chat", "", "", "new note", false},
		{"publish from chat", "memory_write", "approve_agent", "shared before\n", "", "shared before\nnew note", true},
		{"agent default", "memory_append", "approve_agent", "", "", "new note", false},
		{"keep local", "memory_append", "approve_chat", "old note\n", "", "old note\nnew note", true},
		{"stale agent target", "memory_append", "approve_agent", "", "another writer", "another writer", false},
		{"append", "memory_append", "approve_chat", "old note\n", "", "old note\nnew note", true},
		{"reject", "memory_append", "reject", "old note\n", "", "old note\n", false},
		{"mixed reject", "memory_append", "reject", "old note\n", "", "old note\n", true},
		{"concurrent write", "memory_write", "approve_chat", "", "another writer", "another writer", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			db := testdb.New(t)
			s, a := testDeliveryService(t, db)
			s.baseURL = "https://workbench.test"
			st := s.runner.Deps.Stores
			a.TieredApprovals = tc.name == "tiered channel"
			proposed := "chat"
			if tc.name == "agent default" || tc.name == "keep local" {
				proposed = "agent"
			}
			selected := "chat"
			if tc.action == "approve_agent" {
				selected = "agent"
			}
			turnsBeforeRecall := int32(1)
			message, work := "Remember this private request: new note", "[]"
			if tc.mixed {
				message += ". " + question
				work = fmt.Sprintf("[%q]", question)
				turnsBeforeRecall++
			}
			if tc.mixed && proposed != selected && tc.concurrent == "" {
				turnsBeforeRecall++
			}
			change := func(path, fact string) string {
				return fmt.Sprintf(`{"path":%q,"text":%q,"source":"message","work":%s}`, path, fact, work)
			}
			var turns atomic.Int32
			model := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				var request struct {
					Instructions string
					Input        json.RawMessage
				}
				if err := json.NewDecoder(req.Body).Decode(&request); err != nil {
					t.Error(err)
				}
				turn := turns.Add(1)
				if turn > 1 && turn <= turnsBeforeRecall {
					input := string(request.Input)
					if !strings.Contains(input, question) || !strings.Contains(input, "Meeting") {
						t.Error("lost the independent question or its thread context", input)
					}
					for _, private := range []string{"new note", "private request", "MEMORY.md", "memory_", "not approved", "reviewer selected", "conflict", "private preamble"} {
						if strings.Contains(input, private) {
							t.Errorf("review detail %q reached the work answer: %s", private, input)
						}
					}
				}
				switch {
				case turn == 1:
					if !strings.Contains(request.Instructions, "default to chat/MEMORY.md") || !strings.Contains(request.Instructions, "Slack member U1") ||
						!strings.Contains(string(request.Input), "Alice") || strings.Contains(string(request.Input), "Rae") {
						t.Error("missing cross-thread guidance or wrong requester", string(request.Input))
					}
					fakeOutput(w, []any{
						map[string]any{"type": "message", "status": "completed", "role": "assistant", "id": "msg_private", "content": []any{map[string]string{"type": "output_text", "text": "private preamble"}}},
						map[string]string{"type": "function_call", "status": "completed", "id": "fc_note",
							"call_id": "note", "name": tc.tool, "arguments": change(proposed+"/MEMORY.md", "new note")},
					})
					return
				case turn == 2 && turnsBeforeRecall == 3:
					// Retry both destinations under new call IDs, as a model can after a redirect.
					fakeOutput(w, []any{
						map[string]string{"type": "function_call", "status": "completed", "id": "fc_retry", "call_id": "retry", "name": "memory_append", "arguments": change("agent/MEMORY.md", "new note\n")},
						map[string]string{"type": "function_call", "status": "completed", "id": "fc_copy", "call_id": "copy", "name": "memory_write", "arguments": change("chat/MEMORY.md", "new note")},
					})
					return
				case turn == turnsBeforeRecall+1:
					if !strings.Contains(request.Instructions, "### "+selected+"/MEMORY.md\n"+tc.want+"\n") ||
						strings.Contains(string(request.Input), "private request") || !strings.Contains(string(request.Input), "What do you remember?") {
						t.Error("new topic did not receive the current shared index in isolation")
					}
				}
				if turn <= turnsBeforeRecall {
					fakeReply(w, answer)
					return
				}
				fakeReply(w, "finished")
			}))
			defer model.Close()
			old := http.DefaultTransport
			http.DefaultTransport = model.Client().Transport
			defer func() { http.DefaultTransport = old }()
			provider := &store.Provider{Name: "mock", OwnerID: a.OwnerID, Scope: store.ScopeGlobal, APIKey: "test", BaseURL: model.URL}
			check(st.Providers.Create(ctx, provider))
			agent, err := st.AgentConfigs.Get(ctx, a.AgentConfigID)
			check(err)
			agent.ProviderID, agent.Approval.Mode = provider.ID, store.ApprovalModeOnChange
			if tc.name == "agent default" {
				agent.Approval.Mode = store.ApprovalModeNever
			}
			check(st.AgentConfigs.Update(ctx, agent.ID, agent, nil))
			a.Members, a.DMApprover, a.UnifiedApprovals = store.StringList{"U1", "U2"}, "U2", true
			a.Channels = store.StringList{"C1", "C2"}
			check(s.db.SaveAccount(ctx, a, "mask"))
			check(s.db.Verify(ctx, a))
			place := &store.IMPlace{ID: store.NewID(), AccountID: a.ID, ChannelID: "C1", Name: "team"}
			_, err = db.NewInsert().Model(place).Exec(ctx)
			check(err)
			scope := store.MemoryScope{Kind: "chat", ID: place.ID}
			other := store.MemoryScope{Kind: store.MemoryScopeIMAgent, ID: a.ID}
			if selected == "agent" {
				scope, other = other, scope
			}
			write := func(text string) {
				t.Helper()
				check(st.Memories.Upsert(ctx, &store.Memory{ScopeKind: scope.Kind, ScopeID: scope.ID, Key: "MEMORY.md",
					Content: text, WrittenBy: store.MemoryWrittenByUser, OwnerID: a.OwnerID}, nil))
			}
			if tc.before != "" {
				write(tc.before)
			}
			var left atomic.Bool
			var notices, edits, statuses, statusEdits atomic.Int32
			remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch req.URL.Path {
				case "/api/users.info":
					user, name := req.FormValue("user"), "Rae"
					if user == "U1" {
						name = "Alice"
					}
					_, _ = fmt.Fprintf(w, `{"ok":true,"user":{"id":%q,"team_id":"T","name":%q,"is_bot":false,"deleted":false,"is_restricted":false,"is_ultra_restricted":false}}`, user, name)
				case "/api/conversations.members":
					if left.Load() {
						_, _ = fmt.Fprint(w, `{"ok":true,"members":["U1"]}`)
					} else {
						_, _ = fmt.Fprint(w, `{"ok":true,"members":["U1","U2"]}`)
					}
				case "/api/conversations.open":
					_, _ = fmt.Fprint(w, `{"ok":true,"channel":{"id":"D2"}}`)
				case "/api/conversations.replies":
					_, _ = fmt.Fprint(w, `{"ok":true,"messages":[{"ts":"1.001","user":"U1","text":"Meeting"}]}`)
				case "/api/conversations.info":
					if req.FormValue("channel") == "D2" {
						_, _ = fmt.Fprint(w, `{"ok":true,"channel":{"id":"D2","user":"U2","is_im":true}}`)
					} else {
						_, _ = fmt.Fprintf(w, `{"ok":true,"channel":{"id":%q,"name":"team","is_channel":true,"is_member":true,"is_shared":false}}`, req.FormValue("channel"))
					}
				case "/api/chat.postMessage", "/api/chat.update":
					var msg map[string]any
					if err := json.NewDecoder(req.Body).Decode(&msg); err != nil {
						t.Error(err)
					}
					blocks := fmt.Sprint(msg["blocks"])
					if msg["channel"] == "C1" {
						body := fmt.Sprint(msg)
						if msg["markdown_text"] == answer && req.URL.Path == "/api/chat.postMessage" && msg["thread_ts"] == "1.001" {
							_, _ = fmt.Fprint(w, `{"ok":true,"channel":"C1","ts":"1.004"}`)
							return
						}
						for _, secret := range []string{"note", "private request", "MEMORY.md", "memory_", "action_id", "workbench.test", "<@"} {
							if strings.Contains(body, secret) {
								t.Error("review details leaked into the status", body)
							}
						}
						if req.URL.Path == "/api/chat.postMessage" {
							if msg["thread_ts"] != "1.001" || !strings.Contains(body, "needs approval") || strings.Contains(body, "sent a DM") {
								t.Error("unconfirmed delivery or wrong thread", body)
							}
							statuses.Add(1)
						} else {
							want := "sent a DM to Rae"
							if statusEdits.Add(1) == 2 {
								want = "Memory updated"
								if tc.concurrent != "" {
									want = "could not be saved"
								}
								if tc.action == "reject" {
									want = "not approved"
								}
							}
							if msg["ts"] != "1.003" || blocks != "[]" || !strings.Contains(body, want) {
								t.Error("wrong status edit", body, want)
							}
						}
						_, _ = fmt.Fprint(w, `{"ok":true,"channel":"C1","ts":"1.003"}`)
						return
					}
					if msg["channel"] != "D2" || msg["thread_ts"] != nil || strings.Contains(fmt.Sprint(msg["text"]), "note") || strings.Contains(fmt.Sprint(msg["text"]), "MEMORY.md") ||
						strings.Contains(blocks, "old note") || strings.Contains(blocks, "private request") || strings.Contains(blocks, question) || strings.Contains(blocks, "Rae") {
						t.Error("unexpected disclosure", msg)
					}
					if req.URL.Path == "/api/chat.update" {
						status := "Approved once."
						if tc.action == "reject" {
							status = "Rejected."
						}
						if blocks != "[]" || msg["ts"] != "2.001" || msg["text"] != status {
							t.Error("wrong card edit", msg)
						}
						edits.Add(1)
					} else {
						mounts := []string{"chat", "agent"}
						if a.TieredApprovals {
							mounts = mounts[:1]
							if strings.Contains(blocks, "agent/MEMORY.md") || strings.Contains(blocks, "action_id:approve_agent") || strings.Contains(blocks, "Choose where to save") {
								t.Error("reviewer offered Agent publication")
							}
						}
						for _, mount := range mounts {
							verb := "Create "
							if mount == selected && tc.before != "" {
								verb = "Append to "
							}
							if !strings.Contains(blocks, verb+mount+"/MEMORY.md") {
								t.Errorf("incorrect destination preview for %s", mount)
							}
						}
						wantBlocks := []string{"<#C1>", "<@U1>", "/#/session/", "Excerpt from the request\nnew note", "action_id:approve_chat", "action_id:reject"}
						if !a.TieredApprovals {
							wantBlocks = append(wantBlocks, "all current and future channels", "action_id:approve_agent")
						}
						for _, want := range wantBlocks {
							if !strings.Contains(blocks, want) {
								t.Errorf("missing %q in DM", want)
							}
						}
						notices.Add(1)
					}
					_, _ = fmt.Fprint(w, `{"ok":true,"channel":"D2","ts":"2.001"}`)
				default:
					t.Error(req.URL.Path)
				}
			}))
			defer remote.Close()
			c := &connection{account: *a, client: slack.NewTestClient("bot", "app", remote.URL), status: "connected", wake: make(chan struct{}, 1)}
			s.accounts[a.ID] = c
			in := &store.IMInbound{AccountID: a.ID, Version: a.Version, EventType: "message", ChannelID: "C1", ThreadTS: "1.001", TS: "1.002", UserID: "U1", Text: message}
			check(s.db.Receive(ctx, in))
			check(s.dispatch(ctx, c, a, in))
			awaitIM(t, func() bool {
				rows, _ := s.db.OpenRuns(ctx, a.ID)
				return len(rows) == 1 && rows[0].Status == "paused"
			})
			statusPosts, err := s.db.NextPosts(ctx, a.ID)
			check(err)
			if len(statusPosts) != 2 || statusPosts[0].Kind != "approval_status" {
				t.Fatal("expected status and reviewer DM", statusPosts)
			}
			check(s.send(ctx, c, a, &statusPosts[0]))
			post := nextDM(t, s, a)
			if post.Kind != "approval_dm" || post.Pause != 1 || strings.Contains(post.Text, "note") || strings.Contains(post.Text, "MEMORY.md") {
				t.Fatal("wrong delivery or preview persisted in history", post)
			}
			token, _, err := s.db.DMApprovalForPost(ctx, post)
			check(err)
			if token == "" {
				t.Fatal("missing memory approval buttons")
			}
			check(s.send(ctx, c, a, post))
			s.updateApprovalCards(ctx, c.client, a)
			if statuses.Load() != 1 || statusEdits.Load() != 1 {
				t.Fatal("missing confirmation on the original thread")
			}
			if tc.concurrent != "" {
				write(tc.concurrent)
			}
			click := &store.IMInbound{AccountID: a.ID, Version: a.Version, EventType: "action", DM: true, ActionID: tc.action, ActionValue: token,
				MessageTS: "2.001", ChannelID: "D2", ThreadTS: "2.001", TS: "action:3.001", UserID: "U2"}
			if a.TieredApprovals {
				other := *click
				other.ActionID, other.TS = "approve_agent", "action:2.999"
				check(s.db.Receive(ctx, &other))
				if err := s.decide(ctx, c.client, a, &other); !errors.Is(err, store.ErrIMAccess) {
					t.Fatal("unexpected Agent approval", err)
				}
				check(s.db.Reject(ctx, other, "unauthorized", nil))
			}
			check(s.db.Receive(ctx, click))
			left.Store(true)
			if err := s.decide(ctx, c.client, a, click); !errors.Is(err, store.ErrIMAccess) {
				t.Fatal("reviewer left channel", err)
			}
			left.Store(false)
			check(s.dispatch(ctx, c, a, click))
			if _, err := s.db.ApprovalForClick(ctx, a, click); !errors.Is(err, store.ErrNotFound) {
				t.Fatal("decision was not consumed", err)
			}
			awaitIM(t, func() bool {
				run, err := s.db.GetRun(ctx, post.RunID)
				return err == nil && run.Status == "completed" && run.Initiator == "U1"
			})
			s.updateApprovalCards(ctx, c.client, a)
			posts, err := s.db.NextPosts(ctx, a.ID)
			check(err)
			if turns.Load() != turnsBeforeRecall || notices.Load() != 1 || edits.Load() != 1 || statuses.Load() != 1 || statusEdits.Load() != 2 {
				t.Fatal("unexpected model calls or review receipts", posts, turns.Load(), statusEdits.Load())
			}
			if tc.mixed {
				if len(posts) != 1 || posts[0].Kind != "reply" || posts[0].Text != answer || posts[0].ThreadTS != in.ThreadTS {
					t.Fatal("missing or duplicate work answer", posts)
				}
				check(s.send(ctx, c, a, &posts[0]))
			} else if len(posts) != 0 {
				t.Fatal("expected only the status edit for a memory change", posts)
			}
			got, err := st.Memories.GetByKey(ctx, scope, "MEMORY.md")
			check(err)
			if got.Content != tc.want {
				t.Fatalf("memory = %q, want %q", got.Content, tc.want)
			}
			next := &store.IMInbound{AccountID: a.ID, Version: a.Version, EventType: "message", ChannelID: "C1", ThreadTS: "5.001", TS: "5.001",
				UserID: "U1", Text: "What do you remember?"}
			if _, err := st.Memories.GetByKey(ctx, other, "MEMORY.md"); !errors.Is(err, store.ErrNotFound) {
				t.Fatal("unselected destination changed", err)
			}
			if selected == "agent" {
				next.ChannelID = "C2"
			}
			check(s.db.Receive(ctx, next))
			check(s.dispatch(ctx, c, a, next))
			awaitIM(t, func() bool {
				rows, err := s.db.NextPosts(ctx, a.ID)
				return err == nil && len(rows) == 1 && rows[0].ThreadTS == next.ThreadTS && rows[0].SessionID != post.SessionID && turns.Load() == turnsBeforeRecall+1
			})
		})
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
	token, _, err := s.db.DMApprovalForPost(ctx, post)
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
	r := &store.IMRun{Source: "slack", Destination: "thread", Initiator: "U1", ChannelID: "D1", ThreadTS: "1.001"}
	a := &store.IMAccount{DMApprover: "U2", UnifiedApprovals: true, Access: "members"}
	for _, tool := range []string{"memory_view", "memory_search", "read_file", "list_files"} {
		text, buttons := reviewerNotice(r, a, store.PendingToolCall{ToolName: tool, Arguments: "private-args"}, 1, 1)
		if !buttons || strings.Contains(text, "private-") {
			t.Errorf("unexpected %s notice: %q", tool, text)
		}
	}
	for _, tool := range []string{"memory_write", "memory_edit", "memory_delete", "submit_plan", "exec_command", "apply_patch", "write_file", "unknown-private"} {
		text, buttons := reviewerNotice(r, a, store.PendingToolCall{ToolName: tool, Arguments: "private-args", MemoryPreview: &store.MemoryPreview{Path: "session/private-file", Before: "private-note"}}, 1, 1)
		if buttons || strings.Contains(text, "private-") {
			t.Errorf("unsafe %s approval: %q", tool, text)
		}
	}
}

func TestIMPausedChannelMemoryDMLimits(t *testing.T) {
	r := store.IMRun{Source: "slack", Destination: "thread", Initiator: "U1", ChannelID: "C1", ThreadTS: "1.001"}
	a := store.IMAccount{DMApprover: "U2", UnifiedApprovals: true, Access: "listed", Members: store.StringList{"U1", "U2"}}
	call := store.PendingToolCall{ToolName: "memory_write", Arguments: `{"path":"session/private-file","text":"private-addition"}`,
		MemoryPreview: &store.MemoryPreview{Path: "session/private-file", Version: "new", After: "private-addition"}}
	text, buttons := reviewerNotice(&r, &a, call, 2, 3)
	if !buttons || !strings.Contains(text, "(2/3)") || !strings.Contains(text, "this thread") || strings.Contains(text, "private-") {
		t.Fatal("wrong session memory notice", text)
	}
	for _, name := range []string{"other DM", "own DM", "scheduled", "unlisted", "no grant", "overwrite", "missing version", "invalid", "mismatch", "long"} {
		t.Run(name, func(t *testing.T) {
			run, account, c, preview := r, a, call, *call.MemoryPreview
			c.MemoryPreview = &preview
			switch name {
			case "other DM":
				run.ChannelID = "D1"
			case "own DM":
				run.ChannelID, run.Initiator = "D2", "U2"
			case "scheduled":
				run.Source, run.Destination, run.ScheduleRunID, run.Proactive = "schedule", "root", "schedule", true
			case "unlisted":
				account.Members = store.StringList{"U1"}
			case "no grant":
				account.UnifiedApprovals = false
			case "overwrite":
				preview.Version = "existing-empty-file"
			case "missing version":
				preview.Version = ""
			case "invalid":
				preview.Error = "private-error"
			case "mismatch":
				preview.After = "private-other"
			case "long":
				preview.After = strings.Repeat("界", 1801)
				c.Arguments = fmt.Sprintf(`{"path":"session/private-file","text":%q}`, preview.After)
			}
			text, buttons := reviewerNotice(&run, &account, c, 1, 1)
			if buttons || strings.Contains(text, "private-") || !strings.Contains(text, "workbench owner") {
				t.Fatal("expected a workbench-only notice", text)
			}
			if name == "unlisted" && !strings.Contains(text, "permission to ask") ||
				name == "overwrite" && !strings.Contains(text, "shown in full") {
				t.Fatal("missing reason for workbench review", text)
			}
		})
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
