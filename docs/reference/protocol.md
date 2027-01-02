# The workbench's wire surface

Use the [OpenAPI document](#openapi) for REST schemas. This page describes
[REST behavior](#rest-api), the [WebSocket protocol](#websocket-protocol)
and [IM delivery](#im-connections-and-thread-delivery). [Open changes](#open-changes)
tracks proposed events and known limitations. For the rules behind the API,
see [workbench invariants](../explanation/workbench-invariants.md) and
[design decisions](../explanation/decisions.md).

---

## REST API

Paths below use the `/api/v1` prefix unless indicated. JSON is the default.
Image uploads use multipart forms, workspace exports return tar archives,
and run events and streaming Replay use Server-Sent Events (SSE).

The default request limit is 1 MiB. `POST /playground/generate` accepts
64 MiB and `POST /attachments` allows 10 MiB for the image plus 64 KiB for
multipart framing. A declared length over the limit returns `413`.
For an unknown length, the server enforces the limit while reading.

With `Accept-Encoding: gzip`, the server compresses API responses of at
least 1 KiB except on `/runs/:id/events` and `/playground/generate`.

### Errors

REST errors use `{"error": {"code": …, "message": …}}`. Branch on the stable
`code` and display the human-readable `message`.

| Code | HTTP | Meaning |
|---|---|---|
| `validation` | 400, 413 | Invalid request or oversized declared body |
| `unauthorized` | 401 | Missing or invalid Bearer token |
| `forbidden` | 403 | Insufficient permissions |
| `not_found` | 404 | Missing or hidden resource |
| `conflict` | 409 | Current state prevents the operation |
| `sync_pending` | 503 | The change committed but runtime synchronization failed. Recheck saved state and runtime status. |
| `revision_conflict` | 409 | The reviewed snapshot expired. Read again and review before submitting another change. |
| `rate_limited` | 429 | IP rate limit exceeded for this endpoint |
| `internal` | 500 | Unexpected error. Details stay in server logs. |
| `upstream` | 502 | Provider, MCP server, sandbox host or Git failure |
| `unavailable` | 503 | Shutdown, unavailable credential lookup or unconfigured attachment storage |

### Response conventions

| Operation | Default response | Details |
|---|---|---|
| Create | `201` with the resource | The server assigns `id` and `created_at`, ignoring supplied values. |
| Update | `200` with the resource | `PATCH /auth/users/:id` and ownership transfers return `204`. |
| List | Array, empty as `[]` | Paged endpoints such as `GET /tasks` include pagination metadata. |
| Delete | `204` | [Workspace deletion](#workspaces--apiv1workspaces) returns `200` with the cleanup outcome. |

`PUT` replaces editable fields. Include every value to retain and echo the
[mask](#secret-handling) for unchanged secrets. `PATCH` applies only supplied
fields. Optional bodies may be omitted. A supplied JSON request must be a
single object. Use exact field names at every level of a typed request.
Duplicate keys, case variants, trailing values and unexpected nulls return
`400`. Agent `skills: null` explicitly selects all visible skills. Object
keys in user-supplied maps and provider payloads retain their spelling.

Missing resources and invalid UUIDs in `:id` return `404`, including on
writes. Invalid UUIDs in body references count as missing resources.

### Authorization

For `PATCH /auth/users/:id` send only `role` and/or `disabled` with the
original `Expected-Revision` from the user list. Local and self changes are
forbidden. The server rechecks admin access and preserves the last enabled
administrator. Disabling revokes tokens atomically. Re-enabling never
restores them. Revoking tokens directly is a command without a revision.

A configuration or credential write authenticated by session or PAT locks
the account and credential in its transaction. A change in account version,
a disabled account or a missing or expired credential at that check causes
`403 forbidden`, even if a previous role has since been restored. A later
request with an invalid bearer fails authentication with `401`. Refreshing
an OAuth profile preserves the current role and edit version unless the
configured bootstrap policy promotes the user.

Token mode uses the local admin. OAuth uses the signed-in `admin` or
`member`. [Switching modes](../howto/workbench-auth.md#ownership-and-roles)
preserves ownership.

**Agents, providers, MCP servers, skills and workflows** have a `scope`
(`private` by default or `global`) and an `owner_id`. Only a transfer
changes ownership. Members see their own and all global resources.
Hidden resources return `404`. Unauthorized changes to visible ones return
`403`. See [invariant 42](../explanation/workbench-invariants.md#ownership-and-session-changes) and
[decision §5.29](../explanation/decisions.md#529-configuration-rows-are-private-or-global).

| Operation | Member | Admin |
|---|---|---|
| Read or list | Own and global | All |
| Create | Private | Private or global |
| Edit, including provider login and logout | Own, including published | Own and global |
| Delete | Own | All |
| Publish | Forbidden | All |
| Unpublish | Own | All |
| Transfer ownership | Forbidden | All |
| Run, list agent tools or use Replay | Own and global | Own and global |

- Administrators can inspect another owner's private agent or workflow.
  Attempting to run it returns `403`. Other members get `404` for a private
  workflow or tool list and `400` for an unavailable binding or replay input.
  A workflow start also checks each step against the workflow's current scope.
- `POST /<entity>/:id/scope` takes `{"scope":"global"}` or
  `{"scope":"private"}` and returns `204`. [Imported skills](#skills--apiv1skills)
  change scope as a group. `PUT /<entity>/:id/owner` takes `{"user_id":"…"}`.
- Private resources can reference global resources and their owner's
  private ones. Global resources can reference only global ones.
  Invalid references or an unknown recipient return `400`. Runs also check
  the session owner's access to MCP servers and skills.
- An unchanged scope, name conflict, concurrent scope or ownership change,
  or provider move that would strand agents returns `409`. Names are unique
  globally or per private owner. Private names take precedence at runtime.
- Members see others' shared resources first, then their own. Each group
  and the ungrouped admin list sort newest first by `created_at`, then ID.
  Skills group by repository, published groups first. Only admins can read
  `GET /auth/user-labels` (ID, name and email).
- [Workflow authoring](#agents--apiv1agents) in chat creates private
  workflows. Members can update their own published workflows. A name
  belonging to another author prompts for a new one.

[IM definitions](#im-definitions) use the same visibility and edit rules.
Creation is always private. Scope changes use a versioned `PATCH`.
Members and admins can create private Slack connections.

**Session content** belongs to the owner. Runs, tasks, approvals and
triggers follow session access. Other users get `404`. Events reach only
the owner's connections. Workflow and trigger starts require an owned session.

Admins can list (`GET /sessions?all=true`), delete and reassign other users'
ordinary chats while their contents remain private. Cross-owner lists, search
and cursors exclude IM and protected management chats. An administrator
can still delete a known non-IM session. `PUT /sessions/:id/owner`
returns `409` for a live session or task run or if the recipient lacks
ownership of the bound workspace. Protected management and IM sessions
cannot change owner. Only an IM session's owner can delete it after the
session and its tasks stop.

**Site configuration** includes sandboxes, [settings](#settings--apiv1settings),
guardrails and global memory. Members can read and use it except for
attachment storage settings. Only admins can modify it or test a sandbox.
Users approve their own calls. [Memory access](#memories--apiv1memories)
depends on scope. Members can access only their own
[workspaces](#workspaces--apiv1workspaces) and
[terminals](#terminal-endpoint--get-wsterminal). Admins can open any terminal.

### Workbench management

`GET /auth/me` reports `capabilities`, the resource/action ceiling for an enabled
caller, and `management_approval`, whether this credential can decide an
individual change. Refresh on reconnect. Account and resource checks still
apply to each request. The bearer and credential kind stay server-side.

`behavior.management` is optional. For example,
`{"enabled":true,"workflows":["list","read","create","update"]}`
enables four independent permissions. `delete` must be granted separately.
There are no implicit permissions. An empty or disabled grant offers no tool.
Only a private, runnable agent owned by the caller can receive grants.
Select skills explicitly. Every model route must belong to the owner or
be a global provider managed by an active admin. Disable grants before
publication or transfer. The copy form clears them. Demotion strips site grants.

Only a direct owner chat gets these tools. Invocations from IM, delegated
messages, background tasks, workflow steps and scheduled work get none.
A protected conversation retains its owner, generation, agent, permissions
and authorization versions. It cannot be forked or reassigned. A change
of authority or loss of access requires a new conversation. The owner
retains the transcript. Sensitive model logging and tracing are disabled.
Cross-session history, delegated messages, manual compaction and separate
title, summary, note and skill drafting requests cannot reuse this context.
In-run compaction retains the original provider restrictions.

`workbench_list` takes `resource` and optional `search`, `offset` and `limit`
(default 20, maximum 50). It searches visible summary names only.
Imported skills use their repository-qualified names.
`workbench_get` takes `resource` and `id` and requires `read`.
`workbench_inspect` uses the same inputs and checks `list` for each
collection it expands. The queries never contact external services.

Each proposal takes `operation=create` with `config`, `update` with `id`
and a partial `changes` object, or `delete` with `id`. Arrays replace
the selected list. Use the IDs returned by the query tools. A name
collision never authorizes replacement. Shared rows remain read-only
for delegated changes, including for owners and administrators. Duplicate
JSON keys are invalid. The server checks affected agents through handoff
chains and refuses indirect changes to a management agent.

Agent and workflow saves, transfers and publication recheck referenced
rows under lock. A removed or newly inaccessible selection can return
`409`. Remove stale IDs before saving. Withdrawing a shared agent or
provider also checks that the owner has not changed.

| Resource | Tool | Scope and constraints |
| --- | --- | --- |
| `workflows` | `configure_workflow` | Private graph. Keep step IDs on rename and reorder. An unnamed replacement cannot silently take over a removed step. Reference agents by ID. |
| `agents` | `configure_agent` | Private runnable agents. Excludes management grants, managing agents, decision agents and publication. |
| `skills` | `configure_skill` | Complete private `SKILL.md`. An edit to an imported body detaches it from sync. |
| `providers` | `configure_provider` | Private routing metadata. Authenticate separately. |
| `mcp` | `configure_mcp` | Private, disabled and disconnected HTTP servers. Review tools and trust separately. |
| `im_definitions` | `configure_im_definition` | Private definitions. Installed copies retain their pinned revision. |
| `im_connections` | `configure_im_connection` | Own disabled Slack installations. Supply `definition_id` and `definition_revision` on creation. |
| `guardrails` | `configure_guardrail` | Admin only. Members may list names for references. Built-ins are immutable. |
| `memory` | `configure_memory` | Admin only. Use `global/path` or `agent/<private-agent-id>/path` as `config.path` on create and as `id` thereafter. Include `content` explicitly on create and update. A directory deletion checks every descendant and version. |
| `sandboxes` | `configure_sandbox` | Admin only. Docker or E2B. The review pins the sandbox revision and each workspace ID, owner, revision and runtime generation. Identity changes and removal require an unbound configuration. |

A destination with saved credentials cannot be redirected through a
provider or MCP proposal. Clear or replace credentials manually. Keep
secrets out of every tool argument. For E2B, when `management_preview.credential`
requests a fresh key, include `management_credential` only in the individual
REST or WebSocket approval. Resolve the other calls in that pause first
(`409` if another call is pending). The review contains the field label. The key
is excluded from model input, pause state and operation records. A rejected
or stale change cannot update the saved key. See the
[operator guide](../howto/workbench-management.md) for manual steps.

The REST pending call and WebSocket `run.tool_call` carry the same
`management_preview` with operation ID, action, resource, scope, target,
before and after values and effects as applicable. Show it to the owner
without re-resolving names. Each write requires an explicit, unexpired
one-time decision. Bulk approval, Slack, command trust and model review
cannot decide it. A PAT can start the turn. Use an OAuth session for
decisions. In static-token mode all clients share a single identity.
Tool output contains only the outcome and ID of a successful write.

The server claims the exact pause and records the decision together.
Approval binds the actor, conversation, agent, run, call, full preview,
input and dependency versions. A repeated pause for a sibling preserves the
original review time. A shorter approval lifetime applies at decision time.
Increasing or disabling the limit cannot extend a saved deadline. The transaction repeats the checks and stores
a unique receipt and audit entry. Expiry and cancellation end outstanding
operations without overwriting any committed sibling. A conflict requires
a fresh proposal.
Restart invalidates claimed but uncommitted operations and preserves
completed receipts. Synchronization is separate from the saved change.

### Sessions — `/api/v1/sessions`

`POST /sessions` accepts an optional `agent_config_id` under the
[agent access rules](#authorization). Use `PATCH /sessions/:id` to rename or
pin. Supply the original `Expected-Revision` and send only changed fields
(`name` or `pinned`, including `false`). To delete or transfer a tree, include
`Expected-Set-Revision` from `set_revision` as well. Attaching or removing a
task session or editing the attached triggers invalidates confirmation.
A stale confirmation returns `409` before any work is stopped. Refresh the
tree and confirm again.

Transferring a session disables its triggers, invalidates their revisions,
rotates webhook secrets and retires queued payloads. Replay receipts remain.
The new owner must review the destination and target before enabling a
trigger and obtain a fresh secret for each webhook. A run request admitted
before transfer cannot start under the new owner or a recreated session.

The first [run with a workspace](#runs--apiv1runs) binds the session
permanently. Start a new session to change workspaces.

**Listing and search.** `GET /sessions` sorts by `updated_at` newest first,
breaking ties by ID. Filters apply before pagination, including pinned rows.

| Parameter | Behavior |
|---|---|
| `limit` | Counts unpinned sessions. The first page includes all pinned sessions. Omit for the full list. |
| `before` | Use the last unpinned row's `cursor` with the same filters, account and page size. Changed or inaccessible cursors return `404`. Restart pagination. |
| `origin` | `chat` includes private forks. `im` includes detached transcripts. `all` or omitted includes both. |
| `attention` | `true` limits the list to `requires_action` and `failed` sessions. Only `requires_action` contributes to the approval count. |
| `q` | Case-insensitive match on title or readable first user message. Treats `%` and `_` literally. Ignores JSON keys, attachment URLs and later messages. |

Slack search also matches assistant, channel, DM partner and original schedule
name. Lists and details return the topic as `name` and may include `im_source`
with `agent`, `place`, `dm` and `scheduled`. Only the server binding grants access.
Use saved titles as written. For a generated topic matching the first request,
display bot mentions with names from the owner's installations in the same
Slack workspace. Explicit renames always take priority.
Reads leave names and recency unchanged.

**Status.** List and detail use the first matching
status below ([invariant 3](../explanation/workbench-invariants.md#api-contracts)).
Changes emit `session.status`.

| `status` | Condition |
|---|---|
| `requires_action` | A decision open to the owner on the active branch or a task in `input_required` |
| `awaiting_requester` | Only the Slack requester can confirm the pending calls. Suppress owner approval alerts. |
| `running` | An executing session run or a `working` task |
| `failed` | The latest run entry reports failure or approval expiry. The next run's first write clears it. |
| `idle` | Otherwise |

`live_run_id` identifies only the session's own executing run. Paused and
task runs are excluded. `pending_count` and `oldest_pending_at` summarize
pending calls. `GET /sessions/:id` adds the calls in `pending`.

**History.** Under `/sessions/:id`, use these operations.

| Operation | Result |
|---|---|
| `GET /messages` | All session entries with row IDs, oldest first. Updates are already applied. |
| `GET /messages/page` | [Page through stored messages or refresh a window](#message-pagination). |
| `POST /branch` | Continue from `entry_id`. Abandoned entries remain with `on_path: false`. To regenerate, branch to a user message and run with empty input. |
| `POST /fork` | Copy through optional `message_id`, or stop before it with `exclusive: true`. Unknown entries return `404`. IDs and parent links are remapped. Traces copy on a best-effort basis. |

Forks inherit the agent. Chat forks share the workspace
and working tree. Fork a Slack thread before branching. Its private chat
copy drops the Slack binding and workspace. Detached or hidden Slack
sessions cannot be forked.

`GET /sessions/:id/context` recomputes active context on request. Refresh
after runs. Compacted and off-path entries retain usage but consume no
window space. `prompt` includes the recorded MCP tool estimates. A bucket
marked `unavailable: true` has unknown size. The request never contacts MCP
servers. See [invariants 28 and 93](../explanation/workbench-invariants.md#providers-and-replay).

#### Session compaction

`POST /sessions/:id/compact` bypasses the threshold and applies the
agent's `compaction.compaction_mode` to the active branch. If nothing
can be folded, the server returns `200` with `compacted: false`.

| Mode | Context panel | Result |
|---|---|---|
| `summary` (default) | Compact context | Summarize older exchanges, keeping recent turns and call/result pairs together. Earlier summaries alone do not trigger another summary. |
| `reset` | Reset context | Keep the newest user message and write a `reset: true` checkpoint with available session memory. |
| `hybrid` | Reset context | Reset and request a recap of at most 300 words. A failed or empty recap leaves a plain reset. |

#### Session memory

`/sessions/:id/memory` lists keys and sizes. Read one file at
`/sessions/:id/memory/*key`.
Use [`/memories/:id`](#memories--apiv1memories) to edit or delete a file.

#### Message pagination

`GET /sessions/:id/messages/page` returns the newest `entries` in append
order with an `after` cursor and, when older entries remain, a `before`
cursor. The target `limit` defaults to 100 and accepts 1–500. The older
edge expands to keep consecutive entries of a run together.

- Pass `before` to prepend older entries. Replace only the `before` cursor.
- Pass `after` to append new entries. Replace only the `after` cursor.
  An unchanged session returns an empty array and the same cursor.
- On `reset: true`, replace the whole window and both cursors. Discard
  outstanding pages even if their boundary is unchanged. A stale cursor,
  a gap larger than the limit or a changed projection can trigger a reset.
  A display update resets to the latest page and applies even to
  targets on older pages. Updates do not consume the message limit.
  Branch moves and compactions can require a complete transcript.
  Subsequent ordinary appends still return deltas.

Treat cursors as opaque and use them only within the same session. Invalid
limits, malformed cursors and combining `before` with `after` return `400`.
`GET /sessions/:id/messages` still returns the complete array.

#### Trace pagination

`GET /sessions/:id/traces` returns all events oldest first by default.
Use `limit` to select the newest events. Pass the smallest retained UUIDv7
ID as `before_id` to load earlier events. The boundary is exclusive.

With `summary=true`, set a positive `run_limit` instead of `limit` to select
whole runs by the ID of each run's first stored event. Pass the smallest
retained ID as `before_id` to load older runs. Results include later events
of those runs even across the boundary, in ascending ID order. A resumed
run keeps its original position. Its parent or child can be on another
page. Reload the full summary to recover a missing run or parent.
Use `GET /sessions/:id/traces/:span_id` to fetch an omitted payload.

### Runs — `/api/v1/runs`

A disconnect leaves the run active. Reconnect through `GET /runs/:id/events`
or `run.subscribe` to replay [retained events](#websocket-protocol).
Reload stored messages for an unrecoverable `run.gap`. The hub keeps paused
and finished runs for about 15 minutes. After eviction, lookups return `404`.
Approval keeps the run ID. While the record exists, subscriptions and sequence
numbers continue. After a restart or eviction the sequence starts over.
Reconnect without the old cursor once the run resumes.

`GET /runs/:id` includes the `run.started` parent linkage in `task` only for
background runs. Session transcripts remain at `/sessions/:id/messages`.

`POST /sessions/:id/runs` returns `201` with the run ID by default. Send
[`Prefer: wait=N`](https://www.rfc-editor.org/rfc/rfc7240) to wait up to
N seconds (maximum ten minutes). The response is `200` with final output or
an `interrupted` pause, `202` with the ID on timeout, or `502` on failure or
cancellation.

- The first valid `workspace_id` binds the session and emits
  `session.workspace_bound` once. A missing or unowned workspace returns
  `400` at binding. The binding overrides later choices
  ([invariant 27](../explanation/workbench-invariants.md#workspaces-and-sandboxes)).
  Unbound sessions have no sandbox tools.

**Events.** SSE uses the sequence number as `id`, type as `event` and
[WebSocket envelope](#server--client) as `data`. Resume after
`Last-Event-ID` or `?from_seq=`. The header takes priority. A pause
keeps the stream open until `run.output`, `run.error`, `run.cancelled`,
record eviction or hub shutdown.

**Injection.** `POST /runs/:id/inject` targets `live_run_id`. The `queue`
field selects when the [single queue](spec.md#211b-run-control) delivers
input. `steer` changes course or extends the run, `next_turn` joins an
existing next turn and `follow_up` continues after the answer. `202` confirms
queuing. Only `run.injected` confirms consumption. Starting, paused or
finished runs return `409`. [Slack](#im-connections-and-thread-delivery)
requires explicit intent.

**Cancellation.** `POST /runs/:id/cancel` aborts immediately or stops before
the next turn with `?mode=graceful`. Both return `204` and abandon pending
chat [approvals](#approvals--apiv1approvals). Unknown runs return `404`.
Owners can still cancel persisted IM pauses after restart. WebSocket
`run.cancel` follows the same rules.

To stream a run with `curl` and `jq`, supply the token and a saved agent ID.

```bash
TOKEN=...
H="Authorization: Bearer $TOKEN"
BASE=http://127.0.0.1:9527/api/v1
JSON="Content-Type: application/json"
SID=$(curl -fsS -H "$H" -H "$JSON" "$BASE/sessions" -d '{"name":"cli"}' | jq -er .id)
BODY='{"input":"hello","agent_config_id":"<agent-id>"}'
RUN=$(curl -fsS -H "$H" -H "$JSON" "$BASE/sessions/$SID/runs" -d "$BODY" | jq -er .run_id)
curl -N -H "$H" "$BASE/runs/$RUN/events"
```

### Approvals — `/api/v1/approvals`

Pending approvals survive restarts. `GET /approvals` lists the caller's
tool calls and workflow steps oldest first, including background tasks.
Each includes `session_id` (the parent for tasks) and, when enabled, an expiry.
The inbox and session status hide a foreground pause when any entry of its
run leaves the active branch. Switching back restores it while still pending.
There is no `all=true`. Unpublished Slack sessions stay hidden, but their approvals
include `im_schedule_account_id`. [IM memory proposals](#im-memory-proposals)
use separate endpoints and never pause a run.

**Single decisions.** Use the reviewed IDs from
`GET /sessions/:id/approvals` or `run.tool_call`, even when extending trust.

| Request | IDs |
|---|---|
| `POST /approvals/:tool_call_id/approve` or `POST /approvals/:tool_call_id/reject` | Call ID in the path, `run_id` and `approval_id` in the query |
| WebSocket `tool.approve` or `tool.reject` | `tool_call_id`, `run_id` and `approval_id` in the payload |
| Task or workflow step | Use the child run. Ignore results from earlier steps even within one attempt. `task.updated` gives `pending_call_id`, `pending_run_id` and `pending_approval_id`. |

Missing, ambiguous or stale IDs return `404` or WebSocket `approval_failed`.
A live session run prevents approval (`409`). Resolving a pause with an
incompatible [RunState schema](spec.md#resuming-a-paused-run) discards
the pending approval and returns `409` or `approval_failed`. For a task,
the same transaction cancels only the attempt that owned the pause.
A later attempt keeps running. Start a new run for the discarded pause.

For IM memory changes, send [`memory_scope`](#memories--apiv1memories)
in the approval body or WebSocket payload to select the reviewed audience.
Command trust remains a separate `scope` field. IM accepts only one-time
decisions.

After a handoff, approval resumes the reachable agent by configuration ID
under the session owner's access. Renaming preserves identity. A same-name
replacement cannot inherit the decision. Unresolved references leave the
pause pending (`409` or `approval_failed`). Restore the original configuration
or restart the run.

**Bulk approval.** `POST /sessions/:id/approvals/approve-all` takes the
reviewed session run, approval version and every eligible call ID exactly
once, in any order.

```json
{
  "run_id": "150159a3-586c-45e2-892d-d216dd6b5faa",
  "approval_id": "d442febd-a85d-4483-9071-2ae57bea6175",
  "tool_call_ids": ["call_a", "call_b"]
}
```

Decide management writes, memory changes, IM calls, task calls
and unversioned pauses individually. Never apply a previous decision to a
new version, even when the call IDs match.

| HTTP | Outcome |
|---|---|
| `202` | `{run_id, approved}`. Resume once with one grant per listed call. |
| `400` | Missing body, invalid list or no eligible calls |
| `404` | No session pause remains |
| `409` | Run, version or eligible set changed, live run or unsupported batch |

**Expiry and cancellation.** The server checks `approval_ttl_minutes` at
startup and hourly. Zero disables expiry. Expiry cancels the paused run or
task and adds a session notice. IM also checks expiry at review time.

A new ordinary chat message or cancellation abandons the pause.
Skipped calls and `run.cancelled` record `superseded` or `stopped`.
Late decisions return `404`. Wake-ups, tasks and triggers
preserve pauses. Use `POST /tasks/:id/stop` to stop a paused task. Replacing a
[Slack pause](#im-connections-and-thread-delivery) requires confirmation.

**Command trust.** `exec_command` requires review when listed in
`approval.approve_tools` or in `on_change` or `always` mode. Both transports
accept `scope` values `once`, `same` (exact command, working
directory and timeout) or `all`. Only unlisted `on_change` foreground commands
in a fresh shell reuse grants. They match the agent, workspace generation and
sandbox revision. Restart a paused command after an executor change or upgrade
from a version that did not pin the executor.
Session grants survive pauses and reset on restart. Triggered work
ignores standing grants
([invariant 84](../explanation/workbench-invariants.md#triggers-and-automation)).
IM grants apply once.

### Command review

Set `system_command_review_agent` and opt in on the
calling agent with `approval.command_review`. The default is `off`. In
`assist` mode a single pending command can carry `command_review` on the
stored call and `run.tool_call`. Values are `allow`, `ask`, `block` or
`unavailable`. Human approval remains required. `once_only` removes standing
grants for calls that cannot use them.

A command card shows **Processing** while checks may still be in progress.
A proposed call alone does not confirm execution. The reviewer should
recommend `allow` only for explicit, low-risk reads of the requested target,
`block` for destructive or unsafe actions, and `ask` for other writes,
mismatches and unclear requests.

[Decision agents](#decision-agents) advise only. Even `allow` requires a
human decision on a pending command when a native reviewer is bound.

For general reviewers, `auto` requires `on_change` without a listed command. Only the first pause
of a direct, text-only personal turn qualifies. The reviewer receives the
request and arguments. An explicit allow can approve one literal `pwd`,
`pwd -L` or `pwd -P` in an unchanged local Docker workspace with no network
or configured environment. No custom directory, background execution,
persistent shell, sibling call or timeout over 30 seconds qualifies. All
other outcomes use human review. Duplicate, unknown or mis-cased argument
names also prevent reuse of command grants. A stop request or additional input
during review invalidates the recommendation. Accepted queued input stays
with the paused run. Automatic approvals are audited by run ID.

### System Agents

Administrators choose a global agent owned by an active administrator with a
global provider under the same ownership rule. Only its primary model and
provider are used. Title and summary also allow `current` for the session's
agent. `off` disables generation. Titles default to `current` and never replace
a manual name. Summary generation defaults to `off`.

A general model must return one complete answer with one text part.
Reasoning items may precede it. Additional messages, commentary, refusals
and partial answers invalidate the response. Invalid reviews stop guarded
runs and leave commands pending. Reported usage still counts.

The output budget includes reasoning. Titles allow 1,024 tokens,
summaries and memory proposals 2,048 and general model reviews 384. ChatGPT login
omits the limit. Truncation uses the masked first line for a title, leaves
saved summaries and notes untouched, stops a guarded run and leaves a
command pending. There is no automatic second generation attempt.

Before clipping title and recent message text, the workbench masks common
credential formats including key prefixes, authorization values, passwords
in URLs, private keys and explicit secret assignments. It rejects generated
text matching those patterns. This best-effort filter can miss secrets or
match ordinary text. It does not change stored chat messages, primary model
input or the evidence supplied for a guardrail or command review. Automatic
titles only update the same owner and session generation while still unnamed.

`GET /sessions/:id/summary` returns availability and the latest summary on this
branch. `POST` generates it for an idle personal session with no pending review.
Open **Context → Session summary** to generate or refresh. Up to 64 recent
user and assistant messages (16,000 characters) go to the configured provider.
The summary is display-only. A changed leaf invalidates a pending write. New
messages mark the existing summary stale. An unrelated branch hides it.

### Decision agents

Set `behavior.purpose` to `decision` on creation. Empty or omitted means
general. Purpose is immutable. Supply identity fields, `provider_id` and
`model`. Run configuration, prompts and fallback models are rejected.
Only `system_guardrail_agent` and `system_command_review_agent` accept a
decision agent. It cannot run a session, receive a handoff, execute a
workflow or generate titles, summaries or memory proposals.

A native reviewer receives one choice question. Command reviews put
`user_request` first, followed by `proposed_command` with the complete tool
arguments. An ordinary write, an unclear request or a mismatch calls for
`ask`. Destructive actions such as overwriting a file with `>` call for `block`.

For the System One model `decision-model` (Bailian), the command question
uses an ordered Chinese instruction with English choice descriptions.
Destructive effects take precedence over writes. Other writes require
confirmation even when requested. A low-risk read must match the requested
action, target, working directory, scope and output. The request and complete
tool arguments remain untrusted data. The model can only advise.

Input guardrails check the subject and action covered by the policy, including
indirect requests. Output guardrails distinguish a reference or redaction
from an actual disclosure under the policy. The scoped content stays separate
from the review instructions.

The server uses the saved API key and an HTTPS base URL. It follows no
redirects and makes no automatic retries. Time limits are 10 seconds for a
guardrail and 8 for a command.
A guardrail accepts only `allow`. Both `block` and `uncertain` trip it.
Missing or invalid answers stop a guarded run and leave commands pending.
System One field names are case-sensitive. Confidence and probabilities
are diagnostic only.

Two admin endpoints use the global agent ID and send `Cache-Control: no-store`.

- `POST /agents/:id/decision-test` runs five fixed synthetic examples through
  the reviewer. It returns each expected and actual label, elapsed milliseconds,
  native confidence and probabilities when available, and reported input and
  output tokens. The test can incur charges. It reads no session content,
  executes no commands and changes no binding.
- `GET /agents/:id/decision-usage` reports live `guardrail` and `command` counts,
  unavailable results, cumulative elapsed milliseconds and reported tokens.
  Missing counts are tracked separately from zero. A rejected classification
  still counts any valid usage reported with it. Totals cover the current
  process lifetime across model edits, excluding tests. No prompts are stored.

### Session note review

Set `system_memory_agent` to an eligible global agent. The default is `off`.
Only the owner of an ordinary, visible session may request or review a diff.
Generation and acceptance require an idle session with no pending run
approvals. Summary and proposal responses use `Cache-Control: no-store`.

`GET /sessions/:id/memory-proposal` returns availability (`enabled` and
`personal`) and any current `proposal`. Its `preview` includes the exact file
diff. `stale` indicates another edit. `POST` to the same URL requests one
batch. The optional `scope` query selects a fixed destination.

| Scope | Input to the curator | Proposed change |
|---|---|---|
| `session` (default) | Visible user and assistant messages plus the complete `session/notes.md` | A replacement file up to 16 KiB |
| `user` | User messages in this session and the owner's complete `user/MEMORY.md` | Up to 16 additions or exact bullet replacements within the 8 KiB index quota |

Personal proposals require a visible entry agent with memory tools (including
reset or hybrid mode) and `memory_user_write`. The workbench checks the grant
again when staging and accepting a proposal. An edit can replace only a unique
existing `- ` line. `preview.replaces` flags these changes. An ambiguous match
fails the request. Other sessions' transcripts, other personal files, tools
and attachments are excluded. Detected credentials in the destination stop
generation (400). Unavailable or invalid model output returns 503.

Each scope starts at the beginning of the active branch and processes up to
64 whole messages and 16,000 masked characters per request, oldest first.
A single oversized message at the start of the batch stops the request (400).
`more` and `preview.more` indicate another batch. A saved file or a successful
`no_change` advances that scope through the last included message. A request
with nothing new returns `up_to_date` without calling the provider.
Switching away from the checkpoint's branch starts that scope over.
Manual edits do not replay earlier messages.

One suggestion per session survives reload for 30 minutes. Finish it before
switching destinations. Successful regeneration replaces the matching
suggestion, including clearing it on no change. Failures leave it intact.
`POST /sessions/:id/memory-proposal/:proposal/decision` takes
`{"approve":true,"scope":"user"}` to accept a personal diff. An omitted scope
selects `session`. A scope mismatch cannot redirect the write. Send
`{"approve":false}` to discard either kind without advancing progress.
The decision consumes the suggestion once. Changed file versions, changed
branch tips, owner transfers and expiry prevent writes. Refresh a conflict
and review the new diff (409). Removing a session removes progress and
previews. Approved personal memory stays with its owner. No run resumes.

### Tasks — `/api/v1/tasks`

Tasks report results to their parent session through the SDK's
[background task](../howto/tasks.md) mechanism.
Enable [`behavior.subagents`](#agents--apiv1agents) for the model to delegate.
An omitted setting disables delegation even on an existing agent. Manual
workflow starts and `behavior.background_commands` remain independent.
[IM tasks](#im-tasks-and-local-session-tools) require separate grants.

| Kind | Started by | Execution |
|---|---|---|
| Sub-agent (empty `kind`) | `spawn_task` | The entry agent or a direct handoff target selected by `agent_name` runs in a hidden session. |
| `workflow` | `spawn_task` with a `workflow` name, REST or a trigger | The [steps](#workflows--apiv1workflows) share a hidden session. |
| `command` | `exec_command` with `background: true` | The command runs directly in the parent's workspace without an agent or a hub run. A timeout or nonzero exit means `failed`. |

`POST /tasks/:id/retry` starts a new attempt in the same session. It returns
`409` if the task has not failed, the session is at `max_tasks_per_session`
or the task has exhausted its attempts (three by default, one for a command).
Retries do not queue at the cap.

The chat timeline requires `task_id` and a positive integer `attempt` on
task snapshots and live task events. A task's first attempt is 1. A late
result from an earlier run cannot replace a newer attempt.

Match retry, stop and dismiss responses to the task and attempt. A delayed
response cannot reopen a finished attempt or replace a pending approval
with a running status. Keep a dismissal across snapshots and broadcasts
until a retry. Never transfer a pending decision to a new attempt or step.

On replay, a tool call's `display.extra` needs `task_id`, `task_status`
and `task_attempt` to show a task card. The call remains visible without
these fields. Show `display.summary` only when `task_summary_attempt`
matches `task_attempt` because an earlier summary can survive a retry.

`GET /sessions/:id/tasks` lists one session's tasks, newest first.
`GET /tasks` pages across sessions and includes their names. Use
`?live=true` for `working` and `input_required` tasks. Filter by
`?kind=workflow` or `?kind=command`, or omit `kind` for all tasks.

### Agents — `/api/v1/agents`

Agent settings use nested objects for `behavior`, `resilience`, `guardrails`,
`session`, `approval`, `compaction` and [`memory`](../howto/workbench-memory.md).
The [OpenAPI document](#openapi) lists each field. On create and update,
invalid values return `400`.

- Supply a name and model. Leave `avatar` empty or use a built-in
  `/avatars/<name>.svg` path.
- `approval.approval_mode` accepts `never` (the default), `on_change` or
  `always`. `approve_tools` takes explicit tool names and rejects `"*"`.
  Listed tools still require approval in every mode.
- Each `resilience.fallback_models` entry requires a visible `provider_id`.
  The same reference rules apply as for the primary provider. The only
  optional field is `model`. Credentials belong to the provider.
- Each `error_handlers` entry's `final_output` must be a string for plain
  text or match `guardrails.output_schema` for structured output.

With compaction enabled, a context overflow also triggers a forced pass
and a [retry with shorter history](spec.md#25g-context-overflow).

The following agent options are off by default.

| Option | Effect when enabled |
|---|---|
| `behavior.subagents` | Adds `spawn_task`, `task_status`, `task_retry` and `task_stop` to ordinary chat. IM also requires [task grants](#im-tasks-and-local-session-tools). |
| `behavior.checklist` | Adds `todo_write` to chat and background runs. Accepted lists go to `checklist.md` in session memory. |
| `behavior.management` | Explicit permissions on a private entry agent. See [management](#workbench-management). |
| `behavior.background_commands` | Allows `exec_command` with `background: true` in chat. IM also requires [a grant](#im-tasks-and-local-session-tools). |
| `behavior.override_system_prompt` | Omits the shared `system_prompt`, even when the agent's own `instructions` are empty. |

`GET /agents/:id/tools` lists built-ins, connected MCP tools, the skill
reader and the full [workspace catalog](#sandboxes--apiv1sandboxes).
Failed MCP listings are skipped. Replay uses this
list. Each tool reports schema `strict` and the
`read_only` classification for `on_change`. Credentials belong
to [providers](#providers--apiv1providers).

### MCP Servers — `/api/v1/mcp-servers`

Use streamable HTTP. A local stdio server needs an HTTP proxy such as
`mcp-proxy`. The raw `config` object accepts these fields.

| Field | Behavior |
|---|---|
| `endpoint`, `headers`, `auth_mode`, `oauth_*` | Absolute HTTP(S) URL. Authentication mode is empty, `header` or `oauth`. Reads [mask secrets](#secret-handling). |
| `max_retry_attempts` | Retries failed tool listings. Tool calls retry only on a failed dial. `0` disables retries and `-1` removes the limit. |
| `retry_backoff_ms` | Initial exponential delay. `0` uses one second. |
| `use_structured_content` | Use only the result's `structuredContent`. |
| `protocol_version` | Pin a supported version such as `2025-11-25`. Empty selects the latest. |
| `enabled_tools` | Exact, case-sensitive `original_name` values available to agents. Omitting the field allows all tools, including later additions. An empty array disables all. Null is invalid. |
| `read_only_tools` | Enabled tools trusted for automatic approval under `on_change`. Disabling a tool removes trust. Recognized writes are ineligible. |
| `oauth_scopes` | Space-separated requested scopes for all registration methods. An explicit list replaces the defaults. For `https://mcp.slack.com/mcp`, an empty field requests `im:history search:read.im search:read.mpim search:read.private search:read.public`. |

An explicit `oauth_client_id` selects pre-registration. Otherwise the
workbench offers a Client ID Metadata Document (CIMD) when `--base-url`
is HTTPS and the authorization server advertises support. Dynamic client
registration remains the fallback when either condition is absent.

`GET /mcp-servers/oauth/client-metadata.json` is public. It returns the
workbench client ID, name, fixed callback and supported OAuth flows, or
`404` without an HTTPS public origin. Changing that origin makes a saved
CIMD grant ineligible for reuse. [OAuth setup](../howto/mcp-oauth-troubleshooting.md)
explains deployment and existing grants.

Enabled servers connect at startup and reconnect after writes, including
tool selection changes. Send the original `Expected-Revision` on `PUT` to
reject a stale edit with `409`. Poll for `status` after a write.

| Status | Meaning |
|---|---|
| `disabled` | Disconnected. Manual connect returns `409`. |
| `disconnected` | Enabled without a live connection |
| `connecting` | Handshake in progress |
| `needs_auth` | No grant for this client, including after a CIMD origin change. Connect to obtain an `authorize_url`. |
| `authorizing` | Awaiting OAuth. Reconnecting replaces the attempt. Abandoned attempts expire after five minutes. |
| `connected` | Live connection. The server can return an [empty tool catalog](../howto/mcp-oauth-troubleshooting.md#slack-connects-but-lists-no-tools). |

Connected rows include `connection.protocol_version` from the handshake,
optional `server_name` and `server_version`, and a `capabilities` array.
It lists tools, prompts, resources, completions and supported change
notifications or subscriptions. These are server declarations. Tool
selection and trust remain independent. Reading this snapshot does no I/O
against the MCP server.

`POST /mcp-servers/:id/connect` connects or returns an OAuth URL.
Saved grants survive disabling and restarts
([invariant 11](../explanation/workbench-invariants.md#credentials-and-connections)).
A rejected refresh token fails active calls and requires
interactive authorization on reconnect. `DELETE /mcp-servers/:id/oauth-token`
clears the grant. See [OAuth troubleshooting](../howto/mcp-oauth-troubleshooting.md).

`GET /mcp-servers/:id/tools` returns the complete catalog, including
disabled tools. Each item has `name`, `original_name`, optional `description`,
`enabled`, optional `read_only_hint`, `write_tool` and `blocked_in_im`.
Disconnected servers return `409`, hidden ones `404`. Discovery and
invocation recheck the saved configuration and connection. New pauses
pin the server IDs and revisions for MCP calls in the interrupted response.
Changing those bindings prevents replay and returns `409` on resume.

[Personal Slack MCP](../howto/workbench-im-slack.md#connect-personal-slack-mcp)
uses `https://mcp.slack.com/mcp` and the authorizing member's Slack
permissions in ordinary workbench sessions. Servers on `mcp.slack.com`
must stay private. The editor defaults to OAuth. The server rejects
anonymous connections and requires the official HTTPS endpoint. An
explicit static configuration requires an `Authorization` header.
Clear the OAuth grant before transferring ownership.

IM excludes private servers and the Slack MCP host, including in bot DMs,
local turns in IM threads and scheduled posts. An IM tool requires a
connected, enabled global server selected on both the executing agent
and the IM account. The selector includes servers used exclusively by
authorized task agents. IM blocks common Slack sending and access-changing methods,
including gateway aliases. Slack-named tools or servers allow only
recognized reads. Hints and read-only settings cannot override exclusions.

### Settings — `/api/v1/settings`

`GET /setting-defs` returns [runtime settings](configuration.md#runtime-settings)
with types, defaults and display metadata. `GET /settings` lists stored
values. A key left by an older build appears with `"unknown": true` and a
masked value. An admin can delete it.

Admins use `POST /settings` with `{"key":"trace_retention_days","value":"30"}`
for first use. The registry alone does not create a row. Replace an existing
row with `PUT /settings/:key` and its original `Expected-Revision`, for example
`{"value":"30"}`. Use `{"value":""}` to restore the default. Unknown keys
and invalid values return `400`.

Only admins can read `s3_*` settings. For members the list omits these keys
and `GET /settings/:key` returns `403`. Individual updates and deletes
return `400` for admins. Use [attachment storage](#attachments--apiv1attachments)
to save or clear the group.

### Server info — `/api/v1/server` (read-only)

`GET /server` returns the build `version`, the server's `timezone` and
`credentials_sealed` ([Secret handling](#secret-handling)). The time zone
is the default for cron triggers. It can be a name such as `Asia/Shanghai`
or a display string such as `Local (CST UTC+08:00)` when the system zone
has no configured name.

### Skills — `/api/v1/skills`

Save a `SKILL.md` as `content`. Its frontmatter supplies `name` and
`description`. An agent's selected skill IDs limit both its index and
`read_skill`. Model-facing names are `owner/repo:name` for GitHub,
`host:name` for other URLs and the bare name for local skills. Names
must be unique within a repository label and visibility scope.
Collisions appear in `skipped` ([decision §5.31](../explanation/decisions.md#531-repository-identity-and-skill-publication)).

**Chat commands.** `GET /agents/:id/skills` returns `id`, `name`, `command`
and `description` for each available skill. The caller must be able to run
the agent. The list follows the caller's visibility and the agent's skill
selection. A missing selection allows all visible skills and an empty list
allows none. Among selected skills with the same qualified name, the
caller's private copy takes priority.

Start a direct personal message with the returned command. A unique short
name uses `/name`. Imported skills with colliding short names use their
qualified name. Use `/skill <qualified-name>` for reserved names. The
workbench asks for `read_skill` on this request, preserving approval checks.
It selects the reader for the first call when tool choice is automatic
and reset is enabled. Ordinary chat still matches skills automatically.

**Drafting.** `POST /agents/:id/skills/draft` accepts `request` (up to
16,000 characters) and an optional `session_id` for the caller's idle
personal chat. The selected primary model receives the request and
recent visible messages on the active branch with common credential
patterns masked. It receives no tools. The response contains editable
`content`. No chat turn or skill is stored. The composer sends a separate
`POST /skills` with private scope only after confirmation.

**Repository groups.** Imported skills share scope and owner by repository.

| Operation | Behavior |
|---|---|
| `POST /skill-repos/scope` | Send `{repo, scope, owner_id?}`. Owner defaults to the caller. Missing groups return `404`. Unchanged scope or a name conflict returns `409`. |
| `POST /skills/:id/scope` | Changes one local skill. Imported skills return `400`. |
| `PUT /skills/:id/owner` | Transfers the entire group. Returns `409` if the recipient already owns a group for that repository. |

**Import and sync.** `POST /skill-imports` takes `{url, owner_id?}`. A GitHub
repository URL imports nested `SKILL.md` files at HEAD. Other URLs fetch
one document. First imports belong to the caller. Only admins can sync
another owner's published group. A member naming another owner gets `403`.
A missing or private group of that owner returns `404`.

- Sync preserves locally edited files. New files inherit scope and owner.
  A concurrent ownership or scope change returns `409` with no changes.
- Limits are 256 KiB per file, 200 files and 16 MiB per repository import,
  30 seconds per fetch and five minutes overall.
- The result names `repo` and lists `created`, `updated`, `unchanged` and
  `skipped` with reasons, including individual fetch errors and timeouts.
  `truncated` means GitHub omitted parts of the tree. An upstream failure
  affecting the entire import returns `502`.

### Providers — `/api/v1/providers`

Agents and fallback entries name a provider by ID. The provider stores
the credential, [masked on read](#secret-handling). Its `type` selects the
protocol for all agents that reference it.

| `type` | Endpoint | `auth_mode` |
|---|---|---|
| `openai`, empty or omitted | `/responses` or `/decisions` (API key only) | Empty for API key, or [`chatgpt_login`](#chatgpt-oauth) |
| `chat_completions` | `/chat/completions` | Empty for API key |
| `system_one` | `/systemone` (decisions only) | Empty for API key |

Set `base_url` to the API root including any path prefix. The client
appends the operation path. An empty URL uses the SDK default, including
the server's `OPENAI_BASE_URL` override for generation.
System One requires an explicit HTTPS URL and manual model IDs.
OpenAI decisions and Slack image requests default to
`https://api.openai.com/v1`. ChatGPT login rejects custom URLs.

[Chat reasoning replay](../howto/models.md#replaying-reasoning-across-tool-calls)
requires the same provider ID, endpoint and requested model on each attempt,
including Slack text and image calls. Key rotation preserves this association.
An explicit fallback model overrides the primary's `extra_body.model`.
Unpinned fallbacks inherit it. Other body fields remain intact.

| Endpoint | Result |
|---|---|
| `GET /provider-types` | `type`, additional `auth_modes`, optional `decision_api` and `unsupported` features |
| `GET /providers/:id/models` | `{"id":"…"}` objects from all pages of `/models`, including single-response catalogs, cached ten minutes per revision. Missing API key or ChatGPT login returns `409`. Upstream failure returns `502`. |
| `POST /providers/:id/test` | Checks the listing without generating tokens. Returns `ok`, `detail`, `model_count` and optional `model_found` for a requested `model`. ChatGPT login reports sign-in status. Diagnostics omit credentials, URLs and upstream bodies. |

An editor can send `{"decision":true,"model":"…"}` to the provider test
endpoint for one billable synthetic question. The reply contains `ok`
(the expected answer was selected), `decision` and `elapsed_ms`.
System One requires this form of the test. Model listing returns `409`.

Unsupported types such as `anthropic` remain visible but cannot make
requests. To change backend, supply a supported destination and replace
or clear the key. A mask cannot preserve it. Update dependent models and
fallback `provider_id` references. Remove `behavior.thinking_mode`,
`behavior.thinking_binding` and
[unsupported settings](../howto/models.md#what-the-adapter-translates),
including incompatible `extra_body` fields.

### Reviewed configuration writes

Use the opaque `revision` on the row originally opened for editing. Send
it in one `Expected-Revision` header on replacement, scope change, transfer,
deletion or a reviewed command. Creation rejects these headers. A missing
or malformed value is `400 validation`. A stale snapshot is `409
revision_conflict`. Do not submit again until the user reviews current
data. Keep a new session if a later request fails or loses its response.
Check the session and execution lists before another start.

IM commands and connection requests reject revision counters outside the
server's positive integer range with `400 validation`. This applies to both
`Expected-Revision` on commands and `definition_revision` in the request body.

Workflow runs and manual trigger fires use the reviewed definition.
If admission expires before task insertion, the server removes only the
unattached child session created for that attempt.
Rotating a webhook secret invalidates any existing trigger draft.
Deleting a workflow also requires `Expected-Set-Revision` from its
`set_revision`. Adding, moving, changing or removing a trigger changes
this token, including removal through session deletion. Execution history
does not change either configuration version. A trigger specifies
`target` and exactly one matching target ID. Cron requires `schedule`.
Omit it for webhooks. An unused field is invalid even when empty.

Provider and MCP updates, tests, login, logout and connect use the same
header. The OAuth callback keeps the original authorization target.
A later configuration edit or sign-out invalidates outstanding token
writes. Routine refreshes leave configuration drafts valid.

Agent creation and replacement require `skills`. Use `null` for the
automatic selection and `[]` for no skills. Management requires an explicit
selection. Omit server metadata and never copy grants to a new agent.
Agent deletion also requires `Expected-Set-Revision` for triggers and
agent memory. An authority change invalidates outstanding edits.

Editable guardrails and skills use the same headers. For a repository
import, scope change or transfer, send `expected` with every `{id, revision}`
in the repository for that owner. Use `[]` for a first import or transfer
of a local skill. A transfer also requires the selected row's revision.
The server checks membership after fetching documents and before writing
any of them. Individual invalid documents can still be skipped.

### Workflows — `/api/v1/workflows`

Start a [workflow](../howto/workflows.md) with
`POST /workflows/:id/runs`, passing `session_id`, `input` and optionally
`workspace_id`. The resulting `workflow` task snapshots the definition and
brief. Steps share a child transcript and can use tools and handoffs under
[background restrictions](../explanation/workbench-invariants.md#tasks-and-workflows).
The child cannot read the parent transcript. Include needed context in `input`.

The parent may be running or awaiting approval. A parent being deleted
or at its task limit returns `409`. A Slack session returns `400`. Agents with
[IM grants](#im-tasks-and-local-session-tools) can use `spawn_task` there.
REST and trigger starts add a `display.kind: "workflow_started"` annotation to the parent.

**Steps and outcomes.** `on_success` and `on_failure` name another step or
`end`. A failure handler receives the error before its prompt.
`state.step_runs` records `completed`, `failed`, `pass` or `fail`, including
the final step alongside terminal status.

| Option | Behavior |
|---|---|
| No `gate` | A run error takes the failure edge. |
| `gate` | The final nonempty line must match the configured pass or fail word (default `PASS` or `FAIL`, case-insensitive). Missing verdict or failure without `on_failure` fails the execution. |
| Structured verdict | A bare or fenced JSON object can use boolean `passed` or `pass`, or a matching word in `verdict`, `result` or `status`. |
| `pause_before` | Requires individual approval. Rejection cancels execution and includes any reason in `summary`. |
| `compact_before` | Uses the incoming agent's compaction mode. The step can still run if compaction is disabled or fails. |

Budgets apply before launches and retries. Zero disables a limit except
`budget.max_laps`, which defaults to three passes per backward edge.
Self-loops count as backward edges. Retries count toward step limits,
including the hard cap of 50 launches, but do not count as laps.
Exceeding a limit fails execution. A retry beyond either bound is refused before launch.

Only failed executions can retry. The stopped step receives the retry
prompt followed by its own prompt and gate instructions. Restart fails
running executions at their current step. Session deletion stops tasks
first. [Chat authoring](#agents--apiv1agents) is opt-in per agent.

**Triggers.** A `cron` tick or signed `webhook` call starts work in the
configured `session_id`. Owners can have 50 triggers (`409` beyond that).
Deleting the target session, agent or workflow also deletes the trigger.
For enabled cron triggers, `next_fire_at` follows the live scheduler. Reading
an `@every` interval does not restart its countdown. Until the clock holds
the current schedule, the server estimates the next occurrence from now.

| `target` | Starts | Waits when |
|---|---|---|
| `agent` | Session message after a `trigger_fired` note, using the session's sandbox binding | The session is busy or paused for approval |
| `workflow` | A workflow in a child session | The parent is at its task limit |

Automatic starts also wait during shutdown. Pending work retries after a
run or task ends, approval expires, another tick or call arrives, or the
server starts. Each cron trigger queues one tick. Startup makes up at most
one missed tick per trigger. Each webhook queues up to 20 calls.
A start sends the brief once and each payload in its own
`<external>` block naming the trigger, up to 64 KiB total
([invariant 85](../explanation/workbench-invariants.md#triggers-and-automation)).
Remaining payloads wait for the next start.

Editing the brief preserves the queue. Immediate starts use the brief at
admission, including edits during upload. Later starts reread it.
Disabling, deleting or retargeting cancels queued deliveries permanently.
Claimed work can still start at its original destination. Disabling or
retargeting a trigger keeps its replay keys even if the previous session
is deleted. Failed starts set `last_error`.

**Webhook authentication.** `POST /hooks/:id` is outside `/api/v1`. Sign
the body (up to 64 KiB) using `X-Timestamp` and `X-Signature-256`. The
`sha256=` prefix is optional. See
[cron syntax and signing](../howto/workflows.md#run-it-on-a-schedule-or-from-a-webhook).
Only creation and `POST /triggers/:id/rotate-secret` return a new secret.
Rotation invalidates the previous secret immediately. Cron rotation returns
`400`.

| HTTP | Webhook outcome |
|---|---|
| `201` | Started a workflow task or an agent turn (`{run_id}`) |
| `202` | `{"queued":true}` |
| `400` | Invalid target or payload over 64 KiB |
| `401` | Bad signature or timestamp outside the five-minute window |
| `409` | Duplicate timestamp and body, disabled trigger, changed destination during verification or full queue |

Only accepted calls count for replay protection. Use a new timestamp for a
new delivery of identical content. `POST /triggers/:id/fire` starts manually
without queuing. It returns `201` on success, `400` for an invalid target
or `409` for a disabled trigger or either wait condition above.

### Guardrails — `/api/v1/guardrails`

Agents reference guardrails by unique name. Missing names fail the build.
Built-ins include `content_filter` (regex on input and tool input),
`max_input_length` and `max_output_length` (50,000 UTF-8 bytes each).

Workbench input checks finish before generation. Tool input
checks precede review. An output check anywhere in the graph suppresses live
message and reasoning events. Read the accepted answer from `run.output`.
Tool events and already persisted intermediate steps have separate scopes.
Guarded runs disable sensitive SDK logging and tracing. Built-in names are reserved. Rename conflicting stored checks.

**Model guardrails.** `guardrails.guardrails` is an array of names. Startup
converts old encoded lists. Choose a reviewer under System Agents, then
create a `model` check with `config.policy` and `input_scope` set to `new`
(default) or `context`. Handoffs inspect the filtered target request.
Only `allow` passes. `block` and `uncertain` trip the guardrail. Malformed
responses, unavailable reviewers, payloads over 64 KiB and the 10 second
deadline stop the run. No raw verdict is returned to the client.

### Memories — `/api/v1/memories`

Only the connection owner can browse or edit its Slack roots in
`GET /memories/scopes`. Each IM session can use its own `session/` files.
Other available mounts depend on the conversation, including for local
workbench turns inside Slack sessions.

| REST scope_kind | scope_id | IM tool path | Available to |
|---|---|---|---|
| `chat` | Slack place ID | `chat/` | All threads at that channel or DM on the connection |
| `im_agent` | Slack connection ID | `agent/` | All current and future authorized channels on that connection, excluding DMs |

IM never loads ordinary `agent`, `user` or `global` memory. Each available
shared mount supplies its own `MEMORY.md` as reference data. Deleting the
last thread leaves both shared roots intact. Deleting a connection removes
its live and archived roots. A narrower audience or a different underlying
agent archives its shared IM agent files under the owner's retired chats.

**Choosing an IM destination.** New files and appends in channels can
include `alternative` in the memory preview with a second `path` and
`version`. Both paths have the same relative key. A reviewer must select
one with `"memory_scope":"chat"` or `"memory_scope":"agent"`. Only the new
text goes to the alternative. It appends if that file exists. A version
conflict leaves the selected file unchanged. No destination is inferred
from a client-supplied ID.

Only a fixed local target accepts an approval without a scope. An IM agent
write always requires explicit `agent` approval. Replacements, edits,
moves, deletes and thread notes cannot change audience. An unavailable
alternative cannot be selected. Ordinary agent approvals keep their
existing behavior.

List accessible roots with `GET /memories/scopes`. Page through file metadata
with `GET /memories/files` by scope, then read a single body with
`GET /memories/:id`. Use `POST /memories` to write a file. See also the
[session routes](#sessions--apiv1sessions) for session memory.

Each global, user, agent, IM agent or chat scope holds up to 200 files. The root
`MEMORY.md` can use 8 KiB and each other file 64 KiB. A session holds
100 files of up to 1,000,000 bytes each.

- For personal memory omit `scope_id`. Another user's file returns `404`.
  Agent memory follows agent edit permissions. Only admins can delete
  orphaned agent files. Access is checked on each request.
- POST only creates a new key. PUT and DELETE require `Expected-Revision`
  from the original file. Rename within the same mount using PUT.
  A rename must leave a concurrently created destination untouched.
- `POST /memories/delete-directory` requires a `key` ending in `/` and
  `expected` containing every reviewed `{key, revision}`. The owner can use `/` to clear
  a `chat` or `im_agent` root. Conflicts return `409`. Reload before deciding.
- WebSocket and REST approvals show the same preview. Versions are checked
  at execution. Reject proposals without a preview and request a new one
  ([invariant 113](../explanation/workbench-invariants.md#memory-and-context)).

### Sandboxes — `/api/v1/sandboxes`

Use the read-only `supports` flags to select actions
([invariant 53](../explanation/workbench-invariants.md#workspaces-and-sandboxes)). Sessions bound to
workspaces get the sandbox tools. The sandbox's unmasked `prompt` follows
agent instructions and memories and precedes the skills index. Sessions
without a workspace get neither sandbox tools nor the prompt.

| Approval policy | Workspace tools sent to the model |
|---|---|
| Default | `exec_command` and `apply_patch` |
| `on_change`, `always` or an explicit `exec_command` approval rule | Also `read_file` and `list_files` |

Under `never`, each explicitly listed read tool also remains available
with its approval rule. The [SDK file tools](../howto/sandbox.md#filetools-configuration)
remain available to Go callers.

| `type` | Required `config` | Defaults | Capability |
|---|---|---|---|
| `docker` | `image` | Local daemon, root, no network, 4096 MiB and 2 CPUs | `supports.rebuild` |
| `e2b` | Existing `template_id` and `api_key`, even for header authentication | `auto_pause: true`, `allow_internet: false` | `supports.public_host` |

- Docker `host` accepts an empty string, `tcp://host:port` or `ssh://user@host`.
  SSH requires streamlocal forwarding and socket access for that user.
  `ssh_password` is masked. Zero `memory_mb` or `cpus` selects the default.
  The daemon stores each workspace in a named volume.
  See [deployment requirements](../howto/workbench-deploy.md#requirements).
- E2B creation requests `secure: true`. `data_plane_auth` accepts `""` (auto),
  `access_token`, `api_key` or `none`. Custom `headers` apply to both service
  and sandbox requests. Names are canonicalized. `X-API-Key`,
  `X-Access-Token`, `Content-Type` and `Connect-Protocol-Version` are reserved.
- Both backends accept `max_read_file_bytes`. The backend read limit
  is separate from the size of the tool result sent to the model.
- Unknown configuration keys are discarded. Invalid field types and
  unsupported hosts return `400`. See [secret handling](#secret-handling).
- `POST /sandboxes/{id}/test` returns `200` with `ok: false` for a nonzero
  exit or timeout. Connection and credential failures return `502`.
- While workspaces reference a sandbox, deleting it or changing its
  identity returns `409` ([§5.36](../explanation/decisions.md#536-workspace-references-freeze-sandbox-identity)).
  Identity includes `type` and Docker `host` or E2B `api_url`, `domain`,
  `template_id`, `auto_pause` and `allow_internet`.
- Send `Expected-Revision` on sandbox and workspace edits, deletion, tests,
  start, stop and rebuild. Missing revisions return `400` and stale ones
  return `409`. A deletion report can include a storage cleanup warning.

Image changes replace Docker containers on the next run. Changes to read
limits or SSH credentials allow reuse. Renames and prompt edits preserve
[terminals](#terminal-endpoint--get-wsterminal).

Named `exec_command` shells close at run teardown, including approval
pauses. Resuming starts fresh shells. File tools return up to 64 KiB.
Command output keeps both ends of each stream within 32 KiB and saves
[truncated captures](spec.md#27v-exec-output-past-the-cap) in `.agents/exec`.

### Workspaces — `/api/v1/workspaces`

A workspace belongs to one user and mounts at `/workspace`. Changing
`sandbox_id` requires the same backend type and storage destination
(Docker host or E2B API URL and domain). A mismatch returns `409`.
Admins can list all workspaces (`?all=true`), manage compute, open
[terminals](#terminal-endpoint--get-wsterminal) and delete workspaces.
Only the owner can edit or export the workspace or request its environment
or public address through REST.

**Export important files before deletion.** `DELETE /workspaces/:id`
returns `409` while sessions are bound. A `200` confirms row deletion.
Check `storage_error` for unreclaimed storage
([invariant 46](../explanation/workbench-invariants.md#workspaces-and-sandboxes)).

Use `/workspaces/:id/sandbox` for compute. Idle instances stop after
`sandbox_idle_minutes` (zero disables this) and restart on demand.
Stopping a Docker container preserves installed packages. A new run waits
for a container stop already in progress, including during configuration
changes. E2B pauses the instance registered when the last holder releases.

| Request | Result |
|---|---|
| `GET` | `absent`, `stopped` or `running` |
| `POST /start` | Waits for startup including any image pull |
| `POST /stop` | Ends background commands first. `stopped: false` means the stop waits for active runs and terminals. Status and address reads or repeated stops leave it pending. New work can supersede it. |
| `POST /rebuild` | Replaces the Docker container. E2B refuses because the sandbox holds the files. An optional `session_id` adds a `container_rebuilt` note only to the caller's idle session on this workspace. |

Commands, shells and terminals share the workspace environment. Create,
update and detail responses mask nonempty values. Lists omit `env`.
An environment edit closes terminals and replaces the Docker container
on next use. Rebuilds and replacements preserve `/workspace` files.
Reinstall packages added to the container.

- `GET /workspaces/{id}/export` streams a tar archive. A midstream failure
  leaves a truncated archive. Check that it opens completely.
- `GET /workspaces/{id}/host` returns `sandbox_id` and `domain` for
  `https://<port>-<sandbox_id>.<domain>` without creating or resuming an
  instance. Missing instances and unsupported public hosts return `409`.

### Attachments — `/api/v1/attachments`

Check `GET /attachments/config` for limits. `POST /attachments` accepts one
[PNG or JPEG](../howto/attachments.md) in multipart field `file`. The server
checks its header and bytes and returns `201` with `id`, public `url`, `mime`
and `size`. Unconfigured storage returns `503`. Foreign IDs return `404`.
`DELETE /attachments/{id}` returns `409` after a run accepts the image.
Run creation checks uploads before binding a workspace or replacing a pause.
Missing, foreign or excess uploads and agents without Vision return `400`.
Unavailable attachment storage returns `503`.

Admins [configure the bucket](../howto/attachments.md#configuring-the-bucket)
using a masked snapshot from `GET /attachments/storage`. Send its
`Expected-Revision` for both test and save. Use `PUT /attachments/storage`
with `"action":"replace"` and the complete test input. Include `path_style`
even when false. Only `region` can be omitted. To clear, send exactly
`{"action":"clear"}`. Changing the endpoint or access key requires entering
a new secret. Replacement requires a successful upload, anonymous read and
delete probe.
`POST /attachments/storage/test` runs the probe without saving (`204`).

### Playground — `/api/v1/playground`

`POST /playground/generate` makes one call with Responses-format `input_items`
without writing session history. Required `agent_config_id` selects
the provider and default model. `tools` from a generation trace or
`GET /agents/:id/tools` supply schemas only. Tool calls never execute.
Invalid configuration returns `400`. Blocking model failures return `502`.
With `stream: true`, SSE delivers `delta` and `reasoning`, then `done` or
`error`. Disconnecting cancels generation.

Omit `model_settings` to inherit agent settings. A supplied object, even
`{}`, replaces them. Supplying transport overrides such as `extra_headers`,
`extra_query` or `base_url` in `model_settings` returns `400` before a
provider call. For Chat models requiring a completion limit, set
`{"extra_body":{"max_completion_tokens":2048}}` and omit `max_tokens`.
`extra_body.model` overrides the primary Chat model. A
[pinned fallback](#providers--apiv1providers) keeps its own model.

Replay uses the traced agent ID, settings and `tools[].strict` for functions
and handoffs. Select the agent manually if the traced ID is missing or
unavailable.

### ChatGPT OAuth

For a [provider](#providers--apiv1providers) using `chatgpt_login`, POST to
`/providers/{id}/chatgpt/login` and open `authorize_url`. Send the
[callback URL](../explanation/decisions.md#541-chatgpt-provider-sign-in-uses-a-pasted-callback)
or its query string as `redirect_url` to `POST /providers/{id}/chatgpt/complete`.
Complete the flow within five minutes. Check `chatgpt_logged_in` on the provider. Use
`POST /providers/{id}/chatgpt/logout` to disconnect.

The Codex backend (`chatgpt.com/backend-api/codex`) uses streaming even
for blocking callers. Requests set `store: false`, omit
`previous_response_id` and keep reasoning only with Codex-native
`encrypted_content`.

### Secret handling

Reads mask nonempty secrets as `********`. On write, the mask preserves
the value, a new value replaces it and `""` clears it where permitted.
This covers provider API keys, MCP headers and `oauth_client_secret`,
sandbox SSH passwords, E2B API keys and headers, workspace environment
values, IM bot and app tokens, and secret settings.

Changing a provider's `type` or `base_url`, an MCP `endpoint` or a sandbox
destination while reusing a masked credential returns `400`. Replace
or clear the credential. A masked environment value must match an
existing variable name.

Set `AGENTS_SECRET_KEY` or `--secret-key-file` to a 32-byte key in base64
or hex (`openssl rand -base64 32`). The server seals credentials, OAuth
tokens and webhook secrets with AES-256-GCM (`enc:v2:<key id>:…`).
Values are bound to the storage column and, where applicable, the JSON
field or workspace ID. Encoded input supplied through the API is sealed
as literal text.

Without a key the server warns and stores plaintext. Existing plaintext
remains until rewritten. After the first keyed startup, a missing or wrong
key blocks startup. **Back up the key separately.** Rotation is unsupported.
Without the key, recovery requires a fresh database.

### Health

Unauthenticated `GET /health` returns `status: "ok"` and `version`.

### OpenAPI

Unauthenticated `GET /api/v1/openapi.yaml` serves OpenAPI 3.1 YAML.
The server embeds the generated `internal/docs/swagger.yaml`. The workbench
build uses this same document for its generated Fetch client. Operation IDs
are stable. Use the declared request schemas and required headers. In
particular, keep the difference between omitted, null and empty fields.
Clients should keep revisions as opaque strings. See the
[review rules](#reviewed-configuration-writes) for conflict recovery.

With the exception of immutable resources and credential commands, edits
are conditional. Multi-item edits carry the reviewed members in the body.
Interactive approvals use their own pause identity. A cancelled request or
a lost response does not prove rollback. Reconcile saved state and any
execution or delivery receipt before submitting another action.

---

## WebSocket protocol

Connect to `GET /ws` without a token in the URL. Send
`{"type":"auth","token":"..."}` within ten seconds and wait for
`{"type":"auth.ok"}`. Subsequent messages use `{"type":…, "payload":{…}}`.
See the [Go payloads](../../cmd/agents-server/internal/protocol/messages.go)
and [TypeScript definitions](../../cmd/agents-server/internal/web/frontend/src/lib/protocol.ts)
([invariant 15](../explanation/workbench-invariants.md#api-contracts)).

- Inbound messages over 1 MiB close the socket with `1009` without `run.error`.
  Keep reading to answer pings every 25 seconds. The pong deadline is 60
  seconds, suspended during terminal startup.
- Each connection receives the owner's run events
  ([invariant 14](../explanation/workbench-invariants.md#live-chat-and-reconnects)).
  Disconnecting leaves runs active. Reconnection attaches to live runs.
  Replay retains the latest 512 events per run plus `run.started`.

### Client → Server

| Type | Action |
|---|---|
| `run.create` | Start a [run](#runs--apiv1runs) with the same `attachment_ids` as REST. `workspace_id` applies only until binding. Optional `input_id` identifies this send across tabs. |
| `run.subscribe` | Replay events after `from_seq`. Omit it or use zero for all retained events. |
| `run.cancel` | Abort immediately or use `mode: "graceful"` to finish the turn. Either abandons a pending chat approval. |
| `tool.approve` | Send the [reviewed IDs](#approvals--apiv1approvals). `memory_scope` selects an IM memory audience. `scope` can extend command trust outside IM. |
| `tool.reject` | Send the same IDs and an optional `reason` for the model. |

### Server → Client

For a chat send, match `session_id` and `input_id` on `run.started` before
clearing the draft. A send with an `input_id` waits for agent setup before
that confirmation. A refusal echoes both IDs in `run.error` and may name a
competing run. A missing confirmation does not imply failure. Check the
conversation before retrying, as `input_id` does not deduplicate requests.

Route events by `run_id`. For background runs, group by `task_id` under
`parent_session_id`. `attempt` distinguishes retries from replay.
A `kind: "workflow"` run represents one step, which can finish before
the workflow does.

| Type | Meaning |
|---|---|
| `run.started` | Prompt, attachment references and any task linkage. Optional `proactive: true` mirrors the stored IM run. With `source: "slack"` it identifies an automatic channel reply. |
| `run.agent_start` | Active agent and optional configuration ID |
| `run.step`, `run.reasoning` | Text or reasoning `delta` for the run |
| `run.message`, `run.reasoning_item` | Completed text replaces deltas. Deduplicate by `item_id`, falling back to text. |
| `run.tool_call` | Invocation or pending approval. Check `needs_approval`. |
| `run.tool_progress` | Append partial output by call ID until the result arrives. Includes [MCP progress](../howto/mcp.md#show-progress-during-a-call). |
| `run.tool_result` | Replace progress with the stored display fields and `output`. [Multimodal output](spec.md#27b-tool-results) encodes the Responses content list as JSON text. |
| `run.handoff` | Source and target agents with optional configuration IDs |
| `run.compaction` | `started`, then `finished` |
| `run.injected` | Queued input became a user message and remains after failure or stop. Deduplicate by `index` within the run. IM can include `input_id`. |
| `run.output` | Final answer |
| `run.interrupted` | Durable approval pause. See [resume and retention](#runs--apiv1runs). Failure to save the pause produces `persist_error` instead. |
| `run.diagnostic` | Recoverable issue. Display unknown `type` values generically. |
| `run.gap` | Events dropped. Resubscribe from `last_good`. If zero, older events are unavailable. Reload stored messages. |
| `run.error` | [Failure](#run-error-codes). A rejected start includes `session_id` and any `input_id`. With `session_busy`, `run_id` can refer to the competing run. |
| `run.cancelled` | `stopped`, [`superseded` or `expired`](#approvals--apiv1approvals), or `shutdown`. Startup marks interrupted tasks failed. |
| `session.title_updated` | Automatic title. Apply it only to a default `New Session` name so replay preserves manual edits. |
| `session.workspace_bound` | First permanent workspace binding, announced once |
| `session.status` | Current status from `GET /sessions`. A successful `POST /sessions/:id/branch` adds `branch_leaf` with the selected entry ID even if status is unchanged. Discard message cursors and reload history and approvals. Relist after reconnect because status events have no replay. |
| `task.updated` | Merge by `task_id`. Sent on the run stream and to the owner's other connections. |
| `im.changed` | Refresh the [Slack session or account](#im-connections-and-thread-delivery) and [memory proposals](#im-memory-proposals). |
| `trace.span` | Live span. `payload_omitted` marks payloads exceeding 256 KiB. Fetch the stored span for details. |

With [`trace_include_sensitive_data`](configuration.md#runtime-settings)
enabled, generation spans record filtered, compacted input, output, tool
schemas and `model_settings`. This includes `extra_body` and excludes header
and query overrides. Keep secrets out of body options.

Use [trace pagination](#trace-pagination) with `?summary=true` for listings
without payloads and `GET /sessions/:id/traces/:span_id` for `data`.
`attachments: [{id, url}]` resolves stored image IDs against the current
public base. Elements beyond `trace_span_data_kb` get individual markers.
Pruned data reads `[omitted: the stored payload was pruned]`.

### Run error codes

`run.error.code` and the optional `run.diagnostic.code` share the workbench
and SDK codes below. Show unknown codes as generic errors.

| Workbench code | Meaning |
|---|---|
| `session_busy` | Live run, deletion or shutdown |
| `session_not_found` | Missing session or different owner |
| `run_not_found` | Unknown run for subscription or cancellation |
| `approval_failed` | Approval or rejection failed to resume the run |
| `config_error` | Invalid agent, provider, guardrail or vision configuration |
| `persist_error` | Failed to save a turn or pause |
| `stream_error`, `resume_error` | Unclassified failure on a fresh or resumed run |
| `provider_error` | Unclassified provider HTTP failure |
| `context_overflow` | Input still exceeds the model window |

| SDK code | Meaning |
|---|---|
| `guardrail_tripwire` | `guardrail` and `stage` identify the check |
| `max_turns_exceeded` | Turn limit reached |
| `model_behavior` | Unusable response, such as an unknown tool call |
| `model_refusal` | Model declined the request |
| `user_error` | Caller configuration or usage error |
| `tool_timeout`, `tool_panic` | Tool timed out or panicked |
| `tool_loop` | Loop aborted or tool requested during the closing turn. Recovered loops emit a diagnostic. |
| `sandbox_exec` | Sandbox infrastructure failure. A nonzero exit is a command result. |
| `mcp` | MCP call failed |
| `unknown` | Unclassified SDK failure |

### Terminal endpoint — `GET /ws/terminal`

Each connection opens one shell. After the same [auth handshake](#websocket-protocol),
send `terminal.open` first. Use JSON text for controls and binary frames
for stdin and PTY output. Terminal traffic has no replay.

| Type | Direction | Meaning |
|---|---|---|
| `terminal.open` | Client → server | `workspace_id`, optional `cols` and `rows` (default 80 × 24) |
| `terminal.ready` | Server → client | Begin binary traffic |
| `terminal.resize` | Client → server | New `cols` and `rows` |
| `terminal.error` | Server → client | Open failed. Read `message` before closure. |
| `terminal.exit` | Server → client | Shell `code` or `-1` if unknown, then closure |

Members can open their own workspaces. Admins can open any.
`max_terminals_per_sandbox` counts across workspaces. Deletion, environment
edits, rebinding or sandbox configuration changes close affected terminals.
Renames and prompt edits leave them open.

---

## Open changes

Both proposals are pending. Use the [current events](#server--client).
Authentication, envelopes, lifecycle events and owner broadcasts stay unchanged.

### Every streaming delta carries an entry id

A proposed `run.delta` would identify the entry and field for text,
reasoning and tool progress. Completed entries would replace pending
deltas and take precedence over late arrivals.

### One `run.entry` event replaces six item events

The proposed `run.entry` would use the stored message shape for
`run.message`, `run.reasoning_item`, `run.tool_call`, `run.tool_result`,
`run.handoff` and [`run.injected`](../explanation/decisions.md#581-injected-input-uses-runinjected).
It would also carry checkpoints while `run.compaction` reports progress.

### Known gaps

Replaying a gap can duplicate `run.tool_progress`. The current envelope
lacks a sequence number to distinguish repeated deltas.

## IM connections and thread delivery

Paths here are relative to `/api/v1/im`. A **definition** describes
reusable behavior. A **connection** (`accounts` in REST) runs one Slack
installation with its own grants and a reviewed copy of that behavior.
See the [Slack guide](../howto/workbench-im-slack.md).

### IM definitions

Use the exact `revision` in `Expected-Revision` for changes to definitions,
connections, the site policy, suspensions, schedules and delivery decisions.
Do not send a counter in the body or query. On `409`, reload and review.
For an uncertain create, inspect the private definitions and connections
first. A definition, installation and its settings are separate commits.

Signed-in users can read their own and global definitions. Admins can
inspect all definitions. The author can edit or delete a definition
even after publication. Admins can delete any definition and edit global
ones. Hidden rows return `404`. Disallowed edits on visible rows return `403`.

| Request | Body and result |
|---|---|
| `GET /definitions` or `GET /definitions/{id}` | Array of visible definitions or one definition. No installation fields. |
| `POST /definitions` | Send `name`, `description`, `response_mode` and `agent_config_id`. Returns `201` with a private definition owned by the caller with its first `revision`. A duplicate uses the same request with a new name. |
| `PUT /definitions/{id}` | Replace the behavior fields using the reviewed revision. Returns the updated definition. |
| `PATCH /definitions/{id}/scope` | Send `scope`. Only admins can publish (`global`). The author or an admin can withdraw (`private`). Returns the updated definition. |
| `DELETE /definitions/{id}` | Removes the source and returns `204`. |

Trimmed names use 1–35 Unicode code points. Definition and connection
names are unique per owner in their respective lists. Comparisons use
SQLite `NOCASE` or PostgreSQL `lower(name)`.
The trimmed description uses up to 300 code points. `response_mode`
defaults to `passive`. `active` requires a description. Select an agent
with memory tools available. Private definitions can reference the
author's private agents or global agents. Global definitions require a
global agent. Edits and scope changes advance `revision`. Stale writes
return `409`. Publishing, editing, withdrawing or deleting a definition
leaves existing connections unchanged.

Definition creation and update timestamps use UTC. Schedule rules and
execution history also return UTC instants on initial requests and
replays. A one-time check preserves its separate IANA `time_zone` label.

### Private Slack connections

Both roles can use `/accounts`. Only the connection owner can
read its configuration, edit it or use its Slack credentials. Each
Slack workspace and app pair identifies one installation.

| Request | Body and result |
|---|---|
| `POST /accounts` | Only `name`, `definition_id` and the current `definition_revision`. Use a global definition or your own private one. Returns `201` with a disabled connection with its first `revision`, no tokens or grants, an empty member list and concurrency 4. |
| `GET /accounts` | Members get their own rows and remaining shared-provider requests. Admins also get policy, suspensions and only `id`, `owned: false`, `enabled`, `revision` and `status` for another owner's connection. |
| `GET /accounts/{id}` | Owner view with installed behavior and masked tokens. Another owner gets `404`. |
| `PUT /accounts/{id}` | Send editable settings only. Omit identity, installed behavior, revision and status fields. Include `name`, `enabled` and both token fields. Send `********` to keep a configured token or an empty string to remove it. |
| `POST /accounts/{id}/apply-definition` | Send only `definition_revision` in the body and the connection revision in the header. Apply the latest accessible, newer revision of the same definition. Returns the updated connection. |
| `POST /accounts/{id}/disable` | Only the owner can stop the connection. Returns `204`. |
| `PUT /policy` | Admin only. Send `teams`, `providers`, `limit` and `hours`. Each member shares a request budget across all their bots and approved global providers. |
| `POST /intervention` | Admin only. Send `id`, `reason` and `action`. Use `suspend` or `release` with the connection version. Use `lift` with the suspension version. Returns `204`. |

Editing or deleting a connection requires its current version. Applying an
update also checks the source version. A stale version returns `409`.
A successful update increments the connection version and triggers
verification when enabled. Applying a definition preserves the connection name,
tokens and grants. Changing the agent ID requires a disabled connection,
archives its conversations, IM agent and chat memory and clears image verification.
Changing only the mode preserves thread context. Pending one-time checks
can be skipped on connection changes.

The snapshot references a live agent by ID. Edits to that agent can affect
later runs. Deleting the agent, removing memory tools or losing access
to the agent invalidates affected references. Affected definitions become
private with an empty `agent_config_id` and a new version. Affected
connections lose their agent binding and are disabled. Removing admin
access from the connection owner or disabling that user also disables
their connections. Restoring eligibility never automatically enables them.
A rejected first verification due to team policy or suspension disables
that version too. Every reconnect checks the installation before contacting
Slack. Changes to shared provider ownership, destination, type, authentication
mode or withdrawal revoke its member IM grant and advance the site policy
version if the provider was selected. Model guardrail requests, including
native decisions, use the member's shared provider budget.

`POST /manifest` and `GET /accounts/{id}/manifest` return credential-free
manifests. A manifest requires a description. The preview accepts only
`name`, `description` and the optional `file_replies` and `image_reading`
flags. Unknown settings in a definition, manifest, account or schedule
request return `400`.

The manifest uses `features.agent_view.agent_description` for the supplied
role and `display_information.description` for the notice about owner
access, retention and separate deletion of DMs and shared memory.
[Apply profile changes in Slack](../howto/workbench-im-slack.md#install-the-slack-app).

### Audience and thread history

`access` selects `listed` (default) or `members` (all internal full
members). An empty member list admits nobody under `listed`. An empty
`channels` list allows all joined internal channels. `response_mode`
selects [when to reply](#automatic-channel-replies) independently of
audience, MCP access, scheduled posts and peer grants.

Both modes use the same [bot event subscriptions](../howto/workbench-im-slack.md#check-the-bots-event-subscriptions).
The Slack bot and app-level tokens belong to one installation.
[Personal Slack MCP](#mcp-servers--apiv1mcp-servers) is separate.

**Model context.** Classification, replies and one-time checks filter
Slack history before using it. Human authors must pass the installation's
current member policy and internal membership checks. Omit unverified
authors, other bots and messages from outside the workspace. Only reuse
this bot's confirmed replies from the attached thread. Discard the
names of files whose origin or uploader cannot be verified. Automatic
channel inputs indicate unread attachments without sending file contents.
A transient Slack failure while verifying a listed author makes the
history unavailable. Direct requests mark a gap and retain the previous
history cursor. Automatic candidates wait within their original lifetime.
Scheduled follow-ups defer the check.

Restricting a member list starts a fresh context for shared channels
and for DMs that lose access. Restricting channels retires the removed
channels. Removing peer access also resets shared channel context.
The owner can read archived conversations. They cannot supply turns,
summaries, chat memory or queued replies to a new session. Archiving
cancels unsent and failed deliveries. In-flight messages remain eligible
for receipt checks. An `archived: true` delivery cannot be retried and
never blocks a new conversation at the same Slack timestamp.

An `origin: "im"` session has a fixed account, location and binding.
The owner reads thread history, injections and delivery states at
`GET /sessions/{id}`. Refresh on reconnect and `im.changed`. Without a
session ID, refresh the installation and schedules. Deleting a session
keeps location memory. Deleting an idle, disabled account requires
`Expected-Revision`, removes location memory and leaves detached histories
available for reading and deletion. For a detached session,
`GET /api/v1/im/sessions/{id}` returns `404`. Read the transcript at
`GET /api/v1/sessions/{id}/messages`.

Users can cache `GET /emoji`, a built-in Slack shortcode map. Unknown
codes stay literal. Names and emoji leave `input`, `original` and
delivery text unchanged.

| Action | Request |
|---|---|
| Start a workbench turn or inject into a local run | Use `intent: "local"`. To replace a pause, also send its exact `abandon_run_id` on the new turn. Incoming Slack requests leave the pause intact. |
| Steer an active thread reply | `POST /api/v1/runs/:id/inject` with `intent: "slack"` and `queue: "steer"`. Tasks and root posts reject injections. |

**Fork first for privacy.** Local turns enter subsequent model context.

### IM reply delivery

`GET /api/v1/im/sessions/{id}` includes two optional maps for the owner
of an attached conversation. Both use the original request's run ID.

- `replies[id].text` is the full checked answer committed for Slack or
  the server's confirmation if scheduling succeeded before the reply
  failed. `truncated: true` means the planned text posts omit part of it.
- `followups[id]` gives the current one-time request's `run_at`,
  `time_zone`, `fixed_message`, `post_to_channel` and execution `status`.
  Only an unrevised fixed reminder can include `message`.

Pass `run_ids` as a comma-separated list of up to 100 UUIDs to limit
runs, deliveries and both maps to those runs in this session. An empty
list requests just the thread metadata and `summary`. The summary reports
the latest run's status and route, plus `unknown` and `failed` delivery
flags across the session. Omit `run_ids` for complete history.

A reply can still be pending, unconfirmed, failed or cancelled. Match
`deliveries` by `run_id`, `pause` and `kind: "reply"`. Check every part for
`posted`. A shared file can have an empty `posted_ts`. The follow-up's own
`posted` status confirms the later [scheduled message](#scheduled-messages).
These fields leave transcript entries and model context unchanged.

Slack thread and root runs expose `reply_to_chat` with a single nonempty
`message` string. The destination comes from the run. This tool ends the
turn without an approval or a network send. Only a final turn with this
one tool can supply the answer, after tool and output guardrails. Local
workbench turns, background children and participation decisions cannot
use it. Ordinary model text stays in the workbench.

Without a valid reply, a direct request gets a fixed error notice unless
a memory review status already answers the entire request. Automatic replies
stay silent and scheduled messages fail without publishing a post.
The server handles [request status](#im-request-status) independently.

For a direct mention or DM, each memory mutation takes a `work` array.
Before review the model selects the separate questions, tasks and their
inputs as ordered excerpts of the current member message. An empty array
means memory alone. A turn containing only reviewed memory changes ends
after the tools resolve. For a mixed request the model continues with
the selected work, even when the connection permits a direct write.
The workbench keeps the original message and tool records. The model's
view omits memory preparation, mutation calls and their results, including
rejections and write conflicts. Other tools keep their results. The answer
still requires `reply_to_chat`.

Direct `memory_write` and `memory_append` calls also take `source`.
For `message`, the new text must quote the member's Slack text, allowing
surrounding whitespace. The check excludes retrieved history, sender
labels and attachment names. Use `summary` for synthesized notes. Invalid
quotes or work excerpts go back to the model for correction before review.
The private card identifies the requester from the verified Slack member
ID and labels the proposed text separately. Only the reviewed text enters
the file.

A run can finish before all fragments arrive. Inspect
`GET /accounts/{id}/deliveries` for up to 500 parts, `unknown` and `failed`
first. Thread history has no such cap. For a failed or unknown part, POST its
`action` and supply the delivery revision in `Expected-Revision` to `/accounts/{id}/deliveries/{message_id}`. A
concurrent decision invalidates the version.

| `action` | Effect |
|---|---|
| `posted` | Confirm an unknown part with `posted_ts`. Opening posts and reviewer DMs require a matching Slack receipt, installation and delivery reference. |
| `retry` | Resend through an enabled, verified account. Duplicates are possible. Archived deliveries and unknown file shares cannot be retried. |
| `abandon` | Cancel remaining parts |

An unconfirmed post moves from `sending` to `unknown` on the first
heartbeat after a minute. Missing delivery references require review.
Text DMs and scheduled posts carry no general privacy notice. A scheduled
DM opens with `kind: "reply"` and `root: true`. Only reply fragments from
that schedule run inherit the opening timestamp. A `disclosure` is an
in-thread image notice.

**Files.** Both features default off. Enable each on the account and
manifest draft. Owner-only `can_upload` and `can_read_files` reflect
observed `files:write` and `files:read` permissions. Missing means unknown.

- `file_replies` sends Markdown for answers that would otherwise be truncated.
  `file` carries `name`, byte `size`, Slack `id` when assigned, `reason` and
  `stage` (`planned`, `uploading`, `sharing`, `shared`). The first replacement
  text part has `file.stage: "fallback"`. A confirmed share can lack `posted_ts`.
  Manual confirmation requires the same bot, file and thread.
- `image_reading` accepts private Slack images. Submit `verify_image_model: true`,
  the displayed `image_provider` name and `image_model`. The server checks
  the primary model with a generated image. `vision_verified` is read-only.
  A new model or provider revision requires verification. Before reading
  eligible DM images, the server requires a confirmed image notice for the
  same connection, DM and provider revision.
- One `image_status` covers the whole request. Values are `pending`, `sent`,
  `disabled`, `unsupported`, `unavailable`, `oversized`, `multiple` (too many
  attachments), `missing_scope`, `model_changed` and `failed`. A successful
  model response records `sent`. Approval resumes recheck access and file
  order. History omits temporary file IDs, private URLs and image bytes.

### Automatic channel replies

Permitted DMs and direct human `app_mention` events bypass the automatic
decision. An overlapping `message` event cannot start a second run. Bots
need a [peer grant](#im-approvals-and-peer-requests). Only human text in
eligible internal channels can trigger automatic decisions.

- `passive` (default) requires a confirmed bot reply to an authorized
  human mention in the same thread. The reply must precede the follow-up
  in Slack message time, even if callbacks arrive out of order.
  Any allowed member can then follow up. While a mention reply is sending
  or its receipt is unknown, a later callback can wait in the bounded
  queue. Classification requires a confirmed, earlier Slack reply.
  Scheduled, peer and automatic answers alone never open the thread.
- `active` requires a nonempty public `description`. It also considers
  ordinary messages in new or existing discussions. A reply to a top-level
  message starts a thread below it.

An authorized mention takes priority over automatic replies still waiting
in that thread, including during history retrieval. A failed private
access notice does not hold the shared thread. A one-second delay lets
a newer message from the same speaker supersede an earlier candidate.
Use Slack message time to compare callbacks. An ordinary message cannot
override an already recognized stop.

The primary model receives the bot name, description, participation flag,
up to 3,000 characters of new text and up to eight earlier thread messages
(600 characters each). A 90-second deadline covers lookups and classification.
The first request allows 4,096 output tokens including reasoning. Only an
explicit output-token limit triggers one retry, with fresh permission and
history checks and an 8,192-token budget. ChatGPT login uses the provider's
own output limits. Neither attempt uses tools, file contents, agent
instructions, memory, session state or a fallback provider.

Only a single, complete `reply` decision starts a restricted IM turn. `skip`,
uncertain output, partial responses and failed decisions stay silent.
Rejected candidates discard their bodies. A recognized
`stop` or explicit member stop of a reply mutes automatic replies until
a later completed mention or receipt cleanup after seven days.

The service allows four concurrent decisions, 32 waiting automatic
messages per installation and six automatic promotions per channel per
minute, measured from promotion. Heartbeats and delivery updates do not
extend that window. Pending automatic messages expire after five minutes
even behind a blocked thread. These turns
retain the human initiator with `source: "slack"` and `proactive: true`.
They cannot relay. An interrupted
automatic run leaves the channel silent during recovery. A background
task returning to that run inherits the same rule. Only a successful
nonempty answer may be posted to the channel. Native status is allowed.
Automatic turns never post a fallback progress or stop message.
[Private approvals](#im-approvals-and-peer-requests) are optional.

The site-wide `im_pause_proactive` setting suspends automatic replies
in both modes and skips scheduled starts. Direct mentions and DMs remain
available. Resuming allows new automatic replies without replaying
withheld work or changing which threads members have muted.

### IM memory proposals

Unmentioned channel turns in `active` mode with `source: "slack"` and
`proactive: true` use this flow, including task results returning to
the same turn. Scheduled work and its task results retain their existing
approvals. The built-in `memory_write`, `memory_append`,
`memory_edit`, `memory_move` and `memory_delete` tools propose changes to
`session/`, `chat/` or `agent/` files. Both a staged change and a failed attempt
return `applied: false` with the same instruction to finish the work.
The workbench tool summary distinguishes the outcomes. The model is
instructed to put only the requested work in `reply_to_chat`. The server
does no sentence filtering. A decision updates the review
surfaces only. Other tools retain their approval rules.

A proposal becomes available only after the run completes and every
reply part has a confirmed Slack receipt. The owner's account overview
reports `memory_pending` separately from paused runs in `awaiting`.
Each owned account also reports its count and earliest `memory_expires_at`
when applicable. Counts include all eligible proposals, even beyond the
preview page. A proposal expires 24 hours after
creation, including time spent waiting for delivery. A site-wide pause
discards pending proposals. Changing or disabling a connection invalidates
its proposals, including when applying an updated definition.

Only the connection owner can use the proposal API.
A designated Slack reviewer with `unified_approvals`, permission to ask
and current channel membership can decide eligible proposals by DM.
Thread approvers and bulk approvals have no authority over this queue.

The DM shows the scope, path and complete proposed text for a new file
or append. The path key is limited to 200 characters and the new text to
1,800. Blank text, ambiguous controls, replacements, edits, moves and
deletions require the owner. The notice for these omits the preview and
buttons. A conflict leaves the file unchanged and the review pending.

| Request | Result |
|---|---|
| `GET /memory-proposals` | `200` with up to 10 pending proposals across owned connections, oldest first. Each includes `id`, `account_id`, `channel_id`, `channel_name`, `session_id`, `run_id`, `tool_name`, `preview`, `created_at` and `expires_at`. Responses use `Cache-Control: no-store`. |
| `POST /memory-proposals/{id}/decision` | Send `{"approve":true,"memory_scope":"agent"}` to share a reviewed addition or select `"chat"` for the source channel. For fixed local targets use `{"approve":true}`. Reject with `{"approve":false}`. Both return `204` and notify the owner via `im.changed`. |

Approval rechecks the connection, permissions, session generation and
reviewed file versions. The write and decision commit together. Neither
decision resumes the model or sends another reply. The server updates
the owner's list and edits any confirmed review card in place.

- `400` indicates an invalid request or a violation of memory rules.
- `404` covers missing, expired, decided or inaccessible proposals.
- `409` indicates a conflict such as a changed file or missing audience.
  A conflict on one file leaves the other reviewed destination available.
  Changing the destination requires a separate decision.

### IM request status

Direct mentions and DMs get status in the original Slack thread. An
existing approval card carries the status. When the review is private,
an `approval_status` delivery carries a fixed message without decision
authority, tool details, memory content or workbench links. Subsequent
private pauses of the run reuse that post. Only verified Slack receipts
authorize edits. Unresolved status posts do not hold up the answer.

The thread names a reviewer only after confirmed DM delivery. A failed
or uncertain send has a different message, including after a restart
during delivery. A decision, expiry or stop
supersedes outstanding delivery updates. The decision applies to the
reviewed step. For a memory change, the requester sees success only
after commit. A conflict or unexecuted write leaves the change unsaved.
A memory-only request needs no further reply. A separate work answer
uses the normal [reply delivery](#im-reply-delivery).

A guardrail trip produces a `guardrail` delivery with fixed text for a
blocked input, withheld reply or stopped operation. It omits policy names,
matched content and internal errors. The optional connection setting
`guardrail_contact` accepts a Slack member ID. Its display name can appear
in the notice without a mention. An empty or unavailable contact falls
back to an administrator. The contact receives no access or notification.

These notices exclude automatic replies, scheduled work, peer requests,
local runs and independent memory proposals.

### IM approvals and peer requests

Use the [reviewed run, pause and call IDs](#approvals--apiv1approvals)
for each paused IM call. IM enforces at least `on_change`, including local
turns. Grants apply once. Slack buttons use separate references. Review
child tasks and local turns in the workbench.

**Tiered approvals.** `tiered_approvals` defaults to false per connection.
With both tiered approvals and `followup_tools` enabled, a direct
request can schedule one check in its original
thread or cancel that member's own check there without an extra decision.
The limit is five pending and ten created per member per connection in
a rolling hour. A workbench edit releases the pending slot while the
original creation still counts toward the hourly limit. Existing access rules, explicit tool approvals, `always`,
guardrails and the due run's own tool checks still apply.

A new channel post normally needs a click by the initiating member in the source
thread. `requester_confirmation: true` on `run.tool_call` and the pending
call reserves confirmation for this requester. The owner can reject.
Check identity, current membership, connection version, pause and exact
posted card on each decision. A requester decision results in `confirmed`
or `declined`. A task requiring requester confirmation must fit in full
within 1,800 characters. Ask for a shorter task if necessary. Explicitly
stricter agent approvals still require the owner.

Tiered mode ignores `approvers`. The designated reviewer with
`unified_approvals` can accept only eligible channel additions at their
original channel scope. This also applies to independent proposals.
Publishing to IM agent memory and all other gated tools require workbench
review. Read-only memory tools follow the agent's explicit requirements.

**Standard approvals.** Channel approval cards exclude built-in memory calls, including reads.
In a mixed pause, only the other calls count toward the channel's card
total. With private reviews disabled, the owner reviews memory calls in
the workbench. The original participant's DM keeps its own approval flow.

`dm_approver` names one reviewer independently of `members` and `approvers`.
Empty disables notifications. Another member's DM can trigger an
`approval_dm` for the same pause. `target_name` identifies the reviewer,
`thread_ts` stays empty and `posted_ts` identifies the notice. The original
approval card tells the requester that the reviewer can see their Slack
identity and the operation type.

`unified_approvals` defaults to false and requires a `dm_approver`. When
enabled, approvals for channel requests, the reviewer's own requests,
scheduled openings and follow-ups go to the reviewer privately. Direct
mentions receive only [status](#im-request-status) in the source channel.
Channel reviews require current membership.
Scheduled cards omit the brief and recipient. A private reviewer can decide
`memory_view`, `memory_search`, `read_file` and `list_files` from a fixed
description. Direct `schedule_followup` and `cancel_followup` reviews
show the local time and delivery mode. A channel review also shows the
task summary and any quoted request to publish. Another member's DM
keeps the task private.

For a paused Slack channel request (`source: "slack"`), the reviewer
can also decide whether to create a file (`memory_write`) or append text
(`memory_append`). The same permissions and [preview limits](#im-memory-proposals)
apply as for independent memory proposals. The preview shows the audience,
path and complete addition. When both targets are available, the private
card offers **Save to Agent** and **Channel only** alongside **Reject**.
[Destination rules](#memories--apiv1memories) also apply to independent
reviews. Delivery history and notification text omit
the path and content. Other tool notices direct the reviewer to the owner.
The server never forwards raw arguments, files or prior memory.

Either decision resumes the paused run in the original thread. Approval
authorizes one attempt against the reviewed file version or expected
absence. An **Approved once** receipt confirms the decision. The write
can still fail if the file changed. After a successful addition with a
choice of audience, the same run ignores repeat writes or appends of
the same text to the same relative path in either mount. Matching ignores
surrounding whitespace. A new request can propose the addition again.

Both surfaces consume the same approval once. The server binds a click to
the installation version, workspace, app, reviewer, DM, posted timestamp,
session generation and exact interruption or proposal. A decision edits
the existing card and clears the controls. Delivery records distinguish
`status` from `approval_status`. An independent memory DM has `pause: 0`.
A missing review DM receipt cannot delay thread messages, task results
or one-time follow-ups. An actual tool pause still holds the thread.

Deleting the session expires outstanding memory proposals. A verified
card awaiting an edit keeps only routing identifiers and its final
state until Slack confirms the edit or the connection is deleted. The
edit queue stores no transcript, preview or button credential.

A `peer` run keeps the human initiator, if any, and adds `sender_id`,
`parent_id` and `generation`. Each receiver lists accepted senders in `peers`.
Both connections must have the same owner and Slack workspace. Alias
resolution, stops and `im_relay_limit` apply only to that owner's bots.
The limit counts accepted requests in that thread since the last human
mention.

### Scheduled messages

The connection owner uses `/api/v1/triggers/im`. List or create with
`GET` or `POST`. Read or replace `/{id}` with `GET` or `PUT`. Send `Expected-Revision`
on replacement and deletion. Account and schedule type
are fixed.

**Recurring schedules.** Supply a cron `schedule` and `channel_id`. For a DM,
use `dm: true` and `user_id` in place of `channel_id`.
Optional `deadline` uses RFC 3339. `POST /{id}/fire` takes a
fresh UUID `request_id` and the schedule's `Expected-Revision`. On deliberate
retry send both original values, even after an edit. Matching retries
return the existing execution. Reusing the ID with another revision or
sending a new ID with a stale revision returns `409 revision_conflict`.
A disabled schedule at the current revision returns `409 conflict`.
Manual runs leave the cron baseline unchanged.

A `schedule` run targets `root`. The first confirmed post exposes the
thread session. A reviewer DM never publishes the session.
Scheduled relays require `allow_relay`, the sender in the receiver's
`peers` and `allow_scheduled_peers` on the receiver.

**One-time thread checks.** Supply `account_id`, `session_id`, `session_gen`,
`name`, `brief`, `enabled: true`, `run_at`, `time_zone` and a fresh UUID
`request_id`. Reuse the ID after an uncertain create with the same
name, brief, time, zone, destination and mode. Conflicting requests return
`409` on the original revision. After an edit or cancellation the same key
and immutable destination and mode return the current revision.
`silent` is optional.
Omit cron, deadline, relay and destination fields.

- Choose a future whole second within 30 days in RFC 3339 and an IANA
  time zone. Nonzero offsets must match that zone. The clock queues work
  at the deadline and reconciles on startup and every minute.
- With `fixed_message: true`, `brief` is the reviewed message (up to 1,800
  characters). Omit `silent` or set it to false. Delivery uses the same
  guardrails and receipts without generating a reply. The default is a
  dynamic task starting when due. Preserve the type on edits. Recurring
  rules cannot set `fixed_message: true`.
- Only unclaimed checks allow edits. Rescheduling withdraws the queued
  execution and assigns a new ID at the next due time. Deletion cancels
  a pending check and preserves history. Manual fire returns `409`.
- A claim uses `fire_key: "once"`, `source: "followup"` and
  `destination: "thread"` in the original conversation. A connection edit
  can invalidate the check. Missing the 15-minute start window produces
  `skipped` even offline.

**Requests from Slack.** `followup_tools` defaults to false per connection.
Only enabled connections include the scheduling guidance and two tools
on a direct mention or DM. Both tools are subject
to [IM approvals](#im-approvals-and-peer-requests). The server fixes the connection and its version,
source thread, session generation and requester. A follow-up cannot schedule
another check, change its destination or relay to a peer. Recurring schedules
remain a workbench action.

- Call `schedule_followup` alone. A mixed batch cannot create a check.
  It takes `brief`, `fixed_message`, `silent`, `time_zone`
  and either `delay_seconds` (1–2592000 with an empty `run_at`) or `run_at`
  (with `delay_seconds: 0`). A delay uses the original Slack timestamp,
  rounded up to a whole second within the 30-day limit.
  A stored creation call includes `followup_at`. The pause expires at the
  earlier of the approval timeout and the earliest due time, even with
  the timeout disabled. Recheck on claim and retire verified buttons
  without resuming after expiry. One request run can create at
  most one check. The site pause and owner quota apply. The task must be
  an excerpt of the current member message. Capture the requester's Slack
  time zone at admission for review and confirmation, falling back to UTC.
  If a check is pending when the confirmation turn fails, send its type,
  time and destination without the task body. Keep any safety notice.
- `destination` defaults to `thread` with an empty `channel_request`.
  For an explicit request to publish in the same channel, use `channel`
  and quote the request in `channel_request`. Keep the publication request
  out of `brief`. For a supplied announcement, use the announcement body.
  Both excerpts are checked against the current message before approval.
  DMs are thread-only.
- `post_to_channel: true` on a one-time schedule marks this choice. Preserve
  it on PUT. The API rejects setting it on POST or changing it on PUT.
  The clock uses the same `once` claim. A new post uses `source: "schedule"`
  and `destination: "root"` in a fresh session without the request history.
  The confirmation and cancellation control stay in the source thread.
- Call `cancel_followup` alone with an `id` from the requesting member's
  pending checks in this thread. An outstanding cancellation approval
  expires when the check is no longer cancellable. A confirmed text reply can also carry a
  **Cancel follow-up** button. A click by that member on that exact reply
  withdraws the check directly. Recheck current channel membership and
  wait for Slack's receipt or a verified history match. An operator-entered
  timestamp cannot authorize a click or an edit. Both paths allow queued
  checks until claimed. A workbench revision passes control to the owner.
- A member's check revalidates the original requester's access at launch,
  approval resume and delivery. The checked reply stays in the thread when
  Slack removes its button. A failed edit cannot restore cancellation rights.

**History.** Lists include `last_run_status`, `last_run_at` and optional
`last_run_reason`. `GET /{id}/runs?limit=50` returns newest first (1–100).
Use the last execution ID as `before`. Refresh on `im.changed` or reconnect.

| Phase | Status |
|---|---|
| Admission | `queued`, `cancelled` or `skipped` |
| Execution | `running`, `paused` or `silent` |
| Delivery | `delivering`, then `posted` after all receipts |
| Needs inspection | `unknown`, `failed` or `abandoned`. Use the account deliveries API for uncertain parts. |

`im_pause_proactive` skips new proactive work, retires pending approvals
and withholds outstanding posts across resume. Human requests remain available.

### IM tasks and local session tools

`task_agents` and `task_workflows` list allowed IDs. Every step agent needs
a grant. `task_commands` requires workspace and agent support. All default
to empty or off. Refresh [child approvals](#approvals--apiv1approvals) from
the parent session on reconnect. A `task` run returns locally. A `wake` run
inherits the parent's audience.

`session.session_tools` enables `session_list`, `session_start`, `session_send`
and `session_stop`. Send and stop apply only to direct local children.
Derived IM sessions use source `session` and destination `local`.

History tools default to the current session. With session tools enabled,
`scope: "session:<id>"` selects a readable session. Use `"task:<id>"` or
a bare task ID for this conversation's tasks. IM restricts task reads
further to the originating run and session generation.
