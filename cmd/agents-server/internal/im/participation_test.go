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
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

// Exercise both members, the isolated decision request and the real runner.
// Only a confirmed reply opens the thread for unmentioned passive questions.
func TestIMChannelParticipation(t *testing.T) {
	ctx := t.Context()
	db := testdb.New(t)
	s, a := testDeliveryService(t, db)
	st := s.runner.Deps.Stores
	var decisions, answers atomic.Int32
	model := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		text := string(b)
		for _, marker := range []string{"ExerciseA", "ExerciseB", "unlisted-note.txt", "file-content-link.test", "[Unread attachment]"} {
			if strings.Contains(text, marker) {
				t.Errorf("unlisted history reached the model: %s", marker)
			}
		}
		if strings.Contains(text, "Decide whether a Slack assistant") {
			decisions.Add(1)
			var req struct {
				Tools []any
				Store *bool
				Input []any
			}
			if json.Unmarshal(b, &req) != nil || len(req.Tools) != 0 || req.Store == nil || *req.Store || len(req.Input) != 1 ||
				strings.Contains(text, "private instruction") || !strings.Contains(text, "json_schema") || !strings.Contains(text, "Arithmetic") {
				t.Error("classifier must use only a bounded, structured, tool-free request")
			}
			switch {
			case strings.Contains(text, "ambiguous question"):
				fakeResponse(w, `{"decision":"reply","answer":"invalid"}`)
			case strings.Contains(text, "thank you"):
				fakeResponse(w, `{"decision":"skip"}`)
			case strings.Contains(text, "stop here"):
				// A new question during classification must not erase a recognized stop.
				if err := s.receive(ctx, a, slack.Event{Type: "message", ChannelID: "C1", UserID: "U2", TS: "2.006", ThreadTS: "2.003", Text: "3+4?", Ordinary: true}); err != nil {
					t.Error(err)
				}
				fakeResponse(w, `{"decision":"stop"}`)
			default:
				if strings.Contains(text, "double") && !strings.Contains(text, "assistant: 7") {
					t.Error("missing earlier thread reply")
				}
				fakeResponse(w, `{"decision":"reply"}`)
			}
			return
		}
		answers.Add(1)
		if !strings.Contains(text, "private instruction") || !strings.Contains(text, "Arithmetic") {
			t.Error("full run lost agent instructions or responsibilities")
		}
		fakeResponse(w, "7")
	}))
	defer model.Close()
	old := http.DefaultTransport
	http.DefaultTransport = model.Client().Transport
	defer func() { http.DefaultTransport = old }()
	provider := &store.Provider{Name: "local", Scope: store.ScopeGlobal, OwnerID: a.OwnerID, APIKey: "test", BaseURL: model.URL}
	if err := st.Providers.Create(ctx, provider); err != nil {
		t.Fatal(err)
	}
	agent, err := st.AgentConfigs.Get(ctx, a.AgentConfigID)
	if err != nil {
		t.Fatal(err)
	}
	agent.ProviderID, agent.Instructions = provider.ID, "private instruction"
	if err := st.AgentConfigs.Update(ctx, agent.ID, agent, nil); err != nil {
		t.Fatal(err)
	}
	var pauseOnLookup, mentionOnHistory atomic.Bool
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/users.info":
			if pauseOnLookup.Swap(false) {
				if err := st.Settings.Set(ctx, settings.KeyIMPauseProactive, "true"); err != nil {
					t.Error(err)
				}
			}
			_, _ = fmt.Fprintf(w, `{"ok":true,"user":{"id":%q,"team_id":"T","name":"Member","is_bot":false,"is_restricted":false,"is_ultra_restricted":false,"deleted":false}}`, r.FormValue("user"))
		case "/api/conversations.info":
			_, _ = io.WriteString(w, `{"ok":true,"channel":{"id":"C1","name":"numbers","is_channel":true,"is_member":true,"is_shared":false}}`)
		case "/api/conversations.replies":
			if mentionOnHistory.Swap(false) {
				if err := s.receive(ctx, a, slack.Event{Type: "message", ChannelID: "C1", UserID: "U1", TS: "1.007", ThreadTS: "1.001", Text: "<@U> double?"}); err != nil {
					t.Error(err)
				}
			}
			_, _ = io.WriteString(w, `{"ok":true,"messages":[
				{"ts":"1.001","user":"U1","text":"3+4?"},
				{"ts":"1.002","user":"U","bot_id":"B","app_id":"A","text":"7"},
				{"ts":"1.0021","user":"outside","text":"ExerciseA"},
				{"ts":"1.0022","user":"outside","text":"<@U> ExerciseB","files":[
					{"user":"outside","name":"unlisted-note.txt","url_private":"https://file-content-link.test/example"}]}
			]}`)
		default:
			t.Errorf("unexpected API %s", r.URL.Path)
		}
	}))
	defer remote.Close()
	c := &connection{client: slack.NewTestClient("bot", "app", remote.URL), status: "connected"}
	s.accounts[a.ID] = c
	a.Description = "Arithmetic"
	a.Members = store.StringList{"U1", "U2"}
	a.Channels = store.StringList{"C1"}
	configure := func(mode string) {
		t.Helper()
		a.ResponseMode = mode
		applyTestBehavior(t, s.db, a)
		if err := s.db.SaveAccount(ctx, a, "********"); err != nil {
			t.Fatal(err)
		}
		if err := s.db.Verify(ctx, a); err != nil {
			t.Fatal(err)
		}
		c.account = *a
	}
	configure("passive")
	send := func(user, ts, root, text string, ordinary bool) {
		t.Helper()
		event := slack.Event{Type: "message", ChannelID: "C1", UserID: user, TS: ts, ThreadTS: root, Text: text, Ordinary: ordinary}
		for range 2 {
			if err := s.receive(ctx, a, event); err != nil {
				t.Fatal(err)
			}
		}
	}
	queue := func(n int) []store.IMInbound {
		t.Helper()
		rows, err := s.db.Queue(ctx, a.ID)
		if err != nil || len(rows) != n {
			t.Fatal("queue", len(rows), err)
		}
		return rows
	}
	// Move the in-memory debounce deadline into the past without sleeping.
	decide := func(reason string) {
		t.Helper()
		in := queue(1)[0]
		if in.EventType != "candidate" {
			t.Fatal(in.EventType)
		}
		in.CreatedAt = time.Now().Add(-time.Second)
		if err := s.dispatch(ctx, c, a, &in); err != nil {
			t.Fatal(err)
		}
		s.wg.Wait()
		var saved store.IMInbound
		if err := db.NewSelect().Model(&saved).Where("id=?", in.ID).Scan(ctx); err != nil {
			t.Fatal(err)
		}
		if reason != "" && (saved.Reason != reason || saved.Text != "" || saved.Status != "rejected" || saved.SessionID != "") {
			t.Fatal("unexpected decision", saved.Reason, saved.Status)
		}
		if reason == "" && saved.EventType != "automatic" {
			t.Fatal("not promoted", saved.Reason)
		}
	}
	startPost := func() store.IMOutbound {
		t.Helper()
		in := queue(1)[0]
		if err := s.dispatch(ctx, c, a, &in); err != nil {
			t.Fatal(err)
		}
		var p store.IMOutbound
		awaitIM(t, func() bool {
			rows, err := s.db.NextPosts(ctx, a.ID)
			if err != nil || len(rows) != 1 {
				return false
			}
			p = rows[0]
			return true
		})
		if p.Kind != "reply" || p.ThreadTS != in.ThreadTS || p.UserID != in.UserID || p.Text != "7" {
			t.Fatal("wrong post", p.Kind, p.Text)
		}
		if err := s.db.Sending(ctx, &p, a.Version); err != nil {
			t.Fatal(err)
		}
		return p
	}
	post := func(ts string) string {
		t.Helper()
		p := startPost()
		if err := s.db.Receipt(ctx, &p, "posted", ts, "", 0); err != nil {
			t.Fatal(err)
		}
		return p.SessionID
	}
	failDenial := func() {
		t.Helper()
		denied := queue(1)[0]
		if denied.UserID != "outside" {
			t.Fatal("pending classification blocked a direct mention")
		}
		if err := s.dispatch(ctx, c, a, &denied); err != nil {
			t.Fatal(err)
		}
		denials, err := s.db.NextPosts(ctx, a.ID)
		if err != nil || len(denials) != 1 || denials[0].Kind != "denied" {
			t.Fatal("missing denial", err)
		}
		if err := s.db.Sending(ctx, &denials[0], a.Version); err != nil {
			t.Fatal(err)
		}
		if err := s.db.Receipt(ctx, &denials[0], "failed", "", "inactive member", 0); err != nil {
			t.Fatal(err)
		}
		if busy, err := s.db.ThreadBusy(ctx, a.ID, denied.ChannelID, denied.ThreadTS); err != nil || busy {
			t.Fatal("failed refusal blocked the public thread", err)
		}
	}
	send("U1", "1.000", "1.000", "3+4?", true)
	send("U2", "1.0001", "1.000", "double?", true)
	queue(0)
	send("U1", "1.001", "1.001", "<@U> 3+4?", false)
	first := startPost()
	sessionID := first.SessionID
	// Slack can deliver the follow-up before returning the post timestamp.
	send("U2", "1.003", "1.001", "double?", true)
	candidate := queue(1)[0]
	if err := s.dispatch(ctx, c, a, &candidate); err != nil {
		t.Fatal(err)
	}
	s.wg.Wait()
	if joined, err := s.db.Participated(ctx, &candidate, true); err != nil || joined || decisions.Load() != 0 {
		t.Fatal("unconfirmed mention enabled classification", err)
	}
	if err := s.db.Receipt(ctx, &first, "posted", "1.002", "", 0); err != nil {
		t.Fatal(err)
	}
	decide("")
	if post("1.004") != sessionID {
		t.Fatal("early follow-up changed sessions")
	}
	// The two earlier callbacks arrived after the first confirmed reply.
	send("U2", "1.0011", "1.001", "double?", true)
	send("U2", "1.0020", "1.001", "double?", true)
	send("outside", "1.0021", "1.001", "ExerciseA", true)
	queue(0)
	send("outside", "1.0022", "1.001", "<@U> ExerciseB", false)
	failDenial()
	queue(0)
	send("U1", "1.005", "1.001", "thank you", true)
	decide("not needed")
	send("U2", "1.006", "1.001", "double?", true)
	decide("")
	automatic := queue(1)[0]
	mentionOnHistory.Store(true)
	if err := s.dispatch(ctx, c, a, &automatic); !errors.Is(err, store.ErrIMConflict) {
		t.Fatal("a mention arriving during history lookup must defer the automatic turn", err)
	}
	if mentionOnHistory.Load() || queue(1)[0].TS != "1.007" {
		t.Fatal("mention did not reach the head")
	}
	post("1.008")
	send("U1", "1.0061", "1.001", "double?", true)
	decide("superseded")
	queue(0)
	configure("active")
	send("outside", "2.001", "2.001", "3+4?", true)
	queue(0)
	send("U1", "2.002", "2.002", "ambiguous question", true)
	decide("decision unavailable")
	// An active agent can join a thread it has never visited.
	send("U2", "2.0022", "2.002", "3+4?", true)
	decide("")
	if post("2.0023") == sessionID {
		t.Fatal("unrelated discussion reused an earlier session")
	}
	send("U1", "2.003", "2.003", "3+4?", true)
	decide("")
	if post("2.004") == sessionID {
		t.Fatal("new topic reused a thread")
	}
	configure("passive")
	send("U2", "2.0041", "2.003", "double?", true)
	queue(0)
	configure("active")
	send("U2", "2.005", "2.003", "stop here", true)
	decide("thread muted")
	decide("muted")
	send("U1", "2.007", "2.003", "<@U> 3+4?", false)
	post("2.008")
	send("U1", "2.009", "2.003", "thank you", true)
	decide("not needed")
	// The sender of a new mention must be authorized before displacing a pending question.
	send("U1", "2.010", "2.010", "3+4?", true)
	send("outside", "2.011", "2.010", "<@U> 3+4?", false)
	failDenial()
	if queue(1)[0].TS != "2.010" {
		t.Fatal("denied mention displaced an allowed question")
	}
	for range cap(s.decisionSlots) {
		s.decisionSlots <- struct{}{}
	}
	send("U2", "2.013", "2.010", "<@U> 3+4?", false)
	post("2.014")
	queue(0)
	for range cap(s.decisionSlots) {
		<-s.decisionSlots
	}
	// Pause during a lookup, after the first grant check but before model input.
	pauseOnLookup.Store(true)
	send("U1", "2.015", "2.015", "3+4?", true)
	pending := queue(1)[0]
	pending.CreatedAt = time.Now().Add(-time.Second)
	if err := s.dispatch(ctx, c, a, &pending); err != nil {
		t.Fatal(err)
	}
	s.wg.Wait()
	if pauseOnLookup.Load() {
		t.Fatal("lookup did not run")
	}
	queue(0)
	send("U1", "3.001", "3.001", "3+4?", true)
	queue(0)
	send("U2", "3.002", "3.002", "<@U> 3+4?", false)
	post("3.003")
	if decisions.Load() != 8 || answers.Load() != 8 {
		t.Fatal("unexpected classifier or answer count", decisions.Load(), answers.Load())
	}
}

