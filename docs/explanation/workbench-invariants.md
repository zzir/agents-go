# Workbench design invariants

The cross-panel and cross-handler rules of `agents-server`: what a change in
one place can break in another. Each numbered entry is a permanent address
cited from code as `invariant N`, and holds at most six lines — the rule, its
boundary, and where the reasoning ([decisions](decisions.md) §5.x) or the
mechanism (a file) lives; the SDK's rules are in the [spec](../reference/spec.md).

---

**API shape**

1. **`config` blobs travel as JSON objects, never strings.** Every
   backend-specific settings blob (`mcp_servers.config`, `sandboxes.config`,
   `guardrails.config`) is a `json.RawMessage` exchanged inline, and a list
   field (an agent's `tools`, `skills`, `handoffs`, `approve_tools`) a
   `store.StringList`; the frontend reads and writes each as the value it is,
   never `JSON.stringify`/`parse` of the field itself (decisions §5.67).
2. **List responses carry every field the edit form needs.** `useCrud` panels
   initialize the edit form from the list item, so a list-side projection that
   drops fields makes the next save silently wipe them. Return full rows from
   List, or make the panel fetch Get before editing (`useCrud`, `lib/hooks.ts`).
3. **Derived state is computed in one backend function; the frontend renders
   it verbatim.** A lifecycle is one server-derived `status` — MCP: `disabled |
   connecting | authorizing | needs_auth | disconnected | connected`
   (`mcpservers/manager.go`); a session: `idle | running | requires_action |
   failed` (`bridge.SessionStatuses`) — or boolean (`chatgpt_logged_in`). The
   frontend never reconstructs state from several fields or per-item maps.
4. **Swagger annotations match the actual response type.** Run `make openapi`
   after any handler change — CI diffs the generated spec (`scripts/ci.sh`),
   and `TestRoutesMatchTheOpenAPISpec` holds the route table to its operations.

**State & lifecycle**

5. **An off switch holds at every entrance.** A resource with `enabled=false`
   is refused by every path that could activate it — manual connect, agent
   assembly, startup auto-connect. Agents pick MCP tools by live connection,
   so one unguarded path voids the whole switch (`mcpservers/manager.go`).
6. **Create and Update trigger the same side effects.** If updating a resource
   reconciles a live connection, creating one does too (`handler/mcp_server.go`).
7. **Async settling uses grace-window polling, not per-item timers.** After a
   mutation that completes in the background (reconnect, OAuth), the panel
   polls the list while any row is transitional or an ~8s grace window is
   open, then stops (`McpServerPanel.tsx`). A one-shot notification (popup
   `postMessage`) only triggers an immediate reload and never owns cleanup,
   because it does not always arrive.
8. **In-progress buttons stay retryable when the wait is on an external
   actor.** A button whose completion depends on the user finishing a popup
   allows a superseding retry (cancel the stale attempt, start fresh) rather
   than disabling itself until a timeout (`McpServerPanel.tsx`).

**Secrets**

9. **Secrets are write-only and go through `handler/secrets.go`.** Reads mask
   with `********`. Test the round trip. On write, the mask keeps the secret,
   `""` clears it and another value replaces it. Resolve the mask in the
   store transaction or under the row's `revision`, never by a `Get`. Reject
   a mask across a change to `type` or `base_url`. Agents and fallback entries
   reference providers (§5.69).
10. **OAuth-class tokens never leave the server.** Own column with `json:"-"`,
    kept from the stored row on an update, never taken from the request
    (`mcp_server_store.go`, `provider_store.go`), exposed only as a derived
    boolean (`has_oauth_token`, `chatgpt_logged_in`). A masked token string is
    never a truthiness signal.
11. **An OAuth grant persists as a self-contained refreshable unit, through
    one writer.** The payload carries the token and its refresh context (token
    endpoint, client credentials), and every mutation — the initial authorize,
    every refresh, a rotated refresh token — goes through
    `mcpservers.persistGrant`. Restored and live connections use the same
    refreshing `oauth2.TokenSource`, never a static snapshot of the token.

**Store layer**

12. **No bun `default:` tags on booleans.** bun swaps a zero-value field for
    SQL `DEFAULT` on insert, so `default:true` silently enables a row created
    with `enabled=false`. Use `notnull` and set the value in Go (`store/models.go`).
13. **Deleting a referenced resource fails loud at use, never silently skips a
    safety feature.** Guardrail names that no longer resolve fail the agent
    build; dangling MCP/skill ids are filtered with a visible count in the UI.
    A new reference picks one of those two behaviors deliberately
    (`guardrails/resolver.go`, `bridge/agent.go`).

**Chat / run streaming**

14. **Run events are a broadcast bus per owner, not a reply channel.** Every
    WS connection of the session's owner is attached to the run's stream (on
    connect, and via `Runner.OnRunAttach`); `run.started` carries the prompt
    so any of them can render it. Never wire an event to "the connection that
    asked". A late joiner can only place a run it saw start, so the hub pins each
    run's latest `run.started` outside the replay ring (`RunHub.SubscribeSeq`).
15. **Protocol constants have one definition per side.** Event types and error
    codes live in `internal/protocol` (Go) and `src/lib/protocol.ts` (TS
    mirror); emitters and consumers use the constants, never string literals.
    The mirror stops at the WS contract: the REST error envelope
    (`protocol/apierror.go`) is Go-only, since its one browser consumer reads
    `error.message` and never branches on the code.
16. **A streamed turn must equal its reload.** The streaming path
    (`streamReducer.ts` via `useAgentSocket`) and the replay path
    (`buildTimeline` over persisted entries) produce the same `turn.parts`;
    `timeline.test.ts` pins it, and intentional differences are asserted
    there. A new part type or field lands on both paths plus `timeline.ts`.
17. **Terminal run events reconcile against the store.** Every terminal
    handler (output/error/cancelled) applies its optimistic parts, then
    reloads the persisted timeline as the authority. The one exception is
    `guardrail_tripwire`, which keeps the retracted-answer view the SDK never
    persists; a new exception is listed here (`useAgentSocket.ts`).
18. **The streaming block patches the DOM; user intent beats the pin.** Live
    text is morphdom-patched, never innerHTML — node identity keeps a selection
    alive across deltas (`StreamingMarkdown.tsx`). The pin follows growth,
    late-rendered height included, and yields to an upward wheel/drag, a
    changing selection or a press in the log; a stale selection never blocks
    re-sticking, and your own send re-pins (`useScrollToBottom`, `lib/hooks.ts`).
19. **A person's message wins over a paused approval, a machine's turn waits
    it out; a branch move obsoletes every client view of the old path.** A
    send or cancel abandons the paused run (decisions §5.68); a trigger's turn
    or a wake-up stays owed. Regenerate and attempt-switch are server-side
    appends (`POST /sessions/:id/branch`) reconciled by refetch, an off-path
    approval kept but out of view; `409` while a run is live (invariant 82).

**Background tasks**

20. **A task is a durable entity; a run is one execution of it.** The row
    carries `run_id` (the current attempt); events carry `task_id` and
    `attempt`, so clients route by run id and key task state by task id. The
    transcript lives in a hidden child session; the spawn target is the handoff
    graph's config (invariant 75). Task events use the chat runs' bus, cursors,
    approval persistence and retention — never their own transport.
21. **The spawn card's durable truth is an appended update entry.** A state
    change APPENDS an update addressed to the spawn call's id; the read folds
    it in — non-empty fields, terminal only, never backwards (`task_env.go`,
    `entry_store.go`; live mirror `syncTaskCard`). Status never comes from the
    hub after the fact. The parent wakes through a `[task-notification] `
    user-role input that never renders and carries no privileged behavior.
22. **The right side panel is a single-instance Inspector.** The trace list,
    one run's trace, context usage, the task list and one task's detail are
    lenses of one panel; a new surface is a new lens. A span's summary loads with the session, its
    payload only when expanded (`loadSpanPayload`); task detail tails live
    events only while open. Run lineage is `trace_events.parent_run_id`, never
    derived from task rows, notification text or the rendered timeline.
23. **A task's terminal state is written exactly once, via row CAS**
    (decisions §5.54). `Finalize` wins only while the row is non-terminal,
    stop and approve race through the same CAS (`Finalize` vs
    `ReclaimWorking`), and `task_status` trusts only the row — a hub-terminal
    run whose row has not landed is still `working`. A new publisher of
    terminal events gets an atomic hub transition, never a third compensation.
24. **One entry in, the same entry out.** `entries` stores whole
    `session.Entry` JSON with only query columns lifted out, and the server
    never re-derives a display, role or provenance at read time. Compaction
    soft-deletes and appends a checkpoint that extends the branch as it stood
    — never moving the tip — and the timeline stays decoupled from the fold:
    folded entries render in full, the checkpoint inline (`compaction_adapter.go`, `entry_store.go`).
25. **Schema changes ship without migrations.** `CREATE TABLE / INDEX IF NOT
    EXISTS` is the whole story: a structural change means dropping and
    recreating the database, and ALTER TABLE machinery is never added.
    Startup probes every model and every UNIQUE index by shape, so an old
    table or index fails fast with a "delete and recreate" message — the
    models and `schemaIndexes` are the schema version (`store/schema.go`).
26. **Where a session stands is stored, not folded.** The branch tip and
    highest sequence live in `append_points`, written inside the transaction
    that moved them (`appendTo`, `Clear`, `pop`, `ForkSession`, the compaction
    fold); `foldAppendPointIn` is the definition they must agree with, field
    for field. A missing row falls back to the fold, never to "empty". Only a
    read that already holds every row folds it: `GetEntries`, and the model's
    view (`tipOfRows`).
27. **A session's `workspace_id` binding is immutable and server-authoritative.**
    The first workspace-carrying run binds it (`BindWorkspaceIfEmpty`): no unbind,
    rebind or PATCH, the run overrides what the client sends, and no workspace
    means no sandbox tools. It binds WHICH tree, not the container's
    configuration: environment and image are content, editable while bound,
    reaching sessions at their next run (`bridge/binding.go`, `sandboxes/manager.go`; decisions §5.32, §5.33, §5.66).
28. **Every figure in the Context panel says which ruler it is on, and they
    are never mixed.** `/sessions/:id/context` reports the provider's window
    counts for the last call, `compaction_tokens` (what the pass compares,
    `ActiveContextTokens`) and character estimates for the transcript and
    prompt — never for arithmetic against the others. The panel draws one bar
    with the threshold as a tick, an estimate as two figures behind `~` (`store/context_report.go`, `ContextPanel.tsx`).
29. **A workflow execution is a task, advanced from the run's teardown, never
    from the starting call's callback.** A step is an ordinary run; `postRun`
    — reached by every segment, fresh or resumed — hands the outcome to the
    SDK task manager, which asks the driver (`bridge/workflow.go`). The advance
    is `Store.Advance`, a CAS on `(status = working, run_id)`: a superseded
    attempt cannot drive it, and an interrupted outcome (a pause) moves nothing.
30. **A workflow runs off the session that asked for it, and starts only
    with a brief written by someone who read that session.** Steps run
    on a hidden child session sharing the parent's sandbox; the result comes
    back through a wake-up. The brief comes from the agent (`spawn_task`,
    matched on a required `description`), the person (the manual start) or a
    trigger's author — never a bare button. The call's card is the execution's (`bridge/workflow.go`).
31. **An execution's state logs every step launched.** `state.step_runs`
    records each `(step, run)` the launcher started, written under the same
    `Advance` CAS as the row; the lap bound and `MaxStepRuns` count launches,
    and an ending's outcome lands in the `Finalize` write so the log and the
    terminal status cannot disagree (`store/task_store.go`).
32. **Delivery is a debt, not a call, and one waker owns it.** "Session S is
    owed a turn carrying P" is a `wakeups` row, written with the task's
    terminal status and drained when the session can take a turn — the end of
    any run on it, and startup after `FailOrphans` (`bridge/waker.go`). One
    turn pays debts with the same inheritance, including the IM parent run.
    A failed wake leaves a durable entry (`bridge/partial_turn.go`).
33. **Plan mode is a restraint, so only a person turns it on, and it belongs
    to the session.** The switch is the run request's `plan` field (`/plan
    <message>`, `/plan off <message>`), applied inside the run reservation;
    absent leaves the phase alone. Never an agent setting, never the model's
    decision. The phase is the materialized `sessions.planning` column,
    cleared by an approved `submit_plan`, copied by a fork (decisions §5.53).
34. **A background run is built without what only a chat has, and is told
    nobody is reading.** No plan mode (a person's switch, invariant 33), task,
    memory, history or workflow-authoring tools; the checklist comes along
    when the agent has one (invariant 91); `BackgroundInstructions` is its
    suffix. A trigger's turn and a wake-up are chat runs. Background is "a
    task's child session". Fail closed on a lookup error. IM also needs grants (121).
35. **A step's approval is answerable from the session that asked.**
    `GET /sessions/:id/approvals` includes the approvals paused inside this
    session's tasks, tagged with their task, so the chat is the one approval
    surface. The pause itself is invariant 37's.
36. **A finished piece of background work leaves the transcript and enters
    the panel.** The Tasks panel holds tasks and workflow executions in one
    list, seeded by the durable rows and kept current by `task.updated` (a
    workflow's status is the task's); its detail lens is the child session's
    transcript and trace (`BackgroundPanel.tsx`).
37. **A step a person must approve is a pause of the task, filed as an
    approval — not a run.** A `pause_before` step files a pending approval of
    kind `step` under the claimed run id and marks the task `input_required`
    in one transaction; a decision is one transaction too (`ClaimApproval*`),
    so racing decisions cannot both land. Listing, the reaper and a stop apply
    unchanged; `task.updated` is broadcast (no run stream). Never a `RunState`.
38. **The chat's session scope is four contexts, split by how often each
    moves — and what moves per streaming delta is in none of them.**
    `ChatSessionState`, `ChatActions`, `ChatTaskLookups` and the background
    items are separate contexts (`ChatSessionContext.tsx`); `streaming`,
    `reasoning` and the live turn's `parts` stay props of the one live
    `TurnBlock`. Deep components use the `useChat*` hooks, never passed props.
39. **A workflow definition the model writes lands only through an approved
    `save_workflow`, names steps rather than ids, and never reaches a
    background run.** `save_workflow` carries `NeedsApproval` itself, not via
    `approve_tools`; `NeedsApprovalFunc` runs the write's own resolve, so an
    unsaveable proposal executes into a refusal and a store fault still asks.
    Per-agent opt-in (`behavior.workflow_authoring`); chat-only (`bridge/agent.go`).

**Configuration**

40. **A global setting is one entry in the registry, and everything else
    derives from it.** `internal/settings` names every key, kind, default and
    presentation; the backend reads through `settings.Reader` (no reader has
    its own fallback), masking is `Kind == secret`, the panel renders the
    served table. Standalone switches save individually. Image uploads save
    together (invariant 58). Defaults come from the registry (invariant 54).
41. **A destructive action confirms once, in one place.** Every Delete (sessions,
    skills, tasks, triggers, unrecognized settings), clearing a settings section
    and a scope flip (`lib/scopeFlipPrompt.ts`) go through `useCrud.remove` or
    the same Primer `useConfirm` dialog — never `window.confirm`, never a bare
    button. Discarding an edited form is one: every form's Cancel, the dialog's
    close paths and leaving the page ask while `UnsavedForm` reports edits (`lib/unsaved.tsx`).
42. **Ownership is sessions' owner column, configuration scope, or workspaces'
    per-user ownership — nothing invents a fourth scheme.** A hidden task
    session, a trigger or an approval takes its session's owner; configuration
    is host-owned or row-scoped — `scope` for visibility, `owner_id` for
    authorship (decisions §5.29); a working tree is a workspace (§5.28). Every
    mutation re-checks the pair (`409`); the matrix: [protocol.md](../reference/protocol.md#authorization).
43. **Shutdown is ordered, and every waiter is told.** The clock stops, then
    the maintenance loops, then every run is cancelled and waited for (its
    partial turn persists), every broadcaster is closed so SSE streams
    return, WS connections get `1001 Going Away`, and the listener drains for
    at most five seconds — a warning, not an exit status. The root context
    ends last, ahead of the deferred closes (`cmd/root.go`).
44. **Every per-sandbox operation goes through the backend.**
    `sandboxes.BackendFor` picks the implementation once; nothing else
    branches on the type string. Health check and rebuild are `Backend`
    methods; docker-only paths (Containers, Stop, Remove) refuse up front,
    naming the sandbox and its type. A rebuild is not universal: on E2B, where
    the sandbox is the storage, it is refused with the way out (decisions §5.34).
45. **A sandbox is one row, and only its identity freezes.**
    `SandboxIdentityChanged` covers the type and the destination, plus for
    e2b the fields a `/connect` resume cannot re-apply (`template_id`,
    `auto_pause`, `allow_internet`); editing one while workspaces live on it is
    `409`. Everything else edits freely and reaches bound sessions at their
    next run. There is no template entity — decisions §5.36.
46. **A delete that could not reclaim the storage still deleted the workspace.**
    `DELETE /workspaces/{id}` answers `200 {deleted, storage_error?}`: the row
    is gone whenever it answers, and `storage_error` names storage left for
    the operator — never an error status for a row that is gone.
47. **Retired 2026-08-31 with port previews** — decisions §5.35.
48. **Retired 2026-08-31 with port previews** — decisions §5.35.
49. **The top bar re-reads the sandbox state on the edges that move it.**
    `GET /workspaces/:id/sandbox` is read when the bound workspace changes, when
    the menu opens, and when a run starts or ends. Each refresh carries a
    sequence and only the newest for the current workspace lands; "Checking…"
    shows only on the first read, and a failed read keeps the last value or
    offers Start (`WorkspaceControls.tsx`, `ChatTopBar.tsx`).
50. **Wherever the UI names an agent, `AgentAvatar` draws it.** `avatar` is a
    path into the built-in catalog (`public/avatars/`, mirrored by
    `lib/avatars.ts`); the server rejects anything else. No avatar renders as
    the name's initial, never an icon; where only a name crosses the wire the
    protocol carries the config id beside it, and pickers use `AgentPicker`.
    Avatars are 20px inline, 32px on a two-line row and 80px on the agent form.
    In the picker, each picture fills its tile with the name overlaid near the bottom.
51. **Settings and the Workflows and IM hubs keep visited panels mounted.**
    Each panel keeps its scroll position and drafts. Hidden panels pause
    live updates. A tab switch checks the open dialog for edits. Leaving a
    hub checks all tabs and asks once (invariant 41). Cancelling browser
    navigation restores the current URL. Expanding Settings preserves
    the same dialog and drafts (§5.136, §5.137).
52. **A workspace-bound session transfers only to the workspace's owner.**
    `PUT /sessions/{id}/owner` refuses any other target with 409: the
    session's runs execute in the bound workspace's container, working tree
    and environment included, and reassigning a session must never hand one
    member's files and secrets to another.
53. **A sandbox type's semantics live in the store's kind descriptor; the UI
    offers capabilities from `supports`, never by sniffing `type`.** Every
    per-type answer comes from `sandboxKinds` (`store/sandbox.go`); a binary
    branch elsewhere is a wrong answer for a third backend. Every API row
    carries `supports`, derived and never stored; the per-type config form is
    the one legitimate type switch.
54. **A configuration value lives on exactly one of three planes, and the
    plane is decided by a rule.** A process flag is for what is needed before
    the DB and API exist or is security-load-bearing (`--token`,
    `--trusted-proxies`, `--audit-retention-days`); an environment variable is
    only a flag's fallback that keeps a secret off argv; everything tuned live
    is a DB setting (invariant 40). A convention the runtime already reads
    (`HTTPS_PROXY`, `DOCKER_HOST`, `TZ`) is honored, never mirrored (decisions §5.89). Tables: [configuration](../reference/configuration.md).
55. **A persisted MCP OAuth grant is bound to the config identity it was
    minted under.** An update that moves the endpoint, the auth mode or the
    client id clears the stored grant in the same transaction; a token minted
    under the previous identity must never silently authenticate the new one
    (`oauthIdentityChanged`, `handler/mcp_server.go`).
56. **An image attachment is stored as a reference; only the model boundary
    expands it.** Entries carry `agents-attachment:<id>`; a
    `hydratingProvider` around the run's ModelProvider resolves it against
    the current `s3_public_base_url` on every request edge, REST never
    expands, and a missing row degrades to `[image unavailable]` —
    decisions §5.42.
57. **Attachments enter through the composer alone, and leave only by the
    reaper.** `attachment_ids` exists on run creation (REST and WS) and
    nowhere else; a run accepting the ids binds them after checking owner, cap
    and the agent's `vision` flag. A session delete unbinds what no other
    session's entry references, and the reaper collects unbound rows past the
    24h grace, object before row (`RunAttachmentReaper`, `bridge/retention.go`).
58. **The attachment bucket is public-read by design, and the settings save
    proves it.** URLs are stable and unsigned (decisions §5.42). The section
    saves as one group; every non-empty save and Test probes end to end
    (signed upload, anonymous read, delete) and refuses on failure; an
    all-empty save clears it. The CSP's img-src follows the configured host
    at runtime (`SetImageHosts`, re-applied on storage-key writes).

**Store concurrency**

59. **A write that moves a session's append point takes the session row's
    lock first.** On PostgreSQL every transaction that reads or rewrites a tip
    opens with `SELECT … FOR UPDATE` on `sessions` (`EntryStore.lockSessionIn`),
    and the delete cascade takes the same lock before touching a child table,
    so the two cannot form a cycle. SQLite's single writer serializes by
    itself.
60. **An import lands each document in its own savepoint.** A multi-row write
    reporting per-row outcomes (`SkillStore.ApplyImport`) wraps every row in
    `tx.RunInTx`, so a refused row is that row's skip; on PostgreSQL a failed
    statement otherwise aborts the whole transaction (`25P02`).
61. **Settings uses one `PanelDialog` for personal sections, Resources and
    Administration.** Narrow screens open a directory. Members see Server settings
    directly. Team admins can filter each shared list by owner, starting on Mine.
    All includes every member's rows. Token mode hides the filter and Members.
    Opening Settings pushes one history entry over the current view. Selecting
    a section or returning to the directory replaces it (`layout/PanelDialog.tsx`).
62. **A span's payload is content-addressed per session, and lives and dies
    with the session's trace.** Payload elements are stored once per session
    in `trace_blobs` under their sha256, so delete, fork and retention are
    whole-session operations with no reference count (decisions §5.50). Two
    retention layers: row retention drops a rowless session's blobs;
    `trace_payload_retention_days` strips an idle session's (nulling `layout`/`refs`).
63. **One instance per database, enforced at startup on PostgreSQL.**
    `AcquireInstanceLock` takes a database-wide advisory lock before the orphan
    sweep, so a second instance is refused rather than failing a live one's
    running tasks (`store/db.go`; multi-instance is scope.md's Roadmap). On
    SQLite it is a no-op: the listen address is bound before the database is
    opened (`cmd/root.go`), which refuses a second start on that address only.
64. **Memory is one table by scope, and each rule has one home.** A row's
    `scope_kind` (global, user, agent, session) decides who writes it over the
    API and its limits, from `store.MemoryPolicies` (decisions §5.62); which scopes
    are injected is `memoryInstructions`' allow-list, and what the
    model may write is the bridge's `memoryScopes`. Session rows follow their
    session (a fork copies, a delete cascades), agent rows their agent.
65. **A reset checkpoint carries the session memory and keeps the newest user
    message, and one pass serves every trigger.** In reset or hybrid mode the
    threshold, `Compact now` and the model's `new_context` all run
    `resetPass` (`compaction_adapter.go`), which never calls the summary
    model for the fold and supersedes the last reset. The mode is the
    agent's, needs compaction enabled, and turns the memory and history tools on.
66. **Switches apply immediately. Checkboxes belong to a draft.**
    Settings, Workflows and IM editors compare the draft with its initial
    values, including button selections and defaults for omitted fields.
    Reverting edits clears the discard prompt. Enabling sensitive trace or
    debug logging requires confirmation. Read-only details show values as
    text (§5.136, §5.137).
67. **The `system_prompt` setting wraps an agent's instructions unless the
    agent overrides it.** `behavior.override_system_prompt` sends the agent's
    own text alone, empty included (`layerInstructions`, `bridge/agent.go`),
    and the Context panel then lists no System prompt layer. Memories, the
    sandbox prompt, the skills index, the plan preamble while planning and a
    background run's suffix are other layers, unaffected and listed by the panel — decisions §5.65.
68. **The sidebar has two shapes and one divider.** A button in the 48px
    desktop header toggles a 260–400px list (default 300px) and a 48px rail.
    Dragging snaps shut past the minimum and opens farther out. Only snaps animate.
    Keep the list mounted, Search and New above, and Workflows, IM (admins only)
    and the account menu below. The mobile drawer has no rail and keeps focus
    inside while open (`AppShell.tsx`, `useResizablePane`, §5.149).
69. **A session is made by its first message, never by New.** The
    sidebar's and the rail's New open an empty composer; the send that follows
    creates the session (`app.tsx` handleSend, `/workflow` alike). A form
    that needs one — a trigger, a Run… — offers "New session" as a choice and
    makes it on Save, so a cancelled form leaves nothing and two triggers never
    share one; a trigger's is named after what it starts (`lib/sessionTitle.ts`).
70. **A trace span keeps the attachment reference and lists the attachments
    beside it.** Its payload carries `agents-attachment:<id>` as the entry did;
    the span endpoint, the full listing and the live `trace.span` event add
    `attachments: [{id, url}]` resolved against the current public base, as
    entries and `run.started` do — never a rewritten `image_url`. The panel
    resolves a part through that list (`TracePayload.tsx`).
71. **A credential the store cannot resolve is not a wrong one.** An
    `AuthFunc` answers `server.ErrUnauthorized` for a wrong, expired or
    revoked bearer and any other error when it cannot tell; only the first is
    `401` and charges the guess budget, the rest is `503 unavailable`
    uncharged, and an open WebSocket's `Recheck` keeps the connection and
    asks again on the next frame (`server/auth.go`, `server/ws.go`).
72. **A hidden session needs a task or a scheduled execution.** The hourly
    sweep collects sessions with neither reference after the spawn grace.
    `task_session_retention_days` takes a finished task and its transcript
    together. `SweepSchedules` keeps unresolved deliveries and collects
    closed, unpublished conversations after seven days (invariant 120).
73. **A reconnect never leaves a loaded session stale.** The socket coming
    back re-reads the session on screen (timeline under its live tail, task
    rows never moving backwards, stored trace rows winning), unmarks every
    other loaded one so its next select refetches, and relists the sidebar,
    whose statuses replace what `session.status` announced. Hidden, it relists
    at once and re-reads the rest when next visible (`resyncSessions`).
74. **A person reads "session".** Every label, empty state, toast, dialog
    title and column a person sees names the thing a session — never
    conversation or chat; the code, the API and `session_id` were already
    that word. A list's blank state says why it is blank: nothing yet (and
    how to add one), the Mine filter, or a search that matched none
    (`features/settings/listEmpty.ts`).
75. **`spawn_task` uses the target ID offered to the model.** Ordinary chat
    offers the entry agent's handoff graph (`tasks.SpawnTarget`, §5.72).
    IM offers the installation's selected agents and workflows and disables
    direct handoffs. Resolve names within the offered set. Reject ambiguous
    direct targets to keep a namesake from receiving the task (invariant 121).
76. **The sidebar orders by what the session said, not what it is called.**
    `updated_at`, the listing's sort key, moves only when the transcript
    does (a run's per-turn persist, `touchSessionIn`) or the plan phase
    flips. A rename, a pin, an unpin and the generated title leave it alone:
    naming a month-old session does not carry it to the top, and unpinning
    returns it to where its last message left it (`SessionStore.UpdateFields`, `NameIfDefault`).
77. **Composer drafts belong to the signed-in account.** Wait for `/auth/me`
    before opening text, image references and picks. A refused send keeps
    the draft. An accepted one consumes only what it sent. On first send,
    `adoptNewSessionPrefs` moves the submitted picks to the new ID. New
    remembers the last explicit agent and starts without a workspace.
    Deletion clears that session's drafts and picks (decisions §5.64b).
78. **A name the workbench makes for a session is 40 characters at most, by one
    rule.** `store.ClipName` cuts to 40 runes with an ellipsis as the last: the
    generated title and its first-line fallback (markdown wrapping the whole of
    either is stripped first) and a workflow's `<workflow>: <brief>`; the form
    that names a session ahead of its start mirrors it (`lib/sessionTitle.ts`).
    A fork's base is clipped so its `(fork N)` suffix fits a rename's 256.
79. **A failed list read shows the error and Retry on the visible page.**
    Use `LoadError` above cached rows. Reserve empty states for successful
    reads and toasts for writes. A shared dependency such as IM connections
    must offer the same recovery on each affected tab. Keep open drafts
    mounted across refresh failures.
80. **A numeric form field holds a string while editing and parses on save;
    empty means the server's zero value, never a literal 0 in the box.**
    `numberDraft` seeds it; `parseWholeNumber` reads it back — an empty box is
    0, a negative stays (`-1` = unlimited retries) — and what is not a number
    of the field's kind refuses the save with the field's name; a quantity with
    a fraction (cpus) reads through the decimal reader (`lib/numericField.ts`).
81. **A terminal tab's lifetime is its shell's: closing the tab ends the
    session, hiding the panel keeps it. The panel's close control hides.**
    The panel stays mounted while hidden and its control is a chevron labelled
    "Hide terminal panel"; only a tab's own X (or the page) ends that shell
    (`TerminalPanel.tsx`, `TerminalView.tsx`).
82. **A session transfers or branches only at rest: no run is live on it or
    on any hidden session serving it, and the hub fences the whole tree for
    the write.** `PUT /sessions/:id/owner` and `POST /sessions/:id/branch` run
    inside `Runner.WithSessionTreeFenced`: a live run anywhere in the tree is
    `409`, register and resume refuse the fenced sessions meanwhile, and the
    release drains their wake-ups so a refused debt is paid at once.
83. **The budget notice follows the configured window for both protocols.**
    The Messages exception is retired. With a positive context window and
    a measured token count, the notice rides on the input (§5.60).
84. **Work a trigger started runs on its own grants, not on a person's standing
    trust.** A trigger's turn, the tasks it spawns, a trigger-started
    workflow's steps and the wake-ups that report them each start with none:
    a gated `exec_command` asks until that run's own cards say otherwise
    (`once` one call, `same` that command, `all` the rest of the run). The
    grant lands on the session too, for the person's turns (decisions §5.75).
85. **Text no person typed reaches the model as data with its source.** A
    trigger's payload rides in an `<external>` block after the author's brief,
    its closing tag escaped, followed by a fixed not-the-person line; a task's
    notification closes with the same statement. No tool the model can call
    resolves an approval. Delimiting is mitigation, not defense (decisions §5.80).
86. **Session status is independent of selection.** Row icons, the rail's
    approval dot, the page title count, spoken updates and desktop notifications
    use listed statuses with later `session.status` events taking precedence
    (invariant 3). The dot and count include sessions outside the active filter.
    Notifications require a click to opt in per browser and a hidden page
    (`lib/attention.ts`, `useSessionAttention.ts`, §5.149).
87. **An approved plan is the session's `approved-plan.md`.** The approval
    that unlocks the run writes the plan into session memory under that key,
    marked `plan_approval`; a failed write is logged and the unlock stands.
    The model cannot change, delete or move this key or target it with a
    move. A later approval replaces it (`bridge/approvals.go`,
    `store/run_memory.go`).
88. **Replay follows the destination.** Drop remote item IDs and Responses
    reasoning on a model or recorded provider change. Forks preserve
    provider IDs. Keep Chat turn IDs and scoped markers for the adapter to
    check against the destination provider, endpoint and model. Tool call
    IDs survive. Omit legacy thinking and model-only markers. Handoff and
    compaction transcripts omit reasoning (§5.134, §5.147).
89. **An MCP tool is usable while planning only when its server's config
    names it.** `HTTPMcpConfig.ReadOnlyTools` lists the tool's own name; the
    build prefixes each with the server's name and adds them to `Plan`'s
    allow-list (`bridge/agent.go`, `planReadOnlyNames`). The server's
    `readOnlyHint` admits nothing on its own — decisions §5.53.
90. **Plan's refusal outranks the approval mode, which outranks the list.**
    A planning call is refused in `OnInvoke` and asks no one; past that, the
    agent's `approval.approval_mode` decides per tool (`on_change` asks for
    exactly what `BuildResult.ReadOnlySet` does not admit, `always` for all,
    `exec_command` always through its per-command gate), and `approve_tools`
    can only add a question (`bridge/approval_mode.go`) — decisions §5.85.
91. **A checklist's latest state is its run's session `checklist.md`.** Each
    accepted `todo_write` writes the list, as markdown, under the session of
    the run that made the call — a task's own, never the parent's its run
    context names (`bridge/agent.go`, `Runner.keepChecklist`); the task lens
    reads it from there, and a reset carries it along. The write is best
    effort: a failure is logged and the call succeeds — decisions §5.82.
92. **Themes are local to the browser.** Preferences → This browser offers Light, Dark and
    System above seven swatches (`AppearanceSection.tsx`). A fixed mode follows the chosen swatch.
    System remembers one per mode. High contrast applies to both. Changes apply immediately
    and persist in localStorage even for read-only members. Only `<html>` carries Primer's three
    theme attributes (`index.html` before first paint, `ThemeProvider.tsx` after). Code and terminal
    colors use its tokens. Light and dark ship in the bundle. The other twelve files load on demand.
93. **`/sessions/:id/context` makes no network call.** Every figure comes from
    rows a run wrote: the entries' lifted columns and the `context_profiles`
    snapshot, MCP tool buckets included — the build sizes each server's listing
    (`measureMCPTools`, bounded) and a server that did not answer is
    `unavailable`, never zero. What a server exposes now is the MCP settings'
    own listing — see decisions §5.91.
94. **The Inspector keeps the lens icon, name and count in its header.**
    The detail back row and the IM source row share a height and bottom rule.
    Keep the 8px live dot, kind, ID and figures on the back row. Actions,
    extra tags, tabs and notices flow below. Item labels stay in the list or transcript.
    Back restores the row and scroll position. Closing returns focus to
    the corresponding session header button (decisions §5.92, §5.138).
95. **Scrolling through the transcript leaves the composer's height unchanged.**
    Refit the draft when the column width changes, even without an edit.
    The draft and queue scroll independently, keeping tools and the checklist
    visible. Reserve the floating `ComposerDock` height (`--dock-h`, decisions §5.94).
    More than a third of a view from the bottom, Jump to latest appears until
    following resumes. Its arrow turns to dots while a run is active.
96. **A background command is a task of kind `command` on the exec_command
    call's card.** `exec_command` with `background: true` spawns the row
    (`Kind` command, `ToolCallID` the call's); the launcher runs it on the
    parent's workspace sandbox with no agent and no hub run; a stop kills it; its
    ending wakes the parent; its retry ceiling is one. The flag is offered only
    in chat with `behavior.background_commands` and any required IM grant. A
    sandbox stop ends the workspace's commands first — see decisions §5.97.
97. **The card that started a task is its anchor.** A card whose display
    carries a `task_id` — `spawn_task`'s, or `exec_command`'s run in the
    background — offers Inspect, wears the task's status and its result from
    the same projection (invariant 21), and offers Retry only under the ceiling
    the server sends (one for a command: never). A background `exec_command`
    is tagged `background` on its approval card and after; the task lens of a
    command is the line and its verdict, with no transcript or trace tab.
98. **`todo_write` reads a JSON-encoded list as the list.** `todos` sent as a
    string holding the array is decoded once more before the item checks; a
    string holding anything else is refused with the array shape named
    (`bridge/checklist_tool.go`) — decisions §5.99.
99. **A Settings item's description is one line on desktop.** A field caption
    or switch-row description fits its column at desktop width; detail past
    that line belongs in the docs, not under the field. Text a server or a
    person supplies (an MCP tool's, a skill's) is clipped to one line, whole on
    hover. `TestDescriptionsFitOneLine` holds the settings registry to it.
100. **A handler returns its failure; one table answers it.** A REST handler is
     `func(*gin.Context) error` mounted through `wrap`, a helper that can refuse
     returns the error, and nothing writes an error envelope itself. `classify`
     (`handler/apierror.go`) maps once the store's sentinels and the bridge's
     refusals to start or resume work on a session; a handler maps only the
     errors its own operation owns — decisions §5.101.
101. **The server is built with its tags.** `nomsgpack` and
     `validator_novalidatefn` (the Makefile's `TAGS`, `.goreleaser.yaml`) keep
     the linker pruning unused methods; a new build definition carries both,
     and `scripts/binary-size.sh` fails CI when the binary outgrows its budget
     — decisions §5.102.
102. **A delete that references can refuse is decided under the row's
     lock, on both dialects.** The delete takes `lockRow` on the row and counts
     the references inside that transaction; every write that references the
     row takes at least `shareRow` on it in its own. A guard in the statement's
     WHERE (`NOT EXISTS`) is not that lock: under READ COMMITTED both commit
     (decisions §5.28).
103. **A store exports a generic write only where it is the whole
     contract.** `CrudStore`'s writes and the scoped helpers (`setScopeOf`,
     `setOwnerOf`, `deleteOwnedBy`) are package-private. A store that guards,
     cascades or column-scopes a write exports that method and no forwarder
     beside it: no plain `Delete` on agents, workflows, providers, sandboxes or
     workspaces, no plain owner transfer on agents or providers — decisions
     §5.107.
104. **The bridge's dependencies are checked once, at construction.**
     `bridge.NewRunner` refuses an `AgentDeps` missing a field the composition
     root injects (the stores as one `store.Stores`), and bridge code then
     calls them without a nil check; a dependency production may lack is
     declared optional on its field (none is today). The hooks the WS handler
     wires afterwards (`OnRunAttach`, `OnBroadcast`) stay "when set" — see
     decisions §5.108.
105. **A flag is read once, into the config.** `loadConfig`
     (`cmd/config.go`) is the only reader of the command's flags and of their
     environment fallbacks; `serve` and the wiring functions take the `config`
     it returns. A flag error that needs no database is refused there, before
     the address is bound; `--trusted-proxies` alone is checked on the engine
     (`trustProxies`), still ahead of the orphan sweep — see decisions §5.109.
106. **An `EntryStore` is one session's.** It is built for a `session.Ref`
     (`NewEntryStoreFor`, or `SessionStore.OpenEntries` from an id) and every
     method reads and writes that generation: none takes a ref, and no handle
     owns no session. A read across sessions belongs to the store of the table
     it starts from (`SessionStore.EndedInError`) — decisions §5.117.
107. **The per-parent task cap has one gate.** `max_tasks_per_session` is
     checked by the SDK task manager at spawn and retry, under the parent's
     spawn lock; the run hub admits a task's run without counting, so the cap
     never refuses a running execution its next step — decisions §5.118.
108. **A fold applies only where its checkpoint is.** The model's view drops
     an entry only when a checkpoint on the ACTIVE branch names it
     (`ExcludedIDs`); a branch that leaves the checkpoint behind reads those
     entries again, and its own pass folds them. `entries.compacted` only
     spares the read a body, and a fork renames what its checkpoints name
     (`dropFoldedIn`, `foldedOn`, `renameFolded`) — decisions §5.119.
109. **A pass that folds a checkpoint hands its summary on.** The summaries of
     the checkpoints a pass folds ride ahead of the transcript its summary
     model reads (`checkpointSummaries`, `withEarlier`), for a summary pass
     and a hybrid recap alike, so the new checkpoint covers what the old ones
     did. A prefix with no item in it is not summarized again.
110. **A trigger's delivery is owed before it is started.** Each tick or signed
     call pins its session and agent or workflow in a unique trigger wake-up.
     Disabling or retargeting retires outstanding work and keeps replay keys.
     The waker (32) claims up to one delivery's size before starting. A busy
     session defers automatic agent turns and refuses a manual agent turn
     (`bridge/triggers.go`, decisions §5.121 and §5.121b).
111. **A tick missed while down is made up once, at start.** A cron trigger
     whose schedule had a tick due since `updated_at` — which a recorded fire
     and an edit both move — is delivered one, keyed by that tick's time, as
     any tick is (invariant 110): never one per tick missed, and none for a
     trigger switched off or changed since (`TriggerScheduler.catchUp`) —
     decisions §5.122.
112. **A person's memory is theirs alone.** A `user` row is listed, read,
     written and deleted over the API only by the person its `scope_id` names
     — not by the admin — and is injected only on runs that person owns
     (`memoryInstructions`); a run's `user` scope is its owner's whatever id a
     call names (`RunMemory.scope`). The model writes it only where the agent
     sets `memory_user_write` — decisions §5.123.
113. **A memory decision covers exactly the proposed change.** Five mutations
     require individual decisions whenever approval applies. A pause pins the
     target versions, including every file in a directory deletion, until the
     tool commits. A read-only mount stays read-only. The build sends paths
     and the index only when that agent has a reader — decisions §5.124.
114. **The installation owner alone reads IM sessions.** Scope lists, search,
     admin views and notifications before disclosure. The pinned team and app,
     location, session generation, run initiator and destination come from
     server records. A private fork drops the mapping and workspace. The
     first DM includes the disclosure, even for a scheduled post. Only a
     confirmed delivery satisfies that obligation (§5.125). Before sending a
     DM image to a model, require a posted disclosure covering the current
     provider revision. Recheck the complete ordered upload list and the
     verified primary model on each segment. Never submit a partial set.
     Clear all file references when the run ends.
115. **IM restrictions follow the session.** Include local runs, explicit
     steering and approval resumes. No personal memory, standing grants or
     unlisted MCP servers. Use the same Slack tool filter for the MCP
     preview and discovery. Workspace mutations require review. A location's
     chat files survive the deletion of its last conversation.
116. **One receipt precedes one independent request.** Commit the installation,
     channel and message timestamp before acknowledging the envelope. Claim
     after reservation. Only a persisted input advances history. A paused
     request keeps its thread position while releasing compute (§5.126).
     A retryable access lookup keeps that position. Retire a permanently
     unreachable request so it cannot block later work.
117. **Execution and delivery settle separately.** Commit checked results and ordered
     posts together. Retry only the same segment's write or versioned receipt (§5.129b).
     Never rerun tools or post local output. Stalled sends become unknown and block the
     thread until verified or resolved. Verify a lost root with the sending app's delivery
     reference in the original conversation. Match bot, file ID and thread for uncertain
     shares. Never resend or replace them with text. Exclude verified shares from history replay.
118. **A relay preserves its originator.** Only the verified final fragment
     can address peers, only in its channel thread. Recheck the independent
     user grant per recipient. A human timestamp opens a generation once.
     A peer receipt and its shared hop consume one transaction (§5.127).
     Only the run recorded as stopping the generation may acknowledge that
     stop on behalf of a peer.
119. **Each pause has its own decision version.** An IM decision pins the
     session generation, run, approval version and call. A Slack action also
     proves membership and matches the posted card. Retirement removes
     authority immediately, independently of the remote edit (§5.128).
     A designated DM reviewer gets a separate receipt and button reference
     for the same interruption. Verify both DM participants independently.
     Keep the result and the original request in the requester's thread.
     Keep approval expiry distinct from a user cancellation.
120. **A recurring schedule opens a thread at the first receipt.** Each tick
     or manual request has one execution. Only its first part may open a
     thread. Commit the receipt, mapping and visibility together. The owner
     can review pending approvals before publication. A site pause retires
     those approvals and withholds outstanding proactive work across resume.
     In-flight requests still need reconciliation (§5.129). A one-time
     follow-up stays in its original thread generation. Rescheduling can
     withdraw only an unclaimed start and preserves the creation request ID.
     A connection revision invalidates pending checks. The clock expires
     queued checks 15 minutes after the due time, even offline. This limit
     applies only to starting the run.
121. **IM tasks answer to the original run.** Check the installation's task
     grants, parent generation and destination again on execution, retry,
     approval and wake. Group results by parent run. Only that parent's
     wake can post, and only to a verified thread (§5.130). Keep a scheduled
     result pending through recoverable delivery failures. Release it after
     all fragments have receipts. Abandonment or revoked access cancels it.
122. **Session tools direct only visible, local children.** Reads stay with
     the same owner and mode, and for IM the same installation and place.
     Send and stop require a direct creation edge, matching generation,
     agent and workspace. Orders reserve the session before consumption
     and confer no standing command grants (§5.130).
123. **Decisions bind to the reviewed pause.** Match the run, version and
     unique call ID for every new approval, including tasks and workflow
     steps (§5.128). Approve all also requires the session's own run and
     the exact eligible call IDs. Check the restored interruptions and
     claim the same persisted calls. A late reply may update only cards
     from that pause (§5.133).
124. **Model retries follow the resolved adapter.** When enabled, the
     primary provider uses its classifier and delay hints. An ordinary
     invalid request fails on the first attempt. The SDK's attempt and
     streaming limits still apply (§5.135).
125. **Mobile actions keep distinct tap targets.** Up to 767px wide,
     sidebar, Inspector, Workflow and IM action buttons are 32px high.
     Icon buttons are 32px wide. Reserve at least 44px in each direction
     for each target, including each half of a split button. Keep the IM
     source row and the detail back row at 44px plus the border (§5.139).
126. **Keep auxiliary fields distinct in the UI.** Use spacing for fields
     that can wrap. Reserve decorative middle dots for compact, single-line
     pairs. Keep actions separate and show long explanations on their own
     lines. Preserve zero values, user punctuation and wire formats (§5.140).
127. **A workbench link identifies the visible view.** Hub buttons open the
     default tab at the hub root. Inspector details append an ID to the list
     path. Only a recognized view or `#/` can host Settings. Use `?settings`
     for the mobile directory or `?settings=<tab>` for a section. See
     `lib/route.ts` (§5.141) and the [bookmark examples](../tutorial/workbench.md#bookmark-a-view).
128. **The provider type selects the protocol.** Only the empty type
     defaults to `openai`. An unknown type remains visible for repair and
     cannot make requests. `chat_completions` uses an API key. Only
     `openai` allows ChatGPT login (§5.143).
129. **Replay uses the traced generation settings when present.** The
     sensitive-data switch, payload limits and retention apply to model
     settings including `extra_body`. HTTP header and query overrides stay
     out of Replay. An explicit empty object clears defaults. Use the
     traced agent configuration ID. Only a unique name on a trace without
     an ID permits automatic selection by name (§5.145).
130. **A pinned fallback keeps its model.** Omit the primary's
     `extra_body.model` only for attempts with an explicit fallback model.
     Keep other options and the original settings intact (§5.147).
131. **An approval resumes the agent that paused.** Keep the entry ID
     to rebuild the reachable graph under the session owner's access.
     Resolve saved references by configuration ID before claiming the
     pause. Accept older names only when unambiguous. An unresolved
     reference leaves the approval pending (§5.148).
132. **Long tool output shares the transcript's scroll area.** Preview
     the live tail or both ends of the result. Keep the call and its
     steps open for a reader through completion and history sync. An
     explicit view of earlier progress stays a snapshot until dismissed.
     Copy includes hidden text. Approval inputs stay intact (§5.150).
