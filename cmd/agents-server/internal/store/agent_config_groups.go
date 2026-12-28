package store

import (
	"bytes"
	"database/sql/driver"
	"encoding/json"
	"fmt"
)

// The AgentConfig scalar settings are grouped into JSON category columns (no
// schema change per setting); each group is a nested object in the API.

// BehaviorGroup holds the run-behavior knobs. Booleans are stated POSITIVELY
// (decisions §5.43); a knob whose default is ON uses *bool, nil meaning the default.
type BehaviorGroup struct {
	// Purpose is empty for a runnable agent or "decision" for a native reviewer.
	Purpose            string `json:"purpose,omitempty"`
	MaxTurns           int    `json:"max_turns,omitempty"`
	HandoffDescription string `json:"handoff_description,omitempty"`
	// ToolChoiceReset resets a pinned tool_choice after a tool runs; nil/true = on.
	ToolChoiceReset *bool `json:"tool_choice_reset,omitempty"`
	// StopAtTools is a comma-separated list of tool names the run ends after;
	// empty lets the model decide.
	StopAtTools          string `json:"stop_at_tools,omitempty"`
	HandoffInputFilter   string `json:"handoff_input_filter,omitempty"`
	MaxToolConcurrency   int    `json:"max_tool_concurrency,omitempty"`
	ToolNotFoundBehavior string `json:"tool_not_found_behavior,omitempty"`
	// ToolLoop is what a stalled tool loop does: "" warns the model, then gives
	// it one closing turn without tools; "abort" ends the run; "off" runs on.
	ToolLoop string `json:"tool_loop,omitempty"`
	// ReasoningItemIDPolicy is "" / "preserve" (keep reasoning-item ids across
	// turns) or "omit".
	ReasoningItemIDPolicy string `json:"reasoning_item_id_policy,omitempty"`
	// WorkflowAuthoring gives the agent's chat runs get_workflow /
	// save_workflow; off by default.
	WorkflowAuthoring bool `json:"workflow_authoring,omitempty"`
	// Checklist gives the agent's chat runs the todo_write checklist tool; off
	// by default.
	Checklist bool `json:"checklist,omitempty"`
	// BackgroundCommands lets exec_command run a command in the background,
	// as a task of kind command, on the agent's chat runs; off by default.
	BackgroundCommands bool `json:"background_commands,omitempty"`
	// Subagents controls whether the model can start and manage tasks in chat. It defaults to false.
	Subagents bool `json:"subagents,omitempty"`
	// Vision admits image attachments on this agent's runs; off by default.
	Vision bool `json:"vision,omitempty"`
	// OverrideSystemPrompt sends this agent's instructions alone, empty
	// included; the global system prompt is not prepended.
	OverrideSystemPrompt bool `json:"override_system_prompt,omitempty"`
}

// ToolChoiceResetOn reports whether tool_choice resets after a tool runs;
// nil (unset) is on.
func (g BehaviorGroup) ToolChoiceResetOn() bool {
	return g.ToolChoiceReset == nil || *g.ToolChoiceReset
}

// ResilienceGroup holds model retry/fallback settings.
type ResilienceGroup struct {
	RetryEnabled bool   `json:"retry_enabled,omitempty"`
	RetryPolicy  string `json:"retry_policy,omitempty"`
	// FallbackModels is the chain tried in order when the agent's provider fails.
	FallbackModels FallbackModels `json:"fallback_models,omitempty"`
}

// FallbackModel selects a provider and an optional model override.
type FallbackModel struct {
	ProviderID string `json:"provider_id" binding:"required"`
	Model      string `json:"model,omitempty"`
}

// FallbackModels lists the providers to try in order after the primary fails.
type FallbackModels []FallbackModel

// UnmarshalJSON rejects extra fields, including credentials, on both API and database reads.
func (l *FallbackModels) UnmarshalJSON(b []byte) error {
	var entries []FallbackModel
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&entries); err != nil {
		return fmt.Errorf("fallback_models: %w", err)
	}
	for i, entry := range entries {
		if entry.ProviderID == "" {
			return fmt.Errorf("fallback_models[%d].provider_id is required", i)
		}
	}
	*l = entries
	return nil
}

// GuardrailGroup holds guardrail names and the output schema.
type GuardrailGroup struct {
	// Guardrails is a JSON array of guardrail names; each carries the stages it
	// inspects.
	Guardrails   []string `json:"guardrails,omitempty"`
	OutputSchema string   `json:"output_schema,omitempty"`
}

// SessionGroup holds session/prompt settings. There is no
// use_previous_response_id: the SDK refuses to combine it with a session.
type SessionGroup struct {
	// SessionTools enables reading visible history and starting local derived sessions.
	SessionTools bool `json:"session_tools,omitempty"`
	// HistoryLimit caps how many recent session items each turn loads (0 = all).
	HistoryLimit int `json:"history_limit,omitempty"`
}

// ApprovalGroup holds the HITL approval selection.
type ApprovalGroup struct {
	// CommandReview enables advice or constrained one-call approval for direct personal requests.
	CommandReview string `json:"command_review,omitempty"`
	// Mode is when the agent's tool calls pause for approval: never (only the
	// listed tools), on_change (every tool outside the trusted read-only set), always (every
	// tool). Empty reads as never.
	Mode string `json:"approval_mode,omitempty"`
	// ApproveTools names tools that pause for approval before each call in
	// every mode. Use always to cover every tool.
	ApproveTools StringList `json:"approve_tools,omitempty"`
}

