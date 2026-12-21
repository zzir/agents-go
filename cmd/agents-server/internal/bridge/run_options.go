package bridge

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/tracing"
)

// How a run is configured: the SDK RunOptions a build turns into, the session
// wrapped for compaction, and the small policies read off the config.

// compactionNotifier drives the chat UI's live indicator with run.compaction
// events; the trace span is the SDK runner's (CompactionArgs.StartSpan).
func compactionNotifier(send func(string, any), runID string) store.CompactionNotifier {
	return store.CompactionNotifier{
		OnStart: func() {
			send(protocol.EventRunCompaction, protocol.RunCompaction{RunID: runID, Phase: "started"})
		},
		OnDone: func(before, after int) {
			send(protocol.EventRunCompaction, protocol.RunCompaction{
				RunID:  runID,
				Phase:  "finished",
				Detail: fmt.Sprintf("compacted %d→%d items", before, after),
			})
		},
	}
}

// runOptionsFor assembles the RunOptions shared by fresh and resume paths;
// runContext is the Context value the exec_command gate reads a session id from.
func runOptionsFor(built *BuildResult, sess *session.Session, provider agents.ModelProvider, tracer *tracing.Tracer, runContext any, log *slog.Logger, budget agents.ContextBudget) agents.RunOptions {
	opts := agents.RunOptions{
		Context: runContext,
		Conversation: agents.ConversationOptions{
			Session: sess,
			// A non-positive HistoryLimit means "no limit" on both sides.
			HistoryLimit: built.Config.Session.HistoryLimit,
		},
		Exec: agents.ExecOptions{
			// Workbench agents have no turn cap unless configured. Passing
			// zero through to the SDK would select its ten-turn default.
			MaxTurns:              cmp.Or(built.Config.Behavior.MaxTurns, agents.MaxTurnsUnlimited),
			MaxToolConcurrency:    built.Config.Behavior.MaxToolConcurrency,
			ErrorHandlers:         built.ErrorHandlers,
			ReasoningItemIDPolicy: reasoningItemIDPolicy(built.Config.Behavior.ReasoningItemIDPolicy),
			ToolNotFoundBehavior:  toolNotFoundBehavior(built.Config.Behavior.ToolNotFoundBehavior),
			ToolLoop:              toolLoopPolicy(built.Config.Behavior.ToolLoop),
			ShouldStopAfterTurn:   stopAtTools(settings.SplitList(built.Config.Behavior.StopAtTools)),
			// Overflow → forced compaction → retry, on a compaction-aware
			// session (spec §2.5g).
			Overflow: agents.OverflowPolicy{MaxRetries: 2},
		},
		Guardrails: built.RunGuardrails,
		Model:      agents.ModelOptions{Provider: provider},
		Observe:    agents.ObserveOptions{Tracer: tracer, IncludeSensitiveData: &built.TraceIncludeSensitive},
		// The run loop's own records join the server's stream (mostly Debug).
		Log: agents.LogConfig{Logger: log, SensitiveData: built.LogSensitive},
	}
	if built.Config.Behavior.HandoffInputFilter == "nest_history" {
		opts.Exec.HandoffInputFilter = agents.NestHandoffHistory
	}
	if budget.Window > 0 {
		// The notice rides on the input, never the instructions (spec §2.5i);
		// an agent with an anthropic backend gets none (invariant 83).
		notice := budget.InputFilter()
		opts.Model.InputFilter = func(ctx context.Context, rc *agents.RunContext, agent *agents.Agent, data agents.ModelInputData) (agents.ModelInputData, error) {
			if agent != nil && built.PrefixBoundAgents[agent.Name] {
				return data, nil
			}
			return notice(ctx, rc, agent, data)
		}
	}
	return opts
}

