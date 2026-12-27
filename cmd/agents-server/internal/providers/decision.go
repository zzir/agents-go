package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"

	sdk "github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// Choice is a machine label with its meaning for the reviewer.
type Choice struct{ Value, Description string }

// Decision carries only the requested classification and reported usage.
type Decision struct {
	Choice        string             `json:"choice"`
	Confidence    *float64           `json:"confidence,omitempty"`
	Probabilities map[string]float64 `json:"probabilities,omitempty"`
	InputTokens   *int64             `json:"input_tokens,omitempty"`
	OutputTokens  *int64             `json:"output_tokens,omitempty"`
}

var errDecision = errors.New("decision unavailable")

func validDecisionURL(base string) bool {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	path := strings.TrimRight(u.Path, "/")
	return !strings.HasSuffix(path, "/systemone") && !strings.HasSuffix(path, "/decisions")
}

// ValidateDecision checks the saved destination. An empty OpenAI URL means the official endpoint.
func ValidateDecision(p store.Provider) error {
	def, err := DefFor(p.Type)
	if err != nil || def.DecisionAPI == "" || p.AuthMode != "" || p.APIKey == "" {
		return errors.New("decisions require an OpenAI or System One provider with an API key")
	}
	if (def.Type != TypeOpenAI || p.BaseURL != "") && !validDecisionURL(p.BaseURL) {
		return errors.New("decisions require an HTTPS API base URL")
	}
	return nil
}

// Decide asks exactly one choice question. Never redirect review data or retry on another endpoint.
func Decide(ctx context.Context, p store.Provider, model, input, instructions string, choices []Choice) (Decision, error) {
	if ValidateDecision(p) != nil || strings.TrimSpace(model) == "" || len(choices) == 0 {
		return Decision{}, errDecision
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var d Decision
	var err error
	if p.Type == TypeSystemOne {
		d, err = systemOne(ctx, client, p, model, input, instructions, choices)
	} else {
		d, err = openAIDecision(ctx, client, p, model, input, instructions, choices)
	}
	if err != nil || ctx.Err() != nil || !d.valid(choices) {
		// A rejected answer may still have billed usage. Never return its verdict.
		usage := Decision{}
		if d.InputTokens != nil && *d.InputTokens >= 0 {
			usage.InputTokens = d.InputTokens
		}
		if d.OutputTokens != nil && *d.OutputTokens >= 0 {
			usage.OutputTokens = d.OutputTokens
		}
		return usage, errDecision
	}
	return d, nil
}

func (d Decision) valid(choices []Choice) bool {
	if d.Confidence == nil || *d.Confidence < 0 || *d.Confidence > 1 || len(d.Probabilities) != len(choices) {
		return false
	}
	if d.InputTokens != nil && *d.InputTokens < 0 || d.OutputTokens != nil && *d.OutputTokens < 0 {
		return false
	}
	selected, ok := d.Probabilities[d.Choice]
	if !ok {
		return false
	}
	sum := 0.0
	for _, c := range choices {
		v, found := d.Probabilities[c.Value]
		if !found || v < 0 || v > 1 || v > selected {
			return false
		}
		sum += v
	}
	// Some endpoints round each probability to two decimal places.
	return math.Abs(sum-1) <= 0.02
}

func openAIDecision(ctx context.Context, client *http.Client, p store.Provider, model, input, instructions string, choices []Choice) (Decision, error) {
	if p.BaseURL == "" {
		p.BaseURL = "https://api.openai.com/v1"
	}
	api := sdk.NewClient(option.WithAPIKey(p.APIKey), option.WithBaseURL(p.BaseURL), option.WithMaxRetries(0), option.WithHTTPClient(client))
	q := sdk.DecisionNewParamsQuestionChoice{Name: sdk.String("review"), Instructions: sdk.DecisionNewParamsQuestionChoiceInstructionsUnion{OfString: sdk.String(instructions)}}
	for _, c := range choices {
		q.Choices = append(q.Choices, sdk.DecisionNewParamsQuestionChoiceChoice{Value: sdk.DecisionNewParamsQuestionChoiceChoiceValueUnion{OfString: sdk.String(c.Value)}, Description: sdk.String(c.Description)})
	}
	result, err := api.Decisions.New(ctx, sdk.DecisionNewParams{Model: model, Input: sdk.DecisionNewParamsInputUnion{OfString: sdk.String(input)}, Questions: []sdk.DecisionNewParamsQuestionUnion{{OfChoice: &q}}})
	if err != nil || result == nil || !jsontext.Value(result.RawJSON()).IsValid() {
		return Decision{}, errDecision
	}
	var d Decision
	if result.Usage.JSON.InputTokens.Valid() {
		d.InputTokens = &result.Usage.InputTokens
	}
	if result.Usage.JSON.OutputTokens.Valid() {
		d.OutputTokens = &result.Usage.OutputTokens
	}
	if len(result.Answers) != 1 {
		return d, errDecision
	}
	a, ok := result.Answers[0].AsAny().(sdk.DecisionAnswerChoice)
	if !ok || a.Name != "review" || !a.JSON.Confidence.Valid() || len(a.Probabilities) != len(choices) {
		return d, errDecision
	}
	d.Choice, d.Confidence = a.Choice.AsString(), &a.Confidence
	d.Probabilities = make(map[string]float64)
	for _, v := range a.Probabilities {
		if !v.JSON.Probability.Valid() {
			return d, errDecision
		}
		d.Probabilities[v.Value.AsString()] = v.Probability
	}
	return d, nil
}

func systemOne(ctx context.Context, client *http.Client, p store.Provider, model, input, instructions string, choices []Choice) (Decision, error) {
	criteria := make(map[string]string, len(choices))
	for _, c := range choices {
		criteria[c.Value] = c.Description
	}
	payload, err := json.Marshal(map[string]any{"model": model, "state": input, "questions": map[string]any{"review": map[string]any{"type": "choice", "instructions": instructions, "criteria": criteria}}})
	if err != nil {
		return Decision{}, errDecision
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(p.BaseURL, "/")+"/systemone", bytes.NewReader(payload))
	if err != nil {
		return Decision{}, errDecision
	}
	req.Header.Set("Authorization", "Bearer "+p.APIKey)
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return Decision{}, errDecision
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Decision{}, errDecision
	}
	var out struct {
		Answers map[string]struct {
			Type          string              `json:"type"`
			Choice        string              `json:"choice"`
			Confidence    *float64            `json:"confidence"`
			Probabilities map[string]*float64 `json:"probabilities"`
		} `json:"answers"`
		Usage struct {
			In  *int64 `json:"input_tokens"`
			Out *int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	const limit = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(raw) > limit || jsonv2.Unmarshal(raw, &out) != nil {
		return Decision{}, errDecision
	}
	d := Decision{InputTokens: out.Usage.In, OutputTokens: out.Usage.Out}
	a := out.Answers["review"]
	if len(out.Answers) != 1 || a.Type != "choice" {
		return d, errDecision
	}
	d.Choice, d.Confidence = a.Choice, a.Confidence
	d.Probabilities = make(map[string]float64)
	for k, v := range a.Probabilities {
		if v == nil {
			return d, errDecision
		}
		d.Probabilities[k] = *v
	}
	return d, nil
}
