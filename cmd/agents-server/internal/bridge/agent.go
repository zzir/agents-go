// Package bridge assembles stored configuration into live SDK agents and runs
// them: the runner, its hub, approvals, tasks, workflows and triggers. The
// connections an agent draws on live beside it — mcpservers, sandboxes,
// providers, guardrails — and know nothing of the runner.
package bridge

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/middleware"
	"github.com/zzir/agents-go/cmd/agents-server/internal/guardrails"
	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/mcpservers"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/providers"
	"github.com/zzir/agents-go/cmd/agents-server/internal/sandboxes"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/skills"
)

// AgentDeps holds dependencies for building and running agents. NewRunner
// requires every exported field (invariant 104).
type AgentDeps struct {
	reviews decisionMeter
	// Stores is every table's store, on the Runner's database.
	*store.Stores
	SettingReader     *settings.Reader
	GuardrailResolver *guardrails.Resolver
	McpManager        *mcpservers.Manager
	SandboxManager    *sandboxes.Manager
	ChatGPTOAuth      *providers.ChatGPTOAuth
	// RecordAudit records the acts a run performs on shared configuration (a
	// save_workflow), attributed to the session's owner.
	RecordAudit protocol.AuditFunc
}

// validate names every required dependency the set lacks.
func (d *AgentDeps) validate() error {
	required := []struct {
		name string
		set  bool
	}{
		{"Stores", d.Stores != nil},
		{"SettingReader", d.SettingReader != nil},
		{"GuardrailResolver", d.GuardrailResolver != nil},
		{"McpManager", d.McpManager != nil},
		{"SandboxManager", d.SandboxManager != nil},
		{"ChatGPTOAuth", d.ChatGPTOAuth != nil},
		{"RecordAudit", d.RecordAudit != nil},
	}
	var missing []string
	for _, f := range required {
		if !f.set {
			missing = append(missing, f.name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("bridge: AgentDeps is missing %s", strings.Join(missing, ", "))
	}
	return nil
}

// BuildResult contains the built agent and its resolved model provider.
type BuildResult struct {
	Agent    *agents.Agent
	Provider agents.ModelProvider

	// AgentIDs identifies the exact built agents for approvals and live events.
	// Names can repeat across scopes. Set only on the entry build.
	AgentIDs        map[*agents.Agent]string
	commandReview   string
	commandPolicies map[*agents.Agent]store.ApprovalGroup
	commandScopes   map[string]sandboxes.CommandScope
	mcpByAgent      map[string][]attachedMCP

	// Config is the agent config this was built from, as stored; runOptionsFor
	// converts the knobs the SDK takes in another shape.
	Config store.AgentConfig

	// ProviderType is the normalized backend selector this agent was built
	// for ("openai" / "chat_completions"); handoff wiring refuses a keyless target on another.
	ProviderType string
	// ErrorHandlers are the run-level recovery handlers built from the
	// top-level config's error_handlers field (zero value when unconfigured).
	ErrorHandlers agents.RunErrorHandlers

	// ContextWindows has each agent's declared token window (0 = unknown).
	ContextWindows map[*agents.Agent]int

	// TraceIncludeSensitive gates whether generation spans record request and
	// response content (trace_include_sensitive_data); off, Replay has no seed.
	TraceIncludeSensitive bool

	// LogSensitive gates conversation content in the SDK's own log records
	// (log_sensitive_data) — a separate switch from the trace one.
	LogSensitive bool

	// PlanPhase is set when built in plan mode: the run starts read-only and the
	// approved submit_plan unlocks it (spec §2.12).
	PlanPhase *middleware.PlanPhase
	// PlanReadOnly are the MCP tools, by exposed name, this agent's servers'
	// configs let plan mode call — invariant 89.
	PlanReadOnly []string

	// RunGuardrails are the entry agent's guardrails lifted to the RUN level (so
	// the final output is covered after a handoff); cleared off the root agent.
	RunGuardrails         []agents.Guardrail
	guarded, reviewOutput bool

	// Profile is what this build put in front of the model (instruction layers
	// and tool surface, in characters), for the Context panel; ENTRY agent only.
	Profile store.PromptProfile

	// releaseSandbox drops every sandbox-instance reference this build acquired
	// (entry and handoff targets, folded into one); nil without a sandbox.
	releaseSandbox func()
	// runSessionID is the session the run on this build writes, set by the
	// runner before the run starts; empty on a build that serves no run.
	runSessionID  string
	memoryReviews memoryReviews
	im            *imExecution
}

// Release drops the build's hold on its sandbox instance. Every builder MUST
// arrange for exactly one Release once nothing uses the built agent's tools,
// or an evicted instance is never closed; safe without a sandbox, idempotent.
func (b *BuildResult) Release() {
	if b != nil && b.releaseSandbox != nil {
		b.releaseSandbox()
	}
}

// BuildFullAgent constructs an *agents.Agent from a config id with everything
// it names: provider, MCP tools, the workspace's sandbox tools, memories, skills
// and the global system prompt. forUserID decides which tools the build gets.
func (r *Runner) BuildFullAgent(ctx context.Context, agentConfigID, workspaceID, forUserID string) (*BuildResult, error) {
	return r.buildFullAgent(ctx, agentConfigID, workspaceID, false, forUserID)
}

// BackgroundInstructions is what a run nobody is watching is told (invariant 34).
const BackgroundInstructions = `You are running in the background. Nobody is reading this session, so there is
nobody to ask: decide and proceed rather than requesting confirmation or
permission, and when something genuinely blocks you, finish by saying what it
was. Your final message is the only account of this turn that leaves here — end
with the outcome, not with a question.`

// buildFullAgent is BuildFullAgent with the run-scoped extras: the bound
// workspace, BACKGROUND (invariant 34), and the owner whose role gates saves.
func (r *Runner) buildFullAgent(ctx context.Context, agentConfigID, workspaceID string, background bool, ownerID string) (*BuildResult, error) {
	return r.buildForRun(ctx, agentConfigID, workspaceID, background, ownerID, nil)
}

// buildForRun carries a Slack run's verified grants through the entire build.
func (r *Runner) buildForRun(ctx context.Context, agentConfigID, workspaceID string, background bool, ownerID string, im *imExecution) (*BuildResult, error) {
	if agentConfigID == "" {
		return nil, fmt.Errorf("agent_config_id is required")
	}
	deps := r.Deps
	bc := &agentBuildCtx{
		stack:       make(map[string]bool),
		cache:       make(map[string]*BuildResult),
		mcpByAgent:  make(map[string][]attachedMCP),
		workspaceID: workspaceID,
		background:  background,
		ownerID:     ownerID, im: im,
	}
	// Only a watched run may hand a command to the background (invariant 96).
	if !background && (im == nil || (im.account.TaskCommands && im.run.Source != "wake")) {
		bc.backgroundCommand = r.backgroundCommand
	}
	result, err := buildAgentFromConfig(ctx, deps, agentConfigID, bc)
	if err == nil && !background && im != nil && im.run.DirectRequest() && r.IMFollowups != nil {
		var tools []*agents.Tool
		tools, err = r.followupTools(ctx, result)
		if err == nil {
			mark := len(result.Agent.Tools)
			result.Agent.Tools = append(result.Agent.Tools, tools...)
			bucketToolsSince(result.Agent, mark, store.ToolSourceIM, &result.Profile)
		}
	}
	if err == nil {
		result.TraceIncludeSensitive = deps.SettingReader.Bool(ctx, settings.KeyTraceIncludeSensitiveData)
		result.LogSensitive = deps.SettingReader.Bool(ctx, settings.KeyLogSensitiveData)
	}
	if err == nil && !background && result.Config.Behavior.SubagentsOn() {
		// The model's background surface, never for a background run (invariant
		// 34); an agent may opt out (behavior.subagents=false).
		mark := len(result.Agent.Tools)
		if im == nil {
			result.Agent.Tools = append(result.Agent.Tools, r.spawnTool(ctx, ownerID, result))
			result.Agent.Tools = append(result.Agent.Tools, r.tasks.TaskTools()...)
		} else if len(im.account.TaskAgents) > 0 || im.account.TaskCommands {
			if len(im.account.TaskAgents) > 0 && im.run.Source != "wake" {
				result.Agent.Tools = append(result.Agent.Tools, r.imSpawnTool(ctx, im))
			}
			result.Agent.Tools = append(result.Agent.Tools, r.imTaskTools(im)...)
		}
		bucketToolsSince(result.Agent, mark, store.ToolSourceTasks, &result.Profile)
	}
	// Workflow authoring is opt-in per agent and chat-only — invariant 39.
	if err == nil && !background && im == nil && result.Config.Behavior.WorkflowAuthoring {
		mark := len(result.Agent.Tools)
		// Every owner may save; saveWorkflow applies the REST edit gate per call.
		result.Agent.Tools = append(result.Agent.Tools, r.workflowTools(ctx, ownerID)...)
		bucketToolsSince(result.Agent, mark, store.ToolSourceWorkflows, &result.Profile)
	}
	// The tools read the run context's session, a task's parent's
	// (trustSessionID). A reset mode implies the memory and history tools.
	var proposals map[int]string
	resetMode := err == nil && result.Config.Compaction.Enabled && result.Config.Compaction.ResetMode()
	if err == nil && !background && (result.Config.Memory.HistoryTools || result.Config.Memory.Tools || resetMode || result.Config.Session.SessionTools) {
		mark := len(result.Agent.Tools)
		sessions := result.Config.Session.SessionTools && (im == nil || im.run.Destination != "root")
		if sessions {
			result.Agent.Tools = append(result.Agent.Tools, r.sessionTools(agentConfigID, im)...)
		}
		if result.Config.Memory.HistoryTools || resetMode || sessions {
			result.Agent.Tools = append(result.Agent.Tools, r.historyTools(im, agentConfigID, sessions)...)
		}
		guidance := ""
		if result.Config.Memory.Tools || resetMode {
			tools := r.memoryTools(ctx, ownerID, result)
			guidance = store.DefaultMemoryGuidance
			if im != nil {
				guidance = imMemoryGuidance
				if !im.place.DM {
					guidance += "\n" + channelAgentMemoryGuidance
				}
			}
			if im.separateMemoryReview() {
				proposals = r.bindMemoryProposals(im.run, tools, len(result.Agent.Tools))
				guidance += "\n" + automaticMemoryGuidance
			}
			result.Agent.Tools = append(result.Agent.Tools, tools...)
		}
		if resetMode {
			result.Agent.Tools = append(result.Agent.Tools, agents.NewContextTool())
			guidance += "\n\n" + store.DefaultResetGuidance
		}
		if guidance != "" {
			// A SUFFIX after the agent's own instructions, measured like every
			// other layer.
			result.Agent.Instructions = agents.WrapInstructions(result.Agent.Instructions, "", guidance)
			result.Profile.ContextGuidanceChars = len(guidance)
		}
		bucketToolsSince(result.Agent, mark, store.ToolSourceContext, &result.Profile)
	}
	if err != nil {
		// A failed build has no result to Release: the acquired references are
		// dropped here.
		for _, release := range bc.releases {
			release()
		}
		return nil, err
	}
	if len(bc.releases) > 0 {
		releases := bc.releases
		result.releaseSandbox = func() {
			for _, release := range releases {
				release()
			}
		}
	}
	// A SUFFIX, after the agent's own instructions — invariant 34.
	if background && result.Agent != nil {
		result.Agent.Instructions = agents.WrapInstructions(result.Agent.Instructions, "", BackgroundInstructions)
		result.Profile.BackgroundChars = len(BackgroundInstructions)
	}
	for _, node := range bc.cache {
		for _, g := range node.Agent.Guardrails {
			result.guarded = true
			result.reviewOutput = result.reviewOutput || slices.Contains(g.Stages, agents.StageOutput)
			result.TraceIncludeSensitive = false
			result.LogSensitive = false
		}
	}
	// The entry agent's guardrails move to the run level (cleared off the
	// root); handoff targets keep their own.
	if result.Agent != nil {
		result.RunGuardrails = result.Agent.Guardrails
		result.Agent.Guardrails = nil
	}
	// The checklist is the ENTRY agent's, on chat and background runs alike
	// (invariant 91).
	if result.Agent != nil && result.Config.Behavior.Checklist {
		mark := len(result.Agent.Tools)
		keep := func(ctx context.Context, markdown string) {
			if result.runSessionID == "" {
				return
			}
			if err := r.keepChecklist(ctx, result.runSessionID, ownerID, markdown); err != nil {
				logging.Ctx(ctx).Warn("keeping the checklist", "error", err, "session_id", result.runSessionID)
			}
		}
		// A clone: the entry agent may also be a handoff target of its own graph.
		entry := result.Agent.Clone()
		entry.Tools = append(slices.Clone(entry.Tools), checklistTool(keep))
		result.Agent = entry
		bucketToolsSince(result.Agent, mark, store.ToolSourceChecklist, &result.Profile)
	}
	// Approval modes cover EVERY built agent, background runs included, once
	// every tool is attached (invariant 90).
	for _, r := range bc.cache {
		applyApprovalMode(r)
	}
	// Plan rewrites the ENTRY agent at BUILD time (spec §2.12), last so its
	// gate covers every tool above; unconditional (invariant 33); never background.
	if !background && result.Agent != nil && (im == nil || !im.fixed) {
		mark := len(result.Agent.Tools)
		result.Agent, result.PlanPhase = result.plan().Apply(result.Agent)
		bucketToolsSince(result.Agent, mark, store.ToolSourcePlan, &result.Profile)
		result.Profile.PlanPreambleChars = len(strings.TrimSpace(middleware.DefaultPlanInstructions))
	}
	if im != nil {
		// Like a final message, a reply needs no tool approval. Its destination
		// and delivery remain subject to the same IM checks as the other tools.
		if im.canReply() {
			mark := len(result.Agent.Tools)
			reply := replyToChatTool()
			if im.run.Destination == "root" && !im.place.DM {
				reply.Description = "Publish the scheduled content now as a new top-level channel post. Call alone after all other work. Include only the message for the channel."
			}
			result.Agent.Tools = append(result.Agent.Tools, reply)
			bucketToolsSince(result.Agent, mark, store.ToolSourceIM, &result.Profile)
		}
		// A role or policy can change during generation, before a tool executes.
		for i, t := range result.Agent.Tools {
			// Plan has folded named approvals into each predicate. Only the exact
			// proposal tools skip that pause. Their planning and access gates stay.
			if name, ok := proposals[i]; ok && t.Name == name {
				t.NeedsApproval, t.NeedsApprovalFunc = false, nil
			} else if (t.Name == "memory_append" || t.Name == "memory_write") && !im.place.DM {
				im.guardSavedAddition(t)
			}
			result.Agent.Tools[i] = guardIMTool(t, func(ctx context.Context) error {
				if im.run.Source == "task" {
					child, err := deps.Sessions.Get(ctx, im.run.SessionID)
					if err != nil {
						return err
					}
					_, err = r.imTaskExecution(ctx, child, im.run.ID, agentConfigID, workspaceID)
					return err
				}
				_, err := deps.IM.CheckAccount(ctx, im.account.ID, im.run.Version)
				return err
			})
		}
	}
	// Checklist and Plan can replace the entry agent with a clone.
	result.mcpByAgent = bc.mcpByAgent
	result.commandScopes = bc.commandScopes
	result.commandPolicies = make(map[*agents.Agent]store.ApprovalGroup, len(bc.cache))
	result.AgentIDs = make(map[*agents.Agent]string, len(bc.cache))
	result.ContextWindows = make(map[*agents.Agent]int, len(bc.cache))
	for id, built := range bc.cache {
		result.AgentIDs[built.Agent] = id
		result.commandPolicies[built.Agent] = built.Config.Approval
		result.ContextWindows[built.Agent] = built.Config.ContextWindow
	}
	// The entry agent's MCP tool surface, sized after every attachment so the
	// buckets read local then remote (invariant 93).
	if result.Agent != nil {
		measureMCPTools(ctx, result.Agent, &result.Profile)
	}
	return result, nil
}

// mcpMeasureTimeout bounds sizing one MCP server's listing at build; a slower
// server is reported unknown, not waited for.
const mcpMeasureTimeout = 10 * time.Second

// measureMCPTools sizes the agent's MCP servers into prof, one bucket per
// server, asking them concurrently: the listing is cached for the run's own
// turns, and the Context panel reads this snapshot, never the servers.
func measureMCPTools(ctx context.Context, agent *agents.Agent, prof *store.PromptProfile) {
	if len(agent.MCPServers) == 0 {
		return
	}
	buckets := make([]store.ToolBucket, len(agent.MCPServers))
	var wg sync.WaitGroup
	for i, srv := range agent.MCPServers {
		wg.Go(func() {
			b := store.ToolBucket{Source: store.ToolSourceMCP + srv.Name()}
			lctx, cancel := context.WithTimeout(ctx, mcpMeasureTimeout)
			defer cancel()
			tools, err := srv.ListTools(lctx, nil, agent)
			if err != nil {
				logging.Ctx(ctx).Warn("mcp tool surface not sized", "mcp", srv.Name(), "error", err)
				b.Unavailable = true
			} else {
				b.Count = len(tools)
				for _, t := range tools {
					b.Chars += store.ToolChars(t)
				}
			}
			buckets[i] = b
		})
	}
	wg.Wait()
	prof.Tools = append(prof.Tools, buckets...)
}

// SentProfile is the profile as the NEXT request sends it: an unlocked phase
// sends neither the preamble nor submit_plan.
func (b *BuildResult) SentProfile() store.PromptProfile {
	p := b.Profile
	if b.PlanPhase != nil && !b.PlanPhase.Executing() {
		return p
	}
	p.PlanPreambleChars = 0
	p.Tools = slices.DeleteFunc(slices.Clone(p.Tools), func(t store.ToolBucket) bool { return t.Source == store.ToolSourcePlan })
	return p
}

// agentBuildCtx threads a recursive handoff build: stack is the recursion PATH
// (cycle detection — a diamond's shared node is no back-edge), cache reuses builds.
type agentBuildCtx struct {
	im            *imExecution
	background    bool
	stack         map[string]bool
	cache         map[string]*BuildResult
	commandScopes map[string]sandboxes.CommandScope
	mcpByAgent    map[string][]attachedMCP
	// workspaceID is the session's bound workspace, applied to every sandbox
	// toolset of this run — handoff targets included.
	workspaceID string
	// ownerID is the session owner every built config must be visible to
	// (decisions §5.29); empty skips the check.
	ownerID string
	// releases collects every sandbox reference the recursion acquired, on the
	// CONTEXT: only the top-level BuildResult reaches the caller.
	releases []func()
	// backgroundCommand runs an exec_command background call as a task of kind
	// command; nil on a run nobody is watching (a task's, a workflow step's).
	backgroundCommand sandboxes.BackgroundCommand
}

// errHandoffCycle marks a back-edge in the handoff graph — recoverable: the
// edge is dropped and the rest builds.
var errHandoffCycle = fmt.Errorf("cycle detected in handoff chain")

func buildAgentFromConfig(ctx context.Context, deps *AgentDeps, configID string, bc *agentBuildCtx) (*BuildResult, error) {
	if r, ok := bc.cache[configID]; ok {
		return r, nil // already built on another path (shared / diamond node)
	}
	if bc.stack[configID] {
		return nil, fmt.Errorf("%w: %s", errHandoffCycle, configID)
	}
	bc.stack[configID] = true
	defer delete(bc.stack, configID)

	result := &BuildResult{im: bc.im}

	ac, err := deps.AgentConfigs.Runnable(ctx, configID)
	if err != nil {
		return nil, fmt.Errorf("agent config %q not found — create one in Settings > Agents", configID)
	}
	// A foreign private config reads as absent (decisions §5.29); handoff targets too.
	if bc.ownerID != "" && !store.Visible(ac.Scope, ac.OwnerID, bc.ownerID, false) {
		return nil, fmt.Errorf("agent config %q not found — create one in Settings > Agents", configID)
	}

	if bc.im != nil {
		if bc.im.readsImage() && ac.UpdatedAt.After(bc.im.run.CreatedAt) {
			return nil, ErrIMVision
		}
		if ac.ID != bc.im.run.AgentConfigID || ac.UpdatedAt.After(bc.im.run.CreatedAt) || !ac.Memory.Tools && (!ac.Compaction.Enabled || !ac.Compaction.ResetMode()) {
			return nil, store.ErrIMAccess
		}
		if !ac.Approval.Asks() {
			ac.Approval.Mode = store.ApprovalModeOnChange
		}
		ac.Behavior.BackgroundCommands = ac.Behavior.BackgroundCommands && bc.im.account.TaskCommands && !bc.background && bc.im.run.Source != "wake"
		ac.Handoffs = nil
	}
	agent := &agents.Agent{
		Name:                   ac.Name,
		OnStart:                traceAgent(ac.ID),
		Model:                  ac.Model,
		HandoffDescription:     ac.Behavior.HandoffDescription,
		DisableToolChoiceReset: !ac.Behavior.ToolChoiceResetOn(),
	}
	result.Config = *ac

	// Every JSON field is decoded once, up front (DecodeAgentSpec also backs
	// save-time validation).
	spec, err := DecodeAgentSpec(ac)
	if err != nil {
		return nil, fmt.Errorf("agent %q: %w", ac.Name, err)
	}

	if ac.Instructions != "" {
		agent.Instructions = agents.StaticInstructions(ac.Instructions)
	}
	agent.ModelSettings = spec.ModelSettings
	result.ErrorHandlers = spec.ErrorHandlers.BuildErrorHandlers()

	// A guardrail that cannot be resolved fails the build — invariant 13.
	if len(ac.Guardrails.Guardrails) > 0 {
		gs, gerr := deps.GuardrailResolver.Build(ctx, ac.Guardrails.Guardrails, deps.reviewGuardrail)
		if gerr != nil {
			return nil, fmt.Errorf("agent %q: %w", ac.Name, gerr)
		}
		agent.Guardrails = append(agent.Guardrails, gs...)
	}

	if bc.im != nil && bc.im.fixed {
		result = reminderBuild(bc.im, ac, agent.Guardrails)
		bc.cache[configID] = result
		return result, nil
	}

	var approveCommands bool
	agent.ApproveTools, approveCommands = splitApproveTools(ac.Approval.ApproveTools)
	// A mode that asks puts exec_command behind the per-command gate whether
	// or not the list names it (invariant 90).
	approveCommands = approveCommands || ac.Approval.Asks()
	agent.OutputType = spec.OutputType

	// Only the explicitly verified primary may process a Slack image.
	if bc.im.readsImage() {
		result.Provider, result.ProviderType, err = resolveIMImage(ctx, deps, ac, bc.im)
	} else {
		result.Provider, result.ProviderType, err = resolveProvider(ctx, deps, ac, spec)
	}
	if err != nil {
		return nil, err
	}

	// Every layer below is also MEASURED into result.Profile as it is added
	// (see store.ContextProfile).
	reader := !bc.background && len(bc.stack) == 1 && (ac.Memory.Tools || (ac.Compaction.Enabled && ac.Compaction.ResetMode()))
	layerInstructions(ctx, deps, agent, ac, bc.ownerID, reader, &result.Profile, bc.im)

	// MCP servers — a server not connected is skipped; the entry agent's are
	// sized once the build is whole (measureMCPTools).
	bc.mcpByAgent[configID] = attachMCPServers(ctx, deps, agent, ac.Tools, bc.ownerID, bc.im)
	result.PlanReadOnly = planReadOnlyNames(bc.mcpByAgent[configID])

	mark := len(agent.Tools)

	// Sandbox tools — "" means none; a build failure fails the run. Also appends
	// the sandbox's own prompt (after memories, before the skills index).
	if err := attachSandboxTools(ctx, deps, bc, configID, agent, approveCommands, ac.Behavior.BackgroundCommands, &result.Profile); err != nil {
		return nil, err
	}
	mark = bucketToolsSince(agent, mark, store.ToolSourceSandbox, &result.Profile)

	// Skills — loaded from the store; spec may restrict the selection.
	result.Profile.SkillsIndexChars = attachSkills(ctx, deps, agent, ac.Skills, bc.ownerID)
	bucketToolsSince(agent, mark, store.ToolSourceSkills, &result.Profile)

	// Handoffs — recursively built; a target with its own provider gets its
	// model pre-resolved.
	if err := buildHandoffs(ctx, deps, bc, agent, result, ac); err != nil {
		return nil, err
	}

	result.Agent = agent
	bc.cache[configID] = result
	return result, nil
}

// splitApproveTools reads the approve list: "exec_command" opts into the
// per-command session gate and is kept OUT of the SDK's ApproveTools.
func splitApproveTools(names []string) (approveTools []string, approveCommands bool) {
	for _, name := range names {
		if name == execCommandToolName {
			approveCommands = true
			continue
		}
		approveTools = append(approveTools, name)
	}
	return approveTools, approveCommands
}

// layerInstructions wraps the agent's own instructions in the global system
// prompt (invariant 67) and the memories injected for ownerID's run, measuring
// each into the profile.
func layerInstructions(ctx context.Context, deps *AgentDeps, agent *agents.Agent, ac *store.AgentConfig, ownerID string, reader bool, prof *store.PromptProfile, im *imExecution) {
	prof.InstructionsChars = len(ac.Instructions)
	if !ac.Behavior.OverrideSystemPrompt {
		if global := deps.SettingReader.String(ctx, settings.KeySystemPrompt); global != "" {
			agent.Instructions = agents.WrapInstructions(agent.Instructions, global, "")
			prof.GlobalPromptChars = len(global)
		}
	}
	if im != nil {
		text := im.instructions() + peerGuidance(ctx, deps, im)
		agent.Instructions = agents.WrapInstructions(agent.Instructions, "", text)
		prof.IMChars = len(text)
	}
	block, layers, err := memoryInstructions(ctx, deps.Memories, ac.ID, ownerID, reader, im)
	if err != nil {
		logging.Ctx(ctx).Warn("loading memories", "error", err)
	} else if block != "" {
		agent.Instructions = agents.WrapInstructions(agent.Instructions, "", block)
		prof.MemoryChars = len(block)
		prof.MemoryLayers = layers
	}
}

// buildHandoffs builds each handoff target recursively (a cycle drops the edge;
// other failures propagate); a keyless target on another backend is refused.
func buildHandoffs(ctx context.Context, deps *AgentDeps, bc *agentBuildCtx, agent *agents.Agent, result *BuildResult, ac *store.AgentConfig) error {
	for _, hID := range ac.Handoffs {
		hResult, err := buildAgentFromConfig(ctx, deps, hID, bc)
		if err != nil {
			if errors.Is(err, errHandoffCycle) {
				logging.Ctx(ctx).Warn("handoff cycle, skipping edge", "error", err, "handoff_id", hID)
				continue
			}
			return fmt.Errorf("agent %q handoff %q: %w", ac.Name, hID, err)
		}
		// A keyless target resolves through the RUN's provider at handoff time:
		// same backend only.
		if hResult.Provider == nil && hResult.ProviderType != result.ProviderType {
			return fmt.Errorf(
				"agent %q handoff %q: target is on the %q backend but reaches no API key, so it would inherit this agent's %q provider — point the target at a provider with a key",
				ac.Name, hID, hResult.ProviderType, result.ProviderType)
		}
		if hResult.Provider != nil && hResult.Agent.Model != "" && hResult.Agent.ModelImpl == nil {
			m, merr := hResult.Provider.Model(hResult.Agent.Model)
			if merr != nil {
				return fmt.Errorf("agent %q handoff %q: resolve model: %w", ac.Name, hID, merr)
			}
			hResult.Agent.ModelImpl = m
		}
		agent.Handoffs = append(agent.Handoffs, agents.HandoffTo(hResult.Agent))
	}
	return nil
}

// attachedMCP is one server wired onto an agent: its name (the tool prefix)
// and the tools its config lets plan mode call.
type attachedMCP struct {
	id, name  string
	updatedAt time.Time
	readOnly  []string
}

// attachMCPServers wires the selected MCP servers, skipping any not connected
// or not visible to the owner (decisions §5.29); returns the servers attached.
func attachMCPServers(ctx context.Context, deps *AgentDeps, agent *agents.Agent, ids []string, ownerID string, im *imExecution) []attachedMCP {
	var attached []attachedMCP
	for _, id := range ids {
		row, err := deps.McpServers.Get(ctx, id)
		if err != nil || (ownerID != "" && !store.Visible(row.Scope, row.OwnerID, ownerID, false)) {
			logging.Ctx(ctx).Debug("MCP server not visible to this session, skipping", "mcp_id", id)
			continue
		}
		srv := deps.McpManager.Get(id)
		if srv == nil {
			logging.Ctx(ctx).Debug("MCP server not connected, skipping", "mcp_id", id)
			continue
		}
		var hc store.HTTPMcpConfig
		if store.DecodeConfig(row.Config, &hc) != nil ||
			store.IsSlackEndpoint(hc.Endpoint) && (row.Scope != store.ScopePrivate || ownerID == "" || row.OwnerID != ownerID) {
			continue
		}
		exposed := mcpservers.ForAgent(srv, deps.McpManager, deps.McpServers, row)
		if im != nil {
			if !im.account.AllowsMCP(row) {
				continue
			}
			exposed = imMCP{MCPServer: exposed, live: srv, deps: deps, im: im, serverID: id}
		}
		agent.MCPServers = append(agent.MCPServers, exposed)
		attached = append(attached, attachedMCP{id: row.ID, updatedAt: row.UpdatedAt, name: srv.Name(), readOnly: mcpservers.PlanningTools(hc)})
	}
	return attached
}

// planReadOnlyNames turns each server's read_only_tools into the names the
// agent sees them by — the one list plan mode admits an MCP tool from.
func planReadOnlyNames(servers []attachedMCP) []string {
	var out []string
	for _, s := range servers {
		for _, n := range s.readOnly {
			if n != "" {
				out = append(out, mcpservers.ToolPrefix(s.name)+n)
			}
		}
	}
	return out
}

// attachSandboxTools attaches the bound workspace's sandbox tools; no workspace,
// no sandbox tools (invariant 27). A build failure fails the run.
func attachSandboxTools(ctx context.Context, deps *AgentDeps, bc *agentBuildCtx, configID string, agent *agents.Agent, approveCommands, backgroundCommands bool, prof *store.PromptProfile) error {
	if bc.workspaceID == "" {
		return nil
	}
	ws, err := deps.Workspaces.Get(ctx, bc.workspaceID)
	if err != nil {
		return fmt.Errorf("workspace %s: %w", bc.workspaceID, err)
	}
	if bc.im != nil && ws.OwnerID != bc.ownerID {
		return store.ErrIMAccess
	}
	spec, err := workspaceSpec(ctx, deps, ws)
	if err != nil {
		return err
	}
	spec.AgentID = configID
	if bc.commandScopes == nil {
		bc.commandScopes = make(map[string]sandboxes.CommandScope)
	}
	bc.commandScopes[configID] = spec.CommandScope()
	var background sandboxes.BackgroundCommand
	if backgroundCommands {
		background = bc.backgroundCommand
	}
	tools, release, err := deps.SandboxManager.SandboxTools(spec, approveCommands, background)
	if err != nil {
		return fmt.Errorf("workspace %q: building tools: %w", ws.Name, err)
	}
	bc.releases = append(bc.releases, release)
	agent.Tools = append(agent.Tools, tools...)
	// The sandbox's own prompt as a SUFFIX: after the agent's instructions and
	// memories, before the skills index the caller adds next.
	if p := spec.Sandbox.Prompt; p != "" {
		agent.Instructions = agents.WrapInstructions(agent.Instructions, "", p)
		prof.SandboxPromptChars = len(p)
	}
	return nil
}

// attachSkills renders the visible skills' index — every one for a nil
// selection, none for an empty one — with a read_skill tool that resolves
// own-over-global (decisions §5.29).
func attachSkills(ctx context.Context, deps *AgentDeps, agent *agents.Agent, selected []string, ownerID string) int {
	// No owner, no view (as attachMCPServers); an empty owner is a type error
	// on PostgreSQL's uuid column.
	if ownerID == "" {
		return 0
	}
	// The owner's view (decisions §5.29); a selection id outside it drops out
	// like a deleted skill.
	stored, err := deps.Skills.ListMeta(ctx, ownerID, false)
	if err != nil {
		return 0
	}
	if selected != nil {
		allowed := make(map[string]bool, len(selected))
		for _, id := range selected {
			allowed[id] = true
		}
		filtered := stored[:0]
		for _, sk := range stored {
			if allowed[sk.ID] {
				filtered = append(filtered, sk)
			}
		}
		stored = filtered
	}
	if len(stored) == 0 {
		return 0
	}
	// The index advertises MODEL-FACING names (QualifiedName), own-over-global
	// as read_skill resolves.
	index := make([]skills.Skill, 0, len(stored))
	pos := make(map[string]int, len(stored))
	for _, sk := range stored {
		name := sk.QualifiedName()
		if at, seen := pos[name]; seen {
			if store.Shadows(sk.Scope, sk.OwnerID, ownerID) {
				index[at].Description = sk.Description
			}
			continue
		}
		pos[name] = len(index)
		index = append(index, skills.Skill{Name: name, Description: sk.Description})
	}
	advertised := make(map[string]bool, len(pos))
	for name := range pos {
		advertised[name] = true
	}
	rendered := skills.RenderIndex(index)
	agent.Instructions = agents.WrapInstructions(agent.Instructions, "", rendered)
	agent.Tools = append(agent.Tools, readSkillTool(deps.Skills, advertised, ownerID))
	return len(rendered)
}

type readSkillArgs struct {
	Name string `json:"name" jsonschema:"the skill's name exactly as the skills index lists it, e.g. pdf-processing or anthropics/skills:pdf-processing"`
}

// readSkillTool serves a skill's SKILL.md from the store at call time; only
// skills whose index entry this agent carries are readable.
func readSkillTool(store *store.SkillStore, advertised map[string]bool, ownerID string) *agents.Tool {
	t := agents.NewTool("read_skill",
		"Read a skill's full SKILL.md instructions by name.",
		func(ctx context.Context, _ *agents.ToolContext, args readSkillArgs) (string, error) {
			if !advertised[args.Name] {
				return "", fmt.Errorf("no skill named %q", args.Name)
			}
			sk, err := store.GetByNameFor(ctx, args.Name, ownerID)
			if err != nil {
				return "", fmt.Errorf("no skill named %q", args.Name)
			}
			return sk.Content, nil
		})
	t.ReadOnly = true // consulting a skill must survive plan mode
	return t
}

// bucketToolsSince records the tools appended since mark under source and
// returns the new mark. Positional: the build knows which step added what.
func bucketToolsSince(agent *agents.Agent, mark int, source string, prof *store.PromptProfile) int {
	if len(agent.Tools) == mark {
		return mark
	}
	b := store.ToolBucket{Source: source, Count: len(agent.Tools) - mark}
	for _, t := range agent.Tools[mark:] {
		b.Chars += store.ToolChars(t)
	}
	prof.Tools = append(prof.Tools, b)
	return len(agent.Tools)
}

// ValidateAgentToolNames reports the tool-name collisions knowable without
// connecting: two selected MCP servers sharing a name (legal across scopes)
// share the "<server name>__" prefix. The SDK rejects a duplicate only at run time.
func ValidateAgentToolNames(ctx context.Context, mcpServers *store.McpServerStore, ids []string) error {
	if len(ids) == 0 || mcpServers == nil {
		return nil
	}
	seenID := map[string]bool{}
	prefixOwner := map[string]string{}
	for _, id := range ids {
		cfg, err := mcpServers.Get(ctx, id)
		if err != nil {
			continue // unknown/removed servers are skipped when the agent is built
		}
		if seenID[id] {
			return fmt.Errorf("MCP server %q is selected twice; each of its tools would appear under the same name twice", cfg.Name)
		}
		seenID[id] = true
		if prev, ok := prefixOwner[cfg.Name]; ok && prev != id {
			return fmt.Errorf("two selected MCP servers are named %q; their tools would collide under one prefix", cfg.Name)
		}
		prefixOwner[cfg.Name] = id
	}
	return nil
}

// Provider selection lives in internal/providers/registry.go; nothing here
// switches on a provider type.

// ownerIsAdmin reports whether the run's owner may write shared configuration;
// anything that cannot say yes says no.
func ownerIsAdmin(ctx context.Context, deps *AgentDeps, ownerID string) bool {
	if ownerID == "" {
		logging.Ctx(ctx).Warn("cannot resolve the run owner's role; shared-configuration tools withheld", "owner_id", ownerID)
		return false
	}
	u, err := deps.Users.ByID(ctx, ownerID)
	if err != nil {
		logging.Ctx(ctx).Warn("resolving the run owner's role", "owner_id", ownerID, "error", err)
		return false
	}
	return u.Role == store.RoleAdmin
}

// workspaceSpec loads the sandbox a workspace names — everything the sandbox
// manager needs to build or acquire its instance.
func workspaceSpec(ctx context.Context, deps *AgentDeps, ws *store.Workspace) (sandboxes.Spec, error) {
	sb, err := deps.Sandboxes.Get(ctx, ws.SandboxID)
	if err != nil {
		return sandboxes.Spec{}, fmt.Errorf("workspace %q: sandbox %s: %w", ws.Name, ws.SandboxID, err)
	}
	return sandboxes.Spec{Sandbox: sb, Workspace: ws}, nil
}
