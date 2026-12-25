# Connecting Slack to the workbench

Use one internal Slack app per IM agent. You need Slack installation rights
and a workbench administrator account. **The connection owner can read DMs
and shared chat memory.** Tell members who owns the connection and how to
request deletion. Other admins can check status and disable the connection.

## Use a personal assistant

Use two Slack apps. The IM bot receives your DMs and posts replies.
The second app is the OAuth client for Slack's hosted MCP server.
Searches run as the Slack member who authorizes the connection.

Keep the [workbench](workbench-deploy.md) running with
a persistent database, a stable `AGENTS_SECRET_KEY` and a public HTTPS
`--base-url`. Review provider retention, transcripts, logs and backups
before connecting a private inbox.

1. In [Slack app settings](https://docs.slack.dev/ai/slack-mcp-server/developing/),
   create an internal app for MCP. Under **Agents**, enable **Slack MCP Server**.
   Register `<base-url>/api/v1/mcp-servers/oauth/callback` and configure the
   [default user scopes](../reference/protocol.md#mcp-servers--apiv1mcp-servers).
   These let the app read DM history and search public and private channels,
   group DMs and one-to-one DMs you can access. They grant no permission to
   post as you. Your workspace may require admin approval.
2. Under **Settings → Resources → MCP servers**, add a private server at
   `https://mcp.slack.com/mcp`. Choose **OAuth** and enter that app's
   client ID and secret. Leave headers and **Scopes** empty for the defaults.
   An explicit scope list replaces them. To list conversations, include
   `im:read` alongside the defaults. Save and authorize as yourself. If an
   older grant lacks a verified Slack identity, choose **Clear auth** and
   authorize again.
3. New servers start with all tools off. In
   [Tool permissions](mcp-oauth-troubleshooting.md#choose-tools-for-agents),
   enable `slack_search_public_and_private` for DM searches and save. If the
   [catalog is empty](mcp-oauth-troubleshooting.md#slack-connects-but-lists-no-tools),
   check the grant. Select this server on your own private workbench agent
   with memory tools enabled. You can now test search in a workbench chat.
4. Choose **IM → Agents → New agent → Personal**. Enter **Your Slack
   member ID** and choose that agent. Follow the [installation steps](#install-the-slack-app)
   for a new bot using the personal manifest. Skip channel invitations.
   Select the same server under **MCP servers** and enable the connection.
   Use a new installation to change mode or member after setup.
5. DM the bot and ask which messages need an answer. Check the source
   links. In IM, Slack tools are available only when the verified workspace
   and user match this DM. The assistant can draft a reply here. You decide where
   to send it. Channel mentions, group DMs, relays, separate reviewers,
   workspaces and background delegation are unavailable in personal mode.

### Schedule a personal digest

Choose **IM → Scheduled → New schedule**, select the personal connection
and check **Slack digest**. Review the brief, weekday time and time zone.
For automatic runs, trust only reviewed reads and use **Ask before changes**.
Otherwise check for approvals in the workbench. **Run now** can send a DM.

The first report covers 24 hours. Later reports resume at the previous
confirmed cutoff, with a seven-day limit. **Skip empty reports** allows a
successful empty search to advance silently. Incomplete searches and partial
deliveries keep the old cutoff. A public-only search cannot advance it.
A posted warning appears in **Run history** as an incomplete digest.
Check **Run history**, **Deliveries** and
the MCP connection if a report is missing. Reauthorize when required.
Search results reflect your grants, Slack indexing and the model's review
of the results. They cannot establish a complete unread count.

## Install the Slack app

To encrypt stored tokens, set `AGENTS_SECRET_KEY` or `--secret-key-file`
before saving credentials. Without a key, storage is plaintext even though
the UI masks tokens. Allow outbound HTTPS and WebSocket traffic through your
[proxy](workbench-deploy.md#outbound-proxy).
[Socket Mode](https://docs.slack.dev/apis/events-api/using-socket-mode/)
requires no inbound webhook.

1. Open **IM** beside **Workflows** in the desktop sidebar or in the phone's
   top bar. Choose **Agents → New agent**. Enter a name (35 characters max)
   and description (300 max). Select any file options before choosing
   **Generate manifest → Copy JSON**. Both start off.
2. In [Your Apps](https://api.slack.com/apps), choose **Create New App →
   From a manifest**. Select the workspace, paste the JSON and review
   permissions. Adjust the display name if Slack rejects the username.
   Switching an existing app from `assistant_view` to `agent_view` is
   [irreversible](https://docs.slack.dev/reference/app-manifest/).
3. Install the app. From **OAuth & Permissions**, copy **Bot User OAuth
   Token** (`xoxb-…`) into **Bot token**. Under **Basic Information →
   App-Level Tokens**, generate a `connections:write` token (`xapp-…`)
   for **App-level token**. Keep both out of messages, logs and manifests.
4. Invite the bot to each internal channel it needs. Start with one private
   test channel. Under **Permissions**, enter one member ID and the test
   channel ID. An empty member list admits nobody in **Listed members**
   mode. Leaving **Channel IDs** empty allows all joined internal channels.
5. Leave **Enable connection** unchecked and choose **Create IM agent** to
   save a draft. Reopen it by name under **Agents**. Checkboxes take effect
   on save.

## Check the installation

Choose a workbench agent with memory tools enabled, either directly or
through reset or hybrid compaction. Enable the connection, save and refresh
**IM**. If loading fails, choose **Retry** to keep your draft. Wait for
**Connected** and verify the workspace, app and bot user IDs in
**Installation details**.

- **DM** the bot as an allowed member. Look for the privacy notice before
  the first answer. A scheduled DM includes it in the opening post. Silent
  runs send nothing. Reply in-thread to continue. New top-level messages
  start separate topics.
- **Mention** the bot in the test channel and on every follow-up. Other
  thread messages can enter model context. Everyone in the channel sees
  replies and approval notices. Explain image access before enabling it.
- **Stop** a long run. Slack's native control requires
  [agent sessions](https://docs.slack.dev/ai/agent-sessions/) and
  `agent_session_stopped`. Check the thread for a fallback button.
  Queued work or outgoing replies can keep it processing. Check the
  workbench for pending approvals or uncertain deliveries.

**Finish outstanding work before editing.** Saving even a description
changes the connection version and can interrupt runs. Recreate skipped
one-time follow-ups from their original threads. To rotate one token,
replace only that field in **Manage credentials**. Create a new connection
for a different workspace or bot.

## Send a long answer as a file

Under **Slack connection**, enable **Send long replies as files** and save.
Add `files:write` to Bot Token Scopes and
[reinstall](https://docs.slack.dev/app-management/distribution/).
Reconnect and check the permission label. Turning off either file feature
leaves its Slack grant in place.

Ordinary replies use up to four messages. Longer answers can arrive as a
complete Markdown file (up to 1 MiB) with a preview visible to everyone in
the conversation. Schedules, relays, approvals and errors use text.
Check **Deliveries → Text fallback** for disabled uploads, missing grants,
oversized replies or failures before sharing.

**An uncertain file share cannot be resent.** Find the original share in
Slack, enter its timestamp and choose **Mark as posted**. Slack history must
confirm the same bot, file ID and thread. A filename alone is insufficient.
Choose **Abandon** to close without confirmation.

## Read a Slack image

1. Choose a primary model with vision. In the agent editor, enable
   **Tools & access → Accept image input**.
2. Add `files:read` and reinstall the Slack app. Enable **Slack connection →
   Read images** and check the permission label. Uploads require a separate
   grant.
3. Review the provider and model. Select **Verify the image model on save**.
   The provider may charge for the single-image color test. Verify again
   after changing the primary model or editing its provider.
4. As an allowed member, attach **1–4 static JPEG or PNG images** to a DM
   or internal channel mention. Try comparing two distinct images. Check
   **Sources and deliveries**. The model receives images in Slack order.

Each image must fit within **5 MiB, 12 megapixels and 8,000 pixels per side**.
The group limit is **12 MiB** before and after re-encoding. One ineligible
file blocks the whole group. Remove other file types or split the group
into separate requests. Send a description if image access is unavailable.

DM images wait for a confirmed privacy notice covering the current provider.
Enabling images or changing the provider can trigger a new notice. Check
**IM → Agents → Verify** if confirmation is missing.

Avoid sensitive screenshots. The verified primary provider may retain
images. Extracted text can enter replies, history and memory. The workbench
re-encodes images in memory for this request and skips the public attachment
bucket. It excludes links, bot uploads, other people's files and earlier
images. Reattach images for later questions.

After approval, the workbench rechecks the original message, upload order,
files, permissions and model. Check earlier side effects before retrying
a failed check.

## Diagnose a connection

| Symptom | What to check |
|---|---|
| `invalid_auth`, `account_inactive` or `link_disabled` | Check installation, revocation and Socket Mode. Fix the problem, then save the connection. |
| `app_identity_mismatch` | Match both tokens to the same [app ID](https://docs.slack.dev/reference/methods/bots.info/). |
| `installation_or_access_mismatch` | Verify installation identity, duplicate connections and eligibility of the owner and agent. |
| Connected but silent | Check member ID, allowlist, channel membership and event subscriptions. Use a bot-only installation. Event [authorization](https://docs.slack.dev/apis/events-api/) must identify the bot. |
| Missing permissions or history | Compare installed scopes with the manifest and reinstall after changes. Check [`im:read`](https://docs.slack.dev/reference/methods/conversations.info/) for DMs and [`conversations.replies`](https://docs.slack.dev/reference/methods/conversations.replies/) for threads. |

## Add Slack approvers

Under **IM → Agents**, choose the agent. Enter **Approver member IDs**
separated by spaces, commas or newlines and save. Reviewers need access
to the original conversation. In a DM only the listed participant can
decide in-thread. Set **Who can ask** separately.

Keep Slack **Interactivity** enabled. Test **Approve** and **Reject** on
a harmless call. Each decision covers one call. If the card lacks detail
or the proposal is sensitive, ask the owner to review it in the workbench.
Buttons expire after a decision or timeout. Check **Sources and deliveries**
for **Approval expired**.

### Send private requests to a designated reviewer

Set **Permissions → DM approver member ID** to one full member's Slack ID.
Leave it blank to disable notifications. This permission is independent of
both lists. Grant `im:write` and tell members who reviews DM requests.

The reviewer receives the requester's ID and action type for another
member's DM. The question, arguments, attachments and results stay private.
Sensitive actions require owner review in the workbench. Set `--base-url`
for session links, which still require owner access.

For eligible requests, the first decision wins across both Slack cards and
the workbench. Answers stay in the requester's thread. Review failed
notifications in the workbench. Check **Deliveries → Approval DM** before
retrying an uncertain send.

## Let one app ask another

1. Connect two internal apps in one workspace. Invite both bots to a test
   channel and allow the original member and channel on both.
2. To let Researcher ask Analyst, select **Researcher** under **Analyst →
   Collaboration**. Grant the reverse direction separately.
3. Ask Researcher to send a direct request on its own line using the
   unique workbench name, e.g. `@Analyst please verify the total`. Check
   the final fragment for a live mention and the thread for Analyst's reply.

Relays require a Slack [app mention](https://docs.slack.dev/concepts/agent-design/).
Plain references, quotes, code and DMs cannot start one. The default is
six handoffs per thread after a human mention. To disable relays, open
the gear beside **Slack agents**, set **Slack relay limit** to zero and save.
Stopping closes the chain. Only the handling app can acknowledge the stop.
A new member mention can start another chain.

## Schedule a Slack message

1. Choose **IM → Scheduled → New schedule** and a connected app you own.
   Enter an allowed channel ID where the bot is a member or an eligible
   member's ID. Everyone in the channel can read the post. Saving a DM
   [opens it](https://docs.slack.dev/reference/methods/conversations.open/)
   using `im:write`.
2. Set **Frequency** and write a brief. Schedules start disabled at 09:00
   daily. Hourly rules use the selected minute. Monthly rules skip missing
   dates. For weekdays at 09:00 in Shanghai, use **Custom cron** with
   `CRON_TZ=Asia/Shanghai 0 9 * * 1-5`. Unzoned rules use server time.
   Presets keep existing zones. **Deadline** uses your local time and
   blocks new starts at or after that instant.
3. **Skip empty reports** suppresses only the exact answer `NOTHING_TO_REPORT`.
   For channel relays without a human request, enable **Allow scheduled
   relays**. Each recipient must allow the sender and enable **Accept
   scheduled relays**.
4. Choose **Enable schedule → Create schedule**. **… → Run now** can post
   immediately without changing the clock. After an interrupted response,
   choose **Retry request**. Another **Run now** starts a separate execution.

**Review delivery.** Before the first post, owners can review approvals
only in the workbench. Open **Scheduled approvals → Review** on either
[IM tab](../tutorial/workbench.md#bookmark-a-view).
The first confirmed fragment publishes the conversation and opens the
thread. **Posted** requires receipts for all fragments. Select the schedule
for **Run history**. Its status filter covers the current page.

After a minute, unresolved sends show **Verify delivery** at the next
heartbeat. The connector checks [Slack history](https://docs.slack.dev/reference/methods/conversations.history/)
for the opening receipt. Under **Verify**, enter the exact timestamp and
choose **Mark as posted**. Slack must confirm the app, destination and
delivery reference. Matching text alone is insufficient. Unpublished
conversations expire seven days after resolution.

**Pause posting.** Editing or disabling a schedule cancels queued starts.
Active runs keep their destination. After downtime, each enabled schedule
makes up at most one missed tick. The gear beside **Scheduled messages**
opens **Pause proactive Slack messages**. It immediately requests a stop for
active proactive runs and tasks, closes approvals and skips new ticks.
Unsent posts stay withheld after resuming. Check **Run history** for sends
already in flight. Member requests remain available.

## Follow up once in an existing thread

As owner, open the conversation and choose **… → Schedule follow-up** beside
**Sources and deliveries**. Review the destination and describe the check.
Pick a future minute within 30 days and a time zone. For a repeated daylight
saving minute, select the UTC offset. The agent checks the conversation at
run time and replies only in the original thread. Follow-ups cannot relay.
If saving is interrupted, choose **Retry request** to check the same request.

Find **Once** under **Scheduled**. Edit or cancel before the agent starts.
Use **… → Reschedule follow-up** for a queued check, even during a temporary
disconnect if the connection and thread are unchanged. If it starts first,
stop it or review approvals in the original workbench conversation.

The clock checks on restart and every minute, including while disconnected.
It skips checks that miss the 15-minute start window. Running checks and
approvals can continue past it. Check **Run history** after connection
edits, lost access, thread deletion or a site-wide pause.

## Manage conversations and delivery

**Set access.** Start without a workspace. If files are needed, bind a
dedicated workspace and review each change or command. Existing threads
keep their workspace. Under **Team MCP servers**, review **Available in IM**
and **Excluded from IM**. Slack actions are filtered by tool name. Share
only tools and data suitable for every allowed member.

**Protect private work.** Each installation shares its `chat`
[memory files](workbench-memory.md) across threads in the same Slack
channel or DM. Slack runs have no access to personal memory. Local
workbench replies can inform later Slack responses.
Join the live run to guide its answer. For
private work, fork first. The copy uses ordinary permissions and starts
without the Slack workspace. Review pending calls in the original session.

**Inspect a conversation.** Search by topic, assistant, channel or DM
partner. **Rename** changes only the workbench title. Expand **earlier
messages** to see Slack context. **Copy** copies the displayed question
alone. For the original request, open **Traces → Request** on a model call.

**Check delivery.** Open **Sources and deliveries** for requests, guidance
and receipts. Use **Retry delivery history** if loading fails. For active
scheduled work, choose **Stop run** to cancel. Under **IM → Agents →
… → Deliveries**, expand a delivery for timestamps, IDs and the conversation
link. Use **Verify** for missing receipts.

- **A finished run still appears active.** Look for `IM outcome pending recovery`
  and the run ID in server logs. Restore database access and keep the server
  running. It retries the write every minute. Stopped or expired approvals
  stay closed. Restarting loses unsaved answers. The server can recover a
  saved approval or mark the run interrupted. Check side effects before rerunning.
- **Slack receipt missing.** Match the account, channel, thread root and
  message before confirming a timestamp. A matching remote reference can
  resolve the send automatically. Retrying may duplicate a post.
  [Uncertain file shares](#send-a-long-answer-as-a-file) cannot be retried.
  Abandoning cancels remaining fragments. Neither action reruns tools or
  the model.
- **Queued request missing after restart.** Requests expire after more
  than an hour offline. The queue records online time once a minute.
  Approval waits while online do not count.

Deleting a conversation keeps Slack messages and chat memory. To disconnect,
choose **… → Disable** or use the editor's danger zone. Resolve open
deliveries before deleting the installation. Deletion removes chat memory
and leaves visible sessions as read-only histories for their owner.
See the [IM protocol](../reference/protocol.md#im-connections-and-thread-delivery).

## Allow background work

Background work starts disabled. Under **Background tasks**, select
permitted agents, including the bound agent for self-delegation. Enable
subagents on the bound agent. For workflows, select every step's agent
and the workflow. Grants are rechecked at each step, approval and retry.

For long commands, bind a workspace. Enable **Tools & access → Run long
commands in the background** on the agent and **Background commands** on
the installation. Review each command separately. Commands run once.
Check side effects before requesting another run.

Review child tool calls and paused workflow steps in the workbench.
Background agents cannot delegate again or use personal memory.
Workbench results stay local. Slack results return to the original thread.
For schedules and one-time follow-ups, child results wait for receipts for
every part of the parent reply. Failed deliveries hold results pending
through retries. Abandoning delivery or revoking access cancels them.
Silent or stopped requests cannot start a new thread.

## Let an agent manage local sessions

**Session tools** start disabled. Enabling them on the bound agent lets it
read visible conversations for this installation in the same channel or DM,
including local turns. Ordinary sessions can read their owner's visible
ordinary conversations when enabled.

Ask the agent to start a session and find it in the sidebar. It shares the
agent and workspace. An IM child retains its location and restrictions and
sends no Slack messages. From the parent, send another instruction or stop
the child's active turn. Busy children wait for completion or approval.
Use a background task for automatic results.

Search returns up to 30 sessions. Each run can create up to four children.
Each parent allows 16 children and 16 queued instructions. Children cannot
create sessions. Transfer, workspace binding or disabling the tools discards
instructions relying on previous permissions.

## Check before opening access

Use two internal apps, members with different grants and separate public
and private test channels. Use non-sensitive data.

- Verify bot identities, mismatched tokens and revocation. Revoked connections
  must block new work and old approvals.
- Test DMs, threaded replies, mentions of both bots, titles and stop controls.
- Check relay notifications for direct, quoted and code-block mentions.
  Verify fragment order and one final mention on long replies.
- Decide a harmless approval simultaneously in Slack and the workbench.
  Confirm one decision and one result.
- Test silence, scheduled posts, immediate thread replies and receipt
  recovery after disconnecting. Verify message metadata and session history.
- Check memory, workspace and MCP access for each member. Confirm another
  administrator sees status only.
