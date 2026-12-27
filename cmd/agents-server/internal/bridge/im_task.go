package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/tasks"
	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// imParent checks the authority of a spawn, retry, step or wakeup against
// the original request. The active turn of the session may now be unrelated.
func (r *Runner) imParent(ctx context.Context, sess *store.Session, runID string) (*imExecution, error) {
	if runID == "" || !sess.IsIM() || sess.IMKind == "task" {
		return nil, store.ErrIMAccess
	}
	im, err := r.imAccess(ctx, sess)
	if err != nil {
		return nil, err
	}
	row, err := r.Deps.IM.GetRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	if row.Withheld || row.SessionID != sess.ID || row.SessionGen != sess.Gen || row.PlaceID != im.place.ID || row.AccountID != im.account.ID ||
		row.Version != im.account.Version || row.AgentConfigID != im.account.AgentConfigID || row.Source == "wake" ||
		(row.Status != "running" && row.Status != "paused" && row.Status != "completed") {
		return nil, store.ErrIMAccess
	}
	ac, err := r.Deps.AgentConfigs.Runnable(ctx, row.AgentConfigID)
	if err != nil {
		return nil, err
	}
	if ac.UpdatedAt.After(row.CreatedAt) {
		return nil, store.ErrIMAccess
	}
	if row.Destination != "local" {
		if r.IMCheck == nil || row.ChannelID != im.place.ChannelID || (row.Destination == "thread" && row.ThreadTS != im.thread.ThreadTS) {
			return nil, store.ErrIMAccess
		}
		if err := r.IMCheck(ctx, row); err != nil {
			return nil, err
		}
	}
	im.run = row
	return im, nil
}

func (r *Runner) taskAgent(ctx context.Context, im *imExecution, id string) (*store.AgentConfig, error) {
	if !slices.Contains(im.account.TaskAgents, id) {
		return nil, store.ErrIMAccess
	}
	ac, err := r.Deps.AgentConfigs.Runnable(ctx, id)
	if err != nil {
		return nil, err
	}
	if ac.UpdatedAt.After(im.run.CreatedAt) || !store.Visible(ac.Scope, ac.OwnerID, im.account.OwnerID, false) ||
		!ac.Memory.Tools && (!ac.Compaction.Enabled || !ac.Compaction.ResetMode()) {
		return nil, store.ErrIMAccess
	}
	return ac, nil
}

func (r *Runner) taskWorkflow(ctx context.Context, im *imExecution, id string) (*store.Workflow, error) {
	if !slices.Contains(im.account.TaskWorkflows, id) {
		return nil, store.ErrIMAccess
	}
	wf, err := r.Deps.Workflows.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if wf.UpdatedAt.After(im.run.CreatedAt) || !store.Visible(wf.Scope, wf.OwnerID, im.account.OwnerID, false) || len(wf.Steps) == 0 {
		return nil, store.ErrIMAccess
	}
	for _, step := range wf.Steps {
		if _, err := r.taskAgent(ctx, im, step.AgentConfigID); err != nil {
			return nil, err
		}
	}
	return wf, nil
}

// The SDK creates hidden sessions through SessionRepoAdapter and stores the
// parent run id in the task itself. A missing task is never a chat fallback.
func (r *Runner) imTaskExecution(ctx context.Context, child *store.Session, runID, agentID, workspaceID string) (*imExecution, error) {
	t, err := r.Deps.Tasks.ByChildSession(ctx, child.ID)
	if err != nil {
		return nil, err
	}
	if !child.IsIM() || child.IMKind != "task" || !child.Hidden || t.ChildSessionGen != child.Gen || t.IMParentRunID == "" || t.IMParentRunID != t.ParentRunID ||
		t.RunID != runID || t.ParentWorkspaceID != workspaceID || child.WorkspaceID != workspaceID {
		return nil, store.ErrIMAccess
	}
	parent, err := r.Deps.Sessions.Get(ctx, t.ParentSessionID)
	if err != nil {
		return nil, err
	}
	if parent.Gen != t.ParentSessionGen || child.OwnerID != parent.OwnerID || child.IMAccountID != parent.IMAccountID ||
		child.IMPlaceID != parent.IMPlaceID || parent.WorkspaceID != workspaceID {
		return nil, store.ErrIMAccess
	}
	im, err := r.imParent(ctx, parent, t.IMParentRunID)
	if err != nil {
		return nil, err
	}
	target := t.AgentConfigID
	switch t.Kind {
	case store.TaskKindWorkflow:
		st, err := store.DecodeWorkflowState(t.State)
		if err != nil || st.Current() == nil {
			return nil, store.ErrIMAccess
		}
		if _, err := r.taskWorkflow(ctx, im, st.WorkflowID); err != nil {
			return nil, err
		}
		target = st.Current().AgentConfigID
	case store.TaskKindCommand:
		if !im.account.TaskCommands || target != im.account.AgentConfigID || workspaceID == "" {
			return nil, store.ErrIMAccess
		}
	case "":
	default:
		return nil, store.ErrIMAccess
	}
	if target != agentID {
		return nil, store.ErrIMAccess
	}
	if t.Kind != store.TaskKindCommand {
		if _, err := r.taskAgent(ctx, im, target); err != nil {
			return nil, err
		}
	}
	row := *im.run
	row.ID, row.ParentID, row.AgentConfigID = runID, t.ParentRunID, target
	row.Source, row.Destination = "task", "local"
	row.SessionID, row.SessionGen = child.ID, child.Gen
	row.InputID, row.InboundID = "", ""
	row.Status = "running"
	if t.Status == protocol.TaskInputRequired {
		row.Status = "paused"
	}
	im.run = &row
	return im, nil
}

