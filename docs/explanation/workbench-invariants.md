# Workbench design invariants

Each rule has a permanent number. Code and [design decisions](decisions.md)
cite it as `invariant 42`. For public contracts see the
[API](../reference/protocol.md) and [SDK spec](../reference/spec.md).

- [API contracts](#api-contracts) · [Startup and configuration](#startup-and-configuration) · [Credentials and connections](#credentials-and-connections) · [Storage and concurrency](#storage-and-concurrency)
- [Ownership and session changes](#ownership-and-session-changes) · [Live chat and reconnects](#live-chat-and-reconnects) · [Providers and replay](#providers-and-replay) · [Memory and context](#memory-and-context)
- [Approvals](#approvals) · [Tasks and workflows](#tasks-and-workflows) · [Triggers and automation](#triggers-and-automation)
- [Workspaces and sandboxes](#workspaces-and-sandboxes) · [Images and attachments](#images-and-attachments) · [Forms and navigation](#forms-and-navigation) · [Slack and IM](#slack-and-im)

## API contracts

| ID | Rule |
|---|---|
| 1 | Config blobs are JSON objects. List fields are arrays. Neither needs a second JSON decode. |
| 2 | List rows include all edit fields unless the form fetches the full row before editing. |
| 3 | The server computes status and login flags. Panels render the returned values. |
| 4 | Match handler annotations to responses. Regenerate the spec and the complete client directory. Verify operation identities with `TestRoutesMatchTheOpenAPISpec`. |
| 160 | A reviewed configuration write checks the original incarnation and counter under the store lock. Lock a database-backed [writer’s account and credential](../reference/protocol.md#authorization) before the target. Advance once on success. A cascade also checks the reviewed set. Never recover a conflict by silently replaying the write. |
| 15 | Define WebSocket constants in `internal/protocol` and mirror them in `src/lib/protocol.ts`. REST error mapping stays in Go. |
| 100 | Mount error-returning handlers through `wrap`. `classify` maps shared store and bridge errors. Handlers map only operation-specific errors. |

## Startup and configuration

| ID | Rule |
|---|---|
| 40 | `internal/settings` defines keys, kinds, defaults and labels. Read with `settings.Reader`. Mask secrets by kind. Save independent switches separately and image settings together. |
| 43 | Stop scheduling and maintenance, cancel and join runs, persist partial turns and close broadcasts. Send WebSocket 1001. Warn if draining exceeds five seconds. Cancel the root context last. |
| 54 | Use [flags](../reference/configuration.md) for startup and security settings, environment fallbacks for secrets and database settings for live changes. Honor runtime variables such as `HTTPS_PROXY`, `DOCKER_HOST` and `TZ` directly. |
| 63 | Run one server per database. PostgreSQL takes an advisory lock before orphan recovery. SQLite only rejects a second listener on the same address. |
| 101 | Build with `nomsgpack` and `validator_novalidatefn` in every release path. Enforce the binary size budget with `scripts/binary-size.sh`. |
| 104 | `bridge.NewRunner` validates all required `AgentDeps` at construction. Mark optional fields explicitly. Attach and broadcast hooks remain optional. |
| 105 | Only `loadConfig` reads flags and fallbacks. Validate before binding, except trusted proxies, which the engine validates before orphan recovery. |

## Credentials and connections

| ID | Rule |
|---|---|
| 5 | Disabled resources stay inactive across manual connections, startup and agent assembly. MCP tools require a live connection. |
| 6 | Create and update perform the same reconciliation, including connection changes. |
| 7 | After reconnect or OAuth, poll while any row is transitional or within the roughly eight-second grace period. Popup messages only prompt a refresh. |
| 8 | Let users restart pending external actions such as OAuth. Cancel the stale attempt first. |
| 9 | Mask reads with `********`. Resolve that mask under the row revision or transaction only when the type and base URL match. Empty clears a secret. Other values replace it. |
| 10 | Ignore client-supplied OAuth tokens. Keep stored tokens server-side and expose only presence flags. Preserve grants on edits subject to rule 55. |
| 11 | Persist tokens and refresh credentials together through `persistGrant`, including rotations. Live and restored connections share the same refreshing token source. |
| 146 | Base the public MCP OAuth metadata document and its callback only on the configured HTTPS origin. A saved CIMD grant requires the same document URL. |
| 147 | Show the live connection's negotiated protocol and declared capabilities only while connected. Read the handshake locally and keep tool grants independent. |
| 13 | Unresolved checks block construction. Gate input before generation and publish guarded answers after review. Block removal of explicitly selected skills, MCP servers and named rules. Block referenced rule renames. Filter legacy missing skill and MCP IDs and show the count to the user. |
| 55 | Changing an MCP endpoint, authentication mode, client ID or effective scope set clears its OAuth grant in the same transaction. Reject stale callbacks and refreshes. Keep hosted Slack MCP private. Clear its OAuth grant before transferring ownership. |
| 71 | Invalid, expired or revoked credentials cost a guess and return 401. Lookup failures return 503 without charge. On WebSocket recheck, retry lookup failures next frame. Disconnect on invalid credentials or a user or role change. |

## Storage and concurrency

| ID | Rule |
|---|---|
| 12 | Set Boolean defaults in Go. Use Bun `notnull` without a `default:` tag so explicit false survives insertion. |
| 24 | Store complete `session.Entry` JSON, lifting only query columns. Keep the original display, role and source. Show folded entries in full with the checkpoint inline. |
| 25 | Startup creates missing tables and indexes and checks model and unique index shapes. [Incompatible schemas](../howto/workbench-deploy.md#upgrades-and-rollback) require a fresh database. |
| 26 | Update the branch tip and highest sequence in `append_points` with the write. Read the tree and its stored tip in one snapshot. Only an empty session may lack this row. Fail tip lookups and appends if a nonempty session lacks it. |
| 59 | On PostgreSQL, lock the session row before reading or moving the tip and before cascade deletion. SQLite serializes writers. |
| 60 | Give each imported skill document its own transaction savepoint so one failure skips only that document. |
| 102 | Lock referenced rows before counting dependencies and deleting. Writers take at least a shared lock on the same row in their transaction on both dialects. |
| 103 | Keep generic writes private where guards, cascades or column restrictions apply. Export only methods enforcing the entire write contract. |
| 106 | Bind each `EntryStore` to one `session.Ref` and generation. Cross-session reads belong to the owning table's store. |

## Ownership and session changes

| ID | Rule |
|---|---|
| 19 | A send or cancel abandons an ordinary pause. Slack input leaves it intact. A local replacement in IM requires the exact `abandon_run_id`. Automatic turns wait. Refetch on branch changes in every window and hide off-branch approvals. Preserve drafts and block sends until the selected path loads. |
| 42 | Hidden tasks, triggers and approvals inherit session ownership. Workspaces have an owner. Configuration visibility follows `scope` and authorship follows `owner_id`. [Recheck on writes](../reference/protocol.md#authorization) and return 409 on conflict. |
| 52 | Transfer a bound session only to its workspace owner. Any other destination returns 409. |
| 69 | New opens a draft. Create the session on first send, including `/workflow`, or on form save. Keep a newly created session after a failed follow-up. A lost response can hide a committed trigger or run. |
| 76 | Sort by `updated_at`. Transcript changes move it. Renaming, generating titles and changing pins leave it unchanged. |
| 77 | Isolate drafts and picks by account after `/auth/me`. Consume only accepted text and images, even when the first turn replaces the composer. Transfer first-send picks to the new session ID. Keep a workflow pick by ID while its command name matches. New retains the last explicit agent without a workspace. Delete drafts with sessions. |
| 78 | Limit automatic chat titles and first-line fallbacks to 40 runes of letters, combining marks, decimal digits and single spaces. Keep Markdown link labels and omit symbols, including the ellipsis. Clip workflow names to 40 runes including the ellipsis. Reserve space for `(fork N)` within 256 runes. |
| 82 | Fence the session tree during transfer or branch changes. A live run anywhere returns 409. Block new runs and resumes until release, then drain pending wake-ups. |

## Live chat and reconnects

| ID | Rule |
|---|---|
| 14 | Broadcast runs to every owner connection. Keep the latest `run.started` with its prompt outside the replay ring for late subscribers. A previous run's replay can settle its own queue but cannot replace the current run. |
| 16 | Streaming and reload must produce equivalent `turn.parts`. Cover both paths and any deliberate differences in `timeline.test.ts`. |
| 17 | Reconcile optimistic output, errors and cancellations with persisted history. For `guardrail_tripwire`, keep the retracted-answer view only on the active branch. |
| 18 | Patch live Markdown in place to preserve selection. Follow late growth until the user scrolls up, presses in the log or changes selection. Sending resumes tracking. |
| 38 | Subscribe the workbench to the visible session snapshot. Keep session state, actions, task lookups and background items in separate chat contexts. Send changing text, reasoning and parts only to the live `TurnBlock`. |
| 73 | Refresh history, approvals, tasks and trace summaries only for the visible chat. Invalidate changed background sessions until selected. On reconnect relist sidebar statuses immediately and invalidate all sessions. Preserve the live tail, newer titles, bindings, decisions and expanded spans. Ignore superseded reads. |
| 158 | Read [message pages](../reference/protocol.md#message-pagination) from one session snapshot. Keep consecutive run entries together. Replace the window on reset. Page trace summaries by the first span of each run, including all resumed spans. |
| 86 | Use listed statuses and later `session.status` events independently of selection. Approval counts include filtered sessions. Desktop notifications require browser opt-in and a hidden page. |
| 95 | Reserve `ComposerDock` height. Refit on width changes. Scroll drafts and queue independently. Beyond one-third of a viewport from the bottom show Jump to latest until following resumes, with dots during a run. |
| 132 | Long tool output scrolls with the transcript. Show the live tail or both ends of a result. Preserve expansion and snapshots through completion and reload. Copy includes hidden text. Keep approval inputs intact. |

## Providers and replay

| ID | Rule |
|---|---|
| 22 | One Inspector holds traces, context and tasks. Load span payloads on expansion, follow tasks only while open and get lineage from `trace_events.parent_run_id`. |
| 28 | Keep provider window counts, `compaction_tokens` and character estimates distinct. Mark estimates with `~` and show the threshold on the Context bar. |
| 62 | Deduplicate `trace_blobs` by SHA-256 within each session. Fork and delete with the session. Remove blobs with the last trace or strip idle payloads and references under `trace_payload_retention_days`. Preserve new spans and their shared blobs during retention. |
| 83 | Both protocols receive an input budget notice when the window is positive and measured usage is available. |
| 88 | On model or recorded provider change drop remote item IDs and Responses reasoning. Keep call IDs, Chat turn IDs and scoped markers for adapter checks. Omit legacy markers and reasoning from handoff and compaction transcripts. |
| 145 | Restrict [decision agents](../reference/protocol.md#decision-agents) to guardrail and command review. Never auto-approve a native verdict. Compare only synthetic inputs and keep their usage separate. |
| 144 | Curate `session/notes.md` or, with rule 112 and memory tools, `user/MEMORY.md`. Require explicit owner acceptance for the same scope, leaf and version. Advance the matching cursor on no change or atomically with the reviewed write. |
| 142 | Recheck system model bindings at use. Borrow only the primary model. Pin automatic titles to the owner and generation. Keep summaries outside history and pin writes to the owner, generation and active leaf. |
| 93 | Build Context from stored entries and `context_profiles` without network requests. Bound MCP measurements at build time. Mark missing measurements unavailable. |
| 124 | Enabled model retries use the resolved primary adapter's classifier and delay hints. Ordinary invalid requests fail immediately. SDK attempt and stream limits apply. |
| 128 | Only an empty provider type defaults to `openai`. Unknown types remain editable but cannot make requests. `chat_completions` requires a key. Only `openai` supports ChatGPT sign-in. |
| 129 | Replay traced settings including `extra_body` under the same capture and retention limits. Block missing request elements and withhold equality for incomplete output. Omit header and query overrides. An empty object clears defaults. Select by configuration ID or ask the user to choose an agent. |
| 130 | An explicitly pinned fallback model drops only the primary's `extra_body.model` override for that attempt. Keep the original settings intact. |

## Memory and context

| ID | Rule |
|---|---|
| 64 | `MemoryPolicies` sets API permissions and quotas for global, user, agent, session, IM agent and chat memory. `memoryInstructions` controls injection and `memoryScopes` controls tools. Session files follow forks and deletion. Agent files follow agent deletion. |
| 65 | Thresholds, manual resets and `new_context` share `resetPass`. Reset and hybrid require compaction and enable memory and history tools. Only hybrid requests a [recap](../reference/protocol.md#session-compaction). |
| 67 | `override_system_prompt` replaces the system layer with agent instructions, even empty ones. Omit that layer from Context. Preserve memory, sandbox, skills and background instructions. |
| 157 | Use the same visible, selected skill IDs for slash commands, automatic discovery and reads. Recheck the document at invocation. Draft from personal chat without tools and require a separate save. |
| 87 | Retired. Session files follow rule 64. |
| 91 | Save accepted `todo_write` lists to `checklist.md` in the executing session, including a task's child session. Show it in task detail and carry it through resets. Log failed writes without failing the call. |
| 98 | Decode a string-valued `todos` as JSON once before validating the array. Reject other shapes. |
| 108 | Only checkpoints on the active branch exclude entries through `ExcludedIDs`. A fork remaps those references. `entries.compacted` only optimizes reads. |
| 109 | Prepend earlier checkpoint summaries to the transcript for summary and hybrid passes. Skip summarizing a prefix without items. |
| 112 | Only the named user can access personal memory, even for administrators. Outside IM, bind `user` to the run owner and require `memory_user_write` for proposals. Slack uses `chat` across threads at the same location and installation. |
| 113 | When review applies, approve each mutation separately. At commit check versions, expected absences and every descendant of a deleted directory. Keep read-only mounts immutable. Give agents with readers the index and paths. |

## Approvals

| ID | Rule |
|---|---|
| 33 | Retired. Approval modes follow rule 90. |
| 35 | List child task approvals in the requesting session with the task identity. |
| 37 | `pause_before` atomically files a `step` approval and marks the task `input_required`. Claim the decision once. Use ordinary listing, expiry and stop behavior. Emit `task.updated` without creating a run. |
| 89 | Apply `enabled_tools` by original name on discovery and invocation. Keep the full catalog in settings. Trust only explicitly listed, enabled reads under `on_change`. Ignore remote `readOnlyHint` for authorization. |
| 143 | Limit automatic approval to a single direct command, host-checked and explicitly allowed by the configured model. Reuse the SDK resume path. Keep human pauses durable and never grant trust from a model decision. |
| 90 | `on_change` checks every tool outside the trusted read-only set. `always` checks all tools. Only unlisted `on_change` commands may reuse executor-bound grants. `approve_tools` can only add review. IM proposals and the reply surface follow rules 138 and 150. |
| 123 | Match run, version and unique call ID for tasks, steps and direct approvals. Restore decisions only for the current nonterminal task run, in either response order. Review background tools on their expanded cards. Bulk approval requires the session's own run and exact eligible calls. Verify restored interruptions and claim the same persisted calls. Update only matching cards on late replies. |
| 131 | Rebuild the reachable graph from the entry agent under owner access. Resolve paused agents by configuration ID before claiming. Leave unresolved approvals pending. |

## Tasks and workflows

| ID | Rule |
|---|---|
| 20 | Keep task identity across runs. Route events by `run_id` and track `task_id` and `attempt` on the shared run stream. Store the transcript in a hidden child session. |
| 21 | Append updates by spawn call ID. Merge nonempty fields within the [current attempt](../reference/protocol.md#tasks--apiv1tasks). Only a newer attempt can reopen a terminal card. The hidden user-role task notification carries no privileges. |
| 23 | Finalize only a nonterminal row with the current run ID. Stop and approval compete on that row. `task_status` follows the row even if the run hub reports completion first. |
| 29 | Each workflow step is a run. After a fresh or resumed run, `postRun` advances only the matching working task and run ID. A pause leaves it in place. |
| 30 | Run workflows in a hidden child sharing the parent's sandbox. Require a brief from a person, agent or trigger. Agents select by description and request by name. Bind the start note and title to the original parent generation and workflow name. Wake the parent with the result. |
| 31 | Record each launched step and run in `state.step_runs` with `Advance`. Count all launches toward the step limit. Count backward edges and self-loops per edge toward lap limits, excluding retries. Commit the final outcome with task status. |
| 32 | Store wake-ups with terminal task state. Reserve the free session and claim pending attempts together, grouping only matching inheritance and IM parent runs. Recover unconfirmed launches at startup. Record failed wakes durably. |
| 34 | Delegate only with `behavior.subagents`. Task children receive `BackgroundInstructions` and optional checklists. Omit task, memory, history and workflow-authoring tools. Fail on lookup errors. Trigger turns and wake-ups use chat rules. |
| 36 | The Tasks panel combines tasks and workflows from persisted rows and `task.updated`. On reconnect refresh the open child transcript and trace. Keep the newest read of each, including transcript updates when a run ends. |
| 39 | Offer management only to a direct owner chat on a private entry agent. Authorize list, read and each write separately. Match the frozen preview and restored call, retain the original expiry across siblings and commit once with the receipt. Protect history, cross-owner discovery and secondary model requests. |
| 72 | Sweep unreferenced hidden sessions hourly after spawn grace. Expire finished tasks with their transcripts. Retain unresolved deliveries. Collect closed unpublished scheduled sessions after seven days. |
| 75 | Resolve `spawn_task` names only among offered IDs. Ordinary chats allow the entry agent and its direct handoff targets. IM uses installation grants and disables handoffs. Reject ambiguous targets. |
| 96 | Opted-in chats with required grants can start `command` tasks in the parent's sandbox. No agent, hub run or retry. Completion wakes the parent. Stop kills the command, including before sandbox shutdown. |
| 97 | Show Inspect, status and result on the originating `task_id` card. Respect the server retry ceiling. Mark background commands through approval and completion. Command detail shows the command and outcome. |
| 107 | The SDK task manager enforces `max_tasks_per_session` under the parent lock at spawn and retry. Continuing an existing execution consumes no new slot. |

## Triggers and automation

| ID | Rule |
|---|---|
| 84 | Work started by a trigger, including its child tasks, workflow steps and wake-ups, starts without standing command trust. Honor each run's own command grants. Record applicable grants for subsequent personal turns. |
| 85 | Mark trigger payloads and task notifications as external data. Escape the closing tag in `<external>` blocks after the author's brief. Models cannot resolve approvals. |
| 110 | Reject IM and hidden sessions before binding a workspace for automation. Recheck the session owner, generation and executable target at launch. Persist trigger wake-ups before launch. Disable or retarget retires pending work and retains replay keys. A transfer also disables triggers and rotates webhook secrets. Busy sessions defer automatic agent turns and reject manual ones. Workflows start as tasks. |
| 111 | At startup make up at most one due cron tick since `updated_at`, keyed by tick time. Edits and recorded fires advance the cutoff. Skip disabled triggers. |

## Workspaces and sandboxes

| ID | Rule |
|---|---|
| 27 | The first run specifying a workspace binds the session permanently. Later runs use the bound workspace with its current environment and image. Unbound sessions lack sandbox tools. |
| 156 | Offer [workspace tools](../reference/protocol.md#sandboxes--apiv1sandboxes) by approval policy. Count the active set in Context. The editor and Replay list the full catalog. |
| 44 | Route operations through `BackendFor`. Reject unsupported Docker operations with the sandbox name and type. E2B cannot rebuild while preserving storage. |
| 45 | While workspaces exist, return 409 on changes to type, destination or E2B `template_id`, `auto_pause` and `allow_internet`. Other edits apply on the next run. |
| 46 | A successful deletion returns 200 with `deleted`. Report any storage left for operator cleanup in `storage_error`. |
| 47 | Retired with the port preview gateway (§5.35). |
| 48 | Retired with port previews (§5.35). |
| 49 | Refresh sandbox status on workspace change, menu open and run start or end. Accept only the latest response for the current workspace. On failure keep prior status or offer Start. |
| 53 | Derive `supports` from `sandboxKinds` for every row. The UI uses those capabilities. Only the configuration form branches on sandbox type. |
| 81 | Hiding the terminal panel keeps shells alive. Closing a tab or page ends its shell. |
| 140 | Count runs and terminals after eviction. Only new work can supersede a deferred stop. Start the idle timer after the last holder releases. Block acquisitions across generations during any stop, including a Docker close on eviction. |
| 141 | Claim an E2B instance against the runtime generation and previous ID. Discard a losing client and destroy its unclaimed instance. A late winner replaces stale cached or pending clients. Reload the stored target before pausing. |

## Images and attachments

| ID | Rule |
|---|---|
| 56 | Store `agents-attachment:<id>`. Resolve against the current public base on every model request. Missing rows become `[image unavailable]`. REST keeps the reference. |
| 57 | Only run creation accepts `attachment_ids`. Check owner, limit and vision support before binding. Unbind after the last session reference disappears. Reap after 24 hours, object first. |
| 58 | Save image settings together. Test and nonempty saves require signed upload, anonymous read and deletion. Reject failed probes. An empty save clears the configuration. Update CSP image hosts on change. |
| 70 | Trace payloads keep attachment references. Span reads, live events, entries and `run.started` supply current `{id, url}` mappings alongside them for rendering. |

## Forms and navigation

| ID | Rule |
|---|---|
| 41 | Use one `useConfirm` dialog for deletes, clearing settings, scope changes or discarding edits. Check `UnsavedForm` on cancel, close and navigation. |
| 50 | Use `AgentAvatar` with a validated catalog path or name initial. Include config ID beside names and use `AgentPicker`. Sizes are 20px inline, 32px on two-line rows and 80px on forms. |
| 51 | Keep visited Settings, Workflows and IM panels mounted with drafts and scroll positions. Pause hidden updates. Check only drafts that would close, including hidden tabs on exit. Back and Forward ask once and restore the full URL on cancellation. |
| 61 | One `PanelDialog` hosts Settings. Narrow screens start in the directory. Admin filters default to Mine, All includes everyone. Token mode hides Members and ownership filters. Push once and replace on section changes. |
| 66 | Switches take effect immediately. Checkboxes edit drafts. Compare normalized values, including implicit defaults, to detect unsaved edits. Confirm sensitive trace or debug logging. Show read-only details as text. |
| 68 | Desktop switches between a 48px rail and a mounted 260–400px list (default 300px). Animate only snaps. Keep Search and New above, hubs and account below. The mobile drawer traps focus. |
| 74 | Use “session” in the UI. Distinguish a new empty list from results hidden by Mine or search. |
| 79 | Show `LoadError` and Retry above cached rows on every affected tab. After a local list edit, ignore older responses and errors on every tab sharing the list. Keep drafts mounted. Use empty states only after successful reads and toasts for writes. |
| 80 | Edit numbers as strings and parse on save. Blank means zero. Keep allowed negatives, parse fractional quantities as decimals and identify invalid fields. |
| 92 | Apply browser-local themes immediately, including for read-only members. System remembers one swatch per mode. Set theme attributes only on the root element before paint. Code and terminals use its tokens. |
| 94 | The Inspector header shows the view, name and count. Keep status, ID and figures on the back row with secondary actions below. Back restores row and scroll. Close restores focus to the opener. |
| 99 | Keep desktop captions and switch descriptions to one line. Expose clipped supplied text on hover. Test registry descriptions with `TestDescriptionsFitOneLine`. |
| 125 | Up to 767px, reserve separate 44×44px tap targets including split buttons. Use 36px for single-line fields and regular actions, 32px for compact actions and icons. Use 16px field text and 14px button labels. IM source and detail back rows use 44px plus border. |
| 126 | Separate wrapping fields with spacing and use decorative dots only for short single-line pairs. Separate actions and long explanations. Keep zeros, punctuation and wire formats intact. |
| 127 | [Routes](../tutorial/workbench.md#bookmark-a-view) identify the current view. Hub roots select default tabs. Detail paths append IDs. Only recognized paths or `#/` host `?settings` or `?settings=<tab>`. |

## Slack and IM

| ID | Rule |
|---|---|
| 114 | Only the installation owner sees IM sessions, including admin lists and notifications. Pin identities and destinations from server records. Private forks drop the binding and workspace. Put general DM privacy information in setup and the Slack app profile. Before [reading DM images](../reference/protocol.md#im-connections-and-thread-delivery), require a confirmed notice covering the current provider revision. |
| 115 | Apply IM restrictions on local starts, steering and resumes. Limit memory to this session, its chat and, in channels, the connection's IM agent files. Exclude standing grants and unlisted MCP servers. Filter MCP discovery and previews identically. Review workspace changes. Keep chat files after the last thread is deleted. |
| 133 | Keep personal Slack MCP in ordinary workbench sessions. IM excludes private servers and the Slack MCP host in every location, including bot DMs. Require both agent and installation selection for global servers. |
| 134 | Retired with [§5.134b](decisions.md#5134b-bind-private-slack-reads-to-a-single-dm). |
| 135 | Prioritize authorized mentions over pending automatic replies. Require a confirmed reply to a human mention before passive follow-ups in Slack time. Classify ordinary text without tools and recheck access at launch. Preserve recognized stops. Keep interrupted automatic runs and their wake-ups silent. |
| 136 | Filter Slack history by verified author and current grants before every model request that fetches history. Exclude unlisted messages and attachments. Restrict bot history to confirmed replies in the attached conversation. Archive affected shared context when grants narrow. |
| 137 | Share only IM behavior and an eligible agent reference. Both roles can install their own or a global definition into a disabled private connection. Admin suspension follows the verified team and app across installations. Check both versions on explicit updates. Changing agents requires disabling and archiving old context. Scope relays by owner, workspace and thread. |
| 138 | Keep memory reviews in the workbench and authorized DMs. Channel answers contain the work alone. Active automatic replies and their task results stage [memory proposals](../reference/protocol.md#im-memory-proposals) without pausing. Require confirmed delivery, a single authorized decision, current grants and unchanged file versions before writing. Never resume or send another reply on a proposal decision. |
| 148 | Bind IM `agent/` to the connection, excluding DMs and ordinary agents. Require explicit approval for publication. Only new text can change audience. Pin both destinations, honor one and archive shared files on narrower grants or agent replacement. |
| 139 | Require an explicit connection grant for [private reviews](../reference/protocol.md#im-approvals-and-peer-requests) beyond other members' DMs. Check the reviewer and source on send and click. Exclude private inputs and prior memory. Consume one decision across surfaces and edit only the verified card. Preserve pending edits across session deletion without retaining a preview or capability. |
| 149 | Give direct mentions and DMs [request status](../reference/protocol.md#im-request-status) in the original thread. Keep private review details and blocked content out. Confirm delivery before naming a reviewer. Edit only verified posts and let the decision supersede late notices. |
| 150 | For [Slack answers](../reference/protocol.md#im-reply-delivery), require a sole terminal `reply_to_chat` and use the checked final output. The reply tool needs no approval and performs no send. Only a committed memory write can confirm success on the original status. |
| 159 | Display the [committed reply](../reference/protocol.md#im-reply-delivery) once on its final visible turn. Keep tool details in the steps. Track the reply's delivery separately from the one-time request and its later execution. |
| 151 | For direct Slack memory changes, verify quoted facts and independent work against the member's message before review. Bind the requester to the Slack ID. Keep approval results out of the [work answer](../reference/protocol.md#im-reply-delivery) and preserve the full workbench transcript. |
| 152 | Only direct Slack requests may create [one-time checks](../reference/protocol.md#scheduled-messages) by tool. Bind one to the run, requester and thread generation. Recheck access through delivery. Serialize requester cancellation with claim and owner edits. Require the confirmed reply for a button click. |
| 153 | Default to the original thread. Require an explicit quoted request for a [new post](../reference/protocol.md#scheduled-messages) in the same channel. Show the time and destination for review. Keep that choice fixed. Start channel posts without the source transcript. Keep controls in the original thread. |
| 154 | Wake each one-time Slack request at its persisted deadline. Reconcile on startup and every minute. Enqueue once per revision under the schedule lock. A fixed reminder uses the reviewed body through the guarded reply path. A dynamic request starts agent work when due. |
| 155 | Include follow-up tools and guidance only for direct requests on opted-in connections. Scope [tiered approvals](../reference/protocol.md#im-approvals-and-peer-requests) to one connection. Bind channel confirmation to the requester and verified thread card. Limit reviewer writes to the source channel. Preserve stricter checks. Expire the entire pause by the earliest due time. |
| 116 | Record installation, channel and message timestamp before acknowledging. Reserve before claiming. Advance history only on persisted input. Pauses release compute. Pauses and transient access failures keep queue position. Retire permanently unreachable requests. |
| 117 | Commit checked results and ordered posts together. Retry only segment writes or versioned receipts. Keep local output local. Block on uncertainty. Verify roots by app and reference in the original conversation, shares by bot, file and thread. Never resend uncertain shares, substitute text or replay verified shares. |
| 118 | Only a verified final fragment can address peers in the original channel thread. Check the originator's grant per recipient, or both sides' scheduled permissions. Open once per human timestamp. Commit each receipt with its hop. Only the stopping run can acknowledge a peer stop. |
| 119 | Pin IM decisions to generation, run, version and call. Check membership and posted card. Retirement revokes authority immediately. Verify both DM participants independently and give the reviewer a separate receipt and button. Keep requests and results in the original thread. Distinguish expiry from cancellation. |
| 120 | Publish the thread, mapping and visibility on the first receipt only. Allow owner review before publication. A site pause retires approvals and withholds pending work across resume. Reconcile in-flight sends. [One-time checks](../reference/protocol.md#scheduled-messages) must verify the original generation and start within 15 minutes of the due time. |
| 121 | Recheck IM grants, parent generation and destination on execution, retry, approval and wake. Only the original parent's wake can post to its verified thread. Hold results through recoverable failures until all receipts arrive. Cancel on abandonment or revocation. |
| 122 | Restrict reads to the same owner and mode, plus installation and place for IM. Send and stop require a visible local child with matching creation edge, generation, agent and workspace. Check only its oldest instruction on enqueue, release or withdrawal. A failed claim must not retry itself. Sweep all queues once at startup. Reserve before consumption. Orders grant no command trust. |
