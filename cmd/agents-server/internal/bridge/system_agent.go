package bridge

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/openai/openai-go/v4/responses"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/providers"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

var (
	// ErrSystemDisabled reports an intentionally disabled system task.
	ErrSystemDisabled = errors.New("this system agent is disabled")
	// ErrSystemUnavailable hides model and provider errors from callers.
	ErrSystemUnavailable = errors.New("system agent unavailable")
	errBinding           = errors.New("choose a global agent and provider owned by active administrators")
)

func systemDefault(key string) string {
	d, _ := settings.Lookup(key)
	return d.Default
}

func (d *AgentDeps) systemBinding(ctx context.Context, key string) (string, error) {
	row, err := d.Settings.Get(ctx, key)
	if errors.Is(err, store.ErrNotFound) || (err == nil && row.Value == "") {
		return systemDefault(key), nil
	}
	if err != nil {
		return "", ErrSystemUnavailable
	}
	return row.Value, nil
}

func globalAdmin(ctx context.Context, st *store.Stores, scope, owner string) bool {
	if scope != store.ScopeGlobal {
		return false
	}
	u, err := st.Users.ByID(ctx, owner)
	return err == nil && u.Role == store.RoleAdmin && u.DisabledAt.IsZero()
}

// Resolve both records on every call. Neither a scope change nor an account
// suspension may turn a saved ID into a private routing destination.
func systemConfig(ctx context.Context, st *store.Stores, id string) (*store.AgentConfig, store.Provider, error) {
	ac, err := st.AgentConfigs.Get(ctx, id)
	if err != nil || ac.Model == "" || ac.ProviderID == "" || !globalAdmin(ctx, st, ac.Scope, ac.OwnerID) {
		return nil, store.Provider{}, errBinding
	}
	pv, err := st.Providers.Get(ctx, ac.ProviderID)
	if err != nil || !globalAdmin(ctx, st, pv.Scope, pv.OwnerID) {
		return nil, store.Provider{}, errBinding
	}
	return ac, *pv, nil
}

// ValidateSystemAgent rejects unavailable system role bindings at save time.
func ValidateSystemAgent(ctx context.Context, st *store.Stores, key, value string) error {
	if value == "" || value == "off" || (value == "current" && allowsCurrent(key)) {
		return nil
	}
	ac, pv, err := systemConfig(ctx, st, value)
	if err != nil {
		return err
	}
	return checkRole(ac, pv, key)
}

func checkRole(ac *store.AgentConfig, pv store.Provider, key string) error {
	if ac.IsDecision() {
		if key != settings.KeyCommandAgent && key != settings.KeyGuardrailAgent {
			return errors.New("a decision agent can only review guardrails or commands")
		}
		return providers.ValidateDecision(pv)
	}
	if ac.Behavior.Purpose != "" || pv.Type == providers.TypeSystemOne {
		return errBinding
	}
	return nil
}

func allowsCurrent(key string) bool {
	return key == settings.KeyTitleAgent || key == settings.KeySummaryAgent
}

type systemRequest struct {
	key, binding, current, owner string
	instructions, input          string
	schema                       agents.OutputSchema
	tokens                       int64
}

// A system task borrows a primary model only. It never builds a runnable
// agent, inherits conversation state or routes through a fallback provider.
func (d *AgentDeps) systemText(ctx context.Context, q systemRequest) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var err error
	if q.binding == "" {
		q.binding, err = d.systemBinding(ctx, q.key)
		if err != nil {
			return "", err
		}
	}
	if q.binding == "off" {
		return "", ErrSystemDisabled
	}
	var ac *store.AgentConfig
	var pv store.Provider
	if q.binding == "current" {
		if (!allowsCurrent(q.key) && q.key != skillDraftKey) || q.current == "" {
			return "", ErrSystemUnavailable
		}
		ac, err = d.AgentConfigs.Runnable(ctx, q.current)
		if err != nil || !store.Visible(ac.Scope, ac.OwnerID, q.owner, false) {
			return "", ErrSystemUnavailable
		}
		pv, err = AgentProvider(ctx, d, ac)
	} else {
		ac, pv, err = systemConfig(ctx, d.Stores, q.binding)
	}
	if err != nil || pv.ID == "" || ac.Model == "" || ac.Behavior.Purpose != "" {
		return "", ErrSystemUnavailable
	}
	return d.generateSystem(ctx, q, ac, pv, nil)
}

func (d *AgentDeps) generateSystem(ctx context.Context, q systemRequest, ac *store.AgentConfig, pv store.Provider, usage *responses.ResponseUsage) (string, error) {
	provider, _, err := buildProvider(ctx, d, ac, pv)
	if err != nil || provider == nil {
		return "", ErrSystemUnavailable
	}
	model, err := provider.Model(ac.Model)
	if err != nil || model == nil {
		return "", ErrSystemUnavailable
	}
	req := agents.ModelRequest{SystemInstructions: q.instructions, Input: agents.InputItemsFromText(q.input), OutputSchema: q.schema, Settings: &agents.ModelSettings{Store: new(false), MaxTokens: &q.tokens}}
	if pv.AuthMode == providers.AuthModeChatGPTLogin {
		req.Settings.MaxTokens = nil
	}
	answer, _, err := singleResponse(ctx, model, req, usage)
	if err != nil || answer == "" || len(answer) > 32768 || (q.key != "" && systemCredential.MatchString(answer)) {
		return "", ErrSystemUnavailable
	}
	return answer, nil
}

func singleResponse(ctx context.Context, model agents.Model, req agents.ModelRequest, usage *responses.ResponseUsage) (string, bool, error) {
	var answer string
	for event, err := range model.StreamResponse(ctx, req) {
		if err != nil || event == nil {
			return "", false, ErrSystemUnavailable
		}
		switch event.Type {
		case agents.EventResponseIncomplete, agents.EventResponseCompleted:
			resp := event.Response
			if usage != nil {
				*usage = resp.Usage
			}
			if event.Type == agents.EventResponseIncomplete {
				return "", resp.IncompleteDetails.Reason == "max_output_tokens", ErrSystemUnavailable
			}
			if answer != "" || (resp.Status != "" && resp.Status != "completed") {
				return "", false, ErrSystemUnavailable
			}
			answer = systemAnswer(resp.Output)
			if answer == "" {
				return "", false, ErrSystemUnavailable
			}
		}
	}
	if ctx.Err() != nil {
		return "", false, ErrSystemUnavailable
	}
	return answer, false, nil
}

// Taking the first text could accept a verdict followed by a refusal or another answer.
func systemAnswer(output []agents.OutputItem) string {
	var text string
	for _, item := range output {
		if item.Type == "reasoning" {
			continue
		}
		if item.Type != "message" || text != "" {
			return ""
		}
		msg := item.AsMessage()
		if (msg.Status != "" && msg.Status != "completed") || (msg.Phase != "" && msg.Phase != "final_answer") ||
			len(msg.Content) != 1 || msg.Content[0].Type != "output_text" {
			return ""
		}
		text = strings.TrimSpace(msg.Content[0].Text)
		if text == "" {
			return ""
		}
	}
	return text
}
