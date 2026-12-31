# agents-go docs

Start with the **workbench** to run and inspect agents in a browser, or
use the **Go SDK** to embed the runner in your own program.
These pages describe the code in this checkout. For a released version,
select its Git tag before reading the docs.

## Tutorial — learn by doing

| Start here | What you'll do |
|---|---|
| [Running the workbench](tutorial/workbench.md) | Start the binary, chat with an agent and inspect a run |
| [SDK quickstart](tutorial/quickstart.md) | Build and run your first agent in Go |
| [Examples](tutorial/examples.md) | Run a sample and check which keys or services it needs |

## How-to — solve one problem

| Area | Pages |
|---|---|
| Workbench features | [Manage settings in chat](howto/workbench-management.md) · [System Agents](tutorial/workbench.md#configure-system-agents) · [Generation evaluation](howto/generation-evaluation.md) · [Reviewer evaluation](howto/review-evaluation.md) · [Memory files](howto/workbench-memory.md) · [Image input](howto/attachments.md) · [Workflows](howto/workflows.md) · [Slack](howto/workbench-im-slack.md) · [IM agents](howto/workbench-im-slack.md#create-and-share-an-im-agent) · [Response modes](howto/workbench-im-slack.md#choose-when-to-reply) · [Personal Slack MCP](howto/workbench-im-slack.md#connect-personal-slack-mcp) |
| Workbench administration | [Deployment](howto/workbench-deploy.md) · [Authentication](howto/workbench-auth.md) · [MCP OAuth troubleshooting](howto/mcp-oauth-troubleshooting.md) |
| Core | [Agents](howto/agents.md) · [Running agents](howto/running_agents.md) · [Results](howto/results.md) |
| Tools | [Tools](howto/tools.md) — an argument struct becomes the JSON schema, an agent becomes a tool · [MCP](howto/mcp.md) · [Sandbox agents](howto/sandbox.md) · [Skills](howto/skills.md) |
| Orchestration | [Agent orchestration](howto/multi_agent.md) · [Handoffs](howto/handoffs.md) · [Background tasks](howto/tasks.md) |
| Safety | [Guardrails](howto/guardrails.md) · [Human-in-the-loop](howto/human_in_the_loop.md) — a paused run serializes to JSON and resumes in another process |
| State | [Sessions](howto/sessions.md) — memory, SQLite/Postgres, or the provider's own store |
| Streaming | [Streaming](howto/streaming.md) — a run is a range-able iterator you can steer mid-flight |
| Models | [Models](howto/models.md) — Responses, [Chat Completions](howto/models.md#chat-completions), settings, retry and fallback |
| Observability | [Tracing](howto/tracing.md) · [Logging and diagnostics](howto/logging.md) |
| Testing | [Testing your agents](howto/testing.md) — scripted models, no API key |

## Reference — look something up

| Page | What it covers |
|---|---|
| [Design spec](reference/spec.md) | SDK behavior and [defaults](reference/spec.md#4-reference-behavior-you-can-rely-on) |
| [Go API](https://pkg.go.dev/github.com/zzir/agents-go/agents) | Exported types and functions in the published `agents` package |
| [Workbench API](reference/protocol.md) | REST endpoints and WebSocket messages |
| [Configuration](reference/configuration.md) | The workbench's flags, environment variables and runtime settings |

## Explanation — understand why

| Page | What it covers |
|---|---|
| [Architecture](explanation/architecture.md) | How the SDK and workbench modules fit together and where to extend the SDK |
| [Design decisions](explanation/decisions.md) | Current choices and trade-offs by topic, with links to the rules |
| [Scope](explanation/scope.md) | What this is, what it deliberately is not, and the roadmap |
| [Differences from the Python SDK](explanation/migration_from_python.md) | For readers arriving from `openai-agents-python` |
| [Upstream watch](explanation/upstream_watch.md) | What was reviewed from the Python SDK, ported or declined |
| [Workbench design invariants](explanation/workbench-invariants.md) | Numbered rules for the UI, server and storage, grouped by topic |
