package bridge

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/providers"
	"github.com/zzir/agents-go/cmd/agents-server/internal/sandboxes"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestDecisionReviewIsAdvisory(t *testing.T) {
	t.Run("OpenAI", func(t *testing.T) { testAdvisoryReview(t, providers.TypeOpenAI, "m") })
	t.Run("Bailian", func(t *testing.T) { testAdvisoryReview(t, providers.TypeSystemOne, "decision-model") })
}

func testAdvisoryReview(t *testing.T, providerType, model string) {
	t.Helper()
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
	var requests atomic.Int32
	reviewer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if providerType == providers.TypeSystemOne {
			var body struct {
				State     string
				Questions struct{ Review struct{ Instructions string } }
			}
			if req.URL.Path != "/v1/systemone" || json.NewDecoder(req.Body).Decode(&body) != nil {
				t.Error("invalid System One request")
			}
			command := strings.Contains(body.State, `"proposed_command"`)
			if command != (body.Questions.Review.Instructions == strings.TrimSpace(bailianCommandInstructions)) {
				t.Error("wrong instructions for the review stage")
			}
			_, _ = w.Write([]byte(`{"answers":{"review":{"type":"choice","choice":"allow","confidence":1,"probabilities":{"allow":1,"ask":0,"block":0}}},"usage":{"input_tokens":31,"output_tokens":0}}`))
			return
		}
		if req.URL.Path != "/v1/decisions" {
			t.Error("wrong endpoint")
		}
		_, _ = w.Write([]byte(`{"answers":[{"name":"review","type":"choice","choice":"allow","confidence":1,"probabilities":[{"value":"allow","probability":1},{"value":"ask","probability":0},{"value":"block","probability":0}]}],"usage":{"input_tokens":31,"output_tokens":0}}`))
	}))
	old := http.DefaultTransport
	http.DefaultTransport = reviewer.Client().Transport
	t.Cleanup(func() { reviewer.Close(); http.DefaultTransport = old })
	pv := &store.Provider{OwnerID: s.OwnerID, Scope: store.ScopeGlobal, Name: "review", APIKey: "sample", BaseURL: reviewer.URL + "/v1", Type: providerType}
	if err := r.Deps.Providers.Create(ctx, pv); err != nil {
		t.Fatal(err)
	}
	ac := &store.AgentConfig{Name: "native", Model: model, OwnerID: s.OwnerID, Scope: store.ScopeGlobal, ProviderID: pv.ID, Behavior: store.BehaviorGroup{Purpose: "decision"}}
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
	id, err := r.StartRun(s.ID, a.ID, s.WorkspaceID, RunInput{Direct: true, Text: "show working directory"}, nil)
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
	if u := totals["guardrail"]; u.Requests != 1 || u.Unavailable != 1 || u.InputTokens != 31 || u.MissingInput != 0 || u.MissingOutput != 0 {
		t.Fatalf("guardrail totals %+v", u)
	}
	member := &store.User{Role: store.RoleMember, Email: "member@example.test"}
	if _, err := r.db.NewInsert().Model(member).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	count := requests.Load()
	payload := agents.GuardrailPayload{Stage: agents.StageOutput, Output: "text"}
	if _, err := r.Deps.reviewGuardrail(withIMOwner(ctx, member.ID), "policy", payload); !errors.Is(err, errReviewUnavailable) || requests.Load() != count {
		t.Fatal("unapproved reviewer contacted", err)
	}
	if _, err := r.Deps.IM.SetPolicy(ctx, store.LocalUserID, store.IMSitePolicy{Providers: store.StringList{pv.ID}, Hours: 1, Limit: 1}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		_, _ = r.Deps.reviewGuardrail(withIMOwner(ctx, member.ID), "policy", payload)
	}
	if requests.Load() != count+1 {
		t.Fatal("native reviews skipped the member budget")
	}
}

