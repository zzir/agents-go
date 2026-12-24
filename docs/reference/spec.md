# Design Spec

This is the behavioral specification for this SDK: **what is always true**.
Behavior questions are answered here, not by
[openai-agents-python](https://github.com/openai/openai-agents-python).

**The rule:** when this document does not cover a case, decide, implement it,
and add the invariant here **in the same change**.

Every invariant below is implemented and stable unless flagged:

- 🚧 specified but not implemented yet
- ❓ open — see [§6](#6-open-questions)

Two companions carry what this document deliberately leaves out. *Why* an
invariant is what it is lives in [design decisions](../explanation/decisions.md)
(§5); what the project does **not** do lives in [scope](../explanation/scope.md)
(§1.2, §3). Section numbers are permanent addresses across all three — a number
is never reused or renumbered.

---

## 1. Scope

Non-goals (§1.2) moved to [scope](../explanation/scope.md#12-non-goals).

### 1.1 What this is

A Go SDK for building agents with the **OpenAI Responses API** and
**Chat Completions**. The runner uses Responses types throughout ([decisions
§5.10](../explanation/decisions.md#510-non-responses-backends-adapt-at-the-model-boundary)).
It began as a port of openai-agents-python and shares its core concepts —
agents, handoffs, guardrails, sessions — but evolves independently. See
[migration_from_python.md](../explanation/migration_from_python.md) if you are
arriving from the Python SDK, and
[upstream_watch.md](../explanation/upstream_watch.md) for what we have reviewed
from upstream.

## 2. Core invariants

**How to read this section.** A bulleted claim in **bold** is normative — it is
the invariant, and code must satisfy it. The sentence after it bounds it; it is
not a second rule, and it is never a reason — reasons live in
[decisions](../explanation/decisions.md). Section numbers are permanent
addresses (code comments cite `spec §2.7f`), so a subsection is never
renumbered — which is why the letters run out of alphabetical order in places.

| § | Subsection | What it settles |
|---|---|---|
| [§2.0](#20-entry-points) | Entry points | `Run` / `RunSync` / `Resume*`; a run executes on the consumer's goroutine |
| [§2.0b](#20b-option-grouping) | Option grouping | `RunOptions` fields group by what they configure |
| [§2.1](#21-the-run-loop) | The run loop | One turn = one model call plus every side effect it triggers |
| [§2.1b](#21b-items) | Items | `RunItem` is one struct with a `Kind`, not an interface |
| [§2.2](#22-ordering-within-a-turn) | Ordering within a turn | **The ordering contract for a turn** — the most load-bearing invariant here |
| [§2.3](#23-deciding-the-final-output) | Deciding the final output | Which of message / refusal / schema parse becomes the final output |
| [§2.3a](#23a-the-save-point) | The save point | The turn boundary, and the fixed order of its four steps |
| [§2.3b](#23b-turn-snapshots) | Turn snapshots | A turn reads what it resolved before the model call, never the live `Agent` |
| [§2.3c](#23c-stopping-early) | Stopping early | The three places a turn can be ended, and what each guarantees |
| [§2.4](#24-handoffs) | Handoffs | A handoff is a function call the runner intercepts |
| [§2.5](#25-session-persistence-boundaries) | Session persistence boundaries | When the session is written, and what goes in |
| [§2.5b](#25b-session-entries) | Session entries | A session stores entries, not bare Responses items |
| [§2.5c](#25c-session-layering) | Session layering | Storage / Session / Projector — three layers, split by what varies |
| [§2.5d](#25d-sessions-are-trees) | Sessions are trees | `ParentID` makes a session a tree; reads are walks |
| [§2.5e](#25e-session-lifecycles) | Session lifecycles | `session.Repo` owns which sessions exist, apart from their contents |
| [§2.5e2](#25e2-the-entry-lifecycle-contract) | The entry lifecycle contract | What may happen to an entry after it is written — the append-only contract |
| [§2.5f](#25f-compaction) | Compaction | Compaction is run-level; a checkpoint is appended, never a rewrite |
| [§2.5g](#25g-context-overflow) | Context overflow | Overflow reacts where compaction predicted wrong |
| [§2.5h](#25h-crash-recovery) | Crash recovery | `session.Recover` repairs what a killed process left inconsistent |
| [§2.5i](#25i-the-model-manages-its-own-context) | The model manages its own context | The budget notice rides on the input, never the instructions |
| [§2.6](#26-guardrails) | Guardrails | One `Guardrail` type, four stages; placement decides scope |
| [§2.7](#27-tools) | Tools | Return values, execution, and the approval partition |
| [§2.7b](#27b-tool-results) | Tool results | `ToolResult` separates what the model sees from what the host sees |
| [§2.7c](#27c-tool-capabilities-are-fields) | Tool capabilities are fields | A tool's capabilities are fields on `*Tool`, not interfaces |
| [§2.7d](#27d-tool-loop-safety-valves) | Tool-loop safety valves | A loop that stops making progress: a notice, then a closing turn, or `Abort` |
| [§2.7e](#27e-truncated-responses) | Truncated responses | A provider-truncated response, and what the run does with it |
| [§2.7f](#27f-usage-attribution) | Usage attribution | Exactly one entry per response carries that response's `Usage` |
| [§2.7h](#27h-schema-validation) | Schema validation | Where arguments, handoff input and structured output are validated |
| [§2.7i](#27i-progressive-tool-disclosure) | Progressive tool disclosure | Retired |
| [§2.7g](#27g-tool-progress) | Tool progress | `ToolContext.Emit` streams a partial result to the consumer |
| [§2.7j](#27j-sandbox-command-policy) | Sandbox command policy | Retired |
| [§2.7k](#27k-persistent-shells) | Persistent shells | When `exec_command` may reuse a named shell |
| [§2.7l](#27l-sandbox-tool-argument-decoding) | Sandbox tool argument decoding | `exec_command` decodes its own arguments, leniently |
| [§2.7m](#27m-a-sandbox-reports-its-own-timeout-never-the-callers-ending) | A sandbox reports its own timeout, never the caller's ending | `TimedOut` means the sandbox killed it — never the caller's deadline |
| [§2.7n](#27n-a-sandboxs-environment-is-part-of-its-container-identity) | A sandbox's environment is part of its container identity | `Options.Env` reaches every command; a container is adopted only on a matching fingerprint |
| [§2.7o](#27o-a-docker-sandbox-runs-as-the-images-user-and-joins-no-network) | A docker sandbox runs as the image's user and joins no network | Empty `User` = the image's own user; empty `Network` = none |
| [§2.7p](#27p-stop-keeps-the-filesystem-and-promises-nothing-else) | Stop keeps the filesystem and promises nothing else | `Lifecycle.Stop` guarantees the tree, never the processes |
| [§2.7q](#27q-a-sandbox-makes-its-working-directory) | A sandbox makes its working directory | A stock image need not ship one |
| [§2.7s](#27s-apply_patch-locates-hunks-by-whole-lines) | apply_patch locates hunks by whole lines | Context can never bind inside a longer line |
| [§2.7t](#27t-sandbox-file-tools-share-execs-path-view) | Sandbox file tools share exec's path view | Relative under the working directory, absolute as-is; bind-mount confines to `HostDir` |
| [§2.7u](#27u-an-e2b-compatible-service-is-addressed-by-its-responses) | An E2B-compatible service is addressed by its responses | A returned domain wins; the lease extends through `connect` alone |
| [§2.7v](#27v-exec-output-past-the-cap) | Exec output past the cap | The tail is the real tail, the total the real total; a truncated stream is saved under `SpillDir` |
| [§2.7w](#27w-background-commands) | Background commands | `background: true` hands the approved command to the host; the run redirects inside the sandbox |
| [§2.8](#28-nested-agent-as-tool-attribution) | Nested agent-as-tool attribution | How usage, spans and errors attribute across a nested agent-as-tool |
| [§2.9](#29-budgets-) | Budgets ❓ | `MaxTurns` is the one budget dimension; token and deadline budgets are open (§6.3) |
| [§2.10](#210-errors-and-recovery) | Errors and recovery | Stable `ErrorCode`s, and which errors a run can recover from |
| [§2.11](#211-event-fan-out) | Event fan-out | `Fanout[T]`: one producer, many consumers, a drop is a `*GapError` |
| [§2.11b](#211b-run-control) | Run control | `RunControl` — steer, inject, approve, cancel, from another goroutine |
| [§2.11e](#211e-span-coverage) | Span coverage | Which spans are guaranteed, and their parent-child shape |
| [§2.11d](#211d-diagnostics) | Diagnostics | A `Diagnostic` records trouble a run survived |
| [§2.11c](#211c-logging) | Logging | Off by default; what the SDK logs when it is not |
| [§2.12](#212-middleware) | Middleware | `RunMiddleware` wraps a whole run, outermost first; Plan denies, never hides |
| [§2.13](#213-background-tasks) | Background tasks | A task is a sub-agent that outlives the turn that started it |
| [§2.14](#214-the-sdk-reads-no-environment-variable) | The SDK reads no environment variable | `agents` calls no `os.Getenv`; two touchpoints sit outside the rule |
| [§2.15](#215-the-model-adapter-contract) | The model adapter contract | What every `agents.Model` produces: items, stream vocabulary, usage, continuity |
| [§2.16](#216-mcp-client-shared-connections-and-retry) | MCP client: shared connections and retry | A shared connection outlives its callers; a retry waits on the transport, never on an answer |

### 2.0 Entry points

`Run` returns `(RunStream, *RunControl)`; `RunSync` returns `(*RunResult, error)`.
`ResumeRun` / `ResumeRunSync` are the same pair for a paused run.

- **A run executes on the consumer's goroutine.** Ranging the stream advances
  the loop; abandoning it stops the run where it stands. No other goroutine
  calls `yield`.
- **Abandoning the stream cancels the run's own context root**, so the model
  call, the tool batch and racing guardrails are told to stop. A tool that
  ignores its context runs on; its result is discarded.
- **A `RunStream` is single-use.** Ranging it a second time yields a
  `*UserError`: the run body lives inside the iterator, and a second range would
  re-execute it.
- **The result is the stream's terminal event** (`RunCompletedEvent`), emitted
  exactly once on a run that ends without error. A failing run ends with a
  non-nil error and emits no completion.
- **The only behavioral difference between the two entry points is the model
  call**: `Run` streams it, `RunSync` makes one blocking call. There is one loop.
- **A trace always closes**, including when the consumer abandons the stream:
  the deferred trace finish runs when `yield` returns false, and every span it
  opened is finished and exported.
- **The trace closes before the stream's last yield**, for `Run` and
  `ResumeRun` alike: a consumer handling the `RunCompletedEvent` or the
  terminal error sees a finished trace — see decisions §5.104.

### 2.0b Option grouping

`RunOptions` groups its fields by what they configure — `Model`, `Conversation`,
`Exec`, `Compaction`, `Observe`, `Log`. The zero value stays usable.

- **`Conversation` collects options that constrain each other**: a local
  `Session`, `UsePreviousResponseID` and `ConversationID` are alternatives, not
  layers, and a run that combines a local session with server-managed state is
  rejected.

### 2.1 The run loop

A run consists of **turns**. One turn = **one model call** plus every side effect
it triggers (tool execution, handoff).

```
for turn := 1; ; turn++ {
    check caller stop (not before this call's first turn)
    check turn budget
    check ctx cancellation
    resolve model / instructions / prompt / tools / handoffs / output schema
    build model input
    (first turn) run input guardrails
    call the model
    classify the response into message / tool call / handoff call / reasoning /
    unknown (kept verbatim, see §2.1b)
    execute side effects (§2.2)
    persist (§2.5)
    decide: continue / final output / interrupt
}
```

**Termination conditions**, highest precedence first:

1. `ctx` cancelled → the run ends there, and `ctx.Err()` reaches the caller
   wrapped in a `*RunError` carrying the turns that did complete
   ([§2.10](#210-errors-and-recovery)).
2. Budget exhausted → `*MaxTurnsError`.
3. HITL interruption → return a `RunResult` carrying `Interruptions` and `State`.
4. The model produced a final output → see [§2.3](#23-deciding-the-final-output).

**A `RunState` round-trips whole.** Everything a resume consumes is in the wire
format — the pending injected input, the server-conversation cursor, the context-reset request and fresh-context guard
([§2.5i](#25i-the-model-manages-its-own-context))
and the host extra map (`Extra`) — pinned by a full-field round-trip test at
the current `RunStateSchemaVersion`. The serialized surface IS the contract;
the in-process resume passing the live pointer is never the only path that
works.

- **A resumed turn re-processes a response the restored cursor already
  accounts for and does not advance it**, so a resumed run keeps sending deltas.
- **The state carries the run's full past** — every raw response and generated
  item — so a resumed run's `RunResult` reports the same `RawResponses` as one
  that never paused. Its size grows with the run.
- **A resumed run is observed exactly like the run it continues**: `resumed`
  marks the log and the trace name, nothing else. Any other difference between
  the two is a bug.
- **`RunState.Extra` is host-owned and opaque**: marshalled verbatim, never read
  by the SDK. It covers pause→resume only; a fact that must survive a crash
  mid-run needs the host's own durable write (`PlanPhase.OnUnlock`,
  [§2.12](#212-middleware)).
- **The run keeps one item log.** `RunResult.NewItems` and `RunState.SessionItems`
  are that log in full, append-only.
- **`RunState.GeneratedItems` is the suffix of `SessionItems` the model still
  sees** — a projection, never a second record; a resume takes it by length. A
  handoff input filter ([§2.4](#24-handoffs)) or a recompaction
  ([§2.5f](#25f-compaction), [§2.5g](#25g-context-overflow)) folds the log so
  far into the run input and restarts the view at the log's end.
- **A `RunState` decodes across a version window, not on strict equality.**
  `RunStateFromJSON` accepts the same schema major from
  `runStateOldestDecodableMinor` up to `RunStateSchemaVersion`; anything newer,
  another major, or below the floor is a `*UserError` naming which way it
  missed. A minor may only ADD fields — a bump that replaces or reinterprets
  one raises the floor to itself.
- **A consumer triaging stored states applies the same window through
  `RunStateVersionSupported`**, never string equality against
  `RunStateSchemaVersion`.
- **The registry must resolve every agent reference.** `RunStateFromJSON`
  requires the current agent and every agent on an item or interruption,
  including nested pauses. Unresolved references yield a `*UserError`.
- **`RunState.MarshalJSONWithAgentKeys` accepts stable registry keys.**
  A non-nil map must cover all referenced agents. Nil agents in the map,
  empty keys, duplicate keys and missing mappings yield a `*UserError`.
- **Custom keys affect only agent references in the saved state.** Use the
  same keys in the restore registry. Display names and live agents remain
  unchanged ([§5.148](../explanation/decisions.md#5148-stable-agent-keys-for-approval-recovery)).

— see [decisions
§5.18](../explanation/decisions.md#518-a-runstate-decodes-across-a-version-window-and-the-window-is-earned)

### 2.1b Items

**`RunItem` is one struct with a `Kind`, not an interface.** The kinds are a
closed set the runner produces — message, tool call, tool output, handoff
call/output, reasoning, injected input, unknown. A stored `RunState` holds
`{type, agent, input, source, display}`, and the struct IS that shape, live and
stored.

- **Consumers switch on `Kind` and treat an unrecognized kind as opaque** —
  render it via `Display()`, never fail — so the set can grow.
- **`Source` says who produced an item.** The zero value is the model; the rest
  name what the runner synthesized (a tool output, a handoff acknowledgement, an
  error handler's fallback) or what the caller injected. Provenance is a field,
  not a sentinel response id.
- **`Display()` is a hint.** A consumer that ignores it must still render
  correctly from the item's own fields, so `ItemDisplay` can gain fields freely.
- **Both survive `RunState` serialization.** A rebuilt item carries `RawInput`
  and its stored display; `Raw` and `Output` are nil — a tool's Go-native
  return value does not round-trip, only its rendered input form does.
- **The runner preserves an unknown output item** as an `ItemUnknown` with
  the original bytes. Responses can replay it verbatim. Chat Completions
  rejects unsupported item types ([§2.15](#215-the-model-adapter-contract)).
- **Input normalization drops a dangling tool call and a reasoning item with
  nothing following it**, which the API rejects on a resume or replay. A call
  carrying no `call_id` is KEPT — the server decides rather than the SDK
  over-pruning.
- **`logprobs` never goes back to the model.** `OutputToInput` and stored-input
  normalization strip the key from an assistant message's content parts; the
  id, status, text and annotations stay. — see decisions §5.73
- **`ReasoningItemIDOmit` omits the `id` key** on typed reasoning input sent
  to the model. The original item and its summary and encrypted content stay
  intact. The default preserves the ID (decisions §5.134).
- **`UnmarshalInputItem` preserves a typed item the union does not know**, so a
  session written by a newer build stays readable. An item with no `type` is
  still rejected.

### 2.2 Ordering within a turn

**This is the most important invariant in this document.** The steps may not be
reordered.

| # | Step | Constraint |
|---|---|---|
| 1 | *(retired 2026-11-10: the turn's input is no longer published on the `RunContext` — decisions §5.111)* | — |
| 2 | On resume: drop already-completed sibling calls | Prevents duplicated side effects and a second `function_call_output` for the same call id |
| 3 | Partition calls by approval: `toRun` / `interruptions` / `rejected` | — |
| 4 | **If any call needs approval, pause the whole turn — no tool runs** | Pausing only the gated calls would leave `RunState` holding partial results |
| 5 | Run `toRun` concurrently, then merge with `rejected` in **original call order** | Result order is deterministic and independent of completion order |
| 6 | A nested agent-as-tool interruption pauses the parent run too | Completed siblings **keep** their outputs; the interrupted call's output is **withheld** |
| 7 | Unknown tool → feed back `Tool 'X' not found.` as an error output, merged in call order with step 5 | Only under `ToolNotFoundReturnToModel`; otherwise it is a `*ModelBehaviorError` |
| 8 | **Handoffs win**: switch to the target agent, end the turn | Tools in the same response have **already executed**; the final-output check is skipped |
| 9 | Decide the final output ([§2.3](#23-deciding-the-final-output)) | — |

**Concurrency guarantees:**

- Tool concurrency is capped by `MaxToolConcurrency` (0 = unlimited).
- A panicking tool is recovered and routed through that tool's error path.
- When several tools fail, the error surfaced to the run is the one with the
  **lowest call index among non-cancellation errors** — never whichever
  goroutine finished first, and never a sibling's `context.Canceled` echo of
  the failure that cancelled it. Cancellation surfaces only when it is all
  there is (the consumer abandoned the run mid-batch).

### 2.3 Deciding the final output

Once the turn has no remaining tool work:

```
no message, but there was tool activity (e.g. all calls rejected)
    → continue to the next turn (results must reach the model)

message contains a refusal
    → ModelRefusal recovery handler, or *ModelRefusalError if none
      (a refusal wins over any text or structured content in the same message)

the agent has an OutputType:
    text present → parse against the schema
                   parse failure → InvalidFinalOutput recovery handler,
                                   or *ModelBehaviorError if none
    no text      → recovery handler, or **continue to the next turn**
                   (never a hard failure)

otherwise (plain text)
    → the message text is the final output (possibly the empty string)
```

- **Plain text is the absence of an output schema.** `Agent.OutputType` and
  `ModelRequest.OutputSchema` are nil for it; no `OutputSchema` value stands
  for plain text.

### 2.3a The save point

The **save point** is the turn boundary: the turn's assistant message and every
tool result are persisted, and the next model call has not happened yet. It is
one place in the code, and its step order is the contract:

1. flush the turn to the session
2. ask `ShouldStopAfterTurn`
3. compact ([§2.5f](#25f-compaction)), rebuilding the context from the log
4. drain the steer and next-turn queues ([§2.11b](#211b-run-control)) and
   screen them ([§2.6](#26-guardrails)), unless the caller asked to stop

- **Persist first**: a run that stops at step 2, or whose context is rewritten
  at step 3, has its history already written.
- **Stop is asked before compacting**, against the turn that actually happened.
- **Drain after compacting, never before**, so injected input is never folded
  into the pass that ran before it arrived.
- **A handoff reaches only steps 1 and 2.** The next turn belongs to a
  different agent, resolved fresh, its context rewritten by the handoff input
  filter.

### 2.3b Turn snapshots

A turn is resolved — model, settings, instructions, tools, handoffs, output
schema — before the model is called, and reads that resolution from then on,
never the agent.

- **Every turn resolves afresh**, so dynamic instructions change per turn.
- **A run never mutates the `Agent`**, which a concurrent run may be reading.
- **No hook replaces a turn's resolution or its input.** To edit what a call
  sends, use `ModelOptions.InputFilter`, which runs per turn on the input the
  loop built — see decisions §5.111.

### 2.3c Stopping early

A turn that would otherwise continue can be ended from three places, and only
three:

| Level | Mechanism | Final output |
|---|---|---|
| tool | `ToolResult.Terminate` | the last tool's output |
| run | `ExecOptions.ShouldStopAfterTurn` | the turn's last message, else its last tool output |
| caller | `RunControl.StopAfterTurn` ([§2.11b](#211b-run-control)) | none — `StoppedEarly`, `FinalOutput` nil |

- **`Terminate` requires unanimity** across the batch ([§2.7b](#27b-tool-results)).
- **`ShouldStopAfterTurn` is consulted at the save point**
  ([§2.3a](#23a-the-save-point)), at both branches that would take another
  turn, a handoff included: a run stopped there has its full history saved, and
  stopping at a handoff means control never leaves the agent.
- **It is not consulted on a turn that already ends the run.**
- **It is a predicate, not a producer.** The final output is derived from the
  turn; a caller wanting something else computes it from `RunResult.NewItems`.
- **The `*TurnResult` a hook is handed is its own to read.** Writes to its
  fields reach neither the run nor the next hook.
- **`Terminate` and `ShouldStopAfterTurn` survive `ResumeRun`**: an approved
  run carries the same stop policy; a caller's stop lives on its `RunControl`,
  which `ResumeRunWith` keeps ([§2.11b](#211b-run-control)).
- There is no agent-level early-stop configuration; the policy belongs to the
  run.

### 2.4 Handoffs

- **A handoff is expressed as a function call**; to the model it is just a tool.
- **On the stream it surfaces twice**, as an `ItemToolCall` and then as an
  `ItemHandoffCall` — the model's view and the runner's. The tool-call wrapper
  carries `RunItem.IsHandoff = true` and gets no output item, so a consumer can
  drop or badge it without a list of every handoff tool name.
- **The target resolves from `OnInvoke` when set, else from `Target`** (the
  static declaration `HandoffTo` fills); neither set fails the run with a
  `*UserError`. `Target` keeps the graph statically enumerable for a consumer
  rebuilding an agent registry (`RunStateFromJSON`, an approval UI); a dynamic
  handoff declares itself non-enumerable by leaving `Target` nil.
- **Multiple handoffs in one response → the first wins**, the rest are ignored.
- **Handoff alongside regular tools → all tools execute first**, then the agent
  switches (step 8 of [§2.2](#22-ordering-within-a-turn)).
- **`MaxTurns` keeps accumulating across a handoff**; it is not reset.
- **`InputFilter` may rewrite the history handed to the target agent. The
  session always retains the unfiltered conversation.**
- **`NestHandoffHistory` omits reasoning before rendering the transcript.**
  This includes reasoning in previously nested summaries. The stored
  conversation remains intact.
- **A handoff `InputFilter` (`NestHandoffHistory` included) under
  `UsePreviousResponseID` / `ConversationID` fails the run with a `*UserError`.**
- **The acknowledgement the target reads for the transfer call is the marker
  `{"assistant": <target name>}` followed by a plain-language identity line**
  ([§5.40](../explanation/decisions.md#540-a-handoff-acknowledgement-tells-the-target-it-owns-the-turn)).
- **The target agent's `OnStart` fires at the beginning of the next turn.**
- **A handoff happens inside the same run**, sharing its session and usage;
  agent-as-tool ([§2.8](#28-nested-agent-as-tool-attribution)) starts a nested
  run.

### 2.5 Session persistence boundaries

| When | What is written |
|---|---|
| Just before the first model call | The new user input — deferred so a failure ahead of that leaves no orphan message |
| End of each turn | The items produced by that turn |
| Final turn | **After `OnEnd` and the output guardrails pass** — a final message they refuse is never persisted |

- **Whether a tripped first-turn input guardrail leaves the user message behind
  is decided by `Blocking` alone**, in both entry points: a blocking one trips
  before the save; a racing one (the default) with the input already persisted.
- **A tripped injection leaves none of its input behind**: injected input is
  screened before it is recorded ([§2.11b](#211b-run-control)).
- **A turn `ToolResult.Terminate` ended, then refused by `OnEnd` or an output
  guardrail, is saved with its tool outputs withheld**: each is replaced by a
  fixed notice, and `RunError.Result` keeps the real items
  ([§5.79](../explanation/decisions.md#579-a-refused-final-turn-keeps-the-record-that-its-tools-ran)).
- **A turn `ShouldStopAfterTurn` ended was written at its save point**, before
  `OnEnd` and the output guardrails: a refusal there leaves its real items in
  the session.
- **A save that leaves nothing behind is announced as `ItemsPersistedEvent`.**
  The implication is one-way: the event guarantees every item the stream showed
  before it is in the store; its absence promises nothing (a run without a
  session, history restored on resume, a save that withheld an interruption's
  pending calls). Consumers mirror persisted state from this event, never from
  raw response events.
- **`safePersistBoundary`: the stored conversation never contains a function
  call without its output.** A run paused for approval withholds the pending
  `function_call` items and writes them with their outputs after resume.
- **Two things break that guarantee**: an abnormal process exit, which
  [§2.5h](#25h-crash-recovery) repairs, and an `openai.ConversationsSession`
  write failing between its 20-item batches, each committed on its own.
- **Entries are append-only** ([§2.5b](#25b-session-entries)).

### 2.5b Session entries

A session stores **entries**, not bare Responses items: the item plus what the
run knew about it (provenance, display, the model call it belongs to), or
something that is not a Responses item at all (an annotation, a compaction
checkpoint, terminal output).

- **The kind vocabulary is open.** A build that meets a kind it does not know
  ignores the entry rather than failing.
- **Projection decides what the model reads.** Items and compaction checkpoints
  project by default; annotations and terminal output do not.
  `RunOptions.Conversation.Projectors` overrides this per kind, a checkpoint's
  rendering excepted: that is structural ([§2.5f](#25f-compaction)).
- **A compaction summary projects as a *system* message**, never a user one.
- **A checkpoint copies nothing**; what it holds and how it projects is
  [§2.5f](#25f-compaction).
- **Entries are append-only.** Nothing is rewritten in place. A display settled
  after its turn ended is an **update entry** naming its target, folded in at
  read time: updates apply in stored order, and the last write wins per field.
- **An update may be stored before its target.** Association is by id, so the
  "task finished before the parent turn was persisted" race cannot occur.
- **A tool call is also addressable by its call id** (`TargetCallID`), for an
  amender that knows the call but not the entry id storage has not yet assigned.
- **An update whose target is missing is ignored, not an error.** The target
  may have been folded away by compaction.
- **Folding is a projection: it never writes through to storage.** Readers get
  shallow copies whose `Display` (and its `Extra` map) is shared with the stored
  entry, so the fold copies what it merges — a read never changes the next read.
- **A server-managed conversation (`openai.ConversationsSession`) holds only
  items**; other kinds are dropped on write rather than failing the run.

### 2.5c Session layering

A session is three layers, split along what varies:

- **`session.Storage`** reads and writes entries and understands nothing about
  what they mean.
- **`Session`** is a concrete type, not an interface, that turns entries into
  the model's view. Storage varies; "how history becomes model input" does not.
- **`session.Repo`** owns lifecycles — create, open, list, delete.

Rules across the layers:

- **Reads page on sequence numbers, not offsets.** An offset shifts under a
  concurrent append. A negative `Cursor.Limit` takes the most recent N.
- **Derived state is a fold, never a stored field.** The calls recovery finds
  unfinished ([§2.5h](#25h-crash-recovery)) are recomputed from the ACTIVE
  BRANCH, so a dangling call on an abandoned attempt is not pending.
- **`ContextEntries` is the active branch minus what compaction folded**
  ([§2.5f](#25f-compaction)); `ProjectEntries` applies the same exclusions
  again wherever it is called, so a view built without the filter still cannot
  replay folded history.
- **A branch view is computed from the whole log, and the cursor only trims the
  answer.** The walk follows `ParentID` links back from the leaf, so
  `ContextEntries` reads every entry and pages afterwards; a `Cursor` passed in
  saves nothing on the way in. The cost grows with the conversation and
  compaction does not reduce it — an accepted ceiling.
- **A capability a store may or may not have is an optional interface**, not a
  required method: `CompactionAware`.
- **A wrapper that claims a capability delivers its contract or refuses**
  before touching anything, never a weaker stand-in.

### 2.5d Sessions are trees

An entry names its parent, so a session is a walk rather than a pile.

- **Branching abandons without deleting.** Moving the active branch leaves the
  old attempt recorded and off the path.
- **Switching branches is an append** (`EntryKindLeaf`), not a mutable pointer;
  the current leaf is derived by folding the log.
- **The model sees the active branch**, not append order.
- **Parent links are assigned by storage**, the only layer that knows the ids
  it is about to mint; `PrepareAppend` is shared so every backend links
  identically.
- **A linkless run of entries is one straight line, and the branch continues
  through it.** Entries with no parent ids and no leaf moves (a pre-branching
  session, a server-held store) cannot be off-branch; the walk to the leaf is
  extended over the linkless prefix ahead of its root. Every branch-scoped view
  (`ContextEntries`, a host's own) shares this rule through `ActiveBranchOf`.
- **A walk does NOT stop at a compaction checkpoint.** The walk answers "which
  entries are on this branch"; what the model sees is projection's question. A
  missing parent ends the walk, and a repeated id does too, so a corrupt
  session reads short instead of hanging.
- **The SDK moves within one session and copies none.** `Branch` is the one
  tree operation; `session.Fork` and the whole-history replace it wrote
  through were retired 2026-11-10. A host that copies a branch out reads it
  with `ActiveBranchOf` and appends it, ids kept — see decisions §5.115.

### 2.5e Session lifecycles

A `session.Repo` owns which sessions exist, separately from their contents.

- **Existence is recorded, not inferred.** A session created with no entries is
  still listable.
- **`Hidden` belongs to the session**, not to each caller's filter. A session
  serving another one (a background task's history) is excluded from listings
  by default and is created naming the session it serves
  (`CreateOptions.ParentID`); a repo may ignore the name or refuse an unknown
  one with `ErrNotFound`, and never creates the parent.
- **A backend may constrain the shape of the ids it accepts** (the server's
  PostgreSQL backend types every id column `uuid`); the conformance suite routes
  its literal names through `RepoUnderTest.IDs` for such a backend.
- **Opening an unknown session is an error**, never an empty session.
- **Deleting removes the entries with it**, atomically where the backend can.
- **A name that two ids share belongs to whichever id claimed it.** A backend
  mapping ids onto a narrower namespace (a filesystem) records the original id
  and refuses to open or delete through the other one. **A check that cannot
  be made refuses.**
- **A failed create leaves nothing behind.** A backend that claims a name
  before it can finish writing gives the claim back if the rest fails.

### 2.5e2 The entry lifecycle contract

What happens to an entry over its life — minted, addressed, walked, removed.
**None of it is a backend's decision**: each item names who implements it, and
where that is *shared*, a backend answering the question itself is a bug even
when its answer is right.

#### Identity

- **A session id names a session, not a place.** Deleting an id and creating it
  again yields a session with storage of its own; a handle to the deleted one
  can neither read what its replacement writes nor write into what it reads.
  *Shared:* `session.Ref` is the address, `session.NewGeneration` mints the
  discriminator, and `session.NewSessionID` mints an id for a `Create` that
  supplied none. A function that takes a ref cannot be handed a bare id.
- **A handle is bound when it is BUILT**, never on first use. *Shared.*
- **A constructor where the id names the STORAGE** (`sessions.New`) keeps its
  meaning: opening it twice is the same conversation, and it shares storage
  with a repo's sessions in neither direction. *Per backend.*

#### Entry identity

- **An entry id is unique within its session and never handed out twice**,
  including after the entry holding it is gone — so it is never minted from the
  stored count. *Shared.*
- **Ids are opaque.** Nothing outside the minting code constructs or parses
  one; a caller that needs an entry reads its id back. *Contract on callers.*
- **A backend that can constrain them does**, so a collision is a failed write.
  *Per backend.*

#### Sequence numbers

`Seq` is a **cursor position**, and that is the whole of its meaning.

- **Monotonic within a session**, and the ONLY order a backend reads history
  in — a row's own time-ordered key (a UUIDv7) is not.
- **Never reused**, including after the entry holding it is removed.
- **Never moved for an entry that stays.**
- **`Clear` does not restart it.** A cursor outlives the entries it pointed at.
- **One value per entry, whichever API returns it.** *All shared, but for the
  backend below.*
- **A server-held conversation numbers best-effort.**
  `openai.ConversationsSession` numbers by position in what the server
  returned; a negative limit is unaffected, resuming from `AfterSeq` is
  best-effort. *Per backend.*

#### The change record

- **Every change moves a session in its listing**, clearing included.
- **It never moves backwards**, so it is never inferred from stored content.
- **A session with no writes yet sorts by when it was created.**
- **A session's metadata and the listing's are the same answer**, read through
  one path. *Shared.*
- **A listing is that record's order, newest first**; `ListOptions.Limit` cuts
  from the newest end, after the hidden filter, and a non-positive limit is no
  limit. It is a plain count, not a `Cursor`. Sessions sharing a time may come
  back in either order. *Shared contract (`sessiontest.RepoConformance`);
  ordering per backend.*

#### What must be one step

- **A write and the record that it happened.** Where a backend genuinely
  cannot (two files), the record is best-effort and its failure is NOT
  reported.
- **Reading the append point and writing against it.** A transaction alone is
  not one step (under read committed both writers read the old tip): a lock
  over read-and-write, a transaction owning the pool's single connection
  (SQLite), or a transaction-scoped advisory lock (PostgreSQL). The unique
  constraints are the backstop for POSITIONS; the fork itself only the
  serialization prevents.
- **Reading what is being removed, then removing it.** An undecodable record is
  still the only copy of what it holds.
- **Claiming and acting; selecting a row to remove and removing it.** The
  check that a session is still the one meant is part of the delete, never a
  step before it; a caller whose delete affects nothing lost the race and retries.
- **Writing and proving the destination still exists.** A handle held across
  its session's deletion REFUSES the write (`session.ErrNotFound`) inside the
  same step as the write. Deletion honors the same serialization as writes,
  and where the proof is a row, that row is deleted FIRST.
  *Shared contract; mechanism per backend.*

#### Absence

- **Only "there is no such thing" is absence.** A cancelled context or an
  unreachable store is a failure to look, never resolved to absence; every
  other failure reaches the caller. *Shared.*

### 2.5f Compaction

Compaction is a **run-level** concern (`RunOptions.Compaction`): deciding what
to drop needs the model, the usage numbers and the context window, all of which
belong to the run.

- **Nothing is deleted.** A strategy marks groups excluded and may leave a
  folded replacement; the log stays whole and the model's context is a
  projection of it.
- **The run consults its `Compactor` at three points**, all three by default:

  | Point | When |
  |---|---|
  | `CompactBeforeRun` | after reading the session, before the first model call |
  | `CompactAtSavePoint` | at each turn boundary, after the turn is persisted |
  | `CompactAfterRun` | once the final output is persisted — only for a `Compactor` that is a `CompactionCheckpointer` |

- **A save-point pass rebuilds the context from the log**, never editing the
  items in flight.
- **Compaction never fails a run.** A failed pass is recorded on the
  `compaction` span and the run continues with the entries it had.
- **"Did the pass change anything" compares whole entries**
  (`session.Entry.Equal`), not the count and not a subset of fields. A pass
  judged a no-op is discarded: the save point does not rebuild, and the
  after-run point writes no checkpoint.
- **An incremental index resumes only on an exact prefix**, compared the same
  way, token usage included; entry ids are unique per session, not globally.
- **The size estimate is the newest measured usage, minus this pass's
  unsettled exclusions (their replacements added back), plus an estimate of
  everything after it**; with no usable usage anywhere it estimates
  everything. An exclusion is `settled` once a later model call has priced it
  in — new entries mean that call measured the view without it — and is no
  longer subtracted.
- **Local compaction and server-held history do not interact**:
  `UsePreviousResponseID` / `ConversationID` already refuse a local `Session`.
- **A self-compacting storage (`CompactionAware`) takes the `CompactAfterRun`
  point instead**; the two never both run on one session.

**A checkpoint is appended, never a rewrite — and it copies nothing.**

- **`CompactAfterRun` records the pass as an `EntryKindCompaction` entry**
  whose payload names the entries it folded (`ExcludedIDs`) and carries only
  what exists nowhere else: the summary text and a `CompactionFold` per folded
  group, whose stand-in renders in the group's place (anchored `Before` the
  first surviving entry after it). Kept entries are read from the session,
  never from a copy inside the checkpoint.
- **Folded entries stay in the session untouched**, so a reader can offer to
  expand them and a branch from before the checkpoint still finds its full
  history. `ContextEntries` leaves them out and `ProjectEntries` renders each
  live checkpoint's summary up front, so the next run reads the shorter context
  without recomputing the pass.
- **Writing a checkpoint is an optional capability** (`CompactionCheckpointer`).
- **A checkpoint is bound to its pass.** `Checkpoint(seen)` names the entries
  the caller's own `Compact` saw; a compactor whose state no longer describes
  them (shared across concurrent runs, re-aimed at another session) reports
  nothing rather than recording another conversation's exclusions.

— see [decisions §5.56](../explanation/decisions.md)

### 2.5g Context overflow

Compaction predicts; overflow recovery reacts where the prediction was wrong.

- **`ExecOptions.Overflow.MaxRetries` enables "compact, then try this turn
  again"; off unless set** ([§4](#4-reference-behavior-you-can-rely-on)): an
  overflow is reported, never silently shrunk away.
- **The retry does not spend the turn budget.** The budget counts model calls
  the model made; an overflow is one it never got.
- **A no-op compaction buys no retry.**
- **Retries are counted across the run, including approval pauses.**
  A resume applies its `MaxRetries` to the count carried by `RunState`.
  An absent `overflow_retries` field counts as zero. Negative counts are invalid.
- **Recovery writes the turn to the session before retrying.** It rebuilds the
  turn's context from the log and throws the in-flight items away, and a steer
  drained at the save point is counted delivered by the next write past its
  mark ([§2.11b](#211b-run-control)).
- **The write lands on the side of the pass the pass can survive.** With a
  `Compactor` the turn is written BEFORE the pass; with a `CompactionAware`
  storage it is written AFTER. Which path applies is decided up front, from
  whether the storage compacts itself.
- **The write obeys the usual boundary** — a batch ending in a call without its
  output stays held back — **and a write that FAILS abandons the recovery**:
  the overflow is reported, a `compaction_failed` diagnostic records why, and
  the take stays in flight for the rollback to re-queue. A run with no recovery
  available (no `Compactor` at this point and a storage that does not compact
  itself) writes nothing.
- **A self-compacting storage recovers too.** With no run-level Compactor (or
  one standing aside), recovery calls the storage's `RunCompaction` with
  `Force: true` and rebuilds the turn's context from the session.
- **A forced pass buys a retry only if the context came back weighing strictly
  less** — the summed byte length of the entries' stored bodies over the same
  windowed read the model is handed. Neither the entry count nor "did anything
  change" decides it: a saturated window hides growth, and an unchanged
  history weighs what it weighed.
- **Detection matches the provider's message.** An error must contain a
  recognized marker such as `context_length_exceeded` or “prompt is too long”.
  An HTTP 400 alone does not qualify.
- **A truncated response is NOT an overflow**
  ([§2.7e](#27e-truncated-responses)): its input fit.
- A recovered overflow is recorded as a `context_overflow` diagnostic.

— see [decisions §5.52](../explanation/decisions.md)

### 2.5h Crash recovery

`session.Recover` repairs a session a killed process left inconsistent.

- **The damage is specific**: a run killed between issuing a tool call and
  recording its output leaves a `function_call` with no `function_call_output`.
- **The runner drops a dangling call when it builds input**
  ([§2.1b](#21b-items)), so without the repair the model never learns the call
  was issued.
- **The repair appends**: a synthesized error output is added and nothing is
  rewritten.
- **The synthesized output says what happened** and warns against assuming the
  tool succeeded.
- **An unfinished call is never retried by default.** Only a tool declaring
  `RetrySafe: true` is left dangling for the next run to redo.
- **`RecoveryPolicy.RetrySafe` is supplied by the caller**;
  `RetrySafeNames(tools)` builds it.
- **It is the counterpart of `RunState`, not a replacement**: `RunState`
  handles a run that paused on purpose; this handles a process that died and
  left only what had been written ([§2.5](#25-session-persistence-boundaries)).

### 2.5i The model manages its own context

What the runtime tells the model about its own context window, and what the
model may do about it. The first lever is the budget notice.

- **The budget notice is the last input item of a call, never part of the
  instructions.** `ContextBudget.InputFilter` appends one system text item;
  the instructions it was handed go out unchanged.
- **It is not persisted.** An `InputFilter` edit reaches the model and the
  trace, never the session.
- **Its figure is the newest measured call**: within the run, the last
  request's input plus output tokens; before the run's first call, the host's
  `Occupied`. No figure, or no window, sends nothing.
- **Its window is the active agent's.** `WindowFor` answers per agent, so a
  handoff to an agent on another model measures against that model's window;
  a zero answer falls back to `Window`.
- **The history tools read the log, never the projection.** `history_search`
  and `history_read` answer from the active branch's item entries, folded ones
  included, newest first; the turn in progress is not visible until it ends.
- **Only `history_read`'s `id` is required.** Every other argument of the two
  tools may be omitted and reads as its empty value — see decisions §5.99.
- **A storage may answer the search itself** (`session.HistorySearcher`); one
  that leaves folded entries out of `Entries` must, or the folded history is
  unsearchable. Either way one predicate decides a hit, `MatchesHistory`.
- **The host mounts scopes by unique name.** `memory.Tools` exposes only
  those mounts. Each `ScopeSpec` determines writability, approval and limits.
  Model paths include the mount, as in `session/work/plan.md`.
- **Directories are implicit.** Relative keys reject empty, `.` and `..`
  components and control characters. New files cannot share a name with a
  directory. A legacy collision reads as a file at `a`, a directory at `a/`.
- **Both lookup tools set `Tool.ReadOnly`.** `memory_view` lists mounts at the
  empty path, shows two directory levels or reads numbered lines of a file.
  `memory_search` finds literal text within a file or subtree.
- **Writes are atomic.** `memory_write` replaces, `memory_append` extends,
  and both create missing files. `memory_edit` replaces a nonempty literal
  only if it occurs exactly once, including overlapping occurrences.
- **A move stays in its mount.** `memory_move` renames a file to a vacant
  destination within its size limit. `memory_delete` removes a file or a
  subtree on path boundaries. Deleting the mount itself is refused.
- **A conditional change applies to exactly the files reviewed.** A non-nil
  `Change.Expected` must match `TargetVersions` at commit, including all
  descendants of a deleted directory. An empty slice requires absence.
- **A conflict leaves the scope intact.** `Store.Apply` checks preconditions,
  paths, contents and quotas in the same transaction as the mutation.
  A file's version changes on every write, including deletion and recreation.
- **The session projection excludes memory.** The model reaches files through
  tools. A host can also inject notes into instructions or supply a bounded
  `memory.Snapshot` for a reset.
- **A model-requested reset lands at the save point of the turn that asked,
  never mid-turn.** `new_context` sets the request on the `RunContext`; the
  save point performs it on the persisted log, after its own pass.
- **A run-level compactor reads the whole branch at every point.** The pass,
  the reset and the after-run checkpoint see the same history;
  `Conversation.HistoryLimit` bounds the projection after the pass, never its
  input.
- **A reset is a forced pass with `Reset` set**: a `CompactionAware` storage
  folds everything but the newest user message, earlier checkpoints and
  stand-ins included, so one summary stands; a `ContextResetter` does the
  same in memory. Neither present, `context_reset_ignored` is recorded.
- **The request and the fresh-context guard ride the paused `RunState`.** A
  turn that ends in an interruption performs the reset at the resumed turn's
  save point, and a reset asked for again with no work since is refused
  across the pause as it would be within a run.
- **A second reset needs work in between.** While the context is fresh from
  a reset, `new_context` answers that nothing more can be dropped and asks
  nothing; a tool call other than it, or a message, ends the fresh state.

— see [decisions
§5.60](../explanation/decisions.md#560-the-budget-rides-on-the-input-not-the-instructions),
[§5.61](../explanation/decisions.md#561-retrieval-over-summary),
[§5.62](../explanation/decisions.md#562-memory-is-one-store-with-scopes),
[§5.63](../explanation/decisions.md#563-a-reset-is-a-checkpoint-with-nothing-to-say)

### 2.6 Guardrails

One `Guardrail` type covers every stage. Placement decides scope: guardrails in
`RunOptions` or on an `Agent` apply to the whole run — their tool stages cover
every tool that agent exposes — while guardrails on a `Tool` apply to that tool
only.

| Stage | When | Decision space |
|---|---|---|
| `input` | First turn, before the model call (`Blocking`) or concurrently with it (default); every injected input before it is recorded, always blocking | Allow / Replace / Trip |
| `output` | After the final output is produced, before persistence | Allow / Replace / Trip |
| `tool_input` | Before execution, on the raw argument JSON | Allow / Replace / Trip |
| `tool_output` | After the tool runs, before the result is fed back | Allow / Replace / Trip |

**Ordering, concurrency and cancellation:**

- **Input and output stages run their guardrails concurrently and fail fast**:
  the first tripwire or error ends the wait and cancels the rest.
- **Concurrent results are reported in declaration order, and when more than
  one of them is `Replace`, the first declared applies** — completion order
  never decides.
- **Tool stages run in order and stop at the first `Replace` or `Trip`.**
- **A non-`Blocking` input guardrail runs concurrently with the model call, and
  a tripwire cancels the in-flight call**: its usage is not recorded and it
  produces no completed-response event.
- **A model call that fails on its own cancels the racing guardrails.** A
  verdict already delivered still wins; the guardrails' own cancellation error
  never masks the model's error.
- **A panicking guardrail is recovered into an error that aborts the run.**
- **Every consulted guardrail produces a result**, allowing decisions included.
- **Streaming and blocking share one guardrail behavior**: there is one loop.

**`Replace` semantics:** the decision's `Message` replaces the inspected content.

- `input` — appended as a single user text message replacing the original
  input (for finer rewriting use `ModelOptions.InputFilter`, which edits the
  exact items sent without changing what is saved).
- **A `Blocking` input guardrail's replacement reaches the model on the guarded
  call itself**: the turn's input is rebuilt from it before the call. A racing
  guardrail's replacement misses the call it raced and applies from the next
  turn on.
- **A replacement that cannot apply fails the run** with a `*UserError`:
  server-managed turns (`UsePreviousResponseID`, a server-held conversation)
  send only deltas and cannot rebuild from the input — use a local session, or
  `Trip`.
- **Racing never de-streams the call**: the raced model call still yields raw
  events on the consumer's goroutine; a tripwire cancels it mid-stream, and
  events already yielded stand.
- `output` — replaces the final output value.
- `tool_input` — the tool does not execute; `Message` becomes its result.
- `tool_output` — replaces the content returned to the model.

### 2.7 Tools

#### Return values

A tool returns a `ToolResult` ([§2.7b](#27b-tool-results)); plain values are
wrapped. What the model sees, given the result's `Content`:

| The tool returns | The model sees |
|---|---|
| `string` | verbatim |
| `nil` | `""` |
| `ToolOutputContent` (text / image / file) | native multimodal content items |
| anything else | JSON encoded |
| a value that cannot be JSON encoded | `fmt.Sprintf("%v")` — degraded, never dropped |

An empty result with no error is a **success with no output**, not a failure.

#### Errors

- A tool returning an error goes through `FailureErrorFunction`, which turns it
  into model-readable text fed back to the model. This is the default.
- `FailureErrorFunction == nil` makes tool errors abort the run.
- A tool panic follows the same path, with the stack attached.
- **A panic outside the tool body aborts the run** — the per-call goroutine's
  own recover is a net, not the tool's failure.
- Malformed argument JSON gets dedicated wording that prompts the model to resend
  valid JSON.
- Turns in which every call failed to run trip the tool-loop valve — see
  [§2.7d](#27d-tool-loop-safety-valves).

#### Approval

- `NeedsApproval` / `NeedsApprovalFunc` decide; the function takes precedence.
- `Agent.ApproveTools` lists tool names (or `"*"`) that need approval whatever
  the tool itself says. The listing only ever adds a pause — it cannot exempt
  a tool that asks for one.
- **A decision recorded on the `RunState` settles a call**, one recorded for
  this call outranking one for all calls to its tool, and nothing else is
  consulted — see [decisions
  §5.74](../explanation/decisions.md#574-an-exact-approval-decision-outranks-a-standing-one).
- **With no recorded decision the tool answers** (`NeedsApprovalFunc`, then
  `NeedsApproval`), and after it the agent's listing.
- If **any** call in a turn needs approval, the whole turn pauses
  (step 4 of [§2.2](#22-ordering-within-a-turn)).
- **A tool result consumes that call's exact decision.** A repeated call ID
  starts a fresh call. Standing decisions continue to apply. Resuming leaves
  the original pause's decisions intact.
- **A nested exact decision belongs to the paused child.** A sibling or
  parent reusing its tool name and call ID needs its own decision. Use
  the interruption from the current state, including after a JSON restore.

### 2.7b Tool results

A tool returns a `ToolResult`, not a bare value; a plain value (string, struct,
`ToolOutputContent`) is wrapped automatically. Some of what a tool knows is
**not for the model**:

- **`Content` reaches the model. `Details` never does** — it lands on the
  item's `Display().Extra`, for the UI and for logs.
- **`Title` and `Summary` are display overrides** on the same side: a card
  heading and a one-line account. Empty means fall back; neither is ever
  required.
- **`Details` must survive a JSON round-trip.** A value that cannot fails the
  run at the tool call, not at persistence time. An empty map normalizes to
  nil.
- **`Usage` accounts for model calls the tool made itself**, so nested spend is
  attributable to the call that caused it.
- **`Terminate` requires unanimity.** The run stops after a batch only when
  every tool in it asks.
- **`IsError` marks a failure for renderers; the content still reaches the
  model.** A tool error handled by `FailureErrorFunction` sets it automatically;
  a result returned with it set still counts as one the tool ran to ([§2.7d](#27d-tool-loop-safety-valves)).
- **A text part past `ExecOptions.ToolOutputLimit` reaches the model elided**:
  its head and tail around an `[omitted N bytes]` marker, after the output
  guardrails; image and file parts are untouched, and a negative limit disables
  the cap.
- **A multimodal output displays as the wire content list.** `Display().Output`
  of a `ToolOutputContent` / `[]ToolOutputContent` result is the JSON of the
  Responses `function_call_output` content list (`input_text` / `input_image` /
  `input_file` items), never this package's Go types — the same on the live
  stream and in the stored entry.

### 2.7c Tool capabilities are fields

`*Tool` is the only tool type, and everything a tool can do beyond being called
is a **field** on it: `OnInvoke`, `Description`, `ParamsJSONSchema`, `Strict`,
`NeedsApproval` / `NeedsApprovalFunc`, `Guardrails`, `Timeout`, `IsEnabled`,
`ReadOnly`, `FailureErrorFunction`, `RetrySafe`.

- **The runner reads them directly.** There is no capability lookup; a tool's
  timeout is `tool.Timeout` whether the tool was built here or elsewhere.
- **Adapting a tool you did not build is copying the struct.** The schema map
  and validator are built at construction and never mutated, so a copy shares
  them safely ([howto/tools.md](../howto/tools.md)).
- **`Guardrails` is appended to, never assigned**, on a tool that already
  declares its own.
- **A hook composes only if captured before it is overwritten**
  (`inner := tool.IsEnabled`); overwriting without capturing is a legal
  replace.
- **Copying never changes what the model is told** unless the copy assigns to
  `Name`, `Description` or `ParamsJSONSchema`.
- **"Errors abort the run" is `FailureErrorFunction = nil`** — an absence a
  field can express.

— see [decisions
§5.4](../explanation/decisions.md#54-a-tool-is-a-struct-not-an-interface)

### 2.7d Tool-loop safety valves

The loop's own failure mode, where an agent keeps calling tools and gets nowhere:

- **The valves watch progress, not failure.** A result a tool reports, `IsError`
  included (an MCP `isError`, an upstream 4xx), answered the call and moves no
  valve by itself — see [decisions §5.93](../explanation/decisions.md#593-a-tool-loop-is-judged-by-progress-and-closes-out-before-it-fails).
- **A repeated result trips.** `ToolLoop.MaxRepeatedCalls` counts how often one
  call (same tool, same arguments compared as parsed JSON) returned the same
  output; reaching the limit trips, and so does every repeat after it.
- **A repeat is recent or it is nothing.** A result not seen again within
  `toolLoopWindow` tool turns starts its count over; a batch that ends the run
  (`Terminate`) is not counted.
- **So does a run of turns in which nothing ran.** `ToolLoop.MaxConsecutiveFailedTurns`
  counts TURNS in which every call failed to run: errored, panicked, timed out,
  named no tool, or was refused unrun ([§2.7e](#27e-truncated-responses)).
- **Any call that ran to a result clears the failed-turns count**; a turn with
  no tool calls is neither counted nor cleared. A negative limit disables a valve.
- **The first trip is a notice, the second within the window a closing turn.**
  The notice is appended to what the model reads of the output that tripped (a
  failed turn's last) and to nothing a renderer shows; a trip within
  `toolLoopWindow` tool turns of a notice appends the closing notice instead
  and makes the next turn tool-free.
- **A trip records a `tool_loop` `Diagnostic`, and a closed-out run ends
  normally** with the closing turn's answer as its final output.
- **`ToolLoop.Abort` makes the first trip fatal** with `*ToolLoopError`.
- **A closing turn runs nothing it returns**: a tool call there fails the run
  with the `*ToolLoopError` of the trip that closed it.
- **A tool-free turn keeps the tools on the wire under `tool_choice: none`**,
  and it spends turn budget like any other.
- **The count rides the `RunState`; a new run starts from zero.** A turn that
  pauses is counted on resume, over the calls that ran after the pause.
- **Queued input that continues a closed-out run gets the tools back**
  ([§2.11b](#211b-run-control)); the counts carry on.

### 2.7e Truncated responses

A response the provider marks `status="incomplete"` with reason
`max_output_tokens` was cut off at the output-token limit.

- **None of its tool calls execute** — handoff calls included. Each is
  answered with an explanation that the response was truncated and the call
  was not run, so the model resends; a refused handoff switches no agent.
- **Truncation is not failure.** It is fed back to the model; every other
  incomplete reason still fails the run.
- **Both model paths report it**: `Status` reaches the loop from the blocking
  call and the stream alike.
- **A call cut off mid-arguments still surfaces** as a `function_call`
  carrying the arguments as generated.
- **None of its tool calls PAUSE, either.** The guard runs before the approval
  partition, and `Status`/`IncompleteReason` survive `RunState` serialization
  so a cross-process resume refuses the same calls.

A stream that dies before its terminal event is a severed stream, not a
truncated response:

- **A severed connection is a transport failure.** `modelkit.RetryableError`
  treats `io.ErrUnexpectedEOF` as retryable, alongside `net.Error`.
- **An adapter surfaces a clean EOF without a terminal event as
  `modelkit.TruncatedStreamError`**, which wraps `io.ErrUnexpectedEOF` so the
  rule above applies; a transport error AFTER the terminal event is not
  surfaced. The runner's "ended without a completed response" check stays as
  the last line of defense.
- **The commit window closes at the first output event.** `NewRetryModel` and
  `NewFallbackModel` replace an attempt only while nothing has been generated:
  lifecycle preamble (`response.created`, `.in_progress`, `.queued`) and
  terminal failures (`error`, `response.error`, `response.failed`) carry no
  output; `response.incomplete` is output and commits.
- **Pre-commit events are buffered, not delivered.** An abandoned attempt's
  pending events are dropped, leaving a `model_retry` span and a
  `DiagModelRetry` diagnostic; they flush when the attempt commits or is the
  stream's last word. Post-commit errors pass through, recorded as
  `DiagStreamError` by every decorator that saw them.
- **A nil event neither commits nor buffers**; a consumer that stops mid-flush
  ends everything — no further events, no diagnostics. — see [decisions
  §5.16](../explanation/decisions.md#516-a-severed-stream-retries-only-before-output-with-the-preamble-held-back).

### 2.7f Usage attribution

- **Exactly one entry per response carries that response's `Usage`.** Several
  entries share a response; summing over a session must not multiply the bill.
- **It lands on the LAST entry of the response**, so a reader takes the most
  recent measured input+output as fact and estimates only what follows.
- **A turn persisted in two batches (an approval pause) attributes on the
  first** and clears the flag.
- **A backend that returns no response id still has its usage recorded**, on
  the batch's last entry.
- **Injected input carries no response id and takes no usage.** An
  `ItemInjectedInput` entry has an empty `ResponseID`, and attribution skips a
  `SourceUser` entry even when it closes the batch.
- **Nested usage is separate.** `session.Entry.NestedUsage` /
  `RunItem.NestedUsage` hold what a tool spent on model calls of its own; it is
  not merged into `Usage` (a different conversation) but IS part of the run
  total.

### 2.7h Schema validation

Tool arguments, handoff input and structured outputs are validated against the
**whole** JSON Schema, not a root-level `required` check.

- **Nested `required`, nested type mismatches, enums and bounds are enforced.**
- **Errors carry a JSON-pointer path.**
- **Schema `default` values are applied before decoding** — to tool arguments
  only, never to handoff input: `OnHandoff`, `OnInvoke` and the session all see
  the model's raw argument string.
- **`additionalProperties: false` is sent to the provider but not enforced
  locally.** An unexpected key is dropped by Go decoding; a misspelled key is
  still caught by `required`.
- **A schema this SDK cannot compile skips validation** rather than failing.
- **Schemas are compiled once per tool; a handoff's once per invocation** (the
  runner validates a per-turn copy of the `Handoff` value).
- **An agent tool is a tool.** `AsTool`'s `{"input": string}` faces this check
  before the nested run starts; failing arguments come back as a
  `*ModelBehaviorError` for the calling model.
- **Handoff input carries two rules the schema cannot express**: arguments must
  be a JSON object, and absent arguments (`""`, `"null"`) read as `{}`,
  rejected with "Handoff function expected non-null input, but got None" when
  the schema declares root-level `required` keys. Both survive an uncompilable
  schema; a nil schema skips validation entirely. A rejected handoff input
  fails the run rather than being fed back.
- **A schema derived from a Go type that strict mode cannot express panics at
  construction** (`NewTool`, `OutputType`); `NewToolNonStrict` /
  `OutputTypeNonStrict` build it relaxed.
- **A schema given as data returns an error** (`NewRawTool`,
  `NewDynamicOutputSchema`), one that says to turn strict off where the schema was built.
- `EnsureStrictJSONSchema` is the OpenAI strict-mode *transformer*, a
  different job from validation.
- **Conversion is linear in the schema.** A node is made strict once however
  many `$ref`s with sibling keys reach it; a schema past 65536 nodes, or a
  `$ref` chain past 64 hops, is an error rather than a stall.

### 2.7i Progressive tool disclosure

Retired 2026-11-10. Was `Tool.Deferred`, withheld from the model until a
`ToolResult.AddedTools` named it. Because nothing ever produced a deferred
tool. A serialized `RunState` carrying `disclosed_tools` still decodes; the
field is ignored. See decisions §5.88.

### 2.7g Tool progress

`ToolContext.Emit` pushes a partial result to a streamed run's consumer as a
`ToolProgressEvent`.

- **Progress is not the answer.** It never reaches the model; the tool's return
  value does.
- **Scope is the call.** After the tool returns, `Emit` is ignored.
- **No-op on a blocking run.**
- **The run loop yields progress.** `Emit` hands the event to the goroutine
  ranging the stream and returns once it is taken, or the tool batch is over
  — see decisions §5.100.
- **A nested agent-as-tool run is streamed whenever the parent is**; only its
  messages are forwarded, never its raw deltas.
- The sandbox exec tool streams stdout through it, capturing in parallel.

### 2.7j Sandbox command policy

Retired 2026-11-10. Was `CodeToolConfig.Policy`, allow and deny patterns that
refused a command as text before the approval gate. Because nothing set one:
the gate itself (`NeedsApprovalFunc`) decides what a person is asked about.
See decisions §5.114.

### 2.7k Persistent shells

`exec_command` optionally reuses a named shell, so `cd`, exported variables and
an activated environment survive between calls.

- **Completion is detected with a random, per-session sentinel**, carried on
  the command line in two halves and joined only by the output, so neither the
  PTY's echo nor a command printing the token can end a read early.
- **The echo is stripped as an exact prefix** of what was written, never by
  pattern.
- **A timed-out session is closed, not reused.**
- **The output awaited for the sentinel is bounded**: a flooding command's
  middle is dropped, keeping the head and the live tail; the model's result is
  truncated as usual.
- **A session command that fails still returns the output it produced** —
  echo-stripped and truncated — alongside the error, like the one-shot path.
- **Closing the pool preempts a command in flight, and is final.** The
  interrupted command returns an error, never a fabricated exit status; a named
  command arriving afterwards fails rather than opening a shell on a sandbox
  its owner has let go of.
- **Two callers racing the same new name end with exactly one shell**: the
  loser closes its own and takes the winner's.
- **The named shells belong to the tool, not the run.** Two concurrent runs of
  the same agent share one pool; a host wanting isolation builds the tool per
  run.
- **The schema advertises `session_id` only when Sessions is enabled.** A
  `session_id` sent anyway (non-strict backend) decodes and is ignored.

### 2.7l Sandbox tool argument decoding

`exec_command` decodes its own arguments — it is a hand-built tool, not a
`NewTool` wrapper, so nothing upstream of `OnInvoke` catches a malformed call.

- **Malformed arguments are refused as text, not returned as an error.** The
  refusal is an `IsError` result carrying the decode error; an error return
  stays reserved for sandbox *infrastructure* failure (a dead daemon, a broken
  connection), which aborts the run ([§2.7](#27-tools)).
- **The optional string arguments (`workdir`, `session_id`) accept only the
  zero-value sentinels** `null`, `0` and `false`, each decoding to `""`; any
  other non-string scalar is refused as text. The schema still advertises plain
  `string`, and `cmd` stays an ordinary string
  ([howto/sandbox.md](../howto/sandbox.md)).
- **The approval gate answers "no approval needed" for undecodable
  arguments**: a call `OnInvoke` will refuse as text never reaches a human.

### 2.7m A sandbox reports its own timeout, never the caller's ending

- **`ExecResult.TimedOut` means one thing: the process was killed for
  exceeding `ExecRequest.Timeout`.** Every backend — local, docker, e2b —
  answers the same way.
- **The caller's ending is checked first.** The per-command deadline derives
  from the caller's context, so a context that ended for the caller's own
  reason (cancelled, or a deadline the caller set) is returned as that error
  bare (`ctx.Err()`), never wrapped in a transport failure, with no result.
- **A timed-out result carries whatever output was collected before the
  kill**; a failure reading the tail costs output, never the `TimedOut`
  verdict.
- **A backend runs a command one way, `ExecStream`**, writing output to the
  caller's writers as it arrives; `sandbox.Exec` is that call into two buffers,
  each capped at `ExecRequest.MaxOutputBytes` — see decisions §5.112.

### 2.7n A sandbox's environment is part of its container identity

- **`Options.Env` (docker) sets variables on the CONTAINER**, so
  `exec_command`, a persistent shell and a terminal opened into it read the
  same values. `ExecRequest.Env` overrides an entry for one call only.
- **A named container is adopted only against a configuration fingerprint.**
  Creation stamps a label hashing every security-relevant option — image,
  runtime, user, network, bind source, resource limits, environment — over
  EFFECTIVE values, so equivalent spellings of one configuration still adopt.
- **Only the label decides ours-vs-foreign.** A container without it is a hard
  error naming the remedy (remove or rename it); one carrying the label with a
  different fingerprint is ours from an older configuration and is
  **replaced** (removed, recreated), never adopted and never an error.
- **Files under the mounted `/workspace` survive a replacement**; anything
  installed into the container's own filesystem does not.
- **A sandbox with no environment set hashes as though the option did not
  exist.** An empty map and an absent one are the same container, and an
  existing container's fingerprint is frozen.

— see [decisions
§5.19](../explanation/decisions.md#519-a-named-container-is-adopted-only-against-a-configuration-fingerprint)

### 2.7o A docker sandbox runs as the image's user and joins no network

- **`docker.Options.User` empty means the image's own user** (root for most
  images); the backend applies no user of its own, and a narrower one is named
  explicitly (`"65534:65534"`, `"1000:1000"`). There is no separate "really
  empty" flag ([decisions §5.33](../explanation/decisions.md)).
- **`docker.Options.Network` empty means no network at all**
  (`--network none`); any other value is the docker network to join.
- **Both are part of the adoption fingerprint**
  ([§2.7n](#27n-a-sandboxs-environment-is-part-of-its-container-identity)).
- **No network is the default across backends.** `sandbox/e2b` sends
  `allow_internet_access` on every create — `false` unless the caller opts in
  ([decisions §5.37](../explanation/decisions.md)).

### 2.7p Stop keeps the filesystem and promises nothing else

- **`Lifecycle.Stop` guarantees exactly one thing: the working tree survives.**
  Whether processes do is the backend's business; nothing may depend on a
  process outliving a Stop, and no caller reports one as "still running".
- **`Start` after a `Stop` is a resume of the FILES, not of the work.**
  `Status` reports `absent`, `stopped` or `running`; none says anything about
  the storage, which outlives all three.
- **A backend that cannot control its compute does not implement `Lifecycle`**
  (`LocalSandbox`); callers discover that by type assertion.
- **A by-name lifecycle call never touches a container it did not create.**
  `docker`'s `Stop` and `Status` (like `RemoveManaged`) verify
  the ownership fingerprint first — a foreign holder of the name is an error —
  and `Stop` then acts on the resolved id, not the name.
- **`Detacher.Detach` releases the Sandbox's connection and touches neither
  compute nor files** — the hand-over to another Sandbox that adopted the same
  container. A backend without it is closed instead.

### 2.7q A sandbox makes its working directory

- **A backend creates its working directory on a sandbox it provisioned**
  rather than requiring the image to ship one: `docker` gets this from the
  daemon, `sandbox/e2b` does it itself on the sandbox it created.
- **It is done on the FIRST use, not on every one**: a resumed sandbox already
  has the directory, and a caller that removed it meant to.
- **`LocalSandbox` always has one.** With no `WorkDir` it is a single temp
  directory, made on first use, shared by every command and file operation and
  removed by `Close` — see decisions §5.113.

### 2.7s apply_patch locates hunks by whole lines

- **An Update hunk's context matches whole lines only**: a match begins at the
  start of the file or of a line and ends at the end of the file or of a line.
  The first line-anchored occurrence at or after the previous hunk's end is
  the one edited.
- **The `@@` anchor binds the same way, with one tolerance**: when no line
  matches it exactly, the first line whose space-trimmed text equals the
  trimmed anchor is taken.
- **`*** Move to:` naming the section's own path is a plain update**, not a
  duplicate-section conflict.
- **A Delete of a file too large to snapshot (`ErrReadLimitExceeded`) is parked,
  not refused**: renamed beside itself (`.apply-patch.<name>.<random>`) for the
  commit, renamed back on rollback, removed last once every operation has
  landed. A parked copy that will not go is reported in the tool's result.
  Update and Move still need the content and fail on such a file ([decisions
  §5.48](../explanation/decisions.md#548-apply_patch-parks-a-large-file-instead-of-snapshotting-it)).
- **One section per path.** Two `Update` sections for one file are refused,
  and so is a rename onto a path another section touches: the plan phase reads
  every original before any write, so the second would compute from pre-patch
  content and silently overwrite the first. `Delete` + `Add` of one path is
  the full-rewrite idiom and passes.
- **Anchors tolerate the git form.** `@@ -a,b +c,d @@ heading` is accepted
  with the range dropped; a bare range is an empty anchor and the hunk locates
  by context. An empty line inside a hunk is an empty context line when hunk
  body follows, else a separator.

### 2.7t Sandbox file tools share exec's path view

The sandbox file operations (`ReadFile`, `WriteFile`, `CreateExclusive`,
`ListDir`, `RemoveFile`, `Rename`) resolve paths exactly as `exec_command`
does.

- **Shell semantics**: a relative path resolves under the working directory,
  an absolute path is used as-is. There is no second path universe rooted at
  `WorkDir`.
- **`ReadFile` behaves like the OS everywhere**: it follows symlinks to the
  file they name and fails on a directory with an is-a-directory error.
- **A missing path is `fs.ErrNotExist` from every operation, on every
  backend**; the in-container docker scripts report absence by exit code,
  never by sniffing a shell's wording.
- **`ListDir` promises no order**; `list_files` sorts by name.
- **`read_file` pages by line.** `offset` (1-based, 0 = 1) and `limit` (0 = to
  the end) select numbered lines; a page stops at `MaxOutputBytes` on a line
  boundary, and its header names the lines returned, the total, and the next offset.
- **`Rename` exists for `apply_patch`'s parking**
  ([§2.7s](#27s-apply_patch-locates-hunks-by-whole-lines)).
- **Persistent-mode docker runs every file operation through `exec`**, never
  the daemon's archive API (`docker cp`), which cannot see a `tmpfs` mount: a
  base64 round-trip over `sh -c` (`wc -c` size-guarded on read, an
  `ExecRequest.Files` stage-and-move on write) keeps one view.
- **Docker bind-mount mode is the one exception**: file operations run on the
  host side of the mount and are confined to `HostDir` via `os.Root` (which
  polices `..` and symlink escapes). An absolute path must lie under the
  in-container mount point (`/workspace`) and is translated to its host-side
  name; anything else fails with `sandbox.ErrOutsideWorkDir`, never a silent
  re-rooting.

— see [decisions
§5.14](../explanation/decisions.md#514-sandbox-file-tools-share-execs-path-view)

### 2.7u An E2B-compatible service is addressed by its responses

`sandbox/e2b` speaks to E2B's cloud and to the services that copy its API;
what a row configures and what a response carries are kept apart.

- **`Options.Headers` ride on every request on both planes, under the client's
  own credential and protocol headers** — a same-named entry never replaces
  `X-API-Key`, `X-Access-Token`, `Content-Type` or `Connect-Protocol-Version`.
- **A `domain` the service returns is adopted over the configured one**; the
  configured one is the fallback for a service that returns none.
- **The lease is extended through `connect` alone, never by a keepalive**: a
  control call sends `max(configured TTL, its own bound)`, which resumes a
  paused sandbox or extends a running one; its 404 is the one sign the sandbox
  is gone — see decisions §5.34.
- **`Stop` pauses and keeps the filesystem; the service's kill is the storage's
  end** — the sandbox IS the storage. Every create asks for a per-sandbox token
  (`secure: true`).
- **`Address` is a read**: it never provisions or resumes and changes nothing
  on the client; `ErrNoSandbox` before a sandbox exists and once the service no
  longer has it.
- **`Status` believes a `paused` record and a 404, and confirms a `running`
  one through the daemon**: a `/health` the sandbox's gateway answers with a
  5xx is stopped — see decisions §5.71.

### 2.7v Exec output past the cap

`exec_command` captures at most `ExecRequest.MaxOutputBytes` of each stream
(1 MiB by default) and shows the model at most `CodeToolConfig.MaxOutputBytes`
of it, head and tail.

- **The capture keeps the head and the tail and counts every byte.** The tail
  the model sees is the stream's real tail, and the marker's total is what the
  command wrote, not what was kept; the one-shot path and a persistent shell
  agree on this. A backend that cannot stream keeps its own cap's worth, and
  that is the total reported.
- **A stream the model's view truncates is saved when `SpillDir` is set**:
  under the working directory, in the one exec that also prunes files past
  `SpillRetention` (7 days by default; negative keeps them) and drops a
  `.gitignore` there. The marker names the file; a stream that fits writes
  nothing.
- **The file is what was captured.** Past the capture cap it holds the head, a
  line counting the bytes not captured, and the tail — and the marker says so
  rather than calling it the full output.
- **A spill that fails leaves the marker bare and the result intact.** It is
  recorded on the `sandbox.exec` span, never returned as the tool's error.
- **Only `exec_command` spills.** `list_files` and `read_file` keep their
  `FileToolConfig` truncation.

— see [decisions §5.95](../explanation/decisions.md#595-truncated-exec-output-is-saved-in-the-sandbox)

### 2.7w Background commands

`exec_command` optionally runs a command in the background: the host owns the
run, and the model gets its handle at once.

- **The schema offers `background` only when the host set `Background`**, as
  it offers `session_id` only with Sessions ([§2.7k](#27k-persistent-shells));
  a `background: true` sent anyway is refused as text, never run in the
  foreground instead. `Background` requires `SpillDir`.
- **A background call is decoded and approved like any other**,
  then handed over as a `Command` instead of run; one naming a `session_id` is
  refused as text. The approval sees the same arguments, so a trust granted in
  the foreground holds in the background.
- **`Command.Run` redirects inside the sandbox**: `exec` to two files under
  `SpillDir` before the line's own `cd`, so the output never crosses the host;
  a redirection that fails exits 125 with the line unrun. The result is read
  back from the files — whole under the cap, else head and tail by size.
- **The result's first line is the verdict**: exit or timeout, duration, bytes
  per stream, the files; the rest has the foreground's shape. A non-zero exit
  and a timeout are results, not errors, as in the foreground.
- **The timeout is `BackgroundMaxTimeout`** (60 minutes) when the call names
  none, else the smaller of the two.

— see [decisions §5.96](../explanation/decisions.md#596-a-background-command-is-the-hosts-run-redirected-inside-the-sandbox)

### 2.8 Nested agent-as-tool attribution

| Aspect | Attribution |
|---|---|
| **Input** | The tool's one `input` string, verbatim; `Agent.AsTool` is the only constructor — see decisions §5.110 |
| **Usage** | Folded into the parent run's `Usage` |
| **Trace** | Nested spans join the parent trace, parented by the function span that triggered them |
| **Logging** | The parent's `LogConfig` is inherited, like the tracer — the nested run must not be the silent part of the workflow. Records carry the agent name, so parent and nested lines stay tellable apart |
| **Session** | **Not** shared with the parent; give the nested run state of its own (or the parent's `Session`, explicitly) via `AgentToolConfig.ModifyRunOptions` |
| **Interruptions** | Propagate upward as the parent's own; nested `RunState` is cached on the parent `RunState` keyed by call id |
| **Guardrail results** | The nested run runs its own guardrails; results stay on the nested result and are **not** merged into the parent `RunResult` |

An agent used as both a handoff target and an `AsTool` target follows whichever
path invoked it — handoff shares the run (and its session), agent-as-tool starts
a nested run (with its own session unless configured otherwise). The two paths do
not interact.

### 2.9 Budgets ❓

`MaxTurns` is the one budget dimension — it counts model calls; its counting
rule across handoffs lives in [§2.4](#24-handoffs). Token and deadline budgets
are open — see [§6.3](#63-token-and-deadline-budgets).

### 2.10 Errors and recovery

- **Every SDK error carries a stable `ErrorCode`**, read with `CodeOf(err)`,
  which unwraps `%w` chains.
- **The code is derived from the error's type — exactly one classification.**
  The typed errors carry their data fields and no code field.
- **A run that fails after its loop started returns a `*RunError`** wrapping
  the cause and carrying the partial progress as a `*RunResult` (nil
  `FinalOutput`): input, generated items, raw responses, usage, guardrail
  results, diagnostics. It wraps UNCONDITIONALLY, whatever the cause's type.
  Errors from before the loop (bad options, unresolvable model) are returned
  bare.
- **`Classify(code, err)` tags an error without hiding it**: `errors.Is` and
  `errors.As` still reach the original. It is how `sandbox`, `mcp` and custom
  tools contribute a code.
- **The innermost classification wins.** `Classify` returns an already-coded
  error unchanged.
- **The code set is open.** An unrecognized code falls back to generic
  handling.
- **Errors a tool returns as text** (the sandbox file and patch tools) are
  model-facing results, not failures, and carry no code.
- **SDK packages classify errors at their public boundaries.**
- **Recoverable failures are handled by error handlers in the loop, not as
  middleware** ([§2.12](#212-middleware)); a fallback message they synthesize
  is tagged `Source{Type: SourceErrorHandler}`.

#### How the safety valves compose

`ExecOptions` stacks `MaxTurns`, `ToolLoop`, `Overflow`, `ErrorHandlers` and
`ShouldStopAfterTurn`; their interactions are pinned:

- **Every recovered final output is still a final output.** A fallback from
  any `ErrorHandlers` handler and the output derived by `ShouldStopAfterTurn`
  finish through the same tail as a model-produced answer (`finishRun`):
  agent-end hook, output guardrails, persistence. There is no side door to
  "finished".
- **A tripped tool-loop valve recovers by itself, and `ToolLoopError` has no
  handler.** It arises only under `ToolLoop.Abort` or from a closing turn that
  still calls a tool ([§2.7d](#27d-tool-loop-safety-valves)).
- **An empty final turn retries before it fails.** With no `InvalidFinalOutput`
  handler (or one that declines), a structured-output turn that produced no
  text calls the model again.
- **Queued input outranks the finish.** A `Steer` that missed the save point,
  or a `FollowUp`, continues a run that had produced its final output INSTEAD
  of `finishRun`; `MaxTurns` still bounds the continued run.
- Overflow retries spend no turn budget and move the tool-loop valve neither
  way ([§2.5g](#25g-context-overflow)); only tool-calling turns count toward
  `MaxConsecutiveFailedTurns` ([§2.7d](#27d-tool-loop-safety-valves)).

---

### 2.11 Event fan-out

One producer's events reach many independent consumers through `Fanout[T]`,
each subscriber with a buffer of its own.

- **Publishing never blocks on a consumer.** A subscriber that cannot keep up
  loses items rather than stalling the producer or its peers.
- **A dropped item is always reported.** The next delivery on that
  subscriber's stream is preceded by a `*GapError` naming the range it lost.
- **A cursor below the replay window reports the evicted range as a gap**
  running forward from the cursor (with no replay window at all, from the
  cursor to the head).
- **A cursor AHEAD of the head is a timeline reset**: the gap reports
  `LastGood` 0, the stale cursor as its `Dropped` count and the timeline's next
  sequence as a non-zero `Next` — so resubscribing from `LastGood`
  replays the new timeline from its start. It is delivered **immediately on
  subscribe**, not on the next publish.
- **A producer that finishes while a subscriber is behind reports the drops as
  the stream ends**: `GapError.Next` zero and a zero-value item.
  Cancelling gets no such gap.
- **The zero item beside an end gap (`Next` zero) is not an event**; a consumer that
  forwards items onward skips it.
- **Sequence numbers are monotonic and assigned atomically with delivery**, so
  a subscriber never observes a higher number before a lower one, under
  concurrent publishers included.
- **A subscriber's replay backlog precedes anything published after it
  attached.** Registration and backlog delivery are one atomic step.
- **`Close` means "nothing more will be published"**, not "discard what you
  have": buffered items are still delivered, and a publish already accepted is
  waited for rather than lost.

— see [decisions §5.55](../explanation/decisions.md)

---

### 2.11b Run control

`Run` returns a `*RunControl` alongside the stream, safe to use from another
goroutine, including before ranging begins. It is stop + injection + pending,
nothing more: a host renders progress from the stream's own events. Beyond
`StopAfterTurn`, three **injection methods** feed one arrival-ordered queue:

| | Consumed at | Extends a finishing run |
|---|---|---|
| `Steer` | the save point, or the final output | yes — it is "change course" |
| `NextTurn` | the save point only | no — it rides along with a turn the run was taking anyway |
| `FollowUp` | the final output | yes — the exchange lands, then the next one starts |

- **One queue, arrival order, across kinds.** The kinds are consumption
  filters, not separate queues.
- **Delivery is transactional.** Taking input moves it in flight; it counts as
  delivered once it lands in a persisted turn, in a serialized `RunState`'s
  item log, or — with no session — in an attempt that completed. A failed or
  abandoned attempt rolls its take back into the queue at its arrival
  position. A commit fires only against a home that holds the take: a session
  write that persisted PAST it, or a persist that succeeded at an interruption.
- **`RunState.PendingInput` seeds a resumed control once, before `ResumeRun`
  returns it** — never lazily when ranging begins.
- **A resume can keep the control it paused under.** `ResumeRunWith(ctx, state,
  opts, ctrl)` continues on the control `Run` returned and carries its live
  queue as is, never reseeded; `ResumeRun` mints a fresh control and seeds it
  ([§5.45](../explanation/decisions.md#545-a-middleware-resumes-under-the-callers-control)).
- **`RunControl` is a concrete type**: a host holds one, never implements
  one. Its zero value is an empty control.
- **A nil control to `ResumeRunWith` resumes as `ResumeRun` does**, on a fresh
  control seeded from the state — see decisions §5.103.
- **A follow-up continues the same run**: one trace, one usage total, one
  session.
- **Injected input becomes a run item** with `Source{Type: SourceUser}` after
  passing the input guardrails ([§2.6](#26-guardrails)), treated downstream
  exactly like the input the run started with. On the stream its item is an
  `ItemInjectedInput`; `ItemUnknown` stays reserved for what the SDK does not
  model.
- **A tripped injection is consumed**: the run fails with the tripwire, whose
  `Result.Checked` holds the refused input; none of it is persisted, and an
  answer reached before it is.
- **Nothing is silently dropped.** `Pending()` reports what a run did not
  consume.
- **A caller's stop outranks a late steer or follow-up**: the run ends at its
  final output and the input stays in `Pending()`.
- **A stop that arrives after the save point drained** leaves the drained
  input persisted with the turn, unanswered.
- **Queued input survives an interruption** on `RunState.PendingInput`, across
  serialization ([§2.1](#21-the-run-loop)). The wire shape is three lists and
  does not record cross-kind arrival order — an accepted loss at the pause
  boundary.

### 2.11e Span coverage

- **Typed spans cover**: agent, generation, function, handoff, guardrail,
  compaction, model retry, MCP, sandbox.
- **Ids are OTel-width and each agent's tenure is a root span**: a trace id is
  32 hex characters, a span id 16, and an N-handoff run has N+1 root spans.
- **A retry span is a zero-duration marker**, not a wrapper: it records THAT
  an attempt failed, after the fact.
- **The current parent span travels on the `context.Context`** — the only
  channel a `Model` decorator, an MCP client or a sandbox backend receives.
- **`StartSpanFrom` returns a usable no-op handle without a trace**, so an
  instrumented call site never branches.
- **A finished span belongs to the processor.** `Set` and `SetError` after
  `Finish` are ignored, under the same lock the annotations take, so
  annotating from another goroutine is safe and simply drops. Writing through
  the exported `Span` field bypasses this and races, as mutating a `Trace`
  after `StartTrace` does.
- **A `Tracer` never flushes or closes its `Processor`**: the interface is the
  four lifecycle callbacks, and a buffering processor's flush and shutdown
  (`BatchProcessor.ForceFlush`, `Shutdown`) are called by whoever built it.
- **A dropped span is announced through `BatchProcessorOptions.OnDrop`**; the
  processor's queue is bounded, and the SDK never writes to `slog.Default()`
  ([§2.11c](#211c-logging)). `Dropped()` remains the cumulative counter.
- **The runner installs the generation span as parent for the model call**
  (retries nest under it) **and the function span for a tool invocation** (MCP
  and sandbox work nests under the call that caused it).
- **A span carries the id that joins it to what it produced**: `call_id` on a
  function span, `response_id` on a generation span, recorded whether or not
  sensitive data is.
- **A generation span records the provider's verdict**: `status`,
  `incomplete_reason`, `request_id` and `model_used` (the model the provider
  says answered), ungated like `response_id`.
- **Usage details are recorded only when reported**: `cached_tokens`,
  `cache_write_tokens`, `reasoning_tokens`; an absent key means none.
- **A call a `FallbackModel` answered with a later backend records
  `fallback_index`** on the generation span.
- **A streamed call that fails mid-message keeps what it produced**: the items
  that completed as `output`, the text in flight as `partial_text`, gated
  like output.
- **An agent span records how its tenure ended**: `ended_by` is
  `final_output`, `handoff`, `interruption` (with `pending_tools`) or `stop`;
  a final output on the turn a stop was asked for adds `stopped_early`.
- **A handoff span names its target** in `to_agent`; the call's arguments are
  its `input`, gated like a function span's.
- **A guardrail span records its verdicts** in `guardrails` — each guardrail
  consulted with its `action`: `allow`, `replace`, `trip`.
- **The tool stages get guardrail spans of their own** — `guardrail:tool_input`,
  `guardrail:tool_output` — beside the function span, under the agent span.
- **Sandbox is instrumented at the tool layer**, not per backend.

### 2.11d Diagnostics

A `Diagnostic` records trouble a run went through **and survived**: retries, a
fallback to a slower model, a compaction pass that gave up, a recovered tool
panic, a tool timeout converted into model-visible output.

- **They land on `RunResult.Diagnostics`** (on a failed run, through
  `RunError.Result`) **and on `session.Entry.Diagnostics`.**
- **Each is attached to the turn it happened in**, on that batch's last entry.
- **The sink travels on the `context.Context`**, like the span parent
  ([§2.11e](#211e-span-coverage)); `RecordDiagnostic` is a no-op without a
  sink.
- **`DiagnosticType` is an open vocabulary**: an unknown type is displayed
  generically, never rejected.

### 2.11c Logging

- **Off by default.** `LogConfig.Logger` is nil unless a caller sets it; the
  SDK never writes to `slog.Default()` on its own.
- **Sensitive data is a second, separate opt-in.** Attributes carrying
  conversation content are dropped unless `SensitiveData` is set; the record
  still appears without them. Outside that filter a `Sensitive` attribute
  renders as a redaction marker — its `LogValue` never reveals the value.
- **Every record carries `component`.**
- **The logger's handler sets the level floor.** Most of what the SDK says is
  `Debug`; there is no `Level` override field.
- **Logging and tracing are configured separately**, their sensitive-data
  switches included.

### 2.12 Middleware

`RunOptions.Middlewares` wraps a whole run, **outermost first**. A middleware
may edit the input and options, call `next` zero or more times, and replace or
suppress events — retrying, re-running with feedback, resuming from an
interruption.

**What is not middleware:** handoffs (they change which agent the state
machine is in), guardrails (they race the model call and can cancel it),
session persistence (a boundary only the loop knows,
[§2.5](#25-session-persistence-boundaries)), tracing (spans nest with the
loop's structure), `ExecOptions.ErrorHandlers` (needs the run's in-flight items
and the loop's completion path), `ModelOptions.InputFilter` (per turn, not per
run).

- **A middleware must not swallow the stream** — three clauses:
  1. Every event other than `RunCompletedEvent` flows through as it happens.
  2. `RunCompletedEvent` appears exactly once, last, on a run that ends without
     error and never on one that errors; a re-entering middleware holds back
     each attempt's and emits one for the attempt it accepts.
  3. Once the consumer stops ranging, nothing more is yielded, not even an error.
- **Order is behavior.** A middleware that resolves one attempt (an approval
  pause) sits inside one that decides whether to make another (an evaluator
  loop, a retry).
- **A stop the caller asked for is visible on the result**
  (`RunResult.StoppedEarly`), wherever the run ends — the turn boundary that
  saw it, or a final output reached on that same turn. It answers "did the
  caller stop this", not where; the stop is never cleared.
- **`Loop` passes a paused run through**: a result with `Interruptions` is
  returned unevaluated; resolving the pause is the caller's or an inner
  middleware's.
- **A middleware that resumes strips `Middlewares` first**: the chain is
  already unwound.
- **A middleware that resumes keeps the caller's control**: `RunInput.Control`
  is the handle `Run` returned, and an in-chain resume goes through
  `ResumeRunWith` with it
  ([§5.45](../explanation/decisions.md#545-a-middleware-resumes-under-the-callers-control)).
- **The session is the memory, not the input.** A re-entering middleware never
  re-sends what the session already holds
  ([§5.44](../explanation/decisions.md#544-middleware-and-sessions-the-session-is-the-memory-not-the-input)).
- **`Loop` carries only the evaluator's feedback when a `Session` is attached**
  (the whole attempt otherwise).
- **The public `ResumeRun` applies `opts.Middlewares` exactly as `Run` does.**
  The paused state's agent and input are already decided; a middleware's edits
  to those fields do not apply on resume.

**The workflow middleware (`Plan`)** rewrites the ENTRY agent only; handoff
targets keep their own toolset.

- **Plan gates by DENYING, not hiding.** While planning, a tool outside the
  read-only set stays in the model's toolset and answers a call with a refusal
  naming `submit_plan` — a normal tool OUTPUT, never an error. MCP tools are
  gated the same way, per turn.
- **Handoffs ARE hidden while planning** (`Handoff.IsEnabled`). The gate
  composes with the predicate it wraps, so unlocking never resurrects a
  handoff the host itself disabled.
- **The unlock edits the prefix.** It removes the planning preamble from
  the system text and `submit_plan` from the tools, then restores handoffs.
- **A first-party tool's `ReadOnly` is trusted; an MCP tool's is not.** An MCP
  tool is admitted while planning only when the caller named it in
  `ReadOnlyTools` (`DefaultReadOnlyTools` when nil), never on the server's
  `readOnlyHint` alone. Nothing checks that a read-only tool behaves.
- **The read-only set is an exported predicate.** `Plan.ReadOnlySet().Admits`
  is the one answer to "usable while planning"; a host that asks before
  changes asks exactly the tools plan mode denies.
- **The refusal outranks approval.** A gated call needs NO approval while
  planning — not the tool's own predicate, and not the agent's `ApproveTools`
  listing, which `Apply` translates into per-tool predicates (MCP tools and
  `"*"` included) so the phase can suppress it. A read-only tool the listing
  names keeps its approval in BOTH phases.
- **`PlanPhase` is per RUN, and the unlock's scope is the host's.** `Apply`
  mints a fresh phase per run; a host wanting an approved plan to hold across
  later turns consults its own record and calls `Unlock` before the run.
- **`Plan.Apply` is safe to call unconditionally.** An unlocked phase gates no
  tool, offers no `submit_plan` and emits no preamble, so the same agent is
  rebuilt for a durable resume.
- **The plan review is an ordinary approval pause.** `submit_plan` is always
  approval-gated; approving unlocks and the SAME run continues, rejecting feeds
  the message back and planning continues.
- **The rewrite is exported as `Apply`**, so a durable-resume host rebuilds
  WITH the plan tools; `Plan.Apply` returns the run's `*PlanPhase`, and
  `Unlock` starts a rebuilt run in the executing phase.
- **A durable-resume host persists the UNLOCK, and persisting it is the
  unlock's precondition.** `PlanPhase.OnUnlock` fires once, when the approved
  `submit_plan` executes; its error fails the unlock and the phase stays
  planning (a submit_plan tool error; the model resubmits).
- **`OnUnlock` receives the approved plan's text**, empty when the host calls
  `Unlock`.

— see [decisions §5.53](../explanation/decisions.md)

---

### 2.13 Background tasks

A task is a sub-agent that outlives the turn that started it
([tasks.md](../howto/tasks.md)).

**Identity and transitions**

- **Identity and execution are separate.** `Task.ID` is the durable entity,
  `Task.RunID` one attempt at it.
- **Finalization is a compare-and-set**: status and result in one atomic
  transition, only while the task is non-terminal. A task store is
  transactional; no file-backed one is offered.
- **Every attempt-scoped write names its attempt.** `Finalize`, `Advance`,
  `ReleaseRetryClaim`, `MarkInputRequired` and `ReclaimWorking` carry a run id
  and lose when it is not the current one. A stale approval's write is a
  silent no-op, its resolve is refused as stale and discarded, and the expiry
  reaper finalizes against the approval's OWN run id.
- **Every compare-and-set answers an unknown id with `ErrNotFound`, never
  `won=false`**: a lost transition and a missing task are different answers,
  in every store alike.
- **`input_required` is not terminal**, and a restart sweep leaves it alone.
- **A failed task can be retried in place** — `failed → working`, the only
  transition out of a terminal state, a compare-and-set that lands the new run
  id, the incremented attempt and the cleared summary and result together,
  only while failed and under the ceiling. **The ceiling is a store
  predicate.**
- **Only a failed launch releases its claim.** A run that registered and
  then failed counts as an attempt.
- **`ReleaseRetryClaim` keeps the failed launch's run id.** It restores
  `failed`, rolls the attempt back (floored at 1) and records the launch
  failure as the result.
- **A retry takes a concurrency slot** like a spawn.
- **Retryability is derived from state in hand.** `MaxAttempts` hands over the
  ceiling, and every consumer derives the offer from the status and attempt it
  already tracks. Capacity is excluded: it arrives as `ErrTaskLimit` at call
  time; a lost claim is `ErrRetryConflict`, a conflict to retry.
- **The ceiling may depend on the task.** `Config.MaxAttemptsFor` answers for
  one task, `MaxAttemptsPerTask` for the rest; a refusal by it comes before the
  claim, so no attempt is spent and nothing is reported.
- **A refusal is a sentinel, matched with `errors.Is`**: `ErrTaskLimit`,
  `ErrDepthLimit`, `ErrNotRetryable`, `ErrRetryLimit`, `ErrRetryConflict`,
  `ErrNotFound`. The limit or status behind one is in its message only.
- **A stop of a finished task is `*AlreadyFinalError`**, the one typed error:
  it carries the `Status`. — see decisions §5.105

**Multi-run jobs**

- **A task is the ONE shape of background work, and its work may span several
  runs.** A step sequence or a loop is a task whose runs are chained; the
  hidden session, stop, retry, sweep, approval pause, cap and wake-up are
  written once.
- **`Config.Continue` is asked when a run of the current attempt completes or
  fails** — only for an outcome that NAMES the run, and only while the row is
  still working on it (a row paused for an approval is not moved on). Never
  for a cancellation; an error from it, or a next run that fails to launch,
  ends the task failed.
- **A `Continuation` moves the task through `Store.Advance`**: run id and the
  host's `State` replaced in ONE compare-and-set (nil `State` keeps the
  recorded one); the same run id on both sides rewrites `State` under the CAS.
- **A `Continuation` without an `Input` ends the task**, its final `State` in
  the same `Finalize` as the ending.
- **A transition the claim does not win is finalized on the run that ended,
  failed** — `Finalize`'s own predicate then decides.
- **The chain is bounded.** `Config.MaxContinuations` further runs since the
  spawn or the last retry ([§4](#4-reference-behavior-you-can-rely-on)); a hook
  still asking at the bound ends the task failed.
- **`Task.Kind` and `Task.State` are the host's vocabulary and record, opaque
  to the SDK**; `Config.DescribeState` is how a host says where a job stands.
- **One cap governs every kind** (`MaxConcurrentPerParent`), **and one
  vocabulary for the model: four verbs** — `spawn_task`, `task_status`,
  `task_retry`, `task_stop`. A host with more kinds provides its own spawn
  tool from the public parts (`SpawnTool` / `TaskTools`, `Spawn`,
  `SpawnTarget`, `ModelHasResult`, `ToolResult`) with the kind as a parameter,
  never a fifth verb.
- **`spawn_task` names a task's agent from the spawning agent's handoff
  targets.** `agent_name` is resolved against `Agent.Handoffs` (`SpawnTarget`)
  before the host's Resolver sees it: empty or the agent's own name is the
  agent itself (the Resolver gets `""`), a target's name is that target's
  `AgentName`, and any other name is refused with the targets listed. `Spawn`
  itself resolves whatever the Resolver accepts. — see decisions §5.72

**Endings, stops and delivery**

- **The Manager REPORTS endings; it does not deliver them.** A terminal
  transition it claimed calls `Config.OnFinished`; a result the model pulled
  in-turn calls `Config.OnResultDelivered`. When a session may be interrupted,
  and holding the debt until then, is host policy.
- **A cancellation is reported as DELIVERED, not finished.**
- **The reported `*Task` is the claimed snapshot in hand**, built from the
  finalize's own values, never a re-read.
- **A durable host writes its own debt row ATOMICALLY with `Store.Finalize`**
  (and `ReleaseRetryClaim`), not from the hook; drops an undelivered debt
  inside `RetryClaim`'s transition; and writes each orphan's debt in the
  restart sweep's own transaction.
- **A paused task is claimed before the host is told to stop it**; a working
  one has its run cancelled first.
- **A stop reports what it DID**, and the four answers are not
  interchangeable. **`StopAfterTurn` is the only answer that ends the call.**
  `StopAlreadyFinished` claims nothing, writes no cancellation, and sends the
  stop round again; a stop chases **one** retry.
- **An outcome that is late is waited for; one that is lost is replaced.** The
  stop waits, briefly and boundedly, for the ending before its last pass, and
  records a cancellation only if none arrives. A host answers
  `StopAlreadyFinished` only once the run's own recording has had its chance.
- **Whether a run reported is the Manager's own knowledge, not the row's.**
  Compensation looks at the row AND whether `OnRunFinished` has spoken about
  that run.
- **Starting a run is two steps, and a terminator can land between them.** A
  stop tells the host AGAIN once the ending is unambiguously its own, and
  `Spawn`/`Retry` re-read the row after launching — if it no longer names
  their run as its live attempt, they cancel the run they started and report
  what the task actually is.
- **Only a result handed to the model counts as delivered.** This includes
  a terminal result returned by the call that started the task. A host API
  read or a tool reporting a running task leaves the wake-up pending.
- **`ModelHasResult` requires the Manager's snapshot.** The current run id,
  attempt number and terminal status must match. The JSON view of `Info`
  omits the run id and cannot acknowledge delivery.
- **`task_retry` answers every call that has task state with that state**, so
  a launch failure it reports counts as delivered.
- **The restart sweep runs BEFORE the host accepts requests**, as a separate
  call from whatever delivers; `FailOrphans` RETURNS the rows it failed. Two
  processes sharing one store keep the race.

**Sessions and safety**

- **A task row names sessions by GENERATION, not by id**
  ([§2.5e2](#25e2-the-entry-lifecycle-contract)). A store binds the parent's
  and the child's generation on write, and every by-session read compares
  them against the generation answering to that id NOW.
- **A `session.Repo` that owns both tables deletes the task TREE with the
  session**: the rows in both roles and the hidden sessions, at any depth.
  *Per backend*; the Manager deletes nothing, and a repo without a task table
  leaves the rows and child sessions to the host.
- **A task carries the configuration snapshotted at spawn** (`Task.Inherit`)
  and the run that spawned it (`Task.ParentRunID`), so the delivering turn
  runs as the agent that asked and the relationship lands on the run's traces.
- **Rollback of a half-finished spawn uses a detached context.**
- **A depth check that cannot be made refuses**: `MetaFor` reports a failed
  lookup rather than resolving it to "not a task".
- **A notification is a user-role entry** the model reads verbatim; a UI
  renders it as a card. **It closes with a line saying the reports are
  background agents', not the person's requests.**
- **A notification's task line is machine-readable and its fields come from
  untrusted text**: formatting escapes the line delimiter AND the field
  delimiter, and the retry hint is its own line. Formatting and parsing ship
  together.
- The depth, concurrency, summary, wait and attempt defaults are in
  [§4](#4-reference-behavior-you-can-rely-on).

— see [decisions §5.54 and §5.54b](../explanation/decisions.md#554-a-tasks-ending-is-claimed-not-observed)

### 2.14 The SDK reads no environment variable

Everything the SDK acts on is passed in: `RunOptions`, the `Agent`, its
`ModelSettings`, and the provider/backend constructor options.

- **The `agents` package calls no `os.Getenv`.**
  `rg 'os\.(Getenv|LookupEnv)' agents/` is the guard and must stay empty.
- **A wrapped vendor client library keeps its own env contract.** openai-go
  defaults its key from `OPENAI_API_KEY` when no `option.WithAPIKey` is
  passed; the caller opts in by constructing the provider without a key.
- **An OS-integration backend may consult the standard variables of the tool
  it drives.** The docker sandbox honors `DOCKER_HOST` and its siblings (and
  `SSH_AUTH_SOCK` for an `ssh://` daemon); the local sandbox passes `PATH`,
  `HOME` and `TMPDIR` through to the child. Each is documented on the backend
  and overridable by an explicit option.
- **Go's default transport keeps its own proxy contract.** A provider or MCP
  client built without an explicit `*http.Client` reads `HTTP_PROXY`,
  `HTTPS_PROXY` and `NO_PROXY` as `net/http` does; passing a client overrides it.
- **`Observe.IncludeSensitiveData` nil means include**
  ([§4](#4-reference-behavior-you-can-rely-on)); no variable decides it.

— see [decisions
§5.39](../explanation/decisions.md#539-the-sdk-reads-no-environment-variable-of-its-own)

### 2.15 The model adapter contract

Every `agents.Model` implementation satisfies the runner's consumption
contract, enforced by `modelkit/conformancetest`; both in-repo providers run
it.

- **Output items are canonical Responses items whose `RawJSON()` is non-empty
  wire JSON** — `agents.OutputToInput` and session persistence depend on it.
  The runner models `message` / `reasoning` / `function_call`; anything else
  rides through as an `ItemUnknown` run item.
- **The stream vocabulary is `response.*` only.** The first event is
  `response.created`; each finished item gets one `response.output_item.done`,
  in order; the terminal event is `response.completed` or
  `response.incomplete` (reason `max_output_tokens` is the one recoverable
  truncation, [§2.7e](#27e-truncated-responses)).
- **An SSE block with no `data` line is not an event**: a comment keep-alive
  (`: keep-alive`) a server sends while it prefills is skipped, not decoded.
- **A provider's HTTP error names the endpoint (no query string) and carries
  the provider's error object, or the body when it has none, in its text** —
  overflow detection ([§2.5g](#25g-context-overflow)) matches on it — and
  still unwraps to the provider SDK's error type.
- **Text streams as `response.output_text.delta`, raw reasoning text as
  `response.reasoning_text.delta`.**
- **The event names are spelled ONCE, as the exported `agents.Event*`
  constants**; the runner's classifiers, `modelkit`'s constructors, the OpenAI
  adapter's terminal-event switch and `conformancetest`'s closed set build
  from that list. `agents/stream_events_test.go` alone restates the wire
  strings by hand.
- **`response.queued` is tolerated wherever `response.created` /
  `response.in_progress` appear, but only a pass-through backend emits it**;
  `modelkit` offers no constructor for it and the conformance closed set
  leaves it out.
- **Usage is Responses semantics**: `InputTokens` is the TOTAL input count,
  cache reads and writes included; `CachedTokens` / `CacheWriteTokens` are
  informational subsets.
- **Unsupported request features fail loudly** — a `*agents.UserError` naming
  the feature (`modelkit.Reject`), never a silently dropped setting.
- **Reasoning replay is protocol-specific.** Chat replays `reasoning_content`
  only for the same provider ID, HTTP endpoint and effective request model.
  Responses omits reasoning marked for Chat or the retired Messages adapter.
- **Chat checks each attempt separately.** `WithProviderID` separates callers
  at one endpoint. The scheme, host, port and path identify the endpoint.
  Model-only markers are skipped. A response alias does not affect replay.
- **Chat item IDs are local.** Responses drops synthetic Chat IDs on
  replay while preserving `call_id` for tool results.
- **A backend that reports overflow in a success-shaped response surfaces it as
  an error carrying the overflow marker** ([§2.5g](#25g-context-overflow)).
- **A streaming-only backend is served by `NewStreamOnlyModel`.** `Respond`
  runs an internal `StreamResponse` and assembles the response from the
  terminal event with the runner's own `responseAssembler`.

**Chat Completions**

- **The constructor selects the protocol.** `openai.NewProvider` uses
  `/responses`. `openai.NewChatCompletionsProvider` uses `/chat/completions`.
  Neither infers a protocol from the URL or model name.
- **Chat uses one assistant choice.** A unique local turn groups reasoning,
  text and parallel calls even if a gateway repeats or omits its response ID.
  Handoffs use function tools and structured outputs use JSON Schema.
- **Every Chat tool call gets a turn-local ID.** Chat restores the original
  wire ID on the call and result, even after a history filter or handoff.
  Duplicate IDs within a choice fail. Orphan results stay out of the request.
- **Tool outputs follow their assistant message.** When Responses interleaves
  calls and messages, Chat pairs each result within the contiguous exchange.
  Tool result compaction retains the assistant prose from mixed turns.
- **A Chat turn stays together.** At run start a history limit drops a
  partially retained turn. During a run the latest turn and its results
  survive a compaction split even when they exceed that limit.
- **User messages accept text, images by URL and files by ID or data.**
  Unsupported items and non-text tool results fail with `*agents.UserError`.
- **`openai.ChatCompletionsCapabilities` lists unsupported settings.**
  These include server-side conversation chaining and reasoning summaries.
  `ModelRequest.UsePreviousResponseID` flags chaining from the first request.
- **The output limit is exclusive.** Setting both `MaxTokens` and
  `ExtraBody["max_completion_tokens"]` fails with `*agents.UserError`.
- **A `length` finish is an output truncation** on both blocking and
  streaming paths ([§2.7e](#27e-truncated-responses)).
- **An explicit refusal replaces the choice's other output.** The final
  items contain one refusal message and no executable calls.
- **Streaming requires a finish reason.** Tool calls follow index order
  even when their first fragments arrive out of order. Metadata and filter
  annotations alone do not start a choice or reopen a finished one.
- **A stream has one completion ID.** Conflicting nonempty IDs on choice
  or usage chunks fail. Tool names accumulate until arguments or finish.
  Changing a name after its announcement fails.
- **The adapter reads trailing usage.** A missing usage block counts as
  zero requests on both paths. A reported all-zero block counts as one.
- **The runner checks cancellation before tool execution.** A buffered
  finish cannot authorize a cancelled call. Named SSE errors and HTTP 200
  JSON error bodies preserve the provider's context overflow signal.
- **A transport failure after a valid finish preserves the output.** Explicit
  provider errors, malformed frames and cancellation still fail. EOF before
  a finish is a truncated stream ([§2.7e](#27e-truncated-responses)).

See [decisions §5.10](../explanation/decisions.md#510-non-responses-backends-adapt-at-the-model-boundary),
[§5.15](../explanation/decisions.md#515-streaming-only-backends-adapt-with-a-model-decorator),
[§5.142](../explanation/decisions.md#5142-chat-completions-is-an-explicit-adapter),
[§5.144](../explanation/decisions.md#5144-chat-turns-have-local-identities),
[§5.146](../explanation/decisions.md#5146-a-chat-finish-closes-the-choice),
[§5.147](../explanation/decisions.md#5147-chat-reasoning-belongs-to-one-destination)
and [Chat Completions](../howto/models.md#chat-completions).

### 2.16 MCP client: shared connections and retry

An MCP session is shared by everyone configured with that server — several
runs, their background tasks, other conversations.

- **A request on a shared connection rides the connection's context, not the
  caller's.** A caller's cancellation is honored by returning from the wait;
  the request itself is not cancelled, and its late answer is dropped.
- **An in-flight request is bounded by the connection's lifetime (`Close`)
  and a request ceiling of 30 minutes.**
- **A resource shared between runs is never handed a single run's
  cancellation.**
- **A dead connection repairs itself in place** when given
  `mcp.Options.Redial`, so every holder of that server recovers. Without
  `Redial` the failure is reported, not repaired.
- **A death is noticed as it happens** — the connection is watched — **and
  healing is throttled**: the cooldown starts at 3s and doubles, capped at
  5min, while connections die within a minute of being healed. A heal the
  throttle skipped is retried once after the cooldown; a `tools/list` that
  finds the line dead inside a base-length cooldown waits it out and asks
  once more before reporting the death.
- **No caller waits for a heal past its own context.** The dial runs on the
  connection's context and finishes for whoever asks next; a `tools/call`
  that finds the line dead starts the heal and reports, never waits.
- **A death, a redial and a redial's failure are logged on `Options.Logger`**
  (`component=mcp`, the server's name as `mcp`); nil is silent.
- **The handshake speaks the go-sdk's latest protocol version unless
  `Options.ProtocolVersion` pins one** of `ProtocolVersions()`; any other
  value is refused at connect — see decisions §5.90.
- **The redial repeats only idempotent work.** `tools/list` is re-issued on the
  fresh session; a failed tool CALL is reported to the model, never retried by
  the redial.
- **`MaxRetryAttempts` retries on transport failure only.** An answer the
  server SENT — JSON-RPC parse error, invalid request, unknown method, invalid
  params — is not retried, nor is a call made after `Close`; the transport's
  own "rejected" is retried only when a failed dial is behind it.
- **A `tools/call` is retried only when it never left**: the dial failed. Any
  other failure may have run the tool and is reported to the model instead;
  `tools/list` retries every transport failure. Each attempt reloads the session.
- **The delay doubles per attempt, capped at 30s, jittered into `[d/2, d]`.**
  `-1` means one attempt every 30s until the caller's context ends.
- **The MCP client does not share the model layer's `RetryPolicy`**; the
  timing matches, the classification does not.

Model-side retry, the counterpart rule:

- **`agents.NewRetryModel` owns model retries.** Both constructors in
  `models/openai` disable transport retries with `WithMaxRetries(0)`.
  An explicit `option.WithMaxRetries` overrides this default.
- **A `Retry-After` longer than `MaxDelay` ends the retries**, returning that
  attempt's wrapped error rather than clamping to the cap and trying again.
- **`modelkit.RetryableError` is the classifier the adapters share**:
  `context.Canceled` never retries, `DeadlineExceeded` does; an exact
  `X-Should-Retry` outranks the status, else 408, 409, 429 and 5xx retry; an
  unrecognized error retries only as a `net.Error` or `io.ErrUnexpectedEOF`.
- **`agents.DefaultRetryIf` retries everything but cancellation and deadline
  expiry** — the coarser SDK-level default.
- **A run's deadline is the caller's `ctx`; an attempt's is
  `RetryPolicy.AttemptTimeout`** — a blocking call wholly, a stream until its
  first output event — and `IdleTimeout` bounds the silence between a stream's events.
- **An attempt the policy's clock ended is retried, whatever `RetryIf` says**,
  its error wrapping `ErrAttemptTimeout` or `ErrIdleTimeout` and neither
  `context.Canceled` nor `DeadlineExceeded`; a committed stream ends with it.
- **A stateful request fails closed on an ambiguous failure.** With
  `PreviousResponseID` or `ConversationID` set, an attempt is retried only when
  the server answered it or the dial failed — never after a timeout or a severed connection.

— see decisions
[§5.20](../explanation/decisions.md#520-a-shared-connection-is-not-a-callers-to-cancel),
[§5.21](../explanation/decisions.md#521-a-dead-shared-connection-repairs-itself-and-the-redial-never-repeats-a-tool-call),
[§5.21b](../explanation/decisions.md#521b-an-mcp-retry-waits-on-the-transport-never-on-an-answer),
[§5.22](../explanation/decisions.md#522-retry-policy-lives-in-one-layer),
[§5.83](../explanation/decisions.md#583-a-stateful-request-is-not-replayed-into-the-dark-and-an-attempt-has-its-own-clock)

---

## 4. Reference behavior you can rely on

Defaults that callers may depend on:

| Setting | Default | Note |
|---|---|---|
| Model selection | No built-in model | Set `Agent.Model` or `WithDefaultModel` on the provider |
| Chat Completions provider ID | Empty | The SDK uses the endpoint until `WithProviderID` adds a stable identity. |
| Chat Completions streaming usage | Requested | `stream_options.include_usage` is true. |
| Chat Completions output limit | Unset | `MaxTokens` sends `max_tokens`. For `max_completion_tokens`, use [`ExtraBody`](../howto/models.md#what-the-adapter-translates) alone. |
| `MaxTurns` | 10 | `MaxTurnsUnlimited` (-1) disables it |
| Strict schemas | on | `NewToolNonStrict` / `OutputTypeNonStrict` build the relaxed schema, advertised schema and local validation together; a schema given as data fails its constructor ([§5.11](../explanation/decisions.md#511-construction-errors-split-by-data-provenance)) |
| Handoff input schemas | strict | Always; an `InputJSONSchema` must be strict-shaped |
| Tool errors | fed back to the model | `DefaultToolErrorFunction`; set the field to `nil` to make them fatal |
| Tool concurrency | unlimited | Bound with `MaxToolConcurrency` |
| `ToolLoop.MaxRepeatedCalls` | 3 | Times one call returned the same output in a run; a negative value disables it ([§2.7d](#27d-tool-loop-safety-valves)) |
| `ToolLoop.MaxConsecutiveFailedTurns` | 3 | Turns in which every tool call failed to run; a negative value disables it ([§2.7d](#27d-tool-loop-safety-valves)) |
| Tool-loop trip | notice, then a closing turn | `ToolLoop.Abort` makes the first trip a `*ToolLoopError` ([§2.7d](#27d-tool-loop-safety-valves)) |
| `toolLoopWindow` | 3 tool turns | How long a repeat's count and a notice stay live ([§2.7d](#27d-tool-loop-safety-valves)) |
| `Overflow.MaxRetries` | 0 | An overflow is reported, never retried, unless set ([§2.5g](#25g-context-overflow)) |
| Background tasks | depth 1, 6 concurrent per parent, 300-rune summaries, 120s `task_status` wait, 3 attempts, 50 continuations | `tasks.DefaultMaxDepth`, `DefaultMaxConcurrentPerParent`, `DefaultSummaryLimit`, `DefaultMaxStatusWait`, `DefaultMaxAttemptsPerTask`, `DefaultMaxContinuations` ([§2.13](#213-background-tasks)) |
| `ToolOutputLimit` | 64 KiB per text part | `DefaultToolOutputLimit`; `-1` disables; applies to every tool, a sandbox tool's own cap included ([§2.7b](#27b-tool-results)) |
| Input guardrails | concurrent with the model call | `Blocking: true` makes one a gate; injected input always blocking |
| Session persistence | after each turn | Final turn is written after output guardrails pass |
| `Plan.ReadOnlyTools` | `read_file`, `list_files`, `task_status` | `DefaultReadOnlyTools`, when the field is nil; a tool declaring `Tool.ReadOnly` is admitted beside them |
| Run state registry key | `Agent.Name` | `MarshalJSONWithAgentKeys(nil)` matches `MarshalJSON`. Use [stable keys](../howto/human_in_the_loop.md#agents-with-the-same-name) for duplicate names. |
| `RunResult.Usage` / `RunState.Usage` | detached snapshot | Never the live accumulator; read without synchronization. Mid-run, `RunContext.Usage` is live — read it via `Snapshot()` |
| Budget notice | off | `ContextBudget{Window, WindowFor, Occupied}.InputFilter()` appends `Context budget: about N of W tokens in use (P% left).` as the last input item ([§2.5i](#25i-the-model-manages-its-own-context)) |
| History tools | 20 hits, 2,000-character excerpts, 20,000-character reads, 1,000-character queries | `history.MaxLimit`, `ExcerptChars`, `MaxReadChars`, `MaxQueryChars`; a case-insensitive literal substring, newest first, no ranking ([§2.5i](#25i-the-model-manages-its-own-context)) |
| Memory tools | 1,000,000 bytes per file, 100 files per scope, 200 characters per relative path. `ScopeSpec` can set other file and count limits or lower the root `MEMORY.md` limit via `MaxIndexBytes` | `memory.DefaultMaxBytes`, `DefaultMaxKeys`, `MaxKeyChars` ([§2.5i](#25i-the-model-manages-its-own-context)) |
| Memory reads | 20,000 characters per file read. Literal search ignores case by default, with up to 1,000 query characters, 20 files, 10 matching lines per file and 500 characters per matching line | `memory.MaxReadChars`, `MaxQueryChars`, `MaxSearchFiles`, `MaxSearchMatches`, `MaxMatchChars` |

---

## 6. Open questions

### 6.1 What a v1.0.0 promise means while openai-go's major can move

§5.5 makes the Responses wire types the canonical format, and §5.5b accepts
that they therefore appear in nearly every exported signature by way of
`InputItem` and friends. **The move to `openai-go` v4 changes the identity
of those types.** Downstream packages that pass SDK types across this boundary
must update their own imports to v4. Even a minor release can retype a field,
as §5.5b records.

That is survivable before v1.0.0, where §5.8 allows breaking minors. After it,
a v1 that promises compatibility is implicitly promising `openai-go/v4`. Three
answers, none chosen yet:

- **Take the bump as agents-go v2.** Honest, and expensive for an ecosystem
  that has to move in lockstep with a dependency's schedule.
- **Fork the item types.** Buys independence at exactly the cost §5.5b
  declined: a conversion layer chasing every Responses API addition forever.
- **Stay on v4 for the life of v1.** Cheapest until a provider feature only
  the new major exposes.

Whichever is taken, it belongs in §5 before v1.0.0 is tagged.

### 6.3 Token and deadline budgets

Whether a run carries a token budget or a deadline of its own. Two answers,
neither chosen:

- **`RunOptions` gains token and deadline budgets**, beside `MaxTurns`.
- **It does not.** A run's deadline is the caller's `ctx`; a token stop is
  `ShouldStopAfterTurn` summing each turn's `TurnResult.Response.Usage`.

Decided: a per-attempt deadline belongs to the retry layer —
`RetryPolicy.AttemptTimeout` (§2.16). Open: a token budget and a deadline for
the whole run.

The one consumer today, the workbench's workflow budget, counts across runs
and checks between steps.

When a new case comes up that this document does not answer, add it here with
the options under consideration.

---

## 7. Change rules

1. Any PR that changes behavior described here **must update this document in
   the same change**.
2. An entry is bullets of invariants, ≤3 lines each; a sentence that explains
   *why* is evicted to [decisions](../explanation/decisions.md). Rationale
   never lives here.
3. A new §6 entry does not need an immediate answer, but the PR that implements
   it must move it out of §6 first.
4. A decision — the reasoning, not the resulting behavior — is recorded in
   [design decisions](../explanation/decisions.md) under a new §5 number.
   Numbers are never reused: code comments cite them as `decisions §5.29`.
5. Upstream changes are tracked in [upstream_watch.md](../explanation/upstream_watch.md) with
   **no obligation to match**.
6. Users migrating from the Python SDK: see
   [migration_from_python.md](../explanation/migration_from_python.md).
