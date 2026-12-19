# Architecture

How the pieces compose, and where you can get in between them.

The other pages explain each capability on its own. This one is about the
shape: what a run passes through, which types are the seams, and why the
boundaries fall where they do. [spec.md](../reference/spec.md) is the authority on
behavior — where the two disagree, spec.md is right.

---

## The core type is a struct

`agents.Agent` is a plain struct, not an interface. It holds instructions,
tools, handoffs, guardrails and model settings; it has no `Run` method.
Everything happens in the **runner**, which takes an agent as data.

That is what makes an agent cheap to build per request, safe to copy and
modify, and trivial to serialize into a config. It also means there is exactly
one run loop to reason about, rather than one per agent implementation.

```go
res, err := agents.RunSync(ctx, agent, "hello", agents.RunOptions{
    Model: agents.ModelOptions{Provider: provider},
})
```

---

## What a run passes through

```
Run(ctx, agent, input, opts)
  │
  ├─ input normalization ──────────── once, up front, so every middleware
  │                                    inspects the same item list
  ├─ middleware chain ─────────────── Loop, Approval, Plan, yours
  │
  └─ run loop ─── per turn ──────────┐
       ├─ budget / cancellation check │
       ├─ resolve model, instructions, tools, handoffs, output schema
       ├─ build model input ←──────── session projection (see below)
       ├─ input guardrails (first turn, concurrent with the model call)
       ├─ CALL THE MODEL ←─────────── retry / fallback / routing decorators
       ├─ classify output ─────────── message · tool call · handoff ·
       │                              reasoning · unknown (kept verbatim)
       ├─ execute side effects ────── tools concurrently, approval gate first
       ├─ persist ─────────────────── append entries for the turn
       └─ decide ──────────────────── continue · final output · interrupt
```

