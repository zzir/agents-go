package handler

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/openai/openai-go/v4/responses"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/sandboxes"
	"github.com/zzir/agents-go/cmd/agents-server/internal/server"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// MaxReplayBodyBytes caps a replay request (a whole traced generation posted
// back), which the per-element trace_span_data_kb does not bound as a total.
const MaxReplayBodyBytes = 64 << 20

// PlaygroundHandler serves one-off model calls for replaying a generation with
// edited inputs; no session history is read or written, no run recorded.
type PlaygroundHandler struct {
	runner *bridge.Runner
}

// NewPlaygroundHandler returns a handler that builds agents as runner's runs do.
func NewPlaygroundHandler(runner *bridge.Runner) *PlaygroundHandler {
	return &PlaygroundHandler{runner: runner}
}

type playgroundReq struct {
	// AgentConfigID selects whose provider credentials and default model to use.
	AgentConfigID string `json:"agent_config_id"`
	// Model optionally overrides the agent's model.
	Model string `json:"model,omitempty"`
	// SystemInstructions is the system prompt to send.
	SystemInstructions string `json:"system_instructions,omitempty"`
	// InputItems are Responses-format input items, as edited by the user.
	InputItems []json.RawMessage `json:"input_items"`
	// ModelSettings, when set, replaces the agent's configured settings — the
	// replay dialog seeds it from the traced request so edits take effect.
	ModelSettings *bridge.ModelSettings `json:"model_settings,omitempty"`
	// Tools are schema-only definitions echoed from the traced request. They
	// are never executed: a single Respond runs no tool loop.
	Tools []playgroundTool `json:"tools,omitempty"`
	// OutputSchema requests structured output, echoed from the traced
	// generation so a structured call replays as one.
	OutputSchema *playgroundSchema `json:"output_schema,omitempty"`
	// Stream selects the SSE response: `delta`/`reasoning` text events as they
	// arrive, then one `done` (output, usage, duration_ms, ttft_ms) or `error`.
	Stream bool `json:"stream,omitempty"`
}

type playgroundTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
	// Strict enables provider-side validation of the tool arguments against parameters.
	Strict bool `json:"strict,omitempty"`
	// ReadOnly reports a tool plan mode leaves usable, which "ask before
	// changes" does not ask about.
	ReadOnly bool `json:"read_only,omitempty"`
	// Source is where the tool comes from: sandbox, skills, tasks, workflows,
	// context, checklist, or mcp:<server>.
	Source string `json:"source,omitempty"`
}

// playgroundSchema mirrors the generation span's output_schema record.
type playgroundSchema struct {
	Name   string         `json:"name,omitempty"`
	Schema map[string]any `json:"schema"`
	Strict bool           `json:"strict,omitempty"`
}

type playgroundResp struct {
	Output     json.RawMessage `json:"output"`
	Usage      *agents.Usage   `json:"usage,omitempty"`
	DurationMS int64           `json:"duration_ms"`
	// TTFTMS is the time to first streamed token; -1 on the non-streaming path.
	TTFTMS int64 `json:"ttft_ms,omitempty"`
}

