# Architecture

The [workbench](#the-workbenchs-architecture) builds agents from stored
configuration and runs them through the same SDK you can embed in Go.
The [design spec](../reference/spec.md) defines the runner's behavior.

---

## The core type is a struct

`agents.Agent` holds instructions, tools, handoffs, guardrails and model
settings. Pass it to the runner with the input and run options.

```go
res, err := agents.RunSync(ctx, agent, "hello", agents.RunOptions{
    Model: agents.ModelOptions{Provider: provider},
})
```

`Agent.Clone()` makes a shallow copy. Replace shared slices, maps and
pointed-to values before changing them. To save configuration, store the
data needed to rebuild the agent. Its callbacks cannot be encoded as JSON.

---

## What a run passes through

```
Run(ctx, agent, input, opts)
  │
  ├─ input normalization ──────────── once, up front, so every middleware
  │                                    inspects the same item list
  ├─ middleware chain ─────────────── Loop, Approval, yours
  │
  └─ run loop ─── per turn ──────────┐
       ├─ budget / cancellation check │
       ├─ resolve model, instructions, tools, handoffs, output schema
       ├─ build model input ←──────── session projection (see below)
       ├─ input guardrails (first turn, blocking or concurrent)
       ├─ CALL THE MODEL ←─────────── retry / fallback / routing decorators
       ├─ classify output ─────────── message · tool call · handoff ·
       │                              reasoning · unknown (kept verbatim)
       ├─ execute side effects ────── tools concurrently, approval gate first
       ├─ persist ─────────────────── append entries for the turn
       └─ decide ──────────────────── continue · final output · interrupt
```

[`launch`](../../agents/run.go) connects fresh and resumed runs to one loop.
Ranging the single-use stream advances the run on the consumer's goroutine.
Stopping iteration stops the run. `RunSync` collects the stream internally
and uses blocking model calls ([spec §2.0](../reference/spec.md#20-entry-points)).

See [Running agents](../howto/running_agents.md) and [Streaming](../howto/streaming.md).

---

## Sessions are three layers

| Layer | Type | Knows about |
|---|---|---|
| Storage | `session.Storage` | Reading and writing entries. Nothing about meaning. |
| Semantics | `session.Session` (a struct, not an interface) | Turning entries into what the model reads. |
| Projection | `session.Projector` | Which entry kinds reach the model at all. |

Each item entry can carry its source, display, usage and diagnostics.
The session log is append-only.

- [Display updates](../reference/spec.md#25b-session-entries) take effect at read time.
- [Branches](../reference/spec.md#25d-sessions-are-trees) follow `ParentID` links, preserving earlier attempts.
- [Compaction checkpoints](../reference/spec.md#25f-compaction) shorten the model's context while keeping the original entries available.

See [Sessions](../howto/sessions.md) and
[Running agents](../howto/running_agents.md) for context management.

---

## Extension points

| Area | API | Use it to |
|---|---|---|
| Model backend | `Model`, `ModelProvider` | Talk to something other than the OpenAI Responses API |
| Model behavior | decorators: `NewRetryModel`, `NewFallbackModel`, `RouterProvider`, `NewStreamOnlyModel` | Add retry, failover, per-prefix routing or stream-only adaptation without touching the loop |
| Tools | `NewTool[Args, Result]` | Give the agent something to do. A tool is a `*Tool` **struct**, not an interface — every tool executes locally |
| Tool behavior | fields on `Tool` | Set approval, timeout, guardrails or error handling |
| Run behavior | `RunMiddleware` | Wrap a whole run: logging, approval policy, retry-the-run |
| Storage | `session.Storage` (+ optional `session.CompactionAware`) | Persist entries anywhere |
| Context shaping | `Compactor` (+ optional `CompactionCheckpointer`) | Decide what history the model sees when it gets long |
| Safety | `Guardrail` | Inspect input, output, tool arguments or tool results — one value can cover several stages |
| Observability | `tracing.NewTracer`, `tracing.Processor` | Record and export traces and spans |
| Execution | `sandbox.Sandbox` | Run commands on a local, container or cloud backend |

**The tool seam is a struct on purpose.** A capability is a field, so a
variant of someone else's tool is `cp := *tool` and nothing can hide a
capability behind a wrapper — [spec.md §2.7c](../reference/spec.md#27c-tool-capabilities-are-fields)
states the rule, [decisions §5.4](decisions.md#54-tools-are-concrete-structs)
the reasoning.

---

## Packages

Package paths are relative to `github.com/zzir/agents-go`. See the
[published runner API](https://pkg.go.dev/github.com/zzir/agents-go/agents)
for signatures.

| Package | What it is |
|---|---|
| `agents` | Agents, runner, tools, guardrails, approvals and model decorators |
| `agents/session`, `agents/compaction` | Session entries, storage contracts, projection and compaction strategies |
| `agents/middleware` | Approval and evaluation loops |
| `agents/tasks` | Background work, retries, continuations and parent notifications |
| `agents/history`, `agents/memory` | The model's history search and memory tools |
| `models/openai` | Responses provider and [Chat Completions adapter](../howto/models.md#chat-completions), both using `openai-go` v4 |
| `models/modelkit` | Shared model adapter toolkit and `conformancetest` suite |
| `tracing` | Traces, spans, processors and exporters |
| `sandbox` | `Sandbox` interface, `CodeTool`, `apply_patch` and the local backend |
| `sandbox/docker` | Docker sandbox backend for local and remote daemons |
| `sandbox/e2b` | E2B-compatible cloud backend over HTTP |
| `sandbox/sandboxtest` | Conformance suite for `Sandbox` backends |
| `agents/session/sessiontest` | Conformance suites for `session.Storage` and `session.Repo` |
| `mcp` | Model Context Protocol client |
| `sessions` | SQLite/PostgreSQL session store using Bun. The workbench [keeps its own store](decisions.md#5120-the-workbench-stores-sessions-itself). |
| `skills` | Agent Skills (`SKILL.md`) parser |

The core is one `agents/` package: tool callbacks reference `RunContext` and
the `Model` interface references `Tool`, so a split into `tools/`, `outputs/`
and `models/` would form an import cycle. Providers and backends live in
their own packages. For example, the runner depends on the `agents.MCPServer`
interface, so importing `agents` alone does not pull in the MCP client.

The Responses WebSocket transport is not implemented
([scope §3](scope.md#3-capabilities-deliberately-not-provided)).

---

## Module boundaries

The repository has [two Go modules](decisions.md#57-one-module-for-the-sdk-and-one-for-the-workbench).

| Module | Contents | Build and test scope |
|---|---|---|
| `github.com/zzir/agents-go` | The SDK packages above and all [examples](../tutorial/examples.md) | Run `go test -race ./...` from the root. |
| `github.com/zzir/agents-go/cmd/agents-server` | The workbench, including its embedded UI | Run `make build` and `go test -race ./...` in `cmd/agents-server`. |

The workbench requires the SDK and uses `replace github.com/zzir/agents-go => ../..`
to build from the same checkout. CI tests each module with `GOWORK=off`. An
optional local `go.work` needs only `.` and `./cmd/agents-server` in its `use` block.

`scripts/release-prep.sh` updates the SDK version in the workbench's `go.mod`.
One root tag (`vX.Y.Z`) versions the SDK and triggers the workbench release.
Historical submodule tags remain available for older consumers. See
[upgrading from separate SDK modules](../tutorial/quickstart.md#upgrading-from-separate-sdk-modules)
to move to the root module.

---

## Where behavior is decided

See the [SDK spec](../reference/spec.md) and [workbench rules](workbench-invariants.md)
for behavior, [design decisions](decisions.md) for trade-offs, and
[scope](scope.md) for boundaries. [Upstream reviews](upstream_watch.md)
track ideas from other projects.

## The workbench's architecture

Everything above is the SDK. `agents-server` — the workbench that runs on top of
it — composes as follows. The rules its handlers and panels must obey are in
[workbench design invariants](workbench-invariants.md).

```
cmd/agents-server/
├── main.go                     entry point
├── cmd/root.go                 CLI flags, start-up and shutdown ordering
├── cmd/config.go               the process configuration: flags and their env fallbacks, checked before anything opens
├── cmd/wire.go                 the composition root: stores → bridge → handlers → auth → server
├── internal/
│   ├── server/                 Gin engine, routing, WS upgrade + heartbeat
│   │   ├── auth.go             bearer middleware (AuthFunc), the auth-exempt list
│   │   ├── ratelimit.go        per-IP budgets; AuthGuard (failed-credential budget)
│   │   ├── audit.go            the audit middleware (successful mutating requests)
│   │   ├── server.go           engine setup, body cap, CSP, static SPA
│   │   └── ws.go               WS upgrade + heartbeat
│   ├── authn/                  who is calling: token mode, OAuth (PKCE) login, PATs
│   ├── secrets/                AES-256-GCM box that seals stored credentials
│   ├── handler/                HTTP handlers (one file per resource)
│   │   ├── authz.go            the authorization rules as route gates (decisions §5.29)
│   │   └── conn_registry.go    per-owner WebSocket broadcast bus
│   ├── bridge/                 the runner and what it orchestrates
│   │   ├── agent.go            assemble a full agent from DB config
│   │   ├── runner.go           stream execution, resume after approval
│   │   ├── stream_bridge.go    SDK stream events → protocol envelopes
│   │   ├── run_hub.go          per-run event hub (buffering, seq resume, status)
│   │   ├── approvals.go        HITL approval persistence & resolution
│   │   ├── retention.go        the maintenance loops: approval reaper, trace/audit/token/wake-up pruning
│   │   └── ...                 tasks, workflows, triggers, tracing, provider resolve
│   ├── im/                     Slack connection lifecycle, ordered drain, run launch and settlement
│   │   ├── slack/              Socket Mode and Web API transport
│   │   ├── audience/           destination checks and verified message history
│   │   ├── participation/      ordinary channel candidates and bounded decisions
│   │   ├── followup/           one-time task preparation and source checks
│   │   ├── review/             approval cards, private previews and status text
│   │   └── delivery/           file delivery, receipts and reconciliation
│   ├── mcpservers/             live MCP connections behind stored configs; the MCP OAuth flow
│   ├── providers/              the registry of model-provider backends; the ChatGPT login
│   ├── sandboxes/              live sandbox instances behind stored configs; exec_command trust
│   ├── guardrails/             stored + built-in guardrail definitions → SDK guardrails
│   ├── attachments/            image attachments: the S3 client (SigV4, three operations) and the upload reaper
│   ├── settings/               the settings registry and the typed reader
│   ├── logging/                structured logging + context propagation
│   ├── cmd/openapi/            finish media, security and schema constraints after swag
│   ├── docs/                   generated OpenAPI 3.1 document, swagger.yaml (make openapi)
│   ├── store/                  data layer (bun ORM; SQLite or PostgreSQL; the tables are listed under Database in docs/howto/workbench-deploy.md)
│   ├── protocol/               wire types — WS messages, REST error envelope, the audit record
│   └── web/                    embedded SPA static files
```

### REST generation and trust boundaries

The server builds one [OpenAPI document](../reference/protocol.md#openapi)
from handler annotations, DTOs and `internal/cmd/openapi`. The embedded
document is the input to Hey API. The browser's `src/lib/api.ts` maps
domain inputs to named operations. `src/lib/api/transport.ts` binds each
request to a login and checks the account again before publishing data.
An obsolete response cannot supply credentials to another account or
sign out a newer login. Lint confines generated operations and clients
to the adapter. Mutation callers pass the original row for review.

For multipart uploads, workspace archives and Playground streaming, the
adapter handles the browser boundary, blob or stream itself. It uses the
same authentication and error handling. The Playground reader checks
each frame and requires a complete terminal response. Run events and interactive approvals
use the separately maintained [WebSocket contract](../reference/protocol.md#websocket-protocol).
Job state is opaque JSON until a workflow reader validates its step graph.
Model input items, provider output and tool schemas also retain open JSON.

Handlers check visibility before [reviewed writes](../reference/protocol.md#reviewed-configuration-writes).
Stores compare the original resource and any set precondition while holding
the write lock. Runtime synchronization follows commit. See
[decision 5.211](decisions.md#5211-generate-the-browser-client-from-the-served-rest-contract).

### Request flow

1. For a chat session, WebSocket `run.create` and REST
   `POST /api/v1/sessions/:id/runs` both call `Runner.StartRun`. The hub
   reserves the session and the run continues even if the client disconnects.
2. [`buildForRun`](../../cmd/agents-server/internal/bridge/agent.go) assembles
   the agent from stored configuration. The bridge ranges the stream from
   `agents.Run` and publishes events to the hub.
3. WebSocket and SSE subscribers can resume by sequence number within the
   hub's replay buffer. The SDK saves completed turns to the session.
4. A tool approval pauses the run. The bridge saves the pause across restarts.
   Once the required decisions arrive over REST or WebSocket, the bridge
   resumes the run under the same ID. See the [protocol](../reference/protocol.md).

### Slack in the workbench

[`newBridge`](../../cmd/agents-server/cmd/wire.go) calls `im.Attach` once
before recovery. The service implements [`bridge.IMRuntime`](../../cmd/agents-server/internal/bridge/im_run.go)
for live access checks, uploads, follow-ups, relay stops and delivery.
The bridge derives each segment's IM policy from its stored session,
including after a restart. Ordinary chat segments skip IM settlement.

Personal Slack MCP follows the ordinary workbench tool path. The bridge
excludes private servers and the Slack MCP host from every IM run.

The [IM → Agents](../howto/workbench-im-slack.md#create-and-share-an-im-agent)
page combines behavior and Slack settings. The API keeps them separate.
`handler/im_definition.go` uses the same private and global access checks
as workflows. `store/im_connection.go` copies a reviewed revision into a
disabled connection. It keeps the agent ID, so each run checks the current
agent and owner. Only the connection has Slack credentials, access lists
and tool grants. Each thread has a session. The bridge limits IM memory
to that session and its channel or DM, plus connection-wide IM agent
files in channels. The `agent/` tool mount resolves to `im_agent` by
connection ID in IM and to ordinary agent files elsewhere.

`im.Service` runs an outbound Socket Mode connection and an ordered drain
per bot installation. It owns cancellation, concurrency limits and the
receipt cursor. The workflow packages under `im/` never import the service.
They use the concrete store for persisted state and `im/slack` for Slack
I/O. The bridge owns model calls, run reservations and approval resolution.

DMs and mentions enter the direct request path. For ordinary channel text,
`im/participation` checks eligibility and asks `bridge/im_participation.go`
for a bounded, tool-free decision. A positive decision rejoins the ordered
drain. Classification, replies and scheduled follow-ups use `im/audience`
to check access and filter Slack history. Narrowing an audience separates
affected conversations and chat memory from future turns.

The bridge reserves the same hub slot as workbench input and builds the
restricted agent from session provenance. For a Slack destination,
`bridge/im_reply.go` adds a terminal `reply_to_chat` tool and separates its
checked answer from the workbench transcript. Before the hub releases the
session, `im/settlement.go` records the outcome and planned posts together
or defers [the same segment for retry](decisions.md#5129b-retry-the-local-im-outcome-for-one-execution-segment).
Settlement wakes the drain, which rechecks access before sending.
`im/delivery` handles file uploads and records receipts. At startup,
`store.IMStore.RecoverIM` marks interrupted posts uncertain and resets uploads
that never reached sharing. Once connected, the drain checks Slack for
evidence of uncertain sends without reposting them.

For automatic replies in active channels, `bridge/im_memory.go` replaces
the built-in memory mutations with proposals. `store/im_memory_proposal.go`
checks delivery receipts before exposing a review and consumes the
decision atomically with any write. This queue is independent of paused
runs and never reserves the hub slot. With private review enabled,
`store/im_memory_card.go` queues one DM after confirmed delivery.
`im/approval.go` checks the reviewer and source with Slack. The workbench
and Slack share one transactional decision and the same card update queue.
For direct requests, `store/im_request_status.go` ties thread updates to
the pause and its receipts. `im/review` builds the cards, private previews,
status edits and safety notices.

The trigger scheduler shares its clock and catch-up rules with IM.
Each firing has its own execution record. A first receipt publishes
the hidden session for a new root. `bridge/im_followup.go` checks the task
excerpt and any explicit channel request. `im/followup` verifies the
requester and source thread and prepares an existing session's input.
`im/schedule.go` claims that tick inside the hub reservation so a busy
thread keeps its pending work. A one-time channel post uses a fresh root
while retaining the source thread for access checks.
`store/im_followup_request.go` ties cancellation to the requester,
schedule and delivery receipt.
`bridge/im_schedule.go` arms a timer for each pending deadline. A fixed
reminder uses `bridge/im_reminder.go` to invoke just the terminal reply
through the runner. Dynamic tasks use the configured agent.
Task wake-ups carry their originating IM run through
the existing waker. Local session instructions use a separate queue and
reserve through the same hub. See [the Slack guide](../howto/workbench-im-slack.md).