// contextBudget is what the model is told about its window: the config's
// declared size and the last measured call (invariant 28). No window, nothing.
func contextBudget(ctx context.Context, built *BuildResult, sa *store.EntryStore) agents.ContextBudget {
	if built.Config.ContextWindow <= 0 {
		return agents.ContextBudget{}
	}
	b := agents.ContextBudget{Window: built.Config.ContextWindow, WindowFor: func(a *agents.Agent) int {
		if a == nil {
			return 0
		}
		return built.ContextWindows[a.Name]
	}}
	rep, err := sa.ContextReport(ctx)
	if err != nil {
		logging.Ctx(ctx).Warn("context budget: reading the last measured call; the first call carries no figure", "error", err)
		return b
	}
	b.Occupied = rep.InputTokens + rep.OutputTokens
	return b
}

// toolNotFoundBehavior: unset means RETURN TO MODEL, not the SDK's stricter
// default; "error" aborts.
func toolNotFoundBehavior(s string) agents.ToolNotFoundBehavior {
	if s == "" {
		return agents.ToolNotFoundReturnToModel
	}
	return agents.ParseToolNotFoundBehavior(s)
}

// reasoningItemIDPolicy: "omit" drops reasoning-item ids across turns; unset
// preserves them.
func reasoningItemIDPolicy(s string) agents.ReasoningItemIDPolicy {
	if s == "omit" {
		return agents.ReasoningItemIDOmit
	}
	return agents.ReasoningItemIDPreserve
}

// toolLoopPolicy maps the agent's tool_loop setting; unset is the SDK default.
func toolLoopPolicy(s string) agents.ToolLoopPolicy {
	switch s {
	case "abort":
		return agents.ToolLoopPolicy{Abort: true}
	case "off":
		return agents.ToolLoopPolicy{MaxRepeatedCalls: -1, MaxConsecutiveFailedTurns: -1}
	}
	return agents.ToolLoopPolicy{}
}

// wrapCompaction wraps sa with the compaction adapter when the config enables
// it; an empty summary model falls back to the agent's own.
func wrapCompaction(sa *store.EntryStore, built *BuildResult, provider agents.ModelProvider, send func(string, any), runID string, memories *store.MemoryStore, background bool) *session.Session {
	if !built.Config.Compaction.Enabled || provider == nil {
		return session.NewSession(sa)
	}
	summaryModel, err := summaryModelFor(provider, built.Config.Compaction, built.Agent.Model)
	if err != nil || summaryModel == nil {
		return session.NewSession(sa)
	}
	ca := store.NewCompactionAdapter(sa, summaryModel,
		built.Config.Compaction.Threshold, built.Config.Compaction.Window, built.Config.Compaction.Prompt,
		compactionNotifier(send, runID),
	)
	ca.Mode, ca.Memories = compactionModeFor(built, background), memories
	return session.NewSession(ca)
}

// compactionModeFor is the mode a run compacts in: the agent's, except that a
// background run summarizes (it has no memory tools — invariant 34).
func compactionModeFor(built *BuildResult, background bool) string {
	if background {
		return store.CompactionModeSummary
	}
	return built.Config.Compaction.Mode
}

// summaryModelFor resolves the compaction summary model — compaction_model,
// else the agent's own; shared by the run path and CompactSession.
func summaryModelFor(provider agents.ModelProvider, compaction store.CompactionGroup, agentModel string) (agents.Model, error) {
	return provider.Model(cmp.Or(compaction.Model, agentModel))
}

// stopAtTools builds the turn hook for stop_at_tools; nil for an empty list.
func stopAtTools(names []string) func(context.Context, *agents.TurnResult) (bool, error) {
	if len(names) == 0 {
		return nil
	}
	want := make(map[string]bool, len(names))
	for _, n := range names {
		want[n] = true
	}
	return func(_ context.Context, tr *agents.TurnResult) (bool, error) {
		for _, called := range tr.ToolCallNames() {
			if want[called] {
				return true, nil
			}
		}
		return false, nil
	}
}