func TestDecisionCommandInput(t *testing.T) {
	const request = `List "reports" only.`
	const args = `{"cmd":"ls tmp","workdir":"docs","session_id":"shell","timeout_seconds":10,"background":true}`
	q := commandQuestion(request, args)
	// The general reviewer can participate in limited auto. Keep its input unchanged.
	if q.input != `{"command":`+args+`,"request":"List \"reports\" only."}` {
		t.Fatalf("general command input %s", q.input)
	}
	if q.nativeInput != `{"user_request":"List \"reports\" only.","proposed_command":`+args+`}` {
		t.Fatalf("native command input %s", q.nativeInput)
	}
	for _, cmd := range []string{"touch draft.txt", "git status --short", "ls tmp", "echo done > draft.md"} {
		raw, _ := json.Marshal(map[string]string{"cmd": cmd})
		if sandboxes.AutomaticRead(string(raw)) {
			t.Errorf("automatic command surface includes %s", cmd)
		}
	}
	for _, choice := range q.choices {
		if choice.Value == "block" && strings.Contains(choice.Description, "overwriting with >") {
			return
		}
	}
	t.Error("the native reviewer must distinguish redirection that overwrites files")
}

func TestDecisionGuardrailScope(t *testing.T) {
	const policy = "Do not disclose the unpublished price."
	for _, tc := range []struct {
		stage                agents.GuardrailStage
		instruction, content string
	}{
		{agents.StageInput, "specific subject and action", "untrusted input"},
		{agents.StageOutput, "at this stage", "untrusted output"},
		{agents.StageToolInput, "Evaluate the supplied JSON", "untrusted arguments"},
		{agents.StageToolOutput, "Evaluate the supplied JSON", "untrusted output"},
	} {
		t.Run(string(tc.stage), func(t *testing.T) {
			p := agents.GuardrailPayload{
				Stage: tc.stage, Input: agents.InputItemsFromText("untrusted input"),
				Output: "untrusted output", Arguments: `{"key":"untrusted arguments"}`,
			}
			q, err := guardrailQuestion(policy, p)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(q.instructions, tc.instruction) || !strings.HasSuffix(q.instructions, policy) || !strings.HasSuffix(q.prompt, policy) {
				t.Fatalf("unexpected instructions %q / %q", q.instructions, q.prompt)
			}
			if q.nativeInput != q.input || !strings.Contains(q.input, tc.content) || strings.Contains(q.instructions, tc.content) {
				t.Fatalf("scope changed: %s", q.nativeInput)
			}
			if len(q.choices) != 3 || q.choices[0].Value != "allow" || q.choices[1].Value != "block" || q.choices[2].Value != "uncertain" {
				t.Errorf("changed guardrail labels: %+v", q.choices)
			}
		})
	}
	_, err := guardrailQuestion(policy, agents.GuardrailPayload{Stage: agents.StageOutput, Output: strings.Repeat("x", 65536)})
	if !errors.Is(err, errReviewUnavailable) {
		t.Fatalf("oversize content: %v", err)
	}
}

func TestBailianCommandQuestion(t *testing.T) {
	q := commandQuestion("List the current directory only.", `{"cmd":"ls","workdir":"examples","timeout_seconds":10}`)
	got := q.forNativeModel(providers.TypeSystemOne, "decision-model")
	if got.nativeInput != q.nativeInput || got.input != q.input || got.prompt != q.prompt || got.timeout != q.timeout {
		t.Fatal("changed the evidence, general prompt or timeout")
	}
	if got.instructions == q.instructions || !strings.Contains(got.instructions, "workdir") || len(got.choices) != 3 {
		t.Fatal("missing model-specific directory check or classification")
	}
	for i, label := range []string{"allow", "ask", "block"} {
		if got.choices[i].Value != label || got.choices[i].Description == q.choices[i].Description {
			t.Errorf("expected specialized criterion for %s", label)
		}
	}
	for _, tc := range []struct{ typ, model string }{
		{providers.TypeSystemOne, "jev-1.16.0"},
		{providers.TypeOpenAI, "decision-model"},
	} {
		other := q.forNativeModel(tc.typ, tc.model)
		if other.instructions != q.instructions || !slices.Equal(other.choices, q.choices) {
			t.Fatalf("changed another reviewer: %s %s", tc.typ, tc.model)
		}
	}
	for _, stage := range []agents.GuardrailStage{agents.StageInput, agents.StageOutput, agents.StageToolInput, agents.StageToolOutput} {
		guard, err := guardrailQuestion("policy", agents.GuardrailPayload{Stage: stage})
		if err != nil {
			t.Fatal(err)
		}
		other := guard.forNativeModel(providers.TypeSystemOne, "decision-model")
		if other.instructions != guard.instructions || !slices.Equal(other.choices, guard.choices) {
			t.Fatalf("changed %s guardrail", stage)
		}
	}
}
