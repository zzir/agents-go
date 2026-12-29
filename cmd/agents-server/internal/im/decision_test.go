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

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/participation"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func TestIMDecisionOutputBudget(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		calls        int32
	}{
		{"retry", "", 2},
		{"second limit", "decision unavailable", 2},
		{"bad output", "decision unavailable", 1},
		{"membership lost", "access unavailable", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			db := testdb.New(t)
			s, a := testDeliveryService(t, db)
			st := s.runner.Deps.Stores
			var calls atomic.Int32
			model := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempt := calls.Add(1)
				var req struct {
					MaxTokens int `json:"max_tokens"`
					Tools     []any
					Format    json.RawMessage `json:"response_format"`
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				if attempt > 2 || req.MaxTokens != 4096*int(attempt) || len(req.Tools) != 0 || !strings.Contains(string(req.Format), `"enum"`) {
					t.Errorf("attempt %d budget %d tools %d", attempt, req.MaxTokens, len(req.Tools))
				}
				finish, text := "stop", `{"decision":"reply"}`
				switch {
				case tc.name == "bad output":
					text = `{"decision":"maybe"}`
				case attempt == 1 || tc.name == "second limit":
					// Even syntactically complete output is untrusted after a length stop.
					finish = "length"
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprintf(w, "data: "+`{"id":"r","object":"chat.completion.chunk","model":"test","choices":[{"index":0,"delta":{"role":"assistant","content":%q},"finish_reason":%q}]}`+"\n\ndata: [DONE]\n\n", text, finish)
			}))
			defer model.Close()
			old := http.DefaultTransport
			http.DefaultTransport = model.Client().Transport
			defer func() { http.DefaultTransport = old }()
			provider := &store.Provider{Name: "local", Type: "chat_completions", Scope: store.ScopeGlobal, OwnerID: a.OwnerID, APIKey: "test", BaseURL: model.URL}
			if err := st.Providers.Create(ctx, provider); err != nil {
				t.Fatal(err)
			}
			ac, err := st.AgentConfigs.Get(ctx, a.AgentConfigID)
			if err != nil {
				t.Fatal(err)
			}
			ac.ProviderID = provider.ID
			if err := st.AgentConfigs.Update(ctx, ac.ID, ac, nil); err != nil {
				t.Fatal(err)
			}
			remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/conversations.info":
					_, _ = io.WriteString(w, `{"ok":true,"channel":{"id":"C1","name":"numbers","is_channel":true,"is_member":true,"is_shared":false}}`)
				case "/api/users.info":
					_, _ = fmt.Fprintf(w, `{"ok":true,"user":{"id":"U1","team_id":"T","name":"Member","is_bot":false,"is_restricted":false,"is_ultra_restricted":false,"deleted":%t}}`, tc.name == "membership lost" && calls.Load() > 0)
				default:
					t.Errorf("unexpected API %s", r.URL.Path)
				}
			}))
			defer remote.Close()
			a.ResponseMode, a.Description = "active", "Arithmetic"
			applyTestBehavior(t, s.db, a)
			if err := s.db.SaveAccount(ctx, a, "********"); err != nil {
				t.Fatal(err)
			}
			if err := s.db.Verify(ctx, a); err != nil {
				t.Fatal(err)
			}
			c := &connection{account: *a, client: slack.NewTestClient("bot", "app", remote.URL), status: "connected"}
			in := store.IMInbound{AccountID: a.ID, Version: a.Version, UserID: "U1", ChannelID: "C1", ThreadTS: "1.001", TS: "1.001", Text: "3+4?", EventType: "candidate"}
			if err := s.db.Receive(ctx, &in); err != nil {
				t.Fatal(err)
			}
			in.CreatedAt = time.Now().Add(-time.Second)
			if err := participation.Decide(ctx, s.runner, c.client, a, &in, s.proactivePaused); err != nil {
				t.Fatal(err)
			}
			var saved store.IMInbound
			if err := db.NewSelect().Model(&saved).Where("id=?", in.ID).Scan(ctx); err != nil {
				t.Fatal(err)
			}
			if calls.Load() != tc.calls || saved.Reason != tc.reason || (saved.EventType == "automatic") != (tc.reason == "") || tc.reason != "" && saved.Text != "" {
				t.Errorf("calls=%d event=%s status=%s reason=%q", calls.Load(), saved.EventType, saved.Status, saved.Reason)
			}
		})
	}
}
