package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

type sessionQuery struct {
	Query string `json:"query,omitempty" jsonschema:"Filter by title or first user message"`
}
type startSession struct {
	Name string `json:"name"`
	Text string `json:"text"`
}
type sendSession struct {
	SessionID string `json:"session_id"`
	Text      string `json:"text"`
}
type stopSession struct {
	SessionID string `json:"session_id"`
}

var errSessionTarget = errors.New("session unavailable or outside this tool's scope")

func (r *Runner) toolSession(ctx context.Context, tc *agents.ToolContext, agent string, im *imExecution) (*store.Session, error) {
	sid, _ := tc.Context.(string)
	src, err := r.Deps.Sessions.Get(ctx, sid)
	if err == nil && src.AgentConfigID == "" && !src.IsIM() {
		// Ordinary sessions persist their first binding only after the turn finishes.
		runID, _ := r.hub.ActiveRunForSession(sid)
		if info, ok := r.hub.Info(runID); ok && info.OwnerID == src.OwnerID && info.SessionID == sid {
			src.AgentConfigID = info.AgentConfigID
		}
	}
	if err != nil || !src.CanReadSession(src) || store.Protected(ctx, r.db, sid) || src.AgentConfigID != agent || src.IsIM() != (im != nil) {
		return nil, errSessionTarget
	}
	cfg, err := r.Deps.AgentConfigs.Runnable(ctx, agent)
	if err != nil || !cfg.Session.SessionTools || !store.Visible(cfg.Scope, cfg.OwnerID, src.OwnerID, false) {
		return nil, errSessionTarget
	}
	if im != nil {
		if src.IMAccountID != im.run.AccountID || src.IMPlaceID != im.run.PlaceID || src.ID != im.run.SessionID || src.Gen != im.run.SessionGen {
			return nil, errSessionTarget
		}
		if _, err := r.Deps.IM.CheckAccount(ctx, im.account.ID, im.run.Version); err != nil {
			return nil, errSessionTarget
		}
	}
	return src, nil
}

func (r *Runner) sessionTools(agent string, im *imExecution) []*agents.Tool {
	list := agents.NewTool("session_list", "List up to 30 visible sessions. Use history_search or history_read with scope session:<session_id> to inspect a result.", func(ctx context.Context, tc *agents.ToolContext, in sessionQuery) (agents.ToolResult, error) {
		src, err := r.toolSession(ctx, tc, agent, im)
		if err != nil {
			return agents.ToolResult{}, err
		}
		rows, err := r.Deps.Sessions.ListPage(ctx, src.OwnerID, store.SessionPage{Within: src, Query: strings.TrimSpace(in.Query), Limit: 30})
		if err != nil {
			return agents.ToolResult{}, err
		}
		rows = rows[:min(30, len(rows))]
		ids := make([]string, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		states, err := r.SessionStatuses(ctx, src.OwnerID, ids)
		if err != nil {
			return agents.ToolResult{}, err
		}
		out := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			out = append(out, map[string]any{"session_id": row.ID, "name": row.Name, "agent_id": row.AgentConfigID, "status": states.Of(row.ID).Status, "updated_at": row.UpdatedAt, "can_direct": src.CanDirect(&row)})
		}
		b, err := json.Marshal(out)
		return agents.TextResult(string(b)), err
	})
	list.ReadOnly = true

	issue := func(ctx context.Context, tc *agents.ToolContext, id, name, text string) (agents.ToolResult, error) {
		src, err := r.toolSession(ctx, tc, agent, im)
		if err != nil || src.DerivedFrom != "" {
			return agents.ToolResult{}, errSessionTarget
		}
		root, ok := r.hub.ActiveRunForSession(src.ID)
		if !ok {
			return agents.ToolResult{}, errSessionTarget
		}
		o := &store.SessionOrder{SessionID: id, ParentID: src.ID, ParentGen: src.Gen, AgentID: agent, RootID: root, OwnerID: src.OwnerID, Text: text}
		if im != nil {
			o.Version = im.account.Version
		}
		if err := r.Deps.Sessions.QueueOrder(ctx, o, name); err != nil {
			return agents.ToolResult{}, errSessionTarget
		}
		// Once queued, the instruction survives cancellation of the issuing tool.
		r.drainSessionOrders(r.hub.rootCtx, o.SessionID)
		r.PublishSessionStatus(ctx, o.SessionID)
		return agents.TextResult(fmt.Sprintf("Accepted local instruction for session_id %s. No automatic reply to this session.", o.SessionID)), nil
	}
	start := agents.NewTool("session_start", "Start a visible local session with this agent and workspace. Its answer stays there.", func(ctx context.Context, tc *agents.ToolContext, in startSession) (agents.ToolResult, error) {
		if strings.TrimSpace(in.Name) == "" {
			return agents.ToolResult{}, errSessionTarget
		}
		return issue(ctx, tc, "", in.Name, in.Text)
	})
	send := agents.NewTool("session_send", "Queue a local instruction for a session created directly by this conversation. Busy or paused sessions wait.", func(ctx context.Context, tc *agents.ToolContext, in sendSession) (agents.ToolResult, error) {
		if !store.IsID(in.SessionID) {
			return agents.ToolResult{}, errSessionTarget
		}
		return issue(ctx, tc, in.SessionID, "", in.Text)
	})
	stop := agents.NewTool("session_stop", "Stop the active turn in a local session created directly by this conversation.", func(ctx context.Context, tc *agents.ToolContext, in stopSession) (agents.ToolResult, error) {
		src, err := r.toolSession(ctx, tc, agent, im)
		if err != nil || !store.IsID(in.SessionID) {
			return agents.ToolResult{}, errSessionTarget
		}
		child, err := r.Deps.Sessions.Get(ctx, in.SessionID)
		if err != nil || !src.CanDirect(child) {
			return agents.ToolResult{}, errSessionTarget
		}
		runID, ok := r.hub.ActiveRunForSession(child.ID)
		if !ok {
			return agents.TextResult("No active run."), nil
		}
		r.CancelRun(runID)
		return agents.TextResult("Stop requested."), nil
	})
	return []*agents.Tool{list, start, send, stop}
}

// A durable local instruction is paid only under a fresh reservation. No
// standing command grants follow an automatic start, including ordinary ones.
func (r *Runner) drainSessionOrders(ctx context.Context, sessionID string) {
	orders, err := r.Deps.Sessions.Orders(ctx, sessionID)
	if err != nil {
		logging.Ctx(ctx).Warn("listing local session instructions", "session_id", sessionID, "error", err)
		return
	}
	for i := range orders {
		o := &orders[i]
		if !r.canWake(ctx, o.SessionID) {
			continue
		}
		dst, err := r.Deps.Sessions.Get(ctx, o.SessionID)
		if err != nil || dst.Gen != o.SessionGen {
			continue
		}
		id := store.NewID()
		input := RunInput{Text: o.Text, WithholdTrust: true, im: dst.IsIM(), fromOrder: true}
		// Use the destination's current binding. An instruction never binds a workspace.
		_, err = r.startRunReserved(id, dst.ID, o.AgentID, "", input, "", nil, func() error {
			if err := r.requireUnpaused(ctx, dst.ID); err != nil {
				return err
			}
			return r.Deps.Sessions.TakeOrder(ctx, o, id)
		})
		if err != nil && ctx.Err() == nil {
			logging.Ctx(ctx).Debug("local session instruction deferred", "session_id", dst.ID)
		}
	}
}
