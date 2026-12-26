package bridge

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/sandboxes"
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
	if u := totals["guardrail"]; u.Requests != 1 || u.Unavailable != 1 || u.InputTokens != 31 || u.MissingInput != 0 || u.MissingOutput != 0 {
		t.Fatalf("guardrail totals %+v", u)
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
