# Workflows — the workbench

A workflow is a fixed, ordered sequence of steps run on one session: each step
names the agent that runs it and the prompt that starts its turn, so plan →
exec → verify can be three agents on three models. An execution is a
background task (`kind: "workflow"`) whose runs are the steps
([invariant 29](../explanation/workbench-invariants.md)). The refusal rules,
the verdict parsing and the row shapes are in
[the wire surface](../reference/protocol.md#workflows--apiv1workflows); this
page is the doing.

Each step sees earlier messages and tool results. When a step changes
models or providers, the workbench leaves incompatible reasoning out of
the request. The original transcript stays available for inspection.
See [workbench invariant 88](../explanation/workbench-invariants.md).

## Define one

Open **Workflows** at the bottom of the desktop sidebar or icon rail.
On a phone, open the session drawer and tap **Workflows** between **Search**
and **New**.

Choose **Definitions → New workflow**. Give it a name and description,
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
changes** at the bottom to apply edits. **Cancel** and the button back to
**Definitions** ask before discarding a changed draft. Restoring the
original values clears the prompt, including for checkboxes.

You can also create a workflow over the API.

```bash
curl -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{
    "name": "ship",
    "description": "Implement a change, test it, fix until green.",
    "steps": [
      {"name": "exec",  "agent_config_id": "<coder>",    "prompt": "Implement the brief."},
      {"name": "test",  "agent_config_id": "<tester>",   "prompt": "Run the tests and report.",
       "gate": {}, "on_success": "end", "on_failure": "fix"},
      {"name": "fix",   "agent_config_id": "<coder>",    "prompt": "Fix what the test step found.",
       "on_success": "test"},
      {"name": "deploy","agent_config_id": "<deployer>", "prompt": "Deploy.", "pause_before": true}
    ],
    "budget": {"max_steps": 12, "max_minutes": 30, "max_laps": 3}
  }' http://localhost:9527/api/v1/workflows
```

- `description` is required — it is what an agent matches a request against
  when `spawn_task` lists the workflows on offer.
- A step is an ordinary run on the execution's session: later steps read what
  earlier ones did, with no data plumbing between them.
- `on_success` / `on_failure` name a step or `end`; their empty defaults are
  the plain list. Naming an earlier step is how a sequence loops.
- `gate: {pass?, fail?}` makes a step's verdict choose the edge: end the
  output with `PASS` or `FAIL` (or the words you set), or answer in structured
  output; how a verdict is read, and what a missing one does, is in
  [the wire surface](../reference/protocol.md#workflows--apiv1workflows).
- `pause_before` holds the sequence until a person approves the step from the
  session that asked ([invariant 37](../explanation/workbench-invariants.md));
  rejecting cancels the execution.
- `compact_before` folds the transcript into a summary before the step runs,
  with the step's own agent's compaction settings.
- `budget` — `max_steps`, `max_tokens`, `max_minutes` (each `0` = no bound)
  and `max_laps` (`0` = 3); when each is checked is in
  [the wire surface](../reference/protocol.md#workflows--apiv1workflows).

Steps carry stable ids the server assigns, so inserting one above another
renumbers nothing a run in flight is naming. Editing a workflow never steers
an execution already running: each snapshots its definition.

## Run it from a session

Three ways, all the same start:

- **You**: type `/workflow ship <brief>` in the composer (typing `/` offers
  the commands; arrow keys walk them), or **Run** on the definition in the
  hub, into a session of your choice or a new one.
- **The model**: `spawn_task(workflow="ship", input=<brief>)` — the one tool
  that starts any background work; the workflow is a parameter, not a fifth
  tool. It asks after it with `task_status(task_id)`, which reports the step
  it is on (`progress: step 2/3 (verify)`).
- **The API**: `POST /workflows/:id/runs {session_id, input, workspace_id?}`.

The brief (`input`) leads the first step's turn and is what the sequence works
from — the execution runs off the session that asked
([invariant 30](../explanation/workbench-invariants.md)), so write what a
colleague picking up the job would need. A start nobody's run asked for
leaves a `workflow_started` note on the session; the result comes back as
a task notification, like any task's.

A step may use tools or hand off, but not spawn tasks or start another
workflow. A busy session, or one at its background-task cap
(`max_tasks_per_session`), refuses the start with `409`.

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
- `target: workflow` (`workflow_id`) starts an execution into `session_id`;
  `target: agent` (`agent_config_id`) sends the brief as a message of that
  session instead, run by that agent — the scheduled question, its reply
  the next turn, with a `trigger_fired` note before it. A turn that finds the
  session busy or paused on an approval waits, and starts once the run ends
  or the approval is answered or expires
  (`approval_ttl_minutes`, [runtime settings](../reference/configuration.md#runtime-settings)).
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
  ([invariant 84](../explanation/workbench-invariants.md)).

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
  reason and the brief ([invariant 31](../explanation/workbench-invariants.md)).
  In a narrow panel the verdict, duration and token counts appear below
  each step. Use **Transcript** and **Trace** to inspect the child session.
  With a tab focused, use the arrow keys to switch views.
- A step waiting on `pause_before` offers approval in the session and in
  **Tasks**. Choose **Reject with reason…** from the menu next to **Reject**
  to record a reason. Press Escape to cancel the entry.
- The square stop icon ends the execution and cancels the current step.
  On a failed workflow, **Dismiss workflow notification** (×) hides the
  notification above the composer. The execution stays in **Tasks**.
- Select **Error details** on the failed row to read the reason without
  starting another attempt. In **Steps**, short errors appear inline.
  Select **Error details** to expand a longer diagnostic.
- To resume at the failed step in the same session, use the circular arrows
  (**Retry task**) on the row, **Retry** in the detail view or **Retry from
  here** above the composer. The model can use `task_retry`. The API offers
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

Workflow authoring is off by default. Open the agent in **Settings → Agents**.
Under **Tools & access**, turn on **Author workflows from a session**.
The agent can then use two tools in a session.

- `get_workflow(name)` reads a definition.
- `save_workflow({name, description, steps: [{name, agent, prompt, gate,
  gate_pass, gate_fail, pause_before, compact_before, on_success,
  on_failure}], budget})` creates or updates one — agents and edges by NAME,
  never by id; the tool's description lists the agents on offer.

Every save is **approved first** — the approval card in the session is the
review, the definition drawn as in the hub and, on an update, diffed against
the stored one line by line
([invariant 39](../explanation/workbench-invariants.md)). Saving under an
existing name replaces that definition, and a saved workflow can be started in
the same turn. Who may save under which name is
[Authorization](../reference/protocol.md#authorization).