func TestIMPassiveScheduleIsNotAnInvitation(t *testing.T) {
	ctx := t.Context()
	s, a := testDeliveryService(t, testdb.New(t))
	def := &store.IMSchedule{OwnerID: a.OwnerID, AccountID: a.ID, Name: "News", Schedule: "@hourly", Brief: "news", Enabled: true, ChannelID: "C1"}
	if err := s.db.SaveSchedule(ctx, def, a.Version, 50); err != nil {
		t.Fatal(err)
	}
	tick, _, err := s.db.EnqueueSchedule(ctx, def, time.Now(), store.NewID(), settings.KeyIMPauseProactive)
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.db.BeginSchedule(ctx, tick)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.db.Settle(ctx, run.ID, "completed", "news", []store.IMOutbound{{Kind: "reply", Text: "news", Part: 1, Parts: 1}}); err != nil {
		t.Fatal(err)
	}
	posts, err := s.db.NextPosts(ctx, a.ID)
	if err != nil || len(posts) != 1 {
		t.Fatal("missing root", err)
	}
	if err := s.db.Sending(ctx, &posts[0], a.Version); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Receipt(ctx, &posts[0], "posted", "1.001", "", 0); err != nil {
		t.Fatal(err)
	}
	msg := slack.Event{Type: "message", ChannelID: "C1", UserID: "U1", TS: "1.002", ThreadTS: "1.001", Text: "Details?", Ordinary: true}
	if err := s.receive(ctx, a, msg); err != nil {
		t.Fatal(err)
	}
	if q, err := s.db.Queue(ctx, a.ID); err != nil || len(q) != 0 {
		t.Fatal("a scheduled post opened a passive thread", err)
	}
}

