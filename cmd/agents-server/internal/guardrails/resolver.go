// Package guardrails resolves the guardrail names an agent config lists into
// SDK guardrails: stored definitions and reserved built-ins.
package guardrails

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// Resolver builds SDK guardrails from the catalog.
type Resolver struct {
	store *store.GuardrailStore
}

// NewResolver returns a resolver backed by the given store.
func NewResolver(s *store.GuardrailStore) *Resolver {
	return &Resolver{store: s}
}

// Review checks one untrusted payload with a site-selected model.
type Review func(context.Context, string, agents.GuardrailPayload) (agents.GuardrailDecision, error)

// Build resolves one ordered list of names against the catalog.
func (r *Resolver) Build(ctx context.Context, names []string, review Review) ([]agents.Guardrail, error) {
	if len(names) == 0 {
		return nil, nil
	}
	stored, err := r.store.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("loading guardrails: %w", err)
	}
	defs := make(map[string]store.Guardrail)
	for _, g := range builtins {
		defs[g.Name] = g
	}
	for _, g := range stored {
		defs[g.Name] = g
	}
	var out []agents.Guardrail
	for _, name := range names {
		def, ok := defs[name]
		if !ok {
			return nil, fmt.Errorf("guardrail %q not found", name)
		}
		if def.ID != "" {
			if err := ValidateDef(&def); err != nil {
				return nil, fmt.Errorf("guardrail %q: %w", name, err)
			}
		}
		g := buildFromDef(&def, review)
		if g == nil {
			return nil, fmt.Errorf("invalid guardrail %q", name)
		}
		out = append(out, *g)
	}
	return out, nil
}

// ValidateDef rejects at save time a definition that would no-op or fail at
// use: an empty or invalid regex, an unknown mode, no stages.
func ValidateDef(g *store.Guardrail) error {
	for _, b := range builtins {
		if g.Name == b.Name {
			return fmt.Errorf("name %q is reserved", g.Name)
		}
	}
	if len(g.Stages) == 0 {
		return fmt.Errorf("at least one stage is required")
	}
	for _, st := range g.Stages {
		if !validStage(st) {
			return fmt.Errorf("unknown stage %q (want input, output, tool_input or tool_output)", st)
		}
	}
	var cfg store.GuardrailConfig
	if len(g.Config) > 0 {
		if err := json.Unmarshal(g.Config, &cfg); err != nil {
			return fmt.Errorf("config is not valid JSON: %w", err)
		}
	}
	switch g.Mode {
	case "model":
		if strings.TrimSpace(cfg.Policy) == "" || len(cfg.Policy) > 4096 {
			return fmt.Errorf("model policy requires 1 to 4096 bytes")
		}
		if cfg.InputScope != "" && cfg.InputScope != "new" && cfg.InputScope != "context" {
			return fmt.Errorf("unknown model input scope")
		}
	case "regex":
		if cfg.Pattern == "" {
			return fmt.Errorf("regex guardrail requires a non-empty config.pattern")
		}
		if _, err := regexp.Compile(cfg.Pattern); err != nil {
			return fmt.Errorf("invalid regex pattern: %w", err)
		}
	case "max_length":
		if cfg.MaxLength < 0 {
			return fmt.Errorf("max_length must not be negative")
		}
	default:
		return fmt.Errorf("mode must be regex, max_length or model, got %q", g.Mode)
	}
	return nil
}

func validStage(s string) bool {
	switch agents.GuardrailStage(s) {
	case agents.StageInput, agents.StageOutput, agents.StageToolInput, agents.StageToolOutput:
		return true
	}
	return false
}

// ValidateNames reports the first guardrail name that is malformed or
// unresolvable, for save-time rejection.
func (r *Resolver) ValidateNames(ctx context.Context, names []string) error {
	_, err := r.Build(ctx, names, nil)
	return err
}

// List returns the combined catalog of stored and built-in guardrails.
func (r *Resolver) List(ctx context.Context) ([]Def, error) {
	var all []Def
	stored, err := r.store.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, g := range stored {
		all = append(all, Def{
			ID:          g.ID,
			Name:        g.Name,
			Description: g.Description,
			Stages:      g.Stages,
			Mode:        g.Mode,
			Revision:    g.Revision,
			Config:      g.Config,
		})
	}
	for _, g := range builtins {
		all = append(all, Def{Name: g.Name, Description: g.Description, Stages: g.Stages, Mode: g.Mode})
	}
	return all, nil
}

