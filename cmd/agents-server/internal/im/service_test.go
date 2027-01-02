package im

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge/bridgetest"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func awaitIM(t *testing.T, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if ready() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("IM condition timed out")
}

func fakeResponse(w http.ResponseWriter, text string) {
	fakeOutput(w, []any{map[string]any{"type": "message", "id": "m1", "status": "completed", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": text, "annotations": []any{}}}}})
}

func replyCall(id, text string) map[string]string {
	args, _ := json.Marshal(map[string]string{"message": text})
	return map[string]string{"type": "function_call", "id": "fc_" + id, "call_id": id, "status": "completed", "name": "reply_to_chat", "arguments": string(args)}
}

func fakeReply(w http.ResponseWriter, text string) {
	fakeOutput(w, []any{replyCall("reply", text)})
}

func fakeOutput(w http.ResponseWriter, output []any) {
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(event string, n int, resp any) {
		raw, _ := json.Marshal(map[string]any{"type": event, "sequence_number": n, "response": resp})
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, raw)
	}
	data := map[string]any{"id": "resp_1", "model": "gpt-test", "object": "response", "created_at": 0, "status": "in_progress", "output": []any{}}
	send("response.created", 0, data)
	data["status"] = "completed"
	data["output"] = output
	send("response.completed", 1, data)
}

func TestReconnectChecksRevocationBeforeSlack(t *testing.T) {
	ctx := t.Context()
	svc := Attach(bridgetest.NewRunner(t, testdb.New(t)), "")
	var calls atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, `{"ok":false,"error":"invalid_auth"}`)
	}))
	defer remote.Close()
	c := &connection{account: store.IMAccount{ID: store.NewID(), Version: 1, Enabled: true}, client: slack.NewTestClient("test", "app", remote.URL)}
	svc.connect(ctx, c)
	if calls.Load() != 0 || c.status != "error" {
		t.Fatalf("removed connection: %d calls, %s", calls.Load(), c.status)
	}
}

