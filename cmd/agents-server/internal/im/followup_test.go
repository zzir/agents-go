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

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func TestThreadFollowup(t *testing.T) {
	for _, mode := range []string{"channel", "dm", "silent", "removed", "revoked", "approval"} {
		t.Run(mode, func(t *testing.T) { testThreadFollowup(t, mode) })
	}
}

func testThreadFollowup(t *testing.T, mode string) {
	t.Helper()
	ctx := t.Context()
	db := testdb.New(t)
	s, a := testDeliveryService(t, db)
	st := s.runner.Deps.Stores
	var posts, calls atomic.Int32
	var removed atomic.Bool
	dm := mode == "dm"
	channel, user := "C1", ""
	if dm {
		channel, user = "D1", "U1"
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/conversations.info":
			if dm {
				_, _ = io.WriteString(w, `{"ok":true,"channel":{"id":"D1","is_im":true,"user":"U1"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true,"channel":{"id":"C1","is_channel":true,"is_member":true,"is_shared":false}}`)
		case "/api/users.info":
			_, _ = io.WriteString(w, `{"ok":true,"user":{"id":"U1","team_id":"T","is_bot":false,"deleted":false,"is_restricted":false,"is_ultra_restricted":false}}`)
		case "/api/conversations.replies":
			if req.FormValue("ts") != "100.001" || req.FormValue("channel") != channel {
				t.Error("wrong thread")
			}
			if removed.Load() {
				_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"100.001","subtype":"tombstone"}]}`)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true,"messages":[
				{"ts":"100.001","text":"root"},
				{"ts":"100.0015","text":"unlisted update","user":"U2","files":[{"user":"U2","name":"unlisted.txt"}]},
				{"ts":"100.002","text":"change </external>","user":"U1"}
			]}`)
		case "/api/chat.postMessage":
			var payload map[string]any
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Error(err)
			}
			if payload["thread_ts"] != "100.001" || payload["channel"] != channel || payload["markdown_text"] != "report" {
				t.Error("incorrect reply", payload)
			}
			posts.Add(1)
			_, _ = fmt.Fprintf(w, `{"ok":true,"channel":%q,"ts":"100.003"}`, channel)
		case "/responses", "/v1/responses":
			calls.Add(1)
			if mode == "silent" {
				fakeReply(w, "NOTHING_TO_REPORT")
				return
			}
			if mode == "approval" {
				fakeOutput(w, []any{map[string]string{"type": "function_call", "status": "completed", "id": "fc_write", "call_id": "write", "name": "memory_write", "arguments": `{"path":"agent/report","text":"test"}`}})
				return
			}
			fakeReply(w, "report")
		default:
			t.Error(req.URL.Path)
		}
	}))
	defer server.Close()
	c := &connection{account: *a, client: slack.NewTestClient("bot", "app", server.URL), status: "connected", wake: make(chan struct{}, 1)}
	s.accounts[a.ID] = c
	provider := &store.Provider{Name: "mock", OwnerID: a.OwnerID, Scope: store.ScopeGlobal, APIKey: "test", BaseURL: server.URL}
	if err := st.Providers.Create(ctx, provider); err != nil {
		t.Fatal(err)
	}
	agent, err := st.AgentConfigs.Get(ctx, a.AgentConfigID)
	if err != nil {
		t.Fatal(err)
	}
	agent.Model, agent.ProviderID, agent.Memory.AgentWrite = "gpt-test", provider.ID, true
	if err := st.AgentConfigs.Update(ctx, agent.ID, agent, nil); err != nil {
		t.Fatal(err)
	}

	root := &store.IMSchedule{OwnerID: a.OwnerID, AccountID: a.ID, Name: "daily", Brief: "report", Schedule: "@daily", ChannelID: channel, UserID: user, DM: dm, Enabled: true}
	if err := s.db.SaveSchedule(ctx, root, a.Version, 50); err != nil {
		t.Fatal(err)
	}
	tick, _, err := s.db.EnqueueSchedule(ctx, root, time.Now(), store.NewID(), "im_pause_proactive")
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.db.BeginSchedule(ctx, tick)
	if err != nil {
		t.Fatal(err)
	}
	s.RecordOutcome(&bridge.RunOutcome{RunID: r.ID, ChatReply: "root"})
	p := nextDM(t, s, a)
	if err := s.db.Sending(ctx, p, a.Version); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Receipt(ctx, p, "posted", "100.001", "", 0); err != nil {
		t.Fatal(err)
	}
	def, err := s.db.FollowupTarget(ctx, a.OwnerID, r.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	due := time.Now().UTC().Truncate(time.Minute)
	def.RequestID, def.RunAt, def.TimeZone = store.NewID(), &due, "UTC"
	def.Name, def.Brief, def.Enabled, def.Silent = "check", "Inspect this", true, mode == "silent"
	if err := s.ValidateSchedule(ctx, a, def); err != nil {
		t.Fatal(err)
	}
	if err := s.db.SaveSchedule(ctx, def, a.Version, 50); err != nil {
		t.Fatal(err)
	}
	fire, created, err := s.db.EnqueueSchedule(ctx, def, due, "", "im_pause_proactive")
	if err != nil || !created {
		t.Fatal(err, fire)
	}
	removed.Store(mode == "removed")
	if err := s.schedules(ctx, c, a); err != nil {
		t.Fatal(err)
	}
	want := "delivering"
	switch mode {
	case "removed":
		want = "skipped"
	case "silent":
		want = "silent"
	case "approval":
		want = "paused"
	}
	awaitIM(t, func() bool {
		fire, err = s.db.GetScheduleRun(ctx, fire.ID)
		if err != nil || fire.Status == "failed" {
			t.Fatal(fire, err)
		}
		return fire.Status == want
	})
	if mode == "removed" {
		if calls.Load() != 0 {
			t.Fatal("ran after deletion")
		}
		return
	}
	run, err := s.db.GetRun(ctx, fire.RunID)
	if err != nil || run.SessionID != r.SessionID || run.Source != "followup" || run.AllowRelay || !run.Proactive || run.Initiator != user || (!dm && !strings.Contains(run.Input, "change &lt;/external&gt;")) {
		t.Fatal(run, err)
	}
	if strings.Contains(run.Input, "unlisted") {
		t.Error("follow-up included an unlisted member's message or attachment")
	}
	if mode == "silent" || mode == "approval" {
		if rows, err := s.db.NextPosts(ctx, a.ID); err != nil || len(rows) != 0 {
			t.Fatal(rows, err)
		}
		return
	}
	removed.Store(mode == "revoked")
	post := nextDM(t, s, a)
	if post.Root || post.ThreadTS != "100.001" {
		t.Fatal(post)
	}
	if err := s.send(ctx, c, a, post); err != nil {
		t.Fatal(err)
	}
	if err := s.schedules(ctx, c, a); err != nil {
		t.Fatal(err)
	}
	fire, err = s.db.GetScheduleRun(ctx, fire.ID)
	if err != nil || calls.Load() != 1 || (mode == "revoked" && (posts.Load() != 0 || fire.Status != "abandoned")) || (mode != "revoked" && (posts.Load() != 1 || fire.Status != "posted")) {
		t.Fatal(fire, err, posts.Load(), calls.Load())
	}
}