Two properties to know before building on it: a run executes on the
consumer's goroutine (ranging the stream advances the loop; abandoning it
stops the run), and streaming and blocking are one loop, so a change to run
semantics is written once — [spec §2.0](../reference/spec.md#20-entry-points)
holds both.

See [Running agents](../howto/running_agents.md) and [Streaming](../howto/streaming.md).

---

## Sessions are three layers

This is the part most worth understanding, because it is where the SDK differs
most from a naive "list of messages".

| Layer | Type | Knows about |
|---|---|---|
| Storage | `session.Storage` | Reading and writing entries. Nothing about meaning. |
| Semantics | `session.Session` (a struct, not an interface) | Turning entries into what the model reads. |
| Projection | `session.Projector` | Which entry kinds reach the model at all. |

A session stores **entries**, not bare items: the item plus who produced it
(`Source`), what it looks like to a person (`Display`), what it cost
(`Usage`), what went wrong (`Diagnostics`), and its place in the tree
(`ParentID`). Three consequences, each an invariant of its own: entries are
append-only, a late-settling display being a new update entry folded in at
read time ([spec §2.5b](../reference/spec.md#25b-session-entries)); a branch is
a fold, walked from parent links, so an abandoned attempt stays recorded
([§2.5d](../reference/spec.md#25d-sessions-are-trees)); and compaction appends a
checkpoint the projection renders up front while the folded entries stay
([§2.5f](../reference/spec.md#25f-compaction)).

See [Sessions](../howto/sessions.md) and
[Running agents](../howto/running_agents.md) for context management.

---

## Extension points

Everything below is an interface you can implement. Nothing else in the SDK is
meant to be replaced.

| Seam | Interface | Use it to |
|---|---|---|
| Model backend | `Model`, `ModelProvider` | Talk to something other than the OpenAI Responses API |
| Model behavior | decorators: `NewRetryModel`, `NewFallbackModel`, `RouterProvider`, `NewStreamOnlyModel` | Add retry, failover, per-prefix routing or stream-only adaptation without touching the loop |
| Tools | `NewTool[Args, Result]` | Give the agent something to do. A tool is a `*Tool` **struct**, not an interface — every tool executes locally |
| Tool behavior | fields on `Tool` | Add approval, a timeout, guardrails, sequencing — set the field, or copy the struct for a tool you did not build |
| Run behavior | `RunMiddleware` | Wrap a whole run: logging, approval policy, retry-the-run |
| Storage | `session.Storage` (+ optional `session.CompactionAware`) | Persist entries anywhere |
| Context shaping | `Compactor` (+ optional `CompactionCheckpointer`) | Decide what history the model sees when it gets long |
| Safety | `Guardrail` | Inspect input, output, tool arguments or tool results — one value can cover several stages |
| Observability | `Tracer`, `Processor` | Send spans somewhere |
| Execution | `Sandbox` | Run model-generated commands under isolation |

**The tool seam is a struct on purpose.** A capability is a field, so a
variant of someone else's tool is `cp := *tool` and nothing can hide a
capability behind a wrapper — [spec.md §2.7c](../reference/spec.md#27c-tool-capabilities-are-fields)
states the rule, [decisions §5.4](decisions.md#54-a-tool-is-a-struct-not-an-interface)
the reasoning.

---

## Packages

Core module path: `github.com/zzir/agents-go`. The repository is a Go
workspace of eight modules; the table names each import path and, where it is
its own module, the heavy dependency that makes it one. Signatures live on
[pkg.go.dev](https://pkg.go.dev/github.com/zzir/agents-go).

| Package | Module | What it is |
|---|---|---|
| `agents` | root | Core: agents, runner, tools, guardrails, sessions, HITL, tracing hooks; `agents/history` and `agents/memory` are the model's own history search and memory tools |
| `models/openai` | root | OpenAI Responses API model provider (built on `openai-go` v3) |
| `models/modelkit` | root | Dependency-free toolkit for model adapters + `conformancetest` golden matrix |
| `tracing` | root | Traces, spans, processors and exporters |
| `sandbox` | root | `Sandbox` interface + `CodeTool` + `apply_patch` + the local backend (three backends in all: local, `sandbox/docker`, `sandbox/e2b`; each hosts persistent shells and terminals) |
| `sandbox/e2b` | root | E2B-compatible cloud backend (HTTP only, so it needs no module) |
| `sandbox/sandboxtest` | root | conformance suite every `Sandbox` backend runs against |
| `agents/session/sessiontest` | root | conformance suites every `session.Storage` and `session.Repo` run against |
| `mcp` | own — modelcontextprotocol/go-sdk and the seven indirect requirements it brought | Model Context Protocol client |
| `models/anthropic` | own — anthropic-sdk-go | Anthropic Messages API backend (translated to Responses) |
| `sandbox/docker` | own — the Docker client, x/crypto/ssh for remote daemons | Docker sandbox backend |
| `sessions` | own — the SQL drivers | SQLite/PostgreSQL session store (uptrace/bun); the workbench keeps its own ([decisions §5.120](decisions.md#5120-the-workbench-stores-sessions-itself)) |
| `skills` | own — the YAML parser | Agent Skills (`SKILL.md`) parser |
| `cmd/agents-server` | own — a web application, not a library | the workbench: web app (REST + WS + embedded UI) over the SDK |
| `examples/anthropic` | own — the same anthropic-sdk-go dep | an example program |

The core is one `agents/` package: tool callbacks reference `RunContext` and
the `Model` interface references `Tool`, so a split into `tools/`, `outputs/`
and `models/` would form an import cycle. Provider, storage and tracing
implementations live in subpackages that import `agents`; MCP does the same
from a nested module, so its go-sdk dependency stays out of the core.

The Responses WebSocket transport is not implemented
([scope §3](scope.md#3-capabilities-deliberately-not-provided)).

---

## Module boundaries

**A submodule exists only to keep a heavy dependency out of the core**
([decisions §5.7](decisions.md#57-a-submodule-exists-only-to-keep-a-heavy-dependency-out-of-the-core)).
Anything dependency-free stays in the root module, no matter how peripheral
it feels — `models/modelkit` is the standing example: shared adapter
plumbing, stdlib-only, so it lives in root. The table above says which
dependency earned each module. Tracing is vendor-neutral for the same reason
([decisions §5.6b](decisions.md#56b-tracing-stays-vendor-neutral-otel-export-is-the-consumers-job)).

CI builds each module standalone with `GOWORK=off`, so a workspace-only fix
cannot hide a missing `go.mod` require.

A release tags the library modules in lockstep with the root: one commit
carries `vX.Y.Z` and a `<dir>/vX.Y.Z` tag for each, so a consumer pins them
all to one version. A person pushes `vX.Y.Z` alone; the release workflow
creates the `<dir>/vX.Y.Z` tags on that commit
(`scripts/release-prep.sh --tag-modules`). `cmd/agents-server` and
`examples/anthropic` are built from the repository and carry no tag.
`scripts/modules.sh` is the list.

---

## Where behavior is decided

- **[spec.md](../reference/spec.md)** — the invariants: what is always true.
  When something is not covered there, the rule is: decide, implement, and add
  the invariant in the same change.
- **[decisions.md](decisions.md)** — why each one went the way it did. Read the
  reason before reopening a decision.
- **[scope.md](scope.md)** — what the project deliberately does not do.
- **[upstream_watch.md](upstream_watch.md)** — what has been reviewed from the
  Python SDK, and what was declined. There is no obligation to match it.

---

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
│   ├── mcpservers/             live MCP connections behind stored configs; the MCP OAuth flow
│   ├── providers/              the registry of model-provider backends; the ChatGPT login
│   ├── sandboxes/              live sandbox instances behind stored configs; exec_command trust
│   ├── guardrails/             stored + built-in guardrail definitions → SDK guardrails
│   ├── attachments/            image attachments: the S3 client (SigV4, three operations) and the upload reaper
│   ├── settings/               the settings registry and the typed reader
│   ├── logging/                structured logging + context propagation
│   ├── docs/                   generated OpenAPI 3.1 document, swagger.yaml (make openapi)
│   ├── store/                  data layer (bun ORM; SQLite or PostgreSQL; the tables are listed under Database in docs/howto/workbench-deploy.md)
│   ├── protocol/               wire types — WS messages, REST error envelope, the audit record
│   └── web/                    embedded SPA static files
```

### Request flow

1. A client starts a run — `run.create` over WebSocket or `POST /sessions/:id/runs`
   over REST. Both call `runner.StartRun`, which registers the run in the shared
   run hub and executes it in the background, independent of the caller's
   connection.
2. The runner loads config from the database and calls `BuildFullAgent` to
   assemble the agent with its provider, MCP tools, sandbox, guardrails,
   memories, and hooks, then calls the SDK's `agents.Run()` to execute.
3. Streaming events are published to the hub, which fans them out to every
   subscriber (WebSocket connections and SSE streams) and buffers them for replay
   so a reconnecting client can resume from a sequence number.
4. If a tool requires approval, the run pauses and the pending approval is
   persisted; it resumes on `approve`/`reject` (over either transport) and
   survives a server restart.
5. History is persisted per turn as the run progresses — a cancelled or failed
   run keeps every completed turn — and the session title is generated in
   parallel with the first run rather than after it.

### Slack in the workbench

`internal/im` runs an outbound Socket Mode connection and an ordered drain
per installation. `im/slack` owns the wire format. The SQL store keeps
installation versions, thread bindings, inbox receipts, runs and physical
posts. The bridge reserves the same hub slot as workbench input and builds
the restricted agent from session provenance. An outcome wakes the drain.
Recovery reconciles approvals and uncertain deliveries before reopening
connections. The trigger scheduler shares its clock and catch-up rules
with IM. Each firing has its own execution record. A first receipt publishes
the hidden session. Task wake-ups carry their originating IM run through
the existing waker. Local session instructions use a separate queue and
reserve through the same hub. See [the Slack guide](../howto/workbench-im-slack.md).
