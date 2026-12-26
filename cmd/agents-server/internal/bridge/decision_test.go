package bridge

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestDecisionReviewIsAdvisory(t *testing.T) {
	ctx := t.Context()
	srv := execSeriesModel(t, "pwd")
	defer srv.Close()
	r, s, a := trustFixture(t, srv.URL)
	a.Approval.CommandReview = "auto"
	if _, err := r.db.NewUpdate().Model(a).Column("approval").WherePK().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Deps.Users.EnsureLocalUser(ctx); err != nil {
		t.Fatal(err)
	}
	reviewer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/v1/decisions" {
			t.Error("wrong endpoint")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"answers":[{"name":"review","type":"choice","choice":"allow","confidence":1,"probabilities":[{"value":"allow","probability":1},{"value":"ask","probability":0},{"value":"block","probability":0}]}],"usage":{"input_tokens":31,"output_tokens":0}}`))
	}))
	old := http.DefaultTransport
	http.DefaultTransport = reviewer.Client().Transport
	t.Cleanup(func() { reviewer.Close(); http.DefaultTransport = old })
	ac := &store.AgentConfig{Name: "native", Model: "m", OwnerID: s.OwnerID, Scope: store.ScopeGlobal, ProviderID: testProvider(t, r.db, "review", "sample", reviewer.URL+"/v1"), Behavior: store.BehaviorGroup{Purpose: "decision"}}
	if err := r.Deps.AgentConfigs.Create(ctx, ac); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{settings.KeyTitleAgent, settings.KeySummaryAgent, settings.KeyMemoryAgent} {
		if ValidateSystemAgent(ctx, r.Deps.Stores, key, ac.ID) == nil {
			t.Fatalf("accepted %s", key)
		}
	}
	for _, key := range []string{settings.KeyCommandAgent, settings.KeyGuardrailAgent} {
		if err := ValidateSystemAgent(ctx, r.Deps.Stores, key, ac.ID); err != nil {
			t.Fatal(err)
		}
		if err := r.Deps.Settings.Set(ctx, key, ac.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.BuildFullAgent(ctx, ac.ID, "", s.OwnerID); err == nil {
		t.Fatal("built native reviewer as a chat agent")
	}
	id, err := r.StartRun(s.ID, a.ID, s.WorkspaceID, RunInput{Direct: true, Text: "show working directory"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := pausedCommand(t, r, s.ID, id).CommandReview; got != "allow" {
		t.Fatalf("paused advice %q", got)
	}
	// A valid command answer is malformed for the guardrail's distinct vocabulary.
	if _, err := r.Deps.reviewGuardrail(ctx, "policy", agents.GuardrailPayload{Stage: agents.StageOutput, Output: "text"}); !errors.Is(err, errReviewUnavailable) {
		t.Fatalf("invalid guardrail accepted: %v", err)
	}
	samples, err := r.Deps.TestDecisions(ctx, ac.ID)
	if err != nil || len(samples) != 5 || samples[0].Result.Choice != "unavailable" || samples[2].Result.Choice != "allow" {
		t.Fatalf("samples %+v: %v", samples, err)
	}
	totals := r.Deps.ReviewUsage(ac.ID)
	if u := totals["command"]; u.Requests != 1 || u.Unavailable != 0 || u.InputTokens != 31 || u.MissingOutput != 0 {
		t.Fatalf("command totals %+v", u)
	}
	if u := totals["guardrail"]; u.Requests != 1 || u.Unavailable != 1 || u.MissingInput != 1 {
		t.Fatalf("guardrail totals %+v", u)
	}
}