// Refuse a revoked target before a retry can claim another attempt.
func (r *Runner) checkIMRetry(ctx context.Context, t *store.Task) error {
	if t.IMParentRunID == "" {
		return nil
	}
	child, err := r.Deps.Sessions.Get(ctx, t.ChildSessionID)
	if err != nil {
		return err
	}
	agent := t.AgentConfigID
	if t.Kind == store.TaskKindWorkflow {
		st, err := store.DecodeWorkflowState(t.State)
		if err != nil || st.Current() == nil {
			return store.ErrIMAccess
		}
		agent = st.Current().AgentConfigID
	}
	_, err = r.imTaskExecution(ctx, child, t.RunID, agent, t.ParentWorkspaceID)
	return err
}

// A command launch is distinct from a blank spawn_task target (the current
// agent). Only the server's exec_command handler marks this path.
type imCommandKey struct{}

func (r *Runner) resolveIMTask(ctx context.Context, parent *store.Session, id string) (tasks.Spec, error) {
	runID := tasks.ParentRunID(ctx)
	if active, ok := r.hub.ActiveRunForSession(parent.ID); !ok || active != runID {
		return tasks.Spec{}, ErrIMBinding
	}
	im, err := r.imParent(ctx, parent, runID)
	if err != nil {
		return tasks.Spec{}, err
	}
	if im.run.Status != "running" {
		return tasks.Spec{}, store.ErrIMAccess
	}
	var cfg *store.AgentConfig
	if ctx.Value(imCommandKey{}) != nil {
		if !im.account.TaskCommands || parent.WorkspaceID == "" {
			return tasks.Spec{}, store.ErrIMAccess
		}
		cfg, err = r.Deps.AgentConfigs.Runnable(ctx, im.account.AgentConfigID)
		if err == nil && !cfg.Behavior.BackgroundCommands {
			return tasks.Spec{}, store.ErrIMAccess
		}
	} else {
		cfg, err = r.taskAgent(ctx, im, id)
	}
	if err != nil {
		return tasks.Spec{}, err
	}
	return tasks.Spec{DisplayName: cfg.Name, Inherit: store.EncodeInherit(store.Inherit{
		AgentConfigID: im.run.AgentConfigID, WorkspaceID: parent.WorkspaceID, TaskAgentID: cfg.ID, IMParentRunID: runID,
	})}, nil
}

