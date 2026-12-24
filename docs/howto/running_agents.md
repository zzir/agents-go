# Running agents

Pass a string for a user message or `[]agents.InputItem` for Responses items.
Use `RunSync` when you only need the [result](results.md).

```go
opts := agents.RunOptions{Model: agents.ModelOptions{Provider: provider}}
res, err := agents.RunSync(ctx, agent, "Write a haiku about recursion.", opts)
```

| To get | Start | [Resume after approval](human_in_the_loop.md) |
|---|---|---|
| `*RunResult, error` | `agents.RunSync(ctx, agent, input, opts)` | `agents.ResumeRunSync(ctx, state, opts)` |
| [`RunStream` and `*RunControl`](streaming.md) | `agents.Run(ctx, agent, input, opts)` | `agents.ResumeRun(ctx, state, opts)` |

Range the stream once to advance the run. To keep the original control and
its queued input, call `agents.ResumeRunWith(ctx, state, opts, ctrl)`. It
returns only the stream. [Pass run options again on resume](../reference/spec.md#resuming-a-paused-run).

## The agent loop

One [turn](../reference/spec.md#21-the-run-loop) covers a model call and its
effects. Tool calls and handoffs can lead to more turns. Set `opts.Exec.MaxTurns`
to bound the run or [return a fallback](#error-handlers) at the limit.

## Run options

Start with the [defaults](../reference/spec.md#4-reference-behavior-you-can-rely-on)
and set the [`RunOptions` fields](https://pkg.go.dev/github.com/zzir/agents-go/agents#RunOptions)
you need.

| To | Set |
|---|---|
| Choose and configure a [model](models.md) | `Model.Provider`, `Model.Override` or `Model.Settings` |
| Edit [one request](../reference/spec.md#23b-turn-snapshots) without changing saved history | `Model.InputFilter`, e.g. [`ContextBudget.InputFilter()`](sessions.md#telling-the-model-its-budget) |
| Manage [history](#conversations--chat-threads) and [compaction](sessions.md#run-level-compaction) | `Conversation` and `Compaction` |
| Limit simultaneous tool calls | `Exec.MaxToolConcurrency` |
| Let the model correct an unknown tool name | `Exec.ToolNotFoundBehavior = agents.ToolNotFoundReturnToModel` |
| Filter [handoff history](handoffs.md#nesting-handoff-history) unless the handoff has its own filter | `Exec.HandoffInputFilter` |
| Omit [reasoning IDs](../reference/spec.md#21b-items) when replaying encrypted content with `store=false` | `Exec.ReasoningItemIDPolicy = agents.ReasoningItemIDOmit` |
| Apply run-wide policies | [`Guardrails`](guardrails.md) or [`Middlewares`](#middleware) |
| [Trace](tracing.md) or [log](logging.md) a run | `Observe` or `Log` |

### Local context

Pass application data in `opts.Context`. Tools, guardrails, hooks and dynamic
instructions share the same `*agents.RunContext`.

```go
type AppContext struct {
	UserID string
	DB     *sql.DB
}

opts.Context = &AppContext{UserID: "u_123", DB: db}
tool := agents.NewTool("whoami", "Return the current user.",
	func(ctx context.Context, tc *agents.ToolContext, _ struct{}) (string, error) {
		app := tc.RunContext.Context.(*AppContext)
		return app.UserID, nil
	})
agent.Tools = append(agent.Tools, tool)
```

Protect shared writes when tools run concurrently. Read live [usage](results.md#usage) with
`tc.RunContext.Usage.Snapshot()`.

## Conversations / chat threads

- With Responses or [Chat Completions](models.md#chat-completions), set
  `opts.Conversation.Session` to [save history](sessions.md) or build
  the [next input](results.md#inputs-for-the-next-turn) yourself.
- With Responses, reuse an [OpenAI conversation](sessions.md#openai-conversations-server-side)
  across runs by setting `opts.Conversation.ConversationID`.
- To chain stored Responses **within a run**, set
  `opts.Conversation.UsePreviousResponseID = true`.

Choose [one history mode](../reference/spec.md#20b-option-grouping) per run.

## Cancellation and deadlines

Use the Go context for a run-wide deadline. Pass it through to any blocking
work in your tools. You can also set [per-tool timeouts](tools.md#timeouts).

```go
ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
defer cancel()
res, err := agents.RunSync(ctx, agent, input, opts)
```

## Tool-loop safety valves

By default the runner warns the model about repeated results or consecutive
failed tool turns. Set `Abort` to return `*agents.ToolLoopError` as soon as
either limit is reached. Negative limits disable individual
[checks](../reference/spec.md#27d-tool-loop-safety-valves).

```go
opts.Exec.ToolLoop = agents.ToolLoopPolicy{
	MaxRepeatedCalls:          3,
	MaxConsecutiveFailedTurns: 3,
	Abort:                     true,
}
```

### Truncated responses

If `max_output_tokens` cuts off a response, let the runner
[ask the model to resend](../reference/spec.md#27e-truncated-responses).
It skips execution and approval of the incomplete response's calls.

## Steering a run in flight

Queue input before ranging the stream or from another goroutine during the
run. Use `Steer` to redirect the agent after the current turn, `NextTurn`
to add input only at a save point, or `FollowUp` to continue after the answer.

```go
stream, ctrl := agents.Run(ctx, agent, "Research this product.", opts)
ctrl.Steer("Focus on pricing.")
ctrl.NextTurn("Cite your sources.")
ctrl.FollowUp("Now summarize it for a customer.")
res, err := stream.Collect()
```

Check `ctrl.Pending()` for undelivered input. Use
[`StopAfterTurn`](streaming.md#controlling-a-live-run) for a graceful stop.
See [delivery rules](../reference/spec.md#211b-run-control) and
[examples/steering](../../examples/steering/main.go).

## The turn hook

To stop after a specific tool call, inspect the saved turn before the next
model call. The hook runs on turns that would continue, including handoffs.

```go
opts.Exec.ShouldStopAfterTurn = func(ctx context.Context, tr *agents.TurnResult) (bool, error) {
	return slices.Contains(tr.ToolCallNames(), "save_report"), nil
}
```

Return `true` to use that turn's answer. To stop from inside a tool, use
[`ToolResult.Terminate`](tools.md#returning-more-than-a-value-toolresult).
Compare [early stop results](../reference/spec.md#23c-stopping-early).

## Middleware

Wrap the whole run with `opts.Middlewares`, outermost first. To run code
for one agent, use [agent callbacks](agents.md#per-agent-callbacks).

```go
mw := agents.RunMiddlewareFunc(func(ctx context.Context, next agents.RunFunc, in agents.RunInput) agents.RunStream {
	in.Opts.Exec.MaxTurns = 5
	return next(ctx, in)
})
opts.Middlewares = []agents.RunMiddleware{mw}
```

### Built-in middleware

To evaluate each answer and request revisions, put `Loop` first. Put
`Approval` inside it to handle routine approvals on each attempt.
Unresolved pauses go to the caller before evaluation.

```go
import "github.com/zzir/agents-go/agents/middleware"

opts.Middlewares = []agents.RunMiddleware{
	middleware.Loop{Evaluate: func(ctx context.Context, res *agents.RunResult) (middleware.Evaluation, error) {
		if looksRight(res.FinalOutputString()) {
			return middleware.Stop(), nil
		}
		return middleware.Continue("Cite a source for the answer."), nil
	}},
	middleware.Approval{Policy: middleware.AllowTools("read_file", "list_files")},
}
```

Use `middleware.Plan` to require approval of `submit_plan` before enabling
writes. `plan.ReadOnlySet().Admits(tool, fromMCP)` checks which tools are
allowed while planning. See [plan mode](../reference/spec.md#plan-mode),
[examples/middleware](../../examples/middleware/main.go) and
[examples/planmode](../../examples/planmode/main.go).

To [retry one model call](../reference/spec.md#model-retries), wrap the model
with [`agents.NewRetryModel`](models.md#retries-fallback-and-multiple-providers).

## Errors

Use `errors.As` to match typed causes such as `*agents.MaxTurnsError`,
`*agents.ModelBehaviorError`, `*agents.ModelRefusalError`, `*agents.UserError`,
`*agents.ToolTimeoutError`, `*agents.ToolLoopError` and
`*agents.GuardrailTripwireError`. For [partial results](results.md#errors)
inspect `*agents.RunError`.

### Error codes

For APIs and logs, use [`CodeOf`](../reference/spec.md#210-errors-and-recovery)
on the wrapped error. Keep a default case for unknown or future
[codes](https://pkg.go.dev/github.com/zzir/agents-go/agents#ErrorCode).

```go
switch agents.CodeOf(err) {
case agents.CodeMaxTurns:
	log.Print("Turn limit reached")
case agents.CodeGuardrailTripwire:
	log.Print("Guardrail stopped the run")
case agents.CodeToolTimeout:
	log.Print("Tool timed out")
default:
	log.Printf("Run failed (%s)", agents.CodeOf(err))
}
```

Tag your own errors with `agents.Classify(agents.CodeSandboxExec, err)`.
Check [diagnostics](logging.md#diagnostics-trouble-a-run-survived) for
failures the run recovered from.

## Error handlers

Set `opts.Exec.ErrorHandlers` to supply a fallback for `MaxTurns`,
`ModelRefusal` or [invalid or empty structured output](../reference/spec.md#23-deciding-the-final-output)
(`InvalidFinalOutput`). Inspect `in.Error` and `in.RunData` to decide whether
to recover. Return `(nil, nil)` to keep the default behavior.

```go
opts.Exec.MaxTurns = 3
opts.Exec.ErrorHandlers.MaxTurns = func(ctx context.Context, in agents.RunErrorHandlerInput) (*agents.RunErrorHandlerResult, error) {
	return &agents.RunErrorHandlerResult{
		FinalOutput:        "I reached the turn limit. Please narrow the request.",
		ExcludeFromHistory: true,
	}, nil
}
res, err := agents.RunSync(ctx, agent, "Analyze this long transcript.", opts)
```

`ExcludeFromHistory` keeps the fallback out of `res.NewItems` and the session.
[Final checks](../reference/spec.md#how-the-safety-valves-compose) still apply.
For structured output, return a value matching the agent's schema. For
example, a recipe agent can record a refusal in the result.

```go
opts.Exec.ErrorHandlers.ModelRefusal = func(ctx context.Context, in agents.RunErrorHandlerInput) (*agents.RunErrorHandlerResult, error) {
	refusal, ok := errors.AsType[*agents.ModelRefusalError](in.Error)
	if !ok {
		return nil, nil
	}
	return &agents.RunErrorHandlerResult{
		FinalOutput: Recipe{Ingredients: []string{}, RefusalReason: refusal.Refusal},
	}, nil
}
```

See [examples/errorhandlers](../../examples/errorhandlers/main.go).