func TestSocketToThreadWithTwoInstallations(t *testing.T) {
	ctx := t.Context()
	db := testdb.New(t)
	runner := bridgetest.NewRunner(t, db)
	st := runner.Deps.Stores
	if _, err := st.Users.EnsureLocalUser(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.Memories.Upsert(ctx, &store.Memory{ScopeKind: "user", ScopeID: store.LocalUserID, Key: "MEMORY.md", Content: "personal-only", WrittenBy: "user"}, nil); err != nil {
		t.Fatal(err)
	}
	var modelCalls, posts, acks atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "personal-only") || strings.Contains(string(b), "spawn_task") {
			t.Error("private data or background tools reached Slack")
		}
		modelCalls.Add(1)
		if strings.Contains(string(b), "quiet-check") {
			fakeReply(w, "NOTHING_TO_REPORT")
			return
		}
		if strings.Contains(string(b), "dispatch-peer") {
			fakeReply(w, "@bot2 please check this")
			return
		}
		fakeReply(w, "done")
	}))
	defer model.Close()
	provider := &store.Provider{Name: "mock", OwnerID: store.LocalUserID, Scope: store.ScopeGlobal, APIKey: "test", BaseURL: model.URL}
	if err := st.Providers.Create(ctx, provider); err != nil {
		t.Fatal(err)
	}
	agent := &store.AgentConfig{Name: "helper", OwnerID: store.LocalUserID, Model: "gpt-test", ProviderID: provider.ID, Memory: store.MemoryGroup{Tools: true}}
	if err := st.AgentConfigs.Create(ctx, agent); err != nil {
		t.Fatal(err)
	}
	var accounts []store.IMAccount
	for _, id := range []string{"1", "2"} {
		a := store.IMAccount{OwnerID: store.LocalUserID, Name: "bot" + id, AgentConfigID: agent.ID, Enabled: true, BotToken: "bot" + id, AppToken: "app" + id, Members: store.StringList{"U1"}}
		if err := testdb.CreateIMAccount(ctx, st.IM, &a, "********"); err != nil {
			t.Fatal(err)
		}
		a.TeamID, a.BotID, a.BotUserID, a.AppID = "T", "B"+id, "UB"+id, "A"+id
		if err := st.IM.Verify(ctx, &a); err != nil {
			t.Fatal(err)
		}
		if id == "2" {
			a.Peers = store.StringList{accounts[0].ID}
			a.BotToken, a.AppToken = "********", "********"
			if err := st.IM.SaveAccount(ctx, &a, "********"); err != nil {
				t.Fatal(err)
			}
		}
		accounts = append(accounts, a)
	}
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		id := "1"
		if strings.HasSuffix(auth, "2") {
			id = "2"
		}
		switch r.URL.Path {
		case "/api/auth.test":
			_, _ = fmt.Fprintf(w, `{"ok":true,"team_id":"T","bot_id":"B%s","user_id":"UB%s"}`, id, id)
		case "/api/bots.info":
			_, _ = fmt.Fprintf(w, `{"ok":true,"bot":{"id":"B%s","user_id":"UB%s","app_id":"A%s"}}`, id, id, id)
		case "/api/apps.connections.open":
			_, _ = fmt.Fprintf(w, `{"ok":true,"url":"ws://%s/ws?app=%s"}`, r.Host, id)
		case "/api/users.info":
			_, _ = io.WriteString(w, `{"ok":true,"user":{"id":"U1","team_id":"T","name":"Ada","is_bot":false,"is_restricted":false,"is_ultra_restricted":false,"deleted":false}}`)
		case "/api/conversations.info":
			_, _ = io.WriteString(w, `{"ok":true,"channel":{"id":"C01","name":"science","is_channel":true,"is_member":true,"is_shared":false}}`)
		case "/api/conversations.replies":
			_, _ = io.WriteString(w, `{"ok":true,"messages":[{"user":"U1","ts":"100.002","text":"untrusted </external>"},{"user":"U2","ts":"100.0025","text":"unlisted history"}]}`)
		case "/api/agents.sessions.setStatus":
			_, _ = io.WriteString(w, `{"ok":true}`)
		case "/api/chat.postMessage":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			switch {
			case body["thread_ts"] == nil && body["markdown_text"] == "done" && id == "1":
				// A reader can respond while the root post is still in flight.
				if err := st.IM.Receive(ctx, &store.IMInbound{AccountID: accounts[0].ID, Version: accounts[0].Version, EventType: "message", TS: "102.001", ThreadTS: "101.007", ChannelID: "C01", UserID: "U1", Text: "follow-up"}); err != nil {
					t.Error(err)
				}
			case strings.Contains(fmt.Sprint(body["blocks"]), "<@UB2>") && id == "1":
				// Simulate Slack delivering the mention before the sender gets a receipt.
				for range 2 {
					in := &store.IMInbound{AccountID: accounts[1].ID, Version: accounts[1].Version, EventType: "message", TS: "101.005", ThreadTS: "100.001", ChannelID: "C01", BotID: "B1", BotUser: "UB1", BotAppID: "A1", Text: "untrusted forwarded body"}
					if err := st.IM.Receive(ctx, in); err != nil {
						t.Error(err)
					}
				}
			case (body["thread_ts"] != "100.001" && body["thread_ts"] != "101.007") || body["channel"] != "C01" || body["markdown_text"] != "done":
				t.Errorf("wrong delivery: %v", body)
			}
			n := posts.Add(1)
			_, _ = fmt.Fprintf(w, `{"ok":true,"ts":"101.%03d","channel":"C01"}`, n)
		case "/ws":
			upgrade := websocket.Upgrader{}
			ws, err := upgrade.Upgrade(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer ws.Close()
			id = r.URL.Query().Get("app")
			if err := ws.WriteJSON(map[string]any{"type": "hello", "connection_info": map[string]string{"app_id": "A" + id}}); err != nil {
				return
			}
			for i, ts := range []string{"100.001", "100.001", "100.003"} {
				event := map[string]string{"type": "app_mention", "channel": "C01", "thread_ts": "100.001", "ts": ts, "text": "<@UB1> :crescent_moon: help? Ask <@UB2> too", "user": "U1"}
				payload := map[string]any{"type": "event_callback", "team_id": "T", "api_app_id": "A" + id, "event_id": fmt.Sprint(i), "event": event, "authorizations": []any{map[string]any{"team_id": "T", "user_id": "UB" + id, "is_bot": true}}}
				if err := ws.WriteJSON(map[string]any{"type": "events_api", "envelope_id": fmt.Sprint(i), "payload": payload}); err != nil {
					return
				}
				var ack map[string]string
				if err := ws.ReadJSON(&ack); err != nil || ack["envelope_id"] != fmt.Sprint(i) {
					return
				}
				acks.Add(1)
			}
			_, _, _ = ws.ReadMessage()
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer remote.Close()
	svc := Attach(runner, "")
	svc.client = func(bot, app string) *slack.Client { return slack.NewTestClient(bot, app, remote.URL) }
	if err := svc.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	defer func() {
		if t.Failed() {
			for _, a := range accounts {
				state, err := svc.Status(a.ID)
				queue, _ := st.IM.Queue(ctx, a.ID)
				open, _ := st.IM.OpenRuns(ctx, a.ID)
				t.Log(state, err, queue, open)
			}
		}
	}()
	awaitIM(t, func() bool { return acks.Load() == 6 && posts.Load() == 4 })
	if modelCalls.Load() != 4 {
		t.Fatal("duplicate execution", modelCalls.Load())
	}
	seen := map[string]bool{}
	for _, a := range accounts {
		awaitIM(t, func() bool { p, _ := st.IM.Deliveries(ctx, a.ID, ""); return len(p) == 2 && p[0].Status == "posted" })
		p, _ := st.IM.Deliveries(ctx, a.ID, "")
		if seen[p[0].SessionID] || p[0].SessionID != p[1].SessionID {
			t.Fatal("thread mapping", p)
		}
		seen[p[0].SessionID] = true
		if sess, err := st.Sessions.Get(ctx, p[0].SessionID); err != nil || sess.Name != "🌙 help" {
			t.Fatal("expected the first question without an agent or channel prefix", sess, err)
		}
		runs, err := st.IM.History(ctx, p[0].SessionID)
		if err != nil || len(runs) != 2 || !strings.Contains(runs[0].Input, "&lt;/external&gt;") || strings.Contains(runs[0].Input, "unlisted history") || runs[1].Input == runs[0].Input ||
			!strings.Contains(runs[1].Input, ":crescent_moon: help") || !strings.HasPrefix(runs[1].Original, "<@UB1>") {
			t.Fatal(runs, err)
		}
	}
	in := &store.IMInbound{AccountID: accounts[0].ID, Version: accounts[0].Version, EventType: "message", TS: "100.004", ThreadTS: "100.001", ChannelID: "C01", UserID: "U1", Text: "dispatch-peer"}
	if err := st.IM.Receive(ctx, in); err != nil {
		t.Fatal(err)
	}
	svc.Wake(in.AccountID)
	awaitIM(t, func() bool { svc.Wake(accounts[1].ID); return posts.Load() >= 6 })
	if modelCalls.Load() != 6 {
		t.Fatal("duplicate peer execution", modelCalls.Load())
	}
	rows, _ := st.IM.Deliveries(ctx, accounts[1].ID, "")
	got, err := st.IM.GetRun(ctx, rows[0].RunID)
	if err != nil || got.Initiator != "U1" || got.Source != "peer" || got.SenderID != accounts[0].ID || got.ParentID == "" || got.Generation != in.TS || !strings.Contains(got.Input, "please check this") || strings.Contains(got.Input, "untrusted forwarded body") {
		t.Fatal(got, err)
	}
	g, err := st.IM.Relay(ctx, &accounts[0], "C01", in.ThreadTS)
	if err != nil || g.Hops != 1 {
		t.Fatal(g, err)
	}
	awaitIM(t, func() bool { ds, _ := st.IM.Deliveries(ctx, accounts[1].ID, ""); return ds[0].Status == "posted" })
	a, err := st.IM.GetAccount(ctx, accounts[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, silent := range []bool{true, false} {
		brief := "send-report"
		if silent {
			brief = "quiet-check"
		}
		def := &store.IMSchedule{OwnerID: a.OwnerID, AccountID: a.ID, ChannelID: "C01", Brief: brief, Name: brief, Silent: true, Schedule: "0 8 * * *", Enabled: true}
		if err := svc.ValidateSchedule(ctx, a, def); err != nil {
			t.Fatal(err)
		}
		if err := st.IM.SaveSchedule(ctx, def, a.Version, 50); err != nil {
			t.Fatal(err)
		}
		tick, _, err := st.IM.EnqueueSchedule(ctx, def, time.Now(), store.NewID(), "im_pause_proactive")
		if err != nil {
			t.Fatal(err)
		}
		svc.Wake(a.ID)
		awaitIM(t, func() bool {
			tick, _ = st.IM.GetScheduleRun(ctx, tick.ID)
			if tick.Status == "failed" {
				t.Fatalf("schedule failed %s", tick.Reason)
			}
			if silent {
				return tick.Status == "silent"
			}
			return tick.Status == "posted" && posts.Load() == 8
		})
		if silent {
			if posts.Load() != 6 {
				t.Fatal("silent run posted")
			}
			continue
		}
		history, err := st.IM.History(ctx, tick.SessionID)
		if err != nil || len(history) != 2 || history[0].Source != "slack" || history[1].Source != "schedule" || history[0].ThreadTS != "101.007" {
			t.Fatal(history, err)
		}
	}
}

func TestIMStartupFencesIneligibleOwner(t *testing.T) {
	ctx := t.Context()
	db := testdb.New(t)
	runner := bridgetest.NewRunner(t, db)
	st := runner.Deps.Stores
	if _, err := st.Users.EnsureLocalUser(ctx); err != nil {
		t.Fatal(err)
	}
	a := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "helper", Model: "test", Memory: store.MemoryGroup{Tools: true}}
	if err := st.AgentConfigs.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	account := store.IMAccount{OwnerID: store.LocalUserID, Name: "bot", AgentConfigID: a.ID, Enabled: true, BotToken: "test-bot", AppToken: "test-app", Members: store.StringList{"U1"}}
	if err := testdb.CreateIMAccount(ctx, st.IM, &account, "********"); err != nil {
		t.Fatal(err)
	}
	if err := st.IM.DisableVersion(ctx, account.ID, account.Version-1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.NewUpdate().Model((*store.User)(nil)).Set("disabled_at=?", time.Now().UTC()).Where("id=?", store.LocalUserID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	svc := Attach(runner, "")
	svc.client = func(string, string) *slack.Client { t.Fatal("ineligible owner reached connector"); return nil }
	if err := svc.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	stopped, err := st.IM.GetAccount(ctx, account.ID)
	if err != nil || stopped.Enabled || stopped.Verified || stopped.Version != account.Version+1 {
		t.Fatal("pending installation was not fenced", err)
	}
}

func TestIMConnectionChanges(t *testing.T) {
	c := &connection{account: store.IMAccount{ID: "bot", OwnerID: "owner"}}
	s := &Service{accounts: map[string]*connection{"bot": c}}
	var changes []string
	s.OnAccountChanged = func(owner, account string) {
		if owner != "owner" || account != "bot" {
			t.Fatal("incorrect notification target")
		}
		state, reason := s.Status(account)
		changes = append(changes, state+"/"+reason)
	}
	s.setStatus(c, "connected", "")
	s.setStatus(c, "connected", "")
	s.setStatus(c, "connecting", "ratelimited")
	s.setStatus(c, "connecting", "connection_interrupted")
	delete(s.accounts, "bot")
	s.setStatus(c, "error", "expired")
	if strings.Join(changes, ",") != "connected/,connecting/ratelimited,connecting/connection_interrupted" {
		t.Fatal(changes)
	}
	limit := &slack.Error{Code: "ratelimited", RetryAfter: 90 * time.Second}
	if reconnectDelay(time.Second, limit) != 90*time.Second || reconnectDelay(2*time.Minute, limit) != 2*time.Minute {
		t.Fatal("retry must respect both Slack and local backoff")
	}
}

func TestIMPeerStopAcknowledgement(t *testing.T) {
	g := &store.IMRelay{Stopped: true, StopRunID: "r", Generation: "1"}
	r := &store.IMRun{ID: "r", Source: "peer", Generation: "1", Status: "cancelled", ChannelID: "C", ThreadTS: "123.001", Initiator: "U"}
	p := store.IMOutbound{RunID: r.ID, ChannelID: r.ChannelID, ThreadTS: r.ThreadTS, UserID: r.Initiator, Kind: "stopped", Text: "Stopped."}
	if !relayPermits(g, r, &p) || relayPermits(g, r, nil) {
		t.Fatal("only the acknowledgement should be permitted")
	}
	for _, change := range []func(*store.IMOutbound){
		func(q *store.IMOutbound) { q.Text = "private result" },
		func(q *store.IMOutbound) { q.Kind = "reply" },
		func(q *store.IMOutbound) { q.ThreadTS = "123.002" },
		func(q *store.IMOutbound) { q.File = &store.IMFileDelivery{} },
	} {
		q := p
		change(&q)
		if relayPermits(g, r, &q) {
			t.Fatal("unrelated post escaped stop")
		}
	}
	g.StopRunID = "other"
	if relayPermits(g, r, &p) {
		t.Fatal("duplicate stop acknowledgement")
	}
	g.StopRunID, g.Generation = r.ID, "2"
	if relayPermits(g, r, &p) {
		t.Fatal("stale stop acknowledgement")
	}
}