// Generate performs a single model call with the given instructions and input items.
//
//	@Summary		Playground generate
//	@Description	One-off model call for replaying a traced generation with edited inputs. Touches no session, records no run; tools are schema-only and never executed. output_schema replays structured output; stream=true switches the response to SSE (delta/reasoning events, then done or error).
//	@Tags			playground
//	@Accept			json
//	@Produce		json
//	@Param			request	body		playgroundReq	true	"Generation request"
//	@Success		200		{object}	playgroundResp
//	@Failure		400		{object}	ErrorResponse
//	@Failure		403		{object}	ErrorResponse	"an admin on a member's private agent"
//	@Failure		502		{object}	ErrorResponse	"model call failed"
//	@Security		BearerAuth
//	@Router			/playground/generate [post]
func (h *PlaygroundHandler) Generate(c *gin.Context) error {
	var req playgroundReq
	if err := c.ShouldBindJSON(&req); err != nil {
		return badRequest(err.Error())
	}
	if req.AgentConfigID == "" {
		return badRequest("agent_config_id is required")
	}

	u, _ := server.CurrentUser(c)
	if ac, err := h.runner.Deps.AgentConfigs.Get(c.Request.Context(), req.AgentConfigID); err == nil {
		if err := runnableRow(c, ac.Scope, ac.OwnerID); err != nil {
			return err
		}
	}
	built, err := h.runner.BuildFullAgent(c.Request.Context(), req.AgentConfigID, "", u.ID)
	if err != nil {
		return badRequest("building agent: " + err.Error())
	}
	// A no-op with no sandbox attached; kept so a sandbox-carrying build cannot
	// leak its hold.
	defer built.Release()
	if built.Provider == nil {
		return badRequest("no API key configured for this agent")
	}
	modelName := req.Model
	modelName = cmp.Or(modelName, built.Agent.Model)
	model, err := built.Provider.Model(modelName)
	if err != nil {
		return badRequest("resolving model: " + err.Error())
	}
	if model == nil {
		return badRequest("resolving model: model not found")
	}

	items := make([]agents.InputItem, 0, len(req.InputItems))
	for i, raw := range req.InputItems {
		item, err := session.UnmarshalInputItem(store.NormalizeItemJSON(raw))
		if err != nil {
			return badRequest("input item " + strconv.Itoa(i) + ": " + err.Error())
		}
		items = append(items, item)
	}

	settings := built.Agent.ModelSettings
	if req.ModelSettings != nil {
		settings = req.ModelSettings.ForModel()
	}
	var tools []*agents.Tool
	for _, t := range req.Tools {
		if t.Name == "" {
			continue
		}
		tools = append(tools, &agents.Tool{
			Name:             t.Name,
			Description:      t.Description,
			ParamsJSONSchema: t.Parameters,
			Strict:           t.Strict,
			OnInvoke: func(context.Context, *agents.ToolContext, string) (agents.ToolResult, error) {
				return agents.ToolResult{}, errors.New("playground tools are not executable")
			},
		})
	}

	var outputSchema agents.OutputSchema
	if req.OutputSchema != nil && req.OutputSchema.Schema != nil {
		if req.OutputSchema.Strict {
			if err := bridge.CheckStrictOutputSchema(req.OutputSchema.Schema); err != nil {
				return badRequest(err.Error())
			}
		}
		outputSchema, err = agents.NewDynamicOutputSchema(
			cmp.Or(req.OutputSchema.Name, "final_output"), req.OutputSchema.Schema, req.OutputSchema.Strict)
		if err != nil {
			return badRequest(err.Error())
		}
	}

	mreq := agents.ModelRequest{
		SystemInstructions: req.SystemInstructions,
		Input:              items,
		Settings:           settings,
		Tools:              tools,
		OutputSchema:       outputSchema,
	}

	if req.Stream {
		return h.generateStream(c, model, mreq)
	}

	start := time.Now()
	resp, err := model.Respond(c.Request.Context(), mreq)
	if err != nil {
		return upstream(err.Error())
	}

	out, err := json.Marshal(resp.Output)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, playgroundResp{
		Output:     out,
		Usage:      resp.Usage,
		DurationMS: time.Since(start).Milliseconds(),
		TTFTMS:     -1,
	})
	return nil
}

// generateStream is the SSE variant: text/reasoning deltas, then one `done`
// event (output, usage, duration_ms, ttft_ms) or `error`. Aborting the request cancels.
func (h *PlaygroundHandler) generateStream(c *gin.Context, model agents.Model, mreq agents.ModelRequest) error {
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("X-Accel-Buffering", "no")
	flusher, _ := c.Writer.(http.Flusher)
	writeEvent := func(event string, v any) bool {
		data, err := json.Marshal(v)
		if err != nil {
			return false
		}
		if _, err := c.Writer.WriteString("event: " + event + "\ndata: " + string(data) + "\n\n"); err != nil {
			return false
		}
		if flusher != nil {
			flusher.Flush()
		}
		return true
	}

	start := time.Now()
	var ttft int64 = -1
	var final []agents.OutputItem
	var usage *agents.Usage
	terminal := false
	// Fallback assembly from item.done events: some backends (e.g. ChatGPT
	// with store=false) return an empty Output in the completed event.
	var acc []agents.OutputItem
	// TTFT stamps on the first DELTA (response.created arrives immediately);
	// a terminal event stamps as a fallback for a stream with no deltas.
	stampTTFT := func() {
		if ttft < 0 {
			ttft = time.Since(start).Milliseconds()
		}
	}
	for event, err := range model.StreamResponse(c.Request.Context(), mreq) {
		if err != nil {
			writeEvent("error", gin.H{"message": err.Error()})
			return nil
		}
		if event == nil {
			continue
		}
		switch event.Type {
		case "response.output_text.delta":
			stampTTFT()
			if !writeEvent("delta", gin.H{"text": event.AsResponseOutputTextDelta().Delta}) {
				return nil
			}
		case "response.reasoning_summary_text.delta":
			stampTTFT()
			if !writeEvent("reasoning", gin.H{"text": event.AsResponseReasoningSummaryTextDelta().Delta}) {
				return nil
			}
		case "response.reasoning_text.delta":
			stampTTFT()
			if !writeEvent("reasoning", gin.H{"text": event.AsResponseReasoningTextDelta().Delta}) {
				return nil
			}
		case "response.output_item.done":
			acc = append(acc, event.AsResponseOutputItemDone().Item)
		case "response.completed":
			stampTTFT()
			terminal = true
			completed := event.AsResponseCompleted()
			final = completed.Response.Output
			usage = playgroundUsage(&completed.Response)
		case "response.incomplete":
			stampTTFT()
			terminal = true
			inc := event.AsResponseIncomplete()
			final = inc.Response.Output
			usage = playgroundUsage(&inc.Response)
		}
	}
	// The item.done fallback covers a TERMINAL response with an empty Output
	// array — never a stream that broke off before its terminal event.
	if !terminal {
		writeEvent("error", gin.H{"message": "model stream ended without a completed response"})
		return nil
	}
	if len(final) == 0 {
		final = acc
	}
	out, err := json.Marshal(final)
	if err != nil {
		writeEvent("error", gin.H{"message": err.Error()})
		return nil
	}
	writeEvent("done", playgroundResp{
		Output:     out,
		Usage:      usage,
		DurationMS: time.Since(start).Milliseconds(),
		TTFTMS:     ttft,
	})
	return nil
}

