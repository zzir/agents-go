# Results

`agents.RunSync` returns a `*agents.RunResult`; a stream delivers the same value as its terminal `*RunCompletedEvent`. The fields are on [pkg.go.dev](https://pkg.go.dev/github.com/zzir/agents-go/agents#RunResult); what they mean beyond their types:

- `Input` starts with history and the new input. A handoff filter or mid-run compaction can replace it. `NewItems` keeps the full run log, including items from before that change.
- [`FinalOutput`](#final-output) holds the value that ended the run.
- `Usage` is a detached copy, never the live accumulator ([below](#usage)).
- `GuardrailResults` holds every result across all stages, allowing decisions included ([Guardrails](guardrails.md)).
- `Interruptions` and `State` are set only on a run paused for approval ([below](#interruptions-and-state)); `Diagnostics` is trouble the run survived ([Logging](logging.md#diagnostics-trouble-a-run-survived)); `StoppedEarly` says the caller stopped it at a turn boundary ([Running agents](running_agents.md#the-turn-hook)).

## Final output

For plain-text agents:

```go
fmt.Println(res.FinalOutputString())
```

When the model completes a structured answer, the runner validates and decodes it.

```go
event, ok := agents.FinalOutputAs[CalendarEvent](res)
if !ok {
	// FinalOutput was not a CalendarEvent (e.g. a different agent answered after a handoff)
}
```

Check `ok` even when the entry agent declares an `OutputType`. A handoff
can change the responding agent. An early stop can return a tool value,
and an output guardrail can replace the result with a string.

## New items

`NewItems` is everything the run generated, in order. Each `RunItem` wraps a raw Responses API item and knows which agent produced it. Switch on `Kind`:

```go
for _, it := range res.NewItems {
	switch it.Kind {
	case agents.ItemMessage:
		fmt.Println("assistant:", it.Text())
	case agents.ItemToolCall:
		fmt.Println("tool call:", it.FunctionCall().Name)
	case agents.ItemToolCallOutput:
		fmt.Println("tool output:", it.Output)
	case agents.ItemHandoffCall, agents.ItemHandoffOutput:
		// the model requested / completed a handoff
	case agents.ItemReasoning:
		// reasoning trace from a reasoning model
	}
}
```

## Inputs for the next turn

For a completed run with manually threaded history, call `ToInputList`
and append the next user message.

```go
next, err := res.ToInputList()
if err != nil {
	return err
}
next = append(next, agents.InputItemsFromText("And why is that?")...)
res2, err := agents.RunSync(ctx, res.LastAgent, next, opts)
```

`ToInputList` combines `Input` with every item in `NewItems`. A handoff
filter can fold earlier items into `Input`, so concatenating them can repeat
history. With a [session](sessions.md), pass only the new message.

## Last agent

`LastAgent` is the agent that finished the run — useful after handoffs, e.g. to start the next user turn with the specialist that handled the last one.

## Usage

`res.Usage` is what the whole run cost: every model call, across handoffs, with a nested [agent-as-tool](multi_agent.md) run's usage folded in ([spec §2.8](../reference/spec.md#28-nested-agent-as-tool-attribution)).

```go
u := res.Usage
fmt.Printf("requests=%d input=%d output=%d total=%d cached=%d reasoning=%d\n",
	u.Requests, u.InputTokens, u.OutputTokens, u.TotalTokens,
	u.InputTokensDetails.CachedTokens, u.OutputTokensDetails.ReasoningTokens)
```

Each `res.RawResponses[i].Usage` is one model call's share; a tool-output item's `NestedUsage` is what that tool spent on model calls of its own, already inside `res.Usage`.

With a [session](sessions.md), one entry per response carries its `Usage`.
Include `Entry.NestedUsage` in the total to count nested runs too
([spec §2.7f](../reference/spec.md#27f-usage-attribution)).

**Mid-run**, the live accumulator is `RunContext.Usage` — parallel agent-as-tool calls fold into it concurrently, so read it through `Snapshot()`:

```go
budgetCheck := agents.NewTool("expensive_op", "…",
	func(ctx context.Context, tc *agents.ToolContext, args opArgs) (string, error) {
		if tc.RunContext.Usage.Snapshot().TotalTokens > 100_000 {
			return "", errors.New("token budget exceeded")
		}
		return run(args)
	})
```

Across runs, sum each result's `Usage` into an `agents.NewUsage()` with `Add` — every run owns a fresh accumulator. For raw per-call data, `RawResponses` carries each `ModelResponse` with its own `Usage`, `Status` and `IncompleteReason`.

## Errors

A run that fails after its loop started returns a `*agents.RunError` wrapping the cause. Its `Result` is the partial progress in the same `*RunResult` shape a finished run reports — `FinalOutput` is nil, everything else is what the run produced before failing:

```go
res, err := agents.RunSync(ctx, agent, input, opts)
if err != nil {
	if re, ok := errors.AsType[*agents.RunError](err); ok {
		log.Printf("failed after %d items, usage so far: %+v", len(re.Result.NewItems), re.Result.Usage)
	}
}
```

> Note: match concrete error types with `errors.As` (`*agents.MaxTurnsError`, `*agents.ModelBehaviorError`, …). Wrapped errors (e.g. from failed tools) are unwrapped automatically. The full list is in [Running agents](running_agents.md#errors).

## Interruptions and state

When a tool requires human approval, the run returns with `Interruptions` non-empty and `State` set instead of a final output. See [Human-in-the-loop](human_in_the_loop.md).
