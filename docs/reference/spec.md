# Design Spec

For a first run, use the [quickstart](../tutorial/quickstart.md). For a
specific setting, see [defaults](#4-reference-behavior-you-can-rely-on).

## 1. Scope

### 1.1 What this is

This spec defines the Go SDK's behavior. The runner uses Responses items
with both OpenAI Responses and Chat Completions. See [scope](../explanation/scope.md#12-non-goals)
for exclusions and [design decisions](../explanation/decisions.md) for rationale.

## 2. Core invariants

| Question | Where to look |
|---|---|
| How does a run end? | [Entry points](#20-entry-points) · [Final output](#23-deciding-the-final-output) · [Early stops](#23c-stopping-early) · [Errors](#210-errors-and-recovery) |
| Which calls run, and in what order? | [Tool order](#22-ordering-within-a-turn) · [Approval](#approval) · [Resume](#resuming-a-paused-run) · [Handoffs](#24-handoffs) |
| What gets saved? | [Items](#21b-items) · [Session writes](#25-session-persistence-boundaries) · [Branches](#25d-sessions-are-trees) · [Crash recovery](#25h-crash-recovery) |
| What does the model see next? | [Turn input](#23b-turn-snapshots) · [Compaction](#25f-compaction) · [Overflow](#25g-context-overflow) · [History](#budget-and-history) · [Memory](#memory) · [Reset](#context-resets) |
| How are tools constrained? | [Guardrails](#26-guardrails) · [Results](#27b-tool-results) · [Loops](#27d-tool-loop-safety-valves) · [Truncation](#27e-truncated-responses) · [Schemas](#27h-schema-validation) |
| How do sandbox commands work? | [Shells](#27k-persistent-shells) · [Files](#27t-sandbox-file-tools-share-execs-path-view) · [Output limits](#27v-exec-output-past-the-cap) · [Background commands](#27w-background-commands) |
| How do I monitor or steer a run? | [Events](#211-event-fan-out) · [Run control](#211b-run-control) · [Usage](#27f-usage-attribution) · [Traces](#211e-span-coverage) · [Diagnostics](#211d-diagnostics) · [Logging](#211c-logging) |
| How do runs interact? | [Nested agents](#28-nested-agent-as-tool-attribution) · [Middleware](#212-middleware) · [Background tasks](#213-background-tasks) |
| What must an integration support? | [Storage](#25e2-the-entry-lifecycle-contract) · [Environment](#214-the-sdk-reads-no-environment-variable) · [Models](#215-the-model-adapter-contract) · [MCP](#216-mcp-client-shared-connections-and-retry) · [Model retries](#model-retries) |

### 2.0 Entry points

| Start | Resume | Result |
|---|---|---|
| `Run` | `ResumeRun` | `(RunStream, *RunControl)` with streaming model calls |
| `RunSync` | `ResumeRunSync` | `(*RunResult, error)` with blocking model calls |

- Both use the same loop. Only the consumer's goroutine advances and yields
  the stream. A second iteration yields `*UserError`.
- Breaking the loop cancels the model, tools and concurrent guardrails.
  Results from tools that ignore cancellation are discarded.
- Success yields one `RunCompletedEvent`. Failure yields a terminal error
  instead. The trace and all spans close before either event, or on early exit.

### 2.0b Option grouping

- [`RunOptions`](../howto/running_agents.md#run-options) groups `Model`,
  `Conversation`, `Exec`, `Compaction`, `Observe` and `Log`. `Guardrails`,
  `Middlewares` and `Context` apply to the whole run.
- Choose at most one of `Conversation.Session`, `UsePreviousResponseID`
  and `ConversationID`. Combining them returns `*UserError`.

### 2.1 The run loop

A turn covers one model call and its effects. The runner handles
[tool calls and handoffs](#22-ordering-within-a-turn) before deciding
[final output](#23-deciding-the-final-output).

- Before each turn the runner checks for a caller stop, then `MaxTurns`,
  then cancellation. The first turn of a run or resume skips the stop check.
- Exceeding the budget raises `*MaxTurnsError` unless a
  [handler recovers it](#210-errors-and-recovery).
- A pause returns `RunResult.Interruptions` and `State`. A failure inside
  the loop returns partial progress in `*RunError`.

#### Resuming a paused run

Resume reuses the interrupted response. It neither repeats the model call
nor advances the restored server cursor a second time. Logs and trace
names mark the run as resumed.

| Saved state | What survives a JSON round trip |
|---|---|
| Progress | Pending input, server cursor, [context reset and fresh-context flags](#context-resets) |
| `SessionItems` | The full append-only log returned as `RunResult.NewItems` |
| `GeneratedItems` | The suffix still visible to the model. A handoff filter or recompaction folds earlier items into input and restarts the suffix. |
| `RawResponses` | Output, usage, response ID, status and incomplete reason. `RequestID` and `Model` are empty on restored responses. |
| `Extra` | Opaque host data. For durability between pauses the host writes it separately, e.g. in [`PlanPhase.OnUnlock`](#plan-mode). |

- Supply run options again. `RunStateFromJSON` must resolve every agent,
  including those on items and nested interruptions. A missing agent
  returns `*UserError`.
- [Custom registry keys](../howto/human_in_the_loop.md#agents-with-the-same-name)
  affect saved references only. `MarshalJSONWithAgentKeys` rejects nil agents,
  empty or duplicate keys and incomplete mappings with `*UserError`.
- `RunStateVersionSupported` and `RunStateFromJSON` accept the current major
  from `runStateOldestDecodableMinor` through `RunStateSchemaVersion`.
  Otherwise decoding returns `*UserError` explaining the version mismatch.
- A minor version can add fields. Replacing or reinterpreting a field
  [raises the minimum readable version](../explanation/decisions.md#518-runstate-compatibility-across-versions)
  to that minor.

### 2.1b Items

- Switch on `RunItem.Kind`. Treat unfamiliar kinds as opaque.
  `Display()` is optional. `Source` identifies the producer, with zero
  meaning the model.
- Restored items keep `Source`, `RawInput` and display data. `Raw` and
  the tool's native `Output` are nil.
- `UnmarshalInputItem` accepts unknown types and rejects missing `type`.
  `ItemUnknown` preserves output bytes for Responses replay.
  [Chat Completions](#215-the-model-adapter-contract) rejects unsupported items.

| Input sent back to the model | Normalization |
|---|---|
| Tool calls | Drop dangling calls. Keep calls without `call_id`. |
| Reasoning | Drop trailing reasoning without a following item. `ReasoningItemIDOmit` removes only the outgoing ID, preserved by default. |
| Assistant messages | Strip `logprobs` from content parts. Keep ID, status, text and annotations. |

### 2.2 Ordering within a turn

An unknown tool normally fails the turn with `*ModelBehaviorError` before
execution. With `ToolNotFoundReturnToModel`, step 5 inserts `Tool 'X' not found.`
These rules also apply to [truncated responses](#27e-truncated-responses).

| Step | Condition | Outcome |
|---|---|---|
| 2 | Resuming | Skip completed call IDs, including unknown tools. Each keeps its original result. |
| 3–4 | Any call still awaits approval after [input checks](#26-guardrails) | Pause the entire batch before any tool executes. |
| 5 | Calls are resolved | Run approved tools concurrently up to `MaxToolConcurrency`. Merge outputs, rejections, truncation refusals and unknown-tool errors in call order. |
| 6 | A nested agent pauses | Pause the parent. Keep completed siblings' outputs and withhold the interrupted call's result. |
| 7 | No nested pause | Apply [tool-loop checks](#27d-tool-loop-safety-valves) to the merged results, including unknown calls. |
| 8 | Any handoff | Honor the first after tools finish, skipping final-output checks. |
| 9 | No handoff | Check [tool termination](#23c-stopping-early), then [final output](#23-deciding-the-final-output). |

[Step 1](../explanation/decisions.md#5111-hooks-cannot-replace-a-turn-snapshot) is retired.

- Report the first non-cancellation failure in call order, regardless of
  completion order. Report cancellation only if all failures were cancellations.

### 2.3 Deciding the final output

Tool results go back to the model for another turn unless a handoff or
early stop intervenes. On a tool-free turn, use the last message.

| First matching condition | Result without recovery | [Recovery handler](#210-errors-and-recovery) |
|---|---|---|
| Refusal, even alongside text | `*ModelRefusalError` | `ModelRefusal` |
| Plain text (nil `OutputType` and `OutputSchema`) | Message text or `""` | — |
| Structured output, no text | Another turn | `InvalidFinalOutput` |
| Structured output, invalid text | `*ModelBehaviorError` | `InvalidFinalOutput` |
| Valid structured output | Parsed value | — |

[Queued input](#211b-run-control) can continue the run after an answer.

### 2.3a The save point

Save the turn and its tool results before evaluating `ShouldStopAfterTurn`.

| After the save | What happens next |
|---|---|
| Hook stops the run | Return the [turn's output](#23c-stopping-early) with the current agent. |
| Handoff continues | Apply the handoff filter and switch agents. Skip compaction and queued input. |
| Same agent continues | [Compact](#25f-compaction), then take and [screen](#26-guardrails) `Steer` and `NextTurn` input unless the caller requested a stop. |

### 2.3b Turn snapshots

- `OnStart` runs before the first snapshot of a run, resume or handoff
  target. A hook error aborts the run.
- Each turn resolves its model, settings, instructions, tools, handoffs and
  output schema once before the call. The runner leaves `Agent` unchanged.
- Hooks cannot replace the snapshot or input. `ModelOptions.InputFilter`
  can edit each request after the runner builds it.

### 2.3c Stopping early

| Stop condition | Result |
|---|---|
| Every tool returns [`ToolResult.Terminate`](#27b-tool-results) | Last tool output in call order, after tool checks and before the model text cap. Output guardrails see this full result. |
| `ExecOptions.ShouldStopAfterTurn` returns true | Last message's text if nonempty, else the last tool output or `""` |
| [`RunControl.StopAfterTurn`](#211b-run-control) prevents a new turn | `StoppedEarly` is true and `FinalOutput` is nil |
| The current turn finishes with an answer after `StopAfterTurn` | `StoppedEarly` is true and `FinalOutput` contains the answer |

- When a terminating batch finishes the run, `RunResult.TerminalTools` lists
  that turn's requested tool names in call order, including duplicates.
  Other outcomes leave it nil. Read the checked answer from `FinalOutput`.
- The stop hook sees only turns that would continue. Each hook gets a
  shallow copy of `TurnResult`.
- Pass the hook again on resume. `ResumeRunWith` keeps any stop request
  on the original control.

### 2.4 Handoffs

- A handoff shares the run's session, usage and remaining turns. The
  target's `OnStart` runs next turn. An [agent tool](#28-nested-agent-as-tool-attribution)
  starts a nested run.
- The stream shows `ItemToolCall` (`IsHandoff` true), then `ItemHandoffCall`.
  Only the latter gets a handoff acknowledgement. Extra handoff calls
  receive an ignored-call result.
- `OnInvoke` selects the target when present. Otherwise use `Target`, the
  static registry reference set by `HandoffTo`. Omitting both is a `*UserError`.
- The target receives `{"assistant": <target name>}` followed by an
  identity line.
- `InputFilter` changes only the target's history. `NestHandoffHistory`
  omits reasoning even in nested summaries. Either filter with
  server-managed history returns `*UserError`.

### 2.5 Session persistence boundaries

| Input or result | What the session records |
|---|---|
| New user input | The original input is saved once before the first call's `InputFilter`, even on `Replace`. A `Blocking` check can reject it before this save. A concurrent rejection leaves it saved. |
| [Injected input](#211b-run-control) | Only input that passes screening. |
| Continuing turn | [Entries](#25b-session-entries) are saved before `ShouldStopAfterTurn` and survive any later refusal. |
| Answer ending the run | Saved only after `OnEnd` and output checks pass. `Replace` changes `FinalOutput` only. The session and `NewItems` keep the original item. |
| [Refused `ToolResult.Terminate`](../explanation/decisions.md#579-refused-turns-still-record-completed-tools) | Unless canceled, the turn is saved with a fixed notice replacing each tool output. `RunError.Result` retains the originals. |

- `ItemsPersistedEvent` confirms a save covering all items streamed so far.
  Without this event, raw responses alone cannot confirm or rule out a save.
- `safePersistBoundary` holds back each unmatched `function_call` and everything
  after it. Pending approval calls are saved with their outputs on resume.
- A [crash](#25h-crash-recovery) or failure between independently committed
  20-item batches in `openai.ConversationsSession` can leave unmatched calls.

### 2.5b Session entries

- [Entries](#25e2-the-entry-lifecycle-contract) are append-only. An item entry
  carries a Responses item, its source, display data and model call identity.
  `openai.ConversationsSession` silently drops non-item entries.
- By default the model sees items and [checkpoints](#25f-compaction).
  Annotations, terminal output and unknown kinds are skipped.
- `RunOptions.Conversation.Projectors` overrides projection by kind, except
  for updates and checkpoints.
- Display updates target an entry ID or a tool call via `TargetCallID`.
  `FoldUpdates` accepts updates before their targets and skips missing targets.
- The last update in storage order wins per field. Folding copies the shared
  `Display` and `Extra` data it merges, leaving stored entries unchanged.

### 2.5c Session layering

- `session.Storage` stores entries. The concrete `Session` projects model input.
  `session.Repo` manages [session lifecycles](#25e-session-lifecycles).
- `Cursor.AfterSeq` selects later entries. A positive `Limit` takes the oldest
  matches, a negative limit takes the newest and zero returns all.
- `ContextEntries` reads the whole log, selects the active branch, excludes
  folded entries and pages the result. `ProjectEntries` also honors exclusions
  when given unfiltered entries.
- Storage capabilities such as `CompactionAware` are optional interfaces.
  Wrappers must honor advertised capabilities or refuse before making changes.

### 2.5d Sessions are trees

- Storage assigns `ParentID` through `PrepareAppend`. `Branch` appends an
  `EntryKindLeaf` move within the session. New entries continue from its target,
  preserving abandoned branches.
- `ActiveBranchOf` returns the active branch in root-to-leaf order. The walk
  follows parents through checkpoints and stops at missing or repeated IDs.
- Consecutive entries without parents or leaf moves immediately before the root
  form a shared linear prefix. A wholly unlinked history stays in append order.
- [Hosts copying a branch](../explanation/decisions.md#5115-branching-stays-within-a-session)
  append the entries from `ActiveBranchOf` with their IDs intact.

### 2.5e Session lifecycles

- `Create` makes even empty sessions listable. A failed create releases any
  claimed name and leaves no session. Unknown IDs return `ErrNotFound` on open.
- Listings omit `Hidden` sessions unless `IncludeHidden` is set.
  `CreateOptions.ParentID` names the session served. Repos may ignore it or
  reject unknown parents with `ErrNotFound`. They never create parents.
- Backends may restrict ID formats (`RepoUnderTest.IDs`). If IDs map to the
  same storage name, open and delete must verify the original ID.
- Deletion removes the session and its entries atomically where supported.

### 2.5e2 The entry lifecycle contract

#### Identity

- Handles bind to a session at construction. Recreating an ID gives it a new
  generation. Old handles cannot read or write the replacement.
- SQL repos use `session.Ref` to address a generation. `session.NewGeneration`
  supplies the generation and `session.NewSessionID` fills omitted IDs.
- Repeated `sessions.New` calls for the same storage and ID share history
  independently of repo sessions.

#### Entry identity

- Entry IDs are opaque and unique within a session, even after removal.
  Callers read IDs from entries. Backends supporting uniqueness constraints
  reject collisions.

#### Sequence numbers

- `Seq` alone orders reads within a session. Each entry keeps one position
  across APIs. Positions increase and are never reused, even after `Clear`.
- `openai.ConversationsSession` numbers the server's results by position.
  Negative limits work normally, but `AfterSeq` is best effort.

#### The change record

- Metadata and listings share the same `UpdatedAt`. It starts at creation and
  advances on every change, including `Clear`.
- `List` returns newest first, with ties in any order. After filtering hidden
  sessions, a positive `ListOptions.Limit` caps the count.

#### What must be one step

The [SQL session store](../howto/sessions.md#sql-sessions-sqlite--postgresql)
limits each SQLite pool to one connection to serialize writes.

| Operation | Atomicity guarantee |
|---|---|
| Write | The change record advances with the write. When they cannot commit together, record failures are silent. |
| Append | Writers serialize reading the tip and appending to it. Concurrent appends cannot fork a branch. |
| Removal | Selection, decoding and removal succeed together. Unreadable records stay intact. |
| Claim or delete | Verify ownership and act atomically. Retry if another caller removed the selected row. |
| Write or delete | Deletes serialize with writes and remove the row proving existence first, if any. Writes verify existence atomically and return `session.ErrNotFound` for deleted sessions. |

#### Absence

- Only a confirmed miss counts as absence. Callers receive all lookup errors,
  including cancellation and storage failures.

### 2.5f Compaction

- The built-in compactor folds [whole groups](../explanation/decisions.md#556-compaction-keeps-related-entries-together)
  out of model input. The log stays intact, including on earlier branches.
- `RunOptions.Compaction` gives the `Compactor` the full active context for
  each pass and reset. `Conversation.HistoryLimit` applies afterward.

| Compaction point (all enabled when `Points` is zero) | Effect |
|---|---|
| `CompactBeforeRun` | Projects the session before the first model call. |
| `CompactAtSavePoint` | Rebuilds context from the saved turn and earlier history. |
| `CompactAfterRun` | After final persistence, a `CompactionCheckpointer` can append an `EntryKindCompaction`. |

- `CompactionAware` storage handles after-run compaction itself and bypasses
  the run-level compactor.
- After a pass fails, the `compaction` span records the error and the run
  continues with the original context.
- Equal results (`session.Entry.Equal`) skip rebuilding and checkpointing.
- The incremental index requires an exact prefix, including usage.
  `Checkpoint(seen)` returns nothing if the index no longer matches that pass's
  input or nothing was folded.
- Token estimates start with the latest measured usage and add newer entries.
  Subtract exclusions and add replacements only until a later call accounts for
  them. Without measurements, estimate everything.
- Checkpoints name folded entries in `ExcludedIDs` without copying history.
  `ProjectEntries` always renders live checkpoint summaries as system messages
  at the front, regardless of projector overrides.
- A `CompactionFold` places replacement items `Before` the next surviving entry
  or at the front if the anchor is missing.

### 2.5g Context overflow

- Detection requires a provider error marker such as `context_length_exceeded`
  or “prompt is too long”. HTTP 400 alone and [truncated responses](#27e-truncated-responses)
  do not qualify.
- `ExecOptions.Overflow.MaxRetries` limits retries across the run ([§4](#4-reference-behavior-you-can-rely-on)).
  These retries do not count toward `MaxTurns`.
- Resume applies its limit to the `overflow_retries` count in `RunState`.
  Missing counts mean zero. Negative counts are invalid.
- A recovery attempt records `context_overflow`. A retry rebuilds the same
  turn from the saved log after [successful compaction](../explanation/decisions.md#552-overflow-recovery-depends-on-who-compacts-history).

| Available recovery | When the runner saves the turn and retries |
|---|---|
| `CompactionAware` storage (takes precedence) | Force `RunCompaction` first. Save and retry only if total `Item` and `Payload` bytes strictly decrease within the model's history window. |
| Active `CompactAtSavePoint` compactor | Save first. Retry only if the pass changes the entries. |
| Neither | Report the overflow without writing. |

- [Normal save boundaries](#25-session-persistence-boundaries) apply. A
  [steer](#211b-run-control) counts as delivered only once saved. Write failure
  reports the overflow, records `compaction_failed` and requeues unsaved input.

### 2.5h Crash recovery

- `session.Recover` finds unmatched calls in `ContextEntries`. The
  [runner](#21b-items) omits them from model input until paired.
  Use `RunState` for deliberate pauses.
- By default recovery appends a `function_call_output` error for each unmatched
  call, warning that completion is unknown.
- `RecoveryPolicy.RetrySafe` leaves matching calls open for a possible retry.
  `RetrySafeNames(tools)` uses each tool's `RetrySafe` flag. Recovery itself
  runs no tools.

### 2.5i The model manages its own context

#### Budget and history

See [context and memory limits](#context-and-memory-limits) for defaults.

- `ContextBudget.InputFilter` appends a final system item to model input.
  Traces can show the notice. Instructions and session history stay unchanged.
- Usage is the last request's input plus output tokens, initially `Occupied`.
  The active agent's positive `WindowFor` value overrides `Window`.
- The notice is omitted if usage or window size is unknown, or if the run
  uses `UsePreviousResponseID` or `ConversationID`.
- `history_search` returns saved items on the active branch, including folded
  items, newest first. `history_read` fetches one stored item by ID. Neither
  tool sees unsaved work.
- The only required argument is `history_read`'s `id`. Omitted
  [arguments](../explanation/decisions.md#599-tool-schemas-accommodate-non-strict-models)
  take their zero values.
- Searches use `MatchesHistory`. Stores omitting folded entries from `Entries`
  must implement `session.HistorySearcher`.

#### Memory

- `memory.Tools` exposes uniquely named mounts such as `session` in
  `session/work/plan.md`. `ScopeSpec` sets write access, approval and limits.
  The `memory_view` description lists mounts and permissions once for the set.
- Relative paths reject empty, `.` and `..` components and control characters.
  Directories are implicit. File and directory names cannot collide. Legacy
  collisions resolve `a` as a file and `a/` as a directory.

| Tool | Effect |
|---|---|
| `memory_view` (`Tool.ReadOnly`) | Lists mounts at the empty path, shows two directory levels or reads numbered file lines. |
| `memory_search` (`Tool.ReadOnly`) | Finds literal text in a file or subtree. |
| `memory_write` | Replaces a file or creates it. |
| `memory_append` | Extends a file or creates it. |
| `memory_edit` | Replaces a nonempty literal occurring exactly once, counting overlaps. |
| `memory_move` | Renames a file within its mount to a vacant destination within size limits. |
| `memory_delete` | Removes a file or subtree on path boundaries. Mount roots are protected. |

- `Store.Apply` checks paths, contents, quotas and preconditions atomically.
  Conflicts leave the scope unchanged. Every write changes the file version,
  even across deletion and recreation.
- Non-nil `Change.Expected` must match `TargetVersions` at commit, including
  every descendant of a deleted directory. An empty slice requires absence.
- Session projection excludes memory. Hosts can inject notes into instructions
  or supply a bounded `memory.Snapshot` for resets.

#### Context resets

- `new_context` requests a reset after normal compaction at the turn's save
  point. If paused, `RunState` preserves the request for the resumed save
  point and retains the fresh-context flag.
- `CompactionAware` storage receives `Force` and `Reset`. Otherwise a
  `ContextResetter` resets in memory. Missing support or a missing session
  produces `context_reset_ignored`.
- The built-in reset keeps system groups and the newest user message. It
  folds previous checkpoints and replacements, leaving at most one summary.
- `new_context` refuses another reset until a message or another tool call
  ends the fresh state.

[Budget](../explanation/decisions.md#560-the-budget-travels-with-model-input) ·
[History](../explanation/decisions.md#561-models-can-retrieve-folded-history) ·
[Memory](../explanation/decisions.md#562-memory-scopes-share-one-store) ·
[Resets](../explanation/decisions.md#563-context-resets-run-at-the-save-point)

### 2.6 Guardrails

- `NewInput` contains only the submitted batch, including for steering.
  `Input` keeps the full initial run input or injected batch.
- With `RunHandoffInputGuardrails`, both fields carry the filtered target
  input. The target checks it before its first call and any overflow retries
  of that call. These checks require locally managed history.

- Both run modes use `Guardrail` checks from `RunOptions`, then the active
  agent, then the called tool for tool stages.
- Results include `Allow` decisions. `Trip` aborts the run with
  `*GuardrailTripwireError`. Errors and panics also abort the run.

| Stage | Checked input | Effect of `Replace` |
|---|---|---|
| `input` | Initial input including history, or a new injection | Replace the checked input with one user text message. See [what is saved](#25-session-persistence-boundaries). |
| `output` | Final output before persistence | `Message` becomes the final value |
| `tool_input` | Raw arguments before execution | Skip execution and return `Message` |
| `tool_output` | Tool result before feedback | Send `Message` to the model |

- Each input or output group runs concurrently. The first trip or error
  cancels the other checks. The runner reports results in declaration
  order and applies the first declared replacement.
- Tool checks run in order until a replacement or trip.
- `GuardrailPayload.ToolCallCount` at either tool stage counts every
  function call in the original response, including handoffs and unknown
  tools. The count stays the same after approval and resume.
- `PreApprovalToolInputGuardrails` also checks undecided calls that need
  approval. `Replace` skips approval and execution. A call that passes
  these checks runs them again after approval.
- `Blocking` input checks can rewrite the first request.
  Other input checks run alongside that call. Their replacements apply
  from the next turn. Injected input always waits for checks before storage.
- Replacements that require rewriting server-managed history fail with
  `*UserError`. `ModelOptions.InputFilter` changes only what the model sees.
- A trip during generation cancels the call without recording usage or
  completion. Raw events streamed before cancellation remain visible.
- Model failure cancels outstanding checks. A verdict already delivered wins.
  Cancellation of the checks never masks the model error.

### 2.7 Tools

#### Return values

The runner wraps plain values in [`ToolResult`](#27b-tool-results).
An empty result without an error succeeds.

| Tool return value | Model input |
|---|---|
| String or single text part | Verbatim text |
| `nil` | `""` |
| Images, files or multiple `ToolOutputContent` parts | Native content list |
| Other values | JSON, falling back to `fmt.Sprintf("%v")` on encoding failure |

#### Errors

- `FailureErrorFunction` formats errors and tool panics for the model.
  The default asks for valid JSON on malformed arguments.
- A nil handler aborts the run and preserves panic stacks. Panics outside
  the tool body always abort. See [failed turns](#27d-tool-loop-safety-valves).

#### Approval

- A [recorded decision](../explanation/decisions.md#574-exact-decisions-take-priority-over-standing-approvals)
  settles the call. Exact decisions win over standing decisions. Standing
  decisions match the agent and tool together. State 1.11 discards old
  unscoped grants when reading an earlier pause.
- Otherwise `NeedsApprovalFunc` overrides `NeedsApproval`. `Agent.ApproveTools`
  can require approval by name or `"*"`. One pending call
  [pauses the entire turn](#22-ordering-within-a-turn).
- A result consumes its exact decision. Reused IDs start fresh calls.
  Standing decisions persist. Resume leaves the original pause unchanged.
- A nested exact decision belongs to the paused child. A matching parent or
  sibling call needs its own decision. Use the current state's interruption,
  including after JSON restore.

### 2.7b Tool results

- Only `Content` goes to the model. `Details` populates `Display().Extra`.
  Optional `Title` and `Summary` override the display heading and description.
- `Details` must round-trip through JSON or the call fails the run.
  Empty maps become nil.
- `Usage` records the tool's own [model calls](#27f-usage-attribution).
  `Terminate` requests an [early stop](#23c-stopping-early).
- `IsError` marks a failure for display. The model still gets the content.
  Handled errors set this flag automatically.
- After tool checks, `ExecOptions.ToolOutputLimit` caps each model-facing text part,
  keeping both ends around `[omitted N bytes]`. Negative values disable
  the cap. Images and files pass through.
- For native lists, live and stored `Display().Output` contain the same
  Responses JSON (`input_text`, `input_image`, `input_file`).

### 2.7c Tool capabilities are fields

- The runner reads [`*Tool` fields](../explanation/decisions.md#54-tools-are-concrete-structs)
  directly. A [copy](../howto/tools.md) shares the schema and validator.
  Treat the schema as immutable.
- A copy keeps the model's tool definition until you change `Name`,
  `Description`, `ParamsJSONSchema` or `Strict`.
- Append to `Guardrails` to preserve existing checks. Save hooks such as
  `IsEnabled` before wrapping them. Assigning a hook replaces it.

### 2.7d Tool-loop safety valves

- `ToolLoop.MaxRepeatedCalls` counts identical results for the same tool and
  parsed JSON arguments. The count resets after `toolLoopWindow` tool turns
  without a match. Each match at or above the limit trips the check.
- `ToolLoop.MaxConsecutiveFailedTurns` counts turns where every call failed,
  whether through an error, panic, timeout, unknown tool or
  [truncation](#27e-truncated-responses).
- A normal return, even with `IsError`, resets the failed-turn count.
  Tool-free turns and terminating batches leave counts unchanged.
  Negative limits disable individual checks. See [defaults](#4-reference-behavior-you-can-rely-on).
- `RunState` preserves counts across pauses. Resume counts calls made after
  approval. New runs start at zero.
- `ToolLoop.Abort` fails immediately with `*ToolLoopError`. Otherwise each
  trip records a `tool_loop` diagnostic and appends a model-only notice
  to the triggering result or the failed turn's last result.
- Another trip within the window announces a
  [closing turn](../explanation/decisions.md#593-tool-loops-get-a-chance-to-finish).
  It consumes turn budget and sends the tools with `tool_choice: none`.
- The closing answer ends the run normally. A tool call fails with the original
  `*ToolLoopError` before execution. [Queued input](#211b-run-control)
  restores tools and retains counts.

### 2.7e Truncated responses

- For `status="incomplete"` with reason `max_output_tokens`, refuse each
  known tool or handoff without approval or execution. [Unknown tools](#22-ordering-within-a-turn)
  keep their usual policy. Other incomplete reasons fail OpenAI Responses calls.
- Both run modes expose partial arguments in `function_call` items.
  `RunState` retains `Status` and `IncompleteReason` across serialization.

[Stream recovery](../explanation/decisions.md#516-stream-retries-stop-at-visible-output)
depends on whether output has started.

- Clean EOF before a terminal event yields `modelkit.TruncatedStreamError`,
  wrapping `io.ErrUnexpectedEOF`. `modelkit.RetryableError` accepts it and
  `net.Error`. Adapters ignore transport failures after the terminal event.
- If a stream ends silently without a completed response, the runner
  returns `*ModelBehaviorError`.
- `NewRetryModel` and `NewFallbackModel` can switch attempts only before
  the first output event. `response.incomplete` counts as output.
  Nil events have no effect.
- The decorators buffer `response.created`, `.in_progress`, `.queued`, `error`,
  `response.error` and `response.failed` until output starts or attempts end.
  Stopping during delivery ends events and diagnostics.
- Switching attempts discards buffered events. Retries record a `model_retry`
  span and `DiagModelRetry`. Successful fallback records `DiagModelFallback`.
- After output starts, stream errors propagate. Each decorator that sees
  the error records `DiagStreamError`.

### 2.7f Usage attribution

- Record `Usage` once on the last matching entry in the first batch that
  has one, even without a response ID. If only pending calls remain,
  attribution waits for resume.
- `SourceUser` entries never take usage. `ItemInjectedInput` has no `ResponseID`.
- `session.Entry.NestedUsage` and `RunItem.NestedUsage` count tool-initiated
  calls separately from response usage. Run totals include both.

### 2.7h Schema validation

- Typed tools, handoffs and structured outputs validate nested requirements,
  types, enums and bounds. Errors include JSON Pointer paths. Typed tools
  apply schema defaults before validation.
- `NewRawTool` normalizes the advertised schema. Raw callbacks and hand-built
  `Tool.OnInvoke` implementations handle their own validation and defaults.
- `additionalProperties: false` goes to the provider. Locally, Go struct
  decoding ignores extra fields. Missing required keys still fail.
- The SDK compiles schemas once per typed tool and once per handoff invocation.
  If compilation fails, it skips schema validation.
- `AsTool` checks `{"input": string}` before starting a child. Invalid input
  produces a `*ModelBehaviorError` for the calling model.
- A nil or empty handoff schema skips validation. Any other schema requires
  a JSON object even if compilation fails. Invalid input aborts the run.
- Empty or `null` handoff arguments count as `{}`. With required root keys,
  they fail with `Handoff function expected non-null input, but got None`.
- Handoff callbacks (`OnHandoff`, `OnInvoke`) and session entries retain raw
  arguments.
- Unsupported strict schemas panic in `NewTool` and `OutputType`. Use
  `NewToolNonStrict` or `OutputTypeNonStrict` for relaxed schemas.
  `NewRawTool` and `NewDynamicOutputSchema` return construction errors.
- `EnsureStrictJSONSchema` transforms each node once, even with shared `$ref`
  targets. It rejects more than 65,536 nodes or reference chains over 64 hops.

### 2.7i Progressive tool disclosure

- Deferred tools are retired. `RunState` ignores saved `disclosed_tools`
  (decisions §5.88).

### 2.7g Tool progress

- `ToolContext.Streaming()` reports whether this invocation can emit live
  progress. A nil or finished context returns false.
- `ToolContext.Emit` sends `ToolProgressEvent` to the stream consumer only.
  It waits for the run loop to accept the event or finish the batch.
  Blocking runs and calls after return ignore it (decisions §5.100).
- Streaming the parent also streams nested agent tools. The parent forwards
  child messages and omits raw deltas.
- Sandbox execution streams stdout while capturing it.

### 2.7j Sandbox command policy

- `CodeToolConfig.Policy` is retired. Use `NeedsApprovalFunc` to require
  command approval (decisions §5.114).

### 2.7k Persistent shells

- With `Sessions`, `exec_command` offers `session_id`. A named shell retains
  its directory, exports and active environment. Otherwise the tool hides
  and ignores `session_id`.
- All runs sharing the tool share one shell per name, even on concurrent
  creation. Build a tool per run for isolation.
- The shell strips only an exact echo prefix. Each session has a random
  completion marker sent in two parts and reassembled in the output.
- Output stays bounded while waiting. Failures return the captured head and
  tail alongside the error. Timeouts close the shell.
- Closing the pool interrupts active commands with an error and permanently
  rejects new named commands.

### 2.7l Sandbox tool argument decoding

- Malformed `exec_command` arguments bypass its approval callback and return
  `IsError` with the decoding message.
  [Infrastructure errors](#27-tools) abort the run.
- [`workdir` and `session_id`](../howto/sandbox.md) accept strings plus
  `null`, `0` and `false` as `""`. The schema advertises strings. `cmd` uses
  ordinary string decoding.
- `background` accepts booleans, `1` for true and `0` or `null` for false.

### 2.7m A sandbox reports its own timeout, never the caller's ending

- Local, Docker and E2B return `ctx.Err()` alone on caller cancellation
  or deadline expiry. This takes precedence over the command timeout.
- `ExecResult.TimedOut` means `ExecRequest.Timeout` killed the process.
  The result retains collected output even if reading the tail fails.
- Docker gives [best-effort cleanup](../explanation/decisions.md#5160-bound-docker-cleanup-after-cancellation)
  its own deadlines. Cleanup can delay the return but does not change the
  command's timeout or cancellation result.
- `ExecStream` writes output as it arrives. `sandbox.Exec` buffers each
  stream up to `ExecRequest.MaxOutputBytes` (decisions §5.112).

### 2.7n A sandbox's environment is part of its container identity

- Docker `Options.Env` applies to commands, shells and terminals.
  `ExecRequest.Env` overrides variables for one call.
- The [configuration fingerprint](../explanation/decisions.md#519-container-adoption-requires-a-matching-configuration)
  covers effective image, runtime, user, network, mounts, limits and environment.
  Empty and absent environments match.

| Named container | Docker action |
|---|---|
| Matching fingerprint, image and bind source | Reuse it, starting it if needed |
| Fingerprint, image or bind source differs | Recreate it |
| Missing fingerprint label | Fail and ask the caller to remove or rename it |

- Replacing a container preserves `/workspace` files in `HostDir` or a named
  volume. Container-local changes disappear.

### 2.7o A docker sandbox runs as the image's user and joins no network

- Empty `docker.Options.User` selects the image user, often root. The
  [workbench](../explanation/decisions.md#533-docker-workspaces-use-dedicated-volumes)
  supplies its own default.
- Empty `docker.Options.Network` selects `--network none`. Other values name
  a network. Both settings affect [adoption](#27n-a-sandboxs-environment-is-part-of-its-container-identity).
- E2B sends `allow_internet_access: false` unless enabled
  ([§5.37](../explanation/decisions.md#537-e2b-disables-internet-access-by-default)).
  Local commands share host networking.

### 2.7p Stop keeps the filesystem and promises nothing else

- `Lifecycle.Stop` preserves files. `Start` can reuse them without any
  guarantee that processes survived. `Status` describes compute only
  (`absent`, `stopped` or `running`). `LocalSandbox` lacks `Lifecycle`.
- Docker `Stop`, `Status` and `RemoveManaged` reject foreign containers.
  `Stop` targets the verified ID.
- `Detacher.Detach` releases the connection while leaving compute and files
  untouched. Callers close backends without `Detacher`.

### 2.7q A sandbox makes its working directory

- Docker and E2B create the directory on first use. Resuming a sandbox
  leaves any directory deletion in effect.
- Without `WorkDir`, `LocalSandbox` creates one temporary directory on first
  use for commands and file operations. `Close` removes it (decisions §5.113).

### 2.7s apply_patch locates hunks by whole lines

- Updates use the first whole-line context match after the previous hunk.
  `@@` anchors prefer exact lines, then the first match ignoring outer spaces.
- In `@@ -a,b +c,d @@ heading`, only the heading acts as an anchor.
  A bare range relies on context alone.
  Blank lines count as context only when more hunk content follows.
- Each path allows one section, including rename destinations. Moving to the
  same path counts as an update. A delete followed by an add is allowed.
- On `ErrReadLimitExceeded`, updates and moves fail.
  [Deletion](../explanation/decisions.md#548-large-file-rollback-in-apply_patch)
  renames the file beside itself as `.apply-patch.<name>.<random>`.
- Rollback restores that file. Successful patches remove it last and report
  any leftover copy.

### 2.7t Sandbox file tools share exec's path view

- [File operations](../explanation/decisions.md#514-sandbox-file-tools-share-execs-path-view)
  resolve relative paths under the working directory and use absolute paths
  directly. Missing paths report `fs.ErrNotExist`.
- `ReadFile` follows symlinks and rejects directories. `ListDir` promises
  no order. `list_files` sorts by name.
- `read_file` numbers lines from one. Zero `offset` starts at one and zero
  `limit` reads to the end. The header gives the range, total and next offset.
- Pages stop at a line boundary within `MaxOutputBytes`. A single oversized
  line is truncated.
- Without `HostDir`, persistent Docker uses in-container execution and sees
  `tmpfs`. Ephemeral Docker returns `sandbox.ErrNoWorkDir` in this mode.
- Docker bind mounts confine host operations to `HostDir` with `os.Root`,
  including symlink traversal. Absolute paths outside `/workspace` fail with
  `sandbox.ErrOutsideWorkDir`.
- `Rename` supports [patch rollback](#27s-apply_patch-locates-hunks-by-whole-lines).

### 2.7u An E2B-compatible service is addressed by its responses

- The returned `domain` overrides configuration. `Options.Headers` applies
  to both APIs. Client values take precedence for `X-API-Key`, `X-Access-Token`,
  `Content-Type` and `Connect-Protocol-Version`.
- Creation requests `secure: true`. Only `connect` resumes or renews a lease,
  using the greater of configured TTL and call timeout. Only a 404 there
  means the sandbox is gone (decisions §5.34).
- `Stop` pauses and preserves files. Killing the sandbox destroys storage.
- `Address` never creates, resumes or changes client state. A missing sandbox
  returns `ErrNoSandbox`.
- `Status` maps paused records to `stopped` and 404s to `absent`. It checks
  `/health` for running sandboxes. Gateway 5xx means `stopped` (decisions §5.71).

### 2.7v Exec output past the cap

- `exec_command` captures up to `ExecRequest.MaxOutputBytes` per stream
  (default 1 MiB). `CodeToolConfig.MaxOutputBytes` limits the model's view.
  Both keep the head and tail.
- One-shot and persistent commands report total bytes written. Backends
  without streaming report only bytes available after their own cap.
- With `SpillDir`, `exec_command` [saves truncated streams](../explanation/decisions.md#595-truncated-command-output-can-spill-to-disk)
  under the working directory and names each file in the marker.
  Small streams stay in memory. `read_file` and `list_files` never spill.
- Foreground spills and [background commands](#27w-background-commands) use
  a fresh file name per execution, even when calls share an ID and directory.
  Use the reported path rather than deriving one from the call ID.
- Files contain captured bytes. Beyond the capture cap, a line counts omitted
  bytes between the head and tail. The marker identifies partial captures.
- Saving adds `.gitignore` and prunes files older than `SpillRetention`.
  The default is 7 days. A negative value keeps all files.
- A failed save leaves output intact, omits the path and records the
  failure on the `sandbox.exec` span.

### 2.7w Background commands

- `exec_command` offers `background` only with a `Background` handler.
  Enabling it without a valid relative `SpillDir` panics at construction.
  Unsupported requests return a refusal without running.
- Normal decoding and approval apply. With [sessions](#27k-persistent-shells)
  enabled, a nonempty `session_id` causes a refusal.
- The host receives a [`Command`](../explanation/decisions.md#596-background-commands-redirect-output-inside-the-sandbox)
  and can return a handle immediately.
- `Command.Run` redirects both streams to files in `SpillDir` before changing
  directory. Redirection failure exits 125 without running the command.
- `BackgroundMaxTimeout` defaults to 60 minutes. A shorter positive request
  reduces it.
- Nonzero exits and timeouts return results. The first line reports status,
  duration, stream sizes and paths for nonempty streams. Capped streams
  show both ends.

### 2.8 Nested agent-as-tool attribution

[`Agent.AsTool`](../explanation/decisions.md#5110-an-agent-tool-takes-one-input-shape)
starts a nested run, even when an agent calls itself.

| Aspect | Nested run |
|---|---|
| Input | Takes one `input` string verbatim |
| Usage | Adds to the parent's `Usage` |
| Trace and logs | Inherits the trace and `LogConfig`. Spans start under the calling function span. Logs name the agent. |
| Session | None by default. Set or share a session via `AgentToolConfig.ModifyRunOptions`. |
| Interruptions | Pause the parent. Its `RunState` holds the nested state by call ID. |
| Guardrails | Inherits run-level checks and adds the child agent's checks. The nested result holds their decisions. |

### 2.9 Budgets ❓

`MaxTurns` counts model calls across [handoffs](#24-handoffs). See
[§4](#4-reference-behavior-you-can-rely-on) for the default and
[§6.3](#63-token-and-deadline-budgets) for the open token and deadline budgets.

### 2.10 Errors and recovery

- Setup errors return directly. Once the loop starts, every failure returns
  a `*RunError` wrapping the cause. Its partial `*RunResult` has nil
  `FinalOutput` and retains input, items, responses, usage, checks and diagnostics.
- SDK packages classify public errors by type. `CodeOf(err)` finds the stable
  `ErrorCode` through `%w` wrappers. Handle unknown codes generically.
- `Classify(code, err)` preserves the innermost code and access through
  `errors.Is` and `errors.As`. Tool errors returned as model-facing text
  count as ordinary output and carry no code.
- The run loop handles recoverable failures via `ExecOptions.ErrorHandlers`.
  Its fallback messages carry `SourceErrorHandler`. See also
  [middleware](#212-middleware).

#### How the safety valves compose

| Condition | Outcome |
|---|---|
| Handler fallback or `ShouldStopAfterTurn` output | Apply `OnEnd`, output guardrails and persistence in that order, as for a model answer. |
| [Tool loop error](#27d-tool-loop-safety-valves) | `ErrorHandlers` cannot recover `*ToolLoopError`. |
| [Overflow retry](#25g-context-overflow) | Leaves both the turn budget and tool-loop counters unchanged. |
| Late steer or follow-up | Continues before completion within `MaxTurns`, unless the caller stopped the run. |

### 2.11 Event fan-out

- `Fanout[T]` delivers increasing sequence numbers even with concurrent
  publishers. Each subscriber has its own buffer. Slow readers never block
  publishers or peers.
- `Subscribe` queues replay before live events. Always call its detach
  function, even after the stream ends.
- `Close` waits for accepted publications and lets readers drain their buffers.
  Later publications have no effect.

| Gap | What the subscriber receives |
|---|---|
| Full buffer or cursor before retained history | The next item carries a `*GapError` with `LastGood`, `Dropped` and `Next`. Without replay, the gap covers everything after the cursor through the previous head. |
| Cursor ahead of the head | Immediate reset with `LastGood` zero, `Dropped` equal to the cursor and `Next` one past the head. Resubscribe from zero. |
| Outstanding drops at close | A final gap with `Next` zero. Skip the accompanying zero item. Cancellation omits this gap. |

See [decisions §5.55](../explanation/decisions.md#555-each-subscriber-has-its-own-event-buffer).

### 2.11b Run control

`Run` returns a stream and a `*RunControl` safe for concurrent use even before
iteration. Its zero value is empty. Each delivery point takes eligible input
from one queue in arrival order. `Pending()` reports what remains queued.

| Method | Delivery point | Extends the run |
|---|---|---|
| `Steer` | Save point or final output | Yes |
| `NextTurn` | Save point only | No |
| `FollowUp` | Final output only | Yes, with the same trace, usage and session |

- An accepted late steer or follow-up continues the run. Save the answer it follows
  without running `OnEnd` or final-output checks on that answer.
- Input passing [guardrails](#26-guardrails) becomes a `SourceUser` item
  streamed as `ItemInjectedInput`. `ItemUnknown` is reserved for unmodeled items.
- A tripwire fails the run and consumes the rejected input without saving it.
  `Result.Checked` holds that input. Any answer already reached is saved.
- Delivery commits when a session write or paused state's item log includes
  the input, or when a sessionless attempt completes. Failure or abandonment
  restores uncommitted input to its original position.
- `StopAfterTurn` leaves late steers and follow-ups queued. Input already
  taken at the save point stays saved with the turn, unanswered.
- [Pauses](#21-the-run-loop) serialize `RunState.PendingInput` as three lists.
  Order survives within each kind only.
- `ResumeRun` seeds a fresh control once before returning. So does
  [`ResumeRunWith`](../explanation/decisions.md#545-middleware-preserves-run-control-on-resume)
  with nil control. Passing the original control preserves its live queue.

### 2.11e Span coverage

Trace IDs use `trace_` plus 32 hex digits. Span IDs use `span_` plus 16.
A top-level run with N handoffs has N+1 agent root spans. Nested runs start
under the calling function span.

| Span | Recorded details |
|---|---|
| Agent | `ended_by` is `final_output`, `handoff`, `interruption` (with `pending_tools`) or `stop`. A final answer on a stopped turn adds `stopped_early`. |
| Generation | `response_id`, `status`, `incomplete_reason`, `request_id` and `model_used` are independent of sensitive data settings. A later fallback backend adds `fallback_index`. |
| Model retry | Zero-duration marker under the generation after a failed attempt |
| Function | Records `call_id` regardless of privacy settings. MCP calls and sandbox operations nest under the tool invocation. |
| Handoff | `to_agent` and `input`, with the same input privacy rules as functions |
| Guardrail | `guardrails` lists each check and its `action` (`allow`, `replace`, `trip`). `guardrail:tool_input` and `guardrail:tool_output` are siblings of the function span. |

- Compaction has its own span. Sandbox tracing covers the tool layer across
  backends.
- Generation usage includes `input_tokens`, `output_tokens` and `total_tokens`.
  The span includes `cached_tokens`, `cache_write_tokens` and `reasoning_tokens`
  only for positive counts.
- On stream failure, `output` holds completed items. `partial_text` joins all
  received output text deltas, which can overlap completed items. Both
  require sensitive data capture.
- `context.Context` carries the parent. Without tracing, `StartSpanFrom`
  returns a no-op handle.
- Concurrent `Set` and `SetError` calls are safe and ignored after `Finish`.
  Direct writes to `Span` or a started `Trace` can race.
- The processor owner handles flushing and shutdown. For `BatchProcessor`,
  use `ForceFlush` and `Shutdown`. The tracer only sends lifecycle callbacks.
- `BatchProcessorOptions.OnDrop` reports drops from the bounded queue.
  `Dropped()` counts them cumulatively. See [logging](#211c-logging).

### 2.11d Diagnostics

- `RunResult.Diagnostics` includes recovered failures such as retries, model
  fallback, abandoned compaction and recovered tool panics or timeouts.
  Failed runs expose them through `RunError.Result`.
- The last entry of each turn carries its `session.Entry.Diagnostics`.
  `RecordDiagnostic` requires a sink in [context](#211e-span-coverage) and
  otherwise does nothing. Display unknown `DiagnosticType` values generically.

### 2.11c Logging

- Logging requires `LogConfig.Logger`. The SDK never selects `slog.Default()`.
  Every record names its `component`. The handler sets the minimum level.
  Most records use `Debug`.
- Without `SensitiveData`, records omit conversation attributes. Outside
  the filter, `Sensitive` attributes always appear redacted. Tracing has separate
  settings for both capture and sensitive data.

### 2.12 Middleware

`RunOptions.Middlewares` wraps the whole run, outermost first. Middleware may
edit input and options, transform events and call `next` zero or more times.
The loop owns handoffs, guardrails, [persistence](#25-session-persistence-boundaries),
tracing, error handlers and per-turn input filters.

- Forward events immediately except for completion. Emit `RunCompletedEvent` once,
  last, for the accepted attempt only. Errors have no completion. Stop
  yielding immediately when the consumer stops, even on error.
- Place approval handling inside retries and evaluator loops. `Loop` skips
  evaluation for interruptions and [caller stops](#23c-stopping-early).
  A caller's stop stays set across attempts.
- Never resend [session history](../explanation/decisions.md#544-middleware-submits-only-new-input-with-a-session).
  `Loop` sends only feedback with a session. Otherwise it includes the prior
  attempt too.
- `ResumeRun` applies the same chain, keeping the paused agent and input.
  To resume inside the chain, clear `Middlewares` and pass `RunInput.Control`
  to [`ResumeRunWith`](../explanation/decisions.md#545-middleware-preserves-run-control-on-resume).

#### Plan mode

`Plan.Apply` rewrites only the entry agent and returns a fresh `*PlanPhase`
per run. Handoff targets keep their tools.

- `Plan.ReadOnlySet().Admits` accepts listed names and non-MCP tools marked
  `ReadOnly`. A nil list uses [§4 defaults](#4-reference-behavior-you-can-rely-on).
  The SDK trusts these declarations and ignores MCP's `readOnlyHint`.
- Other tools stay visible, including MCP tools listed each turn. Calls return
  a refusal naming `submit_plan` and bypass tool approval and `ApproveTools`
  (including `"*"`). Admitted tools keep approvals in both phases.
- Planning hides handoffs. `submit_plan` needs approval. Rejection returns
  feedback and keeps planning active. Approval restores handoff gates and
  removes the planning preamble, restrictions and `submit_plan` in the same run.
- `OnUnlock` receives the approved text before unlocking. Failure keeps the
  phase locked and returns a tool error on submission. Once unlocked, the
  callback never runs again.
- For durable resumes, persist approval in `OnUnlock`, rebuild with `Apply`
  and call `Unlock` for an approved plan. Manual unlock supplies empty text.

See [decisions §5.53](../explanation/decisions.md#553-plan-mode-blocks-writes-at-execution).

### 2.13 Background tasks

A [background task](../howto/tasks.md) can outlive its spawning turn.
`Task.ID` persists across attempts. Each attempt can span multiple runs.
`Task.RunID` identifies the current run. See [§4](#4-reference-behavior-you-can-rely-on)
for limits and defaults.

#### Identity and transitions

- `working` and `input_required` are live states. A successful run under
  a graceful stop ends as `cancelled`.
- Stores are transactional. Every compare-and-set returns `ErrNotFound` for a
  missing task and `won=false` for a lost transition. `Finalize` writes status
  and result together only for a nonterminal task.
- `Finalize`, `Advance`, `ReleaseRetryClaim`, `MarkInputRequired` and
  `ReclaimWorking` require the current run ID. Stale approval writes do
  nothing. Stale resolutions fail. Expiry uses the approval's run ID.
- Only `failed` can reopen. Under the attempt limit, `RetryClaim` atomically
  sets `working`, replaces the run ID, increments the attempt and clears
  summary and result. The store enforces the limit.
- Only launch failure releases a claim. `ReleaseRetryClaim` restores `failed`,
  retains the new run ID, records the launch error and decrements the attempt
  to a minimum of one. Failures after launch count.
- Offer retries by status and attempt count. `MaxAttempts()` exposes
  `MaxAttemptsPerTask`. A positive `Config.MaxAttemptsFor` result overrides
  it per task. Refusal before a claim costs no attempt or notification.
- Spawns and retries across all kinds share `MaxConcurrentPerParent`.
  Capacity is checked at call time.

| Refusal | Match with `errors.Is` |
|---|---|
| Capacity or depth exceeded | `ErrTaskLimit` or `ErrDepthLimit` |
| Wrong status or attempts exhausted | `ErrNotRetryable` or `ErrRetryLimit` |
| Lost claim with retry still possible | `ErrRetryConflict` |
| Unknown task | `ErrNotFound` |

#### Multi-run jobs

- `Config.Continue` sees success or failure only for the named current run
  while `working`. Pauses, cancellation and graceful stops skip it.
- `Store.Advance` replaces run ID and host `State` atomically. Nil preserves
  state. Reusing the run ID updates only state. A `Continuation` without
  `Input` ends the task and saves final state with the outcome.
- Hook or launch errors and requests beyond `MaxContinuations` fail the task.
  The count resets on retry. A lost advance tries to finalize the ended run
  as failed under the same run ID check.
- The host defines `Task.Kind` and `Task.State` and describes progress via
  `Config.DescribeState`. All kinds use `spawn_task`, `task_status`,
  `task_retry` and `task_stop`. Custom spawn tools can accept a kind.
- `SpawnTarget` maps empty or self `agent_name` to `""` and direct handoff
  targets to their `AgentName`. `spawn_task` rejects other names and lists targets.
  Direct `Spawn` accepts any name the resolver supports.

#### Endings, stops and delivery

Stopping an already terminal task returns `*AlreadyFinalError` with its
`Status`. A paused task is claimed before the host discards its approval.
For a working task the host receives the stop request first.

| Host response | Manager action |
|---|---|
| `StopAfterTurn` | Returns immediately and leaves the outcome to the run. |
| `StopAlreadyFinished` | Waits briefly for the run's own report, then checks again. Records cancellation only if the outcome is still missing. |
| `StopCancelled` or `StopUnknownRun` | Tries to claim cancellation. A missing or failed stopper counts as unknown. |

- A stop follows at most one retry and repeats the host request after
  claiming a working task. After launch, `Spawn` and `Retry` check the row
  and `OnRunFinished` reports, cancel displaced runs and return current state.
- The manager reports claimed endings from the winning snapshot through
  `Config.OnFinished`. Cancellations go directly to `Config.OnResultDelivered`.
  The host decides when to wake the parent.
- A terminal result given to the model triggers `OnResultDelivered`.
  `Status` treats terminal reads as delivery. Use `List` for host reads
  that leave wake-ups pending.
- `spawn_task` and `task_retry` call `ModelHasResult` when reporting results,
  including retry errors with task state. Direct `Spawn` and `Retry` callers
  must acknowledge results they give to the model.
- `ModelHasResult` requires the manager's original `Info` matching the current
  run ID, attempt and terminal status. JSON omits the run ID.
- Durable hosts record pending wake-ups atomically with `Finalize`,
  `ReleaseRetryClaim` and orphan cleanup. `RetryClaim` clears any outstanding
  wake-up in its transaction.
- Before accepting requests, call `Manager.FailOrphans(ctx) error`.
  `Store.FailOrphans` fails and returns `working` tasks, leaving `input_required`
  pauses intact. The manager reports each failed task to `OnFinished`.

#### Sessions and safety

- SQL task stores bind parent and child [generations](#25e2-the-entry-lifecycle-contract)
  from session rows, using an empty generation for missing rows.
  `tasks.InMemoryStore` uses session IDs only.
- A repo owning both tables deletes the entire task tree and hidden sessions
  with a session. Block new runs first. `StopTree` stops direct tasks only.
- Other hosts own cleanup. `Task.Inherit` captures configuration at spawn.
  `Task.ParentRunID` links the spawning run. Spawn rollback uses a detached
  context. Failed `MetaFor` lookups block spawning when depth is unknown.
- Models read notifications verbatim as user-role entries. UIs render cards.
  The closing line identifies background reports as distinct from user
  requests.
- The notification formatter escapes line and field delimiters in untrusted
  task fields. Use the matching parser. Retry hints occupy their own line.

See [decisions §5.54](../explanation/decisions.md#554-only-one-worker-can-claim-a-task-ending)
and [§5.54b](../explanation/decisions.md#554b-acknowledgements-identify-a-specific-run).

### 2.14 The SDK reads no environment variable

The `agents` package reads configuration only from arguments. Backends
and clients retain their own defaults unless explicitly overridden.
Environment variables never set [`Observe.IncludeSensitiveData`](#run-and-model-defaults).

| Component | Environment |
|---|---|
| OpenAI client | `OPENAI_API_KEY` unless given `option.WithAPIKey` |
| Docker | `DOCKER_HOST` and related settings, plus `SSH_AUTH_SOCK` for SSH |
| Local sandbox | Passes `PATH`, `HOME` and `TMPDIR` to the child |
| Default HTTP transport | `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY` for model and MCP clients |

### 2.15 The model adapter contract

Every `agents.Model` must pass [model conformance tests](../../models/modelkit/conformancetest).

- Return Responses items with nonempty wire JSON in `RawJSON()`.
  The runner recognizes messages, reasoning and function calls and
  [preserves unknown items](#21b-items).
- Unsupported features return `*agents.UserError` naming the feature.
  HTTP errors include the endpoint without its query and the provider
  error or response body. They unwrap to the provider SDK error.
- Preserve the [overflow signal](#25g-context-overflow), even in named
  SSE errors or HTTP 200 error bodies.
- `InputTokens` includes cached reads and writes. `CachedTokens` and
  `CacheWriteTokens` are subsets.

#### Streaming responses

Use `agents.Event*` constants for `response.*` events. SSE blocks without
`data` are keep-alives.

| Stage | Events |
|---|---|
| Start | `response.created` first. Pass-through adapters may forward `response.queued` during creation or progress. |
| Content | `response.output_text.delta` for text and `response.reasoning_text.delta` for raw reasoning |
| Finished item | One `response.output_item.done` per item in order |
| End | `response.completed` or `response.incomplete`. Only `max_output_tokens` allows [truncation recovery](#27e-truncated-responses). |

`NewStreamOnlyModel` builds a blocking response from the terminal event.

#### Chat Completions

[Choose the protocol](../howto/models.md#chat-completions) with `openai.NewProvider`
for `/responses` or `openai.NewChatCompletionsProvider` for `/chat/completions`.
The URL and model name never switch protocols.

| Request | Chat behavior |
|---|---|
| User input | Text, images by URL and files by ID or data. Tool results must be text. |
| Features | Handoffs use function tools. Structured output uses JSON Schema. `ChatCompletionsCapabilities` lists unsupported settings such as server-side chaining (`ModelRequest.UsePreviousResponseID` even on the first request) and reasoning summaries. |
| Output limit | Setting both `MaxTokens` and `ExtraBody["max_completion_tokens"]` returns `*agents.UserError`. |
| `reasoning_content` replay | Each attempt requires the same provider ID, endpoint (scheme, host, port, path) and requested model. Ignore model-only markers and response aliases. |
| Replay through Responses | Drop synthetic Chat IDs and reasoning marked for Chat or the retired Messages adapter. Keep `call_id`. |

- One local turn groups one assistant choice's reasoning, text and calls
  even if the provider reuses or omits IDs. Calls have local IDs. Duplicate
  wire IDs within a choice fail.
- Restore wire IDs after filtering or handoff. Pair results with their
  assistant message within a contiguous exchange and omit orphan results.
  Tool result compaction preserves accompanying prose.
- An initial history limit drops partial turns. During a run, keep the
  latest turn and results together across compaction even above the limit.

| Response | Outcome |
|---|---|
| Explicit refusal | One refusal message replaces all text and calls. |
| `length` finish | Output truncation in both blocking and streaming calls |
| Streamed calls | Emit in index order. Accumulate names until arguments or finish. Changing an announced name fails. |
| Completion ID | Conflicting nonempty IDs across choice or usage chunks fail. |
| Finish reason | Required. Metadata and filter annotations neither start nor reopen a choice. EOF before finish truncates the stream. |
| Failure after finish | Preserve output on transport loss. Explicit errors, malformed frames and cancellation still fail. Check cancellation before tools run. |
| Usage | Read trailing usage. An absent block counts as zero requests, a reported all-zero block as one. |

### 2.16 MCP client: shared connections and retry

- The bridge validates required keys without converting JSON numbers to
  floating point. Empty input and JSON `null` still send an empty object.
- From negotiated protocol `2026-07-28`, the Go SDK controls freshness per
  page. Older sessions can cache a catalog until invalidation or reconnect.
  Tool filtering and approval binding run on each listing.
- Streaming tool calls request progress with a fresh token per attempt.
  The bridge ignores unknown tokens and detaches on return or cancellation.
  Progress follows [§2.7g](#27g-tool-progress) and never enters the model input.
- Cancelling a caller ends its wait and discards late replies. Shared
  requests continue until completion, `Close` or the 30-minute ceiling.
- `Options.ProtocolVersion` must be in `ProtocolVersions()`. It defaults
  to the MCP Go SDK's latest version.
- `Options.Redial` repairs a dead connection for all callers. Without it,
  callers receive the failure. `Options.Logger` records disconnects and
  redial outcomes with `component=mcp` and `mcp` set to the server name.

| Operation | On disconnect | Eligible for `MaxRetryAttempts` |
|---|---|---|
| `tools/list` | Reissue after reconnect. Wait once if at most 3s of cooldown remain, within the caller's deadline. | Transport failures and server errors such as `-32603` |
| `tools/call` | Return the failure immediately. Reconnect in the background without repeating the call. | Only a failed dial proving the request never left |

- The watcher retries a throttled reconnect once after cooldown. The
  cooldown starts at 3s and doubles to 5min when a connection dies
  within a minute of recovery.
- Retries use the current session. Never retry after close or on JSON-RPC
  parse, invalid request, unknown method, invalid parameter or client closing
  errors. A rejection (`-32005`) requires a failed dial.
- `MaxRetryAttempts` is zero by default and `-1` removes the attempt limit.
  The delay doubles from `RetryBackoffBase` (default 1s) up to 30s.
  Each wait is randomized between half and all of that delay.

#### Model retries

`agents.NewRetryModel` has a separate policy. Both OpenAI constructors
disable transport retries unless `option.WithMaxRetries` overrides them.

| Policy | When another attempt is allowed |
|---|---|
| `agents.DefaultRetryIf` | Any error except cancellation or deadline expiry |
| `modelkit.RetryableError` | Never cancellation. Retry deadline expiry. Exact `X-Should-Retry` values `true` or `false` outrank HTTP status, otherwise retry 408, 409, 429 and 5xx. For other errors retry only `net.Error` or `io.ErrUnexpectedEOF`. |
| Policy timeout | Bypass `RetryIf`. Wrap `ErrAttemptTimeout` or `ErrIdleTimeout` without wrapping context errors. |

- Retries stop once stream output starts. If `RetryPolicy.RetryAfter`
  returns a delay above `MaxDelay`, stop and wrap the attempt's error.
- A nonempty `PreviousResponseID` or `ConversationID` blocks retries on
  timeouts, EOF and network errors other than dial failures. This guard
  applies to `NewRetryModel`. Fallback has its own classifier.
- The caller's context limits the run. `RetryPolicy.AttemptTimeout` covers a blocking
  call or the wait for first stream output. `IdleTimeout` limits silence
  between events.

## 4. Reference behavior you can rely on

### Run and model defaults

| Setting | Default | Override or constraint |
|---|---|---|
| Model | None built in | `Agent.ModelImpl` takes precedence over `ModelOptions.Override`, then `Provider.Model(Agent.Model)`. Both providers support `WithDefaultModel`. |
| `MaxTurns` | 10 | `MaxTurnsUnlimited` (`-1`) disables the limit |
| [`RetryPolicy`](#model-retries) | 3 total attempts, 500 ms base delay, multiplier 2, 30 s cap | Equal jitter. Both timeouts are off. Set `MaxAttempts: 1` for a single attempt. |
| `Overflow.MaxRetries` | 0 | [Context overflow](#25g-context-overflow) |
| Handoff input checks | Off | `RunHandoffInputGuardrails` waits for target checks. |
| [Input guardrails](#26-guardrails) | Concurrent with the model | `Blocking` waits for the check. Injected input always waits. |
| [Session writes](#25-session-persistence-boundaries) | After each turn | Final output must pass its guardrails |
| [Run state registry](#resuming-a-paused-run) | `Agent.Name` | Use stable keys for duplicate names |
| `RunResult.Usage`, `RunState.Usage` | Detached snapshots | Read live `RunContext.Usage` via `Snapshot()` |
| `Observe.IncludeSensitiveData` | `nil` includes content when tracing | Set to false to omit it |
| Chat provider ID | Empty | `WithProviderID` adds identity to the endpoint |
| Chat streaming usage | Requested | `stream_options.include_usage` is true |
| Chat output limit | Unset | Use `MaxTokens` for `max_tokens` or [`ExtraBody`](../howto/models.md#what-the-adapter-translates) for `max_completion_tokens` |

### Tool and task defaults

| Setting | Default | Override or constraint |
|---|---|---|
| [Schemas](#27h-schema-validation) | Strict | `NewToolNonStrict` or `OutputTypeNonStrict` relax both advertised and local schemas. Handoffs always require strict schemas. |
| [Tool errors](#errors) | `DefaultToolErrorFunction` | A nil handler aborts the run |
| [Unknown tool](#22-ordering-within-a-turn) | `ToolNotFoundError` | `ToolNotFoundReturnToModel` lets the model correct the call |
| `MaxToolConcurrency` | Unlimited | Set a positive limit per turn |
| [MCP catalog](#216-mcp-client-shared-connections-and-retry) | Protocol TTL from `2026-07-28` | `CacheToolsList` defaults to false for legacy sessions. A zero TTL expires immediately. |
| [MCP progress](#216-mcp-client-shared-connections-and-retry) | Streamed runs only | Up to 16 queued updates per attempt, 1,024 message characters each. Further notifications are dropped while full. |
| `ToolOutputLimit` | 64 KiB per model-facing text part | Any negative value disables the SDK cap. [Tool-specific caps](#27b-tool-results) still apply. |
| [Docker cleanup](#27m-a-sandbox-reports-its-own-timeout-never-the-callers-ending) | 10s per attempt | Killing a persistent exec shares one deadline across both requests. Killing and removing an ephemeral container have separate deadlines. |
| [Tool loop](#27d-tool-loop-safety-valves) | `MaxRepeatedCalls` and `MaxConsecutiveFailedTurns` both 3 | `toolLoopWindow` spans 3 tool turns. `Abort` fails on the first trip. |
| [`Plan.ReadOnlyTools`](#plan-mode) | `read_file`, `list_files`, `task_status` | A nil list uses `DefaultReadOnlyTools`. Only non-MCP tools also qualify through `Tool.ReadOnly`. |
| [Background tasks](#213-background-tasks) | Depth 1, 6 concurrent per parent | 3 attempts per task, 50 continuations |
| Task reporting | 300-rune summaries | `task_status` waits up to 120s |

### Context and memory limits

| [Feature](#25i-the-model-manages-its-own-context) | Default |
|---|---|
| Budget notice | Off. `ContextBudget.InputFilter()` adds `Context budget: about N of W tokens in use (P% left).` |
| History | 20 hits, 2,000 characters per excerpt, 20,000 per read. Case-insensitive literal search up to 1,000 characters. |
| Memory storage | 1,000,000 bytes per file, 100 files per scope, 200 characters per path. `ScopeSpec` can change file size and count or restrict `MEMORY.md` via `MaxIndexBytes`. |
| Memory reads | 20,000 characters per read. Literal search ignores case by default. Queries allow 1,000 characters, results up to 20 files, 10 lines per file and 500 characters per line. |

## 6. Open questions

### 6.1 What a v1.0.0 promise means while openai-go's major can move

Exported types such as `InputItem` alias `openai-go/v4`. Before v1,
decide whether a new upstream major requires an SDK major, independent
item types, or keeping v4 throughout v1 ([compatibility policy](../explanation/decisions.md#58-breaking-changes-before-v1-require-a-minor-release)).

### 6.3 Token and deadline budgets

Should `RunOptions` add token and time budgets alongside `MaxTurns`?
Today callers can set a context deadline and sum `TurnResult.Response.Usage`
in `ShouldStopAfterTurn`. [Model timeouts](#model-retries) apply per attempt.

## 7. Change rules

1. Update §2 behavior and §4 defaults in the same change as the code.
   State each rule once. Use a table for alternatives or bullets of at most
   three lines each.
2. Keep section numbers permanent. Record rationale in
   [design decisions](../explanation/decisions.md) under a new §5 number.
3. Put unresolved cases and options in §6. Move each answer to its rule
   when implemented.
4. Record [upstream reviews](../explanation/upstream_watch.md) independently
   of adoption. Update the [Python migration guide](../explanation/migration_from_python.md)
   when the comparison changes.