// imSpawnTool describes only approved names and resolves them to the same
// immutable ids on invocation. Workflows are checked again at each step.
func (r *Runner) imSpawnTool(ctx context.Context, im *imExecution) *agents.Tool {
	var b strings.Builder
	b.WriteString("Delegate a background task by agent_name or workflow. Finish your turn after starting it. The result returns to this conversation. Available agents:")
	targets := map[string]string{}
	for _, id := range im.account.TaskAgents {
		if ac, err := r.taskAgent(ctx, im, id); err == nil {
			fmt.Fprintf(&b, "\n- %s", ac.Name)
			targets[strings.ToLower(strings.TrimSpace(ac.Name))] = id
		}
	}
	workflows := map[string]string{}
	for _, id := range im.account.TaskWorkflows {
		if wf, err := r.taskWorkflow(ctx, im, id); err == nil {
			fmt.Fprintf(&b, "\n- workflow %s: %s", wf.Name, wf.Description)
			workflows[strings.ToLower(strings.TrimSpace(wf.Name))] = id
		}
	}
	return agents.NewTool(SpawnToolName, b.String(), func(ctx context.Context, tc *agents.ToolContext, args spawnArgs) (agents.ToolResult, error) {
		parent, _ := tc.Context.(string)
		if parent != im.run.SessionID || tasks.ParentRunID(ctx) != im.run.ID {
			return agents.ToolResult{}, ErrIMBinding
		}
		var info *tasks.Info
		var err error
		if name := strings.ToLower(strings.TrimSpace(args.Workflow)); name != "" {
			id := workflows[name]
			if id == "" {
				return agents.ToolResult{}, store.ErrIMAccess
			}
			info, err = r.StartWorkflow(ctx, id, parent, args.Input, tc.ToolCallID, store.WorkflowOrigin{})
		} else {
			target := im.account.AgentConfigID
			if name := strings.ToLower(strings.TrimSpace(args.AgentName)); name != "" {
				target = targets[name]
			}
			if !slices.Contains(im.account.TaskAgents, target) {
				return agents.ToolResult{}, store.ErrIMAccess
			}
			info, err = r.tasks.Spawn(ctx, tasks.SpawnRequest{ParentSessionID: parent, ParentRunID: im.run.ID, AgentName: target, Input: args.Input, Label: args.Label, ToolCallID: tc.ToolCallID})
		}
		if err != nil {
			return agents.ToolResult{}, err
		}
		r.tasks.ModelHasResult(ctx, info)
		return tasks.ToolResult(info, r.tasks.Progress(info)), nil
	})
}

// A task id, even from the same thread, cannot transfer another request's
// result or approve a retry on behalf of a different initiator.
func (r *Runner) imTaskTools(im *imExecution) []*agents.Tool {
	tools := r.tasks.TaskTools()
	for _, tool := range tools {
		invoke := tool.OnInvoke
		tool.OnInvoke = func(ctx context.Context, tc *agents.ToolContext, raw string) (agents.ToolResult, error) {
			var args struct {
				ID string `json:"task_id"`
			}
			if json.Unmarshal([]byte(raw), &args) != nil || !store.IsID(args.ID) {
				return agents.ToolResult{}, errors.New("specify a task_id from this request")
			}
			t, err := r.Deps.Tasks.Get(ctx, args.ID)
			parentID := im.run.ID
			if im.run.Source == "wake" {
				parentID = im.run.ParentID
			}
			if err != nil || t.ParentSessionID != im.run.SessionID || t.IMParentRunID != parentID {
				return agents.ToolResult{}, store.ErrIMAccess
			}
			if tool.Name == "task_retry" {
				if err := r.checkIMRetry(ctx, t); err != nil {
					return agents.ToolResult{}, err
				}
			}
			return invoke(ctx, tc, raw)
		}
	}
	return tools
}

// A stopped request cannot keep a command or an approval alive. Other
// requests in the same thread retain their own work.
func (r *Runner) stopIMChildren(ctx context.Context, res *RunOutcome) {
	if r.Deps.IM == nil || !store.IsID(res.RunID) {
		return
	}
	root, err := r.Deps.IM.GetRun(ctx, res.RunID)
	if err != nil || root.SessionID != res.SessionID {
		return
	}
	rows, err := r.Deps.Tasks.ListNonTerminalByParent(ctx, root.SessionID)
	if err != nil {
		logging.Ctx(ctx).Warn("listing IM children", "run_id", root.ID, "error", err)
		return
	}
	for _, t := range rows {
		if t.IMParentRunID == root.ID {
			r.stopIMTask(ctx, t.ID)
		}
	}
}

func (r *Runner) stopIMTask(ctx context.Context, id string) {
	if _, err := r.StopTask(id, false); err != nil {
		if _, final := errors.AsType[*TaskFinalError](err); !final {
			logging.Ctx(ctx).Warn("stopping IM task", "task_id", id, "error", err)
		}
	}
}

// CancelIMTasks retires obsolete work for one account or a site-wide pause.
func (r *Runner) CancelIMTasks(ctx context.Context, accountID string) {
	rows, err := r.Deps.IM.ObsoleteTasks(ctx, accountID)
	if err != nil {
		logging.Ctx(ctx).Warn("listing obsolete IM tasks", "account_id", accountID, "error", err)
		return
	}
	for _, t := range rows {
		r.stopIMTask(ctx, t.ID)
	}
	if accountID != "" {
		r.DrainIMWakeups(ctx, accountID)
	}
}
