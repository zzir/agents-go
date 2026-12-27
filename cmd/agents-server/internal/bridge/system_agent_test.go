package bridge

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func systemFixture(t *testing.T, script func(int, []byte) []any) (*Runner, *store.Session, *store.AgentConfig) {
	t.Helper()
	srv := systemModel(t, script)
	ctx := t.Context()
	r, sessions, _, configs := newTaskTestRunner(t)
	if _, err := r.Deps.Users.EnsureLocalUser(ctx); err != nil {
		t.Fatal(err)
	}
	a := &store.AgentConfig{Name: "helper", OwnerID: store.LocalUserID, Scope: store.ScopeGlobal, ProviderID: testProvider(t, r.db, "primary", "k", srv.URL), Model: "gpt-test", Instructions: "private instructions"}
	if err := configs.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	s := &store.Session{ID: store.NewID(), Name: store.DefaultSessionName, OwnerID: a.OwnerID, AgentConfigID: a.ID}
	if err := sessions.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	return r, s, a
}

func addSessionText(t *testing.T, r *Runner, id, text string) string {
	t.Helper()
	es, err := r.Deps.Sessions.OpenEntries(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	item, err := session.NewItemEntry(agents.InputItemsFromText(text)[0], agents.Source{Type: agents.SourceUser})
	if err != nil {
		t.Fatal(err)
	}
	if err := es.Append(t.Context(), item); err != nil {
		t.Fatal(err)
	}
	leaf, err := es.Leaf(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return leaf
}

func TestSystemAgentIsolationAndSessionSummary(t *testing.T) {
	ctx := t.Context()
	r, s, a := systemFixture(t, func(call int, body []byte) []any {
		if call == 1 {
			checkSystemBudget(t, body, 1024)
		} else {
			checkSystemBudget(t, body, 2048)
		}
		if strings.Contains(string(body), "private instructions") || strings.Contains(string(body), `"tools":[{`) || !strings.Contains(string(body), "outline") {
			t.Error("unexpected context")
		}
		return sayOutput("short answer")
	})
	r.maybeGenerateTitle(ctx, s, a.ID, "outline", func(string, any) {})
	if got, err := r.Deps.Sessions.Get(ctx, s.ID); err != nil || got.Name != "short answer" {
		t.Fatalf("title: %v %v", got, err)
	}
	if _, err := r.SessionSummary(ctx, s.ID, s.OwnerID, true); !errors.Is(err, ErrSystemDisabled) {
		t.Fatal(err)
	}
	if err := ValidateSystemAgent(ctx, r.Deps.Stores, settings.KeySummaryAgent, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.Deps.Settings.Set(ctx, settings.KeySummaryAgent, a.ID); err != nil {
		t.Fatal(err)
	}
	root := addSessionText(t, r, s.ID, "outline")
	leaf := addSessionText(t, r, s.ID, "more")
	view, err := r.SessionSummary(ctx, s.ID, s.OwnerID, true)
	if err != nil || view.Summary.Text != "short answer" || view.Summary.Leaf != leaf {
		t.Fatalf("summary %v %v", view, err)
	}
	if _, err := r.SessionSummary(ctx, s.ID, "other", false); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	es, err := r.Deps.Sessions.OpenEntries(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := es.Leaf(ctx); err != nil || got != leaf {
		t.Fatal("history changed")
	}
	addSessionText(t, r, s.ID, "next")
	if v, err := r.SessionSummary(ctx, s.ID, s.OwnerID, false); err != nil || !v.Summary.Stale {
		t.Fatal("expected stale summary")
	}
	if _, err := r.Deps.Sessions.SaveSummary(ctx, s, leaf, "stale"); !errors.Is(err, store.ErrSessionChanged) {
		t.Fatal(err)
	}
	if err := es.Branch(ctx, root); err != nil {
		t.Fatal(err)
	}
	if v, err := r.SessionSummary(ctx, s.ID, s.OwnerID, false); err != nil || v.Summary != nil {
		t.Fatal("cross-branch summary")
	}
	if _, err := r.db.NewUpdate().Model(a).Set("scope=?", store.ScopePrivate).WherePK().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SessionSummary(ctx, s.ID, s.OwnerID, true); !errors.Is(err, ErrSystemUnavailable) {
		t.Fatalf("private binding: %v", err)
	}
}

func checkSystemBudget(t *testing.T, body []byte, want int) {
	t.Helper()
	var req struct {
		MaxOutputTokens int `json:"max_output_tokens"`
	}
	if err := json.Unmarshal(body, &req); err != nil || req.MaxOutputTokens != want {
		t.Errorf("expected bounded space for reasoning and answer, got %d tokens, error %v", req.MaxOutputTokens, err)
	}
}

func TestModelGuardrailDecisions(t *testing.T) {
	for _, tc := range []struct {
		answer string
		action agents.GuardrailAction
		fail   bool
	}{
		{`{"decision":"allow"}`, agents.GuardrailAllow, false},
		{`{"decision":"block"}`, agents.GuardrailTrip, false},
		{`{"decision":"uncertain"}`, agents.GuardrailTrip, false},
		{`{"decision":"block","decision":"allow"}`, 0, true},
		{`{"decision":"allow","reason":"private"}`, 0, true},
	} {
		t.Run(tc.answer, func(t *testing.T) {
			ctx := t.Context()
			r, _, a := systemFixture(t, func(_ int, b []byte) []any {
				checkSystemBudget(t, b, 384)
				if !strings.Contains(string(b), "new-message") || strings.Contains(string(b), "old-message") {
					t.Error("wrong scope")
				}
				return sayOutput(tc.answer)
			})
			g := &store.Guardrail{Name: "review", Mode: "model", Config: []byte(`{"policy":"no secrets"}`), Stages: []string{"input"}}
			if err := r.Deps.Guardrails.Create(ctx, g); err != nil {
				t.Fatal(err)
			}
			checks, err := r.Deps.GuardrailResolver.Build(ctx, []string{g.Name}, r.Deps.reviewGuardrail)
			if err != nil {
				t.Fatal(err)
			}
			p := agents.GuardrailPayload{Stage: agents.StageInput, Input: agents.InputItemsFromText("old-message"), NewInput: agents.InputItemsFromText("new-message")}
			if _, err := checks[0].Run(ctx, nil, p); !errors.Is(err, errReviewUnavailable) {
				t.Fatal("disabled reviewer allowed input")
			}
			if err := r.Deps.Settings.Set(ctx, settings.KeyGuardrailAgent, a.ID); err != nil {
				t.Fatal(err)
			}
			d, err := checks[0].Run(ctx, nil, p)
			if tc.fail != errors.Is(err, errReviewUnavailable) || (!tc.fail && d.Action != tc.action) {
				t.Fatalf("verdict %v: %v", d, err)
			}
		})
	}
}

// System tasks exercise authenticated requests only against a local TLS endpoint.
func systemModel(t *testing.T, script func(int, []byte) []any) *httptest.Server {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		send := sseWriter(w)
		sseCreated(send)
		resp := finishedResponse()
		resp["output"] = script(int(calls.Add(1)), body)
		send("response.completed", map[string]any{"type": "response.completed", "sequence_number": 1, "response": resp})
	}))
	old := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	t.Cleanup(func() { srv.Close(); http.DefaultTransport = old })
	return srv
}

func TestSystemContentMaskBeforeClipping(t *testing.T) {
	for _, v := range []string{
		"sk-" + strings.Repeat("x", 22), "Bearer " + "CANARY_123456", "secret='two words'", "验证码：123456", `{"api_key":"CANARY"}`,
		"redis://user:example@localhost:9000", "-----BEGIN " + "PRIVATE KEY-----\nexample\n-----END " + "PRIVATE KEY-----",
	} {
		if got := maskSystemText("a " + v + " b"); got != "a [redacted] b" && got != `a {[redacted]} b` {
			t.Errorf("credential left in test string %q", got)
		}
	}
	q := titleRequest(strings.Repeat("a", 1010) + " sk-" + strings.Repeat("b", 32))
	if strings.Contains(q.input, "bbb") {
		t.Fatal("exposed credential prefix")
	}
	if s := maskSystemText("How to store an API key and reset a password?"); strings.Contains(s, "redacted") {
		t.Fatal("masked ordinary text")
	}
}

func TestSystemAgentRechecksProvider(t *testing.T) {
	ctx := t.Context()
	r, s, a := systemFixture(t, func(_ int, _ []byte) []any { t.Error("unexpected request"); return nil })
	addSessionText(t, r, s.ID, "synthetic")
	if err := r.Deps.Settings.Set(ctx, settings.KeySummaryAgent, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.db.ExecContext(ctx, "UPDATE users SET disabled_at=CURRENT_TIMESTAMP WHERE id=?", a.OwnerID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SessionSummary(ctx, s.ID, s.OwnerID, true); !errors.Is(err, ErrSystemUnavailable) {
		t.Fatalf("disabled owner: %v", err)
	}
	if _, err := r.db.ExecContext(ctx, "UPDATE users SET disabled_at=NULL WHERE id=?", a.OwnerID); err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{"UPDATE providers SET scope='private' WHERE id=?", "DELETE FROM providers WHERE id=?"} {
		if _, err := r.db.ExecContext(ctx, change, a.ProviderID); err != nil {
			t.Fatal(err)
		}
		if _, err := r.SessionSummary(ctx, s.ID, s.OwnerID, true); !errors.Is(err, ErrSystemUnavailable) {
			t.Fatalf("stale provider: %v", err)
		}
	}
}

func TestSystemAgentRequiresOneCompleteAnswer(t *testing.T) {
	const verdict = `{"decision":"allow"}`
	r, _, a := systemFixture(t, func(call int, _ []byte) []any {
		output := sayOutput(verdict)
		msg := output[0].(map[string]any)
		switch call {
		case 1:
			msg["content"] = append(msg["content"].([]any), map[string]any{"type": "refusal", "refusal": "declined"})
		case 2:
			msg["status"] = "incomplete"
		case 3:
			msg["phase"] = "commentary"
		case 4:
			return append([]any{map[string]any{"type": "reasoning", "summary": []any{}}}, output...)
		}
		return output
	})
	ctx := t.Context()
	if err := r.Deps.Settings.Set(ctx, settings.KeyGuardrailAgent, a.ID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		fail bool
	}{{"mixed refusal", true}, {"incomplete", true}, {"commentary", true}, {"reasoning and answer", false}} {
		d, err := r.Deps.reviewGuardrail(ctx, "policy", agents.GuardrailPayload{Stage: agents.StageOutput, Output: "text"})
		if tc.fail != errors.Is(err, errReviewUnavailable) || (!tc.fail && d.Action != agents.GuardrailAllow) {
			t.Errorf("%s: decision %v, error %v", tc.name, d, err)
		}
	}
	u := r.Deps.ReviewUsage(a.ID)["guardrail"]
	if u.Unavailable != 3 || u.InputTokens != 4 || u.OutputTokens != 4 {
		t.Errorf("review accounting: %+v", u)
	}
}

func TestParticipationRequiresOneVerdict(t *testing.T) {
	if participationDecision(`{"decision":"skip","decision":"reply"}`) != "" || participationDecision(`{"decision":"reply"}`) != "reply" {
		t.Error("participation requires a single unambiguous decision")
	}
}