func TestIMAutomaticInterruption(t *testing.T) {
	for _, phase := range []string{"restart", "pause", "stop", "mention", "denied", "no native stop", "status error"} {
		t.Run(phase, func(t *testing.T) {
			ctx := t.Context()
			s, a := testDeliveryService(t, testdb.New(t))
			a.Description, a.ResponseMode = "Arithmetic", "active"
			applyTestBehavior(t, s.db, a)
			if err := s.db.SaveAccount(ctx, a, "********"); err != nil {
				t.Fatal(err)
			}
			if err := s.db.Verify(ctx, a); err != nil {
				t.Fatal(err)
			}
			msg := slack.Event{Type: "message", ChannelID: "C1", UserID: "U1", TS: "1.001", ThreadTS: "1.001", Text: "1+2?", Ordinary: true}
			if err := s.receive(ctx, a, msg); err != nil {
				t.Fatal(err)
			}
			head := func() store.IMInbound {
				t.Helper()
				q, err := s.db.Queue(ctx, a.ID)
				if err != nil || len(q) != 1 {
					t.Fatal(len(q), err)
				}
				return q[0]
			}
			in := head()
			if err := s.db.PromoteCandidate(ctx, &in); err != nil {
				t.Fatal(err)
			}
			in = head()
			place := &store.IMPlace{AccountID: a.ID, ChannelID: in.ChannelID, Name: "numbers"}
			conv, err := s.db.Attach(ctx, &in, place, "numbers", "")
			if err != nil {
				t.Fatal(err)
			}
			r := &store.IMRun{ID: store.NewID(), SessionID: conv.SessionID, SessionGen: conv.SessionGen, PlaceID: place.ID, AccountID: a.ID,
				AgentConfigID: a.AgentConfigID, InboundID: in.ID, ChannelID: in.ChannelID, ThreadTS: in.ThreadTS,
				Initiator: in.UserID, Source: "slack", Proactive: true, Destination: "thread", Version: a.Version}
			if phase == "mention" || phase == "denied" {
				msg.TS, msg.Ordinary, msg.Text = "1.002", false, "<@U> 1+2?"
				if phase == "denied" {
					msg.UserID = "U2"
				}
				if err := s.receive(ctx, a, msg); err != nil {
					t.Fatal(err)
				}
				mention := head()
				if mention.EventType != "message" {
					t.Fatal("queued automatic turn blocked a mention")
				}
				if err := s.db.Claim(ctx, r); !errors.Is(err, store.ErrIMConflict) {
					t.Fatal("automatic claim did not defer to pending mention", err)
				}
				if phase == "denied" {
					if err := s.db.Reject(ctx, mention, "access", nil); err != nil {
						t.Fatal(err)
					}
					if head().ID != in.ID {
						t.Fatal("denied mention displaced an authorized question")
					}
					if err := s.db.Claim(ctx, r); err != nil {
						t.Fatal("denied mention blocked the automatic turn", err)
					}
					return
				}
				if _, err := s.db.Attach(ctx, &mention, place, "numbers", ""); err != nil {
					t.Fatal(err)
				}
				if err := s.db.Reject(ctx, mention, "test complete", nil); err != nil {
					t.Fatal(err)
				}
				if q, err := s.db.Queue(ctx, a.ID); err != nil || len(q) != 0 {
					t.Fatal("stale automatic turn survived", err)
				}
				return
			}
			if err := s.db.Claim(ctx, r); err != nil {
				t.Fatal(err)
			}
			switch phase {
			case "no native stop", "status error":
				remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					if req.URL.Path != "/api/agents.sessions.setStatus" {
						t.Error("unexpected Slack request", req.URL.Path)
					}
					if phase == "status error" {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					_, _ = io.WriteString(w, `{"ok":true,"warning":"missing_agent_session_stopped_event_subscription"}`)
				}))
				defer remote.Close()
				c := &connection{client: slack.NewTestClient("bot", "app", remote.URL), states: map[string]threadState{}}
				if err := s.statuses(ctx, c, a); err != nil {
					t.Fatal(err)
				}
				if posts, err := s.db.NextPosts(ctx, a.ID); err != nil || len(posts) != 0 {
					t.Fatal("automatic turn posted a progress message", err)
				}
				if err := s.db.Settle(ctx, r.ID, "failed", "", nil); err != nil {
					t.Fatal(err)
				}
			case "restart":
				work, err := s.recoveryOutcome(ctx, r)
				if err != nil || work.status != "interrupted" {
					t.Fatal(work.status, err)
				}
				if err := s.writeSettlement(ctx, work); err != nil {
					t.Fatal(err)
				}
			case "pause":
				if err := s.runner.Deps.Settings.Set(ctx, settings.KeyIMPauseProactive, "true"); err != nil {
					t.Fatal(err)
				}
				if err := s.db.Settle(ctx, r.ID, "cancelled", "", nil); err != nil {
					t.Fatal(err)
				}
				if err := s.runner.Deps.Settings.Set(ctx, settings.KeyIMPauseProactive, "false"); err != nil {
					t.Fatal(err)
				}
			case "stop":
				stop := &store.IMInbound{EventType: "stop", UserID: "U1", AccountID: a.ID, Version: a.Version, ChannelID: in.ChannelID, ThreadTS: in.ThreadTS, TS: fmt.Sprintf("stop:%d.001", r.CreatedAt.Unix()+1)}
				if err := s.db.Receive(ctx, stop); err != nil {
					t.Fatal(err)
				}
				if err := s.control(ctx, a, *stop); err != nil {
					t.Fatal(err)
				}
			}
			if muted, err := s.db.ThreadMuted(ctx, &in); err != nil || muted != (phase == "stop") {
				t.Fatal("only an explicit stop should mute", muted, err)
			}
			if posts, err := s.db.NextPosts(ctx, a.ID); err != nil || len(posts) != 0 {
				t.Fatal("interrupted automatic turn queued a notice", err)
			}
		})
	}
}

func applyTestBehavior(t *testing.T, db *store.IMStore, a *store.IMAccount) {
	t.Helper()
	ctx := t.Context()
	d, err := db.Definitions().Get(ctx, a.DefinitionID)
	if err != nil {
		t.Fatal(err)
	}
	d.ResponseMode, d.Description = a.ResponseMode, a.Description
	if err := db.UpdateDefinition(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err := db.ApplyDefinition(ctx, a.OwnerID, a.ID, a.Version, d.Version); err != nil {
		t.Fatal(err)
	}
	a.Version++
	a.DefinitionVersion, a.Description = d.Version, d.Description
}
