# Streaming

`agents.Run` returns a run as a **stream** plus a control handle. Nothing
executes until the stream is ranged.

```go
stream, ctrl := agents.Run(ctx, agent, "Tell me 5 jokes.", agents.RunOptions{Model: agents.ModelOptions{Provider: provider}})

var res *agents.RunResult
for event, err := range stream {
	if err != nil {
		log.Fatal(err) // terminal error; iteration stops
	}
	switch ev := event.(type) {
	case *agents.RawResponsesStreamEvent:
		// Both providers expose the same Responses events.
		if ev.Data.Type == agents.EventResponseOutputTextDelta {
			fmt.Print(ev.Data.AsResponseOutputTextDelta().Delta)
		}
	case *agents.RunItemStreamEvent:
		fmt.Printf("\n[%s]\n", ev.Item.Kind) // e.g. message_output, tool_call, tool_call_output
	case *agents.AgentUpdatedStreamEvent:
		fmt.Printf("\n[now talking to %s]\n", ev.NewAgent.Name)
	case *agents.RunCompletedEvent:
		res = ev.Result // the finished run, delivered as the last event
	}
}
_ = ctrl
```

`RunStream` is an `iter.Seq2[StreamEvent, error]` — Go's range-over-func
is the whole streaming API.

For the result and nothing else, use `RunSync`:

```go
res, err := agents.RunSync(ctx, agent, "Tell me 5 jokes.", opts)
```

`RunSync` calls the model without streaming. If you already have an unused
stream, `stream.Collect()` consumes it and returns the result. Streams are
**single-use**. A second range, including `Collect()` after a `break`,
returns a `*UserError` ([spec §2.0](../reference/spec.md#20-entry-points)).

## The run happens on your goroutine

Ranging the stream advances the run. A `break` or early `return` stops it
mid-turn. To finish the turn first, use
[`StopAfterTurn`](#controlling-a-live-run).

Slow consumers slow the run. To feed several browsers at different speeds,
use [`Fanout`](#fanning-out-to-many-consumers).

## Event types

### Raw response events

`*RawResponsesStreamEvent` carries Responses events for token-level UI
streaming. The Responses provider passes them through. The
[Chat Completions adapter](models.md#chat-completions) translates chunks
into the same events, including text, reasoning and function arguments.
Streaming runs and resumes emit these events for new model calls.

For Chat tools, the adapter buffers name fragments until arguments start
or the choice finishes. An added item is provisional. Wait for completion
before acting on it. Conflicting response IDs, a provider error or caller
cancellation can still stop a streamed choice after its final argument.

### Run item events and agent events

`*RunItemStreamEvent` fires when an item is **complete** (a full message, a tool
call, a tool result) — the right granularity for "Fetching the weather…"-style
progress, ignoring per-token noise. Branch on `Item.Kind`: `ItemMessage`,
`ItemToolCall`, `ItemToolCallOutput`, `ItemHandoffCall`, `ItemHandoffOutput`,
`ItemReasoning`, `ItemInjectedInput` or `ItemUnknown`.

A handoff surfaces **twice**, as an `ItemToolCall` and then as an
`ItemHandoffCall`: the model called a tool, and that tool was a handoff. The
tool-call wrapper carries `Item.IsHandoff = true`, so a consumer rendering
tool calls can drop or badge it without keeping a list of every handoff tool
name.

`*AgentUpdatedStreamEvent` fires once for the starting agent, then on each
handoff.

### Tool progress events

`*ToolProgressEvent` is a partial result pushed by a running tool via
[`ToolContext.Emit`](tools.md#streaming-partial-results) — tool name, call id
and a partial `ToolResult`. Key on `CallID`, since several tools stream at once;
progress never reaches the model and stops the moment the tool returns, so a
card can switch from "running" to the final result without guessing.

### The persistence event

`*ItemsPersistedEvent` reports that every item the stream showed before it is
now in the session. It fires at each persist boundary that leaves nothing
behind — the user-input save ahead of the first model call, the per-turn
save, a handoff, the final save — so a consumer
buffering streamed content against a crash can drop what the event just
guaranteed. The implication is one-way: no event does not mean nothing
persisted (a run without a session never emits it, and a save that held back
an interruption's pending calls stays silent).

### The completion event

`*RunCompletedEvent` is terminal and carries the finished `*RunResult`. It is
emitted exactly once, last, on a run that ends without error — which is how a
stream carries its result, and why there is no separate call to forget.

## Controlling a live run

`RunControl` is safe to use from another goroutine, including before you start
ranging.

- `ctrl.StopAfterTurn()` requests a **graceful** stop: the in-flight turn
  finishes — tool calls and session save included — and the run then stops
  cleanly before the next turn, with no error; `FinalOutput` is nil unless
  that turn itself produced the final output, and input the run had not yet
  consumed stays in `Pending()`. **This is the one that leaves the session
  consistent**: breaking out of the range loop stops mid-turn, and cancelling
  the context does the same, harder.
- `ctrl.Steer(...)`, `ctrl.NextTurn(...)` and `ctrl.FollowUp(...)` share one
  queue in arrival order. For when each kind of input is consumed, see
  [Steering a run in flight](running_agents.md#steering-a-run-in-flight).

An agent can take several turns between `AgentUpdatedStreamEvent`s. Use
`opts.Exec.MaxTurns` for a hard turn limit or inspect `tr.Turn` in the
[turn hook](running_agents.md#the-turn-hook) to stop at a save point.

## Semantics

- A failing run ends with a non-nil error from the iterator and emits **no**
  `RunCompletedEvent`. There is nowhere else to look — the error cannot reach
  one place and be lost from another.
- Everything else works as in `RunSync`: sessions are saved per turn, guardrails
  fire, tracing records the same spans. Input guardrails race the first model
  call in both entry points; set `Blocking: true` to gate instead
  ([Guardrails](guardrails.md)).
- A run can pause for [tool approval](human_in_the_loop.md); `agents.ResumeRun`
  returns a stream of its own that picks up with the approved tools' outputs.

## Fanning out to many consumers

One run, several consumers reading at different speeds — use `agents.Fanout`. It
buffers per subscriber, so a slow one cannot stall the run or its peers, and it
**reports** what it had to drop rather than dropping silently:

```go
f := agents.NewFanout[agents.StreamEvent](agents.FanoutOptions{Replay: 512, Subscriber: 512})
sub, cancel := f.Subscribe(0)
defer cancel()

go func() {
	defer f.Close()
	for ev, err := range stream {
		if err != nil {
			log.Printf("run failed: %v", err)
			return
		}
		f.Publish(ev)
	}
}()

for item, err := range sub {
	var gap *agents.GapError
	if errors.As(err, &gap) {
		log.Printf("missed %d events after %d", gap.Dropped, gap.LastGood)
		if item.Seq == 0 {
			continue // No event accompanies a final gap or a cursor reset.
		}
	}
	render(item.Value)
}
```

Subscribe before starting the producer. Once `Close` runs, new subscribers
receive an empty stream. An existing subscriber drains its buffer and
receives any [final gap](../reference/spec.md#211-event-fan-out).
