# Workflows — the workbench

A workflow runs a sequence of steps as a background task. Each step has
its own agent and prompt, so three different agents can plan, implement
and verify a change. All steps share one child session.

Each step sees earlier messages and tool results. When a step changes
models or providers, the workbench leaves incompatible reasoning out of
the request. The original transcript stays available for inspection.
See [workbench invariant 88](../explanation/workbench-invariants.md#providers-and-replay).

## Define one

On desktop, click your avatar at the bottom of the sidebar and choose
**Workflows**. If the sidebar is collapsed, click **Workflows** on the icon rail.
On a phone, tap your avatar at the top right and choose **Workflows**.

Choose **Workflow → New workflow**. Give it a name and description,
then choose an agent and write a prompt for each step. Expand a step's
**Advanced options** for approvals, checks and branching, or expand
**Budget per run** to set limits for the whole workflow.
Choose **Create workflow**.

**Search workflows** matches names, descriptions and step labels across
all pages. An unnamed step uses its agent's name. Expand a definition to
see its description and diagram. Use **… → View** on a read-only workflow
and expand an individual step to inspect its instructions, checks and
destinations.

When the content column is narrower than 560px, the list, editor and
read-only view show branches as text without loading a diagram. Widen the
pane to see the diagram. The text stays available while the diagram loads
or if it fails to render.

Use the **…** menu to edit a workflow or manage its triggers. In the editor,
the step name and agent sit together above the instructions. Choose **Save
changes** at the bottom or press **Ctrl+Enter** (**⌘+Enter** on macOS)
in a text field. If a required field is missing, the shortcut takes you
to it instead. **Cancel** and the button back to
**Workflow** ask before discarding a changed draft. Restoring the
original values clears the prompt, including for checkboxes.

To create the same kind of workflow over REST, replace `<coder>`,
`<tester>` and `<deployer>` with agent IDs from `GET /api/v1/agents`.
This example loops through fixes until the tests pass, then waits for
approval before deploying.

```bash
curl -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{
    "name": "ship",
    "description": "Implement a change, test it, fix until green.",
    "steps": [
      {"id": "exec", "name": "Implement", "agent_config_id": "<coder>",
       "prompt": "Implement the brief."},
      {"id": "test", "name": "Test", "agent_config_id": "<tester>",
       "prompt": "Run the tests and report.",
       "gate": {}, "on_success": "deploy", "on_failure": "fix"},
      {"id": "fix", "name": "Fix", "agent_config_id": "<coder>",
       "prompt": "Fix what the test step found.",
       "on_success": "test"},
      {"id": "deploy", "name": "Deploy", "agent_config_id": "<deployer>",
       "prompt": "Deploy.", "pause_before": true}
    ],
    "budget": {"max_steps": 12, "max_minutes": 30, "max_laps": 3}
  }' http://localhost:9527/api/v1/workflows
```

- `description` is required — it is what an agent matches a request against
  when `spawn_task` lists the workflows on offer.
- REST uses step IDs for `on_success` and `on_failure`. Use `end` to stop.
  By default, success advances to the next step and failure ends the
  execution. The server assigns an ID to any step without one.
- `gate: {pass?, fail?}` makes a step's verdict choose the edge: end the
  output with `PASS` or `FAIL` (or the words you set), or answer in structured
  output; how a verdict is read, and what a missing one does, is in
  [the wire surface](../reference/protocol.md#workflows--apiv1workflows).
- `pause_before` holds the sequence until a person approves the step from the
  session that asked ([invariant 37](../explanation/workbench-invariants.md#approvals));
  rejecting cancels the execution.
- `compact_before` requests the incoming agent's compaction mode before
  the step. The step can proceed if compaction is disabled or fails.
- `budget` — `max_steps`, `max_tokens`, `max_minutes` (each `0` = no bound)
  and `max_laps` (`0` = 3); when each is checked is in
  [the wire surface](../reference/protocol.md#workflows--apiv1workflows).

Keep the step IDs when editing a definition. Running executions keep the
snapshot they started with.

## Run it from a session

- **In the composer**, type `/workflow ship <brief>`. Type `/` to browse
  commands with the arrow keys. In a new session with an empty composer,
  **Run workflow** opens the workflow list and **Commands** opens the full
  menu. Pick a workflow, add a brief and send. The draft keeps the selected
  workflow ID until you edit the command name. If you type a command that
  matches several workflows, choose one from the menu to specify where the
  name ends and the brief begins. You can also choose **Run** on a definition
  to pick an existing session or create one.
- **For the model**, open the agent's **Tools & access** and enable
  **Spawn subagents & background tasks**. It can then call
  `spawn_task(workflow="ship", input=<brief>)` and check progress with
  `task_status(task_id)` or retry a failed workflow with `task_retry`.
- **Via REST**, send `POST /workflows/:id/runs` with `session_id`, `input`
  and an optional `workspace_id`.

Include what the first step needs in the brief (`input`). The child session
shares the parent's workspace but cannot see its conversation. A step
can use tools and hand off, but cannot spawn tasks or start another workflow.
Manual and triggered starts leave a `workflow_started` note on the parent
session. Results return as task notifications.

The API can start a workflow while the parent session is running. In the
composer, wait for the current run to finish before sending `/workflow`.
The API returns `409` if the session is being deleted or has reached
`max_tasks_per_session`.
For Slack conversations, use [agent delegation](workbench-im-slack.md#allow-background-work)
instead of a manual start.

## Run it on a schedule or from a webhook

A **trigger** starts work with no session asking. In **Workflows** →
**Triggers** → **New trigger**, choose a workflow or agent, a schedule or
webhook, and a session. **New session** makes one when you choose
**Create trigger**. Use **Search triggers** to find a target, session,
schedule or status across pages. The row shows the destination session
and the outcome of the last attempt to start work. Expand the row to
inspect the schedule or webhook, the next scheduled time when available
and the last attempt before using **Run now**. Check **Runs** for the
workflow's outcome. You can also create a trigger over the API.

After a session transfer, review its disabled triggers in the new owner's
account. Choose an accessible workflow or agent. Rotate each webhook secret,
replace it at the sender and then enable the trigger. Queued payloads from
the previous owner are discarded.

```bash
curl -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"kind":"cron","schedule":"0 9 * * 1-5","target":"workflow","workflow_id":"<id>",
       "session_id":"<session>","brief":"Ship whatever is on the board.","enabled":true}' \
  http://localhost:9527/api/v1/triggers
```

- `kind: cron` takes five fields (minute, hour, day of month, month, day of
  week) or a descriptor — `@hourly`, `@daily`, `@every 30m` (no seconds
  field; `@every` no shorter than a minute). Schedules tick in the **server's
  local time zone**, which `GET /api/v1/server` reports as `timezone`, unless
  the schedule names its own: `CRON_TZ=Asia/Shanghai 0 9 * * 1-5`. An enabled
  cron trigger reports its `next_fire_at`. A tick that came due while the
  process was down runs once at startup, however many were missed.
- `target: workflow` (`workflow_id`) starts a background execution for
  `session_id`. Scheduled and webhook starts wait at the session's task cap.
- `target: agent` (`agent_config_id`) sends the brief as the next turn of
  `session_id`, preceded by a `trigger_fired` note. Scheduled and webhook
  turns wait while a run is active or an approval is pending.
- `kind: webhook` fires on `POST /hooks/<trigger id>` (outside `/api/v1`, no
  token). The create response carries the `secret` **once** — the hub shows it
  in a box with a signing example; **Rotate secret** mints another and retires
  the old one at once. A delivery proves itself with two headers:

  ```bash
  TS=$(date +%s)
  BODY='{"event":"example"}'
  SIG=$(printf '%s.%s' "$TS" "$BODY" | openssl dgst -sha256 -hmac "$SECRET" | sed 's/^.* //')
  curl -X POST "$BASE/hooks/$TRIGGER_ID" -H "X-Timestamp: $TS" -H "X-Signature-256: $SIG" -d "$BODY"
  ```

  `X-Timestamp` is UNIX seconds and `X-Signature-256` hex HMAC-SHA256 of
  `timestamp + "." + body` under the secret. The answer is `201` with what the
  call started, or `202` when its session cannot take it yet; the window, the
  body cap, what is refused and when a resend is a replay are in
  [the wire surface](../reference/protocol.md#workflows--apiv1workflows).
- **Run now** (`POST /triggers/:id/fire`, with an optional `payload`) runs an
  enabled trigger by hand and is refused where a tick would wait. The payload
  or a webhook's body reaches the model after your brief, marked as data
  another system sent.
  Expand the row to see when the trigger last fired and why a start failed
  (`last_error`). Its **…** menu lets you edit, disable, enable or delete it.
  Disabling or changing its session, agent or workflow cancels queued work.
  See [delivery and upgrade behavior](../reference/protocol.md#workflows--apiv1workflows).
- What a trigger starts does not use the commands you trusted in that
  session: each run it starts asks again until that run's own cards say
  otherwise, and the next fire starts from nothing
  ([invariant 84](../explanation/workbench-invariants.md#triggers-and-automation)).

Deleting the session, the workflow or the agent a trigger fires deletes the
trigger with it.

## Watch it

- **Workflows → Runs** lists workflow executions across your sessions.
  The first page updates as work progresses. Use **Refresh runs** to
  refresh an older page.
  Click the workflow name to open its session with the execution in the
  Inspector. You can also open the link in a new browser tab or
  [bookmark the execution](../tutorial/workbench.md#bookmark-a-view).
- Open **Tasks** in the session header and select an execution. **Steps**
  shows the launch log, outcomes, any recorded failure or cancellation
  reason and the brief ([invariant 31](../explanation/workbench-invariants.md#tasks-and-workflows)).
  In a narrow panel the verdict, duration and token counts appear below
  each step. Use **Transcript** and **Trace** to inspect the child session.
  With a tab focused, use the arrow keys to switch views.
- For a tool, choose **Review** to open the pending call in **Transcript**.
  A step waiting on `pause_before` opens in **Steps**. A step with no extra
  input can also offer approval directly in the session.
  Choose **Reject with reason…** from the menu next to **Reject** to record a reason. Press Escape to cancel the entry.
- The square stop icon ends the execution and cancels the current step.
- Multiple failures share a notification above the composer. **View tasks**
  takes you to the first reported failure. Hover over a failed row or focus
  it for a preview. Select it to read the full message in **Steps** and
  choose **Copy error** to copy it.
- Choose **… → Dismiss workflow notification** in the execution details
  to hide that notification. A single failure also has a **×** above the
  composer. The execution stays in **Tasks**.
- To resume at the failed step in the same session, use the circular arrows
  (**Retry task**) on the row or **Retry** in the detail view. For a single
  failure, **Retry from here** also appears above the composer when space
  permits. The API offers
  [`POST /tasks/:id/retry`](../reference/protocol.md#workflows--apiv1workflows).
  Completed and cancelled executions cannot resume.
- To start over in a regular workbench session, open a finished workflow
  in **Tasks** and choose **… → Run again**. Confirm to start a new execution
  with the same brief. Earlier steps can write files, run commands or send
  messages again. IM sessions omit this action.
- An agent's **Enable retry** setting applies to individual model requests.
  A rate limit, server error or interrupted stream before output can trigger
  another attempt. A normal HTTP 400 ends the attempt immediately. Correct
  the cause before retrying the failed workflow.
- The trace panel labels the result's wake-up run by what started it
  (`▶ ship (you)`, `▶ ship (cron @daily)`).

## Let an agent write workflows

Edit your private agent under **Settings → Agents → Tools & access**.
Enable **Workbench management**. Choose **List** to find definitions,
**Read** to open an ID, and the specific changes you want to review.
**Edit** selects list and read for convenience. **Delete** is separate.
Select skills explicitly and use a provider you own or an eligible
administrator-managed shared provider.

In a new personal chat, supply the step agent IDs or allow the agent to
list eligible agents. Ask it to create a workflow. Check the graph, step
IDs, prompts, gates and budget before approving. Each proposal stands
alone. Rejecting a subsequent edit keeps an earlier successful creation.
Use the editor for published definitions. Deletion removes the reviewed
triggers and keeps existing execution snapshots.
See [management permissions](../reference/protocol.md#workbench-management).

### Upgrade and rollback

Startup removes `behavior.workflow_authoring` without issuing permissions.
Review old stop, approval and model tool-choice settings for `get_workflow`
and `save_workflow`. Resubmit interrupted authoring requests after manually
enrolling the agent. An obsolete sibling in the current interrupted
response cancels that pause. Historical calls alone do not cancel it.
The editor, REST definitions, `/workflow`, triggers and step approvals
continue to use their existing execution paths.

Before a downgrade, stop writes and back up the database. Resolve or cancel
management pauses and isolate protected conversations from older clients
and servers. Verify the old authoring flag stays off. Restore the matching
pre-upgrade database when an older binary cannot enforce those boundaries.
