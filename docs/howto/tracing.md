# Tracing

Tracing is opt-in. Pass a tracer in `RunOptions.Observe.Tracer` and
choose where to export the data. Review [sensitive data](#sensitive-data)
before sending spans outside your process.

```go
import "github.com/zzir/agents-go/tracing"

exporter := tracing.NewConsoleExporter(os.Stderr)
processor := tracing.NewBatchProcessor(exporter, tracing.BatchProcessorOptions{})
defer processor.Shutdown(context.Background())

tracer := tracing.NewTracer(processor)

res, err := agents.RunSync(ctx, agent, input, agents.RunOptions{
	Model: agents.ModelOptions{Provider: provider},
	Observe: agents.ObserveOptions{Tracer: tracer},
})
```

## What gets recorded

Dispatch on `Span.Type`. For recorded fields, see
[span coverage](../reference/spec.md#211e-span-coverage).

| Span | Type | What to look for |
|---|---|---|
| `agent:<name>` | `SpanTypeAgent` | Why the agent stopped or handed off |
| `generation:<name>` | `SpanTypeGeneration` | Model, usage, request and response IDs, status and fallback |
| `function:<tool>` | `SpanTypeFunction` | Tool call ID and execution errors |
| `handoff:<tool>` | `SpanTypeHandoff` | Destination agent |
| `guardrail:<stage>` | `SpanTypeGuardrail` | Each guardrail's name and action in that stage |
| `compaction` | `SpanTypeCompaction` | Item counts before and after the pass, or its error |
| `model_retry` | `SpanTypeModelRetry` | Zero-duration marker under a generation |
| `mcp.list_tools`, `mcp.call_tool` | `SpanTypeMCP` | One logical operation, including cache hits, pagination or retries |
| `sandbox.exec`, `sandbox.apply_patch` | `SpanTypeSandbox` | Command or patch execution |

A run-level compactor gets a span even when its output is unchanged.
Self-compacting storage calls `CompactionArgs.StartSpan` when it does work.
A failure before that call still gets a span.

Nested agents join the parent's trace under the invoking tool. A top-level
resume starts a new trace. The runner closes it before yielding the final
event or error. Set `Observe.TraceGroupID` and `Observe.TraceMetadata` before
the run to group traces without racing the exporter.

## Sensitive data

By default a generation span captures the SDK request before provider
translation. It includes instructions, filtered input, tools, handoffs,
model settings, output schema, conversation IDs and output when present.
Streaming adds time to first token. On failure, `output` holds completed
items and `partial_text` joins all received output text deltas. Function spans include
arguments and results. Handoff spans include arguments.

SDK settings omit `Extra*` fields in JSON. The workbench also stores
`extra_body` for [Replay](../reference/protocol.md#playground--apiv1playground).
To omit sensitive payloads, set `IncludeSensitiveData` explicitly.

```go
opts.Observe = agents.ObserveOptions{
	Tracer:               tracer,
	IncludeSensitiveData: new(false),
}
res, err := agents.RunSync(ctx, agent, input, opts)
```

Names, timing, errors, `response_id` and `call_id` remain visible. Review
custom attributes separately. [Logging](logging.md) has its own switch.

## Pipeline

`tracing.NewTracer(proc)` sends lifecycle events to a processor. A nil
tracer or processor does nothing. `NewBatchProcessor` exports traces at
start and spans at finish. Its defaults are `MaxBatchSize: 128`,
`FlushInterval: 5s` and `MaxQueueSize: 8192`. Check `Dropped()` for overflow
and **call `Shutdown(ctx)` before exit** to flush.

Use `ConsoleExporter` for local inspection, `CollectingExporter` for tests
or `FuncExporter` for a custom destination.

```go
// Anything that takes a batch is an exporter.
exporter := tracing.FuncExporter(func(items []tracing.Item) {
	for _, it := range items {
		_ = it // ship it wherever you like
	}
})
```

For [custom export](../explanation/decisions.md#56b-applications-choose-their-trace-exporter),
IDs use `trace_` plus 32 hex digits and `span_` plus 16. Group by trace ID
to connect multiple agent spans. The SDK has no built-in HTTP exporter.

## Custom processors

Implement the four callbacks on [`tracing.Processor`](https://pkg.go.dev/github.com/zzir/agents-go/tracing#Processor).
Calls can overlap across tools and guardrails. Protect shared state and
flush any buffered items yourself.

## Instrumenting your own code

Pass the current context to `StartSpanFrom` to nest work under the current
model or tool invocation. It returns a no-op handle when tracing is off.

```go
func (m *myModel) Respond(ctx context.Context, req agents.ModelRequest) (*agents.ModelResponse, error) {
	span, ctx := tracing.StartSpanFrom(ctx, "cache.lookup", "cache", nil)
	defer span.Finish()
	…
}
```