// inspected returns the text a guardrail examines at the stage it was invoked
// at (one definition covers several stages).
func inspected(p agents.GuardrailPayload) string {
	switch p.Stage {
	case agents.StageInput:
		raw, _ := json.Marshal(p.Input)
		return string(raw)
	case agents.StageToolInput:
		return p.Arguments
	default: // StageOutput, StageToolOutput
		return fmt.Sprintf("%v", p.Output)
	}
}

// stagesOf converts stored stage names to the SDK's, dropping any this build
// does not know (a newer server wrote it; the definition was validated on save).
func stagesOf(names []string) []agents.GuardrailStage {
	out := make([]agents.GuardrailStage, 0, len(names))
	for _, n := range names {
		if validStage(n) {
			out = append(out, agents.GuardrailStage(n))
		}
	}
	return out
}

func buildFromDef(g *store.Guardrail, review Review) *agents.Guardrail {
	var cfg store.GuardrailConfig
	_ = json.Unmarshal(g.Config, &cfg)

	stages := stagesOf(g.Stages)
	if len(stages) == 0 {
		return nil
	}

	switch g.Mode {
	case "model":
		return &agents.Guardrail{Stages: stages, Name: g.Name, Blocking: true, Run: func(ctx context.Context, _ *agents.RunContext, p agents.GuardrailPayload) (agents.GuardrailDecision, error) {
			if review == nil {
				return agents.GuardrailDecision{}, fmt.Errorf("model reviewer unavailable")
			}
			if p.Stage == agents.StageInput && cfg.InputScope != "context" {
				p.Input = p.NewInput
			}
			return review(ctx, cfg.Policy, p)
		}}
	case "regex":
		if cfg.Pattern == "" {
			return nil
		}
		re, err := regexp.Compile(cfg.Pattern)
		if err != nil {
			return nil
		}
		return &agents.Guardrail{
			Stages:   stages,
			Name:     g.Name,
			Blocking: true,
			Run: func(_ context.Context, _ *agents.RunContext, p agents.GuardrailPayload) (agents.GuardrailDecision, error) {
				if re.MatchString(inspected(p)) {
					return agents.Trip(fmt.Sprintf("%s: blocked by pattern", g.Name)), nil
				}
				return agents.Allow(nil), nil
			},
		}
	case "max_length":
		limit := cfg.MaxLength
		if limit <= 0 {
			limit = 50000
		}
		return &agents.Guardrail{
			Stages:   stages,
			Name:     g.Name,
			Blocking: true,
			Run: func(_ context.Context, _ *agents.RunContext, p agents.GuardrailPayload) (agents.GuardrailDecision, error) {
				if n := len(inspected(p)); n > limit {
					return agents.Trip(fmt.Sprintf("%s: %d bytes exceeds the %d limit at stage %s", g.Name, n, limit, p.Stage)), nil
				}
				return agents.Allow(nil), nil
			},
		}
	default:
		return nil
	}
}

// Def describes an available guardrail for listing via the API: a stored one
// carries every editable field (invariant 2); a built-in omits Config.
type Def struct {
	Revision    string          `json:"revision,omitempty"`
	ID          string          `json:"id,omitempty"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Stages      []string        `json:"stages"`
	Mode        string          `json:"mode,omitempty"`
	Config      json.RawMessage `json:"config,omitempty" swaggertype:"object"`
}

// builtins are the definitions a name resolves to when no stored row has it.
var builtins = []store.Guardrail{
	{
		Name: store.BuiltinContentFilter, Description: "Block prompt-injection phrasing in input and tool arguments",
		Stages: []string{"input", "tool_input"}, Mode: "regex",
		Config: json.RawMessage(`{"pattern":"(?i)(ignore previous instructions|system prompt|jailbreak)"}`),
	},
	{Name: store.BuiltinMaxInput, Description: "Reject input exceeding UTF-8 byte limit (default 50000)", Stages: []string{"input"}, Mode: "max_length"},
	{Name: store.BuiltinMaxOutput, Description: "Trip if output exceeds UTF-8 byte limit (default 50000)", Stages: []string{"output"}, Mode: "max_length"},
}
