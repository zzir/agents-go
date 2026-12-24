# Design decisions

Decisions that have been discussed and settled, each with the reason it is what
it is. **Read the rationale before reopening one.** The section numbers are
permanent addresses — code comments cite them as `decisions §5.29`, so a number
is never reused or renumbered; a retired decision keeps its heading as a
tombstone.

Every entry has one shape: **Decision**, **Rejected** (each alternative and the
one reason it lost), **Cost accepted**, and — when the rules the decision
produced live elsewhere — a closing `Rules:` line naming the
[spec](../reference/spec.md) section or the [workbench
invariant](workbench-invariants.md) that holds them. What the project
deliberately does not do lives in [scope](scope.md).

---

## 5. Recorded design decisions

**A decision is only as good as the reason recorded under it.** Entries whose
stated reason is a citation of another codebase rather than a property of this
one get marked **🔁 reason under review**: the decision stands, but it may not
be closed by citation — re-deciding one means replacing the citation with a
reason that stands on its own, or changing the decision, and dropping the mark
in the same change. Every entry below currently carries its own reason.

### 5.1 Handoffs stay; graph orchestration does not replace them

**Decision.** A handoff is "switch agent at runtime"; a graph is "declare the
topology up front". They solve different problems, and a handoff's
`InputFilter` and history folding need a lot of glue in a graph model.

**Rejected.** Graph orchestration as the multi-agent primitive — if it ever
arrives it layers *above* handoffs, for task orchestration, not agent switching.

