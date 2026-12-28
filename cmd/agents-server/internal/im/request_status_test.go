package im

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func TestIMGuardrailNotice(t *testing.T) {
	for _, tc := range []struct {
		stage, channel, contact, want string
	}{
		{"input", "C1", " U9 ", "blocked this request. For help, contact Taylor."},
		{"output", "D1", "", "sharing the reply. For help, contact an administrator."},
		{"output", "C1", "U8", "sharing the reply. For help, contact an administrator."},
	} {
		t.Run(tc.stage+tc.channel, func(t *testing.T) {
			ctx := t.Context()
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			s, a := testDeliveryService(t, testdb.New(t))
			st := s.runner.Deps.Stores
			model := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fakeReply(w, "private-answer")
			}))
			defer model.Close()
			old := http.DefaultTransport
			http.DefaultTransport = model.Client().Transport
			defer func() { http.DefaultTransport = old }()
			provider := &store.Provider{Name: "mock", OwnerID: a.OwnerID, Scope: store.ScopeGlobal, APIKey: "test", BaseURL: model.URL}
			check(st.Providers.Create(ctx, provider))
			g := &store.Guardrail{Name: "private-rule", Mode: "regex", Stages: []string{tc.stage}, Config: json.RawMessage(`{"pattern":"private-"}`)}
			check(st.Guardrails.Create(ctx, g))
			agent, err := st.AgentConfigs.Get(ctx, a.AgentConfigID)
			check(err)
			agent.ProviderID, agent.Guardrails.Guardrails = provider.ID, []string{g.Name}
			check(st.AgentConfigs.Update(ctx, agent.ID, agent, nil))
			a.GuardrailContact = tc.contact
			check(s.db.SaveAccount(ctx, a, "mask"))
			check(s.db.Verify(ctx, a))
			a, err = s.db.CheckAccount(ctx, a.ID, a.Version)
			check(err)
			if a.GuardrailContact != strings.TrimSpace(tc.contact) || a.DMApprover != "" || len(a.Approvers) != 0 {
				t.Fatal("unexpected guardrail contact or reviewer")
			}
			var sent atomic.Int32
			sl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch req.URL.Path {
				case "/api/users.info":
					id := req.FormValue("user")
					_, _ = fmt.Fprintf(w, `{"ok":true,"user":{"id":%q,"team_id":"T","name":"Taylor","is_bot":false,"deleted":false,"is_restricted":%t,"is_ultra_restricted":false}}`, id, id == "U8")
				case "/api/conversations.info":
					if tc.channel == "D1" {
						_, _ = fmt.Fprint(w, `{"ok":true,"channel":{"id":"D1","user":"U1","is_im":true}}`)
					} else {
						_, _ = fmt.Fprint(w, `{"ok":true,"channel":{"id":"C1","name":"team","is_channel":true,"is_member":true,"is_shared":false}}`)
					}
				case "/api/chat.postMessage":
					var msg map[string]any
					if err := json.NewDecoder(req.Body).Decode(&msg); err != nil {
						t.Error(err)
					}
					body := fmt.Sprint(msg)
					if msg["channel"] != tc.channel || msg["thread_ts"] != "100.001" || !strings.Contains(body, tc.want) ||
						strings.Contains(body, "private-") || strings.Contains(body, "<@") || strings.Contains(body, "action_id") {
						t.Error("wrong audience or unsafe guardrail notice", body)
					}
					sent.Add(1)
					_, _ = fmt.Fprintf(w, `{"ok":true,"channel":%q,"ts":"100.002"}`, tc.channel)
				default:
					t.Error(req.URL.Path)
				}
			}))
			defer sl.Close()
			c := &connection{account: *a, client: slack.NewTestClient("bot", "app", sl.URL), status: "connected", wake: make(chan struct{}, 1)}
			s.accounts[a.ID] = c
			in := &store.IMInbound{AccountID: a.ID, Version: a.Version, EventType: "message", DM: tc.channel == "D1",
				ChannelID: tc.channel, ThreadTS: "100.001", TS: "100.001", UserID: "U1", Text: "private-question"}
			check(s.db.Receive(ctx, in))
			check(s.dispatch(ctx, c, a, in))
			awaitIM(t, func() bool {
				rows, _ := s.db.NextPosts(ctx, a.ID)
				return len(rows) > 0
			})
			p := nextDM(t, s, a)
			if p.Kind != "guardrail" || strings.Contains(p.Text, "private-") {
				t.Fatal("expected a fixed safety notice", p.Kind, p.Text)
			}
			check(s.send(ctx, c, a, p))
			if sent.Load() != 1 {
				t.Fatal("missing safety notice")
			}
		})
	}
}

func TestIMGuardrailOnlyForDirectRequests(t *testing.T) {
	s := &Service{}
	out := &bridge.RunOutcome{ErrCode: string(agents.CodeGuardrailTripwire), GuardrailStage: agents.StageToolOutput, ErrMessage: "private", FinalText: "private"}
	r := &store.IMRun{Source: "slack", Destination: "thread", Initiator: "U1", InboundID: "event", ChannelID: "C1", ThreadTS: "1.001"}
	got := s.planOutcome(t.Context(), r, out)
	if len(got.posts) != 1 || got.posts[0].Kind != "guardrail" || got.posts[0].Text != "🛡️ A safety policy stopped this operation." {
		t.Fatal("expected generic operation notice", got.posts)
	}
	r.Proactive = true
	if len(s.planOutcome(t.Context(), r, out).posts) != 0 {
		t.Fatal("automatic response posted a diagnostic")
	}
	for _, source := range []string{"schedule", "followup", "peer"} {
		r.Source = source
		for _, p := range s.planOutcome(t.Context(), r, out).posts {
			if p.Kind == "guardrail" || strings.Contains(p.Text, "private") {
				t.Fatal("unexpected guardrail notice", source)
			}
		}
	}
}
