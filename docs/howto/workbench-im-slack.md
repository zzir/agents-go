# Connecting Slack to the workbench

Use one internal Slack app per IM agent. You need permission to install apps
in the target workspace and an administrator account in the workbench.
The administrator who creates a connection can see its conversations,
including DMs, and its location memory. Tell members who that is and how to
request deletion.

## Install the Slack app

Open **IM** using the two speech bubbles to the right of **Workflows** at
the bottom of the desktop sidebar. On the collapsed rail, **IM** sits
below **Workflows**. On a phone, look in the top bar. The badge counts
disconnected agents, pending approvals and deliveries to verify, even
when the list shows only Chat.

1. Open **IM → Agents → New agent**. Enter a name (up to 35 characters) and a
   description (up to 300). Select any required file options before choosing
   **Generate manifest → Copy JSON**. Both options start off.
2. Open [Your Apps](https://api.slack.com/apps), choose **Create New App →
   From a manifest**, select the intended workspace, paste the JSON and review
   the requested permissions. If Slack rejects the generated username, adjust
   the bot display name. Switching an existing app from `assistant_view` to
   `agent_view` is [irreversible](https://docs.slack.dev/reference/app-manifest/).
3. Install the app to the workspace. Copy the **Bot User OAuth Token**
   (`xoxb-…`) from **OAuth & Permissions** into **Bot token** in the workbench.
   Under **Basic Information → App-Level Tokens**, generate a token with
   `connections:write` and paste it into **App-level token** (`xapp-…`).
   Keep both tokens out of messages, logs and manifests.
4. Invite the bot to each internal channel you want to use. Start with a
   private test channel and one listed member. Leave **Enable connection**
   unchecked and choose **Create IM agent** to save a draft.

Search **Agents** by name and select the Slack agent to edit it. The
**Agents** and **Scheduled** lists switch from tables to compact rows as
the pane narrows. You can [bookmark either tab](../tutorial/workbench.md#bookmark-a-view).
If IM connections fail to load, choose **Retry** on the current tab.
A failed refresh keeps the last loaded data and any open draft.

Checkboxes in the editor take effect when you create the item or choose
**Save changes**. **Cancel** and the button back to the list
ask before discarding changes.

[Socket Mode](https://docs.slack.dev/apis/events-api/using-socket-mode/)
uses outbound HTTPS and WebSocket connections. Allow them through your
[proxy](workbench-deploy.md#outbound-proxy). Slack needs no inbound webhook
URL. Configure `AGENTS_SECRET_KEY` or `--secret-key-file` before saving to
encrypt the tokens at rest. Without a key the database stores them in plain
text. The workbench masks configured tokens in either mode.

## Check the installation

After you select an agent and enable the connection, refresh **IM**. Wait for
**Connected**. Select the agent name, then **Installation details** to
check or copy the workspace, app and bot user IDs. To rotate a token, open
**Manage credentials**. Replace only the token you want to rotate and save.
Use a new connection for a different Slack workspace or bot. Saving an
existing connection invalidates the previous configuration version. Finish
or resolve outstanding work first. Even a description edit can interrupt
work in progress. Saving changes skips pending one-time follow-ups. Create
them again from their original threads after the connection is ready.

- Send a DM from an allowed member. To continue, reply in the same thread.
  Each new top-level message starts another topic. Look for the privacy
  notice before the first answer. If a schedule starts the DM, its opening
  message includes the notice. A silent run sends nothing.
- Mention the bot in the test channel. Mention it again on every follow-up.
  Other messages in that thread can be included as context. Every channel
  member can see replies and approval notices. Attachments stay unread by
  default. Explain the image policy to members before turning on image reading.
- Try stopping a long task. Slack shows a native stop control while processing
  when [agent sessions](https://docs.slack.dev/ai/agent-sessions/) are available
  and the app subscribes to `agent_session_stopped`. Check the thread for a
  fallback button if native status is unavailable. Queued public work and
  outgoing replies can keep a thread processing. A suspended thread may
  need an approval or a delivery check in the workbench.

## Send a long answer as a file

Under **Slack connection**, select **Send long replies as files** for
the intended bot and save. Include `files:write` in its Bot Token Scopes and
[reinstall the app](https://docs.slack.dev/app-management/distribution/)
to grant the new scope. Reconnect and check the permission label. Clearing
the checkbox leaves the installed Slack grant in place.

An ordinary DM or channel mention still receives up to four messages.
If splitting would cut off the answer, the bot can share the **entire**
answer as a Markdown file up to 1 MiB with a short preview. Everyone in
the conversation can read it. Scheduled results, relay requests, approvals
and errors continue to use text. In **Deliveries**, look for **Text fallback**
and its reason if file replies are off, the reply exceeds the limit, the
grant is missing or an upload fails before sharing.

If the share is uncertain, inspect the original thread. Enter the Slack
timestamp of the file share and select **Mark as posted**. The workbench
checks the sending bot, file ID and thread against Slack history. A matching
filename or another member sharing the file is insufficient. An uncertain
share cannot be resent. Use **Abandon** to close it without confirmation.

## Read a Slack image

1. Choose a primary model with image support. In the agent's **Behavior**
   settings, enable **Accept image input**.
2. Add `files:read` to the bot's Slack scopes and reinstall it in the
   intended workspace. Under **Slack connection**, select **Read images**.
   Check the model, provider and permission label. File uploads and image
   reading have independent permissions and checkboxes.
3. Select **Verify the image model on save**. Saving sends a generated
   color test to the primary provider, which may charge for the request.
   The model must correctly identify the colors. After changing the
   primary model or editing its provider, review the target and verify
   it again before relying on image reading.
4. As an allowed member, attach **1–4 static JPEG or PNG images** to
   one DM or internal channel mention. Ask the agent to compare the first
   and second images, for example. The model receives them in the order
   Slack lists them in that message. Check **Sources and deliveries** for
   the result. Verification checks a single image. Try a pair of distinct
   images to confirm that your model can compare them.

Each image can be up to 5 MiB, 12 megapixels and 8,000 pixels per side.
The group must fit within 12 MiB both before and after re-encoding. If any
file fails validation, the workbench sends no images from that message.
Remove other file types or split a large group into smaller messages.
Each message is a separate request.

In a DM, the workbench waits for a confirmed privacy notice covering the
current provider before sending the image. If you enabled images in an
existing DM or changed the provider, the next image can trigger a fresh
notice. Check **IM → Agents → Verify** if the notice is still unconfirmed.

The provider may retain the images. Extracted text can appear in channel
replies, history and memory. Avoid sensitive screenshots. The workbench
re-encodes the images in memory for this run and sends them only to the
verified primary model. It skips links, bot uploads, files from other
people and historical images. It never puts Slack images in the public
attachment bucket. Attach the images again for a later question.

After an approval pause the workbench checks the original message,
file order, each upload, access and model again. If a check fails, review
any earlier side effects before retrying. If the connection lacks image
access, send a text description instead.

## Diagnose a connection

| Symptom | What to check |
| --- | --- |
| `invalid_auth`, `account_inactive` or `link_disabled` | Check installation, revocation and Socket Mode settings. Update and save the connection after fixing them. |
| `app_identity_mismatch` | Both tokens must come from the same app. Check the bot's [app ID](https://docs.slack.dev/reference/methods/bots.info/) against the app that issued the app-level token. |
| `installation_or_access_mismatch` | Check the previously verified identity, whether another connection already uses it, and whether the owner and selected agent are still eligible. |
| Connected but silent | Check the Slack member ID, the allowlist, channel membership and event subscriptions. Use a bot-only installation. The connector requires the event's [authorization](https://docs.slack.dev/apis/events-api/) to identify the installed bot. |
| Missing permissions or history | Compare the installed scopes with the generated manifest, then reinstall after changes. DM verification uses [`im:read`](https://docs.slack.dev/reference/methods/conversations.info/). Thread history uses [`conversations.replies`](https://docs.slack.dev/reference/methods/conversations.replies/). |

## Add Slack approvers

In **IM → Agents**, select the agent name. Under **Approver member IDs**, enter the Slack IDs of the people
who can review requests in this app's conversations. They need access to the
original conversation. In a DM this list allows only the participant
to decide in their own thread. Manage permission to ask questions separately under **Who can ask**.
Paste one or more IDs separated by spaces, commas or newlines. Remove any
unwanted IDs and select **Save changes**.

Keep **Interactivity** enabled in the Slack app. Test with a harmless tool
request that needs approval. The card in the thread offers **Approve** and
**Reject** for one call. Verify the action before approving it. If the public
summary gives too little detail, ask the workbench owner to review it in
the session. Sensitive proposals can require workbench review. Once the
decision is recorded or expires, the old buttons lose their authority.
Look for **Approval expired** in **Sources and deliveries** if the review
window closed before anyone acted.

### Send private requests to a designated reviewer

Under **Permissions → DM approver member ID**, enter one full member's
Slack ID and save. Leave it blank to disable notifications. This setting
is independent of both lists above. The app needs `im:write` to open the
reviewer's DM. Tell members who will review private requests.

When another member asks in a DM and a tool pauses for approval, the
reviewer receives a separate card showing the requester and a fixed
description of the operation. The original question, arguments, attachments
and results stay out of the notification. For a sensitive proposal the
card directs the owner to the workbench. Configure `--base-url` to include
a session link. Opening it still requires the owner's workbench access.

For eligible actions, choose **Approve** or **Reject** in the reviewer's
DM or review the same request in the workbench. The first decision wins.
Both Slack cards update, and the answer stays in the requester's thread.
If the notification fails, review the session in the workbench. Check
**Deliveries → Approval DM** before retrying an uncertain notification.

## Let one app ask another

1. Connect two internal apps to the same Slack workspace. Invite both bots
   to the same test channel. Allow the original member and channel on both.
2. To let Researcher ask Analyst, edit **Analyst → Collaboration**
   and select **Researcher**. Grant the reverse direction separately if needed.
3. In that channel, ask Researcher to request a check from Analyst. Use the
   exact, unique workbench name in a direct request on a separate line,
   such as `@Analyst please verify the total` or `请 @Analyst 核对总数`.
   Check the last reply fragment for the live Slack mention and look for
   Analyst's reply in the same thread.

Relays require Slack to send an [app mention](https://docs.slack.dev/concepts/agent-design/).
Plain references, quoted requests, code and DMs do not start a relay.
The default limit is six handoffs per thread after a human mention.
Open **Site-wide IM settings** with the gear beside **Slack agents**.
Set **Slack relay limit** to zero and choose **Save** to turn off relays.
Stopping a relay closes the current chain. Only the app handling the stop
can acknowledge it. A new member mention can start another chain.

## Schedule a Slack message

1. Open **IM → Scheduled → New schedule**. Choose a connected app you own
   and enter an allowed channel ID or an eligible member's Slack user ID.
   The bot must already belong to the channel. Anyone in it can read the
   report. Saving a DM [opens the conversation](https://docs.slack.dev/reference/methods/conversations.open/)
   with that member, which requires `im:write`.
2. Select **Frequency** and write a brief. New schedules default to 09:00
   daily and start disabled. Hourly schedules run at the selected minute.
   A monthly schedule skips months without the selected day. Use **Custom
   cron** for other rules. For example, `CRON_TZ=Asia/Shanghai 0 9 * * 1-5`
   runs at 09:00 on weekdays in Shanghai. Without a zone the clock uses the
   server's timezone. A preset retains the zone of an existing rule.
   The optional **Deadline** uses your local time. The
   server skips new starts once that instant passes.
3. Select **Skip empty reports** if the agent should stay silent when
   there is nothing to report. Only the exact final answer
   `NOTHING_TO_REPORT` suppresses delivery. For a channel, leave **Allow
   scheduled relays** off unless this schedule may ask other apps for help
   without a member initiating the request. Each receiving app also needs
   to allow the sender and enable **Accept scheduled relays**.
4. Select **Enable schedule**, choose **Create schedule** and use
   **… → Run now** to test it. This can post to Slack immediately.
   If the response is interrupted, use **Retry request** to check the same
   execution. A fresh **Run now** starts another execution. Manual runs
   leave the cron clock unchanged.

In **Scheduled**, search or filter by agent and enabled state. The last run
shows what happened even if the schedule is now disabled. Select a schedule
name to open **Run history**. Its status filter applies to the current page.
On a narrow pane, use the envelope icon for **Deliveries** on routine runs.
Use **Back to schedules** to return to your place in the list. Before the
first post, the connection owner can open **Scheduled approvals → Review**
from either IM tab. The first confirmed fragment starts a Slack thread and
makes the conversation visible. Further fragments go to that thread.
**Posted** means all fragments have receipts. If the local receipt write
fails, the workbench retries that write. A send still unresolved after a
minute shows **Verify delivery** on the next queue heartbeat. If the first
receipt is missing, the connector checks [channel or DM history](https://docs.slack.dev/reference/methods/conversations.history/)
for the app's delivery reference. Open **Verify** on the connection to resolve
any remaining uncertainty. For a missing opening receipt, enter the exact
Slack timestamp and select **Mark as posted**. The workbench links the thread
only if Slack confirms the app, destination and delivery reference. Identical
message text alone cannot prove delivery.
Unpublished conversations expire seven days after resolution.

Editing or disabling a schedule cancels queued starts. Work already running
keeps its original destination. After downtime, the clock makes up at most
one missed tick per enabled schedule. To stop proactive posting site-wide,
open **Site-wide pause settings** with the gear beside **Scheduled messages**.
The **Pause proactive Slack messages** switch applies immediately. Turning
it on requests a stop for active proactive runs and their tasks, closing
associated approvals. New ticks are skipped and unsent work stays withheld
after the pause ends. Check **Run history** for messages that were already
in flight. Members can still ask questions.

## Follow up once in an existing thread

As the connection owner, open a Slack conversation in the workbench and
choose **… → Schedule follow-up** beside **Sources and deliveries**. Review
the destination, choose a time and time zone, and describe what to check.
Schedule a future minute within 30 days. If daylight saving time repeats
that minute, choose the UTC offset. The agent checks the conversation again
at run time. Only the original thread can receive the result. Closing an
edited follow-up with **Cancel**, the close button or Escape asks before
discarding the draft. Cancel the prompt to continue editing.

Find **Once** entries under **Scheduled**. Until the agent starts, you can
edit or cancel a check. For a queued check, choose **… → Reschedule follow-up**.
You can move it to a future minute during a temporary disconnect if the
connection and thread are unchanged. If the agent starts before you save,
open the original thread to stop it or review a tool call in the workbench.
Follow-ups cannot start a relay.

The clock checks on restart and every minute, even while Slack is offline.
It skips a check that could not start within 15 minutes of its due time.
The window does not interrupt a running check or its approval. Check
**Run history** for skipped checks after a connection edit, a loss of
access, deletion of the original thread or a site-wide pause.

## Manage conversations and delivery

Choose an agent with memory tools enabled. Start without a workspace. If
you need files, bind a dedicated workspace and review each proposed change
or command. Existing threads retain their workspace. Under **Team MCP
servers**, select a connected server and review **Available in IM** and
**Excluded from IM**. The workbench filters Slack actions by tool name.
Share only servers whose tools and data are appropriate for every allowed
member.

In an IM conversation a new workbench turn replies locally. Its contents
can still inform a later Slack response. To affect a live Slack answer,
explicitly join that run. To work privately, fork the session first. The
copy uses ordinary permissions and starts without the Slack workspace.
Review pending tool calls in the original session.

The sidebar shows the first request's topic or the name of the schedule
that started the thread. Generated topics skip the opening Slack mentions
even when a second assistant is addressed later. The workbench converts
common Slack shortcodes to emoji, for example `:crescent_moon:` to 🌙.
It preserves unrecognized shortcodes, Unicode emoji, code, links and
locations such as `src/main.go:100:4`.

When titles repeat, the sidebar shows a short source label beside each IM
title. Hover over a title or focus it with the keyboard to see the full
topic, assistant and channel or DM partner. You can search for
these names too. **Rename** changes the workbench title and leaves the
Slack thread unchanged. Your choice survives follow-ups and changes to the
channel or assistant name. A private fork starts with the displayed title
and a `(fork)` suffix.

The message header shows the sender, source and your local time. Hover over
the time for the full date and UTC. Expand **earlier messages** to read the
Slack context included with that request. Image counts and delivery to the
model appear below the text.

Slack questions and their **Traces** titles show the same emoji and
recognizable mentions such as `@Analyst`. Names come from this conversation
and your connected agents in the same workspace. A name in the middle of a
question stays visible even when that agent received the message. **Copy**
copies the displayed question without earlier messages. Select the question
in **Traces** and expand a model call to see the original **Request**,
including any Slack context.

The source row below the conversation title stays in place while history
loads. In narrow conversations a clock marks a scheduled source. Each
message groups its author, origin and time above the text when available.
Delivery warnings and approval deadlines appear below the source row. During
an active scheduled run, the square stop icon (**Stop run**) cancels it.
If the history request fails, choose **Retry delivery history** in the row.

Select the history icon (**Sources and deliveries**) to see where each run
started and where its reply went. Expand a run for its original request,
workbench guidance and Slack receipts. In **IM → Agents**, choose
**… → Deliveries** on the agent.
When receipts need attention, use **Verify** directly on the row. Expand a
delivery to see its timestamps and copy full IDs. The conversation icon
opens the matching chat.

If a finished run still shows as running in **IM**, check the server log
for `IM outcome pending recovery` and the run ID. Restore database access
and keep the server running. It retries the local write every minute.
Stopping the run or letting an approval expire during recovery prevents
a delayed write from reopening that approval.
Restarting loses an unsaved answer. The server can recover a saved approval
or mark the run interrupted. Check external effects before requesting a new run.

If a Slack receipt is missing, inspect **IM** for the affected installation. Match
the account, channel, root and message before confirming the posted timestamp.
A matching remote reference can clear an unknown send automatically. When
you cannot establish receipt, retrying may duplicate a post. Abandoning
cancels the remaining fragments. Neither action repeats model or tool work.
On startup, requests still waiting when the service went offline for over
an hour expire. The queue records its last online time once a minute. A
long approval wait while the service is running does not age the queue.

Deleting a conversation leaves Slack messages and location memory in place.
Manage shared files under **Memory**. Use **… → Disable** or the danger zone
in the connection editor to disable the installation. Resolve
open deliveries before deleting it. Deletion removes its location memory
and leaves visible sessions as read-only histories for their owner.

## Allow background work

Background work starts disabled for each Slack installation. In **IM**,
open **Background tasks** and select the agents that may receive work.
Include the bound agent if it may delegate to itself. Enable subagents on
that agent. For a workflow, select every step's agent and then the workflow.
The server checks these choices again at each step, approval and retry.

For a long command, bind a workspace and turn on **Background commands**
both on the agent and on the installation. Review each command separately.
A background command runs once. Inspect its side effects before asking for
another run.

Review child tool calls and paused workflow steps in the workbench.
Background agents cannot hand work off again or use the owner's personal
memory. A result returns to its original request. Workbench requests stay
local, and Slack replies stay in the original thread. For schedules and
one-time follow-ups, background results wait for receipts for every part
of the parent reply. A failed delivery keeps the result pending while you
retry. Abandoning the delivery or revoking access cancels the waiting result.
A silent or stopped request cannot start a new thread.

## Let an agent manage local sessions

Enable **Session tools** on the bound agent only if it may read the other
visible conversations for this installation in the same channel or DM.
This includes local turns in those conversations. An ordinary session
with that option can read its owner's visible ordinary conversations.

Ask the agent to start a new session for work you want to continue yourself.
Find it in the sidebar. It uses the same agent and workspace. An IM child
retains its place and restrictions and sends no Slack messages. Ask in the
original session to give that child another instruction or stop its active
turn. A busy child waits for its turn or approval. Use a background task
when you need the result back automatically.

A search lists up to 30 sessions. Each run can create up to four children.
A parent can have up to 16 children and 16 queued instructions. Children
cannot start more sessions. The tools start disabled. Transferring a
session, binding a workspace or disabling these tools discards pending
instructions that rely on the old permissions.

## Check before opening access

Use two internal apps, test members with different grants, and separate
public and private test channels. Keep the first tests free of private data.

- Verify both bot identities and try the wrong app token in a test draft.
  Check that a revoked connection stops new work and cannot approve an old call.
- Test a new DM, a reply in its thread and a channel message mentioning
  both apps. Confirm status, title and stop behavior in your Slack clients.
- Check live notifications for a directed request, a quoted name and a
  code block. Check long messages for ordered parts and one final mention.
- Race a workbench decision against the Slack button on a harmless call.
  Confirm one decision and one result.
- Test a silent run and a scheduled post. Reply immediately. Confirm that
  the reply appears in the published session. Check message metadata and
  recovery after a disconnect before relying on automatic reconciliation.
- Check shared memory, workspace and MCP access with each test member.
  Confirm that the other administrator sees only the installation status.