Rules: spec §2.4; the non-goal is [scope §1.2](scope.md#12-non-goals).

### 5.2 Names describe the thing, and renames are batched

Retired as a ledger 2026-09-04; the renames rode the v0.3.0 window and live in
the release notes. What survives: a name earns a rename only when it
misdescribes or breaks a Go rule, never to "look less like Python", and a
rename is a breaking change batched into one window (§5.8) — an openai-go
major, if one comes, rides in it (§5.5b).

### 5.3 `Instructions` is a func type

**Decision.** `Instructions` is a **func type**: `StaticInstructions` covers
the fixed case, `WrapInstructions` composes, and nil handling is the runner's
job behind unexported entry points. Prompt text lives in `Instructions` alone.

**Rejected.** Single-method interfaces with `...Func` adapters — a plug point
nothing ever plugged into; a single-method injection point is a func type
unless a second method is in sight (so `tasks.AgentResolver`, `Launcher`,
`Stopper` and `WakeGuard` are funcs; `tasks.Store`, multi-method, stays an
interface). A stored-`Prompt` half — retired with OpenAI's shutdown of
reusable prompts.

**Cost accepted.** A program that bound a stored prompt pastes its text into
`Instructions`; variables become string formatting on the caller's side.

### 5.4 A tool is a struct, not an interface

**Decision.** `*Tool` is the tool type; there is no `Tool` interface. That is
how the "no hosted tools" line ([scope §1.2](scope.md#12-non-goals)) is
enforced: nothing to implement. The fields are exported, so a variant is a copy.

**Rejected.** A sealed interface with an unexported marker method — it closed
the kind just as well, but invited a wrapper hierarchy for optional behavior,
which then needed a lookup protocol to be usable.

Rules: spec §2.7c.

### 5.5 Internal item types are Responses wire types

**Decision.** Zero conversion, zero information loss — reasoning ids,
`encrypted_content` and strict schemas all survive round-trips.

**Cost accepted.** Non-LLM entries need a `session.Entry` wrapper to have
somewhere to live, and the coupling in §5.5b.

### 5.5b The wire types couple our compatibility to openai-go's

**Decision.** `InputItem` and friends are **type aliases of `openai-go/v4`
union types**, so an openai-go major bump breaks this whole API and is the
merge window for every shelved break (§5.8). Within a major we track the
latest openai-go release and review its changelog.

**Rejected.** Wrapping the wire types behind our own structs — it costs the
round-trip fidelity §5.5 exists for, plus a conversion layer chasing every
Responses API addition forever. Holding a low floor behind a compat shim — the
fixes it skipped never reached users (an SSE keep-alive failed every stream
from a server that sends one), and the skipped changes piled up.

**Cost accepted.** A bump raises every consumer's floor, and a minor that
retypes a field (v3.54 retyped a function_call_output's `CallID`) is a source
break, so a bump ships in a minor (§5.8); behavior a bump takes away is restored
in the adapter (spec §2.15), never by pinning. CI tests the dependency
selected by the module files. Review compatibility when upgrading so
an upstream release cannot change the result of an unrelated PR.

### 5.6 Background work runs in-process, not in isolated processes

**Decision.** Background sub-agents ("tasks") run as nested runs inside the
same process, each with its own hidden session, reporting back by injecting a
notification into the parent session.

**Rejected.** One supervised OS process per session over a line protocol — it
buys crash isolation and independent working directories at the cost of IPC,
serialization and a second lifecycle; nested runs already give independent
sessions and configuration, and the isolation is not worth the machinery at
this scale.

**Cost accepted.** A process exit — a crash or an OOM kill — ends every task
in flight with it.

Rules: spec §2.13.

### 5.6b Tracing stays vendor-neutral; OTel export is the consumer's job

**Decision.** The core `tracing` package has no dependencies: a span is a flat
record with OTel-width string ids and a `Data` map, and export is a
consumer-side `tracing.Processor`.

**Rejected.** Emitting OTel spans from the core — a heavy, fast-moving
dependency in every consumer's build for a feature most do not use. An
in-repo exporter submodule — zero consumers, since the workbench reads spans
through its own store (§5.23).

**Cost accepted.** An exporter that groups by trace must carry workflow
metadata across an N-handoff run's N+1 parentless spans itself.

Rules: spec §2.11e; [Tracing](../howto/tracing.md).

### 5.7 One module for the SDK and one for the workbench

**Decision.** All SDK packages and examples share the root module and one
release tag. The workbench in `cmd/agents-server` has its own module. This
also resolves the question about `skills` formerly tracked in spec §6.2.

**Rejected.** Separate modules for optional backends duplicated version
pins, tags and CI steps for libraries that always shipped together. A single
module for the entire repository would make SDK-wide builds depend on the
workbench's generated frontend assets.

**Cost accepted.** The SDK's `go.mod` includes optional backend requirements
that can affect dependency version selection. Go builds only the packages
an application uses. Consumers of the former submodules must [remove old
requirements](../tutorial/quickstart.md#upgrading-from-separate-sdk-modules).

See [Architecture](architecture.md#module-boundaries).

### 5.8 Public API compatibility begins at v1.0.0

**Decision.** Before v1.0.0 a release may break exported identifiers; a break
bumps the minor and a patch carries only fixes and additions, and breaks are
batched into as few releases as the work allows, each recorded in the release
notes with the old spelling beside the new.

**Rejected.** A deprecation cycle before v1.0.0 — promised once and not kept
through the structural collapses; a rule nobody follows teaches the reader
this document describes intentions, and the cycle begins when the API stops
finding its shape. Letting a patch break — `go get -u=patch` is the one
upgrade Go users treat as safe.

**Cost accepted.** A fix that needs a break waits for the next minor or ships
as one. `scripts/release-check.sh` and `release.yml` refuse a breaking patch —
after the module proxy has it, so the patch is retracted and the minor tagged
on the same commit. A constant's changed value passes.

### 5.9 A parent-linked checkpoint chain for execution state is declined

**Decision.** No second history structure beside the session tree: the tree IS
the parent chain (spec §2.5d), `RunState` serializes the one state that cannot
be rebuilt — the pause awaiting approval — and per-turn persistence plus
repair (spec §2.5h) bound crash loss to the in-flight turn.

**Rejected.** A parent-linked checkpoint per superstep, browsable as a tree
(agent-framework-go's design) — it needs one because its session is a key-value
bag with no other history; here the net gain is deterministic replay, not worth
a second structure with its own consistency rules. The repair deciding which
dangling calls to redo — stored history holds a tool NAME and only the caller
knows the agent, so `RecoveryPolicy.RetrySafe` is the caller's.

**Cost accepted.** No time-travel debugger. Revisit only with a concrete replay
need, and then a checkpoint is a session ENTRY kind (a trimmed `RunState`,
projected to nothing), a deterministic execution mode comes first, and the
payload is trimmed — a per-turn copy of every raw response grows quadratically.

### 5.10 Non-Responses backends adapt at the model boundary

**Decision.** Responses (§5.5) is the canonical format. Each adapter translates
requests and results inside its package. `models/modelkit` holds common
helpers and the conformance suite every adapter runs.

**Rejected.** A second canonical format or a neutral abstraction would lose
Responses semantics such as reasoning IDs, encrypted content and strict
schemas when passing data between the runner, sessions and tools.

**Cost accepted.** Each adapter implements the translation and rejects
unsupported request features explicitly.

See [spec §2.15](../reference/spec.md#215-the-model-adapter-contract) and
[§5.142](#5142-chat-completions-is-an-explicit-adapter).

### 5.11 Construction errors split by data provenance

**Decision.** A constructor whose failure can only be a programmer error
**panics** (`NewTool`, `OutputType`: a schema derived from a Go type is
deterministic per type); one whose input is runtime data **returns an error**.

**Rejected.** Returning an error from a type-derived constructor — the failure
is a bug any test surfaces at once (the `regexp.MustCompile` precedent), and
the error return would cost chaining inside `Agent{...}` literals. Returning a
tool that errors on every invocation, surfaced by the runner before the first
model call — it deferred a deterministic bug to runtime and cost a field plus
a runner check. A `NonStrict()` method relaxing a tool after it is built — the
strict schema is generated during construction, so it cannot rescue a type
strict mode cannot express, and it rewrites a schema and validator a copy of
the tool shares; hence the twins `NewToolNonStrict` / `OutputTypeNonStrict`.

Rules: spec §2.7h, §4 (strict schemas).

### 5.12 One user-context entry point

**Decision.** `RunOptions.Context` is the only way user data enters a run;
every run wraps it in a fresh `RunContext`. Nested runs share the parent's
`Context` value with fresh accumulators, and cross-run usage totals are sums
over each `RunResult.Usage`.

**Rejected.** A field to inject a pre-built `RunContext` — two fields for one
concept, and a run owning its `RunContext` outright is what the guarantee "a
run's accumulators start empty" rests on.

### 5.13 AgentToolConfig configures the tool, ModifyRunOptions the run

**Decision.** `AgentToolConfig` holds only what has no `RunOptions` counterpart
— the tool's name, description, visibility, approval gate, error rendering and
output extraction; everything about the nested run itself goes through the
single `ModifyRunOptions` channel. The input shape is fixed (§5.110).

**Rejected.** Mirror fields (`MaxTurns`, `Session`, `ConversationID`) — each
was a second spelling of a `RunOptions` field, and the escape hatch's
existence proved the dedicated-field approach could never be complete.

**Cost accepted.** A `ConversationID` set via `ModifyRunOptions` is cleared
when a paused nested run resumes; the serialized state already carries the
conversation.

### 5.14 Sandbox file tools share exec's path view

**Decision.** The file operations resolve paths with shell semantics,
identical to `exec_command`: the isolation boundary is the sandbox, not the
working directory — exec already reaches the whole filesystem, and the model
echoes the absolute paths it learns from exec output into the file tools.

**Rejected.** A workdir-rooted "virtual chroot" — absolute paths got re-joined
under `WorkDir` and read as "not found". Docker's archive API (`docker cp`)
for persistent containers — it cannot see a tmpfs mount, so a file exec had
just written to `/tmp` read back as absent. An interface over the docker
backend's three file dispatches — never chosen dynamically, it would hide
which one runs without removing a branch.

**Cost accepted.** Docker bind-mount mode is the one exception: its file
operations run on the host side of the mount, confined to `HostDir` via
`os.Root` (spec §2.7t).

Rules: spec §2.7t.

### 5.15 Streaming-only backends adapt with a Model decorator

**Decision.** A backend that refuses non-streaming requests, such as the
ChatGPT Codex backend, is adapted by `NewStreamOnlyModel` /
`NewStreamOnlyProvider`, composed innermost
so retry, fallback and routing see a severed stream as an ordinary `Respond`
error.

**Rejected.** Forcing `"stream": true` as an HTTP middleware — it hands an SSE
body to a caller that parses a JSON response; the request shape and the
response parser must switch together, which only the model boundary sees.

**Cost accepted.** The assembled response carries no `RequestID`, and a
length-truncated `response.incomplete` counts as arrived, not failed — the
same as the runner's streaming path.

Rules: spec §2.15.

### 5.16 A severed stream retries only before output, with the preamble held back

**Decision.** `NewRetryModel` and `NewFallbackModel` may replace a broken
streaming attempt only while nothing the model **generated** has been
delivered; lifecycle preamble and terminal-failure events carry nothing
generated, so they are buffered rather than delivered.

**Rejected.** Retrying after output — a delivered event commits the consumer
to a response a second attempt then duplicates. Committing on the preamble —
`response.created` arrives the moment the connection opens, making every
severed stream unretryable. Treating a clean EOF at an event boundary as a
finish — accurate but unretryable; the runner keeps that check only as the
last line of defense. Failing a call on a transport error AFTER the terminal
event — a complete, valid result thrown away over a connection with nothing
left to say.

**Cost accepted.** A `response.incomplete` commits, so a retry never rescues
one; every decorator that saw a post-commit error records it, so a nested
chain accounts for one break once per layer.

Rules: spec §2.7e.

---

### 5.17 The session layer is its own package

**Decision.** `agents/session` owns stored history and never imports the
runner; the one upward need, `EntryFromRunItem`, stays in agents. The value
types both layers share (`Source`, `ItemDisplay`, `RequestUsage`,
`Diagnostic`, `ErrorCode`) live in session, **aliased** in agents under the same names.

**Rejected.** Aliasing session-only names into agents — code that works with
stored history imports the package that owns it. Renaming an alias — the
compile error, the godoc and the reflected name then disagree with the code.
Dropping the `session.Session` stutter — the concept IS the package, as with
`context.Context`. Deriving `ErrorCode`s in session — `CodeOf` and `Classify`
read error types that are agents'. Reading history in a row's own time-ordered
key (a UUIDv7) — a clock can step back; `Seq` is the only order.

Rules: spec §2.5c, §2.5e2.

### 5.18 A RunState decodes across a version window, and the window is earned

**Decision.** `RunStateFromJSON` accepts a window of schema minors: a pause
waits on a human, the process may be redeployed meanwhile, and refusing the
state afterwards strands the run for a reason the user had no part in. The
floor is 4 — `"1.3"` was stamped on two incompatible payloads.

**Rejected.** Strict version equality — the field-by-field fallbacks were cost
with no payer, and an equality gate destroys states an additive bump resumes
fine. A retroactive window — a reinterpreted field decodes *successfully* with
its meaning dropped, worse than a refusal, since the caller is told the resume
is faithful. A side channel for a host's pause-scoped state — a build-time
transform (`middleware.Plan`) returns fresh state on rebuild, so what it knew
rides `RunState.Extra` with the pause instead.

Rules: spec §2.1 (`RunStateVersionSupported` is the consumer's gate).

### 5.18b Overflow retries survive approval pauses

**Decision.** Record the number of retries spent in `RunState`. Schema 1.10
adds the optional `overflow_retries` field and keeps the 1.4 floor. The
caller still chooses the recovery policy on resume.

**Rejected.** A fresh counter on every resume lets repeated approvals
multiply the retry budget. Storing the remaining allowance would tie a
resume to the old policy. Counting model responses would miss overflows
because failed calls produce no response.

**Cost accepted.** An older pause has no count to restore, so it may allow
extra retries after the upgrade. Rejecting those pauses would strand runs
already waiting for approval.

See [spec §2.5g](../reference/spec.md#25g-context-overflow) and §5.18.

### 5.19 A named container is adopted only against a configuration fingerprint

Revised 2026-08-24 with derived container names (§5.28).

**Decision.** A persistent docker sandbox adopts a container holding its name
only on a matching ownership label and fingerprint; ours with another
fingerprint is **replaced**, since with `KeepOnClose` every config edit would
otherwise strand its old container on the derived name forever.

**Rejected.** Matching on image + mount alone — a container created under a
laxer policy (network on, root, no limits) passed both checks and silently
served a config that no longer allows any of it.

Rules: spec §2.7n.

### 5.20 A shared connection is not a caller's to cancel

**Decision.** A request rides the connection's context, and the caller's
cancellation is honored by returning from the wait: the session is shared by
every run on that server, the context belongs to one. Generalized, **a
resource shared between runs is never handed a single run's cancellation**.

**Rejected.** Issuing each request on the caller's context — the go-sdk's
streamable HTTP transport fails the whole CONNECTION when one request is
cancelled mid-flight (a `sync.Once` closing its failure gate), so one person
stopping one run was observed failing five background tasks across two
conversations, each blamed on its own agent's server.

**Cost accepted.** One in-flight request outlives its caller, bounded by the
connection's lifetime and a request ceiling generous enough to fire only on a
request that is already lost.

Rules: spec §2.16.

### 5.21 A dead shared connection repairs itself, and the redial never repeats a tool call

**Decision.** The go-sdk re-establishes nothing (it only resumes an interrupted
SSE stream), so the connection owns its recovery, in place for every holder;
the redial repeats only idempotent work, because a dead line cannot say whether
the server ran a tool, and running a write twice is worse than reporting it once.
A `tools/list` that finds the line dead inside the redial cooldown waits for the
throttled heal: the death is being repaired, and a run failed on a stale error
costs more than three seconds. The cooldown backs off while connections keep
dying young, because a server that accepts and drops is a dial loop at any
fixed rate. The death and every redial's outcome are logged, because the error
a caller sees is the connection's death, never why healing failed. The wait is
the caller's and the dial the connection's (§5.20): a caller whose context ends
leaves, and the dial completes for whoever asks next.

**Rejected.** Reconnecting without `Redial` — only the configuration's owner
can rebuild a transport (an `*exec.Cmd` is spent once; an endpoint needs its
headers, proxy and OAuth handler). Waiting in the tool-call path too — a tool
call is never repeated by the redial, so its caller gains nothing by waiting.

**Cost accepted.** Recovery is opt-in; without `Redial` the failure is reported.
A `tools/list` inside the cooldown takes up to the base cooldown longer to
fail; a server in backoff is retried minutes apart.

Rules: spec §2.16.

### 5.21b An MCP retry waits on the transport, never on an answer

**Decision.** A retry answers a transport failure, never an answer the server
sent (the same bytes earn the same refusal), and a `tools/call` only when the
dial failed, the one failure proving the request never left; the capped,
jittered delay keeps a shared server out of lockstep and lets `-1` be a real setting.

**Rejected.** Sharing the model layer's `RetryPolicy` — its `DefaultRetryIf`
(retry everything but cancellation) is exactly the policy that made an
infinite MCP retry indistinguishable from a hang. An uncapped exponent — a
one-second base sleeps half an hour by the twelfth attempt. Retrying a call on
the tool's `readOnlyHint` — an outside claim (§5.53).

**Cost accepted.** A call the server never received because the connection
died after the dial is not retried either; the model hears about it and decides.

Rules: spec §2.16.

### 5.22 Retry policy lives in one layer

**Decision.** The one retry layer for a model call is `NewRetryModel` —
provider-agnostic, classifiable (`RetryIf`), observable (a span per attempt) —
so the providers build their clients with `WithMaxRetries(0)`;
`modelkit.RetryableError` is the classifier each adapter wraps, `agents.DefaultRetryIf` the coarser SDK-level default.

**Rejected.** Letting both layers retry — the official clients' default two
attempts and `NewRetryModel` compose multiplicatively, and neither can see the
other. Clamping a `Retry-After` longer than `MaxDelay` to the cap — a wait the
caller capped below what the server asked for is a signal to stop. Treating
`DeadlineExceeded` as fatal — it is usually the attempt's own budget, the
hung-request case retrying exists for, and a caller's deadline stops the next
wait anyway. Letting the status outrank an explicit `X-Should-Retry` — the
server knows whether THIS failure is transient, and only its two exact values
carry meaning. Treating `io.ErrUnexpectedEOF` as fatal — a gateway severing an
SSE stream arrives as a plain io error, not a `net.Error`.

Rules: spec §2.16.

### 5.23 Zero-consumer surface was cut to the workbench's actual needs

Retired 2026-08 as a ledger of cuts (`tracing/otel`, `filesession`,
`tools/bravesearch`, `cmd/verify`, MCP serve) under the standing rule that a
zero-consumer feature is removed, not kept. What survives: `internal/agentstest`
is test infrastructure, not API — testing against the SDK means implementing
`agents.Model` — and docs sync inside the change that moved the code.

### 5.24 The workbench has no provider routes

Decided 2026-08-24.

**Decision.** An agent names its provider (`provider_id`), full stop;
cross-provider mixing inside one run is `fallback_models`, per agent and visible
in its config. `RouterProvider` stays as SDK API for embedders; the workbench
never builds one.

**Rejected.** A global prefix→provider table (`provider_routes`) — two
selector surfaces for one decision, and the global one silently overrode the
agent's; a future need for shared endpoint selection belongs on the provider rows.

### 5.25 The workbench speaks one MCP transport: streamable HTTP

Decided 2026-08-24.

**Decision.** `McpServerConfig` carries no transport discriminator: `Config` IS
an `HTTPMcpConfig`, and a stdio-only server joins through a stdio→HTTP proxy the
operator runs outside the workbench's authority. The SDK's `mcp` package still
speaks stdio — an embedder passing `&mcpsdk.CommandTransport{…}` to
`NewWithTransport` (§5.116) is making their own trust decision.

**Rejected.** Stored stdio servers — arbitrary command execution on the host as
the server's process user behind one admin write, and the blocker for ever
letting non-admins configure MCP; a sandboxed variant is a new decision argued
here first.

Rules: [MCP servers](../reference/protocol.md#mcp-servers--apiv1mcp-servers).

### 5.26 A skill is one SKILL.md document

Decided 2026-08-24, a deliberate narrowing of the Agent Skills format.

**Decision.** A skill is the SKILL.md document alone — no bundled `scripts/`,
`references/` or `assets/` — living in the workbench's database like every
other configuration entity. The SDK's `skills` package provides storage-free
primitives (`Parse`, `RenderIndex`), and activation is a `read_skill` tool the caller
provides.

**Rejected.** The full format's file trees — they force skills onto a
filesystem, and a path-based reader needs an os.Root confinement the document
model does not. Per-skill file storage, ever — a skill needing an artifact
inlines it or instructs the model to fetch it.

**Cost accepted.** A skill that instructs the model to run bundled scripts
does not get them; references to a repo's other files dangle, and the model
writes its own code in the sandbox. Import URLs are member-supplied outbound
requests with no SSRF defense — §5.29's accepted risk.

Rules: [Skills](../reference/protocol.md#skills--apiv1skills) in the wire surface.

### 5.27 The workbench's sandbox is Docker, and SSH is how a remote daemon is reached

Decided 2026-08-24; revised 2026-08-28, see §5.36.

**Decision.** A workbench sandbox is a Docker container or, since §5.34, an
E2B-compatible one; for Docker what varies is WHERE (`host` empty, `ssh://`,
`tcp://`), and SSH lives on inside `sandbox/docker` as a TRANSPORT — a pure-Go
dialer to the remote `docker.sock` over one shared, self-healing connection.

**Rejected.** A `local` sandbox type — host execution behind one admin write
and one approval, and the reason a web terminal had to be special-cased off;
`sandbox.LocalSandbox` stays for embedders and tests, never offered by the server.
A generic `ssh` sandbox — a login user's full privileges, no limits, on a
machine the server merely had credentials to; raw remote exec is
x/crypto/ssh, the value here is the sandboxing SSH never provided. A remote
docker CLI or a local ssh binary as the transport — the server shells out to
nothing. Healing a rejected channel open — it arrives on a healthy transport,
and reconnecting would sever every terminal multiplexed on the same client.

**Cost accepted.** An isolation need beyond containers (VMs, gVisor) is a new
backend decision argued here first — gVisor is already reachable via
`runtime: runsc`. Do not reintroduce a host-exec or raw remote-exec type.

Rules: workbench invariant 45 (only a sandbox's identity freezes); invariant 27
(a session binds a workspace);
[Sandboxes](../reference/protocol.md#sandboxes--apiv1sandboxes).

### 5.28 A workspace is the unit of working storage, and containers are per workspace

Decided 2026-08-24; revised 2026-08-25 (§5.29), 2026-08-28 (§5.33, §5.36),
2026-08-29 (deletion contracts in SQL), 2026-11-05 (named workspace, §5.98)
and 2026-11-10 (one shape for both dialects).

**Decision.** A **workspace** is one user's working tree on one sandbox, keyed by
id and never by a typed path, with one persistent container per workspace —
derived-named so restarts re-adopt (§5.19), kept stopped so installed packages
survive idle. The affinity is deliberate: a tree that could "move" between
daemons would silently be two sets of files.

**Rejected.** A free-form working directory per session — it made "which tree
did that command touch?" a question with a surprising answer. Cascading a
sandbox delete onto its workspaces — a workspace delete reclaims storage, so the
cascade would destroy working trees as a side effect of removing a machine.
Workspaces behind the admin gate — they are the first PERSONAL configuration
entity, scoped in the handlers; an admin MANAGES the plane (§5.29).

**Cost accepted.** Deletion and binding contracts settle in one transaction
that locks the parent row first — sound on SQLite only while its pool is one
connection (`NewSQLiteDB`). Sessions, forks and tasks on one workspace share its
tree; a regenerate or fork rewinds the transcript, not the files.

Rules: workbench invariant 27 (binding, fences, locks); the operational
surface, the terminal's ownership rule included, is
[Workspaces](../reference/protocol.md#workspaces--apiv1workspaces).

---

### 5.29 Configuration is scoped per row: private to its owner or global

Decided 2026-08-24; owner semantics revised 2026-08-25, listing order
2026-08-31.

**Decision.** Configuration rows carry two independent columns — `scope` decides
**who sees** a row, `owner_id` **who wrote** it, permanent across every flip —
and the write matrix follows: publishing is the admin's alone, because
publishing to every member is the review point and the reviewing role does it;
unpublishing is the admin's or the author's, and the row returns to its author,
who never left it.

**Rejected.** Admin edits on private rows — a config an admin could silently
rewrite under a member's name would blur whose credentials and instructions a
run carries. A per-row ACL — one team, one trust boundary. A same-scope flip
as a no-op — a flip is defined FROM the other scope only, so two racing
demotes cannot both flip a row. A transfer that skips validation — a config
that answers 204 and then fails every run is the state a save already rejects.
A global holder referencing private rows — promoting it would publish a config
whose parts most members cannot see. Listings ordered by scope — on the
permanent `owner_id`, only a transfer ever reorders a row.

**Cost accepted.** A member's published row stays theirs to change after the
admin approved it. Member-supplied URLs (MCP endpoints, provider base URLs,
skill imports) get **no private-network/SSRF defense**: one team, one trust
boundary, and egress control is applied outside the server.

Rules: workbench invariant 42 (the in-write re-check); the matrix, the reference
rule and list ordering are in [the wire
surface](../reference/protocol.md#authorization).

---

### 5.30 A credential lives on the row that spends it — no global fallback keys

Retired 2026-08-24 as a ledger of removed settings (`openai_api_key`,
`anthropic_api_key`, `brave_api_key`, `github_token`). What survives: a key
any keyless row inherits is the ambient authority §5.29 removed — a provider
row carries its own key or runs keyless, an agent naming no provider fails its
pre-flight, and settings' only secret is attachment storage's own S3 key.

---

### 5.31 A skill's identity carries its repository; a repo publishes as one group

Decided 2026-08-25, refining §5.29 for skills alone.

**Decision.** The repository is part of a skill's name, materialized as
`repo_label` on the row, and **a repo group is one scope and one owner**,
moved per `(source_repo, owner_id)` in one statement, every operation naming its group.

**Rejected.** Searching for a plausible group instead of naming it — an admin
holding a private copy of a repository somebody else published would refresh
their own copy believing they synced the published one. Keying uniqueness on the
raw source URL — two URLs can reduce to one label, and a duplicate qualified
name makes `read_skill`'s answer a coin flip. Merging on a transfer into an
owner who already holds a group for that repository — that is how a mixed-scope
pile forms, and the unique indexes cannot see it because they partition BY
scope. A persisted aggregate root for the group — the invariant needs one
consistent instant, not a table; only the write needs serializing.

**Cost accepted.** The author of a published repo can add global skills by
pushing upstream and syncing, without a second admin act — accepted on the
one-team trust boundary (§5.29). The same repo imported by two people is two
groups whose qualified names collide and resolve own-over-global.

Rules: [Skills](../reference/protocol.md#skills--apiv1skills) in the wire surface.

### 5.32 A workspace's environment is write-only, like every other credential here

Decided 2026-08-26.

**Decision.** A workspace's environment is sealed at rest, masked in every
response, replaceable but never readable back; names stay plaintext so one
variable can be rewritten alone and the audit log stays answerable, and the
seal's AAD is the workspace id, so a ciphertext moved to another workspace is not a
decryption oracle.

**Rejected.** A per-entry "secret" flag masking only marked values — it would
make this the ONE credential surface whose visibility is a per-item choice,
against provider keys, MCP secrets, SSH passwords and trigger secrets, all
unconditionally write-only; and a forgotten flag writes a token to a readable
field silently, a failure with no upper bound.

**Cost accepted.** Confirming that `TZ` says what you think takes one `env` in
the terminal the workbench offers — the honest place, since the environment is
readable to everything in that container anyway; sealing defends the database
and the screen, never hides a value from the model, and the UI says so.

Rules: workbench invariant 27 (the environment is content, not identity).

### 5.33 Storage is a volume the delete destroys

Decided 2026-08-28. The target/template split this entry introduced was
reversed the same week — §5.36 holds what replaced it. What stands:

**Decision.** The runtime generation lives only on the WORKSPACE, bumped by
every content change to its sandbox, so the instance cache, the terminal
fences and `RetireWorkspace` watch one thing; Docker storage is a volume the
workspace delete destroys, since a volume nobody has a listing for is an unbounded leak.

**Rejected.** The local daemon's bind mount (`--workspace`, the `DOCKER_HOST`
guard, the operator uid:gid default) — that default kept the container unable
to install a package into itself. A per-owner "scratch" workspace for unbound
runs — it made "which tree did that command touch?" surprising. A sandbox
generation beside the workspace generation — two maps that must not reach each
other's rows. A second binding column beside `workspace_id` — a workspace pins its
machine, so it could only disagree.

**Cost accepted.** The tree is no longer a directory on the operator's
machine; `docker cp` and the export route are how it comes out. A workbench
container runs as root unless the sandbox names a user (overriding spec
§2.7o's image-user default), with all capabilities dropped: the container is
the isolation boundary.

Rules: workbench invariant 27;
[Workspaces](../reference/protocol.md#workspaces--apiv1workspaces).

### 5.34 One E2B-compatible backend, written here, not one backend per cloud

Decided 2026-08-28; verified against E2B's cloud, Alibaba Cloud Function Compute
and Bailian.

**Decision.** The second backend is **one backend that speaks the E2B API**,
written here — five REST calls and a ~150-line Connect codec on the standard
library — configured by a row naming the service (`api_url`, `domain`,
`api_key`, `headers`), with no `flavor` discriminator.

**Rejected.** One backend per cloud — the services differ in four fields. An
auth-scheme switch (`X-API-Key` vs `Authorization: Bearer`) instead of
`headers` — Bailian wants both at once, and `headers` is the E2B SDK's own
parameter. `/timeout` for the extension — Bailian lacks it, and its 404 would
read as a dead sandbox. A community Go SDK, or a protobuf toolchain with
generated stubs — two module dependencies for six messages. A metadata query
to find a sandbox — a filter syntax the compatible services do not document
identically; the id is recorded before use instead, since an unrecorded
sandbox is billed compute nobody will ever stop. A keepalive goroutine — the
extension rides the control call the operation already forces.

**Cost accepted.** The hand-written codec is checked against a fake and a
probe, not a schema. A terminal idle past one full lease can lose its sandbox.
Pausing on Function Compute is gated behind a per-function feature, and the
client passes the service's refusal through verbatim. A service those four
fields cannot express is a new decision, not a switch to grow.

Rules: spec §2.7u; [Sandboxes](../reference/protocol.md#sandboxes--apiv1sandboxes);
the services' rendering quirks live on the code that absorbs them (`sandbox/e2b`).

### 5.35 A port preview is a gateway with a grant, not a published port (retired)

Retired 2026-08-31. Was a grant-token reverse proxy from a sandbox port to the
browser (`sandbox.PortForwarder`/`PortDialer`, `ports`). Because the compose
topology publishes on the daemon host's loopback, unreachable from a
containerized server. No browser ships: an agent installs one in a sandbox
with network on, or an operator bakes one into an image. See §5.70.

### 5.36 A sandbox is one row, and only its identity freezes

Decided 2026-08-28, reversing §5.33's target/template split the same week it
landed.

**Decision.** One `sandboxes` row carries where it runs and what runs on it,
and a workspace names one; the mutability line is drawn between FIELDS, not
tables — where it always was: only the type and destination ever froze, while
the credentials sat in the "frozen" table and were always editable.

**Rejected.** Separate `sandbox_targets` and `sandbox_templates`, justified
by reuse — for the common case there was nothing to reuse (a local docker
target's whole config is `{}`), and the split bred its own bug class: a
target and a template of different types, needing a type check on the workspace
write, another on the health check, filtered dropdowns in two places, and
still reaching a screen as `unknown sandbox target type: e2b`.

**Cost accepted.** A second image on one remote daemon repeats that daemon's
host and credential, and rotating a key touches every row that carries it.
`Duplicate` copies everything but the identity and the credential, dropped
rather than carried as a mask that would resolve to empty and look copied.

Rules: workbench invariant 45 (which fields freeze, and why e2b freezes three
more).

### 5.37 The E2B sandbox defaults to no network

Decided 2026-08-28.

**Decision.** The `sandbox` package promises isolation by default and the
docker backend keeps it, so the E2B create sends `allow_internet_access`
explicitly on every create — `false` unless the sandbox opts in.

**Rejected.** Omitting the field and inheriting the service's own default —
which is internet ON.

Rules: spec §2.7o.

### 5.38 A workbench docker sandbox caps memory and CPU by default

Decided 2026-08-28.

**Decision.** A docker sandbox whose config leaves `memory_mb` or `cpus` at
`0` gets the workbench's default cap (4096 MiB, 2 CPUs) in
`sandboxes.imageOptions`: agent code runs there, and an uncapped container is a
host-DoS surface that on a shared workbench is everyone's.

**Rejected.** Putting the default in the SDK's `sandbox` package — its
isolation-by-default promise covers network, filesystem, capabilities and the
per-command timeout, and a library embedded on its own has no context to
assume it is running untrusted code for many users.

Rules: [Sandboxes](../reference/protocol.md#sandboxes--apiv1sandboxes).

### 5.39 The SDK reads no environment variable of its own

Decided 2026-08-29.

**Decision.** The `agents` package calls no `os.Getenv`; every knob is passed
in. What a wrapped vendor library or an OS tool the docker backend drives
reads is its own visible, overridable contract — the distinction is
authorship: the SDK decides nothing from ambient state.

**Rejected.** A nil toggle falling back to
`OPENAI_AGENTS_TRACE_INCLUDE_SENSITIVE_DATA` — the one place the package read
process environment, contradicting the stated stance (no global registry, no
init hook, no ambient default) and fighting the embedder, who always passed an
explicit value.

**Cost accepted.** Turning tracing content off is `IncludeSensitiveData:
new(false)`, an explicit per-run decision — which is the point.

Rules: spec §2.14.

### 5.40 A handoff acknowledgement tells the target it owns the turn

Decided 2026-08-30.

**Decision.** The acknowledgement carries the transfer marker AND a
plain-language identity line: small models act on the sentence; large ones
are unaffected by the redundancy.

**Rejected.** The marker alone — a weak model reads it as the output of a
tool *it* called and narrates the transfer in the third person (observed: a
small flash model saying it had "transferred the question" to the very agent
it had just become). Prose alone — trades a machine-readable signal that
keeps the lineage for nothing.

Rules: spec §2.4.

### 5.41 ChatGPT login redeems a pasted callback URL, not a loopback listener

Decided 2026-08-31.

**Decision.** With OpenAI's Codex OAuth client the redirect must be loopback, so
the authorize URL names `localhost:1455` but nothing listens: the user pastes
the failed redirect's URL back and the server redeems the code against the PKCE
verifier it stored by `state` — a common headless-OAuth pattern, the same local
or remote.

**Rejected.** A CLI-style listener on `127.0.0.1:1455` — deployed to a remote
host, the popup's `localhost` is the *user's* laptop, so the redirect never
reaches the server and the login silently never completes; repeated attempts
also held the port for five minutes each.

**Cost accepted.** One manual paste instead of an automatic catch — a
workbench meant to be deployed ([scope](scope.md)) cannot depend on the
browser and the server sharing a loopback interface.

Rules: [ChatGPT OAuth](../reference/protocol.md#chatgpt-oauth).

### 5.42 Image attachments live in an S3 bucket as stable public URLs

**Decision.** Image bytes go to a configured S3-compatible bucket and the
request carries a **public-read, unsigned, stable URL** under an unguessable
key; entries store a sentinel a `ModelProvider` decorator hydrates at the model
boundary — the one seam every path crosses (fresh, resume, replay, compaction,
fallbacks).

**Rejected.** The database as the only backend — every turn re-inlines every
image as base64, and a local-first server cannot hand a provider a
`localhost` URL. Presigned URLs — both providers cache prompts by prefix, so a
URL that differs per request re-bills the whole history after an image, and
an expired signature 404s a replay. Hydrating in the entry store's load — it
covers only HISTORY; the current turn's input and a resumed state's input
reach the model without a storage read. The AWS SDK — the server module's
heaviest dependency for two calls; sigv4 is ~150 lines in-repo, verified
against an openssl reference vector. A uuid v7 key — its timestamp prefix
narrows a brute-force window.

**Cost accepted.** Anyone holding a link can read that image; the setting
says so. An install without a bucket has no image input — attachment storage
is a power-user step (scope §1.1). The scheme constant lives in `store`, since
`attachments` → `settings` → `store` leaves the client package unable to own it without a cycle.

Rules: workbench invariants 56–58.

### 5.43 Config booleans are stated positively

**Decision.** Every boolean in stored configuration names the capability it
grants, and `true` turns it on; a default-on knob added late is a `*bool` where
nil means the default, so "zero value means unchanged" is done by type, not by
name.

**Rejected.** Negated flags (`disable_x`) on the config surface — they
existed only to keep a late knob from flipping existing rows, which the
pointer already does; the old keys decode past silently, the
`compaction_threshold` precedent. Negating the SDK's own fields to match — the
SDK keeps Go's zero-value idiom (`Agent.DisableToolChoiceReset`, like
`http.Transport.DisableKeepAlives`), and the bridge flips polarity in one place.

### 5.44 Middleware and sessions: the session is the memory, not the input

**Decision.** With a session attached, a re-entering middleware sends only
what the session does not yet hold; one that must know whether an attempt
stored its input reads the SDK's own announcement, `ItemsPersistedEvent`.

**Rejected.** Rebuilding the next attempt's input by hand (`Loop` feeding the
whole attempt back through `ToInputList`) — right without a session and wrong
with one: the loop prepends the session's history to every attempt and
persists the new input ahead of the first model call, so the model saw the
prompt twice and the prior turns three times over.

**Cost accepted.** Announcing the user-input save widens an existing
contract; the one consumer that mirrors persisted state from it (the
workbench's stream bridge) resets buffers that are still empty.

Rules: spec §2.5, §2.12.

### 5.45 A middleware resumes under the caller's control

**Decision.** `RunInput` carries the caller's `RunControl`, and `ResumeRunWith`
continues a paused run under it, so an in-chain resume leaves the handle `Run`
returned live; the queue is carried as is, since the pause copied it into the
state without draining it, and a reseed would deliver every item twice.

**Rejected.** Resuming through `ResumeRun`, which mints a fresh control —
correct for a serialized state in a new process, wrong in-chain: every
`StopAfterTurn` or `Steer` on the original handle after the first policy
resume reached a run that had already ended, and the caller had no way to
know. Accepting a host's own implementation of the control — `RunControl` is
a struct with unexported fields, so a host holds one and cannot implement one.

**Cost accepted.** `Loop` needs `RunResult.StoppedEarly` to tell "finished"
from "stopped", so the stop is never cleared and is reported wherever the run
ends.

Rules: spec §2.11b, §2.12.

### 5.46 A tool panic takes the tool-error path

**Decision.** The recover lives in `invokeTool` on both the timed and untimed
paths, so a panic is an error from the call like any other and takes the one
error tail; the per-call goroutine's own recover is only a net for a panic
outside the tool body.

Rules: spec §2.2 (concurrency), §2.7 (Errors).

### 5.47 Zero-setter sandbox options were removed

Retired 2026-09-02. Was `ExecRequest.Stdin`, `docker.Options.ContainerWorkDir`
and `ExportTar`'s path parameter, none with a setter. Because a zero-consumer
option is removed, not kept; each returns with its caller. See §5.23.

### 5.48 apply_patch parks a large file instead of snapshotting it

**Decision.** apply_patch's atomicity rests on an in-memory snapshot of every
file it touches, so a failed commit rolls each back; a Delete of a file over
the read limit — the one operation that needs no content — is parked by an
atomic rename instead of refused, which is why `Sandbox.Rename` stays on the interface.

**Cost accepted.** Update and Move are not parked: they need the content, and
the read limit is the limit.

Rules: spec §2.7s.

### 5.49 The Anthropic adapter decides its output items at the stop reason

Retired with the Messages adapter ([§5.142](#5142-chat-completions-is-an-explicit-adapter)).

### 5.50 Trace payloads are content-addressed per session, not stored per span

Decided 2026-09-02.

**Decision.** A span's payload elements are stored once per session in
`trace_blobs` under their sha256, the span row keeping metadata plus a packed
list of hashes; blobs are keyed `(session_id, hash)` and never shared, because
every lifecycle operation is whole-session and no reference count or sweep exists.

**Rejected.** A payload per span — every model call re-stored the whole
conversation, so a session's trace grew with the square of its length (a
200-turn session with 1 KB items ran to some 60 MB of `input`), and the row
cap bounded one span, never the sum. Global content addressing — it would
dedupe tool schemas across sessions, but needs a reference count or
mark-and-sweep with a concurrency story, and muddies per-user erasure. A
reference table — a row per reference costs ~150 bytes with its index, five
times the hash it points at. Splitting elements by item type — split by shape
(an array is one element per item, anything else one), the store knows
nothing of the SDK's item types.

**Cost accepted.** A copy of the tool schemas per session — kilobytes,
against the quadratic term removed. The replay body cap no longer derives
from the span cap and is a constant.

Rules: workbench invariant 62.

### 5.51 Off-chain history is decided by position, not provenance

Retired 2026-10-03. Was `CompactionArgs.OffChainItems` and
`RunState.OffChainHistory`: what a rewrite built from a server response chain
would delete, reported for `openai.CompactionSession`. Because that session
went — the one path that rewrote history — and nothing else read the flag;
an older state's flag is ignored and the schema floor stays. See §5.52.

### 5.52 Overflow recovery writes on the side the pass can survive

Decided 2026-08.

**Decision.** With a `Compactor` the turn is written BEFORE the pass — it reads
the log, so the turn has to be in it; with a `CompactionAware` storage AFTER —
its replacement may keep nothing of the newest turn, so a write made first is
stored, counted delivered by that very write, then gone with nothing in flight
to roll back.

**Rejected.** Treating every 400 as an overflow — it would compact and retry
after a malformed request, hiding a bug behind a shrinking conversation.
Writing the turn when no recovery is available — there is no pass to prepare
for, and the write would only spend the rollback the failing run is about to
want. Retrying on a no-op pass — an identical request fails identically.
Retrying before the turn is written — the model would get a conversation the
caller's steer never reached, while the next write past its mark counts it
delivered (spec §2.11b). Judging a forced pass by entry count or by "did
anything change" — a storage that abandons its replacement mid-pass leaves one
extra entry, pushing the oldest out of a saturated window: the same LENGTH,
and an append that reads as "changed"; only "strictly less bytes" rules the
no-op out, bytes being a deliberately conservative proxy for tokens.

**Cost accepted.** `MaxRetries` is zero by default, so an overflow is reported
unless the caller opts in; a write that fails abandons the recovery with a
`compaction_failed` diagnostic rather than retrying blind; a pass whose result
does not weigh less costs a retry the run would have spent on a request that
already failed.

Rules: spec §2.5g, §2.15

### 5.53 Plan mode denies rather than hides

Decided 2026-08 with the `Plan` middleware.

**Decision.** A gated tool stays in the toolset and answers with a refusal
naming `submit_plan`, as a tool OUTPUT: a model carries priors about tool NAMES
and reaches for them unprompted, so a hidden tool is called anyway and "not
found" teaches it nothing; an error would abort the run, and a phase decision is
not a failure.

**Rejected.** Hiding gated tools. Denying handoffs the same way — a target's
full toolset is a side door out of plan mode, and a model has no priors about
THIS agent's targets, so hiding one wastes no turn; the cost lands on the
prefix (spec §2.12). A second pause mechanism for plan review — `submit_plan`
is an ordinary approval-gated tool. A session-scoped phase in the SDK — the
SDK has no notion of a session; `OnUnlock` and `Unlock` let a host keep its
own record. Trusting `readOnlyHint` — an outside server's claim about itself.
The approval ledger as the unlock record — it records approvals whose
execution then failed, so the host persists the UNLOCK itself. Letting the
model decide whether to plan — "simple, no plan needed" is the failure the
gate exists to catch (workbench invariant 33).

**Cost accepted.** A gated write tool spends a model turn on a refusal. A
read-only tool named in `ApproveTools` keeps its approval in both phases.
Nothing checks that a tool claiming read-only behaves.

Rules: spec §2.12; workbench invariants 33, 89.

### 5.54 A task's ending is claimed, not observed

Decided 2026-08 across the task_retry, task_stop and workflow-as-task work.

**Decision.** A task's ending is won by compare-and-set, and every consumer
acts on the transition it claimed, never on a row it read: a read-modify-write
cannot arbitrate two finalizers, and once a failed task can be reopened for
retry, "non-terminal means the current run" no longer holds.

**Rejected.** Cancelling on the row alone — a stop that read the row just before
a retry would cancel the new attempt while its run kept executing, unkillable,
and an approval persisted before its pause landed would pause, reclaim or reap
the attempt that replaced it. A stop that only answers success — a host asked to
stop a run it has never heard of (ordinary during a launch) reads "it will wind
itself up" and leaves the task running to completion unrecorded. A stop that
ends on "that run is over" — it is also what a stop hears after a retry landed,
so `StopAlreadyFinished` sends the stop round again. Cancelling a late outcome
at once, or waiting on a lost one forever — the two are the same dead run under
a live row, so the stop waits boundedly: waiting keeps a real completion, the
bound keeps the task stoppable. Compensating from the row alone — a quick finish
and a run ended while the host was unreachable leave the same terminal row.
Counting a result read over HTTP, or one that landed after the answer was
decided, as delivered — the model has been told nothing. Counting a failed
launch as an attempt — a shutdown would spend the ceiling on runs that never
existed. Checking the attempt ceiling in the caller — two processes could both
claim the last attempt. Sweeping orphans after requests are accepted —
`FailOrphans` would declare a just-claimed retry's fresh run dead. Escaping only
the line delimiter in a notification — a crafted result could re-aim the task id
and status on its own line. A second lifecycle beside tasks for step sequences
and loops, or a fifth model-facing verb — two tools that both mean "start
background work" are the tool-choice errors a small model makes. A precomputed
`retryable` boolean — it lags a round trip.

**Cost accepted.** One stop chases at most one retry. Two processes sharing
one store keep the sweep-vs-retry race. A durable host's debt-row guarantees
cannot live on the interface (an in-memory store has no debt), so they are
spec text.

Rules: spec §2.13

### 5.54b A model acknowledges the run it saw

**Decision.** The Manager keeps the observed run id private in `Info` and
checks it before reporting delivery. The host already keys each wake-up
by task and run. The model's tool output stays unchanged.

**Rejected.** Matching the attempt number, status or even the result text
can lose a wake-up. Two retries can fail to launch with the same error.
Each rolls back its attempt number and leaves its own run id on the row.

**Cost accepted.** A custom tool must retain the Manager's `Info` until
it calls `ModelHasResult`. A fresh value decoded from JSON lacks the id.

See [spec §2.13](../reference/spec.md#213-background-tasks).

### 5.55 Fan-out buffers per subscriber, not per channel

Decided with `Fanout[T]`.

**Decision.** Fan-out is a requirement, not an optimization — measured: a slow
consumer couples to the producer under `iter.Seq2`, and under a buffered channel
too once it fills — so each subscriber gets its own buffer, and a drop is always
announced, since a consumer cannot otherwise tell a timeline missing content
from one that never had it.

**Rejected.** Dropping silently — corrupts the consumer's view undetectably.
Disconnecting the slow subscriber — turns a recoverable hiccup into a visible
failure. A single shared buffer — it couples every consumer to the slowest,
the measured `chan(64)` case. Delivering a timeline reset on the next publish
— the stream a stale cursor lands on has often already ended, and a gap
waiting for a delivery that never comes leaves the consumer in the silence it
exists to break. Reporting that reset with a zero `Next` — it tells a consumer
to stop reading a run that is still going. `Close` dropping an accepted publish — the
item has a sequence number and sits in replay with no gap to report it.

**Cost accepted.** Memory per subscriber. The zero-value item beside an end
gap (`Next` zero), which a forwarding consumer must skip (a nil pointer, for a
stream of pointers).

Rules: spec §2.11

---

### 5.56 Compaction's unit of work is a group, not an entry

Decided 2026-08 with `agents/compaction`.

**Decision.** A function call and its output belong together (the API rejects
one without the other), as do a reasoning block and the tool call it precedes;
entries are grouped first and a strategy only ever includes or excludes whole
groups, so cutting through a pair is not a mistake a strategy can make.

**Rejected.** Per-entry strategies with a pairing check afterwards: every
strategy re-implements the check, and one forgets.

**Cost accepted.** A group is the smallest thing a pass can drop, so a large
tool output is kept or dropped with its call.

Rules: spec §2.5f.

### 5.57 Delivery of a background result is a debt, not a call

Decided 2026-08 with the workbench's task plane (invariant 32).

**Decision.** A task finishes while its parent session may be busy, paused on
a human decision, or gone with the process, so "session S is owed a turn
carrying P" is a durable row written with the task's terminal status; the SDK
keeps no debt of its own, because when a session may be interrupted is host policy.

**Rejected.** A callback at completion time — it lands mid-run or on a paused
session, or never, after a crash. Draining per debt — three turns for three
results; one drain pays every debt through the agent that ASKED. Waking for a
task a person stopped — it owes nothing; one a shutdown ended is left for the
restart sweep, which fails it with its debt.

**Cost accepted.** A result waits for the next turn boundary; `FailOrphans`
must run before requests are accepted, and the drain after handlers are wired.

Rules: workbench invariant 32.

### 5.58 A model-authored workflow lands only through an approved save, by name

Decided 2026-08 with `save_workflow` (invariant 39).

**Decision.** Authoring is a WRITE to configuration, so the tool carries
`NeedsApproval` itself and its predicate runs the same resolve the write does
— an unsaveable proposal executes at once into a refusal the model reads, and
only a store fault still asks a person; the model addresses workflows by NAME,
the server owns ids.

**Rejected.** A schema on every agent's every request — the pair is per-agent
opt-in and chat-only, since a background run has nobody to approve.
Model-chosen ids — the server reuses a kept step's id on update, so a retry in
flight keeps naming the same step; same name means the same workflow, so a
save is an upsert. Letting the model switch the gate off. Showing the card as
the model spelled the proposal — it shows what will be stored.

**Cost accepted.** A proposal that needs a person costs a pause even when the
change is trivial. Whether model authoring stays is decided on a signal the
maintainer can see — an issue, or the maintainer's own instance — never an
audit-log count a self-hosted install never reports.

Rules: workbench invariant 39; authorization per §5.29.

### 5.59 A schema change recreates the database

Decided 2026-07-13 (invariant 25).

**Decision.** No migrations: a structural change means dropping and recreating
the database, a dev-tool stance taken deliberately. The stance is honest only
if a mismatch is loud, which is what the startup zero-row probe buys.

**Rejected.** `ALTER TABLE` migrations — a second schema language to keep
correct for a store that is rebuilt anyway.

**Cost accepted.** Production use needs this decision reversed first — before
team mode is promoted for production, or before multi-instance work starts.
Every release that changes the layout says so in its release body.

Rules: workbench invariant 25.

### 5.60 The budget rides on the input, not the instructions

Decided 2026-09 with `ContextBudget`.

**Decision.** The figure the model gets about its own window is appended as
the last input item of every call, a system text item never written to the
session; every call carries the current number.

**Rejected.** Putting it in the instructions: the number changes every call,
and an instructions prefix that changes defeats prompt caching for the whole
conversation. Threshold reminders at 25/50/75%, a shape Codex added and
dropped within ten days (June 2026) for prompt churn: one input can jump
across a mark unnoticed, and a current figure is what the model actually
reasons with. Persisting it as an entry: it describes the moment it was sent,
replays wrong later, and inflates the history it measures.

**Cost accepted.** Roughly two dozen tokens per call. Before the run's first
call the figure is the host's, so a run right after a manual compaction reports
the pre-fold number once.

Rules: spec §2.5i

### 5.61 Retrieval over summary

Decided 2026-09 with `agents/history`.

**Decision.** The model gets two read-only tools over its own session's log,
search and read, so a compaction pass may fold freely: what it folded is one
call away. The log was already kept whole for fork and replay; the tools are a
read on that property, not a second store.

**Rejected.** A summary that must carry everything: it grows toward what it
replaced, and a detail it dropped is gone. Ranked or indexed search: a session
is one conversation, a literal scan is deterministic, and an index is a second
thing to keep consistent. Deferring the tools until a result names them
(§2.7i): after a reset nothing would. Codex's "never disclose" framing: the
transcript shows the same history, and a tool the model must hide is one the
person cannot debug.

**Cost accepted.** About a thousand tokens of tool schema per call while the
tools are on. A SQL storage scans the session's bodies for a search; a
session in the hundreds of megabytes answers in about a second.

Rules: spec §2.5i

### 5.62 Memory is one store with scopes

Decided 2026-09 with `agents/memory` and the rebuilt memories table.

**Decision.** One memories table keyed by (scope_kind, scope_id, gen, key) —
global, agent and session scopes — with each kind's API-write rule and limits
in one Go table (`store.MemoryPolicies`); the model writes session memory
freely and proposes agent memory through the approval gate save_workflow
established (§5.58), under the agent's edit rule (§5.29).

**Rejected.** A separate session_notes table: two concepts for one kind of
thing, a promotion from session to agent scope crossing tables, and a second
tool family later. Notes as custom session entries: the compaction pass would
fold them and the timeline read would carry them. Notes as sandbox files: a
sandbox retires on a content change, and not every session has one. Model
writes to global memory: they reach every user's every agent.

**Cost accepted.** The memories API is breaking (`scope_kind` and `scope_id`
replace `agent_config_id`) and the table is rebuilt. One table carries three
lifecycles — a session's rows following its fork and delete, an agent's its
delete, global's the database's.

Rules: spec §2.5i; workbench invariant 64.

### 5.63 A reset is a checkpoint with nothing to say

Decided 2026-09 with `new_context` and the reset compaction mode.

**Decision.** A context reset is the compaction checkpoint the log already
has, with everything but the newest user message in `ExcludedIDs` and the
model's own session memory in the summary slot; the model asks through
`new_context`, the run grants it at the save point, on the persisted log, and summary stays the default mode.

**Rejected.** Resetting mid-turn, when the tool runs: the turn's items are
not yet persisted, so a call could lose its output and the pairing rule with
it. A second projection path for the carried memory: the summary slot already
renders up front as a system message. Reset as the default: a provider not
trained to keep notes loses the task on the first fold. A save-point
compaction pass for self-compacting storages, so a run could reset itself when
the threshold trips mid-run: it changes the point contract of §2.5f for every
such storage; the budget notice and `new_context` cover the case (invariant 83).

**Cost accepted.** Two booleans on `RunState` (a schema minor), so a request
made in a turn that pauses is performed on resume. A reset folds the turn's own
tool calls, `new_context` included — which is why a fresh context refuses
another reset until the model has done some work (the kept "reset now" message
would otherwise be obeyed in every new window) and why the checkpoint's first
line says who reset.

Rules: spec §2.5i; workbench invariant 65.

### 5.64 Login admission is by verified email, whatever the provider

Decided 2026-09-08.

**Decision.** `--allowed-domains`, `--allowed-emails` and `--bootstrap-admin`
admit an address the provider verified, and that is the whole admission check
for every login provider; a GitHub sign-in is admitted by the account's primary
verified address.

**Rejected.** A GitHub organization allowlist — a second admission key, a
`read:org` scope on every login, one more API call, and an organization that
restricts OAuth App access answers "not a member" until an owner approves the
app. A GitHub handle allowlist — a handle is renamed at will and is nothing
the merge rule keys on.

**Cost accepted.** A team on personal GitHub accounts lists its addresses one
by one with `--allowed-emails`; a domain allowlist admits only the people who
keep an address on that domain as their primary GitHub email.

Rules: [OAuth mode](../howto/workbench-auth.md#oauth-mode).

### 5.64b Composer drafts follow the account across sign-ins

Decided 2026-12-23.

**Decision.** Use the account ID from `/auth/me` to scope the browser's
composer storage and the lifetime of its live session state. A tab that
detects a different bearer reloads before adopting the new identity.
Wait for the socket to accept an ordinary message or the workflow API
to accept a start before clearing the submitted text and images. The
composer can receive new edits while the first session is being created.

**Rejected.** A session ID alone leaves New shared by everyone. Assigning
old drafts to the first person to sign in could expose another person's
text or uploaded images. Clearing drafts on sign-out or on a send attempt
that the socket refuses would lose work.

**Cost accepted.** Older drafts stay unused and local data survives logout.
People sharing a device need separate browser profiles for privacy.

See [workbench invariant 77](workbench-invariants.md) and
[browser drafts](../howto/workbench-auth.md#browser-drafts).

### 5.65 An agent's override of the system prompt is total

Decided 2026-09-08.

**Decision.** `behavior.override_system_prompt` drops the `system_prompt`
setting from that agent's instructions wholesale, an agent with no text
sending none; the other layers keep their own switches, the harness's mode
layers stay, and a handoff target decides for itself.

**Rejected.** Falling back to the global prompt when the agent's text is
empty — the empty case is the point: an agent meant to run on nothing but its
tools has no other way to say so, and "empty means inherit" leaves it
inexpressible. A per-agent copy of the global text — a second home that drifts.

**Cost accepted.** An overriding agent with nothing written runs with no
system prompt at all; the switch's caption says so.

Rules: [invariant 67](workbench-invariants.md).

### 5.66 A retired instance whose container a successor adopted detaches

Decided 2026-09-11 (workbench invariant 27).

**Decision.** The docker adoption fingerprint (§5.19) covers only what a
container IS, so a content change outside it has the successor generation adopt
the SAME running container; a retired instance whose successor occupies the
cache releases only its connection (`sandbox.Detacher`), stopping and removing
nothing.

**Rejected.** Widening the fingerprint to the whole content — every unrelated
edit would replace the container and discard what was installed into it.
Stopping anyway — the successor's commands and shells die mid-flight and its
next call cold-starts the container it was already using.

**Cost accepted.** A successor that replaced rather than adopted sees the old
handle go stale harmlessly. Once a successor exists, only its own idle timer or
stop ends the container; a deferred user Stop that new work overtook is
superseded the same way.

Rules: workbench invariant 27; [spec
§2.7p](../reference/spec.md#27p-stop-keeps-the-filesystem-and-promises-nothing-else).

### 5.67 A list is an array on the wire and JSON text in the column

Decided 2026-09-11 (workbench invariant 1).

**Decision.** An agent's four lists are `[]string` on the REST API
(`store.StringList`), typed in OpenAPI and the generated client and refused at
bind when not arrays; the column stays `text`, the type's Valuer/Scanner writing
the JSON array, so a row written before the change reads unchanged and no schema
moves.

**Rejected.** Strings holding JSON — the shape the review found: the
OpenAPI type is `string`, the generated client is untyped, a typo in a name
surfaces at run time, and every client parses and re-serializes the field.
A relational join table per list — four tables for four lists of ids, a
schema change for what is a column's encoding, and a read that stitches rows
back into the order the operator chose.

**Cost accepted.** A breaking wire change: a client that sent the string form
gets `400`. `skills: null` appears in responses, the honest spelling of "not
customized".

Rules: [invariant 1](workbench-invariants.md);
[protocol.md, Agents](../reference/protocol.md#agents--apiv1agents).

### 5.68 A newer message abandons a paused run

Decided 2026-09-11 (workbench invariant 19).

**Decision.** A chat run paused for tool approval ends when the person sends a
new message or cancels it: the `pending_approvals` row is deleted (the claim a
racing decision loses), the calls it waited on persist as `tool_call`
annotations marked `not_run`, and the hub ends the record with `run.cancelled
{reason}`.

**Rejected.** Refusing the send (`409`) — the composer sat locked on a
question the person had moved past. Letting both stand — the later approval
resumed the old `RunState` and its answer landed after the newer turn, out
of order and out of context. Persisting the pending calls as items — an
abandoned call must not enter the model's history.

**Cost accepted.** A newer message discards a pause by design; the cards say
so. A stale hub record on a restarted server publishes nothing, so the client
resolves the cards from the newer run's `run.started` as well as the live
event and the stored marker. A background task's paused run is its task's to
stop and is left alone.

Rules: [invariant 19](workbench-invariants.md);
[protocol.md, Approvals](../reference/protocol.md#approvals--apiv1approvals).

### 5.69 A fallback entry names a provider

Decided 2026-09-11 (workbench invariant 9).

**Decision.** `resilience.fallback_models` is a typed array of
`{provider_id, model}`: the entry runs on the provider row it names, under the
primary's reference rule (§5.29), and carries no credential of its own.

**Rejected.** Keeping the inline key with mask round-tripping — the one
place a model key is entered was the provider (§5.30), and the agent form
asking for a raw key beside it contradicted that in the UI and in the
handler's second masking path. Refusing legacy rows outright — an agent
that ran yesterday must read and run today: the decode drops the stored key
and the build resolves the endpoint to a provider the agent may reference,
with a warning, or fails loudly.

**Cost accepted.** A breaking wire change: the entry shape and the field's
type. A legacy entry whose endpoint has no provider row fails the run until
the operator adds one; its stored key is inert until the next save rewrites
the field.

Rules: [invariant 9](workbench-invariants.md);
[protocol.md, Agents](../reference/protocol.md#agents--apiv1agents).

### 5.70 An E2B port is an address to copy, not a proxy

Decided 2026-09-14 (workbench invariant 53).

**Decision.** On a service speaking the E2B API every sandbox port is already
public at `<port>-<sandbox id>.<domain>`, so the workbench shows that address in
a dialog to copy; nothing is proxied, granted or published, and the row declares
it through `supports.public_host` — docker, whose ports are not public, declares
nothing.

**Rejected.** A port input in the menu — the port is the server's inside the
sandbox, which the person knows and the workbench does not. Reviving the port
preview (§5.35) for e2b — its cost was the gateway, which this needs none of.
Persisting the domain beside `instance_ref` — a schema column for a fact one
GET returns.

**Cost accepted.** One control-plane GET per open. Reachability is the
service's policy — a token gate, or a gateway answering every response with
`Content-Disposition: attachment` (Bailian's does), which leaves the URL to
`curl` and `fetch` and takes a browser page off the table.

Rules: [invariant 53](workbench-invariants.md);
[protocol.md, Workspaces](../reference/protocol.md#workspaces--apiv1workspaces).

### 5.71 A running record is confirmed through the daemon

Decided 2026-09-14; verified against Bailian.

**Decision.** `Status` trusts a `paused` record and a 404 and confirms a
`running` one through the daemon's `/health`, E2B's own SDK's definition of
"is running": Bailian's record says `running` for a paused sandbox — after its
own `pause` returned 204, and past the `endAt` it auto-paused at — while its
gateway tells the truth.

**Rejected.** Trusting the record — the workbench's menu offered "Stop
sandbox" on a sandbox it had just stopped. The `?state=` list filter — a scan
of every sandbox on the account, on a service that drops the metadata a
filter would narrow it by. `endAt` — an explicit pause leaves it in the
future. Remembering the pause on the client — the workbench reads through a
fresh client, and a pause from the console or a timeout is nobody's memory.

**Cost accepted.** One data-plane round trip per status read of a running
sandbox. A transient 5xx reads as stopped, whose remedy — Start — is a
`connect` that only extends a running sandbox's lease.

Rules: spec §2.7u.

### 5.72 spawn_task chooses from the handoff graph

Decided 2026-09-14.

**Decision.** `agent_name` is resolved against `Agent.Handoffs` before the
host's Resolver sees it: the model already has those names from its
`transfer_to_*` tools, so the set needs no second listing to stay in step, and
one declaration names an agent's collaborators for both shapes of delegation.

**Rejected.** Resolving any agent the host knows: the model cannot discover
the names, and a guessed one either fails or lands on an agent nobody wired to
the caller. A per-agent "spawnable" list: a second registry beside handoffs,
drifting from it. An enum in the schema: the SDK tool is built before it knows
its agent, and strict-mode schemas are reflected from the struct.

**Cost accepted.** An agent spawnable in the background is also a handoff
target, with a transfer tool the model may pick instead. A host with a flat
catalog writes its own spawn tool from the public parts.

Rules: spec §2.13; [invariant 75](workbench-invariants.md)

### 5.73 An echoed assistant message carries no logprobs

Decided 2026-09-22.

**Decision.** Logprobs annotate one response's tokens; as input they carry
nothing the model reads. Observed on a gateway fronting two upstreams: one
emits `"logprobs": []` on every message, the other rejects any input carrying
the key, so a conversation that touched both died on the next turn.

**Rejected.** Stripping in the OpenAI adapter alone: the canonical format is
provider-agnostic and a stored session would still carry the field. A setting:
nothing consumes an echoed logprobs, so there is no case that keeps it.

**Cost accepted.** One JSON pass per assistant message at echo and at history
load. A caller that set `TopLogprobs` still reads them from the response.

Rules: spec §2.1b

### 5.74 An exact approval decision outranks a standing one

Decided 2026-10.

**Decision.** A decision recorded for one call wins over an "always" decision
for its tool, whichever was recorded first; an "always" decision made through
a call replaces that call's own earlier one.

**Rejected.** Standing decisions first: "always approve" on one call ran a
second call the person had just rejected in the same paused turn. Bumping the
RunState schema for the new order: §5.18 makes a reinterpreting bump raise the
decode floor, and a host that discards undecodable states would drop every
approval pending across the upgrade.

**Cost accepted.** An "always reject" no longer stops a call approved by
itself. The schema version is unchanged, so an older build resuming a state
this one wrote resolves it by the old order.

Rules: spec §2.7

### 5.75 Work a trigger started does not run on standing command trust

Decided 2026-10-02 (workbench invariant 84).

**Decision.** A trigger's agent turn, the tasks it spawns, a trigger-started
workflow's steps and the wake-ups that report any of them each run on their
own grants, and the grant is the session's too.

**Rejected.** Reading the session's trust again once a person answered:
"approve once" then ran every later command on an older `all`. Asking for
every command with the scope ignored: the card's own buttons did nothing.
Withholding the wake-ups alone: the turn and its tasks had already run a
webhook's text under the person's trust. A per-trigger `allow_tools`: pointing
the trigger at an agent with fewer tools narrows it already.

**Cost accepted.** An unattended trigger turn that reaches a gated command
waits for a person, and every run of the chain — a retry, the next step, the
next fire — asks anew. A run's grants live in memory like the trust they stand
in for: a turn resumed after a restart reads the session's, emptied by it.

Rules: [invariant 84](workbench-invariants.md)

### 5.76 Anthropic effort maps to adaptive thinking; a thinking budget is an opt-in

Retired with the Messages adapter ([§5.142](#5142-chat-completions-is-an-explicit-adapter)).

### 5.77 A bound reasoning block is dropped, not fatal

Retired with the Messages adapter ([§5.142](#5142-chat-completions-is-an-explicit-adapter)).

### 5.78 Injected input passes the input guardrails before it is recorded

Decided 2026-10-03.

**Decision.** A steer, next-turn input or follow-up is run through the input
guardrails where the run takes it, always to completion, whatever `Blocking`
says: a Replace swaps it for its message, a trip fails the run and consumes it.

**Rejected.** Screening the first turn only: a steer walked around the content
filter. Racing the next model call: the model has then seen what was refused.
Returning refused input to the queue: screening it again only trips again, and
a host that redelivers loops.

**Cost accepted.** Every injection waits for its guardrails. A tripped
injection fails the whole run, as a tripped first input does; an answer the
run reached before a refused follow-up is saved first.

Rules: spec §2.6, §2.11b

### 5.79 A refused final turn keeps the record that its tools ran

Decided 2026-10-03.

**Decision.** When `OnEnd` or an output guardrail fails a turn
`ToolResult.Terminate` ended, the turn is saved whole with each tool output
replaced by a fixed notice.

**Rejected.** Saving nothing: the next run in the session cannot tell the tool
ran and may repeat its side effect. Saving the real output: what the guardrail
refused enters the session. Saving the calls without the turn's reasoning and
message: a provider refuses a replayed call cut from the reasoning it came
with.

**Cost accepted.** The session holds a call whose result the model never
sees, and the stream showed an output the store does not hold; the notice is
fixed English text. A turn `ShouldStopAfterTurn` ended is out of reach: its
save point wrote the real outputs before the refusal.

Rules: spec §2.5

### 5.80 A trigger's payload is framed as data, not appended to the brief

Decided 2026-10-03 (workbench invariant 85).

**Decision.** A webhook's body follows the author's brief inside an
`<external source trigger>` block whose closing tag the payload cannot write,
then one fixed line saying the block is not the person's request; a task
notification's closing line says the same of its reports.

**Rejected.** `Payload:` and the raw body: a third party's text read as the
author's own. A developer- or system-role entry for it: more authority, not
less, and a wake-up needs a user turn. A general envelope for every non-human
input: one consumer today.

**Cost accepted.** Delimiting is mitigation: a model that follows the payload
anyway still calls every tool it is allowed. What bounds that is the approval
gate and the trust a trigger's work runs on (§5.75), not the frame.

Rules: [invariant 85](workbench-invariants.md)

### 5.81 An injected input is announced by a narrow event until run.entry ships

Decided 2026-10-03.

**Decision.** When a run reads an input queued on it, the workbench publishes
`run.injected {run_id, input, index}` and the live view splits its turn there,
as a reload does at the stored user entry; the composer queues over REST and
drops its own queued bubble by the text the event names.

**Rejected.** Shipping `run.entry` first: half the streaming reducer is
rewritten, and steering waits behind it. Reloading the page when an input is
read: the timeline flickers and races the live tail. A `client_msg_id` on the
event: the SDK reads one queue in arrival order but each kind at its own
point, and an id only this tab knows says nothing to the others.

**Cost accepted.** One more event, absorbed when `run.entry` ships. Two queued
messages with the same text are told apart by order alone. An input a
guardrail replaced matches no queued bubble: it shows in the timeline, and the
original returns to the box when the run ends.

Rules: [invariant 16](workbench-invariants.md)

### 5.82 A checklist belongs to whoever renders it

Decided 2026-10-03.

**Decision.** The workbench owns `todo_write`: a tool of its own, on an agent's
runs when `behavior.checklist` is set, off by default, refused while the session
plans; the SDK ships no checklist, its `middleware.Todo` having lost its one
consumer here.

**Rejected.** On for every chat agent, as since 2026-08 ("when a job is worth
tracking is the model's judgement"): the judgement needs the tool listed on
every request, and the listing is the cost — about 260 tokens a request, a
preamble that an overriding agent with no text still sent, and both reference
harnesses off by default. Keeping it in the SDK: a list is rendered by a host,
and the host is who knows its statuses. Folding it into `agents/tasks`: a
checklist is one run's notes, a task outlives its run. Deleting it before the
checklist benchmark reports. Per-item updates: sending the whole list is
simpler to prompt for and impossible to desynchronize.

**Cost accepted.** A weaker or local model that needs the list has to be given
it by hand, per agent rather than per model: the project keeps no table of
model capabilities (scope §1.2). An agent that had `todo_write` loses it until
the switch is turned on. Revisit when the checklist benchmark reports.

Rules: [invariant 34](workbench-invariants.md), [invariant
67](workbench-invariants.md), [invariant 91](workbench-invariants.md)

### 5.83 A stateful request is not replayed into the dark, and an attempt has its own clock

Decided 2026-10-03.

**Decision.** A request carrying `PreviousResponseID` or `ConversationID`
appends to a chain the server keeps, so a retry after an ambiguous failure could
land the turn twice; the attempt and idle clocks are `context.WithCancelCause`
clocks carrying the policy's own error, so a timed-out attempt is retried
whatever `RetryIf` says and is never mistaken for the caller's cancellation.

**Rejected.** A `ReplaySafe` classifier on the policy: no caller needs a
different rule, and the transport shape of an error is visible without the
adapter. Treating every 5xx as unsafe for a stateful request: the server
answered, and a status is the one signal there is. `context.WithTimeoutCause`
for the attempt clock: its deadline cannot be released at the commit point,
and a long answer that started promptly would be cut. A per-call deadline
hidden in the HTTP client: it cannot tell the first byte from the last.

**Cost accepted.** A stateful request that times out fails after one attempt
even when the server never saw it. A stall after output ends the stream with
an error rather than resuming it: the Responses API resumes a stream by
sequence number, which no decorator does yet.

Rules: spec §2.16.

### 5.84 A thinking block remembers the prefix it was bound to

Retired with the Messages adapter ([§5.142](#5142-chat-completions-is-an-explicit-adapter)).

### 5.85 An agent's approvals are a mode, not a checklist

Decided 2026-10-03.

**Decision.** An agent asks in one of three modes — `never`, `on_change`,
`always` — where "a change" is plan mode's own answer,
`Plan.ReadOnlySet().Admits`, so the set the mode asks about and the set
planning denies are one set; the per-tool list only ever adds a question.

**Rejected.** The 18-box checklist of built-in tool names: hard-coded, so it
missed every tool added after it, and MCP tools were a text box beside it.
Writing `always` as `approve_tools: ["*"]`: the runner's `"*"` answers for
`exec_command` too and routes it around the per-command gate. Trusting an
MCP tool's `readOnlyHint` for "a change" (§5.53). A mode that exempts
listed tools: a list that both adds and removes questions reads two ways.
Defaulting new agents to `on_change`: a run nobody is watching would pause on
its first write.

**Cost accepted.** `on_change` asks about a session memory note or a
checklist update, as plan mode refuses them. A tool's own predicate still runs
under a mode (for its error), then is overruled.

Rules: invariant 90; spec §2.12.

### 5.86 Hosted harnesses are not wrapped

Decided 2026-10-03.

**Decision.** The SDK ships no `Model` adapter or wrapper package for a hosted
harness (the OpenAI Agents API, the Codex app-server), and the server does not
speak their wire protocols.

**Rejected.** An Agents API adapter: the loop would run twice, and approvals
and guardrails would gate only the outer one. Codex app-server compatibility:
a large surface that changes often; a terminal client is cheaper written
natively.

**Cost accepted.** Someone who wants a hosted feature uses the hosted service
directly, outside this project's traces, replay and approvals.

Rules: [scope §1.2](scope.md#12-non-goals).

### 5.87 The session conformance suites are public

Decided 2026-10-03.

**Decision.** `agents/session/sessiontest` carries `StorageConformance` and
`RepoConformance`, the suites the SDK's own session backends pass, so a
backend written outside the repository runs the same checks from its tests; the
fake model and the run-level assertion helpers stay in `internal/agentstest`
(§5.23).

**Rejected.** Leaving the suites internal: the contract in spec §2.5e2 is then
checked only for the backends in this repository, and the Redis or encrypted
store [scope §3](scope.md#3-capabilities-deliberately-not-provided) points
people at is written against prose. A conformance check for atomic batch
appends: no backend can prove the negative from the outside, so it stays a
documented contract.

**Cost accepted.** One more public package to keep compatible; its surface is
two functions and one struct.

Rules: spec §2.5e2.

### 5.88 Deferred tools reach the wire as a shorter list

Retired 2026-11-10. Was a runner-side filter that withheld a `Deferred` tool
until a `ToolResult.AddedTools` named it, with no adapter-rendered deferral.
Because no producer appeared by the next breaking minor, the sunset this
section set for itself. See spec §2.7i.

### 5.89 The outbound proxy is the process environment, not a setting

Decided 2026-10-10.

**Decision.** `agents-server` defines no proxy flag and no proxy setting.
Every outbound HTTP request — model APIs, MCP servers, skill imports, the
attachment bucket, sandbox services, the OAuth login exchange — goes through
Go's default transport, which reads `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY`.

**Rejected.** The `proxy_url` runtime setting: it reached only the six call
sites that threaded a client through, never the login exchange that runs
before anyone can open Settings, nor E2B or a TCP docker daemon — two
mechanisms for one concern, and the one in the panel claimed to cover all.
A `--proxy-url` flag: a second spelling of `HTTPS_PROXY` that would have to
re-grow `NO_PROXY` before a LAN MCP server or a local model could coexist with it.

**Cost accepted.** A proxy change is a restart. Internal HTTP endpoints — a
LAN MCP server, a local provider, MinIO, a `DOCKER_HOST` over TCP — need
listing in `NO_PROXY`. A `proxy_url` row left in an upgraded database is
listed as unknown and deleted from the panel.

Rules: [invariant 54](workbench-invariants.md); spec §2.14.

### 5.90 A connection's protocol version is pinned per server

Decided 2026-10-21.

**Decision.** `mcp.Options.ProtocolVersion` (the workbench's `protocol_version`
per MCP server) pins the version the handshake speaks; empty is the go-sdk's
latest. Under 2026-07-28 the go-sdk opens a `subscriptions/listen` stream for
the tool-list handler, and a server that answers that stream's resumption with
404 while holding a session id is, by the transport's own rule, terminating the
session: the whole connection dies seconds after every connect. Under
2025-11-25 the same server's refusal of the standalone stream is tolerated.

**Rejected.** Dropping the tool-list handler — the listen stream goes, and so
does every `tools/list_changed`. A legacy default for every server — gives up
`server/discover` and stateless MCP where they work. Waiting for the go-sdk —
v1.8.0 tolerates the 404 only on a session-less connection and only on the
stream's first request.

**Cost accepted.** One more knob; a server pinned to an old version keeps the
old handshake until someone unpins it.

Rules: spec §2.16; [MCP servers](../reference/protocol.md#mcp-servers--apiv1mcp-servers).

### 5.91 The Context report is read from what the run wrote

Decided 2026-10-22.

**Decision.** `/sessions/:id/context` makes no network call. The MCP tool
buckets are sized at build, into the `context_profiles` snapshot beside the
local ones, by the `tools/list` the run's first turn needs anyway (and keeps,
cached); a server that did not answer within the build's bound is `unavailable`.

**Rejected.** Sizing MCP tools on the read path — the panel's open waited on
the slowest of the session's remote servers whenever the SDK's list cache was
cold (every restart, heal and `list_changed`), and mixed what the last build
sent with what a server exposes now. Serving the read path from the SDK's cache
alone — every restart would show `unavailable` until a run.

**Cost accepted.** The panel shows the servers as the last build saw them; a
server reconfigured since reads stale until the next run. What a server
exposes now is the MCP settings' own listing.

Rules: invariant 93.

### 5.92 The Inspector's header is the lens, not the item

Decided 2026-10-22.

**Decision.** Every lens keeps the panel header as the lens: icon, name, the
list's count. A detail lens adds `LensHead` below it. Identity, activity
and a live dot lead the row. A task's duration or a run's outcome sits
beside its actions. Tabs follow. The list row and transcript show the
item's label. Read the exchange's token total on the Traces row and the
individual model call's input and output counts in the waterfall.

**Rejected.** The item's label as the panel title with back in the header,
and a breadcrumb (`Tasks / label`) in the header — both change the header per
item, for a label the person just clicked. A title row of the label over a
meta line (this decision's first cut) — a row of chrome for the same label.

**Cost accepted.** On a narrow panel the head's id and activity give way to
its buttons; the whole id stays in the tooltip.

See [invariant 94](workbench-invariants.md) and §5.138 for the current
placement of grouped actions and expanded IDs.

### 5.93 A tool loop is judged by progress, and closes out before it fails

Decided 2026-10-23.

**Decision.** A valve trips on a call returning the same output again within
a short window, or on turns in which nothing ran; a result a tool reports is
progress, `IsError` or not. The first trip tells the model, a second within the
window withdraws the tools for one closing turn, and the run ends on the
model's own account; `Abort` keeps the old fatal stop.

**Rejected.** Counting turns where every result had `IsError` — a model working
through alternatives against a failing upstream (three ID formats, a second
post, another provider) is making progress, and the flag is a renderer hint
(spec §2.7b). Failing the run on a trip — the model's findings never reach the
user, and "continue" starts a fresh count, so it saved no spend. Judging repeats
by tool and arguments alone — re-running tests after an edit, or polling a job,
repeats the call with a new answer. Counting repeats over the whole run — a
coding agent re-reads an unchanged file across forty turns, and a notice heeded
twenty turns ago would turn an unrelated repeat into the closing turn.
Withdrawing the tools from the request would change the prompt-cache prefix.
Putting the notice in the item a renderer shows would break parsing of a
`json` or `table` output.

**Cost accepted.** Up to two more model calls than the old abort. Outputs that
embed a fresh request id or timestamp never repeat, and a loop that alternates
calls more than the window apart is not seen, so such loops run to the turn
budget. What the model read of a tripping output differs from what the session
displays; the `tool_loop` diagnostic is where a person sees the notice.

Rules: spec §2.7d.

### 5.94 The composer dock floats over the transcript

Decided 2026-10-23. Revised 2026-12-21 to keep the composer open while reading back.

**Decision.** Workflow bars, queued messages and the composer share a dock
over the scroller. The transcript reserves room for its current height,
including the checklist chip when present. Scrolling leaves the draft and
tools in place. Once more than a third of the visible transcript lies below
the view, Jump to latest appears until following resumes. It shows dots
during a run and an arrow otherwise.

**Rejected.** Folding to one line hid the tools and reset the draft's scroll
position just when someone was checking an earlier reply. A dock in the flex
column resizes the scroller as the draft grows. A `position: sticky` dock
inside the scroller would send the draft's keys, wheel events and selections
to `useScrollToBottom` as the log's (invariant 18).

**Cost accepted.** A long draft leaves fewer messages visible while reading back.

Rules: invariant 95.

### 5.95 Truncated exec output is saved in the sandbox

Decided 2026-11-03.

**Decision.** When `CodeToolConfig.SpillDir` is set, a stream the model's view
truncates is written to a file under the sandbox's working directory and the
elision marker names it; the model reads the rest with `read_file` or a shell
command instead of rerunning the command. The file is what was captured — the
head, a line counting the bytes a hole took, the tail — and the marker says
when it is not the full output. One exec writes the files, prunes the
directory past the retention and keeps git out of it, and only when something
was truncated. The workbench sets `.agents/exec`.

**Rejected.** `/tmp` — in docker's bind-mount mode `read_file` cannot reach it
(spec §2.7t), so the pointer would work on some backends and not others. A
host-side blob store with a lookup tool — one more tool on every call and a
second place output lives; the transcript stays the record. A history tool
reading back the transcript — the transcript holds the truncated text, so there
is nothing more to read.

**Cost accepted.** The agent's output lands in the user's workspace (git-blind,
`find`-visible); a secret a command echoed sits on disk for the retention.
The spill is one more exec per truncated call.

Rules: spec §2.7v.

### 5.96 A background command is the host's run, redirected inside the sandbox

Decided 2026-11-03.

**Decision.** `exec_command` gains `background: true` only where the host set
`CodeToolConfig.Background`: the tool decodes and lets the approval gate run
as for any call, then hands the host a `Command` and returns
whatever the host answers. `Command.Run` is the one way to run it: `exec` to
two files under `SpillDir` inside the sandbox, read back by size afterwards, a
verdict line first so a 300-rune summary carries the outcome. A non-zero exit
and a timeout are results. The workbench runs it as a task of kind `command`
(§5.97).

**Rejected.** Streaming through the host and writing the file after — the
host buffers minutes of output, nothing is readable until the end, and a host
restart loses it; the sandbox's own file is complete at every moment and
`tail -f`-able. `nohup … &` by the model — no handle, no end signal, no
verdict. A background flag on `spawn_task` — the command would become an
agent task with a model in the loop. Offering `background` unconditionally
and refusing — the model learns a parameter it cannot use.

**Cost accepted.** No live output to the UI; the terminal is the live view.
The run is not traced: it has no run and so no trace to hang a span on. A
model may ask for `background` on a backend whose `exec` is slow to start
(e2b) and wait on the hand-off longer than on a short foreground command.

Rules: spec §2.7w.

### 5.97 A background command is a task of kind `command`

Decided 2026-11-03.

**Decision.** The workbench is `CodeToolConfig.Background`'s host (§5.96): an
approved `exec_command` call with `background: true` becomes a `tasks` row of
kind `command` on the call's own card — no agent, one attempt, the command's
first line as its label. The launcher runs `Command.Run` on the parent's
workspace sandbox, on its own goroutine under the hub's root context; a non-zero
exit or a timeout is a *failed* task whose summary opens with the verdict line;
its ending wakes the parent like any task's. Offered on a chat run of an agent
with `behavior.background_commands` on, never on a task's or a workflow step's
run. A sandbox stop ends the workspace's commands first.

**Rejected.** A hub run for the command — a run is a model loop over a session,
and a command has neither. A new entity beside tasks — the strip, the wake-up
debt, stop and the restart sweep exist for tasks; a kind reuses all of them.
Retrying a command as a task retry — a retry resumes a run from where it
stopped, which a shell command cannot; a second run is a second call. Offering
`background` to task runs — a command under a hidden session wakes nobody a
person reads; the chat run is what can act on the verdict. Streaming the output
to the card — the file in the sandbox is the live view (§5.96).

**Cost accepted.** A restart loses a running command: the sweep fails its row
like any task's, the files stay in the sandbox. The hidden child session every
task gets is empty for a command. The parent's live-task cap counts commands.

Rules: invariant 96.

### 5.98 The working tree is a workspace; a project is only what lives in it

Decided 2026-11-05.

**Decision.** The workbench's unit of working storage is named **workspace** —
the tree a sandbox mounts at `/workspace`, one container each (§5.28) — the
word the SDK already used for that mount point. A **project** is not modeled:
it is whatever a person or an agent puts in the workspace, a cloned repository
or an unpacked directory, with no row, no API and no picker. A session binds a
workspace and its commands start at `/workspace`; going into a project is a `cd`.

**Rejected.** Keeping `project` for the storage unit — `workspace` meant the
mount point in the SDK and the working tree in the workbench: two words for one
thing. A project entity inside the workspace — a row per directory, bound with
the session and rooting its tools there — makes a person create directories the
agent can make itself, and carries a second id through every run, task and
approval for what a `cd` does.

**Cost accepted.** The rename breaks the database (no migration: export the
old volumes first), the REST paths and the event and field names, and renames
the SDK's `docker.Options.WorkDir` to `HostDir` — it always named the host
side of the mount. Getting code into a workspace is the agent's or the
terminal's work; a clone needs the sandbox's network.

Rules: invariant 27.

### 5.99 Tool arguments are shaped for models that do not decode strictly

Decided 2026-11-09.

**Decision.** A tool whose arguments are optional by meaning is built
non-strict, so its schema says which are required: `history_search` requires
none, `history_read` only `id`. The workbench's `todo_write` reads `todos` sent
as a string holding the array as that array.

**Rejected.** Strict history tools require every field. In a real session
a model without constrained decoding omitted the fields described as
optional, so both first calls failed. A global repair for either shape
would change how §2.7h validates every tool.

**Cost accepted.** On OpenAI the history tools lose constrained decoding; their
arguments are flat strings and integers. Other strict tools with fields
optional by meaning stay strict until a log shows the same refusal.

Rules: spec §2.5i, invariant 98.

### 5.100 Tool progress is yielded by the run loop

Decided 2026-11-10.

**Decision.** `ToolContext.Emit` hands its event over an unbuffered channel to
the goroutine ranging the stream, which yields it while it waits on the tool
batch. No other goroutine ever calls `yield`.

**Rejected.** Yielding on the tool's goroutine under a mutex — the consumer's
range body ran on a goroutine it did not start: its panic was recovered as the
tool's failure and the next yield died inside the runtime, `t.Fatal` in the
body ended the wrong goroutine, and §2.0 carried an exception consumers had to
design around. A buffered channel — progress would outrun a slow consumer and
grow without bound.

**Cost accepted.** One helper goroutine per tool batch launches the calls and
waits for them: `errgroup.Go` blocks at the concurrency limit while the calls
already running still have progress to drain. `Emit` returns when the loop
takes the event, not when the consumer is done with it.

Rules: spec §2.0, §2.7g.

### 5.101 A handler returns its failure, and one table answers it

Decided 2026-11-10.

**Decision.** Every REST handler in `cmd/agents-server` is
`func(*gin.Context) error` behind `wrap`, and a helper that can refuse returns
the error. `classify` maps once what any route can meet: the store's
sentinels, and the bridge's refusals to start or resume work on a session
(busy, being deleted, at its task cap, a binding that cannot work or lost its
race, a draining server). A handler that knows a better answer returns it as
an `apiError`.

**Rejected.** Helpers that write the response and return `false`, with an
error mapper per handler file — the mappings had drifted: one malformed id was
404, 400 or 500 by route, and an owner that moved was 409 on one delete and
500 on another. Replacing gin with `net/http` in the same change — dependency
hygiene, not the cause of the drift, and a framework swap would have hidden a
status change inside it. A lifecycle mapper beside each handler that starts
work — the sets drifted the same way: a workflow run answered 500 for the
session being deleted and the server draining, where a trigger firing the
same workflow answered 409 and 503.

**Cost accepted.** A store sentinel reaching a handler that used to force 500
is now answered by the table: a 404 or 409 where a 500 was. Errors one
operation owns (a stale or void approval, a task that cannot be retried, a
disabled trigger, an unavailable workflow) are still mapped beside its handler.

Rules: workbench invariant 100.

### 5.102 The server ships with two build tags

Decided 2026-11-10.

**Decision.** `agents-server` is built with `nomsgpack` and
`validator_novalidatefn` (the Makefile's `TAGS`, `.goreleaser.yaml`'s `tags`).
The second removes the one method lookup by name in the binary, which made the
linker keep every exported method of every reachable type; the first drops
gin's MessagePack codec, which nothing uses.

**Rejected.** Shipping untagged — 72.8 MB where the tagged binary is 36.3 MB
(darwin/arm64, stripped), most of the difference provider-SDK methods no code
calls. Replacing gin, cobra or the provider SDKs to shrink it — the tags remove
the cause, and what those four still cost is a fraction of what is left, for a
rewrite of the HTTP layer and of the SDK's canonical types.

**Cost accepted.** A plain `go build` or `go install` is twice the size and
otherwise the same program. validator's `validateFn` tag panics under the tag;
the handlers bind with `required` alone. A new dependency that looks methods up
by name would undo it without a word, so `scripts/binary-size.sh` holds the
built binary to a budget in CI.

Rules: workbench invariant 101.

### 5.103 `RunControl` is a struct, and a nil one resumes afresh

Decided 2026-11-10.

**Decision.** `RunControl` is an exported struct with unexported fields: `Run`
and `ResumeRun` return a `*RunControl`, and `ResumeRunWith` takes one. Its
zero value is an empty control, and a nil control to `ResumeRunWith` resumes
as `ResumeRun` does, on a fresh control seeded from the state.

**Rejected.** An interface over its one implementation — `ResumeRunWith` needs
the queue itself, so it asserted the caller's value back to the concrete type
and panicked on any other. Sealing that interface with an unexported method —
the assertion goes, and what is left is a struct spelled as an interface.
Refusing a nil control with a `*UserError`, or letting it dereference inside
the loop — nil says there is no handle to keep, which `ResumeRun` already
answers.

**Cost accepted.** A host that fakes the control in a test declares the
methods it calls as an interface of its own, as the workbench's run hub does.
A host can build an empty `RunControl` and resume under it; like any control
passed in, it is not seeded from the state's `PendingInput`.

Rules: spec §2.11b.

### 5.104 A run's trace closes before its stream's last yield

Decided 2026-11-10.

**Decision.** A fresh run and a resumed one end through one tail, `runner.run`:
`execute` closes the trace as it returns, and only then does `finishStream`
yield the terminal event or error. A consumer acting on either sees a finished
trace.

**Rejected.** Closing after the last yield, as the fresh path's deferred
finish did — the trace stayed open for as long as the consumer took over the
completion. A tail per path — `Run` closed after the yield and `ResumeRun`
before it, so a `Processor` acting on `OnTraceEnd` saw the two disagree.

**Cost accepted.** `OnTraceEnd` runs on the consumer's goroutine ahead of the
terminal event, so a `Processor` that blocks there delays the result by as
long.

Rules: spec §2.0.

### 5.105 A task refusal is a sentinel; the one whose field is read is a type

Decided 2026-11-10.

**Decision.** `agents/tasks` names its errors the way Go does: a refusal whose
fields no caller reads is a sentinel `ErrX`, returned wrapped so the limit or
status is in its message; `AlreadyFinalError` stays a type because a host reads
its `Status`.

**Rejected.** Struct types under `Err*` names — the name promises `errors.Is`,
so one switch mixed `errors.Is` and `errors.AsType`. Renaming all five to
`XError` types — four would export a field nothing reads. Five sentinels — a
finished task's status would then travel only in the `*Info` returned beside
the error, which a caller that returns early on `err != nil` never looks at.

**Cost accepted.** A refusal states its limit in the message only; a caller
that wants the number reads its own configuration (`Manager.MaxAttempts`, the
`MaxConcurrentPerParent` it supplied).

Rules: spec §2.13.

### 5.106 Opening a database and binding a session are separate calls

Decided 2026-11-10.

**Decision.** The `sessions` package opens a database with `OpenSQLite(dsn)` or
`OpenPostgres(sqldb)`, which return the `*bun.DB`, and binds a session to it
with `New(db, id)`. No constructor does both.

**Rejected.** `NewSQLite(dsn, id)` / `NewPostgres(sqldb, id)` returning a
session and the database together — a repo, a task store or a second session
needs the database and no session, so the caller invents an id to get it
(seven of the package's own tests passed `"unused"`). Keeping both pairs — two
ways to open one database, and the combined one is the shape that stops
working at the second session.

**Cost accepted.** The one-session quick start is a line longer.
`OpenPostgres` is a single `bun.NewDB` call; it stays so a consumer names no
bun dialect package.

Rules: spec §2.5e2 (the SQLite pool cap, which `OpenSQLite` applies);
[Sessions](../howto/sessions.md#sql-sessions-sqlite--postgresql).

### 5.107 A store exports a generic write only when it is correct for it

Decided 2026-11-10.

**Decision.** `CrudStore[T]`'s writes are unexported, and so are the scoped
helpers (`setScopeOf`, `setOwnerOf`, `deleteOwnedBy`). A store exports one as a
one-line forwarder only when the plain insert, overwrite, delete, scope flip or
transfer is that entity's whole contract; the reads (`Get`, `List`) stay promoted.

**Rejected.** Exported generic writes shadowed per store — embedding promoted
`Delete` onto `AgentConfigStore`, where it skipped the cascade `DeleteOwnedBy`
performs, and the embedded field reaches the generic method past any shadow.
A named field instead of the embedding — the handlers' generic helpers take a
`*CrudStore[T]` from every scoped store, and the promoted reads would each
need a forwarder.

**Cost accepted.** A one-line forwarder per plain write on seven stores, and a
test outside the package seeds a row its store would refuse in SQL. The
handlers' shared helpers take the store's own write as an argument.

Rules: workbench invariant 103.

### 5.108 The bridge's dependencies are validated once

Decided 2026-11-10.

**Decision.** `bridge.NewRunner` returns an error for an `AgentDeps` missing
any dependency the composition root injects, and the bridge stops nil-checking
them. The stores arrive as one `store.Stores`; the tools a build attaches are
the Runner's own methods, so the build (`BuildFullAgent`) is one too. Tests
build the complete set over the test database (`testRunner`,
`bridgetest.NewRunner`) instead of a partial one.

**Rejected.** A nil check at each use, so that a test may inject three stores —
each check's fallback was a second behavior production never ran, and one
(`persistInterruption`) announced a pause it had not recorded. A `validate` the
composition root calls beside the constructor — a second caller could forget
it. A panic in the constructor, as `providers.NewChatGPTOAuth` does — `run`
already returns startup errors, and an error names every missing field at once.
Sixteen store handles listed one by one — each wraps the same database, and
the list was copied by hand in three places. Runner-bound callbacks written
into the caller's set by `NewRunner` — they existed so a free function could
build an agent, and gave it the precondition "a set a Runner was built on".

**Cost accepted.** Every bridge test runs with every store and both connection
managers wired, so a built agent carries the task tools whether or not the test
is about them. The six non-store dependencies are written twice: the bridge's
own tests cannot import `bridgetest`. The stores are checked as one field: a
`store.Stores` built by hand with a store missing is not caught.

Rules: workbench invariant 104.

### 5.109 Process configuration is a value

Decided 2026-11-10.

**Decision.** The server's flags are defined without variables and read once,
by `loadConfig`, into a `config` that `serve`, `newAuth` and `newServer` take
as an argument. It resolves the environment fallbacks and refuses every flag
combination that needs no database to refuse.

**Rejected.** Eighteen package-level flag variables read by the wiring
functions — the `--auth` matrix sat inside `newAuth`, behind an open database,
so only `dbTarget` had a test and a refused start had already created the
database and its local user. A configuration library (viper) — five variables,
each one flag's fallback, do not need a second precedence system. Validating
`--trusted-proxies` in `loadConfig` too — gin's engine is its parser, and a
second one would drift from it.

**Cost accepted.** A start with several things wrong reports them in a new
order: the flag errors come first, ahead of a log-format or a bind error. An
all-blank `--trusted-proxies` now counts as unset and draws the `--base-url`
warning.

Rules: workbench invariant 105.

### 5.110 An agent tool takes one input shape

Decided 2026-11-10.

**Decision.** `Agent.AsTool` is the only agent-as-tool constructor: its
arguments are `{input: string}`, and the string is the nested run's input
verbatim. A streamed parent sees the nested agent's messages as tool progress;
nothing else of the nested stream is exposed.

**Rejected.** `AgentAsTool[Params]` with a pluggable input builder — typed
arguments had to be rendered back into prose for the nested model (a preamble,
fenced JSON, a schema summary or the full schema), about 250 lines with no
caller outside its tests. An `OnStream` callback — a dispatcher goroutine, a
buffered channel, a cancel flag and a panic recover, to deliver events a
streamed parent already receives through `ToolContext.Emit`.
`RunResult.AgentToolInvocation` — it told an output extractor the call it was
already closed over.

**Cost accepted.** A caller that wants typed arguments builds the `Tool` with
`NewTool` and runs the agent in its body, giving up what `AsTool` wires: usage
folding, trace nesting and approval propagation from the nested run.

Rules: spec §2.7h, §2.8.

### 5.111 The runner exposes no per-turn input hook

Decided 2026-11-10.

**Decision.** A turn's resolution (model, settings, instructions, tools,
handoffs, output schema) and its input are the runner's own: no hook replaces
them and no accessor publishes them. `ShouldStopAfterTurn` is the one
turn-boundary hook; `ModelOptions.InputFilter` is the one place a caller edits
what a model call sends.

**Rejected.** `PrepareNextTurn` returning a replacement `TurnSnapshot` — it
needed an exported snapshot type and the rule "the runner owns `Input`" to stop
a copied snapshot replaying the previous turn, and had no caller outside its
tests. `RunContext.TurnInput()` — a mutex-guarded copy of the request,
published at three sites so a tool could read back what `InputFilter` is
already handed; no caller.

**Cost accepted.** Changing the model or dropping tools for one turn without a
handoff has no direct spelling: `Tool.IsEnabled` and dynamic instructions are
evaluated per turn, and the model is the agent's.

Rules: spec §2.2 (step 1, retired), §2.3a, §2.3b.

### 5.112 A sandbox runs a command one way

Decided 2026-11-10.

**Decision.** `Sandbox.ExecStream` is the one way a backend runs a command:
output goes to the caller's writers as it arrives. `sandbox.Exec` is that call
into two buffers capped at `ExecRequest.MaxOutputBytes`, written once for
every backend.

**Rejected.** `Exec` on the interface with `ExecStreamer` as an optional
capability — all three backends implemented both, each with the same wrapper,
and `exec_command` type-asserted for an interface nothing lacked. A second,
buffered path in docker's ephemeral mode (wait, then read the stored log) — it
duplicated the follow-the-log path and its timeout handling, and the two
disagreed about a broken log read.

**Cost accepted.** A backend that can only return output after the fact writes
it to the writers at the end. In docker's ephemeral mode a log read that
breaks on a command that exited is now an error for a streaming caller too,
where it used to cost only the missing output.

Rules: spec §2.7m.

### 5.113 The local sandbox always has a working directory

Decided 2026-11-10.

**Decision.** `LocalSandbox` is configured as a struct literal. With no
`WorkDir` it works in one temp directory, made on first use, shared by every
command and file operation, and removed by `Close`. The child environment is
PATH, HOME and TMPDIR plus the request's, with no opt-out.

**Rejected.** A fresh temp directory per command with the file operations
refusing (`ErrNoWorkDir`) — two modes in a development backend, and a model
whose `write_file` failed where `exec_command` worked. `NewLocal` plus
`NewLocalWithOptions(LocalOptions{…})` — two constructors and an options type
for two fields. `InheritHostEnv` — a switch to leak the host environment into
model-run code, set by one test.

**Cost accepted.** Files a command leaves behind are visible to the next
command of the same sandbox; a caller that wants a clean directory per
command makes a sandbox per command. A sandbox that is never closed leaves
its temp directory.

Rules: spec §2.7q.

### 5.114 exec_command has no command filter of its own

Decided 2026-11-10.

**Decision.** `CodeTool` refuses nothing by pattern. What a person is asked
about is `NeedsApprovalFunc`'s decision; what a command can reach is the
backend's.

**Rejected.** `CodeToolConfig.Policy`, allow and deny regular expressions
checked before the approval gate — a text match blind to shell semantics, so
never a boundary, and no caller set one: the workbench gates commands through
the approval function, which already sees the same arguments.

**Cost accepted.** A caller that wants a static deny list writes it inside
its `NeedsApprovalFunc`, or wraps the tool's `OnInvoke`.

Rules: spec §2.7j (retired), §2.7l.

### 5.115 The SDK branches a session and copies none

Decided 2026-11-10.

**Decision.** `Session.Branch` is the SDK's one tree operation. Copying a
branch into another session is the host's: read it with `ActiveBranchOf` or
`PathToLeaf` and `Append` it to a fresh session, entry ids kept.

**Rejected.** `session.Fork` — no caller outside its tests; the workbench
forks inside its own store, in one transaction with the rows that follow a
session. Keeping `ReplaceEntries` and the optional `AtomicReplacer` without
it — the whole-history replace existed only so a fork target was never seen
cleared but unfilled, and it was the one write that re-issued sequence numbers
to entries that stayed. `Session.PathEntries`, `Leaf`, `State` and `Stats` —
forwarders over `ActiveBranchOf`, `LeafOf` and folds nothing read.

**Cost accepted.** A host's copy into a NON-empty session is an append, not a
replace: it clears first and owns the gap between the two writes. An
`EntryKindCompaction` projector override no longer replaces a checkpoint's
rendering.

Rules: spec §2.5c, §2.5d, §2.5e2.

### 5.116 The MCP client has one constructor, and the transport is the caller's

Decided 2026-11-10.

**Decision.** `mcp.NewWithTransport` is the only constructor: the caller builds
the go-sdk transport — `mcpsdk.StreamableClientTransport`,
`mcpsdk.CommandTransport`, an in-memory pair — and what belongs to it (the
OAuth handler, the subprocess command) is set there. `Options.ToolFilter` is
the one tool filter, and a tool's input schema is sent as the server gave it.

**Rejected.** `NewStdioServer` / `NewStreamableHTTPServer` — each wrapped one
go-sdk struct literal, had no caller and no test, and `Options.OAuthHandler`
existed only to feed the second. Static `AllowedTools` / `BlockedTools` beside
`ToolFilter` — two mechanisms for one decision, the lists never set.
`Options.Strict`, `ClientName`, `ClientVersion` — never set.

**Cost accepted.** An embedder imports the go-sdk's `mcp` package to name a
transport (the module already requires it); a static allow-list is a
three-line `ToolFilter`.

Rules: [MCP](../howto/mcp.md#connecting-a-server).

### 5.117 An entry store is bound to one session

Decided 2026-11-10.

**Decision.** `store.EntryStore` always addresses one `session.Ref`: its
methods take no ref, a fork is the source store's `ForkSession`, and a caller
holding only an id opens the store with `SessionStore.OpenEntries`.

**Rejected.** A shared handle beside the bound one (`NewSharedEntryStore`) —
sixteen methods took a ref and ignored the receiver's, so a bound store could
be handed another session's ref and nothing said which one a call meant; nine
call sites passed the same ref twice. Resolving the generation inside each
method from a bare id — a second read of a row the caller usually holds, with
a delete-and-recreate between the two answering for the wrong session.

**Cost accepted.** A handler opens a store per request instead of holding
one; a read across sessions (`EndedInError`) lives on `SessionStore`.

Rules: workbench invariant 106.

### 5.118 The per-parent task cap has one gate

Decided 2026-11-10.

**Decision.** `max_tasks_per_session` is enforced by the SDK task manager
alone, at spawn and at retry, counting the parent's non-terminal task rows
under its spawn lock. The run hub admits a task's run without counting.

**Rejected.** A second count in `RunHub.register`, over the hub's live task
runs — it predates the manager's per-parent lock, which already makes "count,
then create" one decision for concurrent spawns in a turn. It also applied to
every run of a task: a workflow's next step was refused, and the execution
failed, when the cap was lowered under it. Its own error type
(`bridge.ErrTaskLimit`) needed a mapping in three handlers beside
`tasks.ErrTaskLimit`.

**Cost accepted.** A stopped task's row is terminal before its run has
unwound, so for that moment a parent has one more run in the hub than the cap
allows. The spawn lock is this process's (scope, Roadmap: multiple instances).

Rules: workbench invariant 107; spec §2.13.

### 5.119 A fold is read from its checkpoint, not from the row

Decided 2026-11-11.

**Decision.** The workbench drops an entry from the model's view only when a
checkpoint on the active branch names it. `entries.compacted` stays as a hint
that lets the read skip a folded body; it decides nothing.

**Rejected.** The row flag as the fold — it is one bit for every branch, so
regenerating from a message the pass kept left the checkpoint on the old
branch and the folded rows still hidden: the model read neither the history
nor its summary. Clearing the flag when the tip moves — two branches share the
row and want different answers. "Compacted, and a checkpoint later on the
branch" as the rule — an earlier checkpoint that kept the row satisfies it.
Returning every row for `Session.ContextEntries` to fold — every turn would
read every folded body.

**Cost accepted.** A branch that left its checkpoint behind reads its whole
history, with one more query per read, until its own pass folds it. A fork
rewrites the ids its checkpoints name; one made before this names its source's
ids and reads unfolded until its next pass.

Rules: workbench invariant 108; spec §2.5f.

### 5.120 The workbench stores sessions itself

Decided 2026-11-11.

**Decision.** The workbench's `store.EntryStore` implements `session.Storage`
over its own tables. It shares `agents/session` helpers (`PrepareAppend`,
`LeafOf`) and the `sessiontest` storage and repo suites with the SDK's
`sessions` package.

**Rejected.** Using the SDK's SQL store in the workbench would require hooks
for workbench-only columns (`run_id`, `source_model`, `usage`, `est_tokens`,
`compacted`), session ownership, agent and workspace associations, and
transactional forks. Moving the workbench store into `sessions` would couple
the SDK to the workbench in the same way (scope §1.2).

**Cost accepted.** Two SQL implementations of one interface. The shared suites
hold them together, so a storage bug fixed in one adds its case to
`sessiontest`; what the suites cannot reach — the workbench's fold and fork —
is the workbench's alone to test.

Rules: [architecture](architecture.md#packages).

### 5.121 A trigger's delivery is a debt, like a task's result

Decided 2026-11-16 (workbench invariant 110).

**Decision.** A tick and a signed webhook call are written as a `wakeups` row
of kind `trigger` before anything starts, tried at once and again wherever the
waker drains. A session busy or paused on an approval, the task cap and a
shutdown leave the row pending; one start carries a trigger's backlog. The
row's unique key is the webhook's replay guard.

**Rejected.** The call it was: a tick onto a busy session was lost, a webhook
answered `409` and relied on its sender, and the guard was a map a restart
emptied. A table of its own: the session cascade, the restart drain and the
retention prune would each exist twice. A column for the delivery key: a
schema change recreates the database (§5.59), and `attempt` already means
"the try that owes this". Settling after the start, as a task's result does:
a workflow's start holds no session, so two drains could both make it.
Queueing a person's fire: someone is there to read the refusal.

**Cost accepted.** A crash between the claim and the start loses that
delivery, where a task's result would be delivered twice. Deliveries behind an
unanswered approval wait as long as it stands — twenty to a webhook trigger,
one tick to a cron. A sender that read anything but `201` as failure now sees
`202`.

Rules: [invariant 110](workbench-invariants.md)

### 5.121b A queued delivery keeps its original destination

**Decision.** Record the target kind and ID in the trigger wake-up's unused
`inherit` field alongside its session ID. Admission locks the trigger and
checks the destination seen at verification. The batch uses the brief read
under that lock so a slow webhook cannot apply superseded instructions to
new arrivals. Disabling or retargeting cancels pending rows. Clearing the
binding on claimed rows also prevents a busy start from returning them to
the queue after another edit.

Only an inert receipt follows the trigger. Before serving requests, startup
also moves unbound legacy receipts to the surviving trigger's session and
clears their payloads. Session deletion and retargeting both take trigger
locks before wake-up locks to avoid a PostgreSQL deadlock.

**Rejected.** Re-reading the trigger ID alone can send a queued payload to
another conversation. Checking only the session misses an agent or workflow
change. A fire advances `updated_at`, so using that timestamp as a revision
would discard valid work. A new column would require recreating the database.

**Cost accepted.** Old queue entries without a verifiable target are cancelled
on upgrade. Work already claimed can start at its original destination.

See [invariant 110](workbench-invariants.md) and the
[trigger contract](../reference/protocol.md#workflows--apiv1workflows).

### 5.122 A tick missed while down is made up once

Decided 2026-11-16 (workbench invariant 111).

**Decision.** At start, a cron trigger whose schedule had a tick due since it
last fired or changed gets ONE delivery, keyed as that tick would have been,
however many came due. It is the same debt any tick is (§5.121).

**Rejected.** Not replaying, as before: a process that is not always up — a
laptop, a restart at the wrong minute — never runs "every day at nine". One
delivery per tick missed: a week down is seven turns of one brief. A durable
next-fire column the scheduler polls: a schema change (§5.59) for what
`updated_at` already answers, since a recorded fire and an edit both move it.
A cutoff age: a weekly tick six days late is still that week's.

**Cost accepted.** A start can open with a turn for every cron trigger. A tick
that waited and was never recorded is made up again at the next start, where
it folds into the one still waiting or is refused as a replay.

Rules: [invariant 111](workbench-invariants.md)

### 5.123 A person's memory is a scope of its own

Decided 2026-11-18 (workbench invariant 112).

**Decision.** `user` is a fourth memory scope, keyed by the person: injected
into every agent's instructions on that person's runs, under a heading of its
own, and read and written over the API by them alone. The model proposes it
through the approval gate agent memory uses (§5.62), where the agent sets
`memory_user_write`, off by default.

**Rejected.** Agent memory for it: it is per agent, and on a shared agent it
reaches every user and is its editor's to write. Global memory: the admin's to
write, and everyone's to read. A table of its own: the scope key already
separates the rows (§5.62). The model's writes wherever the memory tools are:
a reset mode turns those on, so the scope would arrive as a default with no
measured gain (§5.82). The admin reading a member's: a
session's memory is not the admin's either.

**Cost accepted.** A second switch beside `memory_agent_write`. The injection budget
follows §5.124. A proposal in a turn nobody watches parks the session on its
approval, and a trigger's deliveries wait behind it (§5.121).

Rules: [invariant 64](workbench-invariants.md), [invariant 112](workbench-invariants.md)

### 5.124 Memory files share one atomic change contract

Decided 2026-12-20.

**Decision.** Implicit directories keep existing keys intact. Stores plan and
commit a change under one lock. An approval pins each affected file version
or the absence of the file. An agent with a reader gets an index and paths.
A build without a reader keeps a bounded body budget.

**Rejected.** Separate physical files would split a session fork across stores.
Reading, editing and writing in separate calls could overwrite a concurrent edit.
Always sending every body would charge every turn for the entire archive.
Sending just paths to a handoff target would make its memory inaccessible.

**Cost accepted.** A tool-enabled agent must fetch details outside the index.
The SDK store contract and tool arguments require a minor release. A stale
proposal needs another approval.

Rules: spec §2.5i and workbench invariants 64, 113.

### 5.125 A Slack installation borrows a team identity

**Decision.** One administrator owns the credentials and the resulting
sessions. The installed app identifies the audience. The initiating member
and delivery target belong to the run. Local participation in an IM session
uses the same restricted tools. A private fork copies the chosen history
into an ordinary session and drops the workspace and Slack mapping.

A shared administrator inbox would make direct messages searchable by
unrelated staff. Mapping members to personal workbench accounts would
silently import private tools, memory and standing grants into public work.

Creating a DM location says nothing about what its member has seen. A
schedule can create one and stay silent. Use the posted disclosure receipt
as evidence. Include the notice in a scheduled opening message so a follow-up
always belongs to the report's thread.

**Cost accepted.** A designated operator can see DMs. Deleting the conversation
with the disclosure receipt can cause the next DM to repeat the notice.
Changing staff requires a new connection.

### 5.126 Track each request and each physical reply

**Decision.** Acknowledge a Slack request after committing its unique receipt.
Reserve the session through the existing hub before claiming that receipt.
A pause keeps its place in the thread. Each completed answer creates its own
ordered outbox entries in the transaction that records the outcome.

A follow-up inside an existing SDK run could consume two requests and emit
just one final answer. Replaying a crashed run could repeat a tool side
effect. Even a lost HTTP response can mean the audience received a message.
If a local write fails after Slack accepts a post, the same version can
commit the receipt only once. A periodic check also finds sends left in
progress after the write budget expires. Rotating the history checks lets
older posts make progress even when some references are missing.

**Cost accepted.** Uncertainty blocks progress in that thread until verified
by matching remote metadata or resolved by the owner. Other threads continue.

Rules in workbench invariants 114–117.

### 5.127 Relay authority travels with the posted request

**Decision.** Resolve a peer event through the sender's last posted fragment,
including the addressed recipient, original human and generation. Count a
hop at admission under the shared thread row. Only a newer human message
can reopen the relay budget. Never trigger a local second copy.

The most recent speaker can change while an earlier model is thinking.
Using that speaker as the caller would let the first person borrow the
second person's access. A limit on each bot would multiply with fan-out.

**Cost accepted.** An early event waits for the sender's receipt. A stale
generation can lose the opportunity to notify another assistant.

### 5.128 Bind an approval to a single interruption

**Decision.** Workbench decisions name the run, call and public approval
version. Slack receives an independent random button reference. Confirm the
actor, installation, audience and posted card on every click. Claim the
pending decision before resuming any work, even for a single-use grant.

Model call IDs may recur across runs and across pauses. A stale button could
otherwise approve a new operation. Keeping one copy of the pending SDK state
also gives expiry and the two interfaces the same authority.

A private request can also notify one explicitly selected reviewer. Existing
in-thread approvers gain no visibility into other members' DMs on upgrade.
Give the notification a separate token and delivery receipt tied to the
same decision. Send only the requester's Slack identity and fixed summary.
Keep private previews in the workbench. Losing the notification cannot
block delivery to the requester or prevent an owner decision.

**Cost accepted.** Older clients need an update before deciding any
versioned call. Only unversioned ordinary pauses keep the legacy path.
The thread can show a stale button until Slack acknowledges its update.

See [Approvals](../reference/protocol.md#approvals--apiv1approvals).

### 5.129 Publish a scheduled conversation on its first receipt

**Decision.** Use the existing trigger clock with a distinct execution record
for each due time or manual request. Start in a hidden session. Only the
opening fragment may create a Slack thread. Its receipt binds the session
and makes it visible in one transaction. The last receipt settles delivery.

The model can ask for approval, stay silent or finish while Slack is offline.
Publishing on model completion would give people a thread that may never
exist. A reply can also reach the socket before the post returns.
The owner's approval inbox therefore lists pending calls independently
of publication. A site pause closes withheld approvals through the normal
stop path. Leaving them open would offer a decision that cannot resume.

**Cost accepted.** While an opening receipt is uncertain, unbound replies at
that location can wait for reconciliation. Pausing proactive posts withholds
unsent work even after an operator resumes the clock. A post already in
flight can still arrive.

### 5.129b Retry the local IM outcome for one execution segment

**Decision.** Keep a failed outcome and its planned posts together in
memory. Retry the local transaction once within the write budget, then
once per minute while the database is unavailable. Check the installation
revision, session generation, run status and pause counter under lock.
A pause also holds a shared lock on its pending approval through commit.
A stop or expiry claims that row first, so a delayed pause cannot strand
the thread after the approval is gone.
Keep a completed result local if its installation changed before commit.
Only failed writes enter live recovery. A busy thread can legitimately
run for a long time. A run ID alone can name a later segment after approval.

Repeating execution could repeat tool effects. Reconstructing an answer
from the transcript could publish partial or private text. The existing
outbox owns every Slack send, including uncertain receipts (§5.126).

**Cost accepted.** A blocked run holds one result in memory and can occupy
capacity until the write succeeds. Restart loses uncommitted results.
After restart or a failure to load the segment, restore a saved approval
or mark the run interrupted.

See [workbench invariant 117](workbench-invariants.md).

### 5.130 Separate delegation from starting a conversation

**Decision.** Let the installation name eligible background agents and
workflows. A task keeps the parent run that authorized it through steps,
retries, approvals and wake-ups. Only the parent can deliver its result.
Direct SDK handoffs stay disabled for IM.

For work a person can continue, create a visible local session with the
same binding. Recheck the parent generation when taking an instruction.
Only its direct creator can send or stop through the tools. A reader can
see other visible conversations within its own scope.

A session identifies a conversation that can receive work from different
audiences. The last active speaker cannot establish which of them should
receive an earlier task's result.

**Cost accepted.** Local instructions wait behind active turns and approvals.
A derived session cannot delegate to another session through these tools.
Use a background task when the caller needs a result automatically.

### 5.131 Pin one-time checks to the original thread

**Decision.** Keep the trigger clock and execution history. Store the
original thread, session generation and installation revision alongside the
schedule. A check has one fire key and a 15-minute window to start. Once
claimed, it follows the same approval and cancellation rules as a live turn.

**Rejected.** Starting a new conversation on each tick loses the original
audience. Reusing an execution ID after rescheduling lets a connector start
an obsolete snapshot.

The clock can fire while a previous answer is awaiting delivery. Editing
an unclaimed check replaces its queued snapshot under the schedule lock. A
connector holding the old execution ID cannot start the new check early.
The clock expires waiting checks even while the Slack socket is offline.

**Cost accepted.** An installation edit can change the agent, audience or
tools. The owner must schedule a fresh check after that change. There is
no automatic retargeting and no fallback to a new top-level message.

See [workbench invariants 117 and 120](workbench-invariants.md).

### 5.132 Verify each direction of a Slack file transfer

**Decision.** Images from one message belong to one request. Keep their
ordered references across approval pauses and fetch every file again under
the original authority. Skipping a file could change the meaning of a
positional comparison. Check the whole set before model submission and
bound both the input and re-encoded sizes. Decode one image at a time.
Confirm a DM disclosure for the selected provider revision before
releasing any image to the model. A previous plain-text notice cannot
establish which provider the disclosure covered.

A long reply can travel as a Markdown file. Slack can confirm a
share without returning a message timestamp. Keep the file ID and delivery
stage to verify an uncertain share in the same thread and to exclude its
preview from future context. Fall back to text only while it is certain that
the file was never shared.

**Rejected.** Archiving the image with other attachments would make it
available beyond the original request. Retrying an ambiguous share as a
text reply could publish the same answer twice.

**Cost accepted.** A person may see another disclosure after an upgrade.
An uncertain share can hold later replies for review. This avoids sending
both the file and a second copy of its contents.

See [workbench invariants 114 and 117](workbench-invariants.md).

### 5.133 Bind bulk approval to the reviewed pause

**Decision.** Send the run, approval version and complete set of eligible
call IDs with the decision. Compare them to the pending calls and verify
the restored interruptions before granting anything. Include the stored
calls in the claim because an upsert can preserve the creation time.

**Rejected.** Looking up the current pause by session can authorize calls
the user never saw. Even the run and call IDs can recur on the next pause.
A version alone would let an incomplete view approve hidden calls.

**Cost accepted.** Older clients must refresh before approving a batch.
Pauses without a version still allow individual decisions. A stale page
must fetch the current calls and ask the person to review them again.

See [workbench invariant 123](workbench-invariants.md) and the
[approval protocol](../reference/protocol.md).

### 5.134 Keep reasoning with the model that can replay it

**Decision.** The workbench records the configured provider ID alongside
each new session item in the entry JSON. During replay, a provider change
or a model change drops Responses reasoning and strips provider-assigned
item IDs. Chat uses the destination checks in [§5.147](#5147-chat-reasoning-belongs-to-one-destination).
The SDK's explicit `ReasoningItemIDOmit` policy uses
`param.Omit` on a request copy.

**Rejected.** Sharing a wire format cannot establish that one provider
can consume another's opaque reasoning. Deleting the ID alone lets the
Go client serialize a required field as an empty string. Fabricating a
replacement ID would misrepresent the source.

**Cost accepted.** A switch can lose reasoning even when two models could
have shared it. Older entries have only the model name for comparison.
The recorded provider is the run's configured provider. For Responses
it cannot identify an individual fallback response. Existing databases need no migration.

See [spec §2.1b](../reference/spec.md#21b-items) and
[workbench invariant 88](workbench-invariants.md).

### 5.135 Use the adapter's retry classifier in the workbench

**Decision.** When an agent enables retries, bind the resolved provider's
error classifier and retry delay reader to its retry policy. Keep the
SDK default and the separate fallback configuration unchanged.

**Rejected.** The general SDK default retries ordinary invalid input.
Parsing error text duplicates the adapters' typed HTTP error handling.

**Cost accepted.** Each registered backend must provide its own policy
hooks. An explicit server retry hint can override status-based behavior.

See [§5.22](#522-retry-policy-lives-in-one-layer) and
[workbench invariant 124](workbench-invariants.md).

### 5.136 Settings controls communicate when edits take effect

**Decision.** Use switches for immediate settings and checkboxes for
draft options. Resource editors compare editable values to the opening
draft. Keep Delete at the start of the action row when available, with
Cancel before the primary action. Expanding Settings resizes the same
mounted dialog.

**Rejected.** Using a switch for every boolean makes it unclear what
Cancel will undo. Input events miss button-based edits. A separate
full-screen route would need to transfer every open draft and scroll position.

**Cost accepted.** Editors must include each editable value in their draft
comparison. The expanded layout leaves space beside the content on wide screens.

See [workbench invariants 41, 51 and 66](workbench-invariants.md).

### 5.137 Workflows and IM adapt to the available pane

**Decision.** Keep lists, editors and read-only details aligned within
each hub. Use the pane width to switch comparable rows between a table and
a compact list. Keep expandable rows for workflows, triggers and records
with detail to inspect. Measure the visible content column to choose
between a workflow diagram and its branch text. Follow the Settings draft
rules in hub editors and register nested dialogs with the hub's navigation
guard.

**Rejected.** A viewport breakpoint misses a wide sidebar. Independent
editor widths shift fields when opening a row. Keeping pending requests
in a row component loses retry state when the table becomes a list.

**Cost accepted.** Each table needs a compact rendering. Both use the same
actions and request state. Draft comparisons must account for optional
values the server omits.

See [workbench invariants 41, 51 and 66](workbench-invariants.md).

### 5.138 Keep the Inspector usable beside the conversation

**Decision.** Reserve 360px for chat beside a docked Inspector. Limit the
displayed width to the space left after the sidebar, preserving the saved
preference. Use an overlay when a 280px Inspector cannot fit or on mobile.
Use dividers between tasks and exchanges. Align task titles across kinds
and keep exchange counts ahead of status messages. Show a short error
on hover or focus and let the same control reveal the original for copying.
Keep task retries separate from opening a failure.

At 360px of Inspector width, span names, bars and durations share a row.
Narrower panels put the bar below the name. At 640px the time axis gets
more space and workflow steps switch to columns. Expanding a span shows
its full label and figures without shifting the time axis.

The desktop IM source row and detail back row share a 40px height plus
one border pixel. Grouped actions, status messages and rejection reasons
use the space below. Selecting an ID reveals its full value and activity.
Keep the list position and focus for the return from detail.

**Rejected.** Viewport breakpoints alone miss sidebar resizing. Saving a
temporary width discards the user's choice. A second line for every bar
at the default width makes nearby calls harder to compare. A hover-only
error hides details on touch screens.

**Cost accepted.** The overlay covers chat until dismissed. Expanded
controls take vertical space in exchange for readable steps and actions.

See [workbench invariants 22, 79 and 94](workbench-invariants.md).

### 5.139 Separate button size from the mobile tap target

**Decision.** Give Inspector, Workflow and IM actions transparent space
around the visible button. Let the button own that space so taps, keyboard
activation and disabled states use the same control. Keep the two halves
of Reject joined and extend the arrow's target away from the shared edge.
Apply the same sizing to action dialogs rendered outside the panel.

**Rejected.** Enlarging the visible button crowds compact rows. Extending
the target without reserving space can send a tap to a neighboring action.
Using panel width would also resize controls on a narrow desktop pane.

**Cost accepted.** The action row still needs room for the entire target.
Grouped actions can wrap below the tabs on small phones.

See [workbench invariant 125](workbench-invariants.md).

### 5.140 Group auxiliary information by meaning

**Decision.** Use `InlineMeta` for related fields in the workbench.
Allow independent fields to wrap with a gap, stack longer descriptions
and use a decorative middle dot between short values that stay together.
For example, an exchange pairs token and span counts. A generation uses
a definition list for comparable metrics and a disclosure for long IDs.
Keep model changes, fallback and incomplete status visible.

**Rejected.** Joining every field into one string leaves punctuation at
line breaks and prevents independent alignment. Splitting formatted text
can corrupt names or IM receipt headers that contain the same punctuation.

**Cost accepted.** Stacked summaries use more vertical space. Reading a
request ID takes an extra action.

See [workbench invariant 126](workbench-invariants.md).

### 5.141 Give each workbench view one address

**Decision.** Use the same destination for a hub button and its first tab.
Keep the Inspector list path in detail links. Include the mobile Settings
directory in the URL so reloading returns to the same place. Validate the
underlying view before applying the Settings parameter.

**Rejected.** Remembering the active tab makes the button's destination
depend on earlier clicks. Keeping the last section in the URL while the
directory is visible reopens the wrong panel after a refresh.

**Cost accepted.** People with bookmarks to retired paths need to replace
them. The server API is unchanged.

See [workbench invariants 61 and 127](workbench-invariants.md).

### 5.142 Chat Completions is an explicit adapter

**Decision.** Endpoints such as DeepSeek expose Chat Completions. Use a
separate constructor in `models/openai` so callers can select the protocol
while sharing the OpenAI client options and retry policy. Sessions, tools
and the runner still exchange Responses items and events (§5.10). This
replaces the earlier exclusion of Chat Completions.

**Rejected.** Inferring the protocol from a model name or base URL is
ambiguous on gateways that support both. Retrying a failed Responses
request as Chat could duplicate a call. Keeping Messages alongside both
protocols would require a third set of tool, streaming and reasoning
mappings.

**Cost accepted.** Removing `models/anthropic` breaks its importers.
Applications need a compatible endpoint. Claude's Chat endpoint sacrifices
native prompt caching and signed thinking replay. Server-side conversation
chaining requires Responses.

See [spec §2.15](../reference/spec.md#215-the-model-adapter-contract) and
[the migration guide](../howto/models.md#migrating-from-anthropic-messages).

### 5.143 A workbench provider selects its protocol

**Decision.** Store the protocol on the provider alongside the endpoint and
credential. An empty type retains the original Responses default. A saved
provider with a retired type stays visible for repair and cannot make calls.

**Rejected.** Automatically converting a retired provider could send its
key to a different service. Deleting it would break the references needed
to find and repair affected agents.

**Cost accepted.** Owners must configure a supported endpoint and check
models and fallback references before running those agents again.

See [workbench invariants 9 and 128](workbench-invariants.md) and
[Providers](../reference/protocol.md#providers--apiv1providers).

### 5.144 Chat turns have local identities

**Decision.** Give every Chat response its own local item namespace. Group
reasoning, text, function calls and their results at history boundaries.
Exclude reasoning from plain-text handoff and compaction transcripts.
Assign every call a local ID and restore the original wire ID on both
the call and its result. Keep assistant prose when folding tool results.
Store a one-time approval on the child run that owns the interruption
and consume it with that call's result.

**Rejected.** A gateway can omit or reuse a completion ID. Adjacency alone
can attach reasoning to an earlier handoff summary. Keeping a tool result
after trimming its call produces an invalid Chat request. Restoring an
exact decision by tool name and ID forever confuses distinct calls.

**Cost accepted.** A history window may contain fewer entries. Local call
IDs differ from wire IDs. A legacy approval with several possible owners
can prompt again. The adapter buffers out-of-order calls until earlier
indexes arrive or the choice finishes.

See [spec §2.15](../reference/spec.md#215-the-model-adapter-contract),
[approvals](../reference/spec.md#approval) and
[workbench invariant 88](workbench-invariants.md).

### 5.145 Replay captures the request's body options

**Decision.** With sensitive tracing enabled, the workbench stores model
settings including extra body fields under the same limits and retention
as other generation payloads. Record strictness with each tool schema.
Replay sends the edited settings as a replacement, including an explicit
empty object. Record the agent configuration ID on each generation span.
Only a unique name can identify an agent for an older span without an ID.

**Rejected.** Choosing the first name match can select a different provider
after a handoff or parallel child run. Merging current defaults into a
trace can silently re-enable options the user cleared. Serializing every
SDK request override would also record HTTP headers and query parameters.

**Cost accepted.** Body options can contain sensitive content. Older or
pruned traces cannot supply options they no longer hold. A missing
configuration or ambiguous name requires a manual choice.

See [the Replay contract](../reference/protocol.md#playground--apiv1playground)
and [workbench invariant 129](workbench-invariants.md).

### 5.146 A Chat finish closes the choice

**Decision.** Require a finish reason before accepting streamed output.
Keep reading for optional usage and ignore filter annotations without
choice data. Preserve finished output if the connection breaks during
that tail. Fail on explicit provider errors, invalid frames, cancellation
or further choice data. Require one consistent completion ID, including
on the usage frame. Assemble tool names until arguments or finish.
Honor named error events and JSON errors even on HTTP 200. Check
cancellation before dispatch. Distinguish absent usage from reported zeros.

**Rejected.** Stopping at the finish loses trailing token counts. Requiring
a usage block makes a complete tool request depend on optional accounting.
Treating every error after the finish as success hides provider failures.

**Cost accepted.** A finished choice can wait for the transport to close.
A missing usage block leaves the request count at zero, as on the blocking
path. Use transport metrics to count HTTP attempts.

See [spec §2.15](../reference/spec.md#215-the-model-adapter-contract).

### 5.147 Chat reasoning belongs to one destination

**Decision.** Bind each Chat reasoning item to the provider ID, endpoint
and exact model in the outgoing JSON after request overrides. Check each
attempt independently. Store a versioned digest of those fields. Keep
Chat markers and local turn IDs through history projection so a later
return to that destination can replay its reasoning. Ordinary messages
and paired tool results remain available across switches.

The endpoint includes scheme, host, port and path. The SDK accepts a
stable caller ID via `WithProviderID`. The workbench supplies the provider
row ID on both ordinary requests and verified Slack image requests.
An explicit fallback model takes precedence over the primary's
`extra_body.model` for that attempt alone.

**Rejected.** Model names can repeat across providers. A configured alias
can resolve to different models and a response name may be a deployment
alias. Using credentials as identity would tie replay to key rotation.
Filtering by agent name at load time would discard valid fallback history.

**Cost accepted.** The adapter reads the final JSON before sending it.
SDK callers sharing an endpoint across accounts must assign distinct IDs.
Credentials and query parameters do not distinguish accounts. Model-only
markers cannot be replayed. A provider that requires reasoning for every
past tool call may need a fresh session after a switch.

See [spec §2.15](../reference/spec.md#215-the-model-adapter-contract),
[workbench invariants 88 and 130](workbench-invariants.md) and
[the replay guide](../howto/models.md#replaying-reasoning-across-tool-calls).

### 5.148 Stable agent keys for approval recovery

**Decision.** Let hosts supply stable registry keys when serializing a
pause. Apply them to the current agent, both item lists, interruptions
and nested pauses. Default serialization still uses agent names. The
registry strings have the same role in schema 1.10 with either encoding.

The workbench marks the registry format in `RunState.Extra` and uses
configuration IDs from the final build, including any plan or checklist
clones. Keep the entry ID on the approval row. Rebuild with the original
workspace, owner and task mode, then resolve the saved references within
that graph before claiming the decision.

**Rejected.** Scope allows a private agent to hand off to a global agent
with the same name. The first name match can execute the wrong tool and
send the result to a different provider. Rebuilding the target alone
would bypass the entry agent's run policy and reachability checks.

**Cost accepted.** Hosts using custom keys must keep them stable. A
missing target or ambiguous legacy pause can require a fresh run.
A rename preserves the ID. Changes to settings on the same row still
take effect when the workbench rebuilds the run.

See [spec §2.1](../reference/spec.md#21-the-run-loop),
[workbench invariant 131](workbench-invariants.md) and
[approval recovery](../reference/protocol.md#approvals--apiv1approvals).

### 5.149 Keep session selection and activity separate

**Decision.** Reserve the sidebar's leading bar for the current session.
Put run and approval icons beside the title, with separate space for the
row menu. Keep that menu visible on touch screens. Place the collapse and
expand buttons in the same spot and pass keyboard focus between them.
Use the page title's pending approval count for the rail's dot so a filter
cannot hide a request. The IM badge also counts connection and delivery
issues, so using it here would overstate the number of approvals.

**Rejected.** Recoloring the leading bar for a run obscures which session
is open. Making room for the menu on hover changes the visible part of the
title. A drag-only collapse control is hard to discover.

**Cost accepted.** Titles truncate sooner. Hovering or focusing a shortened
title reveals it in full. Touch targets reduce the number of rows in view.

See [workbench invariants 68, 86 and 125](workbench-invariants.md).

### 5.150 Bound the text rendered by a tool card

**Decision.** Batch progress by run and call each animation frame. Keep
the received text for copying and review. Render up to 40 lines and 8,192
UTF-16 code units, taken from the tail during execution and split between
the two ends of a result. Share that budget across text parts. Reveal more
in batches of up to 1,024 lines and 65,536 units. Leave approvals intact.

Keep a turn's React key stable as its stored message ID arrives. Reading
back keeps the step group and card open. Asking for earlier progress holds
a snapshot so even a shorter final result cannot move the reader. The
result still replaces progress in the timeline.

**Rejected.** Clipping a full text node still makes the browser lay it out
on each update. An inner vertical scroller interrupts trackpad gestures
at its edges. A windowed list complicates text selection and wrapped lines.

**Cost accepted.** The client retains progress in memory during execution.
An open snapshot can outlive the run. Browser search sees only revealed text.

See [workbench invariants 18 and 132](workbench-invariants.md).
