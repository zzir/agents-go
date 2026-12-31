# Running the workbench

Run `agents-server` locally, connect a model and inspect your first
conversation. You can [add a sandbox](#give-it-a-sandbox) later for file
access and shell commands. For a shared server, see
[deployment](../howto/workbench-deploy.md) and
[authentication](../howto/workbench-auth.md).

## Get a binary

Download the archive for your OS and CPU from the
[Releases](https://github.com/zzir/agents-go/releases) page and extract it;
the `agents-server` binary is at the top level.

```bash
./agents-server
```

Open `http://127.0.0.1:9527` and enter the **Auth token** printed at
startup. If you configured a token yourself, use that value. The workbench
asks for a model provider's API key only after you sign in.
By default, the server keeps its SQLite database in `data.db` in the
current directory. See [configuration](../reference/configuration.md)
to change the address, port or database.

> **macOS.** Gatekeeper refuses the unsigned binary;
> `xattr -d com.apple.quarantine ./agents-server` clears it.

### Build from source

If you downloaded the binary, [skip to setup](#add-a-provider-and-an-agent).
From the repository root, use Go 1.27, Node.js 22 and npm to build the
frontend and embed it in the server.

```bash
cd cmd/agents-server
make build          # Build the SPA, then embed it in the Go binary.
./agents-server
```

The development loop — a Vite dev server proxied to a running backend, and
what CI runs — is in [`cmd/agents-server/README.md`](../../cmd/agents-server/README.md).

## Add a provider and an agent

If a chat agent is available, [start a conversation](#start-a-conversation).
Otherwise, choose **Connect a model**. **Finish connecting** lets you repair
a private connection with a missing key or sign-in. When a chat connection
already has credentials, **Create an agent** takes you straight to step 2.

1. Keep or edit the suggested connection name and choose **Backend**.
   - **OpenAI** accepts an API key or **ChatGPT sign-in** for Responses.
     With an API key you can also use [decision models](#try-a-native-decision-model).
     Open **Custom endpoint** to use your own API root.
   - **Chat Completions** uses an API key. For another service, enter its
     **Base URL** without `/chat/completions`. For example, use
     `https://api.deepseek.com` and a DeepSeek key for `deepseek-flash`.

   Use HTTPS for remote endpoints. HTTP works for `localhost` or a loopback
   IP on the server. Choose **Create provider** or **Save changes** and
   finish signing in if prompted. **Show all provider settings** also
   offers backends for [decision agents](#try-a-native-decision-model).
2. Check the private agent's name and provider. Setup selects the connection
   you just saved or the only eligible one. Choose a model or type its ID.
   For ChatGPT sign-in or a gateway without `/models`, enter the ID manually.
   If listing fails, **Retry** keeps the typed ID. Check **Approval mode**.
   The default **Never ask** lets tools run automatically unless a tool
   requires approval. Choose **Show all agent settings** to configure tools,
   an avatar or instructions. **Create and open chat** selects this agent.
   The first message creates the session.

To manage either step later, open **Settings → Agent configuration**.
In **Model connections**, select **New provider** or reopen an existing one.
**Test provider → Test connection** checks the model list or sign-in status.
A successful check does not guarantee a reply. Choose **… → New agent** on
a provider's row or **Agents → New agent**. **Create agent** returns to the
list. Select a shortened description, model or provider on the card to
preview the full text. Select the agent's name to edit it or view its
read-only details. For a shared agent, use **… → Make a copy** on the card
or **Make a private copy** in its read-only details. Save the copy to keep it.

**Tools & access** controls what the agent can use. To delegate work,
enable [**Spawn subagents & background tasks**](../howto/workflows.md#run-it-from-a-session).
**Model settings** includes **Reasoning effort**, **Service tier** where
supported and **Model parameters**. **Retries, guardrails & output** also
contains fallback models. Workbench runs have no turn limit by default.
To set one, enter a positive number in
**History & run limits → Run limits & tool behavior → Max turns**.
Leave it blank or enter `0` to remove the limit.

If an existing provider shows **Unsupported**, follow the
[provider migration steps](../reference/protocol.md#providers--apiv1providers).

## Start a conversation

Use the composer after setup or choose **New** in the sidebar. Check the
selected agent at the bottom left. Open the picker to read a shortened name in full.
Use **+** beside it to add [images](../howto/attachments.md) or choose a
workspace when available. Type a message and press Enter or select **Send**
on the right. The composer shows **Sending…** while it waits for confirmation.
If the send fails, the text and images reappear. The first message creates the
session in the [sidebar](#find-a-conversation). Automatic chat titles use
letters, numbers and spaces. You can still rename a chat yourself.

Long messages you send show a preview. Choose **Show more** to read the
full message or **Show less** to collapse it. **Copy** includes hidden lines.

The transcript shows what the agent is doing while it works. Expand a
step count to review tool calls and handoffs. You can collapse earlier
steps while a tool runs or waits for approval. A tool error can appear
here even if the agent recovered and answered.

Thinking starts hidden. In an expanded group, **Show thinking** reveals
all its thinking in order between the steps. **Hide thinking** leaves
the tools open. If only thinking can be expanded, use the heading itself.
Successful calls under 100 ms omit the duration. Short failures show milliseconds.

Expand a tool to see its inputs and output together. Each text row has its
own copy button. Expand **Arguments** to read long inputs, or choose
**Copy arguments** to copy them while folded. Commands awaiting approval
stay visible in full. Short commands, JSON and recognized source files use
syntax highlighting. Short confirmations appear below the checklist,
memory change or workflow definition.

For a delegated task or background command, the launch response is visible
until a task result arrives. Then expand **Launch receipt** to review the
original response. **Inspect task** opens the task details when available.

A running tool shows its latest lines. Choose **Show earlier output** to
read a snapshot while the tool continues. **Resume live** returns to the
latest lines. Once the tool finishes, **View result** switches from the
snapshot to its final result.
Long results show the beginning and end. Expand the middle in place or
use **Copy output** to copy all the text in the current result or snapshot,
including hidden lines. The tool itself may have omitted some output.

Use **Copy** below a reply to copy the answer or **Copy code** beside a
code block for just that block. For a Mermaid diagram, choose **Show code**
to see the source. Select the preview or **View full-size diagram** to
read it at its original size. Press Escape or choose **Close diagram** to return.

In a finished reply, plain text cells longer than five lines show the first
three. Choose **Show more** to read the whole cell or **Show less** to fold it.
Scroll wide tables sideways or choose **Expand table** for a larger view
with the header and first column pinned. Escape returns to the original table.

**Regenerate** answers the same message
again on a new branch. The ◀ 1 / 2 ▶ switcher moves between attempts.
Other windows follow the selected attempt when you view the chat there.
If the attempt fails to load, choose **Retry**. Your draft stays in the
composer and sending resumes when the conversation loads.

Choose **… → Fork** below a reply to continue in another session. In a
regular chat, forks and retries share the workspace files. **Fork privately**
on a Slack thread drops the Slack connection and the workspace binding.

If a run fails, use **Retry** beside the summary when available. It starts
another attempt. Expand **Error details** to read the original message
and choose **View trace** if the run was recorded.

Long sessions open at the latest turn. Scroll to the top and choose
**Load earlier messages** to read more without losing your place. A
branch switch or compaction can require the complete conversation.

## Inspect a run

Under a recorded reply, choose **… → Trace** to inspect the run.
Choose **… → Replay** to edit and compare its last model call.
Only **Run** inside Replay contacts the model.
**Regenerate** reruns the turn and can execute tools again. **Fork** starts
a separate conversation from the selected branch.

You can also use the Inspector buttons in the session header. On a phone, open the
**Inspector** menu (stack icon) for the same views. The count on the
button includes tasks waiting for input and undismissed workflow failures.

- **Tasks** shows active work first, followed by failed, completed and
  cancelled work. Choose **View result** to read a reported summary in
  the list. A failed row shows a short preview.
  Open the row to read the full error and choose **Copy error**. The
  circular arrows retry the task separately. Open a task to review
  its transcript and trace or
  [inspect workflow steps](../howto/workflows.md#watch-it).
- **Traces** shows token and span counts for each exchange. A **+** after
  the count means more runs are available. Choose **Load earlier traces**
  above the list. Open a run and choose **Jump to message** to bring its
  question into view, including questions on earlier pages. The duration
  covers the first start through the last end of its recorded finished spans.
  **Failed** marks a failed run. **Span error** flags a failed call in
  an exchange that can still succeed.
  Select a question to compare model calls, tools and handoffs on the
  waterfall. Each row shows the span name, timing bar and duration.
  Hover over a failed span or focus it to preview the error. Click,
  tap or press Enter or Space to expand the row and copy the message.
  Expand a model call to see the model, request and response. The figures
  above the request show time to first token (**TTFT**), cache reads and
  writes, and reasoning tokens when reported. Expand **Identifiers** to
  read or copy request, previous response and conversation IDs.
  Select **Replay generation** to [try the call again](#replay-a-model-call).
- **Context** separates the last measured input from estimates for the
  next request and its composition. Expand groups to inspect the sources.
  Memory rows show the scope, what was loaded and any omitted files.
  Tool counts appear below the name of each source that reported them.
  Percentages cover known sources only. An unavailable tool source makes
  the next estimate unknown. The tick is an approximate compaction point.
  Without a declared window, the bar tracks progress toward the threshold.
  Expand **Session usage** to see totals and changes across calls.
  Use the icon beside **Last request** or **Context usage** to
  [compact or reset context](../reference/protocol.md#session-compaction).

Drag the Inspector's left edge or focus it and use the arrow keys.
Double-click the edge to restore the 440px default. The Inspector overlays
the conversation on phones and when there is too little room beside it.
Select a detail's ID to read it in full. The back arrow restores your
place in the list. Press Escape inside the Inspector to close it and
return focus to the opening control.
Choosing **Retry** after a load error reads the data again and leaves
task execution unchanged.

## Configure System Agents

As an administrator, open **Server settings → System Agents**. The summary
counts enabled tasks, including defaults. Under **Session management** or
**Review**, select and save a model for each task. Choose **Use default**
to follow the server default. A named agent and its provider must
both be global and owned by active administrators. Check that the provider
can receive the conversation data for this task. System tasks use the
primary model with their own instructions, without the agent's tools,
memory or fallbacks.

| Task | Try it |
|---|---|
| Session title | Leave **Use default (current agent)** selected or choose a shared model. Send a first message to an unnamed chat. |
| Session summary | Choose a model. In an idle personal chat, select **Context → Session summary → Summarize**. This leaves the conversation history intact. |
| Guardrail reviewer | Choose a shared model, create a **Model** guardrail and enter a policy. Select its stages and enable it in the agent’s **Guardrails & output** section. [Check failure behavior](../reference/protocol.md#guardrails--apiv1guardrails) before using it in production. |
| Command reviewer | Choose a shared model. In the agent editor, select **Approval mode → Ask before changes**, then **Command review → Advise**. Inspect the suggestion on a command approval card before considering [Limited auto](../reference/protocol.md#command-review). |
| Memory curator | Choose a shared model and [review session notes or personal preferences](../howto/workbench-memory.md#review-session-notes). |

[Evaluate titles, summaries and session notes](../howto/generation-evaluation.md)
with synthetic conversations before choosing a shared model.

Only title generation starts enabled. Select **Off** or **Keep off** to disable a task.
Remove active model guardrails from agents before disabling their reviewer
if you want those runs to continue.

**Limited auto** is available for a general command reviewer with **Ask
before changes** and no separate approval rule for `exec_command`. A
decision agent can advise on pending commands but cannot approve them.

### Try a native decision model

1. In **Model connections**, choose **OpenAI** or **System One** and save an API key.
   OpenAI uses `https://api.openai.com/v1` for decisions if the URL is blank.
   For System One, enter the HTTPS API root without `/systemone`.
   Reopen the provider and choose **Test provider → Test decision** if you
   want to send one billable synthetic request.
2. On the provider's row, choose **… → New decision agent**. You can also
   open the arrow beside **New agent** in **Agents** and select **New decision
   agent**, then choose a provider. Check the suggested model ID for OpenAI
   or a recognized Bailian or Jev host. Enter the ID manually for other hosts.
   Name and create the agent. As an administrator, choose **Make global**
   on the provider first and then on the agent.
3. In **Server settings → System Agents**, open **Usage and model comparison**.
   Choose one or two reviewers and run the test. It sends five
   synthetic examples per reviewer. Compare errors as well as latency and
   token usage. A dash means a missing measurement. Use **Refresh** under
   either reviewer to update its live usage without running another test.
   Live usage excludes tests.
4. Select the agent for **Guardrail reviewer** or **Command reviewer** and
   save that setting. [Native reviews](../reference/protocol.md#decision-agents)
   always leave pending commands for human approval, even in Limited auto.

For a larger comparison, [run the review corpus](../howto/review-evaluation.md)
from the server module with 194 cases or 254 including command intent tests.

| Service | Backend | Base URL | Example model |
|---|---|---|---|
| [OpenAI](https://developers.openai.com/api/docs/guides/decisions) | OpenAI | Leave blank for the official endpoint | `gpt-6-luna` |
| [TypeSafe Jev](https://api.typesafe.ai/openapi.json) | System One | `https://api.typesafe.ai/v1` | `jev-1.16.0` |
| [Bailian](https://help.aliyun.com/zh/model-studio/decision-model-api) | System One | `https://WORKSPACE.cn-beijing.maas.aliyuncs.com/compatible-mode/v1` (replace `WORKSPACE` and check region) | `decision-model` |

## Steer a run

Press Shift+Enter for a new line. After scrolling up, use **Jump to latest**
to return to the live reply. **Stop now** cancels the run immediately.
Shift-click it or choose **Stop after turn** in the run menu to
finish the current turn first.

Type `/` at the start of a personal chat message to list commands and
skills. Type part of a name to filter the menu. Choose a row with the
arrow keys and Tab or Enter, then add your request. For example, if the
agent has a `code-review` skill, send `/code-review Check this diff`.
The normal approval rules apply to reading the skill. You can also start
a [workflow](#automate-it) with `/workflow`.

Use `/new_skill` on its own to open a blank template. To draft a skill
from recent messages, send a description such as
`/new_skill Turn our release checklist into a reusable skill`.
Review the generated `SKILL.md`, edit it and choose **Create private skill**.
Cancel to keep your request in the composer. If your agent has a limited
skill selection, enable the new skill in its settings.

While the agent is working, the empty composer shows **Queue after this
step**. Press Enter or use the send button to let the agent
read your message after its current step and change course.
Use the arrow on the send button and choose **Send after run** to queue
just this message for the end of the run. A queued message waits above the box
until it is read, and comes back into the box if the run ends first. It joins
the run that read it rather than starting one, so **Traces** keeps one row
for the exchange, with a *Queued input* row where the run picked it up.

## Jump to a session or resource

Press **⌘K** on macOS or **Ctrl+K** on Windows and Linux to open the
**Command palette**. You can also click the shortcut beside your name in
the expanded sidebar or tap the search icon in the phone header.
Type a name, use the arrow keys to highlight a result and press Enter.
Escape closes the palette. Press **?** outside text fields, menus, dialogs
and the terminal for keyboard shortcuts.

The palette opens with recent items and **Go to** shortcuts. Type in
**All** to search across categories and preview up to five matches each.
Choose a category to load only its results. **Sessions** searches titles
and first messages. Selecting an
agent or workspace applies it to the new session draft and keeps your
text. Selecting a workflow opens **Run workflow** for confirmation.
Selecting a provider, skill, MCP server or sandbox opens its Settings
list with the name filled in.

This browser remembers up to five recently used session, agent,
workspace and workflow IDs per account. The palette shows names from
the current lists. Search for a session by name if it is no longer
on the first page.

## Find a conversation

The blue bar marks the open session. A ring beside a title means the
agent is running. An amber alert means it needs your approval. A clock
means the agent is waiting for the requester in Slack.

Each title stays on one line. Hover over it or focus it with the keyboard
to see the full title, the IM source and the run status when available.
This is where you can check for a failed run or tell matching titles apart.

Open **…** to pin, rename, fork or delete a session. On a phone, open the
sidebar and tap **…** beside any title without switching conversations.
Tap **Close sidebar** at the top left to return to the open conversation.

Open **All sessions** to show only **Chat sessions** or **IM sessions**.
On a phone, the button reads **All**, **Chat** or **IM**. **Search**
matches titles and first messages within that choice. For IM you can also
search by [assistant, channel or DM partner](../howto/workbench-im-slack.md#manage-conversations-and-delivery).
Pinned matches appear first. If only pinned sessions match, the list omits
**Recents**. Press Escape to close search.

Switching lists leaves the open conversation and any running work alone.
This browser remembers each user's choice. **New** switches an IM-only
list to Chat. Opening a thread from IM management switches a Chat-only
list to IM.

On desktop, choose **Collapse sidebar** at the top left or drag the edge
past its minimum width to switch to an icon rail. An amber dot on
**Expand sidebar** means a session needs approval, even outside your filter.
Choose **Expand sidebar** to restore your list or **Search** to start typing
immediately. **New** stays at the top.

Open your account menu to choose **Workflows** or **IM**. The menu highlights
the current destination. On a phone, tap your avatar at the top right.
On desktop, click your name or avatar at the bottom of the sidebar.
The collapsed sidebar keeps both shortcuts above the avatar.

When IM needs attention, the phone avatar shows the count or a **!** if
the status is unavailable. The expanded desktop sidebar shows a red dot.
Open the menu to see the count beside **IM**.

In Workflows, IM and Settings lists, use the **×** in the search field or
press Escape there to clear a query. **Clear filters** also resets the
filters on the IM list. If a refresh fails, the previous rows stay visible.
Choose **Retry** above them to try again.

## Replay a model call

Open **Replay generation** from a trace to see the recorded request beside
the original response. Edit **System instructions** or switch **Input items**
to **JSON** to change the conversation. The toolbar shows the model to use.
Choosing another agent loads its model and model settings.

Open **Options** to adjust reasoning effort, the output token limit and
which tool definitions to include. **Advanced** shows any recorded
temperature and Top P values. Expand it to edit them or the model settings
JSON. Leave the JSON blank to use the agent's settings or enter `{}` to clear
them for this call.

Choose **Review changes** to compare the draft with the original request
and read the original input. Return to **Edit** to keep working. Reviewing
the draft does not send a request.

Choose **Run** to [make one model call](../reference/protocol.md#playground--apiv1playground).
Tools never execute and the session stays unchanged. **Replay** shows the
latest result. When the original output was recorded, choose **Diff** to
compare the selected attempt's submitted request and response with
**Original**. Input and output token changes appear when both calls reported
the counts. When multiple baselines are available, choose **Compare with**
to compare attempts. Editing the draft leaves earlier attempts unchanged.

Missing request data or an unavailable attachment can block **Run**.
Reload the trace if its live update was clipped. You can read a partial
**Original**, but only a complete response serves as a baseline. If the
request is intact, you can still compare two successful attempts.

On desktop, the button beside Close expands or restores the dialog without
interrupting the call. On phones the dialog opens full screen and **Run**
switches from **Request** to **Response**.

## Give it a sandbox

To give the agent the built-in file and command tools, create a sandbox
and bind a workspace to the session.

1. As an admin, open **Settings → Resources → Sandboxes → New sandbox**
   and name the sandbox.
   For Docker, choose an image and leave **Daemon address** blank to run
   locally. Enter `ssh://user@host` for a remote daemon and expand
   **SSH authentication** to configure access. For an E2B-compatible service,
   enter a template ID and API key. Use **Service connection** for a custom
   endpoint. To describe the environment, open **Agent instructions** and
   write a prompt or choose **Insert working agreement** for a starting point.
   Each card shows the image or template above the connection and runtime
   details. Search for a policy such as **No network** or a host key
   warning to narrow the list. Select a shortened value to preview the full text.
   Select the sandbox name to edit it or choose
   **… → Test sandbox** on its card to run a health check.
2. In a session, choose **+ → Workspace → New workspace…** in the composer
   to create a working tree on that sandbox, mounted at `/workspace`.
   The first run binds the session to it for good.

The agent can inspect the workspace with `exec_command` and edit files with
`apply_patch`.
Set **Approval mode** to **Ask before changes** to review patches and commands,
or **Always ask** to review reads too. Both modes keep the dedicated read tools
available. Under **Never ask**, use **Require approval for specific
tools** to add [exceptions](../reference/protocol.md#sandboxes--apiv1sandboxes).
Workflow saves and proposed changes to agent or personal
[memory](../howto/workbench-memory.md) still require approval.

For a background tool, choose **Review** to read the pending call in the
task transcript. Check the command, arguments or diff before deciding.
For a command, choose **Approve once** or expand **Trust for this session**
to grant access for that command or all commands when allowed. **Reject** sends the model your reason.
With the card focused, `y` approves and `n` opens the reason box.
Sending a new chat message abandons the paused run. Each tab's title
counts sessions awaiting approval. Enable **Desktop notifications** in
the account menu for background alerts.

Open the workspace menu in the top bar for **Terminal panel**,
**Environment…**, **Export as tar…** and **Start sandbox** or **Stop sandbox**.
Stopping ends background commands and preserves the working tree.
Docker also offers **Rebuild container**. Once an E2B-compatible sandbox
exists, **Public URL…** shows how to reach a port.

### Use the terminal panel

Choose **New terminal** (+) to open a shell in a workspace. When several
shells share a workspace, the tabs show numbers such as **#2**. Hover or
focus a tab to see its sandbox. Use the arrow keys, Home or End on a tab to
switch shells. On a phone, tap the workspace name to pick from the list.
Select terminal output and choose **Quote in chat** to insert a code block
into your draft.

The down arrow collapses the panel to its tabs. The up arrow restores
its height. You can also drag the top edge or use the up and down arrow
keys on the resize handle. **More terminal actions** → **Hide terminal
panel** hides the entire panel. Both collapsing and hiding keep shells
running. Reopen the panel from the workspace menu.

**Restart terminal** replaces the selected shell. **Close terminal** or
the × on a tab ends that shell. Both ask for confirmation while the shell
is live. Closing the browser tab ends all its shells.

## The rest of the hub

On desktop, select **Expand settings** beside **Close** to fill the window.
**Restore settings** returns to the usual size. Both keep the current tab
and any drafts. Reopening starts at the usual size. Narrow screens already
use the full window. Choose **All settings** to return to the directory.
Reloading now opens the directory over the same view.

Switches apply immediately. For example, you can enable an MCP server
from the list. In the editor, check **Enabled** and choose **Save changes**
to apply it with the other fields. Checkboxes in new resources take effect
on creation. Closing Settings checks every open draft, including other tabs.
Reverting all edits clears the discard prompt.

In Agents, Model connections, MCP servers, Skills, Sandboxes and Guardrails, use the
search box to find a resource. Select its name to edit it or view its
read-only details. Choose **Back** to return from a read-only view.
**Agents** and **Sandboxes** show all matching cards and a count.
Each agent card shows its model and provider. **Guardrails** lists all
matching rows, with stages and mode below each name on narrow screens.
Expand a built-in guardrail to read its description.

- **Preferences** shows your profile. In OAuth mode, choose **New token**
  under **Personal access tokens** to create one.
  Under **This browser**, pick a theme for each mode, enable high contrast
  or switch on desktop notifications. You can also toggle notifications
  from the account menu.
- **Resources** holds **MCP servers**, **Skills**, **Sandboxes**, **Memory**
  and **Guardrails**. In **Skills**, choose **New skill** to write a `SKILL.md`
  document. To import skills, open the arrow next to **New skill** and choose
  **Import from GitHub…**. In **Memory**, the file tree and document share
  the same space in narrow panels. Choose **Files** to return to the tree.
- Admins use **Administration → Server settings** to configure shared
  instructions, privacy and tracing,
  [IM policies](../howto/workbench-im-slack.md#pause-automatic-replies-and-schedules),
  run limits and [image uploads](../howto/attachments.md). Enabling
  **Trace sensitive data** or **Log sensitive data** asks for confirmation
  because it affects all users. Members can open **Server settings**
  directly to review the active policies.

In [team mode](../howto/workbench-auth.md), admins can open **Show: Mine**
beside the search box and select **All** to include other members' rows.
**Administration** also contains Members, Manage sessions, Manage workspaces,
Manage workflows and Audit logs. On narrow screens, expand a row in the first four sections
or in **Personal access tokens** to see its other fields. The **…** menu
stays beside the summary. **Audit logs** pairs each event with its actor
and time.

## Automate it

Open **Workflows** from the [account menu or icon rail](#find-a-conversation).
In **Workflow**, choose **New workflow** to put together a sequence of steps.
Start it with **Run** or type
`/workflow <name> <brief>` in a session. **Triggers** lets you start it on a
schedule or from a signed webhook. In **Runs**, click the workflow name to
follow its steps in the session.

In **IM → Agents**, [create a private IM agent](../howto/workbench-im-slack.md#create-and-share-an-im-agent)
or duplicate a global one. Admins connect Slack apps on the same page
and use **Scheduled** for messages and follow-ups.

In **Workflows** and **IM**, switching tabs keeps full-page drafts. Closing
an edited dialog, opening a session or leaving the hub asks before
discarding unsaved changes.
[Workflows](../howto/workflows.md) walks it end to end.

## Bookmark a view

Open a task or trace and copy the address from the browser. The part
starting with `#` identifies the view. Selecting **Workflows** or
**IM** again takes you back to the first tab of that hub.

| View | Address fragment |
|---|---|
| Workflows → Workflow, Triggers, Runs | `#/workflows`, `#/workflows/triggers`, `#/workflows/runs` |
| IM → Agents | `#/im` |
| IM → Scheduled (admins) | `#/im/scheduled` |
| Conversation | `#/session/:id` |
| Tasks list and task details | `#/session/:id/tasks`, `#/session/:id/tasks/:taskId` |
| Traces list and run details | `#/session/:id/traces`, `#/session/:id/traces/:runId` |
| Context | `#/session/:id/context` |

Open **Settings** over any view in the table to include it in the bookmark.
For example, `#/workflows?settings=agents` opens **Agents** over
**Workflow**. To open **Agents** without a session or hub, use
`#/?settings=agents`. An unrecognized path opens the empty view and
ignores any Settings parameter.

On a phone, **All settings** changes the ending to `?settings`. Reloading
that link opens the directory on a phone and **Preferences** on desktop.
Use `?settings=account` to go straight to **Preferences** on either screen.
The link to **Model connections** still uses `?settings=providers`. If the
section in a link is unavailable, Settings explains why and opens **Preferences**.
