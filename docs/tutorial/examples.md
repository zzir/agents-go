# Examples

Each example is a standalone `main` package in the SDK module. Run the
commands below from the repository root.

```bash
export OPENAI_API_KEY=sk-...
go run ./examples/hello
```

| Example | Shows |
|---|---|
| [`examples/hello`](../../examples/hello/main.go) | A provider, instructions and one `RunSync` call |
| [`examples/tools`](../../examples/tools/main.go) | A typed function tool that finishes the run and identifies itself in `TerminalTools` |
| [`examples/toolimage`](../../examples/toolimage/main.go) | A tool returning image content (`ToolOutputImage`) |
| [`examples/handoffs`](../../examples/handoffs/main.go) | A triage agent delegating to specialists with `HandoffTo` |
| [`examples/multiagent`](../../examples/multiagent/main.go) | Agent-as-tool orchestration: a manager keeps control while specialists run as nested runs |
| [`examples/guardrails`](../../examples/guardrails/main.go) | One `Guardrail` across three stages, plus a `Blocking` gate that trips before any tokens are spent |
| [`examples/streaming`](../../examples/streaming/main.go) | Ranging a `RunStream` |
| [`examples/hitl`](../../examples/hitl/main.go) | Pause, persist with a stable agent key, restore, approve or reject, and resume |
| [`examples/errorhandlers`](../../examples/errorhandlers/main.go) | `RunOptions.Exec.ErrorHandlers`: fallback final outputs for max-turns and invalid structured output |
| [`examples/logging`](../../examples/logging/main.go) | `LogConfig`: the SDK's own logging, and the separate `SensitiveData` switch |
| [`examples/testing`](../../examples/testing/main.go) | A scripted `Model`: test an agent with no API key — the tools run for real |
| [`examples/tracing`](../../examples/tracing/main.go) | The tracing pipeline: tracer → batch processor → console exporter, plus `TraceGroupID`/`TraceMetadata` |
| [`examples/fallback`](../../examples/fallback/main.go) | Retry + fallback model decorators, with `WithShouldFallback` classification |
| [`examples/chatcompletions`](../../examples/chatcompletions/main.go) | Stream a DeepSeek tool call and reply through [Chat Completions](../howto/models.md#chat-completions) |
| [`examples/toolstream`](../../examples/toolstream/main.go) | `ToolContext.Emit`: a running tool's progress on the stream, and why it is not the answer |
| [`examples/mcpprogress`](../../examples/mcpprogress/main.go) | Stream live progress from an in-memory MCP tool without an API key |
| [`examples/steering`](../../examples/steering/main.go) | Continue a run with `FollowUp` and inspect undelivered input with `Pending` |
| [`examples/branching`](../../examples/branching/main.go) | A session is a tree: branch from an earlier point without deleting the attempt |
| [`examples/projector`](../../examples/projector/main.go) | `session.Projector`: deciding what the model gets to read |
| [`examples/tasks`](../../examples/tasks/main.go) | Background sub-agents: spawn, the wake-up debt, and the parent woken with the result |
| [`examples/middleware`](../../examples/middleware/main.go) | Run middleware: `Approval` policy + evaluator-driven `Loop`, stacked |
| [`examples/planmode`](../../examples/planmode/main.go) | Plan mode + a local checklist tool: read-only exploration, a `submit_plan` approval pause, then execution in the same run |
| [`examples/runcompaction`](../../examples/runcompaction/main.go) | Run-level compaction: a `compaction.Strategy` folding tool results mid-run, at the turn boundary |
| [`examples/contextmanagement`](../../examples/contextmanagement/main.go) | The context levers: the budget notice, `history_search`/`history_read` over folded history, the model's own memory by scope, and a `new_context` reset |
| [`examples/conversations`](../../examples/conversations/main.go) | `openai.ConversationsSession`: history stored server-side via the Conversations API |
| [`examples/sandbox`](../../examples/sandbox/main.go) | An agent that writes and runs code in a local sandbox |
| [`examples/exec_background`](../../examples/exec_background/main.go) | Run a local shell command as a background task and report its result in a later turn |
| [`sandbox/docker/example`](../../sandbox/docker/example/main.go) | The Docker sandbox backend |
| [`examples/e2b`](../../examples/e2b/main.go) | The same coding agent inside an E2B-compatible cloud sandbox, with `OnSandboxID` and `Destroy` |
| [`sessions/example`](../../sessions/example/main.go) | SQLite-backed session persistence |
| [`skills/example`](../../skills/example/main.go) | Wiring `SKILL.md` skills into an agent |

## Extra setup

Run `go run ./examples/branching`, `go run ./examples/projector`,
`go run ./examples/mcpprogress` or
`go run ./examples/testing` without an API key. The last example also
includes tests (`go test ./examples/testing`).

Most other examples only need `OPENAI_API_KEY`. Check these exceptions.

- `examples/chatcompletions` — set `DEEPSEEK_API_KEY` and run `go run ./examples/chatcompletions`
- `examples/sandbox` and `examples/exec_background` run commands directly
  on the host with [no isolation](../howto/sandbox.md#local-development-only).
  The Python example also needs `python3`.
- `examples/e2b` — an E2B-compatible service: `E2B_API_KEY=... E2B_TEMPLATE_ID=base go run ./examples/e2b`
- `sandbox/docker/example` — start the Docker daemon and pull `python:3.12-slim` first.
- `skills/example` — change into `skills` so the program finds `./example/skills`.

```bash
go run ./sessions/example
go run ./sandbox/docker/example
(cd skills && go run ./example)
```
