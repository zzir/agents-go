# The workbench's wire surface

What `agents-server` exposes over HTTP and WebSocket, and what each call
*means* — the semantics a schema cannot state.

**Endpoint and payload schemas are not repeated here.** They are generated from
the handlers into the OpenAPI document, which CI diffs on every change; a
running server serves it at `GET /api/v1/openapi.yaml` (unauthenticated — see
[OpenAPI](#openapi)). This page carries what that document cannot: which calls
are refused and why, what a write does to rows it does not name, and how two
endpoints compose. The panel and handler rules behind those answers are the
[workbench invariants](../explanation/workbench-invariants.md); the reasoning
is [decisions §5](../explanation/decisions.md).

What is still moving — the two WebSocket changes agreed but not shipped, and
the known gaps in what ships — is the last section, [Open changes](#open-changes).

---

## REST API

Base path `/api/v1` — the only mount; there is no unversioned alias. All
request and response bodies are JSON. Request bodies are capped at 1 MiB
(matching the WebSocket frame limit): a declared length past it answers
`413`, an undeclared body is cut there and fails its decode. Two routes carry
more: `POST /playground/generate` replays a stored span payload, so its cap
is 64 MiB, and `POST /attachments` takes an image, so its cap is the 10 MiB
image limit plus multipart slack. API responses of 1 KiB and more go out
gzip-compressed to a client that sends `Accept-Encoding: gzip`; a run's event
stream (`GET /runs/:id/events`), the replay stream, the UI's assets
(pre-compressed at build) and WebSocket frames are never compressed by the
server.

### Errors

Every non-2xx response is `{"error": {"code": …, "message": …}}` — `code` a
stable machine-readable identifier, `message` human-readable detail.

| Code           | HTTP | Meaning                                                                       |
|----------------|------|-------------------------------------------------------------------------------|
| `validation`   | 400  | Malformed request body or invalid parameter                                   |
| `unauthorized` | 401  | Missing or invalid Bearer token                                               |
| `forbidden`    | 403  | Refused for who the caller is: admin role required, the row belongs to another user, or a member writing admin-only configuration |
| `not_found`    | 404  | No such resource                                                              |
| `conflict`     | 409  | Resource is in the wrong state for the request                                |
| `upstream`     | 502  | A failing upstream dependency (model provider, MCP server, sandbox host, git) |
| `internal`     | 500  | Unexpected server error (detail is logged, not returned)                      |
| `unavailable`  | 503  | Transient refusal: the server drains for shutdown, or the credential could not be checked against the store — retry later |
| `rate_limited` | 429  | This client IP exceeded an endpoint's rate budget — slow down and retry       |

### Response conventions

- **Create** returns `201 Created` with the created resource.
- **Update** (`PUT`/`PATCH`) returns `200 OK` with the full updated resource —
  except `PATCH /auth/users/:id` and every `PUT /<entity>/:id/owner` transfer
  (sessions included), which answer `204` with no body.
- **`PUT` is a full replace**: a field omitted from the body is written as its
  zero value, not kept, so a client must send every field the resource should
  retain. The one exception is a secret field, where the mask sentinel keeps
  the stored value (see [Secret handling](#secret-handling)). `PATCH`
  (sessions, users) applies only the fields present.
- **List** returns `[]` for an empty collection, never `null`.
- **Delete** returns `204 No Content`.
- A write (update or delete) against a missing resource returns `404`.
- **Ids are the server's.** A create ignores an `id` or `created_at` in its
  body. An `:id` that is not a UUID is `404` like any other missing resource,
  and a body field that is not one is refused as a reference to a missing row.
- **An optional body may be absent, not broken**: one that is present and does
  not parse is `400`, never read as the defaults.
- Secret fields are write-only — see [Secret handling](#secret-handling).

### Authorization

Every request acts as one account: in token mode the single local account, an
admin that owns everything; in OAuth mode the signed-in person, `admin` or
`member` ([authentication](../howto/workbench-auth.md)). Three ownership
schemes decide what that account may do
([invariant 42](../explanation/workbench-invariants.md); the reasoning is
[decisions §5.29](../explanation/decisions.md#529-configuration-is-scoped-per-row-private-to-its-owner-or-global)).

**Scoped configuration** — agents, providers, MCP servers, skills, workflows —
carries `scope: private | global` (who sees it) and `owner_id` (who wrote it:
permanent across scope flips, moved only by a transfer). A foreign private row
answers `404` and is absent from listings, so scope is not an existence oracle;
a global row the caller may see but not touch answers `403`.

| Operation | Author | Other member | Admin |
|---|---|---|---|
| Read, list | own rows and every global row | global rows only; a foreign private id is `404` | every row |
| Create | `201`, lands private | — | `201`; `scope: global` in a create body is admin-only (member: `403`) |
| Edit (`PUT`) | `200`, private or published | `403` global / `404` private | `200` on any global row; a member's private row is `403` |
| Delete | `204` | `403` global / `404` private | `204` on any row |
| Publish — `POST /<entity>/:id/scope {"scope":"global"}` | `403` | `403` / `404` | `204`; `409` when already global or the name is taken among global rows |
| Unpublish — `{"scope":"private"}` | `204`; the row returns to the author | `403` / `404` | `204`; `409` when already private, the name is taken in the author's namespace, or a provider is still referenced by global or foreign agents |
| Transfer — `PUT /<entity>/:id/owner {"user_id"}` | `403` | `403` | `204`; `400` for an unknown account or a reference the new owner cannot see; `409` when the name is taken in the target namespace or a provider's move would strand agents |
| Run / tool surface — a session bound to an agent (`POST /sessions`), `GET /agents/:id/tools`, `POST /playground/generate` | own rows and every global row | global rows only; a foreign private agent is absent (`404` on the tool listing, `400` binding or replaying it) | global rows and their own; a member's private agent is `403` — managed, never run |

- **References follow visibility** (`RefVisible`): a private row may reference
  global rows and its owner's private rows, a global row only global rows — a
  save, publish or transfer that breaks it is `400`. It is checked at write
  time where a dangling reference breaks the holder (an agent's provider and
  handoffs, a workflow's step agents); the advisory sets — MCP servers,
  skills — are filtered at agent build instead, so one shared config yields
  each member their visible subset.
- **Names are unique per visibility context**, by partial unique indexes:
  among global rows, per owner among private ones (skills add the import
  source, [§5.31](../explanation/decisions.md)). Every name a run resolves is
  own-over-global, and owning the global row is not shadowing
  (`store.Shadows`): its author still gets a private row of that name.
- **Listings order by AUTHORSHIP**, not scope: for agents, providers, MCP
  servers and workflows a member sees others' shared rows first, then their
  own, each newest first (`created_at DESC`, id the tiebreaker); an admin sees
  the table ungrouped, newest first. Skills group by repository, published
  groups first. `GET /auth/user-labels` (id, name, email), the admin panel's
  owner directory, is admin-only like the user list.
- **The write re-checks what authorized it.** Every scoped mutation carries
  the `(scope, owner)` pair into its write and answers `409` when a transfer
  or flip landed in between. A direct DB write that leaves scope empty lands
  private (`stampScope`); the API always states both.
- **The model's tools follow the same contract.** `save_workflow` rides every
  owner's run: a new name saves a private workflow, an existing GLOBAL name is
  an admin's to change and a member's save answers with guidance text, not an
  error. ChatGPT login and logout follow the provider's editability; skills
  flip per repository group — [Skills](#skills--apiv1skills).

**Session content** — `/sessions/:id` and everything filed on a session
(`/runs/:id`, `/tasks/:id`, `/approvals/:tool_call_id`, `/triggers/:id`) —
answers to `sessions.owner_id`, the one ownership column, and is the owner's
alone: a foreign id is `404`, listings are the caller's, a
workflow or trigger starts only into a session the caller owns, and run events
reach the owner's connections only. An admin manages, never reads:
`GET /sessions?all=true` lists every owner's non-IM sessions, `DELETE /sessions/:id`
and `PUT /sessions/:id/owner` work on any (the transfer is `409` while any
run in the session's tree — a background task's included — is live); opening,
reading or running one does not.

**Host configuration** — sandboxes (test and container routes included),
settings, guardrails, global memory — is read by everyone and written by
admins: a member's `POST`/`PUT`/`DELETE` is `403`. An agent's memory follows
the agent's edit rule; a user's memory and a session's are their owner's
alone, not the admin's ([Memories](#memories--apiv1memories)). Using configuration is not writing
it: a member runs any agent, workflow or sandbox they can see, in their own
session, approving their own tool calls.

**Workspaces** have no scope column at all: they are per user, and the web
terminal follows the workspace — [Workspaces](#workspaces--apiv1workspaces),
[Terminal endpoint](#terminal-endpoint--get-wsterminal).

### Sessions — `/api/v1/sessions`

`POST /sessions` accepts an optional `agent_config_id`; it must reference an
agent VISIBLE to the caller — a foreign private id reads as absent and answers
`400`. Rename and pin are one `PATCH /sessions/:id` with a partial body.
`workspace_id` is written by the session's first workspace-carrying run and is
immutable afterwards, over the API included
([invariant 27](../explanation/workbench-invariants.md)): switching workspaces
means starting (or forking into) another session.

`GET /sessions` lists newest first by `updated_at` (id the tiebreaker) and
pages by keyset: `limit` counts unpinned sessions, `before` (a session id from
the previous page) continues after it, and the pinned sessions come whole with
the first page. Without `limit` the whole list is returned. `q` matches the
name or readable text of the first user message case-insensitively. It treats
`%` and `_` literally and ignores JSON field names, attachment URLs and
later messages. For IM sessions it also matches the assistant, channel, DM
partner and original schedule name.

`origin=chat` includes ordinary sessions and private forks.
`origin=im` includes detached IM transcripts. Both filters apply to pinned
sessions, search and pagination. Omitting `origin` or passing `origin=all`
keeps both sources within the caller's existing access. A `before` outside
the selected source or the caller's access returns `404`, the client's cue
to start over.

For an owned Slack connection, the list and detail return the topic as
`name` and the optional `im_source` object with `agent`, `place`, `dm` and
`scheduled` (true for a thread started by a scheduled post). This metadata
describes the conversation. Only the server's binding authorizes actions.
Older generated names are projected from the original request when the saved
name still matches the old template or the earlier topic. Search includes
the displayed title before pagination. Mention labels come only from the
owner's installations in the same Slack workspace. An explicit rename takes
precedence even if it matches a generated name. A verified change to a
channel or DM label updates the source and preserves the old label for
recognizing historical titles. Reading a page never rewrites a name or
changes the order of recent sessions.

`GET /sessions` and `GET /sessions/:id` carry each session's **derived
status**, computed server-side from the durable rows and the live runs
([invariant 3](../explanation/workbench-invariants.md)) — the first that
holds, in this order:

| `status` | Holds when |
|---|---|
| `requires_action` | a decision is waited on: the session's own run is paused for approval (a pause whose run was branched away does not count), or one of its background tasks is `input_required` |
| `running` | the session's own run is executing, or one of its background tasks is `working` |
| `failed` | the newest entry a run wrote is an error notice — a failed run, or an approval that expired; the next run's first write clears it |
| `idle` | none of the above |

`live_run_id` names the session's own executing run — a run paused for
approval is not live, and a background task's run is the task's.
`pending_count` and `oldest_pending_at` size what is waited on;
`GET /sessions/:id` adds `pending`, the calls themselves. A change is
announced as `session.status`.

`fork` copies the source session's entries (and their traces) into a new
session, bounded by the optional `message_id` (`exclusive: true` stops before
it; an id that is not an entry of the source is `404`). Entry ids and parent links are rewritten into the fork's namespace, and
the fork inherits `agent_config_id` and `workspace_id` with no fresh bind — so
it shares the workspace's working tree with its source and with every other
session on that workspace; a regenerate or a branch switch in one session runs
on that same tree.

`branch` moves the session's active branch to an entry, so the next run
continues from there. It APPENDS a leaf entry rather than deleting anything —
the abandoned attempt stays recorded (`on_path: false`), which is what makes
"regenerate" a "2 / 3 ‹ ›" switcher rather than a list of `(regen N)` copies.
Regenerating is `branch` back to the user's message followed by a run with an
EMPTY input: nothing to add, history to answer.

`/sessions/:id/messages` returns **session entries** — the SDK's
`session.Entry` as the runner wrote it, plus its row id — the whole session,
oldest first; update entries are folded into their targets server-side, so a
client never applies them itself.

`/sessions/:id/context` reports what the session's ACTIVE branch occupies of
its model's context window, recomputed per call — there is no live event; the
panel refetches when a run ends. Compacted and off-path entries keep their
usage but leave the window figures, since the model no longer sees them; which
ruler each figure is on is
[invariant 28](../explanation/workbench-invariants.md). `prompt` is the
`context_profiles` snapshot the runner writes per run, MCP tool buckets
included — the call asks no server
([invariant 93](../explanation/workbench-invariants.md)); a server the build
could not size is reported with `unavailable: true` on its own bucket, its
count unknown rather than zero.

`POST /sessions/:id/compact` is one compaction pass through the run path's
own construction, skipping only the threshold — the kept window, the
pairing-safe split and the summary-of-summary guards still apply, which is
what `200` with `compacted: false` means. With the agent's `compaction_mode`
at `reset` or `hybrid` the same call, the threshold, and the model's own
`new_context` run one reset pass instead
([invariant 65](../explanation/workbench-invariants.md)): the checkpoint
carries the session memory and answers `reset: true` on the entry.

`/sessions/:id/memory` lists the session's own memory, the keys and sizes the
model (or its owner) wrote, and `/sessions/:id/memory/*key` reads one in
full. `approved-plan.md` is the workbench's: the plan the session's last
approved `submit_plan` carried
([invariant 87](../explanation/workbench-invariants.md)). A row is deleted or edited through `/memories/:id`
([Memories](#memories--apiv1memories)).

**Pagination** — `traces` accepts `?limit=` and `?before_id=`. Without
`limit` the full list comes back oldest-first; with it, the newest `limit`
events — page backwards by passing the smallest id you received as
`before_id` (an exclusive upper bound; row ids are UUIDv7 and order by
insertion). `messages` does not page.

### Runs — `/api/v1/runs`

REST and the WebSocket share one run hub, so a run started over either is
observable over both, and **runs execute server-side, independent of the
connection that started them** — a dropped client or a page reload does NOT
cancel the run; reconnect and resubscribe (`GET /runs/:id/events` or the
WebSocket `run.subscribe`) to pick the stream back up without loss.

`POST /sessions/:id/runs` answers `201` as the run starts; `Prefer: wait=N`
([RFC 7240](https://www.rfc-editor.org/rfc/rfc7240)) trades that for the
outcome, and there is no unbounded form — N is capped at ten minutes, a
longer wait being the events stream's job. An `interrupted` outcome is a
pause, not an end: the decision resumes the SAME run id, continuing its event
sequence. `plan` enters or leaves the planning phase with this run; absent
leaves the phase as it stands
([invariant 33](../explanation/workbench-invariants.md)).

The first run that carries a `workspace_id` binds it to the session for good
([invariant 27](../explanation/workbench-invariants.md)): validated first —
a workspace that is missing or not the caller's is `400` and binds nothing —
and announced once with `session.workspace_bound`; from then on the bound value
wins over whatever the client sends, and a session with no workspace gets no
sandbox tools at all.

`GET /runs/:id` carries `task` only for a background task's run, with the
parent linkage its `run.started` event carries. Finished runs stay queryable
and replayable for **15 minutes** after they end, then `404` — the
session's transcript is always in `/sessions/:id/messages`.

`GET /runs/:id/events` is plain HTTP Server-Sent Events (unrelated to MCP's
deprecated SSE transport), the `id:` of each event its hub sequence number.
Besides a final event, the hub tearing the run's subscription down (retention
passing, a shutdown) closes it, so it never outlives the run. Event payloads
mirror the WebSocket [server→client events](#server--client).

`POST /runs/:id/inject` queues input on a run that is executing, on one of
three queues: `steer` changes course inside the current exchange, `next_turn`
is consumed at the next turn boundary, `follow_up` starts a new exchange once
this one finishes. `202` means queued, not read: a
run that ends before its queue is taken drops the input. `409` says why
nothing was queued: the run is paused for approval (a pause takes no input —
a new message abandons it, as [Approvals](#approvals--apiv1approvals)
describes), is still starting (retry), or has ended. The run to address is
the session's `live_run_id`.

`POST /runs/:id/cancel` stops a run: `?mode=graceful` lets the current turn
finish and stops before the next, the default aborts mid-turn — `204` either
way, `404` for a run the hub no longer holds, and a run paused for approval is
abandoned by either mode ([Approvals](#approvals--apiv1approvals)). The
WebSocket's `run.cancel` is the same call.

Start a run and stream it with plain curl (token from server startup):

```bash
TOKEN=...; H="Authorization: Bearer $TOKEN"; BASE=http://127.0.0.1:9527/api/v1
SID=$(curl -s -H "$H" -X POST $BASE/sessions -d '{"name":"cli"}' | jq -r .id)
BODY='{"input":"hello","agent_config_id":"<agent-id>"}'   # + "attachment_ids":[…] for images
RUN=$(curl -s -H "$H" -X POST $BASE/sessions/$SID/runs -d "$BODY" | jq -r .run_id)
curl -N -H "$H" $BASE/runs/$RUN/events          # stream until run.output
curl -s -H "$H" -X POST $BASE/runs/$RUN/inject -d '{"queue":"steer","input":"use staging"}'   # while it runs

# or fire-and-wait in one call, for up to a minute:
curl -s -H "$H" -H "Prefer: wait=60" -X POST $BASE/sessions/$SID/runs -d "$BODY" | jq .final_output
```

### Approvals — `/api/v1/approvals`

A pending decision is **persisted, so it survives a server restart**, and a
decision resumes the run over whichever transport is listening — REST and the
WebSocket share the hub. A decision on a session that already has an active
run is `409`. Unanswered approvals expire after `approval_ttl_minutes`: the
record is dropped and an error annotation written to the session, so the
timeout is visible.

After a handoff, the workbench rebuilds the entry agent and its reachable
targets with the session owner's access. The paused agent resumes by
configuration ID, even if it was renamed or shares a name with the entry
agent. A replacement with the same name has a different ID and cannot
inherit the decision.

Older pauses require a unique match for each saved name. A recorded
handoff between namesakes is ambiguous even if only one remains. If the
rebuilt agents cannot resolve a saved reference, REST returns `409` and
WebSocket reports `approval_failed`. The approval stays pending. Restore
the original configuration before retrying, or stop and restart the run.

`GET /approvals` is the caller's inbox: every tool call and workflow step
waiting on them, across their sessions and those sessions' background tasks,
oldest first. Each names the session to open (`session_id` — the parent's
for a task's call) and when it expires. It is read-only and the caller's
alone, with no `all=true`. A decision is made on the call itself. Pending
calls before a scheduled Slack post include `im_schedule_account_id` for
the owning connection. Its unpublished session stays out of session lists.

**Single decisions.** For `POST /approvals/:tool_call_id/approve` and
`POST /approvals/:tool_call_id/reject`, pass `run_id` and `approval_id` as query
parameters. For WebSocket `tool.approve` and `tool.reject`, include all three
IDs in the payload. Use the exact IDs shown with the reviewed call, including
when extending command trust. Copy the run ID from the pause and the approval
ID from the call in `GET /sessions/:id/approvals` or use `run.tool_call`.

Tasks and workflow steps use their child run. A `task.updated` event names it
with `pending_run_id`, `pending_approval_id` and `pending_call_id`. Missing,
ambiguous or stale identities return `404` on REST and `approval_failed` on
WebSocket. Refresh and review the new call before deciding. Only an
unambiguous ordinary call saved without an approval ID before upgrade can
still be decided by call ID alone. IM always requires all three IDs.

`POST /sessions/:id/approvals/approve-all` requires a JSON body identifying
the pause the user reviewed. Copy `run_id` and `approval_id` from the same
pause in `GET /sessions/:id/approvals`. Send the complete set of eligible
`tool_call_ids` in any order, each exactly once.

```json
{
  "run_id": "150159a3-586c-45e2-892d-d216dd6b5faa",
  "approval_id": "d442febd-a85d-4483-9071-2ae57bea6175",
  "tool_call_ids": ["call_a", "call_b"]
}
```

Only the session's own run qualifies. Leave out `submit_plan`, `save_workflow`
and memory proposals (write, append, edit, move or delete). Decide those
individually, as with IM calls, background tasks and older pauses without
an approval ID. Success returns `202` with `{run_id, approved}` and resumes
the run once, granting each listed call a single approval.

A missing body (including requests from old clients), invalid list or
pause without eligible calls returns `400`. No remaining pause returns
`404`. A different run, pause or eligible set, a live run or an unsupported
batch returns `409`. Refresh and review again before deciding. A run can
pause again with the same call IDs, so never retry against a new approval
ID automatically.

**A newer message wins over a pause.** A run paused for approval is
abandoned when the session takes a new message (`POST /sessions/:id/runs`,
`run.create`) or when the paused run is cancelled (`POST /runs/:id/cancel`,
`run.cancel`): its `pending_approvals` row is deleted, the calls it was
waiting on are recorded as not run with the reason, and `run.cancelled`
carries that reason — `superseded` or `stopped`; a decision arriving after
that is `404`. Only a person's message abandons: a wake-up, a task's start or
a trigger's turn leaves the pause standing (a trigger's turn is refused), and
a background task's paused run is its task's to stop.

**exec_command session approval.** An agent whose `approve_tools` includes
`exec_command`, or whose `approval.approval_mode` is `on_change` or
`always`, gates each shell command through a per-session trust store
that the approve body's `scope` (REST and `tool.approve` alike) widens:
`once`, `same` or `all`. Trust is in-memory and per session — it survives
interrupt/resume and resets on restart — and matching is exact, so approving
`go test` never green-lights `go test && rm -rf`. Work a trigger started does
not read it ([invariant 84](../explanation/workbench-invariants.md)).

### Tasks — `/api/v1/tasks`

A task is one piece of background work started from a session through the ONE
tool that starts any: `spawn_task` — a sub-agent on a prompt (the asking agent
itself, or one of its handoff targets by `agent_name`), or, told a
`workflow` name, a workflow execution (`kind: "workflow"`, see
[Workflows](#workflows--apiv1workflows)) — and `exec_command` with
`background: true`, which makes the command a task (`kind: "command"`,
[invariant 96](../explanation/workbench-invariants.md)): no agent, one
attempt, its result the verdict line (exit code, duration, output sizes, the
files in the sandbox holding the full output) above the head and tail of what
it printed; a non-zero exit is a `failed` task. Each runs on its own hidden
session and reports back by injecting a notification into the parent session
(the SDK's [background tasks](../howto/tasks.md)). Status uses the MCP Tasks
five-state vocabulary, read live from the hub for a running task and from the
store after it ends.

A `retry` counts against the session's live-task cap
(`max_tasks_per_session`) like a spawn and queues behind it the same way; a
task that used every attempt (3 by default, 1 for a command) is `409`.
`GET /sessions/:id/tasks` is one session's, newest first; `GET /tasks` pages
every live session's, each row with its session's name — `?live=true` is the
`working` / `input_required` rows, `?kind=workflow` the executions,
`?kind=command` the commands.

### Agents — `/api/v1/agents`

An agent config's knobs are **grouped nested objects** (`behavior`,
`resilience`, `guardrails`, `session`, `approval`, `compaction` — each group
one JSON column, so a new knob needs no schema change) and its list fields
are JSON arrays (decisions §5.67); what each field holds is the OpenAPI
document. Beyond the shape, a write checks: `approval.approval_mode`
(invariant 90) — a create without one is written as `never`, a row from
before the field reads as empty and behaves as `never`, another value is
`400`, and `"*"` in `approve_tools` beside `on_change` or `always` is `400`;
`avatar` must be a path into the UI's built-in catalog (anything else, an
external URL included, is `400`); a `resilience.fallback_models` entry's
provider must exist and be one the agent may reference (re-checked as the
row is written, and a fallback entry holds the provider like a primary would:
its delete, unpublish and transfer are refused while the agent stands), an
`api_key` or an unknown key in an entry is `400` (decisions §5.69), and an
entry stored before `provider_id` reads back with the endpoint it named
(`provider_type`, `base_url`, read-only, never its key) and resolves to a
provider at that endpoint when the run builds; an `error_handlers` entry's
`final_output` is a string for a plain-text agent or matches `output_schema`
for a structured one. With compaction enabled, a context-overflow error from
the provider also triggers a FORCED pass and the turn retries from the shrunk
history (spec §2.5g) — the threshold predicts, this reacts.

Plan mode is NOT an agent setting: it rides on the run request (`plan`) and
belongs to the session, which reports it as `planning`
([invariant 33](../explanation/workbench-invariants.md)). The checklist IS
one, `behavior.checklist`, off by default — on, chat and background runs get
`todo_write`, which plan mode refuses while planning; each accepted list is
the run's session memory `checklist.md`
([decisions §5.82](../explanation/decisions.md#582-a-checklist-belongs-to-whoever-renders-it),
[invariant 91](../explanation/workbench-invariants.md));
so is workflow authoring, `behavior.workflow_authoring`, off by default
([invariant 39](../explanation/workbench-invariants.md)), and so are
background commands, `behavior.background_commands`, off by default — on,
`exec_command` takes `background: true` on the agent's chat runs
([invariant 96](../explanation/workbench-invariants.md)).
`behavior.override_system_prompt` sends the agent's `instructions` alone —
the `system_prompt` setting is not prepended, even when they are empty
([invariant 67](../explanation/workbench-invariants.md)).

`GET /agents/:id/tools` is the agent's CURRENT surface — the built-ins,
connected MCP servers' tools (a server whose listing fails is skipped, not
fatal), the skills reader and the sandbox tools as a bound workspace would add
them. Replay uses this list for its tool picker. Each tool reports its
schema's `strict` flag and the `read_only` classification used by plan
mode and `on_change`. An
agent body carries no model-API credential — it names a provider, which is
where the key lives ([providers](#providers--apiv1providers)).

### MCP Servers — `/api/v1/mcp-servers`

The one transport is streamable HTTP (decisions §5.25), so `config` is
`{endpoint, headers, auth_mode, oauth_*, max_retry_attempts, retry_backoff_ms,
use_structured_content, protocol_version}` with `auth_mode` `header` or `oauth` — a raw JSON
blob the OpenAPI document cannot expand. `max_retry_attempts` retries a failed
`list_tools`/`call_tool` (`0` never, `-1` without limit; a `call_tool` is
retried only when the connection could not be made), `retry_backoff_ms`
is the base of its exponential backoff (`0` the SDK's 1s), and
`use_structured_content` takes a result's `structuredContent` alone, for a
server that fills only that field. `protocol_version` pins the MCP protocol
version spoken to the server (one the client implements, e.g. `2025-11-25`;
empty is the latest), for a server that drops the 2026-07-28 subscription
stream (decisions §5.90). A local stdio-only MCP server can join
through a stdio→HTTP proxy such as `mcp-proxy`.
Enabled servers are connected automatically on startup and after
create/update; `POST /mcp-servers/:id/connect` is the manual connect (the
Connect button), which for an OAuth server may answer with an `authorize_url`
instead of a connection. Disabling disconnects, and a disabled server cannot
be connected (`409`) — agents pick tools by live connection, so the toggle is
a hard off switch. `GET /mcp-servers/:id/tools` lists what a connected server
exposes — each tool's exposed `name`, its `original_name` on the server,
the server's `read_only_hint` and the workbench's `blocked_in_im` flag.
A disconnected server returns `409` and a server the caller cannot see returns `404`.

The IM preview and runtime share a name-based policy. It excludes common
Slack dispatch and access-changing methods, including ones exposed through
team gateways. For Slack-named tools or servers it allows only recognized
read operations. Neither a read-only hint nor the plan-mode list overrides
an exclusion. A false `blocked_in_im` still requires an enabled, connected
global server selected on both the agent and the IM account. Grant only
trusted team servers, since names alone cannot establish what a tool does.

The config's
`read_only_tools` names, by `original_name`, the tools of this server plan
mode lets the model call while planning; nothing else admits an MCP tool
there, the server's hint included — the UI offers the hinted ones as a list a
person adopts with a click. A change to the list saves like any config change
and reconnects the server in the background.

Every read endpoint reports one derived `status` per server: `disabled`,
`connecting` (handshake in flight), `authorizing` (OAuth popup pending user
action), `needs_auth` (OAuth without a saved token — connect returns an
authorize URL), `disconnected` (enabled but no live connection), or
`connected`. Writes reconnect in the background, so the status a PUT/POST
returns is often still `disconnected` or `connecting` — poll the list until it
settles. While `authorizing`, calling connect again is safe and intended: it
supersedes the stale attempt (the user closed the popup, which sends no
signal) and returns a fresh authorize URL; an abandoned attempt expires after
5 minutes. The flow logs each step —
[MCP OAuth troubleshooting](../howto/mcp-oauth-troubleshooting.md) reads them.

A grant is persisted with its refresh context and refreshed in place, so a
disable/enable cycle or a restart needs no re-authorization
([invariant 11](../explanation/workbench-invariants.md)). Only a rejected
refresh token falls back to interactive authorization: in-flight tool calls
fail fast with a re-authorize message, and the next connect returns an
authorize URL. The `oauth-token` DELETE endpoint (the edit form's "Clear
auth") drops the saved grant, e.g. to re-authorize with a different account.
The secret-bearing config fields come back masked
([Secret handling](#secret-handling)).

### Settings — `/api/v1/settings`

The keys, their types, defaults and how the panel presents them come from ONE
registry, served at `/setting-defs`
([invariant 40](../explanation/workbench-invariants.md)); the keys are tabled
in the [configuration reference](configuration.md#runtime-settings). A write
names a defined key and carries a value its kind accepts, or it is `400`; an
EMPTY value is always accepted — that is how a setting is returned to its
default. Reads are laxer than writes on purpose: `GET /settings` lists a key
the registry no longer defines with `"unknown": true` and its value masked
(whether it WAS a secret is unknowable once the def is gone), and `DELETE`
takes it, so a value left behind by an older build can be seen and cleared.
The `storage` keys (the attachment bucket) are the exception, written as one
section and refused one at a time —
[Attachments](#attachments--apiv1attachments).

### Server info — `/api/v1/server` (read-only)

The process facts a client is subject to but cannot change: the build version;
the server's local time zone (an IANA name — cron triggers tick in it unless a
schedule carries a `CRON_TZ=` prefix, so a client showing a schedule or a
`next_fire_at` can say which zone it means);
and whether a credential-sealing key is in force, so a panel can say that
stored secrets are plaintext ([Secret handling](#secret-handling)). Caps are
settings, not reported here.

### Skills — `/api/v1/skills`

A skill is one stored `SKILL.md` document (decisions §5.26): `content` is the
input, `name` and `description` are read from its frontmatter at save time.
The model discovers skills through an index in the agent's instructions and
reads one on demand with `read_skill`; an agent's `skills` selection (skill
ids) restricts both. A skill's model-facing name carries its repository
(`owner/repo:name` for a GitHub import, `host:name` for another URL, the bare
name for one authored here), and uniqueness is per `(repo_label, name)`
within a visibility context ([decisions §5.31](../explanation/decisions.md)) —
a collision only happens within one repository, or between two sources
reducing to one label, and the second file is skipped with a reason.

**A repository's skills move as one group**, named `(repo, owner)` and never
searched for. Scope flips all or nothing through `POST /skill-repos/scope`
with `{repo, scope, owner_id?}` — the owner defaults to the caller's, and
`owner_id` is how an admin promotes a member's import; `404` for a group
nobody has, `409` when it is already in that scope or a name collides in the
target one. `POST /skills/:id/scope` serves workbench-authored rows, each its
own group, and is `400` on an imported skill. Ownership moves the same way:
`PUT /skills/:id/owner` on any row transfers the whole group in one
statement, `409` when the new owner already holds a group for that repository
(merging two is how a mixed-scope pile forms).

`POST /skill-imports` with `{url, owner_id?}` upserts skills from elsewhere —
a GitHub repository walked through its API (every `SKILL.md` at any depth,
pinned to the HEAD commit) or one raw `SKILL.md` at any other URL; the server
never runs git. A sync refreshes exactly
the named group — naming another owner is admin-only (`403` for a member) and
targets that owner's PUBLISHED group, so a member's private group, or one
that does not exist, is `404`; a first import may only create the caller's
own. Each fetch has a 30-second timeout and the whole import a five-minute
budget, connect through body read; a failed fetch answers `502`, and files
past an expired budget land in `skipped` with the deadline error rather than
being dropped silently. The response names the `repo` and lists what was
`created` / `updated` / `unchanged` / `skipped` (each skip with its reason);
`truncated` reports that GitHub's tree listing was cut off — files past the
cut were not seen at all.

Nothing is written during the fetch: the documents are collected (bounded by a
total-size budget as well as the per-document cap) and written in ONE
transaction that re-reads the group under lock and answers `409`, nothing
written, when its `(owner, scope)` changed since the caller resolved it.
Re-importing refreshes rows that were not edited locally; editing an imported
skill **detaches** it, and a detached skill is never overwritten. A sync's NEW
files inherit the group's scope and owner, so a published repository never
splits itself on an upstream addition. Documents are capped at 256 KiB,
imports at 200 skills per repository. In the UI the visibility badge sits on
the repo group's heading rather than each row, and who owns which group is the
Settings hub's Skills panel in its All view.

### Providers — `/api/v1/providers`

Agents and fallback entries name a provider by ID. The provider stores
the credential, [masked on read](#secret-handling). Its `type` selects the
protocol for all agents that reference it.

| `type` | Generation endpoint | `auth_mode` |
|---|---|---|
| `openai`, empty or omitted | `/responses` | Empty for API key, or [`chatgpt_login`](#chatgpt-oauth) |
| `chat_completions` | `/chat/completions` | Empty for API key |

For API-key providers, set `base_url` to the API root, including any path
prefix. The client appends the operation path. With an empty URL the SDK
uses its default for ordinary requests, including any `OPENAI_BASE_URL`
override on the server. Slack image requests with a blank base URL use
`https://api.openai.com/v1`. Set an explicit URL for other services.
ChatGPT login uses its own endpoint and rejects custom URLs.

Chat reasoning replay requires the same provider row, endpoint and model
name sent on that attempt. The same rule applies when a Slack conversation
switches between text and image requests. Rotating a key preserves this
association.
A fallback with an explicit model uses that model even if the primary
sets `extra_body.model`. An unpinned fallback inherits the override. Other
body fields survive both paths. See [reasoning replay](../howto/models.md#replaying-reasoning-across-tool-calls).

`GET /provider-types` lists `type`, additional `auth_modes` and `unsupported`
request features from the registry that validates the provider.

`GET /providers/:id/models` returns a list of `{"id":"…"}` objects from the
provider's `/models` endpoint, cached for ten minutes per saved revision.
Missing API keys, including ChatGPT login, give `409`. An upstream failure
gives `502`. `POST /providers/:id/test` checks the same listing without
generating tokens and reports `ok`, `detail`, `model_count` and, when the
body names a `model`, `model_found`. A ChatGPT login reports sign-in status.
The diagnostic detail omits the credential, URL and upstream response body.

**Migrating a saved Anthropic provider.** The workbench still lists an
`anthropic` row as unsupported. It cannot run or forward its stored key.
In **Settings → Providers**, edit the row, choose a supported backend,
set the destination and replace or clear the key. A masked key cannot
survive this change. Check the model IDs on all agents and fallback entries
that use it. Replace legacy endpoint references with `provider_id`. API
clients should remove `behavior.thinking_mode` and `behavior.thinking_binding`
from agent configurations. Check `model_settings` for old endpoint options,
including `extra_body`, and remove [unsupported
settings](../howto/models.md#what-the-adapter-translates) before running.

### Workflows — `/api/v1/workflows`

A workflow is a FIXED, ordered sequence of steps run on ONE session; which
step runs next is the definition's answer, not the model's (a model-chosen
next agent is a handoff). An execution IS a background task — `kind:
"workflow"` in the tasks table and API — whose runs are the steps
([invariant 29](../explanation/workbench-invariants.md)): no second execution
table, no second set of endpoints. Each step is an ordinary run on the
execution's session, tools and handoffs included but the task and workflow
tools withheld ([invariant 34](../explanation/workbench-invariants.md)), and
the transcript is the data flow: later steps read what earlier ones did.
The [how-to](../howto/workflows.md) walks defining and running one.

An execution starts only with a brief written by someone who read the
session — the agent (`spawn_task(workflow=name, input)`), a person
(`POST /workflows/:id/runs {session_id, input, workspace_id?}`) or a trigger
([invariant 30](../explanation/workbench-invariants.md)). The brief LEADS the
first step's turn and is not repeated afterwards; it is kept in the task's
`state` beside a SNAPSHOT of the definition, so editing a workflow never
steers an execution in flight. A session busy with a run, or at its
background-task cap, refuses the start with `409`. A start no run asked for
leaves a people-only annotation where the tool call would have been
(`display.kind` `workflow_started`, with the task id, the workflow, the brief
and who started it), which is what labels the result's wake-up run in the
trace panel (`▶ build (cron @daily)`).

**Edges and laps.** `on_success` / `on_failure` name a step id or `end`;
naming an EARLIER step is how a sequence loops. One execution may take the
same backward edge `budget.max_laps` times (default 3): the transition that
would take it once more ends the execution failed, naming the edge (`loop
bound reached: verify → exec looped 3 times`); whatever the shape, an
execution stops after `MaxStepRuns` (50) step launches, retries included, and
a retry past either bound is refused before a run. A handler step's turn is
LED by the error it is handling — a failed run leaves no usable account of
itself in the transcript.

**Gate verdicts.** Without `gate`, failure is structural — the step's run
errored. With it, the step's verdict chooses the edge: the last non-empty
line of its output must be the pass sentinel (`PASS`, or the gate's own word)
for `on_success` or the fail sentinel (`FAIL`) for `on_failure`; the
instruction to end with one is appended to the step's prompt. A step whose
agent answers in structured output carries the verdict as a field instead — a
JSON object (bare or fenced) with a boolean `passed`, or a
`verdict`/`result`/`status` equal to a sentinel. A gate that reports neither
ends the execution failed, saying so — a check that forgot to report is a
broken step, not a coin flip — and a `FAIL` with no `on_failure` fails the
execution too. `state.step_runs` records how each step's run ended
(`completed`, `failed`, `pass`, `fail`), the last one in the same finalize as
the task's terminal status ([invariant 31](../explanation/workbench-invariants.md)).

**Pauses, compaction, budget.** A `pause_before` step holds the sequence as a
task pause filed as an approval; rejecting cancels the execution, and a
reason given with the rejection is written into the execution's `summary`
([invariant 37](../explanation/workbench-invariants.md)). A `compact_before`
step folds the transcript first with the step's OWN agent's compaction
settings — an agent whose compaction is off leaves the transcript as it is,
logged. Every `budget` bound (zero = none; `max_laps` zero = 3) is checked
when the driver is about to launch the next step and again before a retry,
never mid-run: over any bound the execution stops, failed with the reason
(`budget exhausted: 4 of 3 steps`).

Only a FAILED execution retries — re-running a completed or cancelled one
would repeat its side effects; a retry re-runs the step the execution stopped
at, its turn the retry prompt followed by the step's own prompt again, gate
instruction included. A restart fails whatever was running, at the step it
reached, and deleting a session stops its tasks first, executions included.
Authoring from the chat (`get_workflow` / `save_workflow`) is per-agent
opt-in — [invariant 39](../explanation/workbench-invariants.md).

**Triggers** start work with no session asking: `kind: cron` on a
schedule, `kind: webhook` when something POSTs to `/hooks/:id` (outside
`/api/v1`). `target: workflow` fires the same start `POST /workflows/:id/runs`
makes, into the trigger's `session_id`; `target: agent` sends the brief as a
MESSAGE of that session, run by that agent under the session's own
sandbox binding, with a `trigger_fired` note before it. Either way the brief
is the author's, written in advance, and a webhook's body (up to 64 KB)
follows it as data, in an `<external>` block naming the trigger
([invariant 85](../explanation/workbench-invariants.md)). A tick or a webhook call that cannot start yet —
the session busy with a run or paused on an approval (an agent turn; a
workflow starts beside either), or at its task cap — is kept, and starts when
a run or a task on the session ends, an approval expires, the next tick or
call arrives, or the server starts. One start then carries what waited: the
brief once and each payload in its own block, up to 64 KB of payload, the rest
taking the next start. A cron trigger keeps one tick waiting and a webhook
trigger twenty calls. Disabling, deleting or changing a trigger's session,
agent or workflow cancels queued deliveries. Re-enabling it does not restore
them. A delivery already claimed can still start at its original destination.
Editing only the brief keeps the queue. An immediate start uses the brief
current at admission, including edits made while reading a webhook body.
A later drain reads the brief again.

On upgrade the server cancels older queued deliveries that lack a recorded
target. For a surviving trigger it discards the old payloads and keeps
replay keys even if the original session is later deleted. A fire that
failed outright is what the trigger shows as `last_error`. A cron trigger whose tick came due while the process was down
gets ONE at startup, however many it missed. Deleting the session,
the workflow or the agent a trigger fires deletes the trigger. Triggers are capped at 50 per owner (`409`
above it), and the [how-to](../howto/workflows.md) has the cron syntax and a
signing example.

A webhook proves itself by signature, not token (`X-Timestamp` and
`X-Signature-256`; the formula and a signing example are in the
[how-to](../howto/workflows.md#run-it-on-a-schedule-or-from-a-webhook)): the
timestamp must be within five minutes of the server's clock, a `sha256=`
prefix is accepted, and a bad or stale signature is `401`. The secret is minted at creation and shown in
that response only; `POST /triggers/:id/rotate-secret` mints another and the
old one stops working the moment the rotation answers (`400` on a cron
trigger). A valid call answers `201` with the task (a workflow) or `{run_id}`
(an agent turn) it started, or `202 {"queued": true}` when it waits. A
delivery is accepted ONCE: the same timestamp and body sent again — a sender's
retry, a captured request — is a replay and answers `409`, so a sender that
wants a second run sends a new timestamp. One refused outright — the trigger
disabled, retargeted during verification or with twenty calls waiting (`409`),
its target unable to start
(`400`) — is not remembered, and may be resent as it was.
`POST /triggers/:id/fire` is a person's fire and never waits: `201` with the
task (a workflow) or `{run_id}` (an agent turn), `400` when its target cannot
start, `409` when the trigger is disabled or the session is busy, paused on an
approval or at its cap.

### Guardrails — `/api/v1/guardrails`

A guardrail's **name is its identity** — an agent config references it by name
and nothing else, so names are unique across all definitions, and a name that
no longer resolves fails the agent build rather than silently skipping
([invariant 13](../explanation/workbench-invariants.md)). Built-in:
`content_filter` (input + tool_input, regex — jailbreak keywords),
`max_input_length` (input, 50k chars), `max_output_length` (output, 50k chars).

### Memories — `/api/v1/memories`

Memory files live under a mount. A client can discover visible mounts and
their current capabilities at `/memories/scopes`. Page through one mount at
`/memories/files`, then load a file at `/memories/:id`. The compatibility
`GET /memories` includes full bodies for global, visible agent and personal
files. Session files use [the session routes](#sessions--apiv1sessions).

A personal file belongs to the caller. Omit the owner id to use your own.
Another person's file returns 404. Agent editing follows the agent's edit
rule. Only an admin can delete an orphaned agent file. Every request checks
access again, including a request by id.

Use create-only POST for a new file. Use the displayed version on PUT and
DELETE. A rename requires a version and stays in one mount. A recursive
delete at `/memories/delete-directory` requires the whole reviewed set of
relative paths and versions. A conflict returns 409. Reload before deciding
again. Legacy upserts and unconditional edits of the same file still work.

A pending memory call carries the same preview on the WebSocket and in
the approval listing. The version check happens when the tool runs, even
if another call held the turn open. Reject a pre-upgrade proposal without a
preview and request it again. See [invariant 113](../explanation/workbench-invariants.md).

### Sandboxes — `/api/v1/sandboxes`

A **sandbox** is one row: WHERE it runs and WHAT runs on it. A workspace names
one (decisions §5.36). Two types: `docker` and `e2b`. Every returned row
carries `supports` — the type's capability flags, derived and read-only — and
clients offer actions from those flags, never from the `type` string
([invariant 53](../explanation/workbench-invariants.md)). The top-level
`prompt` (both types) is appended as a SUFFIX to the instructions of every
agent in a session bound to a workspace on this sandbox — after the agent's own
instructions and its memories, before the skills index; no workspace means no
sandbox tools and no prompt (decisions §5.33). It is not a credential — it
round-trips unmasked.

`config` is the type's own object (`DockerConfig` / `E2BConfig`). `e2b` is any
service speaking the E2B API (decisions §5.34); the workbench builds no
templates, so `template_id` must already exist there, and every sandbox is
created `secure` — its daemon requires the per-sandbox token, since the
sandbox id is in the public hostname of every port it serves. `headers` are
sent with every request to the service and its sandboxes, for one that
authenticates with its own header rather than the API key (which is still
required, as the placeholder such a service asks for); names are stored in
canonical form, and one the client sets itself (`X-API-Key`, `X-Access-Token`)
is refused. For `docker`,
`host` picks the daemon: empty for this machine's, `ssh://user@host` for a
remote daemon over pure-Go SSH (sshd with streamlocal forwarding and socket
access for the SSH user; no remote docker CLI — decisions §5.27),
`tcp://host:port` for a TCP-exposed one; `ssh_password` comes back masked,
the key file path, known-hosts and agent flag in the clear.
Blank `memory_mb` / `cpus` take a capped workbench default, never "unlimited"
(decisions §5.38). The daemon is the server's one external dependency
([deploying](../howto/workbench-deploy.md#requirements)); a workspace's storage
is a volume on it (decisions §5.33).

`POST /sandboxes/{id}/test` tells two failures apart: `200 {ok: false}` is a
service that was reached and a command that RAN and failed (non-zero exit or
timeout); a daemon or service that could not be reached at all — a dial or
credential failure — is `502`.

`DELETE` refuses (`409`) while any workspace lives on the sandbox: a workspace's
working tree is at that address, and deleting a workspace is what reclaims it.
For the same reason a `PUT` on a referenced sandbox refuses its identity
fields — `type` and the destination, plus for `e2b` the three a resume cannot
re-apply — answering `409` and counting the workspaces that block it; every
other field edits freely
([invariant 45](../explanation/workbench-invariants.md),
[decisions §5.36](../explanation/decisions.md)). Editing the image reaches
bound sessions at their next run and replaces their containers; an edit
outside what a container is made of (a read cap, an SSH setting) hands the
running container to the next generation instead (decisions §5.66); editing
the `prompt` is not a content change at all — it retires no instance and
severs no terminal, the same as a rename.

A `PUT` on a sandbox or a workspace MAY carry the `revision` the edit was based
on (from GET/List) to make the write a compare-and-set — a concurrent update
is then `409`, re-read and retry; omitting it is last-writer-wins, anchored on
the row's current revision, which stops an in-handler race but not a
stale-client overwrite. Create and update validate the config STRICTLY and
store it in canonical form — unknown keys dropped, fields re-marshalled in
struct order; a type mismatch on a known field or a malformed host is `400`.
One decoder answers every question about a config (save-time validation, the
content comparison, the identity freeze), so they cannot disagree.

Every sandbox can host a web terminal and `exec_command`'s persistent shells
(spec §2.7k): named shells are scoped to one run, and its teardown closes them
— an approval pause included, so a resumed run reopens its sessions fresh.
Tool output toward the model is capped above the SDK defaults: file reads at
64 KiB (whole source files), exec output at 32 KiB per stream (truncation
keeps head and tail).

### Workspaces — `/api/v1/workspaces`

A workspace is one user's working tree on one sandbox — the unit a session binds
and the unit a container mounts at `/workspace`; the volume and container
naming and the per-workspace container lifecycle are
[decisions §5.28](../explanation/decisions.md) and §5.33. `sandbox_id` may
change, but only to a sandbox at the SAME destination — how a workspace changes
its image, and no further (`409`; decisions §5.36). On an `e2b` sandbox the
storage IS the instance, and the server records which one before the client
first uses it — a sandbox nobody recorded is billed compute nobody will ever
stop; the handle is not on the wire. Workspaces are **personal**: a member manages
their own, an admin additionally manages the plane (`?all=true`, delete, stop,
rebuild; never the export, the environment or the public address) —
[Authorization](#authorization).

`DELETE` refuses (`409`) while any session binds the workspace, and otherwise
**destroys the working tree**: the container and its volume are removed
(decisions §5.33) — export what matters first. The row is gone whenever it
answers, and a `storage_error` names storage left for the operator, NOT a
workspace that survived
([invariant 46](../explanation/workbench-invariants.md)).

An unreferenced container is **idle-stopped** after `sandbox_idle_minutes`
with no run or terminal using it: stopped, not removed, so installed packages
survive and the next run starts it again. The same acts are available by hand
under `/workspaces/{id}/sandbox` (`absent` / `stopped` / `running`, `start`,
`stop`, `rebuild`): a `start` is where the image pull happens, with a person
watching, rather than inside the next run; a `stop` answered `stopped: false`
dooms the instance — nothing new joins it, and it stops when the run or
terminal using it ends, since the person asked for the sandbox to stop, not
for the work to die; a `rebuild` on an E2B-compatible target is refused with
the way out (decisions §5.34). A `rebuild` whose body names `session_id` — the
caller's own session, bound to the workspace, with no run live on it — leaves a
host note on that session that the container was rebuilt (an annotation of
display kind `container_rebuilt`, for a person, not the model); when the
session does not qualify the rebuild succeeds without the note.

A workspace carries the **environment** its container is created with, so
`exec_command`, a persistent shell and a terminal all read the same values.
Values are write-only, like every other credential here
([decisions §5.32](../explanation/decisions.md)): `GET /workspaces/{id}` is the
ONE endpoint that returns an environment, as names with masked values and only
to the workspace's owner — listings never carry it, and an admin's management
reach does not extend to reading one. Changing an environment replaces the
container **at the workspace's next run** and severs that workspace's terminals,
its siblings on the same sandbox untouched; files under `/workspace` survive,
anything installed into the container does not, and a rename does neither.

`GET /workspaces/{id}/export` is how files leave a sandbox whose storage the
host cannot open directly. Its headers go out before the first byte, so a
failure mid-stream cannot become a JSON error — the client sees a truncated
archive, which tar itself reports.

`GET /workspaces/{id}/host` names where a port inside the sandbox is public:
the sandbox id and the domain the service returned, from which a client
renders `https://<port>-<sandbox_id>.<domain>` (decisions §5.70). Owner
only, like the export: the address reaches whatever runs in the sandbox. A
sandbox whose row does not declare `supports.public_host`, or a workspace with
no sandbox to address (none provisioned yet, or gone), is `409`. It reads — it
neither creates nor resumes the sandbox.

### Attachments — `/api/v1/attachments`

Image input for a session's messages ([attachments](../howto/attachments.md);
workbench invariants 56–58). An upload is validated by DECODING the image,
never by its declared content type, and stored under
`attachments/<owner id>/<uuid>.<ext>`; a foreign id reads as absent (`404`),
and once a run accepted an upload it is part of session history (`DELETE` is
`409`). The storage section is written as ONE value, admin-only, probed end to
end before it is stored, which is why `PUT /settings/:key` refuses the `s3_*`
keys one at a time; the form is
[attachments](../howto/attachments.md#configuring-the-bucket).

### Playground — `/api/v1/playground`

`POST /playground/generate` is the trace panel's Replay: one model call from
a stored generation span with edits, `agent_config_id` choosing whose provider
and default model answer, `tools` schema-only definitions (echoed from the
traced request, or picked from `GET /agents/:id/tools`) so the model can emit
calls that nothing executes. `400` for an agent that cannot be built or a
model that cannot be resolved, `502` when the model call fails; the body cap
is 64 MiB, since a replay posts a whole span payload back.

Omit `model_settings` to inherit the agent's settings. A supplied object
replaces them, including any `extra_body` options. Both the agent editor
and Replay accept `extra_body` as an object of extra top-level request
fields. For example, use `{"extra_body":{"max_completion_tokens":2048}}`
for Chat models that require this limit. Leave `max_tokens` unset.

The workbench records `agent_config_id` on generation spans for configured
agents. Replay selects that ID. A legacy trace without an ID can select a
unique exact name match. An unavailable ID or an ambiguous or missing
name requires an explicit choice before Run is enabled.

Replay starts with the traced settings, including an explicit `{}`, and
uses `tools[].strict` for both functions and handoffs. A trace recorded
before these fields were captured cannot restore them automatically.
Check the selected agent and settings before sending an older request.
`extra_body.model` takes precedence over the model field on the primary
Chat request. An explicit [fallback model](#providers--apiv1providers) stays pinned.

### ChatGPT OAuth

Login, complete, and logout are per-provider, under the provider resource —
see [Providers](#providers--apiv1providers); whether a provider is signed in
is the list's derived `chatgpt_logged_in`, not a separate status call. The
flow is a pasted callback URL, not a loopback listener: `login` answers an
authorize URL, and the URL the browser lands on afterwards goes into
`complete`
([decisions §5.41](../explanation/decisions.md#541-chatgpt-login-redeems-a-pasted-callback-url-not-a-loopback-listener)).

A `chatgpt_login` provider talks to the Codex backend
(`chatgpt.com/backend-api/codex`), which differs from the standard API in two
ways the bridge absorbs: request bodies are rewritten (`store: false`, no
`previous_response_id`, input sanitized, and a reasoning item dropped unless
it carries a codex-native `encrypted_content`), and **only streaming requests
are accepted** — blocking callers such as title generation, compaction
summaries and the playground are served by an internal stream
(decisions §5.15).

### Secret handling

Secret fields are **write-only**: GET responses mask them as `********` and
the plaintext is never sent to a client. On write, the mask keeps the stored
value, a new value replaces it, `""` clears it — so the UI round-trips whole
objects without ever seeing a plaintext. Masked fields: provider `api_key`,
MCP `headers` values and `oauth_client_secret`, the sandbox `ssh_password`,
e2b `api_key` and `headers` values, a workspace's environment values, and the settings the
registry marks secret. A model-API key crosses exactly one surface — the
provider; an agent carries none (its fallback entries name providers).

**A masked key round-trips only to the destination it was stored for.**
Changing a provider's `type` OR `base_url` while keeping the `********` mask
is rejected with `400` (replace the key or clear it) — restoring it would send
the previous backend's real credential to another endpoint.

**At rest, secrets are sealed under one process key.** Set `AGENTS_SECRET_KEY`
(or `--secret-key-file`) to a 32-byte key — `openssl rand -base64 32` — and
every credential column (the masked fields above, the ChatGPT token, MCP
`oauth_token`, webhook `secret`) is stored AES-256-GCM encrypted
(`enc:v2:<key id>:…`, the key id being the first bytes of the key's SHA-256),
so possession of the database is not possession of every upstream credential.
Each value is bound to its place — `table.column`, plus the field for a
credential inside a JSON column, or the workspace id for an environment value —
as the cipher's additional data, so a ciphertext moved to another column or
workspace does not open there; a value pasted in through the API that already
looks sealed is sealed again as the text it is. Without a key the server logs
one warning and stores plaintext — the single-user workbench. Rows written
before a key was set stay plaintext until their next write, and open either
way; a sealed row with no key, or under another key, is a loud error naming
the key ids, never ciphertext handed out as a credential. The first start with
a key seals a canary (`settings.secret_key_check`) and every start after opens
it, so a missing or wrong key refuses to start with one message. There is no
rotation: losing the key loses the secrets; the recovery is the key itself or
a fresh database.

### Health

`GET /health` (outside `/api/v1`, unauthenticated) answers `{status: "ok",
version}` — the liveness probe for containers and load balancers.

### OpenAPI

A generated OpenAPI 3.1 document (YAML) is served at `GET /api/v1/openapi.yaml`
(unauthenticated); the frontend's request/response types are generated from
it in turn, and CI fails when either is stale. There is intentionally no
bundled Swagger/Redoc UI — import the YAML into your own tool.

---

## WebSocket protocol

Endpoint: `GET /ws`. No token in the query string: after connecting the client
sends `{"type":"auth","token":"..."}` as its first message and the server
replies `{"type":"auth.ok"}`. Every message is `{"type":…, "payload":{…}}`.

An inbound frame over 1 MiB closes the socket with `1009`, and no `run.error`
can follow a close frame — so the composer refuses a prompt past that size
before sending it. After `auth.ok` the server pings every 25 seconds and drops
a connection that answers no ping for 60, so a half-open connection does not
pin its goroutine and buffers until TCP keepalive notices; browsers and
standard WebSocket libraries answer pings automatically, and a custom client
only needs to keep reading. A pong counts only while the server is reading, so
a handler about to not read for a while (the terminal endpoint dialing a host
or pulling an image) lifts the deadline for that stretch.

Run events are a **broadcast bus, per owner** — every connection of a session
owner's hears each of that owner's runs, however started, and nobody else's
([invariant 14](../explanation/workbench-invariants.md)). A dropped socket
does not cancel a run; after reconnecting the server re-attaches the
connection, and `run.subscribe` resumes from a cursor (`from_seq`) without a
full replay. The replay ring holds a run's last 512 events, with its
`run.started` pinned outside the ring so a late subscriber is always told
which run this is.

Each payload's fields, with a line on each, are the struct field comments in
[`internal/protocol/messages.go`](../../cmd/agents-server/internal/protocol/messages.go),
mirrored in `src/lib/protocol.ts`
([invariant 15](../explanation/workbench-invariants.md)); the tables carry
what those comments cannot.

### Client → Server

| type            | Meaning |
|-----------------|---------|
| `run.create`    | Start a run in a session; `plan` and `attachment_ids` mean what they do in the REST body, and the workspace named matters only until the session's first workspace-carrying run binds it |
| `run.subscribe` | (Re)attach to a run's event stream from a cursor; no `from_seq` (or `0`) replays everything retained |
| `run.cancel`    | Cancel an in-flight run, `graceful` finishing the current turn first; a run paused for approval is abandoned either way ([Approvals](#approvals--apiv1approvals)) |
| `tool.approve`  | Approve a pending tool call; `scope` widens an `exec_command` approval's trust ([Approvals](#approvals--apiv1approvals)) |
| `tool.reject`   | Reject a pending tool call, with an optional reason the model reads as the call's result |

### Server → Client

| type                    | Meaning |
|-------------------------|---------|
| `run.started`           | A run began; it carries the prompt and its image refs so a browser that did not send them still renders the user bubble. A background task's run adds the task linkage: `kind` is `workflow` for an execution's step run (a step ending is not a workflow ending), `attempt` tells a new attempt from a replay; clients key task state by the durable `task_id`, route events by `run_id`, and send such a run to the parent session's task list, never a chat timeline |
| `run.agent_start`       | An agent takes its turn, the config id behind the name riding along for its avatar |
| `run.step`, `run.reasoning` | Streaming text and reasoning deltas |
| `run.message`, `run.reasoning_item` | One completed assistant message (interim narration or the final answer) or reasoning block — a turn's full text, authoritative over its deltas; `item_id` is what a client dedups a hub replay by, text equality when it is absent |
| `run.tool_call`         | A tool was invoked, or asked approval for |
| `run.tool_progress`     | Partial output from a running tool, appended to what the client holds for the call; `run.tool_result` replaces it |
| `run.tool_result`       | A tool's output, with the stored entry's display fields so the live card carries what a reload rebuilds. A multimodal result's `output` is the Responses content list as JSON (SDK spec §2.7b) — the card shows the image and offers the file; anything else is text |
| `run.handoff`           | Control moved between agents, the config ids riding along for their avatars |
| `run.compaction`        | Session compaction running at the end of a turn, `started` then `finished` |
| `run.injected`          | The run read an input queued on it (`POST /runs/:id/inject`): a user message in the middle of the run, so the turn so far ends and a new one follows; `index` is what a client dedups a hub replay by. A read input stays in the transcript when the run then fails or is stopped |
| `run.output`            | The final output |
| `run.interrupted`       | Paused for tool approval; NOT final: the decision resumes the SAME run id, and its events continue the sequence on the same subscription. Sent only once the pause is durable (the `pending_approvals` row written) — a pause that cannot be recorded ends the run as `run.error` (`persist_error`) instead, so nothing is ever announced as awaiting a decision nobody can make |
| `run.diagnostic`        | Trouble the run survived; `type` is an open vocabulary, so show unknown kinds generically |
| `run.gap`               | This connection fell behind and events were dropped; resubscribe from `last_good` to refetch. A gap with `last_good: 0` is the ring having moved past the run's start before this connection attached: nothing to refetch (the UI does not ask) |
| `run.error`             | The run failed; `session_id` is set when the failure precedes `run.started` (`session_busy`, `session_not_found`), `guardrail` and `stage` when the code is `guardrail_tripwire` ([codes](#run-error-codes)) |
| `run.cancelled`         | Cancelled: `stopped` (a cancel, a task stop), `superseded` (a newer message on the session while the run waited for approval — [invariant 19](../explanation/workbench-invariants.md)) or `shutdown` (the server stopped; a task run so ended is failed by the next start's orphan sweep) |
| `session.title_updated` | A session's title changed |
| `task.updated`          | A background task moved — the row as the store has it; on the task's run stream when the hub holds that run, else broadcast to every connection |
| `session.workspace_bound` | The session's first workspace-carrying run permanently bound its workspace; published exactly once, by the run that won the bind |
| `session.status`        | A session's derived status may have changed — the fields `GET /sessions` carries; broadcast to every connection of the owner and never replayed, so a reconnect relists |
| `trace.span`            | A trace span; `payload_omitted` says the 256KB live cap replaced the payload fields, which the stored row still has, and `attachments` resolves the image attachments the span's input references, as `run.started` does for the message's |

With sensitive tracing enabled, generation spans record model inputs after
compaction and filtering, outputs, tool schemas and `model_settings`. The
workbench includes `extra_body` in this payload and excludes request header
and query overrides. Keep secrets out of body options. Stored payload
elements are content-addressed per session
([invariant 62](../explanation/workbench-invariants.md), decisions §5.50), so
the trace panel opens with the SUMMARY listing (`?summary=true`: rows without
the payload, marked `payload_omitted`) and fetches one span whole
(`GET /sessions/:id/traces/:span_id`, its payload rebuilt into `data`) when it
is opened. A span whose input references image attachments lists them beside
the payload as `attachments: [{id, url}]`, resolved against the current public
base; the items keep the stored reference
([invariant 70](../explanation/workbench-invariants.md)). An element past
`trace_span_data_kb` is replaced with a marker
string, its siblings kept; an element whose blob was pruned reads as
`[omitted: the stored payload was pruned]`. Whether session content is
recorded at all is `trace_include_sensitive_data`
([configuration](configuration.md#runtime-settings)).

### Run error codes

`run.error.code` (and the `code` of a `run.diagnostic`) is one flat
vocabulary: the SDK's `ErrorCode` (`agents.CodeOf`), plus the codes the
workbench adds for failures before or outside a run. The two sets never
collide, and the set grows without a client release — a code a client does
not know renders as a generic error.

| Code | From | Meaning |
|---|---|---|
| `session_busy` | workbench | The session already has a live run (precedes `run.started`, carries `session_id`) |
| `session_not_found` | workbench | No such session, or not the caller's (precedes `run.started`) |
| `run_not_found` | workbench | A `run.subscribe` or `run.cancel` named a run the hub does not hold |
| `approval_failed` | workbench | A `tool.approve` / `tool.reject` could not resume the run |
| `config_error` | workbench | The agent could not be built from its configuration (a missing provider, an unresolvable guardrail, a `vision` mismatch) |
| `persist_error` | workbench | The turn or the pause could not be written to the session |
| `stream_error` | workbench | A fresh run's segment failed before the SDK classified the error |
| `resume_error` | workbench | A resumed run's segment failed before the SDK classified the error |
| `provider_error` | workbench | The model provider answered a segment's request with an HTTP error the SDK did not classify (an invalid key, a 5xx) |
| `context_overflow` | workbench | A segment's request did not fit the model's context and the run did not recover by compaction |
| `guardrail_tripwire` | SDK | A guardrail tripped; `guardrail` and `stage` name it |
| `max_turns_exceeded` | SDK | The run hit its turn limit |
| `model_behavior` | SDK | The model produced something the loop cannot act on (a malformed call, an unknown tool) |
| `model_refusal` | SDK | The model refused to answer |
| `user_error` | SDK | A configuration or usage error the caller made |
| `tool_timeout` | SDK | A tool ran past its timeout |
| `tool_loop` | SDK | The tool loop stopped making progress and the agent's `tool_loop` is `abort`, or its closing turn still called a tool; a recovered loop is a `tool_loop` diagnostic instead |
| `tool_panic` | SDK | A tool panicked |
| `sandbox_exec` | SDK | A sandbox command failed as infrastructure (daemon down, image missing), not as a non-zero exit |
| `mcp` | SDK | An MCP server call failed |
| `unknown` | SDK | Anything else |

### Terminal endpoint — `GET /ws/terminal`

One interactive sandbox terminal per connection, deliberately separate from
the `/ws` event bus: an ordered byte stream with backpressure, not broadcast
envelopes with replay. Authentication is the same first-message `auth`
handshake, after which the client sends exactly one control envelope:

| type              | Direction | Meaning |
|-------------------|-----------|---------|
| `terminal.open`   | C → S     | Start the session in the named workspace's container; must be the first message |
| `terminal.ready`  | S → C     | Shell is live; binary frames flow from here |
| `terminal.error`  | S → C     | Open failed (unknown sandbox or workspace, foreign workspace, backend error); the server then closes |
| `terminal.resize` | C → S     | PTY resize |
| `terminal.exit`   | S → C     | Shell exited (`-1` when the code is unknown); the server then closes |

**Binary WebSocket frames carry the terminal byte stream in both directions**
(client → stdin, PTY output → client); text frames are reserved for the JSON
control envelopes above. The shell opens in exactly the (sandbox, workspace)
container the session's runs use (`/workspace` mounts the workspace's tree); a
member reaches their OWN workspaces (a foreign workspace reads as absent), an
admin any, and a workspace on a different sandbox is refused (decisions §5.28).
Terminals are capped per the `max_terminals_per_sandbox` setting, and
updating or deleting a sandbox closes its live terminals.

---

## Open changes

What the protocol is still being moved toward, agreed up front so the
frontend and the backend change together instead of renegotiating a payload
shape three times; changing an item here is a decision, made once. What does
not change: the `{"type", "payload"}` envelope, the first-message `auth`, run
events as a broadcast bus per owner that a dropped socket does not cancel
([invariant 14](../explanation/workbench-invariants.md)), and event types
single-sourced in Go and mirrored in TypeScript
([invariant 15](../explanation/workbench-invariants.md)).

### Every streaming delta carries an entry id

`run.step` and `run.reasoning` are `{run_id, delta}`: nothing says which item
a delta belongs to, so the client attributes deltas by position and
reconciles the guess against what was persisted (`mergeLiveTail` in
`streamReducer.ts`). Frozen: they become one `run.delta` —

```jsonc
{ "run_id": "…", "entry_id": "msg_abc", "field": "text" | "reasoning", "delta": "partial cont" }
```

— appended into a provisional buffer keyed by `entry_id` that the completed
entry replaces wholesale, never merges into; an entry with no preceding delta
renders at once, a delta for an entry already completed is discarded.
Bandwidth stays O(n), and the live view and the persisted view cannot
disagree. `run.tool_progress` becomes a `run.delta` on the tool call's entry.

### One `run.entry` event replaces six item events

`run.message`, `run.reasoning_item`, `run.tool_call`, `run.tool_result`,
`run.handoff` and `run.compaction` each carry an item in a shape of their
own; the SDK's `session.Entry` makes them one thing. Frozen: `run.entry`
carries one completed entry — `{id, seq, kind, parent_id, source, display,
usage, payload}` — **byte-identical in shape** to what
`/sessions/:id/messages` returns, so one renderer serves both and the
live-tail merge goes away. `kind` is an open vocabulary, an unknown value of
which renders through the `custom` fallback; `display` stays a rendering hint
a client may ignore and still build a correct timeline from `payload`. The
lifecycle events (`run.started`, `run.agent_start`, `run.output`,
`run.error`, `run.interrupted`, `run.cancelled`) stay; `run.compaction`
survives as the progress signal while the checkpoint itself arrives as a
`run.entry` of `kind: "compaction"`. The two changes travel together —
roughly half the streaming reducer becomes a replace-by-id; the
reconciliation between a history fetch and the live events that arrived
while it was in flight is a client ordering problem no payload shape touches.
`run.message.item_id` is the first piece of this already on the wire.
`run.injected` is the seventh item event it replaces: the read input becomes
a `run.entry` of the user's
([decisions §5.81](../explanation/decisions.md#581-an-injected-input-is-announced-by-a-narrow-event-until-runentry-ships)).

### Known gaps

- `run.tool_progress` can arrive twice across a gap replay: the envelope
  carries no sequence number, so a replayed delta cannot be told from a fresh
  one until the envelope carries `seq`.

## IM connections and thread delivery

Under `/api/v1/im`, administrators create and edit `accounts`. The owner
receives masked token fields. A mutation uses the returned version. A
different administrator gets redacted status and may disable a connection.
Generate a credential-free manifest with `POST /manifest` or
`GET /accounts/{id}/manifest`. See the [Slack guide](../howto/workbench-im-slack.md).

An IM session has `origin: "im"`, a fixed account, place and binding. Only
the owner can load `GET /sessions/{id}` under this prefix to recover the
thread, run history, injections and delivery states. Refresh after reconnect
and on `im.changed`. An account-level event can arrive without a session
ID, including when the Slack connection changes state. Refresh the
installation and its schedules in that case. Session deletion leaves
location memory intact. Detached histories allow reading and deletion.

`GET /emoji` returns a cacheable map of common Slack shortcodes to Unicode
symbols for administrators. It uses the same built-in dictionary as session
topics and contains no workspace data. Unlisted shortcodes stay literal.
Display names and emoji leave `input`, `original` and delivery text unchanged.

Use `intent: "local"` when starting a workbench turn. To join a public run
send `intent: "slack"` with the exact active run ID and the steer queue.
An omitted intent, stale target or public follow-up fails. A local turn is
part of subsequent model context. Fork first to continue privately.

`GET /accounts/{id}/deliveries` returns delivery records. A completed run
can have multiple outstanding parts. Resolve a failed or unknown part by
posting its version and action to `/accounts/{id}/deliveries/{message_id}`.
Use `posted` with `posted_ts` for a verified remote copy, `retry` to accept
the duplicate risk or `abandon` to cancel the remaining parts. A concurrent
decision invalidates the version. For an unknown opening post the server
checks the exact timestamp in the original conversation, the installation's
identity and the delivery reference. A timestamp alone cannot bind a new
thread. If Slack omits the reference, leave the post open for review,
abandon it or explicitly accept the risk of a duplicate on retry.

Set `file_replies` on an IM account and its manifest draft to opt into
Markdown delivery for answers that would otherwise be truncated. The
optional owner-only `can_upload` reports the connected bot's observed
`files:write` permission. A file reply carries a `file` object with
`name`, byte `size`, Slack file `id` when assigned, `stage` and a safe
`reason`. Its initial stage is `planned`, then `uploading`, `sharing`
and `shared`. A confirmed share can have an empty `posted_ts`. A
`fallback` entry identifies the first of the replacement text parts.
An unknown file share cannot be retried. A manual `posted` decision must
match a verified share of that file by the same bot in the same thread.

Set `image_reading` on the account and manifest draft for private
Slack image input. The optional `can_read_files` reflects the connected
bot's observed `files:read` scope. Missing scope observations are unknown.
Both file features default to off. When enabling image reading, submit
`verify_image_model: true`, the displayed `image_provider` name and
`image_model`. The server compares the target with the agent configuration
and tests the primary model using a generated image. The returned
`vision_verified` flag is read-only. Unrelated edits can reuse the current
binding. A changed primary model or provider revision requires verification.
Before sending a DM image, the connector requires a confirmed privacy
notice covering that provider revision. An older notice that lacks this
record can prompt one more disclosure on the next eligible image.

A direct Slack run can carry `image_status` of `pending`, `sent`,
`disabled`, `unsupported`, `unavailable`, `oversized`, `multiple`,
`missing_scope`, `model_changed` or `failed`. One status covers the whole
message. `multiple` means the attachment count exceeded the limit in
effect for that request. A successful model response records `sent`.
Run history excludes the temporary file IDs, private URLs and image bytes.
Each approval resume revalidates access and the ordered set of files.

A scheduled DM can carry the privacy notice and the first fragment in
one post (`root: true`, `kind: "disclosure"`). A standalone DM notice
uses the same kind with no root flag. An unrecorded send moves from
`sending` to `unknown` on the first heartbeat after a minute. The
connector checks the original installation's delivery reference before
recording a match. An unmatched reference stays open for review.

### IM approvals and peer requests

Use the [single decision IDs](#approvals--apiv1approvals) for every IM
approval. IM grants apply once. A workbench approval version cannot
activate a Slack button.

The owner can set `dm_approver` to one Slack member ID on an IM account.
An empty string (the default) disables separate notifications. This grant
is independent of `members` and in-thread `approvers`. A human DM from another
member can create an `approval_dm` delivery for the same interruption.
Its `target_name` is the reviewer ID. The channel is resolved before posting,
`thread_ts` stays empty, and `posted_ts` identifies the notice. Confirming
an unknown delivery requires Slack evidence of the original reference.

A `peer` run keeps the original initiator and carries `sender_id`,
`parent_id` and `generation`. Specify accepted sender account IDs in
`peers` on each receiver. The site-wide `im_relay_limit` counts accepted
requests across all participating installations in the thread.

### Scheduled messages

Use `/api/v1/triggers/im` as the collection. The owning administrator can
list (`GET`) and create (`POST`) rules, fetch or replace `/{id}` (`GET`,
`PUT`) and delete `/{id}?version=N`. A replacement includes the current
`version`. The installation is fixed. Supply a channel ID or, with
`dm: true`, a member ID. The server resolves the DM. The optional
`deadline` is an absolute RFC 3339 timestamp.

For a one-time thread check, send `account_id`, `session_id`, `session_gen`,
`name`, `brief`, `enabled: true`, a whole-minute RFC 3339 `run_at`, an IANA
`time_zone` and a fresh UUID `request_id`. Reuse the request ID after an
uncertain create. The owner may also set `silent`. Omit cron, deadline,
relay and destination fields. The original thread is fixed by the server.
Only an unclaimed check can be rescheduled. A successful edit of a queued
check withdraws its snapshot. The next due time gets a fresh execution ID.
If a claim wins the race, refresh the history before taking further action.
DELETE cancels a pending check and preserves its history. Manual fire
is unavailable. A claimed check has
`fire_key: "once"` and its run uses `source: "followup"` with
`destination: "thread"`. It uses the existing conversation and never
injects the request into another run.

The schedule list includes `last_run_status`, `last_run_at` and, when
available, `last_run_reason`. A connection revision can invalidate a future
check (`configuration changed`). A queued check that misses its 15-minute
start window becomes `skipped` even when the bot is disconnected. Create
a new check from the original thread to try again.

`POST /{id}/fire` takes `version` and a caller-generated UUID in
`request_id`. Reuse the ID when retrying the same request. The response
identifies the execution. Manual runs leave the cron baseline unchanged.
`GET /{id}/runs?limit=50` lists newest first. Pass the last returned
execution ID as `before` for the next page. The limit is 1–100. Refresh on
`im.changed` or reconnect.

A run starts `queued` or `skipped`. Execution can be `running`, `paused`
or `silent`. Delivery progresses through `delivering` to `posted` once
every fragment has a receipt. Inspect `unknown`, `failed` and `abandoned`
in the history and resolve uncertain parts through the installation's
deliveries API. A `schedule` run has destination `root`. Its first confirmed
post exposes the session as a `thread`. Before that, approval is available
only in the workbench.

Use `im_pause_proactive` to skip new proactive work, retire its pending
approvals and withhold outstanding posts across resume. Human requests
remain available. Scheduled relays
require `allow_relay` on the schedule, the sender in the receiver's `peers`
and `allow_scheduled_peers` on the receiver.

### IM tasks and local session tools

The account fields `task_agents` and `task_workflows` name permitted IDs.
All step agents need an individual grant. `task_commands` also requires a
workspace and agent support. Each defaults to empty or off. Refresh
[child approvals](#approvals--apiv1approvals) from the parent session
after reconnecting. A `task` run returns locally. A
`wake` run inherits its parent's audience.

Set `session.session_tools` on the agent to offer `session_list`,
`session_start`, `session_send` and `session_stop`. History tools accept
`scope: "session:<id>"` for a readable session or `"task:<id>"` for a task
of this conversation. A bare task ID still works. Omit the scope for the
current session. Instructions for a derived IM session use source `session`
and destination `local`.
