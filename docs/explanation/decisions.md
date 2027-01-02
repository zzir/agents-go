# Design decisions

## 5. Recorded design decisions

Browse by topic or search for a permanent number such as `5.29`. Each entry
explains the choice and its trade-off. Follow the links for the
[SDK contract](../reference/spec.md) or [workbench rules](workbench-invariants.md).
See [scope](scope.md) for non-goals and Git for earlier designs.

[SDK scope and compatibility](#sdk-scope-and-compatibility) · [Runs and handoffs](#runs-and-handoffs) · [Models and retry policies](#models-and-retry-policies) · [Tools and approvals](#tools-and-approvals)

[Sessions and compaction](#sessions-and-compaction) · [Memory and instructions](#memory-and-instructions) · [Tasks and workflows](#tasks-and-workflows) · [Triggers and scheduling](#triggers-and-scheduling)

[MCP and skills](#mcp-and-skills) · [Sandboxes and workspaces](#sandboxes-and-workspaces) · [Accounts and access](#accounts-and-access) · [Server and database](#server-and-database)

[Tracing and replay](#tracing-and-replay) · [Workbench interface](#workbench-interface) · [Slack and IM](#slack-and-im) · [Retired decisions](#retired-decisions)

## SDK scope and compatibility

### 5.2 Batch necessary API renames

Rename an exported identifier only when it misstates its purpose or breaks Go
naming conventions. Cosmetic changes force callers to update working code.
Batch necessary renames with other breaking changes, even when that delays a
clearer name.

[§5.8](#58-breaking-changes-before-v1-require-a-minor-release)

### 5.3 `Instructions` is a func type

`Instructions` is a function. `StaticInstructions` supplies fixed text and
`WrapInstructions` composes it. A single-method interface would require
adapters for ordinary functions. Callers own the prompt text and must
substitute variables in the application before sending it to the model.

[Dynamic instructions](../howto/agents.md#dynamic-instructions)

### 5.4 Tools are concrete structs

Tools use a concrete `*Tool` with exported fields. A sealed interface would
encourage layers of wrappers and require a way to discover capabilities
through them. Callers can copy and customize tools within the SDK's supported
execution model. Adding a new capability requires changing the struct.

[Spec §2.7c](../reference/spec.md#27c-tool-capabilities-are-fields) · [Scope §1.2](scope.md#12-non-goals)

### 5.5 Internal item types are Responses wire types

The runner, sessions and tools exchange Responses items directly. A smaller
internal format could lose reasoning IDs, encrypted content or strict schemas
during conversion. History that falls outside the wire format needs its own
`session.Entry` kind.

[Spec §2.1b](../reference/spec.md#21b-items) · [Spec §2.5b](../reference/spec.md#25b-session-entries) · [§5.5b](#55b-wire-types-tie-compatibility-to-openai-go)

### 5.202 Pair calls from either wire form

Model output and restored input both carry the function call ID. Read it
directly for `RunItem.CallID`, persistence and resume. Converting every
output to input just to identify a call repeats JSON work. Reading display
data would rely on an optional hint. The shared lookup must handle both
wire variants whenever a new call kind is supported.

[Spec §2.1b](../reference/spec.md#21b-items)

### 5.5b Wire types tie compatibility to openai-go

Public item types alias `openai-go/v4` unions. Independent wrappers would
have to track every wire change. Upgrading the dependency can raise
consumers' minimum version or break their source, even within an upstream
major. Review each upgrade and schedule breaking changes under [§5.8](#58-breaking-changes-before-v1-require-a-minor-release).

[Spec §2.15](../reference/spec.md#215-the-model-adapter-contract) · [Spec §6.1](../reference/spec.md#61-what-a-v100-promise-means-while-openai-gos-major-can-move)

### 5.7 One module for the SDK and one for the workbench

All SDK packages and examples share the root module and release tag. The
workbench builds in its own module so SDK builds can run without frontend
assets. Splitting optional backends would duplicate release work. Their
dependencies can influence version selection for SDK consumers.

[Module boundaries](architecture.md#module-boundaries) · [Upgrading from separate SDK modules](../tutorial/quickstart.md#upgrading-from-separate-sdk-modules)

### 5.8 Breaking changes before v1 require a minor release

Before v1, batch exported API breaks in minor releases and document
replacements in the release notes. A breaking patch would make routine patch
upgrades unsafe. Fixes that require a break must wait for a minor release or
trigger one. Release checks report changes to constant values without
blocking them.

[Release checks](../../scripts/release-check.sh) · [Spec §6.1](../reference/spec.md#61-what-a-v100-promise-means-while-openai-gos-major-can-move)

### 5.11 Construction errors depend on the source of the data

Constructors panic on invalid schemas derived from Go types and return errors
for schemas supplied as data. Deferring a deterministic failure to invocation
would let a broken tool reach the model. Callers must choose strict or
relaxed validation when they construct the schema.

[Spec §2.7h](../reference/spec.md#27h-schema-validation) · [Spec §4](../reference/spec.md#4-reference-behavior-you-can-rely-on)

### 5.12 One user-context entry point

Pass application data through `RunOptions.Context`. Each run gets a fresh
`RunContext`, including nested runs that share the data. Accepting a prebuilt
context could carry usage or approvals into an unrelated run. Applications
aggregate usage across independent runs themselves.

[Local context](../howto/running_agents.md#local-context) · [Spec §2.8](../reference/spec.md#28-nested-agent-as-tool-attribution)

### 5.39 The agents package takes explicit configuration

The `agents` package takes configuration from arguments. Ambient overrides
would let process settings silently affect unrelated runs. Applications must
set options such as trace content capture explicitly when changing the
defaults. Backends and vendor clients retain their own environment
conventions.

[Spec §2.14](../reference/spec.md#214-the-sdk-reads-no-environment-variable)

### 5.86 Hosted harnesses are outside the SDK

The SDK runs its own agent loop and leaves hosted harnesses to their native
clients. Wrapping another loop as a model would put its internal actions
beyond the SDK's approval and guardrail checks. Consumers who need hosted
features must manage those calls separately, including their tracing and
replay.

[Scope §1.2](scope.md#12-non-goals)

### 5.87 The session conformance suites are public

External storage authors can run the same `StorageConformance` and
`RepoConformance` suites as the bundled backends. Keeping those tests internal
would leave third parties relying on prose alone. The SDK must maintain a
public testing package, and authors still need their own checks for atomic
writes.

[Spec §2.5e2](../reference/spec.md#25e2-the-entry-lifecycle-contract) · [Scope §3](scope.md#3-capabilities-deliberately-not-provided)

## Runs and handoffs

### 5.164 Check input at the receiving boundary

[Input checks](../reference/spec.md#26-guardrails) can limit inspection to
new items. Running every entry check again on every model call would repeat
work and expose unrelated history. The workbench opts into synchronous
target checks on handoff. They see the target view and cost an extra decision
when the target uses a model guardrail. An uncertain result stops the run.

### 5.1 Handoffs switch agents within a run

A handoff switches the active agent during a run. A predefined graph would
need extra machinery to filter or fold history at each transfer. Applications
that need an explicit sequence of tasks must coordinate it separately.

[Spec §2.4](../reference/spec.md#24-handoffs) · [Scope §1.2](scope.md#12-non-goals)

### 5.198 Track tool choice by the agent that made the call

Agents can share a name or change names between pauses. The runner tracks
calls by `*Agent` and restores each caller from the full item log.
Scanning the log once on resume avoids a second set of registry keys and
preserves existing pauses. Name-based serialization rejects collisions
because a single name cannot restore two agents.

[Spec §2.4](../reference/spec.md#24-handoffs) · [Stable registry keys](#5148-stable-agent-keys-for-approval-recovery)

### 5.9 Run state and session history have separate lifetimes

The session tree records history and `RunState` preserves pauses for
approval. A second chain of execution checkpoints would duplicate history and
require separate consistency rules. Crash recovery can repair unfinished
calls, but callers must identify safe retries and deterministic replay
remains unavailable.

[Spec §2.1](../reference/spec.md#21-the-run-loop) · [Spec §2.5d](../reference/spec.md#25d-sessions-are-trees) · [Spec §2.5h](../reference/spec.md#25h-crash-recovery)

### 5.13 Agent tool settings and child run options

`AgentToolConfig` defines the tool's behavior. `ModifyRunOptions` configures
the nested run. Mirroring run options on the tool would introduce conflicting
settings. Callers must use the callback for run limits and sessions. On
resume the saved conversation takes precedence over a supplied
`ConversationID`.

[Spec §2.8](../reference/spec.md#28-nested-agent-as-tool-attribution) · [§5.110](#5110-an-agent-tool-takes-one-input-shape)

### 5.18 RunState compatibility across versions

Retired. [§5.190](#5190-require-the-current-runstate-schema) replaces the minor version window.

### 5.190 Require the current RunState schema

Use one schema for the entire tree of pauses. A range of readable versions
required guessing which nested call owned a decision stored on its parent.
Keep exact decisions on the originating run and share only standing choices
for the same agent and tool. Changing the schema now requires finishing
pending work with the version that wrote it or starting a new run.

[Spec §2.1](../reference/spec.md#resuming-a-paused-run) · [Approval](../reference/spec.md#approval)

### 5.18b Overflow retries survive approval pauses

`RunState` records overflow retries already spent. Resetting the count at
approval would multiply the budget, while storing the remaining allowance
would prevent callers from changing the limit on resume.

[Spec §2.5g](../reference/spec.md#25g-context-overflow) · [§5.190](#5190-require-the-current-runstate-schema)

### 5.40 Handoffs tell the target to take over

Handoff acknowledgements include a structured transfer marker and a sentence
identifying the active agent. A marker alone can make the target describe the
transfer as another agent's action. Keeping both costs a few tokens and
preserves a machine-readable record.

[Spec §2.4](../reference/spec.md#24-handoffs)

### 5.44 Middleware submits only new input with a session

With a session attached, middleware sends only new input on each attempt.
Resending the full transcript would duplicate messages the runner loads from
storage. Middleware that tracks saved input must observe
`ItemsPersistedEvent`, including the save before the first model call.

[Spec §2.5](../reference/spec.md#25-session-persistence-boundaries) · [Spec §2.12](../reference/spec.md#212-middleware)

### 5.45 Middleware preserves run control on resume

Middleware resumes through `ResumeRunWith` using the caller's live
`RunControl`. A fresh handle would leave later stop requests and steering on
the abandoned handle. Middleware must preserve the queue without reseeding it
and check `StoppedEarly` before starting another attempt.

[Spec §2.11b](../reference/spec.md#211b-run-control) · [Spec §2.12](../reference/spec.md#212-middleware)

### 5.78 Input guardrails apply to injected messages

The runner screens every queued input before recording it or sending it to the
model. Concurrent generation could expose rejected content, and requeuing it
could repeat the rejection indefinitely. Each injection waits for screening. A
trip consumes the rejected input and ends the run.

[Spec §2.6](../reference/spec.md#26-guardrails) · [Spec §2.11b](../reference/spec.md#211b-run-control)

### 5.103 A nil RunControl restores the saved queue

`ResumeRunWith` keeps a supplied `*RunControl` and its live queue. Passing
nil restores queued input from the pause. An interface would allow
substitutes that lack the queue needed for resume. Hosts provide their own
test interfaces, and an explicitly empty control starts empty.

[Spec §2.11b](../reference/spec.md#211b-run-control)

### 5.110 An agent tool takes one input shape

`Agent.AsTool` passes one input string verbatim and streams nested messages
as tool progress. Typed arguments would need a separate convention for
translating fields into prompts. Applications that need them can build a
custom tool and must handle usage, trace nesting and approvals themselves.

[Spec §2.7g](../reference/spec.md#27g-tool-progress) · [Spec §2.7h](../reference/spec.md#27h-schema-validation) · [Spec §2.8](../reference/spec.md#28-nested-agent-as-tool-attribution)

### 5.111 Hooks cannot replace a turn snapshot

The runner resolves each turn once. `ModelOptions.InputFilter` edits the
outgoing request and `ShouldStopAfterTurn` can end the run. Replacing a
whole turn snapshot risks replaying old input. Tools can still be enabled
dynamically. Changing the model for one turn requires a separate routing
decision.

[Spec §2.2](../reference/spec.md#22-ordering-within-a-turn) · [Spec §2.3a](../reference/spec.md#23a-the-save-point) · [Spec §2.3b](../reference/spec.md#23b-turn-snapshots)

### 5.115 Branching stays within a session

`Session.Branch` moves the active tip within a session. Hosts copy a branch
by appending its entries with their IDs intact. A generic replacement would
renumber retained history and could leave related records behind. Hosts own
the transaction when copying into an existing session.

[Spec §2.5c](../reference/spec.md#25c-session-layering) · [Spec §2.5d](../reference/spec.md#25d-sessions-are-trees) · [Spec §2.5e2](../reference/spec.md#25e2-the-entry-lifecycle-contract)

### 5.191 Use explicit session ancestry and stored append points

Parent links define the active path. Inferring a shared prefix from append
order could put another root into model context and history search. Older
entries without links remain in the log as independent roots. The OpenAI
Conversations adapter supplies links as it projects the server's linear list.

In-memory storage advances its append point while linking the batch. A clear
drops the tip and keeps the sequence floor for existing cursors. When reading
a branch, index the log by position so only the result copies full entries.

The workbench writes the tip and highest sequence with each append or fork.
Rebuilding a missing point on read would hide incomplete writes and require
scanning the entire log. Nonempty sessions without that row now fail tip
lookups and appends until the data is repaired.

[Spec §2.5d](../reference/spec.md#25d-sessions-are-trees) · [Workbench rule 26](workbench-invariants.md#storage-and-concurrency)

### 5.148 Stable agent keys for approval recovery

Hosts can serialize pauses with stable agent keys. The workbench resolves
configuration IDs within the graph reachable from the original entry agent
before claiming a decision. Names can collide across scopes, and rebuilding
only the target could bypass entry policies. Pauses without explicit
configuration IDs cannot be resumed.

[Spec §2.1](../reference/spec.md#resuming-a-paused-run) · [Rule 131](workbench-invariants.md#approvals) · [Approval recovery](../reference/protocol.md#approvals--apiv1approvals)

## Models and retry policies

### 5.10 Non-Responses backends adapt at the model boundary

Each model adapter translates between its provider's protocol and Responses
items. A neutral format would discard fields the runner and sessions must
preserve. Every adapter must implement its own translation, report
unsupported features and pass the shared conformance tests.

[Spec §2.15](../reference/spec.md#215-the-model-adapter-contract) · [§5.142](#5142-chat-completions-is-an-explicit-adapter)

### 5.15 Streaming-only backends adapt with a Model decorator

Place `NewStreamOnlyModel` or `NewStreamOnlyProvider` next to the backend so
blocking calls can assemble streaming responses before retry and fallback
handling. An HTTP rewrite alone would feed an event stream to a JSON decoder.
Assembled responses lack a `RequestID`.

[Spec §2.15](../reference/spec.md#215-the-model-adapter-contract)

### 5.16 Stream retries stop at visible output

Retry and fallback decorators buffer lifecycle and failure events until
generated output arrives. Committing on connection would prevent recovery
from an early disconnect. Replaying after output could duplicate content.
Consumers may see initial events later, and `response.incomplete` commits the
attempt.

[Spec §2.7e](../reference/spec.md#27e-truncated-responses)

### 5.22 Retry policy lives in one layer

`NewRetryModel` controls model retries. The OpenAI adapters disable transport
retries by default because independent retry loops multiply attempts and
obscure the total. Callers must configure recovery explicitly and choose an
error classifier appropriate for their provider.

[Model retries](../reference/spec.md#model-retries) · [§5.83](#583-stateful-model-retries-and-attempt-timeouts) · [§5.135](#5135-use-the-adapters-retry-classifier-in-the-workbench)

### 5.24 The workbench selects providers by ID

Workbench agents select their primary and fallback providers by ID. A global
prefix table could silently override an agent's choice. Operators configure
fallback choices on each agent. SDK embedders can still use `RouterProvider`
for their own routing.

[Providers](../reference/protocol.md#providers--apiv1providers) · [§5.69](#569-fallbacks-reference-a-provider) · [§5.143](#5143-a-workbench-provider-selects-its-protocol)

### 5.69 Fallbacks reference a provider

Each fallback references a provider visible to the agent and can pin a model.
Inline credentials would duplicate secret handling and complicate rotation.
Matching by endpoint could select a different credential when providers share
an address. Older configurations must supply provider IDs before use.

[Rule 9](workbench-invariants.md#credentials-and-connections) · [Agents](../reference/protocol.md#agents--apiv1agents)

### 5.73 Assistant history omits logprobs

Replayed assistant messages omit `logprobs`. Some providers reject even an
empty list, and stripping it in one adapter would leave stored history
incompatible with others. Normalizing messages adds a JSON pass during replay.
Callers can still read token probabilities on the original response.

[Spec §2.1b](../reference/spec.md#21b-items)

### 5.83 Stateful model retries and attempt timeouts

`NewRetryModel` retries stateful requests only after a server response or a
failed dial. Replaying after an ambiguous timeout could append the turn twice.
Separate attempt and idle timeouts distinguish a stall from caller
cancellation. Some requests fail even when the server received nothing, and
output ends the retry window.

[Spec §2.16](../reference/spec.md#model-retries)

### 5.134 Keep reasoning with the model that can replay it

On a recorded provider or model change, the workbench strips remote item IDs
and Responses reasoning from replay. A shared wire format cannot establish
compatibility. This can discard usable reasoning, and the configured
provider cannot identify every fallback. Chat checks [each
destination](#5147-chat-reasoning-belongs-to-one-destination) separately.

[Spec §2.1b](../reference/spec.md#21b-items) · [Rule 88](workbench-invariants.md#providers-and-replay)

### 5.135 Use the adapter's retry classifier in the workbench

When retries are enabled, the workbench uses the primary provider's error
classifier and delay hints. A generic retry policy could repeat invalid
requests, and parsing messages would duplicate typed adapter logic. Each
backend must supply these hooks. Fallback remains independently configured.

[§5.22](#522-retry-policy-lives-in-one-layer) · [Rule 124](workbench-invariants.md#providers-and-replay)

### 5.142 Chat Completions is an explicit adapter

Callers select Chat Completions explicitly. The adapter translates Responses
items and events at the model boundary. Guessing from the URL fails on
gateways supporting both protocols, and switching after an error could
duplicate a request. Chat users need a compatible endpoint and must manage
conversation history locally.

[Spec §2.15](../reference/spec.md#chat-completions) · [Migration guide](../howto/models.md#migrating-from-anthropic-messages)

### 5.143 A workbench provider selects its protocol

A workbench provider stores its protocol alongside its endpoint and
credentials. Only an empty type defaults to Responses. Automatically
converting an unsupported type could send credentials to another service.
Affected providers stay visible but unusable until the owner corrects the
endpoint and checks dependent models.

[Rule 9](workbench-invariants.md#credentials-and-connections) · [Rule 128](workbench-invariants.md#providers-and-replay) · [Providers](../reference/protocol.md#providers--apiv1providers)

### 5.144 Chat turns have local identities

Local turn and call IDs keep Chat reasoning, text, tool calls and results
together. The adapter restores wire IDs when sending. Gateways can omit or
reuse IDs, making them unreliable for grouping or single-use approvals.
History limits may drop whole turns, and ambiguous approvals can require
another review.

[Spec §2.15](../reference/spec.md#chat-completions) · [Approvals](../reference/spec.md#approval) · [Rule 88](workbench-invariants.md#providers-and-replay)

### 5.146 A Chat finish closes the choice

A finish reason closes a streamed Chat choice. The adapter waits for
optional usage and preserves output on subsequent transport loss. Stopping
immediately would lose token counts. Accepting every later failure would
hide explicit errors, malformed frames or cancellation. A completed answer
can wait for the connection to close.

[Spec §2.15](../reference/spec.md#chat-completions)

### 5.147 Chat reasoning belongs to one destination

Chat reasoning requires a matching provider ID, endpoint and requested model
on each attempt. An explicit fallback model overrides the primary model
setting. Names can repeat across services, and credentials change on
rotation. Callers sharing an endpoint across accounts must supply distinct
IDs. Providers requiring prior reasoning may need a fresh session after a
switch.

[Spec §2.15](../reference/spec.md#chat-completions) · [Rules 88 and 130](workbench-invariants.md#providers-and-replay) · [Replay guide](../howto/models.md#replaying-reasoning-across-tool-calls)

## Tools and approvals

### 5.197 Resolve each callable name once per turn

The model selects a function by name alone. Build one lookup from the
enabled local tools, MCP listings and handoffs, then dispatch through it.
Separate maps let a handoff shadow a tool or another handoff. Resolving
again after generation could change the set that the model saw.

Applications must disambiguate colliding names, including names generated
by `HandoffTo`. Disabled entries do not reserve names.

[Spec §2.3b](../reference/spec.md#23b-turn-snapshots)

### 5.193 Account for tool usage at invocation

The runner adds usage when a tool returns, before a handled error can
replace its output. Charging inside agent tools would omit ordinary tools
or count a child twice. A paused child reports its cumulative usage when
it finishes, including partial progress from a failed run. Extracting the
output cannot undo a completed model call. Restoring the parent keeps the
attribution without charging the completed calls again.

Per-call usage adds bytes to saved items. Encode the full log only when
it differs from the model-visible items. The optional fields leave existing
pauses readable, though missing usage cannot be recovered.

[Spec §2.7f](../reference/spec.md#27f-usage-attribution)

### 5.168 Distinguish requested intent from proposed command effects

[Native review](../reference/protocol.md#decision-agents) puts the request
before the full command and names each field by its role. Keep a single
choice question. In paired synthetic evaluations, clearer field names
reduced incorrect allow recommendations for wrong targets. An explicit
overwrite criterion also distinguished destructive redirection from ordinary
writes. Changing the criterion alone introduced other incorrect recommendations.

Input and output guardrails use stage-specific wording with the same policy,
scope and fail-closed behavior. These changes cost additional input tokens.
Keep the general reviewer's existing input and approval gates unchanged.
A model score alone never authorizes a command.

### 5.167 Keep native decisions separate from execution

A [decision agent](../reference/protocol.md#decision-agents) reuses an agent's
identity, provider, model and sharing rules. An immutable purpose prevents a
saved chat target from turning into a classifier. OpenAI decisions reuse
the existing provider. System One has no generation backend. Keeping this in
the workbench avoids adding a second runner or a classifier to the SDK.

Native command choices remain advisory even at high confidence. A short
choice cannot establish command effects or authorize an action. This costs
a human review on eligible reads. Compare fixed examples on demand instead
of copying live content to a second provider. Per-process totals lose history
on restart and deliberately exclude prompts and session identifiers.

### 5.165 Review a real command pause

[Command review](../reference/protocol.md#command-review) uses the SDK's
interruption after tool guardrails. A classifier alone cannot prove the
effects of shell syntax. Automatic approval therefore covers a small set of
literal directory queries on isolated local Docker workspaces. This leaves
more calls for people and avoids a parallel shell parser or approval engine.

### 5.162 Bind approval decisions to their executor

[Standing decisions](../reference/spec.md#27-tools) apply to a single agent
and tool. Names alone could grant unrelated handoff targets access. The
[workbench](../reference/protocol.md#approvals--apiv1approvals) also pins workspace
generation and sandbox revision. Unverifiable command pauses require
restarting. Guarded answers lose live text deltas so rejected text never
reaches subscribers before the verdict.

### 5.46 A tool panic takes the tool-error path

A panic inside a tool follows the same error policy as a returned failure,
with or without a timeout. Recovering only at the outer goroutine would
bypass the tool's error handler. A handler can turn even a programming fault
into model feedback.

[Spec §2.2](../reference/spec.md#22-ordering-within-a-turn) · [Spec §2.7](../reference/spec.md#errors)

### 5.53 Retired SDK plan mode

The SDK no longer supplies a planning phase. See §5.53c.

### 5.53b Retired workbench plan mode

The workbench no longer tracks or restores a planning phase. See §5.53c.

### 5.53c Classify reads at the tool boundary

Local tools declare `Tool.ReadOnly`. For MCP the workbench trusts only
enabled reads explicitly listed for the server. A shared list of tool names
could grant trust to an unrelated tool with the same name.

Hosts that need a staged workflow now implement their own policy. This
breaks the SDK API and drops support for resuming old planning pauses.

[Spec §2.13](../reference/spec.md#213-background-tasks) · [Rule 90](workbench-invariants.md#approvals)

### 5.68 New messages replace pauses in ordinary chat

A new message from the user or a cancellation ends an ordinary chat's approval
pause. Resuming the older turn later could deliver answers out of order. The
user loses that pause, and the transcript marks the calls as unexecuted. Task
approvals persist independently. Replacing a Slack pause requires
confirmation.

[Rule 19](workbench-invariants.md#ownership-and-session-changes) · [Approvals](../reference/protocol.md#approvals--apiv1approvals)

### 5.74 Exact decisions take priority over standing approvals

A decision for a specific call takes precedence over standing approval or
rejection for its tool. Applying standing choices first could authorize a call
the reviewer explicitly declined. This also means that a standing rejection
leaves an individually approved call eligible to run.

[Spec §2.7](../reference/spec.md#approval)

### 5.79 Refused turns still record completed tools

When `OnEnd` or an output guardrail rejects a turn ended by
`ToolResult.Terminate`, the session keeps the calls with a fixed notice
replacing each result. Omitting the calls could invite repeated side effects.
The stored history can therefore differ from streamed output. Cancellation can
prevent this save.

[Spec §2.5](../reference/spec.md#25-session-persistence-boundaries)

### 5.85 Approval modes and per-tool checks

Approval modes cover selected tools, changes or all tools. `on_change` uses
the local declarations and MCP settings in §5.53c. `exec_command` keeps its own gate. A fixed
checklist would miss new tools. Even a checklist update can prompt for
approval, and per-tool rules can always add a review.

[Rule 90](workbench-invariants.md#approvals) · [Spec §2.12](../reference/spec.md#212-middleware)

### 5.93 Tool loops get a chance to finish

By default the runner warns on repeated identical results or consecutive turns
where every call failed to run. Another warning within the window prompts a
closing answer without tool use. Counting `IsError` alone could interrupt
useful exploration. This gives the model time to report findings at the cost
of extra calls.

[Spec §2.7d](../reference/spec.md#27d-tool-loop-safety-valves)

### 5.99 Tool schemas accommodate non-strict models

History tools use relaxed schemas so optional fields can be omitted. The
workbench also accepts a `todos` array encoded as a JSON string. Repairing
arguments globally would change validation for unrelated tools. History calls
lose provider-enforced strict decoding, and each additional exception needs
its own handling.

[Spec §2.5i](../reference/spec.md#25i-the-model-manages-its-own-context) · [Rule 98](workbench-invariants.md#memory-and-context)

### 5.100 The run loop publishes tool progress

The run loop delivers tool progress on the goroutine consuming the stream.
Yielding from a tool goroutine could turn a consumer panic into a tool
failure. Each batch needs a helper goroutine. `Emit` waits until the loop
accepts the event or the batch ends.

[Spec §2.0](../reference/spec.md#20-entry-points) · [Spec §2.7g](../reference/spec.md#27g-tool-progress)

### 5.128 Bind an approval to a single interruption

Each approval binds to a run, call and pause version. Slack verifies the
actor and posted card through a separate button reference. A designated DM
reviewer gets a separate notice with limited details. Reused call IDs could
authorize later work. A retired button may remain visible until Slack
updates it.

[Rule 119](workbench-invariants.md#slack-and-im) · [Rule 123](workbench-invariants.md#approvals) · [Approvals](../reference/protocol.md#approvals--apiv1approvals)

### 5.133 Bind bulk approval to the reviewed pause

Bulk approval requires the reviewed run, pause version and exact set of
eligible calls. The restored interruptions must match before the decision
takes effect. A version alone could authorize calls missing from the review.
Stale clients must reload, and unversioned pauses require individual
decisions.

[Rule 123](workbench-invariants.md#approvals) · [Approvals](../reference/protocol.md#approvals--apiv1approvals)

## Sessions and compaction

### 5.17 The session layer is its own package

`agents/session` owns stored history and shared value types. The runner
aliases those types and converts run items into entries. Importing the runner
from storage would create a dependency cycle. Callers working with
session-specific types must import the session package directly.

[Spec §2.5c](../reference/spec.md#25c-session-layering) · [Spec §2.5e2](../reference/spec.md#25e2-the-entry-lifecycle-contract)

### 5.52 Overflow recovery depends on who compacts history

On overflow, a run-level compactor needs the latest turn saved first.
Self-compacting storage must shrink the history before that save, or it could
discard newly delivered input. Measuring the stored bytes prevents pointless
retries but may overlook changes that reduce only the token count.

[Spec §2.5g](../reference/spec.md#25g-context-overflow) · [Spec §2.15](../reference/spec.md#215-the-model-adapter-contract)

### 5.56 Compaction keeps related entries together

Compaction groups related reasoning, tool calls and results before a strategy
selects history to fold. Per-entry selection would leave each strategy
responsible for preserving pairs that providers require. A large result
therefore stays with its call even when dropping that result alone would meet
the budget.

[Spec §2.5f](../reference/spec.md#25f-compaction)

### 5.60 The budget travels with model input

`ContextBudget` appends a usage estimate to eligible model requests. Updating
the instructions on every call would invalidate the cached prefix. Saving the
estimate would replay a stale value. Each notice costs tokens, and the first
estimate depends on the host. Server-managed conversations omit the notice.

[Spec §2.5i](../reference/spec.md#budget-and-history) · [Rule 83](workbench-invariants.md#providers-and-replay)

### 5.61 Models can retrieve folded history

The model can search the active branch, including folded history, and read
saved items by ID. A comprehensive summary would grow toward the original
transcript, and a separate index could drift. Literal search scans the
session, and enabling the tools adds their schemas to every request.

The workbench resolves cursors on the active branch and looks up tool calls
only in the searched prefix. SQL narrows candidates before the SDK matches
rendered text. Joined parts, JSON escapes and Unicode case mappings can hide
a match in the stored JSON.

[Spec §2.5i](../reference/spec.md#budget-and-history)

### 5.63 Context resets run at the save point

`new_context` queues a reset for the save point. Resetting inside the tool
could separate its call from the unsaved result. `RunState` must carry the
request across approval and block repeated resets until the model makes
progress. The workbench includes a bounded snapshot of session notes.
SDK hosts can supply their own `ResetSummary`.

[Spec §2.5i](../reference/spec.md#context-resets) · [Rule 65](workbench-invariants.md#memory-and-context)

### 5.106 Opening a database and binding a session

`OpenSQLite` and `OpenPostgres` return a database that can serve multiple
sessions, repositories and task stores. A combined constructor would require
a session ID even when opening only a database. A single-session application
makes one extra call to `sessions.New`.

[Spec §2.5e2](../reference/spec.md#25e2-the-entry-lifecycle-contract) · [SQL sessions](../howto/sessions.md#sql-sessions-sqlite--postgresql)

### 5.200 Preserve SQL session cursors across a clear

Imported entries and clock changes can leave the last sequence ahead of
the clock. A cursor at that position would miss later appends if clearing
the session also reset its sequence. A handle-local counter would disappear
on restart or when another handle appended.

Save the tail sequence in the clearing transaction and consume it in the
next append transaction. This adds a small table and an extra lookup when
appending to an empty session. Nonempty sessions still use the indexed tail.

[Sequence numbers](../reference/spec.md#sequence-numbers) · [SQL upgrades](../howto/sessions.md#sql-sessions-sqlite--postgresql)

### 5.203 Preserve conversation item fields on write

Validate every item before the first request, then filter the original JSON
fields. Re-encoding a typed item can discard extensions and converting
numbers through floating point can round large integers. This requires a
second decode of the top-level fields. Reads still use the SDK item types.

[Spec §2.5b](../reference/spec.md#25b-session-entries)

### 5.117 An entry store is bound to one session

Each workbench `EntryStore` binds to a single session generation. Resolving
a bare ID on every call could redirect a write after deletion and
recreation. Callers open a handle per session, and queries spanning sessions
belong on the corresponding table's store.

[Rule 106](workbench-invariants.md#storage-and-concurrency) · [Spec §2.5e2](../reference/spec.md#25e2-the-entry-lifecycle-contract)

### 5.119 Checkpoints define folded history

Only checkpoints on the active branch can exclude entries from model input.
A shared row flag could hide history on a branch that lacks the summary.
Changing branches can therefore restore the full transcript until compaction
runs again. Forks must update checkpoint references.

[Rule 108](workbench-invariants.md#memory-and-context) · [Spec §2.5f](../reference/spec.md#25f-compaction)

### 5.120 The workbench stores sessions itself

The workbench implements `session.Storage` on its own tables. Reusing the
SDK's SQL store would require workbench-specific ownership, metadata and
transactional fork hooks in the SDK. Both implementations run the same
conformance suites, with separate workbench tests for compaction and forks.

[Architecture](architecture.md#packages) · [Spec §2.5e2](../reference/spec.md#25e2-the-entry-lifecycle-contract)

## Memory and instructions

### 5.166 Require review for personal session notes

[The curator](../reference/protocol.md#session-note-review) reuses the
memory planner, preview and conditional write. A separate pending diff
survives reload and requires one row per session. The original session-only
limit was extended in [§5.170](#5170-curate-one-destination-at-a-time).
There is no background sweep or automatic write.

### 5.170 Curate one destination at a time

The owner explicitly chooses session notes or the personal index. Only
the latter receives the existing personal index. It excludes assistant
messages and other transcripts. An existing personal proposal grant is required.
Restricting replacements to a unique original bullet prevents counting
errors from changing an unrelated line. Ambiguous lines require manual
editing. Reviewers still need to judge meaning and relevance.

Keep a message cursor per session and destination. Replaying the latest
window can lose intervening messages and reintroduce obsolete preferences.
Independent cursors cost a small table and a manual request per batch.
A stale file requires a fresh diff instead of an automatic merge.

[Rule 112](workbench-invariants.md#memory-and-context) · [Rule 144](workbench-invariants.md#providers-and-replay) · [Review contract](../reference/protocol.md#session-note-review)

### 5.62 Memory scopes share one store

One table holds global, user, agent, session, Slack chat and IM agent memory. Separate
stores would duplicate file operations, and transcript entries could disappear
from context during compaction. Sharing storage requires distinct access
rules, limits and lifetimes for each scope.

[Spec §2.5i](../reference/spec.md#memory) · [Rules 64, 112 and 113](workbench-invariants.md#memory-and-context) · [§5.123](#5123-personal-memory-stays-out-of-slack) · [§5.124](#5124-memory-files-share-one-atomic-change-contract)

### 5.65 Agent instructions can replace the system prompt

`behavior.override_system_prompt` removes the global prompt even when the
agent has no instructions. Treating empty text as inheritance would make
deliberate omission impossible. The agent can therefore miss site-wide
guidance in that prompt. Memory, skills and mode-specific instructions keep
their own controls.

[Rule 67](workbench-invariants.md#memory-and-context)

### 5.82 Agent checklists are opt-in

Keep new tools, preambles and reminders opt-in until their benefit is
measured. Even a simple reply pays for every listed tool schema. Enable
`todo_write` per agent. Each update resends the whole checklist to avoid
partial updates drifting apart. The workbench saves it in the run's own
session when available.

[Rule 34](workbench-invariants.md#tasks-and-workflows) · [Rules 67 and 91](workbench-invariants.md#memory-and-context)

### 5.62b Describe memory mounts once

Put the shared mount list and permissions in the description of
`memory_view`, which also lists them at the empty path. Repeating this
information on all seven tools increases every request. A separate
instruction would require each host to keep it in sync with the tools.
Callers selecting a subset need to retain the reader for this guidance.
The store and approval checks still apply to each mutation.

[Spec §2.5i](../reference/spec.md#memory)

### 5.123 Personal memory stays out of Slack

Personal `user` memory follows its owner across ordinary sessions. Slack
uses session files and `chat` memory shared across threads in the same
location on one connection. Ordinary agent or global memory could expose private
notes to other connections. Personal writes by a model require an explicit
agent setting and approval, which can pause unattended work.

[Rules 64 and 112](workbench-invariants.md#memory-and-context) · [Rule 115](workbench-invariants.md#slack-and-im)

### 5.124 Memory files share one atomic change contract

Memory edits commit atomically against the reviewed file versions, including
expected absences. Separate reads and writes risk overwriting concurrent
changes. Agents with a reader receive paths and an index to limit prompt
size. They fetch details on demand, and stale proposals need fresh approval.

[Spec §2.5i](../reference/spec.md#memory) · [Rules 64 and 113](workbench-invariants.md#memory-and-context)

### 5.187 Browse memory by scope

List metadata for one scope at a time and fetch bodies by file ID.
A second endpoint returning every visible body duplicated access rules and
made a directory read grow with every file's content. Clients that need all
bodies must now fetch them individually.

[Memory API](../reference/protocol.md#memories--apiv1memories) · [Rule 64](workbench-invariants.md#memory-and-context)

## Tasks and workflows

### 5.6 Background work runs in process

Background agents run in the host process with their own hidden sessions. A
separate process per task would require supervision and a protocol for
exchanging state. Tasks can share the existing runtime, but a process failure
interrupts all active tasks.

[Spec §2.13](../reference/spec.md#213-background-tasks)

### 5.54 Only one worker can claim a task ending

The task store accepts a final result only if the current run ID still matches
and the task is open. Checking status before a separate write could let a late
stop cancel a newer attempt. A stop can wait briefly for a result and follow
at most one retry.

[Spec §2.13](../reference/spec.md#213-background-tasks)

### 5.54b Acknowledgements identify a specific run

`ModelHasResult` checks the run ID, attempt and terminal status before
acknowledging delivery. Two failed launches can leave the same attempt number
and error, so matching either could discard a later notification. Custom tools
must keep the original `Info` because its JSON omits the run ID.

[Spec §2.13](../reference/spec.md#213-background-tasks)

### 5.192 Bind timeline results to explicit task attempts

The timeline uses the task ID and attempt on each snapshot or run start.
A run ID identifies one execution. Treating it as the task ID splits retries
across cards. Assigning an unnumbered result to the current attempt can
replace a retry with an earlier failure.

The display fold preserves nonempty fields across updates, so a summary
needs its own matching attempt. Incomplete records retain their tool calls
but lose unverified task details.

[Task protocol](../reference/protocol.md#tasks--apiv1tasks) · [Rules 20 and 21](workbench-invariants.md#tasks-and-workflows)

### 5.57 Background results wait for delivery

The workbench records any required wake-up in the transaction that finishes a
task. A callback alone could miss a busy or paused session or disappear in a
crash. Results with the same delivery context can share a turn, but they must
wait until the parent is ready.

Reserve the session, then claim the exact pending attempts in one transaction.
A check after launch lets a stale reader start another turn. Both paths
report a retired attempt by ID and regroup the others. Treating a stale
attempt as a missing IM binding would cancel unrelated results in the batch.
Ordinary turns move from `pending` to
`starting` and settle after launch. Recovery requeues unconfirmed launches,
so a crash between launch and settlement can replay a turn. IM turns settle
with their durable run record.

[Rule 32](workbench-invariants.md#tasks-and-workflows)

### 5.208 Bind management authority to a direct conversation

Use fixed role limits and explicit independent permissions on private agents.
A global admin bypass or automatic conversion of the workflow switch would
grant authority without consent. Require a separate owner decision and
revalidate the frozen change inside the write transaction. Stamp the
conversation before it receives management data. This costs a new chat
after revocation and extra storage and locking for decisions. PostgreSQL
serializes short management writes against configuration changes to
protect dependency sets. Never perform remote calls while holding them.

[Rule 39](workbench-invariants.md#tasks-and-workflows) · [Contract](../reference/protocol.md#workbench-management)

### 5.209 Separate configuration proposals from remote access

Expose a typed writer per resource and use the same local transaction for
validation in preview and at commit. A generic forwarding tool would make
publish, activation, installation and network operations reachable through
an ordinary update. Keep them separate. Reject changes to a credentialed
provider or MCP destination. Disconnected MCP servers stay disabled until
the owner reviews credentials and trust. E2B requires a key at creation,
so its owner supplies one directly when approving the displayed destination.

This costs another manual step for remote services and requires a new
proposal when dependencies change. Runtime synchronization happens after
commit so retries cannot replay the configuration write.

[Rule 39](workbench-invariants.md#tasks-and-workflows) · [Contract](../reference/protocol.md#workbench-management)

### 5.211 Generate the browser client from the served REST contract

Each HTTP method has a permanent operation ID. Swag reads the handlers,
then the Go OpenAPI command supplies media-specific errors, open JSON
and nullable types that the annotation language cannot express. The
browser builds Hey API's Fetch client from those exact bytes. Separate
client-side schema fixes and handwritten replicas would drift silently.
The cost is a larger reviewed generated directory and a pinned build tool.

A configuration review identifies an incarnation and its write counter.
A timestamp or a digest of the current value misses changes that restore
the same content. The transaction compares the saved version under lock.
Cascade membership has its own opaque token. This requires a fresh schema
and explicit conflict handling even for writes of identical values.

An administrator who reviews configuration may lack permission to execute
it. A trigger's session can also change hands after admission. Keeping
webhook secrets or queued payloads across that boundary would let the former
owner submit input as the new owner. Disable the triggers at transfer and
require the new owner to update each sender. Include trigger changes in
the session's reviewed set and recheck ownership at launch.

[Rules 4 and 160](workbench-invariants.md#api-contracts) and
[rule 110](workbench-invariants.md#triggers-and-automation)

### 5.210 Keep reviews bound to the configuration the owner saw

A tool name or a resource ID can survive changes to ownership, routing
and dependencies. Match the saved preview and the resumed call, retain
the first pause deadline across sibling decisions, and recheck the
affected callers and selections inside the write transaction. A change
that would stop a bot requires the owner to resolve its bindings first.
Require a fresh site grant after a shared provider changes hands or moves.

This adds row locks to human edits and can require a second review. It
avoids accepting stale requests after a handoff, silently redirecting
member traffic or persisting a key while waiting for another decision.

[Rule 39](workbench-invariants.md#tasks-and-workflows) · [Rule 102](workbench-invariants.md#storage-and-concurrency)

### 5.58 Saving a model-authored workflow requires approval

Retired the name-based authoring pair in favor of explicit, ID-bound
management operations. Existing definitions and executions keep their step IDs.
Even a small valid change requires review. See the management decision below.

[Rule 39](workbench-invariants.md#tasks-and-workflows) · [§5.29](#529-configuration-rows-are-private-or-global)

### 5.72 Task targets depend on the conversation

In ordinary chat, `spawn_task` can choose the entry agent or a direct
handoff target. A separate list could drift, and unrestricted lookup could
reach unintended agents. Offering another agent for background work also
exposes a handoff. Slack uses installation grants and disables handoffs.

[Spec §2.13](../reference/spec.md#213-background-tasks) · [Rule 75](workbench-invariants.md#tasks-and-workflows) · [§5.130](#5130-separate-delegation-from-starting-a-conversation)

### 5.82b Make chat delegation opt-in

Only agents with `behavior.subagents` enabled advertise the four task tools.
Defaulting to delegation would send their schemas and available workflows
even on agents that never start a task. Existing agents with an omitted
setting now need an explicit opt-in. Keep manual workflow starts and the
separate background command setting independent.

[Rule 34](workbench-invariants.md#tasks-and-workflows) · [Agent settings](../reference/protocol.md#agents--apiv1agents)

### 5.97 Background commands are tasks

The workbench tracks each background command as a single-attempt task. A
separate job system would duplicate cancellation, restart recovery and parent
notifications. Commands count toward the parent's task limit. A restart marks
interrupted commands as failed, and running one again requires a fresh call.

[Rule 96](workbench-invariants.md#tasks-and-workflows) · [§5.96](#596-background-commands-redirect-output-inside-the-sandbox)

### 5.105 Task refusals use sentinels or a typed status

Use `errors.Is` for limit and retry refusals. Stopping a finished task returns
`*AlreadyFinalError` with its status, which callers need even when they
ignore the accompanying result. Exposing a type for every refusal would add
unused fields. Callers needing numeric limits must read their configuration.

[Spec §2.13](../reference/spec.md#213-background-tasks)

### 5.118 One check enforces the per-parent task limit

The task manager checks `max_tasks_per_session` on spawn and retry under a
per-parent lock. Counting runs again could block an active workflow's next
step after a limit change. The lock covers one process, and a stopped task's
run may briefly overlap its replacement.

[Rule 107](workbench-invariants.md#tasks-and-workflows) · [Spec §2.13](../reference/spec.md#213-background-tasks)

## Triggers and scheduling

### 5.75 Triggers ignore standing command approvals

Trigger runs and the tasks, workflow steps and wake-ups they start each begin
with empty command grants. Reusing session trust could let webhook content run
commands a person approved in another context. Gated commands may wait for
review on every run. Broader grants also apply to the person's session.

[Rule 84](workbench-invariants.md#triggers-and-automation)

### 5.80 Trigger payloads are untrusted data

The workbench labels webhook payloads and task reports as external data.
Appending a raw payload to the author's instructions could make a third
party's text look like a user request. A model can still follow those
instructions, so command grants and approval checks remain necessary.

[Rule 85](workbench-invariants.md#triggers-and-automation) · [§5.75](#575-triggers-ignore-standing-command-approvals)

### 5.121 Triggers queue work before launch

Cron ticks and signed webhooks queue durable wake-ups before starting. Busy
or paused sessions defer agent turns. Workflows can start in child sessions
within the task limit. Immediate starts alone would lose unattended work.
Claiming a batch before launch prevents duplicates but risks loss if the
server crashes between those steps.

[Rule 110](workbench-invariants.md#triggers-and-automation) · [Triggers](../reference/protocol.md#workflows--apiv1workflows)

### 5.121b A queued delivery keeps its original destination

Each queued delivery keeps the verified session and agent or workflow. A
trigger ID alone could redirect private payloads after an edit. Disabling or
retargeting cancels pending deliveries and preserves replay protection.
Already claimed work may still start at the original destination.

[Rule 110](workbench-invariants.md#triggers-and-automation) · [Triggers](../reference/protocol.md#workflows--apiv1workflows)

### 5.189 Retire trigger deliveries at edit time

Keep replay receipts with the surviving trigger in the transaction that
changes its destination. A startup repair would revisit every installation
to support old unbound deliveries. Databases with those deliveries no longer
have a replay guarantee across deletion of the former session.

[Rule 110](workbench-invariants.md#triggers-and-automation)

### 5.122 Missed ticks coalesce into one run

At startup, each enabled cron trigger gets one delivery if a tick was due
since the last recorded fire or edit. Skipping missed ticks could miss a
daily job entirely. Replaying every tick could repeat the same work. Many
triggers may start together after downtime.

[Rule 111](workbench-invariants.md#triggers-and-automation)

## MCP and skills

### 5.20 Callers share the MCP connection

Canceling an MCP caller ends its wait. The shared connection owns the request
lifetime because canceling a transport request could disconnect other runs
using the same server. An outstanding request can continue until it finishes,
reaches its deadline or the connection closes.

[Spec §2.16](../reference/spec.md#216-mcp-client-shared-connections-and-retry)

### 5.21 MCP reconnects without repeating a tool call

`Options.Redial` repairs a shared MCP connection for all callers. Tool
discovery can wait for recovery. Repeating a tool call could duplicate a
write whose reply was lost. Hosts must supply a fresh transport, and repeated
disconnects increase the wait between attempts.

[Spec §2.16](../reference/spec.md#216-mcp-client-shared-connections-and-retry) · [§5.20](#520-callers-share-the-mcp-connection)

### 5.21b MCP listings and tool calls have different retry rules

MCP listings can retry transport and server failures. A tool call qualifies
only when dialing failed. A general model retry policy could repeat
a server rejection indefinitely, and a tool's read-only hint cannot guarantee
safe replay. Ambiguous failures reach the caller even if nothing ran.

[Spec §2.16](../reference/spec.md#216-mcp-client-shared-connections-and-retry)

### 5.25 Workbench MCP uses Streamable HTTP

The workbench connects to MCP servers over streamable HTTP. Allowing stored
configurations to launch stdio commands would grant access to the server's
operating system account. Operators need an external proxy for stdio servers.
SDK embedders choose their own transport.

[MCP servers](../reference/protocol.md#mcp-servers--apiv1mcp-servers) · [§5.116](#5116-callers-supply-the-mcp-transport)

### 5.26 A skill is one SKILL.md document

The workbench stores each skill as a single `SKILL.md` document and loads it
through `read_skill`. Bundled file trees would require a separate storage
system and rules for resolving paths. Authors must include required content
in the document or explain how to fetch it.

[Skills](../reference/protocol.md#skills--apiv1skills)

### 5.26b Use the chat skill index for slash commands

Resolve the menu and the model index from the same selected records.
Loading the winning document by ID avoids switching to an unselected
private copy with the same name. Registering one tool per skill would
increase the cost of ordinary requests. Explicit commands use the existing
reader and its approval path, at the cost of a tool turn.

Drafting needs a model only when the user supplies a brief. Use the
selected primary model and recent visible messages. Running the full
agent would also grant workspace tools. A separate save lets the user
correct the generated document before creating a private skill.

[Rule 157](workbench-invariants.md#memory-and-context) · [Skill commands](../reference/protocol.md#skills--apiv1skills)

### 5.31 Repository identity and skill publication

Imported skill names include their repository label. Publication and transfer
apply to the whole repository group for one owner. Selecting by URL alone
could update another owner's copy. Transfers into an existing group are
refused, and syncing a published group can publish new upstream skills.

[Skills](../reference/protocol.md#skills--apiv1skills) · [§5.29](#529-configuration-rows-are-private-or-global)

### 5.90 A connection's protocol version is pinned per server

`mcp.Options.ProtocolVersion` lets each server use a supported handshake
version. Some servers disconnect when newer subscription streams resume.
Disabling notifications would leave tool lists stale, and downgrading every
server would remove newer features elsewhere. Operators must revisit explicit
pins as servers gain support.

[Spec §2.16](../reference/spec.md#216-mcp-client-shared-connections-and-retry) · [MCP servers](../reference/protocol.md#mcp-servers--apiv1mcp-servers)

### 5.116 Callers supply the MCP transport

`mcp.NewWithTransport` accepts a transport configured by the caller.
`Options.ToolFilter` controls tool visibility. Separate constructors and
allow lists would duplicate transport options and filtering rules. Callers
import the MCP SDK to configure transports and supply a predicate even for a
fixed list.

[MCP connections](../howto/mcp.md#connecting-a-server) · [Spec §2.16](../reference/spec.md#216-mcp-client-shared-connections-and-retry)

### 5.171 The MCP client preserves arguments and delegates page freshness

Keep each argument value as raw JSON while checking required keys. Converting
numbers to floating point can round a record ID before the request leaves.
The adapter gives up direct access to typed values it does not need.

Reuse the Go SDK's per-page TTLs on modern connections. A second cache
of adapted tools could outlive any page, including on servers that omit
change notifications. This repeats adaptation on each listing and can
increase requests for zero-TTL catalogs. Legacy sessions keep their cache.

[Spec §2.16](../reference/spec.md#216-mcp-client-shared-connections-and-retry)

### 5.172 Route MCP progress per attempt

Use a fresh token because two runs on one connection can reuse a model's
call ID. A bounded queue lets the caller emit updates without blocking the
MCP notification handler behind a slow consumer. Some updates can be lost.
Detaching the queue on cancellation leaves the shared request running.
The existing progress event carries display text and the final result
remains the only tool output sent to the model.

[Spec §2.7g](../reference/spec.md#27g-tool-progress) · [Spec §2.16](../reference/spec.md#216-mcp-client-shared-connections-and-retry)

### 5.173 Read server capabilities from the live handshake

Show a small set of fields from the connected session. Calling
`server/discover` on every panel read adds network traffic and fails
on legacy connections. A snapshot can lag changes until reconnect.
Server instructions and arbitrary extension settings stay out of the API.

[Rule 147](workbench-invariants.md#credentials-and-connections) · [MCP servers](../reference/protocol.md#mcp-servers--apiv1mcp-servers)

### 5.174 Host one public MCP OAuth client document per HTTPS origin

Automatic registration uses the workbench's configured public origin.
Deriving an identity from request headers would let the request choose
the callback. Per-server documents would needlessly publish connection
details. Operators must make the fixed document reachable, and moving
the origin requires fresh authorization. Explicit client IDs take
precedence and older providers can still register dynamically.

[Rule 146](workbench-invariants.md#credentials-and-connections) · [Registration](../howto/mcp-oauth-troubleshooting.md#register-the-workbench)

## Sandboxes and workspaces

### 5.14 Sandbox file tools share exec's path view

File tools resolve paths as shell commands do. Treating the working directory
as a virtual root would break absolute paths returned by commands. Persistent
Docker containers need in-container access to see temporary mounts. Host-side
operations on Docker bind mounts remain confined to `HostDir`.

[Spec §2.7t](../reference/spec.md#27t-sandbox-file-tools-share-execs-path-view)

### 5.19 Container adoption requires a matching configuration

Docker reuses a named container only after verifying ownership and matching
its configuration fingerprint. Image and mount checks alone could preserve
outdated network access, user privileges or resource limits. Replacing a
mismatched managed container loses changes outside persistent storage.

[Spec §2.7n](../reference/spec.md#27n-a-sandboxs-environment-is-part-of-its-container-identity) · [§5.66](#566-replacing-a-sandbox-can-preserve-its-container)

### 5.27 Workbench sandboxes use Docker or E2B

The workbench runs commands in Docker or E2B-compatible sandboxes. SSH
connects to a remote Docker daemon. Direct local or SSH execution would grant
the host account's privileges to commands. Operators must provide a sandbox
service and, for SSH, access to the Docker socket.

[Rules 27 and 45](workbench-invariants.md#workspaces-and-sandboxes) · [Sandboxes](../reference/protocol.md#sandboxes--apiv1sandboxes) · [§5.34](#534-one-backend-for-e2b-compatible-services)

### 5.28 Workspaces own storage and containers

Each workspace belongs to one user and has its own working tree and sandbox
instance. A session path alone could point to unrelated files on another
machine. Changing sandboxes requires the same backend type and storage
destination. Sessions and tasks sharing a workspace also share file changes.

[Rule 27](workbench-invariants.md#workspaces-and-sandboxes) · [Rule 52](workbench-invariants.md#ownership-and-session-changes) · [Workspaces](../reference/protocol.md#workspaces--apiv1workspaces)

### 5.32 Workspace environment values are write-only

Workspace details show environment variable names and mask their values. With
a process key configured, stored values are sealed to their workspace.
Requiring a secret flag on each variable could expose an unmarked credential.
Programs and terminals inside the sandbox can still read the values.

[Rule 27](workbench-invariants.md#workspaces-and-sandboxes) · [Secret handling](../reference/protocol.md#secret-handling)

### 5.33 Docker workspaces use dedicated volumes

Each Docker workspace owns a named volume and tracks configuration changes
through one runtime generation. Host bind mounts would tie file access to
host permissions. The workbench defaults to root inside the container so
users can install packages. Operators must export files before deletion and
handle any storage cleanup failure.

[Rules 27 and 46](workbench-invariants.md#workspaces-and-sandboxes) · [Workspaces](../reference/protocol.md#workspaces--apiv1workspaces)

### 5.34 One backend for E2B-compatible services

One client handles E2B-compatible services through endpoint, domain,
credentials and headers. Separate cloud backends would duplicate the same
operations. The client renews leases during use. An idle terminal may outlive
its lease, and the team must maintain the protocol codec.

[Spec §2.7u](../reference/spec.md#27u-an-e2b-compatible-service-is-addressed-by-its-responses) · [Sandboxes](../reference/protocol.md#sandboxes--apiv1sandboxes)

### 5.36 Workspace references freeze sandbox identity

Each sandbox row combines its destination and runtime settings. Splitting
them into targets and templates would allow incompatible pairs. While
workspaces exist, the destination, backend type and E2B settings that cannot
change on resume stay fixed. Operators must rotate repeated credentials on
every affected row.

[Rule 45](workbench-invariants.md#workspaces-and-sandboxes)

### 5.37 E2B disables internet access by default

E2B creation explicitly disables internet access by default. Omitting the
field could expose a sandbox to the network under a service's own defaults.
Operators must opt in when a task needs external resources, including package
downloads.

[Spec §2.7o](../reference/spec.md#27o-a-docker-sandbox-runs-as-the-images-user-and-joins-no-network)

### 5.38 Docker workspaces have default CPU and memory limits

The workbench defaults each Docker container to 4096 MiB of memory and 2
CPUs. Unbounded workloads could exhaust a shared host. Applying the same
limits in the SDK would impose deployment assumptions on embedders. Operators
must raise the caps for larger workloads.

[Sandboxes](../reference/protocol.md#sandboxes--apiv1sandboxes)

### 5.48 Large file rollback in apply_patch

`apply_patch` temporarily renames oversized files during deletion so it can
undo a failed patch. Requiring an in-memory snapshot would block deletes that
need no file contents. Backends must support atomic rename. Updates and moves
still require the file to fit the read limit.

[Spec §2.7s](../reference/spec.md#27s-apply_patch-locates-hunks-by-whole-lines)

### 5.66 Replacing a sandbox can preserve its container

When a replacement sandbox takes over a workspace, the retiring Docker client
releases its connection. Stopping the shared container could interrupt active
commands. Recreating it for unrelated edits would discard installed software.
A pending stop can therefore lapse, leaving the replacement responsible for
shutdown.

[Rule 27](workbench-invariants.md#workspaces-and-sandboxes) · [Spec §2.7p](../reference/spec.md#27p-stop-keeps-the-filesystem-and-promises-nothing-else)

### 5.70 E2B ports expose direct addresses

The workbench displays the E2B service's public host for copying. Proxying
traffic would add a gateway for an address the service already supplies.
Opening the dialog costs one lookup, and the service controls access and
whether a browser can display the response.

[Rule 53](workbench-invariants.md#workspaces-and-sandboxes) · [Workspaces](../reference/protocol.md#workspaces--apiv1workspaces)

### 5.71 The daemon confirms running state

E2B `Status` checks the daemon's `/health` when the service reports a running
sandbox. The service record can lag a pause, and a cached state would miss
changes made elsewhere. Each check adds a request, and a transient gateway 5xx
can make a running sandbox appear stopped.

[Spec §2.7u](../reference/spec.md#27u-an-e2b-compatible-service-is-addressed-by-its-responses)

### 5.95 Truncated command output can spill to disk

With `SpillDir` set, `exec_command` saves truncated captures in the workspace
and includes the path in its output. Docker bind mounts can make `/tmp`
inaccessible to file tools. Saving requires another command and leaves
potentially sensitive text on disk until cleanup. Capture limits still apply.

[Spec §2.7v](../reference/spec.md#27v-exec-output-past-the-cap)

### 5.96 Background commands redirect output inside the sandbox

The host decides how to launch approved background commands. `Command.Run`
redirects output to files inside the sandbox. Routing output through the host
would require buffering and risk losing it on restart. The user needs a
terminal to follow live output, and the model gets a bounded result when the
command ends.

[Spec §2.7w](../reference/spec.md#27w-background-commands) · [§5.97](#597-background-commands-are-tasks)

### 5.98 A workspace is the working tree

A workspace holds the working tree a session can use. Projects are directories
within it. A separate project record would add another identifier to runs,
tasks and approvals for a location the shell can select with `cd`. Users or
agents must populate the workspace and choose the right directory.

[Rule 27](workbench-invariants.md#workspaces-and-sandboxes)

### 5.112 Sandboxes expose one command interface

All sandbox backends implement `ExecStream`. The shared `sandbox.Exec`
helper buffers each output stream up to its cap. Separate execution paths
can disagree about timeouts and read failures. Backends without live output
must write the collected bytes when the command ends.

[Spec §2.7m](../reference/spec.md#27m-a-sandbox-reports-its-own-timeout-never-the-callers-ending) · [Spec §2.7v](../reference/spec.md#27v-exec-output-past-the-cap)

### 5.113 The local sandbox always has a working directory

`LocalSandbox` shares one working directory across commands and file
operations. Separate directories would hide files from later tools. Only
`PATH`, `HOME`, `TMPDIR` and request variables reach child processes. With
no `WorkDir`, callers must close the sandbox to remove its temporary
directory.

[Spec §2.7q](../reference/spec.md#27q-a-sandbox-makes-its-working-directory) · [Local execution](../howto/sandbox.md#local-development-only)

### 5.114 Command policy belongs outside exec_command

`exec_command` uses `NeedsApprovalFunc` for review and relies on the sandbox
backend for isolation. A regular expression cannot interpret shell behavior
well enough to enforce isolation. Hosts that require additional command
restrictions must implement them in their own policy or tool wrapper.

[Spec §2.7j](../reference/spec.md#27j-sandbox-command-policy) · [Spec §2.7l](../reference/spec.md#27l-sandbox-tool-argument-decoding)

### 5.85b Select workspace tools by approval policy

Ordinary execution uses the shell and keeps `apply_patch` for reviewable
changes with rollback. Advertising every file operation would repeat
capabilities on each request. A shell can require approval even to list
a directory. Offer dedicated reads when review is required. Ordinary reads
depend on the image's shell utilities.

[Rule 156](workbench-invariants.md#workspaces-and-sandboxes)

### 5.158 Track sandbox holders after eviction

Removing a client from the cache prevents new work from joining it, but
does not release its terminals or runs. Counting only cached clients lets
a second stop interrupt them. Treating a status read as work would instead
cancel the stop. Count draining clients until release. Keep the newest
client for a deferred stop and reload the stored E2B target at pause time.
The extra read covers a request that waited through a configuration edit
or a new instance claim. A failed lookup cannot confirm a successful pause.

Docker can stop the named container during an ordinary client close.
Reserve the workspace before dropping the lock for that operation, even
when an edit evicts an idle client. A new acquisition may have to wait
for the daemon, but cannot adopt a container midway through shutdown.

[Rule 140](workbench-invariants.md#workspaces-and-sandboxes) · [§5.66](#566-replacing-a-sandbox-can-preserve-its-container)

### 5.159 Claim a remote instance against the workspace snapshot

Provisioning can outlast an edit or race another client in the same
generation. An unconditional write can lose the winning instance's files
and leave it running. Compare both the generation and previous instance
ID in one update. A losing request fails and must retry with fresh state.
If an evicted holder wins, replace any same-generation client that cached
the previous ID or transfer the pending pause to the winner. Existing
holders keep their references until they finish.

[Rule 141](workbench-invariants.md#workspaces-and-sandboxes) · [§5.34](#534-one-backend-for-e2b-compatible-services)

### 5.160 Bound Docker cleanup after cancellation

Reusing a cancelled context skips cleanup. Detaching without a deadline
can block the caller indefinitely. Give each cleanup attempt a separate
budget so removal can still run after a failed kill. An unreachable daemon
may leave resources for the operator to remove.

[Spec §2.7m](../reference/spec.md#27m-a-sandbox-reports-its-own-timeout-never-the-callers-ending)

### 5.161 Name output files per execution

Call IDs can repeat across sessions or match after sanitizing. A timestamp
alone cannot separate concurrent calls. Add a random component shared by
both streams of one execution. The paths are longer and must be read from
the result.

[Spec §2.7v](../reference/spec.md#27v-exec-output-past-the-cap)

## Accounts and access

### 5.29 Configuration rows are private or global

`scope` controls visibility and `owner_id` changes only on transfer. Letting
admins edit a member's private configuration would obscure who controls its
credentials. Only admins publish, but authors retain edit access after
publication. Global configurations require global references. Operators must
control outbound access to member-supplied URLs.

[Rule 42](workbench-invariants.md#ownership-and-session-changes) · [Authorization](../reference/protocol.md#authorization)

### 5.30 Credentials belong to the configured service

Store credentials with the resource that uses them. A global fallback key
could let a member's endpoint use credentials intended for another provider.
Each provider needs its own usable credential, and agents reference the
provider for both primary and fallback models.

[Secret handling](../reference/protocol.md#secret-handling) · [§5.69](#569-fallbacks-reference-a-provider)

### 5.41 ChatGPT provider sign-in uses a pasted callback

ChatGPT provider login uses a callback URL pasted from the browser. A
loopback listener on a remote workbench cannot receive a redirect to the
user's computer. Completing authorization requires one manual paste even when
the workbench runs locally.

[ChatGPT OAuth](../reference/protocol.md#chatgpt-oauth) · [Scope](scope.md)

### 5.42 Image attachments use public S3 URLs

The workbench stores image references and resolves them to stable public URLs
in an S3-compatible bucket when calling the model. Signed URLs can expire
during replay and invalidate cached prompt prefixes. Uploads require a
configured bucket, and anyone with the URL can read the image.

[Rule 56–58](workbench-invariants.md#images-and-attachments) · [Attachments](../reference/protocol.md#attachments--apiv1attachments)

### 5.64 OAuth sign-in requires a verified email

OAuth admission checks a verified email against the configured addresses and
domains. GitHub logins use the primary verified address. Handles can change,
and checking organization membership would require additional access. Teams
using personal GitHub accounts may need to list each primary address
separately.

[OAuth mode](../howto/workbench-auth.md#oauth-mode)

### 5.64b Composer drafts follow the account across sign-ins

The browser keeps drafts and selections under the signed-in account and clears
submitted content only after acceptance. A session ID alone would expose the
new-session draft across accounts. Preserving drafts through logout leaves
local data on the device, so people sharing it need separate browser profiles
for privacy.

[Rule 77](workbench-invariants.md#ownership-and-session-changes) · [Browser drafts](../howto/workbench-auth.md#browser-drafts)

### 5.89 Outbound proxies use process settings

The workbench uses `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY` for outbound
HTTP. A setting managed after sign-in would miss the login exchange, and a
custom flag would duplicate Go's proxy configuration. Changes require a
restart. Operators must list internal endpoints that need direct connections.

[Rule 54](workbench-invariants.md#startup-and-configuration) · [Spec §2.14](../reference/spec.md#214-the-sdk-reads-no-environment-variable)

## Server and database

### 5.43 Config booleans are stated positively

Stored configuration uses positive flags. For a default-on capability, an
optional boolean distinguishes an omitted setting from an explicit opt-out.
Negated flags make saved values harder to interpret. The bridge translates
the value when an SDK option uses the opposite polarity.

[Agent settings](../reference/protocol.md#agents--apiv1agents)

### 5.59 Incompatible schemas require a fresh database

The workbench checks its schema at startup and refuses incompatible tables or
unique indexes. Maintaining migrations would require a second description of
each supported layout. An incompatible release therefore requires operators to
preserve any needed data and recreate the database. Release notes must flag
these changes.

[Rule 25](workbench-invariants.md#storage-and-concurrency) · [Upgrade and rollback](../howto/workbench-deploy.md#upgrades-and-rollback)

### 5.67 Lists use JSON in the database

Agent list fields use JSON arrays in the API and JSON text in storage. Encoded
strings would force clients to parse each field and hide its type from
generated clients. Callers must preserve the distinction between
`skills: null` for all visible skills and `skills: []` for none.

[Rule 1](workbench-invariants.md#api-contracts) · [Agents](../reference/protocol.md#agents--apiv1agents)

### 5.101 Handlers share one error mapping

REST handlers return errors. A shared classifier maps store and session
failures to HTTP responses. Separate mappings could give the same busy
session different status codes depending on the route. Handlers still need
to identify failures specific to their operation.

[Rule 100](workbench-invariants.md#api-contracts)

### 5.102 The server ships with two build tags

Release builds use `nomsgpack` and `validator_novalidatefn`. Untagged builds
include an unused codec and retain otherwise unused methods for reflective
validation. These tags keep the binary small, but handlers must avoid the
`validateFn` tag and CI must check binary size.

[Rule 101](workbench-invariants.md#startup-and-configuration)

### 5.107 Generic writes must preserve store constraints

Each store exposes only writes that enforce its full contract. Public
generic writes on an embedded `CrudStore` could bypass ownership checks,
cascades or restrictions on editable fields. Stores with simple writes still
need a method for each operation they expose.

[Rule 103](workbench-invariants.md#storage-and-concurrency)

### 5.108 The bridge's dependencies are validated once

`bridge.NewRunner` reports missing dependencies at construction. Checking
each use separately could let a run announce an approval pause without
saving it. Tests must supply the full dependency set. The constructor checks
the store bundle as a whole, so callers must populate it completely.

[Rule 104](workbench-invariants.md#startup-and-configuration)

### 5.109 Process configuration is a value

The server reads flags and environment defaults once into a configuration
value. Scattered validation could open a database or create a user before
detecting an invalid option. Configuration errors take precedence over bind
errors. Trusted proxy validation waits for Gin to parse the addresses.

[Rule 105](workbench-invariants.md#startup-and-configuration)

## Tracing and replay

### 5.6b Applications choose their trace exporter

Consumers export spans through `tracing.Processor`. Linking OpenTelemetry
into the core would add a dependency to every application, including those
that store spans directly. Exporters must carry workflow metadata across the
separate root spans created by handoffs.

[Spec §2.11e](../reference/spec.md#211e-span-coverage) · [Tracing](../howto/tracing.md)

### 5.50 Trace payloads are deduplicated within a session

Trace spans reference payload elements by hash within each session. Storing a
full input per span makes trace size grow quadratically. Global deduplication
would complicate deletion and retention. Identical content such as tool
schemas therefore occupies space once in each session that uses it.

Retention rechecks each candidate under the same lock as span writes and
forks. An earlier idle check can miss a new span that shares an old blob.
All stores in the [single server](workbench-invariants.md#startup-and-configuration)
share a fixed set of locks. A sweep invalidates cached hashes on that lock.
Unrelated sessions sharing a lock may briefly wait or reload their hashes.

[Rule 62](workbench-invariants.md#providers-and-replay)

### 5.55 Each subscriber has its own event buffer

Each subscriber has a separate buffer and receives a `*GapError` when it
misses events. A shared queue lets the slowest reader stall everyone. Silent
drops leave an incomplete timeline looking intact. Isolation costs memory per
subscriber, and readers must handle a gap at the end of the stream.

[Spec §2.11](../reference/spec.md#211-event-fan-out)

### 5.81 Injected input uses run.injected

`run.injected` marks where queued input entered a live run. Reloading the
transcript at each injection could race incoming events and disrupt reading.
The client matches Slack inputs by ID when available. Ordinary chat matches by
text and order, so a guardrail replacement can leave the original draft
unmatched.

[Rule 16](workbench-invariants.md#live-chat-and-reconnects)

### 5.91 The Context report uses recorded input

The Context panel reads the latest saved measurements, including MCP tool
sizes. Fetching live listings would delay the panel and mix the previous run's
inputs with current server state. Configuration changes appear after the next
build, and a server that missed the measurement deadline shows as unavailable.

[Rule 93](workbench-invariants.md#providers-and-replay)

### 5.104 A run's trace closes before its stream's last yield

Fresh and resumed runs close their traces before yielding completion or
failure. Closing afterward would leave the trace open while a consumer
processes the result. A slow `OnTraceEnd` callback therefore delays delivery
of the terminal event.

[Spec §2.0](../reference/spec.md#20-entry-points)

### 5.145 Replay captures the request's body options

Replay uses the traced agent configuration ID, tool strictness and request
body settings when available. Edited settings replace the original, even
when empty. Merging current defaults could silently restore cleared options.
Body fields require sensitive tracing, and missing or ambiguous agent
identities require manual selection.

[Replay](../reference/protocol.md#playground--apiv1playground) · [Rule 129](workbench-invariants.md#providers-and-replay)

## Workbench interface

### 5.169 Limit credential exposure in generated session metadata

[System Agents](../reference/protocol.md#system-agents) mask recognizable
credentials before clipping conversation text. A prompt alone cannot keep
a credential out of a request or a fallback title. Refuse to send an
existing notes file with a match. Rewriting a masked copy could silently
destroy the original value. Accept false positives and keep manual editing
available. Reviewers still need the actual evidence.

In a 50-title comparison, seven DeepSeek Flash responses spent all 384
tokens on reasoning. With 1,024 tokens all 50 completed. Disabling reasoning
also avoided truncation but produced more overlong titles. A long summary also ran
out of room at 1,024 tokens. Allow 2,048 for summaries and notes and accept
the higher worst-case cost. Review budgets and approval rules stay unchanged.

### 5.163 Reuse primary models for system tasks

[System Agents](../reference/protocol.md#system-agents) issue bounded
requests with fixed instructions. Rebuilding a complete agent would expose
its tools and context and could start another title request. The single
primary has no fallback. Summaries require an explicit request and one
extra row per summarized session to avoid changing compaction or replay.

Require a single complete answer. Picking the first text can hide a refusal
or a conflicting verdict. A provider that splits an answer across messages
will need a fresh request or human review.

### 5.92 Inspector headers describe the selected view

The Inspector header keeps the current view's icon, name and count. Repeating
the selected item's label there would hide the view name and duplicate the
list or transcript. A separate row identifies the item. Reading the full ID on
a narrow panel may require selecting it.

[Rule 94](workbench-invariants.md#forms-and-navigation) · [§5.138](#5138-keep-the-inspector-usable-beside-the-conversation)

### 5.94 The composer dock floats over the transcript

The composer and queue stay open above the transcript, which reserves room for
them. Collapsing the composer would hide tools and disturb the draft while the
user reviews earlier replies. A long draft leaves less space for messages, so
the draft and queue scroll independently.

[Rule 95](workbench-invariants.md#live-chat-and-reconnects)

### 5.136 Settings controls communicate when edits take effect

Switches apply immediately. Checkboxes edit a draft that survives resizing
the Settings dialog. Comparing editable values with the opening draft
catches button changes that input events miss and lets users revert without
a discard prompt. Editors must include every editable value in the
comparison.

[Rules 41, 51 and 66](workbench-invariants.md#forms-and-navigation)

### 5.137 Workflows and IM adapt to the available pane

Workflows and IM choose table, list and detail layouts using the available
pane width. Viewport breakpoints miss sidebar resizing, and keeping requests
in individual rows would lose retry state on layout changes. Each hub
maintains both renderings with shared actions, request state and draft
checks.

[Rules 41, 51 and 66](workbench-invariants.md#forms-and-navigation)

### 5.138 Keep the Inspector usable beside the conversation

The Inspector docks only when enough space remains for both it and the
conversation. Saving a temporary width after sidebar resizing would erase
the user's preference. Narrow views use an overlay that covers chat until
dismissed. Expandable details take vertical space but keep values and errors
readable.

[Rule 22](workbench-invariants.md#providers-and-replay) · [Rules 79 and 94](workbench-invariants.md#forms-and-navigation)

### 5.139 Separate button size from the mobile tap target

Mobile actions reserve extra space around each visible button, including
both halves of split controls. Enlarging the button itself would crowd
compact rows. Overlapping targets could activate a neighboring action.
Distinct targets take more room, so grouped actions may wrap on small
phones.

[Rule 125](workbench-invariants.md#forms-and-navigation)

### 5.140 Group auxiliary information by meaning

`InlineMeta` lets independent fields wrap and keeps short pairs together.
Joining everything into one string can leave punctuation at line breaks.
Splitting formatted strings can damage names or receipt headers. Longer
descriptions occupy separate lines, and reading a full request ID takes an
extra action.

[Rule 126](workbench-invariants.md#forms-and-navigation)

### 5.141 Give each workbench view one address

Each hub opens its default tab at the hub root. Inspector detail URLs retain
the list path, and mobile Settings distinguishes its directory from an open
section. Remembering the last tab could make a bookmark reopen the wrong
view. Bookmarks must identify any nondefault tab.

[Rules 61 and 127](workbench-invariants.md#forms-and-navigation)

### 5.149 Keep session selection and activity separate

The sidebar marks the current session with a leading bar. Separate icons
show activity and approvals. The collapsed rail counts pending approvals
across filters. Recoloring the bar during a run would obscure selection.
Reserving space for the row menu keeps titles stable but truncates them
sooner.

[Rule 68](workbench-invariants.md#forms-and-navigation) · [Rule 86](workbench-invariants.md#live-chat-and-reconnects) · [Rule 125](workbench-invariants.md#forms-and-navigation)

### 5.206 Filter the session list for approval counts and failure alerts

The title and rail request only sessions requiring action or reporting
failure, across all pages. Counting approval calls would miss tasks waiting
for input and count some conversations more than once. The session list
still applies visibility rules and resolves Slack titles. Checking for
failures still reads the latest run entry per session. A newly announced
alert outside the filtered list needs a refresh to confirm its visibility.

[Rule 86](workbench-invariants.md#live-chat-and-reconnects) · [Session filters](../reference/protocol.md#sessions--apiv1sessions)

### 5.150 Bound the text rendered by a tool card

Tool cards preview the live tail or both ends of a result and reveal more on
demand. Earlier progress stays fixed while someone reads it. Approval inputs
remain intact. Clipping a full text node still forces the browser to lay it
out. Retaining text for copying costs memory, and browser search covers only
revealed text.

[Rules 18 and 132](workbench-invariants.md#live-chat-and-reconnects)

### 5.194 Refresh conversation details on demand

Every owner connection receives run events. Fetching each completed
conversation on every tab multiplies history reads, including for chats
the viewer never opened. Keep live status, task decisions and queued inputs
current from events. Invalidate background reads and reconcile the visible
chat with storage. The first visit after a change pays for a fresh read.

Workflow runs follow workflow task events directly. Scanning every cached
task on each streaming update did the same work even with the hub closed.
A hidden Runs view catches up on return, leaving historical pages in place.

[Rule 73](workbench-invariants.md#live-chat-and-reconnects) · [Rule 51](workbench-invariants.md#forms-and-navigation)

### 5.207 Keep eight idle conversations in the workbench

Paging limits the first read of one conversation. Keeping every visited
transcript and every completed background run still grows with the lifetime
of a tab. Retain the visible conversation and the eight most recently idle
ones. This lets frequent switches reuse loaded pages without measuring
shared strings or serializing the transcript on each update.

Keep live work, queued input, pending decisions, unresolved branch changes
and a retracted answer outside this limit. Evict a conversation with its
read markers so a late response cannot restore it. Reopening it reads the
latest page again. Older pages and expanded span payloads require another
read. One large conversation can still use substantial memory.

[Rules 17 and 73](workbench-invariants.md#live-chat-and-reconnects)

### 5.195 Page message history and trace summaries by run

Reading every stored message and span after each reply makes a long chat
progressively slower. Start with recent messages, page backwards and use
a separate cursor to append new entries. Read the boundaries and entries
in one snapshot. Keep the existing complete transcript endpoint.

Fixed row counts split tool calls from their results. Extend the older
edge through a contiguous run, accepting that one large turn can exceed
the requested limit. Branch moves and compactions can change earlier
rows. Reuse the complete projection in these cases and resume incremental
reads from its high water mark. See [§5.204](#5204-page-amended-messages)
for display updates.

A trace run can resume after other runs have started. Page by the first
stored span and include every span in each selected run. A cursor on the
latest span alone would move a resumed run between pages. Recover missing
parents from the full summary. The two supporting indexes add storage and
write cost. A large run can still return many spans.

[Rule 158](workbench-invariants.md#live-chat-and-reconnects)

### 5.204 Page amended messages

A single display amendment used to send the entire transcript on every
open. Count visible messages at the boundary and fold the indexed updates
in store order. A trailing amendment advances the cursor. An amendment
can precede its target, so restricting both reads to the page would miss
updates. A repeated call ID belongs to the last matching tool call.

Sort only the amendments after reading them. Ordering the SQL query by
sequence can make SQLite scan the entire transcript. Older pages with
amended calls also check newer displays for repeated IDs. Accept these
reads to avoid a second, mutable representation of the transcript.

[Rule 158](workbench-invariants.md#live-chat-and-reconnects)

### 5.199 Refresh the selected attempt in every window

Two attempts can both be idle. A status transition alone misses the
switch, while reloading on every idle event repeats ordinary history reads.
Include the selected entry in the existing status broadcast for a branch
move. This lets the initiating window recognize its own in-flight read.
Other windows discard their cursors and refresh the next time the chat
is visible.

Reading history and approvals can fail after the move succeeds. Keep the
draft, hide the old attempt and require a successful read before sending.
This can delay regeneration or require a manual retry.

[Rules 19](workbench-invariants.md#ownership-and-session-changes) and [73](workbench-invariants.md#live-chat-and-reconnects)

## Slack and IM

### 5.188 Display saved IM topics

Keep the stored title unless it matches the current topic format and has
a bot mention to label. Inferring older titles from channel names and full
message receipts adds queries and can reinterpret user text. Historical
prefixes and attachment placeholders therefore remain visible as saved.

[Session search and display](../reference/protocol.md#sessions--apiv1sessions)

### 5.125 One account owns each Slack installation

The installation owner can be a member or an admin. Local turns keep Slack
restrictions. The previous admin-only gate prevented private member bots.
A shared inbox would expose private messages to unrelated staff. Give
operators versioned suspension and release controls instead. This requires
separate member quotas, explicit skills and owner review of sensitive tools. Members need to know [who can read their DMs](#5154-explain-dm-privacy-before-members-use-the-app).

[Rules 114 and 115](workbench-invariants.md#slack-and-im) · [IM connections](../reference/protocol.md#im-connections-and-thread-delivery)

### 5.126 Track each request and each physical reply

Each accepted Slack request gets a durable receipt and its own turn in
thread order. The outcome and ordered reply parts commit together. Combining
requests could lose an answer, and repeating a run could repeat tool
effects. An uncertain post blocks that thread until verification or owner
review.

[Rule 114–117](workbench-invariants.md#slack-and-im)

### 5.127 Relay authority travels with the posted request

A verified final fragment identifies the recipient and thread generation.
Checking the latest speaker could grant someone else's access. Relays use
the original member's permissions. Scheduled requests need explicit permission
on both sides. A hop limit shared by one owner's bots bounds fan-out.
Early events wait for the sender's receipt and can expire before delivery.

[Rule 118](workbench-invariants.md#slack-and-im) · [Peer requests](../reference/protocol.md#im-approvals-and-peer-requests)

### 5.129 Publish a scheduled conversation on its first receipt

A scheduled Slack conversation becomes visible when the opening post has a
receipt. Publishing on model completion could expose a thread that never
opens. Owners can review approvals before publication. Replies may wait
while delivery is uncertain, and pausing proactive posts permanently
withholds outstanding unsent work.

[Rule 120](workbench-invariants.md#slack-and-im) · [Scheduled messages](../reference/protocol.md#scheduled-messages)

### 5.129b Retry the local IM outcome for one execution segment

After a failed local write, retry only the same execution segment's outcome
and planned posts. A run ID can span several pauses, and rerunning tools
could repeat side effects. Pending results occupy memory and can hold
capacity. Restart loses uncommitted results and restores only durable
pauses.

[Rule 117](workbench-invariants.md#slack-and-im)

### 5.130 Separate delegation from starting a conversation

IM tasks return results through the authorizing parent run. A separate local
conversation accepts instructions only from its direct creator through
session tools. Choosing the latest speaker could send earlier results to the
wrong audience. Local instructions wait behind active turns and approvals
and provide no automatic reply to the creator.

[Rules 121 and 122](workbench-invariants.md#slack-and-im) · [IM tasks](../reference/protocol.md#im-tasks-and-local-session-tools)

### 5.131 Pin one-time checks to the original thread

A one-time check can start only in the original thread and session
generation, within 15 minutes of its due time. Starting a new thread could
change the audience. Rescheduling replaces an unclaimed execution, and
changing the connection revision requires the owner to schedule a new check.

[Rules 117 and 120](workbench-invariants.md#slack-and-im) · [Scheduled messages](../reference/protocol.md#scheduled-messages)

### 5.132 Verify each direction of a Slack file transfer

Slack image requests recheck the complete ordered set and model access on
each resume. DM images require a notice covering the provider revision.
Omitting an image could change the question. Retrying an uncertain file
share as text could duplicate the answer, so later replies wait for
verification or review.

[Rules 114 and 117](workbench-invariants.md#slack-and-im) · [Slack file delivery](../reference/protocol.md#im-connections-and-thread-delivery)

### 5.133b Keep MCP tool selection separate from trust

An explicit selection by original name follows the server across reconnects
and keeps later additions off. Missing selections retain legacy behavior.
Hiding disabled tools from the settings catalog would prevent re-enabling
them. Recheck each call against the connection and saved revision, accepting
an extra lookup to invalidate stale handles. Tool edits keep OAuth intact.

[Rule 89](workbench-invariants.md) · [MCP servers](../reference/protocol.md#mcp-servers--apiv1mcp-servers)

### 5.151 Separate Slack participation from personal tools

Slack MCP uses the member's private OAuth grant in ordinary workbench
sessions. IM uses the bot's credentials. Binding even one bot DM to a
personal grant would tie the whole installation to the member's account
and couple private searches to a shared audience. The cost of separation
is that personal searches and summaries stay in the workbench.

The default search scopes cover all four conversation types because
DM-only scopes can leave the server with an empty catalog. The editor
explains that reach and starts new servers with all tools off.

A passive bot needs a human invitation and a confirmed reply. A scheduled
or automatic post proves delivery alone. An active bot may join a new
discussion. Requiring a mention for each follow-up breaks conversations.
Running a tool-capable agent for every message risks unintended actions.
Classify limited text first, persist a positive decision and check access
again at launch. An authorized mention can supersede pending automatic work.

This costs at least one primary-model request per classified candidate and can
miss useful replies. Bound the backlog and concurrency. Skip failed
decisions and keep direct requests available during a site-wide pause.

[Rules 133 and 135](workbench-invariants.md#slack-and-im) · [Automatic replies](../reference/protocol.md#automatic-channel-replies)

### 5.152 Apply Slack access policy to context and automatic replies

Checking only the latest speaker allows an earlier excluded message or
file name to reach the model through Slack history. Apply the member policy
when assembling context, including for one-time checks. Keep only confirmed
bot replies in the current thread. A filtered transcript cannot reliably
remove quotations from summaries or chat memory. Archive affected sessions
when grants narrow, accepting lost continuity and extra membership lookups.

Order invitations and message bursts by Slack timestamps. Arrival order
can turn an old callback into a new follow-up. Separate private access
notices from public delivery ordering. Limit automatic work by actual
promotion time so waiting heartbeats do not consume future capacity.

Reasoning models can exhaust the output budget before producing a short
decision. Allow one bounded retry after a token limit, with fresh access
checks. This can add cost and latency. Guessing a positive decision on
truncation would start a tool-capable run without confirmed intent.
Carry the automatic reply policy through task recovery to keep diagnostics
and approvals in the workbench.

[Rules 135 and 136](workbench-invariants.md#slack-and-im) · [Automatic channel replies](../reference/protocol.md#automatic-channel-replies)

### 5.153 Share IM definitions and pin each connection to a reviewed version

Use the [configuration visibility rules](#529-configuration-rows-are-private-or-global)
for IM definitions. A definition shares the bot's name, description,
response mode and agent reference. Sharing a whole connection would give
other users access to Slack identities, grants and conversations. Keep the
[installation owner](#5125-one-account-owns-each-slack-installation)
responsible for credentials and access. A new connection starts disabled
with no members or grants. Resolve peer names and relay limits within
that owner's Slack workspace.

Following the latest definition automatically would let a change to active
mode send channel messages to a model without the operator's review. Pin
a copy and check both versions when the owner applies changes. Unpublishing
a definition cannot stop installed copies. Administrators can suspend a
connection directly. The cost is a separate review per installation.

The copy keeps a live reference to the chosen agent. Duplicating agent
configuration would complicate revocation. Losing access disables affected
connections. Replacing the agent requires disabling the connection and
retiring old context, at the cost of thread continuity. Keep Slack memory
within the connection under [§5.177](#5177-share-im-agent-files-within-one-connection).

[Rules 114, 115 and 137](workbench-invariants.md#slack-and-im) · [IM definitions](../reference/protocol.md#im-definitions)

### 5.154 Explain DM privacy before members use the app

Show owner access, retention and separate deletion of DMs and shared
memory during connection setup and in the Slack app profile. A first
reply or footer reaches the member after they have written to the bot.
A separate message also adds a delivery that can block the first answer.
Owners must update existing profiles in Slack and tell members how to
reach them. The workbench cannot verify that a member read the profile.

An image can reach a model provider with its own retention policy.
Require a confirmed image notice before reading eligible DM images.
Explain what a designated reviewer can see on the affected approval card.

[Rule 114](workbench-invariants.md#slack-and-im) · [Slack setup](../howto/workbench-im-slack.md#install-the-slack-app)

### 5.155 Review memory separately from active channel replies

An active bot can decide to keep a meeting note while preparing its
answer. Pausing the turn for that note blocks the thread and gives the
member no indication of the wait. Automatically accepting the note would
let a channel message change future context without the owner's consent.

Stage a versioned change and let the model finish its answer.
After Slack confirms the complete answer, the connection owner can
review it in the workbench. Apply a single decision with the file write
in one transaction. Neither decision resumes the model. Keep other tool
approvals on the existing path.

This costs temporary storage for a preview. A later turn may see the
previous file contents and a competing edit can invalidate the proposal.
Limit review to 24 hours and discard proposals when access changes.

[Rule 138](workbench-invariants.md#slack-and-im) · [IM memory proposals](../reference/protocol.md#im-memory-proposals)

### 5.156 Delegate selected reviews to a private Slack card

Opt in per connection. A DM-only reviewer never inherits access to
channel notes through an upgrade. Channel membership is checked on
delivery and decision. Only an allowed member can see proposed additions
to channel or thread memory. A limited preview keeps previous file
contents private. The cost is an extra workbench visit for destructive,
long or ambiguous changes and operations with private arguments.

A second decision queue could disagree with the workbench. Use the same
claim for both surfaces and change the confirmed DM in place. A delivery
failure leaves workbench review available. Falling back to a channel card
could disclose the request. An independent memory proposal never blocks
an answer, even when Slack cannot deliver the review.

Keep confirmed card destinations in a separate edit queue. Deleting
the transcript first would strand active-looking buttons. The queue
retains minimal Slack identifiers until an edit succeeds or the owner
deletes the connection. It cannot authorize a decision.

[Rules 119, 138 and 139](workbench-invariants.md#slack-and-im) · [Private approvals](../reference/protocol.md#im-approvals-and-peer-requests)

### 5.157 Keep memory review status out of channel replies

Independent proposals remain private. A channel notice could become
stale and disclose a later decision. Give the model the same instruction
after either staging outcome. Keep the outcome in the owner's tool summary.
The owner or designated reviewer checks the review surface.

[§5.180](#5180-use-an-explicit-slack-reply) retires the work block and
sentence filters. Direct requests use a separate
[status](#5178-report-progress-on-direct-slack-requests).

[Rule 138](workbench-invariants.md#slack-and-im) · [IM memory proposals](../reference/protocol.md#im-memory-proposals)

### 5.175 Review paused channel memory additions in the designated DM

A member who mentions the bot can ask it to save the same note as an
automatic reply. Sending only a workbench link for the mention blocks
the thread until the owner opens it. A blind approval would hide the
proposed change from the reviewer.

Use the private review grant and the same preview limits for both
requests. Load the exact paused call when sending the DM and check it
again when claiming the decision. Keep the preview out of delivery
history. The Slack reviewer sees only the addition and its destination.

Keep the ordinary tool pause. A separate proposal would let the model
finish before the requested write. The cost is that even a successful
approval can lead to a version conflict when the tool executes.

[Rules 119, 138 and 139](workbench-invariants.md#slack-and-im) · [Private approvals](../reference/protocol.md#im-approvals-and-peer-requests)

### 5.176 Prefer the Slack chat index for requests to remember facts

Each top-level Slack message starts a separate session. The ordinary
working-note guidance and path examples led models to save requested
facts in the current thread. Guide Slack runs toward the shared index
so new threads receive those facts without fetching a topic file.

Keep session files for temporary work, resets and explicit thread-only
requests. Redirecting a write or importing old notes could share data
with a larger audience than the reviewer approved. The model can still
choose the wrong scope, so show the audience during review.

[Rules 112 and 113](workbench-invariants.md#memory-and-context) · [Rule 115](workbench-invariants.md#slack-and-im) · [Memory scopes](../reference/protocol.md#memories--apiv1memories)

### 5.177 Share IM agent files within one connection

Project facts copied into many channel files can drift. Use one IM agent
root per connection. Keep the same file tools and store. The ordinary
agent ID and the IM definition ID can each identify several installations.
Using either for memory would expose private files across installations.
DMs have a different audience and keep their location-only mounts.

Let the reviewer choose the audience for an addition. An implicit agent
write could publish a private channel note. A replacement or edit routed
to another file could overwrite unrelated content. Preview both targets
before review and bind the selected version to the existing single-use
decision. This costs a second preview and requires an explicit destination
whenever both are offered.

A model may repeat an addition when the approved destination differs
from its request. Report the reviewer's choice as final and retain a
fingerprint of the saved addition until the run ends. A prompt alone
cannot prevent a second approval or an unreviewed local copy.

Archive IM agent files alongside retired chats when grants narrow or a
different agent takes over. This can require reintroducing facts still
appropriate for the remaining channels.

[Rule 148](workbench-invariants.md#slack-and-im) · [Memory destinations](../reference/protocol.md#memories--apiv1memories)

### 5.178 Report progress on direct Slack requests

Silence during a private review can lead a member to repeat a request.
Use the existing card when possible. Otherwise show a status in the
original thread, separately from the private review and final reply.
Keep automatic participation and independent proposals quiet.

Multiple posts would leave stale prompts. Edit a verified message and
retain pending edits through delivery races. A reviewer DM may fail,
so use receipts before displaying the name. Approval grants an attempt
and cannot confirm that a write succeeded.

Use fixed notices for guardrail trips. Relaying model output or rule
diagnostics could disclose the blocked material. The contact is local
to a connection and independent of the reviewer. This costs additional
Slack lookups and edits. A missing receipt can delay a status update.

[Rule 149](workbench-invariants.md#slack-and-im) · [Request status](../reference/protocol.md#im-request-status)

### 5.179 Identify terminal tool results and preserve the checked answer

A host may publish only results produced by a particular tool. Record
the final batch's tool names when a terminating turn actually ends a
successful run. A tool invocation alone leaves the outcome uncertain.
Another tool may continue the turn, a steer may supersede it or a guardrail
may block it. The list costs one slice in the result.

A long terminal report needs the same output checks as any other answer.
Keep its full value after tool guardrails until the batch resolves. Apply
the model text cap to the tool item in history. Raising the run-wide limit
would increase context use for every tool. Reading the original arguments
would bypass replacements. A large terminal value may occupy more memory
during the turn and reach output checks in full.

[Spec §2.3c](../reference/spec.md#23c-stopping-early)

### 5.180 Use an explicit Slack reply

Only a sole terminal `reply_to_chat` can supply the model's Slack answer.
The model provides the message. The server supplies the destination,
checks the final output and owns delivery. Sending inside the tool could
publish before output review or duplicate a send on continuation.

Matching receipt phrases discarded valid work and missed paraphrases.
Plain model text stays in the workbench. A model that misses the tool can
leave a direct request with only a fixed notice. Instructions still matter
because the model writes the message body.

For direct memory changes, reuse the existing approval status and commit
the saved state with the write. An accepted review may still encounter a
version conflict. This adds a transactional status update and can cost
another Slack edit.

[Rules 149 and 150](workbench-invariants.md#slack-and-im) · [Delivery](../reference/protocol.md#im-reply-delivery)

### 5.181 Separate requested work from direct Slack memory changes

Even with a terminal reply tool, the model could repeat the outcome in
its answer or include an internal path. Changing the wording of the
receipt still gave the model the original request and decision.

Have the model select the independent work before review. Check the
excerpts against the member's message and carry them across pauses.
Project that work into the next model request, keeping the original
records for the workbench. A pure memory turn needs no extra generation.
This preserves the output checks and avoids guessing which sentences to
delete from a finished answer.

The requester comes from Slack. Verify direct quotes before presenting
them so the model cannot borrow a byline from an older note. A summary
can combine several sources, so present it as a draft. The model still
has to identify the work and distinguish supplied facts from summaries.
An inaccurate excerpt can cost another model turn.

[Rule 151](workbench-invariants.md#slack-and-im) · [Delivery](../reference/protocol.md#im-reply-delivery)

### 5.182 Bind a member's one-time follow-up to the Slack thread

Expose scheduling, cancellation and their guidance only on direct Slack
turns for connections that opt in. Reuse tool approvals, clock and thread
checks. Anchor a relative time
to the original request so a slow review cannot extend the deadline.
Recheck the member's access when the agent runs and sends the result.

A process timer alone would lose work on restart. Scheduling a prepared Slack
message would miss intervening replies and access changes. Letting the
model choose a destination or schedule from an automatic turn could
publish to a new audience or create a loop.

Keep a request record and bind the cancellation button to the verified
reply. A click is the requester's own withdrawal. A cancellation requested
through the model needs the normal review. This costs an extra receipt
lookup and a Slack edit. Only the owner manages a revised check.

[Rule 152](workbench-invariants.md#slack-and-im) · [Scheduled messages](../reference/protocol.md#scheduled-messages)

### 5.183 Allow an explicit one-time post to the current Slack channel

Keep thread replies as the default in §5.182. Require a quoted publication
request to start a channel post. Verify the task excerpt against the same
message and take the requester and local clock from Slack. Let the reviewer
check the delivery mode, time and quoted intent before approval. Keep
confirmation and cancellation in the source thread.

Inferring publication from a channel mention would expand the audience
of ordinary checks. Forwarding the thread transcript into a new post could
also expose unrelated context. Reuse the scheduler's fresh root session
and retain the source binding for access checks. Reserve recurring rules
and arbitrary destination selection for the workbench.

This costs a stored delivery choice and requester time zone. A member may
need to restate a task that relies on earlier messages. The model still
interprets intent, so the quote gives the reviewer evidence to check.

[Rule 153](workbench-invariants.md#slack-and-im) · [Scheduled messages](../reference/protocol.md#scheduled-messages)

### 5.184 Wake one-time Slack requests at their deadline

Use a timer per pending deadline and revision. Keep the durable fire
claim, startup recovery and per-minute reconciliation. Anchor a delay
to the original Slack timestamp. The scheduled instant is when work
becomes eligible. Access checks and delivery still take time.

A minute scan adds noticeable delay to short reminders. Polling every
second adds idle database traffic. A timer costs process memory for each
pending request and must be replaced on edits and stopped on cancellation.
Duplicate callbacks still compete for one durable execution.

Keep the reviewed message separate from a dynamic task. Reuse the
terminal reply with a local deterministic call for a fixed reminder.
It needs no generation or Slack history fetch. Generating it again would
add delay and could change the approved text. Sending directly to Slack
would bypass guardrails and delivery tracking. The reviewer checks the
mode and must recreate the request to switch modes.

[Rule 154](workbench-invariants.md#slack-and-im) · [Scheduled messages](../reference/protocol.md#scheduled-messages)

### 5.185 Match Slack review authority to the action and audience

Opt in per connection. Allow a bounded number of one-time checks in
the requester's thread. Require the requester to confirm publication
to their current channel. Let an authorized channel reviewer accept
channel additions. Reserve wider publication and sensitive decisions
for the owner. An agent can require stricter review.

Sending every reminder to an administrator delays short requests.
A model verdict adds latency and cannot establish membership or
consent. Use the validated tool, audience and current Slack identities.
The trade-off is an explicit policy to maintain and a public confirmation
card whose buttons are visible even to members who cannot decide.

Persist the due time with the call. Wake at the earliest deadline and
verify again when claiming the pause. Checking only inside the tool
could show approval for a reminder already past due. Require a standalone
creation call so a second approval cannot leave its deadline behind.
A channel task must fit in the requester's review. Changing the reviewer
to accommodate a longer message would change who can authorize it.

[Rule 155](workbench-invariants.md#slack-and-im) · [IM approvals](../reference/protocol.md#im-approvals-and-peer-requests)

### 5.186 Give tool guardrails the original call count

Expose the number of function calls from the model response at both tool
stages. A guardrail can require an action to be the only call before
approval and again at execution. The count stays fixed when resuming.

A prompt alone cannot enforce this constraint. Counting the remaining
calls after an approval could turn a mixed batch into an apparent single
call. Carry one integer per tool call without exposing sibling arguments.

[Guardrail stages](../reference/spec.md#26-guardrails)

### 5.196 Show Slack replies and receipts on the originating turn

Read the checked answer from the owner's attached session history when
settlement created a reply. Keep the original tool entries available in
the steps. A failed run can still have a server confirmation for a
committed reminder. Track the current schedule by its request link.

Tool arguments can precede a replacement or a safety check. A successful
tool call can report a rejected schedule. Copying another assistant
message into the transcript would change future model input. The history
response carries the reply body and reads linked schedules in one extra
query. Delivery updates reuse the existing invalidation events.

[Rule 159](workbench-invariants.md#slack-and-im) · [IM reply delivery](../reference/protocol.md#im-reply-delivery)

### 5.205 Read Slack receipts for visible runs

Chat requests the runs on its visible branch, the active run and any
runs shown in the trace inspector. The schedule view requests the selected
run. Opening Sources and deliveries loads the complete session history.

Loading the whole thread on every receipt update repeats work for older
turns. A fixed window can miss the current branch or a resumed approval.
Keep the latest status and outstanding delivery warnings independent of
the selected IDs. Large views require several bounded requests.

[Rule 159](workbench-invariants.md#slack-and-im) · [IM reply delivery](../reference/protocol.md#im-reply-delivery)

## Retired decisions

### 5.23 Unused SDK interfaces

Retired. Keep only features with callers or a documented external contract.
`internal/agentstest` stays internal. See [testing an agent](../howto/testing.md)
and [public conformance suites](#587-the-session-conformance-suites-are-public).

### 5.35 Port preview gateway

Retired. See [§5.70](#570-e2b-ports-expose-direct-addresses) for public E2B addresses.

### 5.47 Unused sandbox options

Retired. See [§5.112](#5112-sandboxes-expose-one-command-interface) for the sandbox execution interface.

### 5.49 Anthropic output items

Retired with the [Messages adapter](../howto/models.md#migrating-from-anthropic-messages).

### 5.51 Off-chain history

Retired. See [§5.52](#552-overflow-recovery-depends-on-who-compacts-history) for overflow recovery.

### 5.76 Anthropic thinking budgets

Retired with the [Messages adapter](../howto/models.md#migrating-from-anthropic-messages).

### 5.77 Anthropic reasoning block validation

Retired with the [Messages adapter](../howto/models.md#migrating-from-anthropic-messages).

### 5.84 Anthropic thinking prefixes

Retired with the [Messages adapter](../howto/models.md#migrating-from-anthropic-messages).

### 5.88 Deferred tool lists

Retired. See [spec §2.7i](../reference/spec.md#27i-progressive-tool-disclosure).

### 5.134b Bind private Slack reads to a single DM

Retired. [§5.151](#5151-separate-slack-participation-from-personal-tools)
keeps personal Slack access in workbench sessions.