// Approval modes.
const (
	ApprovalModeNever    = "never"
	ApprovalModeOnChange = "on_change"
	ApprovalModeAlways   = "always"
)

// Asks reports whether the mode itself raises approvals (on_change or always).
func (g ApprovalGroup) Asks() bool {
	return g.Mode == ApprovalModeOnChange || g.Mode == ApprovalModeAlways
}

// StringList is a list field: a JSON array on the API, JSON text in the
// column. nil stores as "" and reads back nil, so absent and [] stay distinct.
type StringList []string

// Value implements driver.Valuer.
func (l StringList) Value() (driver.Value, error) {
	if l == nil {
		return "", nil
	}
	return jsonColumnValue(l)
}

// Scan implements sql.Scanner.
func (l *StringList) Scan(src any) error {
	*l = nil
	return jsonColumnScan(l, src)
}

// CompactionGroup holds server-side session-compaction settings.
type CompactionGroup struct {
	Enabled bool `json:"compaction_enabled,omitempty"`
	// Threshold is in tokens.
	Threshold int    `json:"compaction_threshold_tokens,omitempty"`
	Window    int    `json:"compaction_window,omitempty"`
	Model     string `json:"compaction_model,omitempty"`
	Prompt    string `json:"compaction_prompt,omitempty"`
	// Mode is summary (the default), reset or hybrid.
	Mode string `json:"compaction_mode,omitempty"`
}

// The compaction modes.
const (
	CompactionModeSummary = "summary"
	CompactionModeReset   = "reset"
	CompactionModeHybrid  = "hybrid"
)

// ResetMode reports whether a pass folds by reset rather than summary.
func (g CompactionGroup) ResetMode() bool {
	return g.Mode == CompactionModeReset || g.Mode == CompactionModeHybrid
}

// MemoryGroup holds the model's memory surface.
type MemoryGroup struct {
	// Tools enables path-based memory tools and index-only injection on chat runs.
	Tools bool `json:"memory_tools,omitempty"`
	// AgentWrite lets the model propose agent memory as well; each such
	// write waits for the user's approval.
	AgentWrite bool `json:"memory_agent_write,omitempty"`
	// UserWrite lets the model propose the memory of the person it works
	// with; each such write waits for that person's approval.
	UserWrite bool `json:"memory_user_write,omitempty"`
	// HistoryTools gives history_search and history_read over the session,
	// folded history included.
	HistoryTools bool `json:"history_tools,omitempty"`
}

// jsonColumnValue / jsonColumnScan back the driver.Valuer / sql.Scanner pairs
// of the JSON text columns; an empty or NULL column leaves dst untouched.
func jsonColumnValue(v any) (driver.Value, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

func jsonColumnScan(dst, src any) error {
	if src == nil {
		return nil
	}
	var b []byte
	switch s := src.(type) {
	case []byte:
		b = s
	case string:
		b = []byte(s)
	default:
		return fmt.Errorf("json column: cannot scan %T into %T", src, dst)
	}
	if len(b) == 0 {
		return nil
	}
	return json.Unmarshal(b, dst)
}

// Value implements driver.Valuer.
func (g BehaviorGroup) Value() (driver.Value, error) { return jsonColumnValue(g) }

// Scan implements sql.Scanner.
func (g *BehaviorGroup) Scan(src any) error { return jsonColumnScan(g, src) }

// Value implements driver.Valuer.
func (g ResilienceGroup) Value() (driver.Value, error) { return jsonColumnValue(g) }

// Scan implements sql.Scanner.
func (g *ResilienceGroup) Scan(src any) error { return jsonColumnScan(g, src) }

// Value implements driver.Valuer.
func (g GuardrailGroup) Value() (driver.Value, error) { return jsonColumnValue(g) }

// Scan implements sql.Scanner.
func (g *GuardrailGroup) Scan(src any) error { return jsonColumnScan(g, src) }

// Value implements driver.Valuer.
func (g SessionGroup) Value() (driver.Value, error) { return jsonColumnValue(g) }

// Scan implements sql.Scanner.
func (g *SessionGroup) Scan(src any) error { return jsonColumnScan(g, src) }

// Value implements driver.Valuer.
func (g ApprovalGroup) Value() (driver.Value, error) { return jsonColumnValue(g) }

// Scan implements sql.Scanner.
func (g *ApprovalGroup) Scan(src any) error { return jsonColumnScan(g, src) }

// Value implements driver.Valuer.
func (g CompactionGroup) Value() (driver.Value, error) { return jsonColumnValue(g) }

// Value implements driver.Valuer.
func (g MemoryGroup) Value() (driver.Value, error) { return jsonColumnValue(g) }

// Scan implements sql.Scanner.
func (g *MemoryGroup) Scan(src any) error { return jsonColumnScan(g, src) }

// Scan implements sql.Scanner.
func (g *CompactionGroup) Scan(src any) error { return jsonColumnScan(g, src) }
