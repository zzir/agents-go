package bridge

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/zzir/agents-go/cmd/agents-server/internal/management"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/sandboxes"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

var commandSchema = verdictSchema("command_review", "allow", "ask", "block")

func (b *BuildResult) onceOnly(item *agents.ToolApprovalItem) bool {
	if management.Writer(item.ToolName) {
		return true
	}
	if item.ToolName != execCommandToolName {
		return false
	}
	policy := b.commandPolicies[item.Agent]
	return policy.Mode != store.ApprovalModeOnChange || slices.Contains(policy.ApproveTools, execCommandToolName) || sandboxes.CommandHash(item.Arguments) == ""
}

// Review an actual pause, after the pre-approval guardrails. The model has
// no access to the run state and cannot widen a host decision.
func (r *Runner) reviewCommand(ctx context.Context, b *BuildResult, res *agents.RunResult, ctrl *agents.RunControl, input, sid, runID, owner string) bool {
	mode := b.Config.Approval.CommandReview
	if b.management != nil || (mode != "assist" && mode != "auto") || res == nil || res.State == nil || len(res.Interruptions) != 1 || input == "" {
		return false
	}
	item := res.Interruptions[0]
	if item.ToolName != execCommandToolName || item.Agent != b.Agent || res.State.CurrentAgent != b.Agent {
		return false
	}
	b.commandReview = "unavailable"
	if len(item.Arguments)+len(input) > 16384 || !json.Valid([]byte(item.Arguments)) {
		return false
	}
	result, err := r.Deps.decide(ctx, "", commandQuestion(input, item.Arguments))
	if !r.hub.finishCommandReview(runID, ctrl, res.State) || err != nil {
		return false
	}
	b.commandReview = result.Choice
	// Native decisions are advisory even when the caller opts into limited auto.
	if mode != "auto" || result.Native || result.Choice != "allow" || b.onceOnly(item) {
		return false
	}
	if !singleCommand(res.State) || !sandboxes.AutomaticRead(item.Arguments) || !r.sameLocalSandbox(ctx, b, sid, owner) || ctx.Err() != nil {
		return false
	}
	res.State.Approve(item, false)
	b.commandReview = ""
	r.auditAs(ctx, owner, "command.auto_approve", runID, "single foreground command")
	return true
}

func singleCommand(state *agents.RunState) bool {
	if state.InterruptedResponse == nil {
		return false
	}
	n := 0
	for _, out := range state.InterruptedResponse.Output {
		switch out.Type {
		case "reasoning":
		case "function_call":
			if out.AsFunctionCall().Name != execCommandToolName {
				return false
			}
			n++
		default:
			return false
		}
	}
	return n == 1
}

func (r *Runner) sameLocalSandbox(ctx context.Context, b *BuildResult, sid, owner string) bool {
	scope, ok := b.commandScopes[b.Config.ID]
	if !ok {
		return false
	}
	s, err := r.personalSession(ctx, sid, owner)
	if err != nil || s.WorkspaceID != scope.WorkspaceID {
		return false
	}
	ws, err := r.Deps.Workspaces.Get(ctx, scope.WorkspaceID)
	if err != nil || ws.OwnerID != owner || ws.Env != "" {
		return false
	}
	spec, err := workspaceSpec(ctx, r.Deps, ws)
	if err != nil || spec.Sandbox.Type != "docker" {
		return false
	}
	spec.AgentID = b.Config.ID
	var cfg store.DockerConfig
	return spec.CommandScope() == scope && json.Unmarshal(spec.Sandbox.Config, &cfg) == nil && cfg.Host == "" && (cfg.Network == "" || cfg.Network == "none")
}

// Close the personal input queue under the same lock as Inject. A reviewer
// saw only the original request, so later directions require a human.
func (h *RunHub) finishCommandReview(runID string, ctrl *agents.RunControl, state *agents.RunState) bool {
	rec := h.record(runID)
	if rec == nil {
		return false
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if rec.ctrl != ctrl {
		return false
	}
	rec.ctrl = nil
	if !state.PendingInput.Empty() {
		return false
	}
	state.PendingInput = ctrl.Pending()
	return state.PendingInput.Empty() && rec.injected == 0 && !rec.info.GracefulStop
}
