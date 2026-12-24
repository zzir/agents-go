# Coming from the Python SDK

Use this guide to port an agent, its tools and its session handling to Go.
The Python column refers to [openai-agents-python](https://github.com/openai/openai-agents-python)
**v0.18.2**, the last version this project tracked. The Go column follows
[the current SDK spec](../reference/spec.md). See [upstream reviews](upstream_watch.md)
for later Python releases.

## API mapping

| Python | Go |
|---|---|
| `Agent(name=..., instructions=...)` | `&agents.Agent{Name: ..., Instructions: agents.StaticInstructions(...)}` |
| `instructions=` callable | `Agent.Instructions` is a func type: assign `func(ctx, rc, agent) (string, error)` directly |
| `Runner.run` / `Runner.run_sync` | `agents.RunSync(ctx, agent, input, opts)` (Go has no sync/async split) |
| `Runner.run_streamed` | `agents.Run(ctx, agent, input, opts)` returns `(RunStream, *RunControl)`. Range the stream to execute the run. |
| `RunItemStreamEvent.name` (`"tool_called"`, `"message_output_created"`, …) | `RunItemStreamEvent.Item.Kind` (`agents.ItemToolCall`, `agents.ItemMessage`, …): the event carries its item, not a name |
| `run_config` / `Runner.run(...)` kwargs | `agents.RunOptions{...}` |
| `@function_tool` decorator | `agents.NewTool[Args, Result](name, desc, fn)` |
| pydantic argument model + docstring | argument struct + `json:"..."`/`jsonschema:"..."` tags |
| `output_type=MyModel` | `OutputType: agents.OutputType[MyModel]()` |
| `ToolOutputText` / `ToolOutputImage` / `ToolOutputFileContent` | `agents.ToolOutputText` / `ToolOutputImage` / `ToolOutputFile` (return one, or `[]agents.ToolOutputContent`, from a function tool) |
| `result.final_output_as(T)` | `agents.FinalOutputAs[T](res)` |
| `handoff(agent)` / `agent.handoffs` | `agents.HandoffTo(agent)` / `Agent.Handoffs` |
| `agent.as_tool(...)` | `agent.AsTool(agents.AgentToolConfig{...})` |
| `@input_guardrail` / `@output_guardrail` | one `agents.Guardrail` type across all stages: a `Guardrail{Stages: ..., Run: ...}` literal |
| `RunContextWrapper[T]` | `*agents.RunContext` with `Context any` (type-assert back) |
| `SQLiteSession` | Call `sessions.OpenSQLite` and `sessions.CreateSchema`, then wrap `sessions.New(db, id)` with `session.NewSession` ([SQL sessions](../howto/sessions.md#sql-sessions-sqlite--postgresql)). |
| `SandboxAgent` | Give any agent [sandbox tools](../howto/sandbox.md) backed by local execution, Docker or E2B. `ExportTar` exports files. There is no manifest or snapshot restore. |
| Sandbox `Skills` | [`skills`](../howto/skills.md) parses `SKILL.md`. Serve it with instructions and a function tool, even without a sandbox. |
| `reset_tool_choice=True` (default) | `DisableToolChoiceReset` (zero value = Python's default behavior) |
| `max_turns=10` | `RunOptions.Exec.MaxTurns` (0 means the same default of 10) |
| exceptions (`MaxTurnsExceeded`, …) | error values (`*MaxTurnsError`, …) matched with `errors.As` |
| `RunErrorDetails` on exceptions | `RunError.Result` — a failed run's partial progress as a `*RunResult`, via `errors.AsType[*agents.RunError]` |
| `set_default_openai_key` / globals | Pass a provider in `RunOptions.Model.Provider` |
| `OpenAIResponsesModel` / `OpenAIChatCompletionsModel` | Use `openai.NewProvider(...)` / [`openai.NewChatCompletionsProvider(...)`](../howto/models.md#chat-completions). Both return Responses items and events to the runner. |
| `custom_data_extractor=` (function tools) | Return [`ToolResult.Details`](../howto/tools.md#returning-more-than-a-value-toolresult). |
| `RunConfig.tool_execution.pre_approval_tool_input_guardrails` | `RunOptions.Exec.PreApprovalToolInputGuardrails` |
| Resume with state as input to the runner | `agents.ResumeRunSync(ctx, state, opts)` or `agents.ResumeRun(ctx, state, opts)`. Use `agents.ResumeRunWith(ctx, state, opts, ctrl)` to keep a live control. |
| `error_handlers` | `RunOptions.Exec.ErrorHandlers` has `MaxTurns`, `ModelRefusal` and `InvalidFinalOutput`. Return `(nil, nil)` to decline. History includes recovered output unless `ExcludeFromHistory` is true. |

## Language-level differences

- **Schemas.** `NewTool[A, R]` and `OutputType[T]()` derive JSON Schema from Go
  types. An unsupported strict schema panics at construction. For schemas
  supplied at runtime, `NewRawTool` and `NewDynamicOutputSchema` return errors.
  Local validation checks nested fields and relaxes `additionalProperties: false`.
  Only tool arguments receive [schema defaults](../reference/spec.md#27h-schema-validation).
- **Context.** Use `context.Context` for cancellation and deadlines. Pass
  application data in `RunOptions.Context` and read it from `RunContext.Context`.
- **Errors.** Use `errors.As` to match wrapped SDK errors and `agents.CodeOf`
  to classify them. For an in-loop failure, `RunError.Result` holds partial progress.
- **Concurrency.** Tools in one turn can run concurrently. Protect shared
  state, including data accessed by hooks. [Ranging the stream](../howto/streaming.md#the-run-happens-on-your-goroutine)
  advances the run on the consumer's goroutine.
- **Types.** Configure a `*Tool` through its fields. Type-switch on
  `StreamEvent`, then inspect [`RunItem.Kind`](../reference/spec.md#21b-items)
  for item events.

## Behavioral differences

These are the differences most likely to affect a port from Python v0.18.2.

### Models and input

| In Python | In Go |
|---|---|
| Default model and family-specific settings | Set `Agent.Model` or `provider.WithDefaultModel` and choose `ModelSettings` explicitly. A missing model returns `*UserError`. |
| Stored prompts and `DynamicPromptFunction` | Use `StaticInstructions` or render variables in an [instructions function](../howto/agents.md#dynamic-instructions). |
| `previous_response_id` or `conversation_id` | Use `RunOptions.Conversation.UsePreviousResponseID` or `ConversationID`. Send deltas only. Neither combines with a [local session](../howto/sessions.md#openai-conversations-server-side). |
| Automatic prompt cache keys | Set `ModelSettings.PromptCacheKey` explicitly and supply it again on resume. |
| `turn_input` | Inspect the outgoing request in `ModelOptions.InputFilter`. |
| `reasoning_item_id_policy="omit"` | `agents.ReasoningItemIDOmit` strips the ID from the request copy of typed reasoning items. The stored item keeps it. |
| `ModelRefusalError` | Recover from `*ModelRefusalError` with `RunOptions.Exec.ErrorHandlers.ModelRefusal`. |

### Tools and guardrails

| In Python | In Go |
|---|---|
| `tool_use_behavior` | Return `ToolResult{Terminate: true}` to stop when the whole batch agrees. For a custom stop condition use `RunOptions.Exec.ShouldStopAfterTurn`. The turn determines the [final output](../reference/spec.md#23-deciding-the-final-output). |
| `failure_error_function`, `timeout_seconds` and `timeout_behavior` | The runner enforces [`Tool.Timeout`](../howto/tools.md#timeouts). Errors, `*ToolTimeoutError` and recovered tool panics go to `FailureErrorFunction`. The default reports them to the model. Set it to nil for fatal errors. |
| Unknown tools report an error to the model | The run fails by default. Set `ExecOptions.ToolNotFoundBehavior` to `agents.ToolNotFoundReturnToModel` for Python behavior. |
| `str()` on non-string outputs | Structured values use JSON. A nil result produces an empty string. |
| `as_tool` parameters, input builder and streaming callbacks | Agent tools accept `{input: string}`. Use `AgentToolConfig` for tool behavior and `ModifyRunOptions` for the nested run. Its messages appear as tool progress. Usage and spans join the parent. |
| Separate handoff input lists | Filter one `InputHistory`. `NestHandoffHistory` folds and flattens it. The session keeps the original history. |
| Input checks can overlap the whole first turn | Checks overlap only the model call. A trip cancels it and omits its usage, even if the provider spent tokens. `Blocking: true` runs checks first. |
| Guardrail function names | Unnamed checks use `"guardrail"`. Read `GuardrailTripwireError.Stage()` for the stage. A guardrail panic aborts the run. |
| Blocking runs save before output checks | Both Go entry points run `OnEnd` before checks and exclude rejected final messages. See [earlier saves and tool results](../reference/spec.md#25-session-persistence-boundaries). |

### Approvals, sessions and streaming

| In Python | In Go |
|---|---|
| Only gated calls pause | The batch waits for all approvals. Completed siblings survive a [nested interruption](../reference/spec.md#22-ordering-within-a-turn). Pending calls enter history with their outputs on resume. |
| `ToolApprovalItem` in `new_items` | Read `RunResult.Interruptions`. `NewItems` contains the [item log](../reference/spec.md#21b-items). |
| Serialized run state includes user data and trace state | Go state is Go-only. Restore agents by name or [stable key](../howto/human_in_the_loop.md#agents-with-the-same-name). Pass `RunOptions.Context` again. Use `RunState.Extra` for app JSON. A traced top-level resume starts a new trace. |
| Python state schema | [Go's version window](../reference/spec.md#resuming-a-paused-run) preserves the turn budget. Replayed items retain `Kind` and `Display()` with nil `Raw`. Guardrail results keep identifiers, decisions and JSON-compatible `OutputInfo`, excluding callbacks and inspected values. |
| SQLite, SQLAlchemy, Redis, encrypted and Conversations sessions | Choose [in-memory, SQLite, PostgreSQL or OpenAI Conversations](../howto/sessions.md#choosing-an-implementation). Implement `session.Storage` for other backends. |
| Compaction failure aborts a run | [Run-level compaction](../howto/sessions.md#run-level-compaction) is append-only. An ordinary failed pass records a diagnostic and keeps context. A failed recovery leaves the [overflow error](../reference/spec.md#25g-context-overflow). |
| Item events can arrive mid-response | Use raw deltas for streaming text. Model items arrive together before tools run, one `ItemMessage` per completed message. Side effects follow. `RunItem.Kind` omits Python's `_item` suffix. |
| Tool UI metadata on items | `ToolResult.Details` becomes `RunItem.Extra`. It survives in session `Display` and serialized state, separate from [model input](../reference/spec.md#27b-tool-results). |

### MCP and tracing

| In Python | In Go |
|---|---|
| Server naming and strict schema conversion | Set `ToolNamePrefix` per server. Duplicate names fail. The bridge passes through each server's schema. |
| MCP validation, cancellation and `isError` | The default tool error handler reports missing arguments and transport errors to the model. `isError` content passes through unchanged. Cancellation uses `ctx.Err()`. |
| OpenAI trace dashboard by default | Configure a [tracer and exporter](../howto/tracing.md#pipeline). Traces export at start and spans at finish. The SDK has no built-in dashboard exporter. |
| `trace_include_sensitive_data` and its environment variable | With tracing enabled, content is included by default. Set `RunOptions.Observe.IncludeSensitiveData` to `new(false)` to [omit payloads](../howto/tracing.md#sensitive-data). |
| Per-guardrail spans and MCP data on functions | Go groups guardrails by stage. MCP calls, tool listing and compaction have [dedicated spans](../howto/tracing.md#what-gets-recorded). Generation spans include cache and reasoning counts when reported. |

## In Python, not here

- For hosted tools, hosted multi-agent execution, Realtime, voice, the REPL
  and graph visualization, see [scope](scope.md). Go offers
  [sandbox-backed file editing](../howto/sandbox.md).
- Replace LiteLLM routing with [model decorators](../howto/models.md#retries-fallback-and-multiple-providers).
  Replace `extra_args` with `ExtraBody`, `ExtraHeaders` and `ExtraQuery`.
  The built-in adapters use HTTP. Custom models own their connections.
- The MCP bridge has no `custom_data_extractor` for raw `CallToolResult`.
  Function tools can return `ToolResult.Details`.

## Beyond the Python SDK

| Goal | Go API |
|---|---|
| Abort a run from a hook | Return an error. |
| Keep alternate histories | [`Session.Branch`](../howto/sessions.md#branching) on a store that retains branches |
| Wrap a provider | `NewRetryProvider`, `NewFallbackProvider` or `NewStreamOnlyProvider`. `NewStreamOnlyModel` adapts a single model. |
| Store retry settings as JSON | `RetryPolicy` uses `base_delay_ms`, `max_delay_ms`, `attempt_timeout_ms` and `idle_timeout_ms`. |
| Use runtime JSON schemas | [`NewRawTool`](../howto/tools.md#hand-built-tools) and [`NewDynamicOutputSchema`](../howto/agents.md#structured-output-types) |
| Compose instructions or wrap a run | [`WrapInstructions`](../howto/agents.md#dynamic-instructions) and [middleware](../howto/running_agents.md#middleware) (`Loop`, `Approval`, `Plan`) |
| Convert configured tool behavior | `ParseToolNotFoundBehavior` and `ToolNotFoundBehavior.String` |