// AgentTools returns the agent's current tool surface as schema-only
// definitions, for the Replay tool picker and the agent editor.
//
//	@Summary		Agent tool surface
//	@Description	Schema-only definitions (name, description, parameters, strict, read_only, source) of every tool the agent would carry right now; the sandbox tools are listed as a bound workspace would add them. Tools are never executed from here.
//	@Tags			agents
//	@Produce		json
//	@Param			id	path		string	true	"Agent config ID"
//	@Success		200	{array}		playgroundTool
//	@Failure		400	{object}	ErrorResponse
//	@Failure		403	{object}	ErrorResponse	"an admin on a member's private agent"
//	@Failure		404	{object}	ErrorResponse
//	@Security		BearerAuth
//	@Router			/agents/{id}/tools [get]
func (h *PlaygroundHandler) AgentTools(c *gin.Context) error {
	// Absence answers 404 like the rest of the /agents/:id subtree; only a
	// real build fault is a 400.
	ac, err := h.runner.Deps.AgentConfigs.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		return err
	}
	if err := visibleRow(c, ac.Scope, ac.OwnerID); err != nil {
		return err
	}
	if err := runnableRow(c, ac.Scope, ac.OwnerID); err != nil {
		return err
	}
	// The surface as the caller's own runs would get it — a member's
	// listing does not show the save_workflow their runs never carry.
	u, _ := server.CurrentUser(c)
	built, err := h.runner.BuildFullAgent(c.Request.Context(), c.Param("id"), "", u.ID)
	if err != nil {
		return badRequest("building agent: " + err.Error())
	}
	defer built.Release()
	// The FULL surface: unlock the planning phase (it filters MCP listings,
	// and this build serves no run). Per-run enabled hooks are not evaluated.
	if built.PlanPhase != nil {
		_ = built.PlanPhase.Unlock() // a fresh build has no hook armed; cannot fail
	}
	readOnly := built.ReadOnlySet()
	describe := func(t *agents.Tool, source string, fromMCP bool) playgroundTool {
		return playgroundTool{Name: t.Name, Description: t.Description, Parameters: t.ParamsJSONSchema,
			Strict: t.Strict, ReadOnly: readOnly.Admits(t, fromMCP), Source: source}
	}
	out := make([]playgroundTool, 0, len(built.Agent.Tools))
	// No workspace is bound here, so the sandbox tools are described from their
	// constructors, in the slot a bound workspace would give them.
	for _, t := range sandboxes.ToolSurface() {
		out = append(out, describe(t, store.ToolSourceSandbox, false))
	}
	sources := toolSources(built.Profile.Tools, len(built.Agent.Tools))
	for i, t := range built.Agent.Tools {
		out = append(out, describe(t, sources[i], false))
	}
	// A server whose listing fails is skipped, not the endpoint.
	for _, srv := range built.Agent.MCPServers {
		ctx, cancel := context.WithTimeout(c.Request.Context(), mcpListTimeout)
		tools, lerr := srv.ListTools(ctx, nil, built.Agent)
		cancel()
		if lerr != nil {
			continue
		}
		for _, t := range tools {
			out = append(out, describe(t, store.ToolSourceMCP+srv.Name(), true))
		}
	}
	c.JSON(http.StatusOK, out)
	return nil
}

// toolSources names each of n positional tools after the bucket that added
// it; a tool past the buckets' count has none.
func toolSources(buckets []store.ToolBucket, n int) []string {
	out := make([]string, n)
	i := 0
	for _, b := range buckets {
		for range b.Count {
			if i < n {
				out[i] = b.Source
			}
			i++
		}
	}
	return out
}

// playgroundUsage extracts token usage from a streamed final response,
// mirroring the SDK's internal streaming usage assembly.
func playgroundUsage(resp *responses.Response) *agents.Usage {
	if !resp.JSON.Usage.Valid() {
		return nil
	}
	u := resp.Usage
	return &agents.Usage{
		Requests:     1,
		InputTokens:  u.InputTokens,
		OutputTokens: u.OutputTokens,
		TotalTokens:  u.TotalTokens,
	}
}
