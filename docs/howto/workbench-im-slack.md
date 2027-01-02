# Connecting Slack to the workbench

Personal Slack MCP and IM bots work independently. Choose where to start
based on what you want to do.

| Goal | Where to start | Slack identity |
|---|---|---|
| Search messages from a private workbench chat | [Settings → Resources → MCP servers](#connect-personal-slack-mcp) | Your user OAuth grant |
| Create or share a bot's behavior | [IM → Agents → New agent](#create-and-share-an-im-agent) | None |
| Reply to members in Slack DMs and channels | [IM → Agents → Use](#install-the-slack-app) | The installed bot |

An IM bot cannot use your personal Slack MCP connection, even in a DM
with you or when both use the same agent. Keep secrets and personal
details out of the agent's instructions and public description.

## Connect personal Slack MCP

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
   `https://mcp.slack.com/mcp`. The editor selects **OAuth** for this
   address. Enter that app's
   client ID and secret. Leave headers and **Scopes** empty for the defaults.
   An explicit scope list replaces them. To list conversations, include
   `im:read` alongside the defaults. Save and authorize as yourself.
3. New servers start with all tools off. In
   [Tool permissions](mcp-oauth-troubleshooting.md#choose-tools-for-agents),
   enable `slack_search_public_and_private` for DM searches and save. If the
   [catalog is empty](mcp-oauth-troubleshooting.md#slack-connects-but-lists-no-tools),
   check the grant. Select this server on your own private workbench agent
   and ask it to find a message in a workbench chat. Check the source link.

To schedule a personal summary in the workbench, use
[Workflows → Triggers](workflows.md#run-it-on-a-schedule-or-from-a-webhook)
with that agent and a private chat. Ask for a time window and source
links in the brief. Review any pending tool approvals in that chat.

## Create and share an IM agent

Open **IM → Agents** to manage bot behavior and your Slack installations.
Filter by **All**, **Mine** or **Global**. Anyone signed in can design a
bot and connect their own Slack app. In
[token mode](workbench-auth.md#ownership-and-roles) everyone uses one
admin identity.

The **workbench agent** supplies the model, instructions and available
tools. The **IM agent** defines shareable Slack behavior. A private
**Slack connection** installs that behavior with its own credentials
and permissions.

If there is no eligible workbench agent, choose **Open Settings → Agents**.
Create an agent, edit one you own or choose **Make a copy** on a shared
one. Under **Tools & access → Memory & sessions**, enable **Memory tools**
if appropriate. Save and close Settings to return to your draft.

1. Choose **New agent**. Under **Slack behavior**, enter a name unique among
   your IM agents (up to 35 characters).
2. Select a workbench agent with memory tools enabled, directly or through
   reset or hybrid compaction. Choose a global agent if you plan to share.
3. Choose a [response mode](#choose-when-to-reply) and enter a public
   description of up to 300 characters.
4. Select **Create agent** to save a private draft. Expand
   **Connect Slack** to [install a Slack app](#install-the-slack-app)
   before saving. Collapsing the section keeps your changes.

Once connected, the bot appears under its local name. Each additional
installation gets its own row. **Mine** includes agents you authored and
connections you own. **Global** filters by the shared behavior.

**Duplicate** creates an independent private copy of the behavior. To
publish an agent, ask an admin to review the name, description, response
mode and workbench agent under **… → Make global**. Only the author can
edit private behavior. Admins can inspect and delete it. After publication,
the author and admins can edit it or choose **Make private**.

**Sharing an IM agent keeps each Slack connection private.** Credentials,
instructions, workspace and tool grants, access lists, approvers, schedules,
deliveries, conversations and memory stay with the connection. The
[behavior definition](../reference/protocol.md#im-definitions) references
the workbench agent by ID. Changing that agent's instructions or model
can affect future runs on every connection using it.

## Choose when to reply

Select **Response mode** under **Slack behavior**. To change an existing bot,
[apply the update](#update-a-connection) after saving. Both modes answer
DMs and direct mentions from allowed members. Channel answers stay in the
thread. A mention takes priority over pending automatic replies.

| Mode | When can the bot answer without a mention? |
|---|---|
| **Mentions and follow-ups** (Passive, default) | After a member mentions the bot and it replies in that thread, any allowed member can ask a related follow-up there. |
| **Also relevant posts** (Active) | The bot can also start a thread under a relevant channel message or join an existing discussion. |

A scheduled post, a request from another bot or an earlier automatic
answer alone cannot invite a passive bot into a thread. Mention the bot
directly in Slack to invite it.

Write a public **Description** that says when to help, such as “Answer
arithmetic questions and explain calculations. Leave scheduling to the
team.” Active mode and manifest generation require a description. Start
with a small channel allowlist. To suspend unmentioned replies site-wide,
[pause automatic replies and schedules](#pause-automatic-replies-and-schedules).

**Model access and cost.** The primary model receives eligible text and
limited thread history to decide whether to answer. Classification uses
no tools or memory. A response cut short by the output limit can incur
one additional classification charge. A failed decision stays silent.
Review [the limits](../reference/protocol.md#automatic-channel-replies)
and check approvals for automatic replies in the workbench.

**Whose messages are included?** The bot checks the channel and the
authors of earlier messages before classification, replies and scheduled
follow-ups. With **Listed members**, messages and attachment names from
unlisted people stay out of model context, even when an allowed member
asks the next question. The bot skips authors it cannot verify. If Slack
temporarily prevents a lookup, a direct request can show a history gap.
The bot can retrieve the missing history on a later turn. An automatic
reply can indicate an unread attachment. Mention the bot
directly to request image reading if the installation supports it.
Everyone in the channel can still read the bot's replies.

### Remember a fact across threads

In a thread, try “@Helper, remember that the project uses Go 1.27.”
Check the proposed addition and destination in the workbench or a
[designated reviewer's DM](#send-private-requests-to-a-designated-reviewer).

- **Save to Agent** shares the addition across all current and future
  authorized channels on this connection. Use this for project facts.
  Check the answer in another channel on the same connection.
- **Channel only** keeps the addition available to new top-level messages
  and threads in the source channel. Use this for local conventions.
- **Reject** leaves both files unchanged.

The model suggests a path. It defaults to `chat/MEMORY.md` when the
audience is unclear and can propose `agent/MEMORY.md` for project facts.
Only share material suitable for every channel, including when it came
from a private channel. Choosing another path appends just the new text
or creates the file there. No existing files are copied. DMs keep their
own chat memory. Edits to existing text stay with the reviewed file.

For temporary notes, say “Keep this in this thread only.” Files under
`session/` stay with that thread. To share an existing thread note, ask
in the original thread to append just the intended fact to `chat/MEMORY.md`
and review the new request. Existing notes keep their original audience.
Open [**Context**](workbench-memory.md) in the workbench to see which
files belong to the channel, the IM agent and the current thread.

### Review memory proposals

When an **Active** bot answers a channel message without a mention, it
can propose a memory change without delaying the reply or the next
question. It should skip routine summaries and one-off task lists unless
someone asks it to keep them. Other tool approvals can still pause a run.

The channel gets the work itself, such as the action items from a meeting.
Even when you request a note, check its status in the workbench or the
[reviewer's DM](#send-private-requests-to-a-designated-reviewer). A channel
reply does not confirm that the note was saved.

Once Slack confirms the full reply, the owner's IM badge includes pending
memory proposals. Open **IM → Agents** and choose **Memory proposals → Review**.
The count covers every pending proposal. Review the oldest ten first to see more.
Check the source channel, [audience](#remember-a-fact-across-threads),
path and preview. Choose where to save the addition. If a file has changed,
you can still review the other destination. Only select it if the audience
is appropriate. For a fixed destination, approve the reviewed change or
reject it. Neither choice sends another reply.

With [private reviews](#send-private-requests-to-a-designated-reviewer),
the reviewer can also approve or reject a new note or an addition from
Slack. Read the file path, audience and complete new text first. The card
never shows the existing file. Replacements, edits, moves, deletions and
previews that cannot fit safely require workbench review.

Proposals expire 24 hours after creation. Saving or disabling the
connection, applying a behavior update or pausing automatic replies
site-wide discards pending proposals. DMs, direct mentions, Passive
replies and scheduled work keep their usual approval flow.

### Check the bot's event subscriptions

For an installed bot, choose **Slack app → Manage credentials →
Generate manifest**. The dialog previews the current form, including
unsaved file options. Generating or copying the JSON leaves both the
connection and the Slack app unchanged. In Slack, open **Event Subscriptions
→ Subscribe to bot events** and compare the subscriptions with the preview.

| Event | What the bot receives |
|---|---|
| `app_mention` | Direct channel mentions |
| `message.channels` | Ordinary public channel messages, including thread follow-ups |
| `message.groups` | Ordinary private channel messages, including thread follow-ups |
| `message.im` | DMs |
| `agent_session_stopped` | Slack's native stop control |

Apply the bot permissions from the manifest and reinstall if scopes
changed. Invite the bot to the target channels.

## Install the Slack app

You need a workbench account and Slack installation rights. Use one
internal Slack app per connection. Other workbench admins see basic status.

**Site controls.** Under **IM → Agents → Slack site controls**, an admin
can restrict member installations to listed Slack team IDs. An empty list
allows every team. A member can use a private provider they own. To share
a global provider with member bots, select it and set a positive request
limit per owner and a window in hours. The window starts with the first
request. Retries, fallbacks, images, model guardrail reviews, child tasks,
compaction and scheduled requests draw from the same allowance. Private
providers do not use this budget. If a provider is withdrawn, transferred
or changes endpoint, type or authentication mode, an administrator must
review and select it again. This does not reset the owner's usage window.

Startup checks each installation before opening credentials. Each retry
checks the current connection and owner before contacting Slack. If the
first verification finds a disallowed team or a suspended installation,
the connection stops. After the restriction is lifted, review the settings
and enable the connection yourself.

When an enabled connection allows a workflow, keep every step agent in
its task allowlist. Remove the workflow grant or stop the connection
before deleting that workflow or making it inaccessible. Review the
current workflow and step permissions before reactivation. Remove a task
agent from all connection allowlists before deleting it, including lists
on disabled installations.

**Offboarding.** Enter an audit reason before suspending, lifting or
releasing a connection. Suspension survives deletion and reinstallation.
Lifting a suspension leaves the bot offline. Disable the departing owner,
resolve outstanding deliveries and release the idle installation. Rotate
the Slack tokens. The next owner starts with fresh credentials and no
prior history, schedules or permissions. The former owner's detached
transcripts remain read-only.

**Before members use the bot**, check the privacy notice in its Slack
profile and tell members who owns the connection and how to request
deletion. The owner can read and retain DMs and the memory shared across
threads in each DM. Delete [conversations](#manage-conversations-and-delivery)
and [chat memory files](workbench-memory.md#manage-files) separately.

**Existing apps.** New manifests include the notice. Saving a connection
or upgrading the workbench leaves installed apps unchanged. In the
connection editor, choose **Slack app → Manage credentials → Generate
manifest → Copy privacy notice**. Paste it into the Slack app description
or apply the updated manifest after reviewing your custom settings.

To encrypt stored tokens, set `AGENTS_SECRET_KEY` or `--secret-key-file`
before saving credentials. Without a key, storage is plaintext even though
the UI masks tokens. Allow outbound HTTPS and WebSocket traffic through your
[proxy](workbench-deploy.md#outbound-proxy).
[Socket Mode](https://docs.slack.dev/apis/events-api/using-socket-mode/)
requires no inbound webhook.

1. In **IM → Agents**, choose **Use** on your own or a global agent.
   For another installation, choose **… → Add connection**. Give each
   connection a unique name among your bots (35 characters max). If
   you're creating an agent, expand **Connect Slack** on the same page.
   Under **Slack app → Files and images**, select any file options before
   choosing **Generate manifest → Copy JSON**. Both file options start off.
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
   test channel. Under **Permissions**, enter the two test members' IDs
   and the test channel ID. Check the audience preview as you edit.
   An empty member list admits nobody in **Listed members** mode.
   Leaving **Channel IDs** empty allows all joined internal
   channels. Channel restrictions leave DMs available to allowed members.
   Everyone in a channel can see replies there.
5. Leave **Enable connection** unchecked and choose **Create connection**
   or **Create agent** for a new agent. Open the installation by name
   under **IM → Agents**. Check its behavior and permissions before
   enabling it.

The workbench saves the behavior first, creates a disabled connection,
then saves its private settings. If the last step fails, correct the
settings and choose **Save changes** to reuse the draft.

## Check the installation

Select **Enable connection**, save and refresh **IM → Agents**.
If loading fails, choose **Retry** to keep your draft. Wait for
**Connected** and verify the workspace, app and bot user IDs in
**Installation details**.

Check each status separately. A workbench agent can be eligible before
the credentials are verified. A connected app can have outstanding delivery
issues or a site-wide pause on automatic replies and schedules. Expand
**Check the connection in Slack** for manual checks. Opening the checklist
sends nothing. Test messages can incur model charges.

For two-member tests, send messages directly from each member's Slack
client. A connector can post with a member's name and an app ID. The
bot excludes those messages from human requests and thread context.

- **DM** the bot as an allowed member. The first text reply and scheduled
  DMs should arrive without a separate notice or footer. Reply in-thread
  to continue. New top-level messages start separate topics.
- In **Passive** mode, ask a relevant question in a new channel message
  without a mention. Expect silence. Mention the bot and wait for its
  reply. Have a second allowed member ask a related question in that thread
  without a mention. Check for one reply in the same thread.
- In **Active** mode, ask a fresh question within the description without
  a mention. Look for one threaded answer. Try an unrelated greeting and
  a thank-you. Expect silence. Switch back to Passive and check that the
  automatically opened thread still needs a mention.
- In a test channel, allow only the first member. Have the second member
  post a unique fictional phrase and a test file in an invited thread.
  Ask a new question as the first member. Check **Earlier messages** and,
  if request tracing is enabled for this test, confirm that neither the
  phrase nor the file name appears in the model request. Use synthetic
  data throughout.

Everyone in the channel can see replies. Explain image access before
enabling it.

**Stop a reply.** Slack's native control requires
[agent sessions](https://docs.slack.dev/ai/agent-sessions/) and
`agent_session_stopped`. For a direct request, check the thread for a
fallback button. Automatic replies skip the fallback to keep the channel
quiet. Queued work or outgoing replies can keep it processing. Check the workbench for
pending approvals or uncertain deliveries.

To silence automatic replies in that thread, stop the current reply
or write “Please stop replying in this thread” without a mention. A
recognized stop mutes the thread until a subsequent mention completes
or the stop receipt expires. A direct mention requests an answer.

## Update a connection

**Finish outstanding work first.** Saving the connection or applying a
new definition version can interrupt runs. The server skips pending
one-time follow-ups. Recreate skipped checks from their original threads.

1. In **IM → Agents**, choose **Edit behavior** and save your changes.
   Each installation keeps its previous behavior until its owner applies
   the update. To change only Slack settings, open the installation by name.
2. Choose **Review changes** on the connection. Compare the current and
   proposed values, including the agent ID. If the agent changes, disable
   the connection first. Applying that change archives all its conversations,
   starts fresh IM agent and chat memory and clears image model verification.
3. Select **Apply update**. The connection keeps its own name, credentials
   and grants. If either version changed during review, refresh and compare
   again. Check the agent's access, workspace, schedules and tools. Verify
   image reading again if needed, then enable the connection and check
   its status.

If the definition is deleted or no longer shared with you, your connection
keeps its last applied version. You can still open it in **Agents**, even
when disabled. To stop traffic, disable the connection.
If a required agent is removed or loses eligibility, affected connections
are disabled. The author must select an eligible agent and arrange to
publish the definition again if needed. Apply the corrected version or
create another connection if the source is gone.

To rotate one token, replace only that field in **Manage credentials**.
Leaving the mask keeps the saved value. Clearing the field removes the
token on save. Create a new connection for a different workspace or bot.

**Changing access.** Removing a member, switching from **All members**
to a list or revoking a peer grant archives the shared channel conversations
and starts fresh chat memory. DMs are archived only for members losing
access. Restricting channels alone archives the removed channels' conversations.
Any of these restrictions archives the shared IM agent files as well.
Find them in **Settings → Resources → Memory → Chats** under the connection.
The owner can still review archived sessions. Mention the bot again to
start a new passive conversation. Adding members, reordering a list or
changing only the response mode preserves existing threads.

Slack membership is checked when fetching history. A change in Slack
alone does not rewrite stored transcripts or shared memory. Remove the
member in the workbench as well to archive affected conversations.

## Send a long answer as a file

Under **Slack app → Files and images**, enable **Send long replies as
files** and save.
Add `files:write` to Bot Token Scopes and
[reinstall](https://docs.slack.dev/app-management/distribution/).
Reconnect and check the permission label. Turning off either file feature
leaves its Slack grant in place.

DM and mention replies use up to four messages. Longer answers can arrive
as a complete Markdown file (up to 1 MiB) with a preview visible to everyone
in the conversation. Automatic replies, schedules, relays, approvals and
errors use text.
Check **Deliveries → Text fallback** for disabled uploads, missing grants,
oversized replies or failures before sharing.

**An uncertain file share cannot be resent.** Find the original share in
Slack, enter its timestamp and choose **Mark as posted**. Slack history must
confirm the same bot, file ID and thread. A filename alone is insufficient.
Choose **Abandon** to close without confirmation.

## Read a Slack image

1. Choose a primary model with vision. In the agent editor, enable
   **Tools & access → Accept image input**.
2. Add `files:read` and reinstall the Slack app. Enable **Slack app →
   Files and images → Read images** and check the permission label.
   Uploads require a separate grant.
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

When you attach eligible images in a DM, the bot checks for an image
privacy notice covering the current provider revision in that DM. If
needed, it sends one and waits for Slack to confirm delivery before
reading the images. Check **IM → Agents → Verify** for missing receipts.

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
| Mentions get no response | Check the member and channel lists, the bot's membership and the [`app_mention` subscription](#check-the-bots-event-subscriptions). Use a bot-only installation. Event [authorization](https://docs.slack.dev/apis/events-api/) must identify the bot. |
| Mentions work but automatic replies are missing | Check [channel subscriptions](#check-the-bots-event-subscriptions), the response mode, description and site pause. In Passive mode verify the invitation in that thread. Check that the primary model supports structured output and review the [decision limits](../reference/protocol.md#automatic-channel-replies). |
| Missing permissions or history | Compare installed scopes with the manifest and reinstall after changes. Check [`im:read`](https://docs.slack.dev/reference/methods/conversations.info/) for DMs and [`conversations.replies`](https://docs.slack.dev/reference/methods/conversations.replies/) for threads. |

## Understand status messages

If you mention the bot or send a DM and the request needs approval,
check the original thread. An existing approval card shows the status.
For private reviews, the bot posts a short update there without the
request details or approval buttons. You can leave the thread while
the bot waits.

- A confirmed DM can show the reviewer's name without pinging them.
  If delivery fails or the owner must decide, contact the workbench owner.
- The message changes when the reviewer decides or the request expires.
  Approval allows one attempt. For memory changes, look for **Memory
  updated** on that same message. If the file changed in the meantime,
  the bot reports that it could not save the change.
- A request to remember something needs only that status. If you also
  ask a question, the answer arrives separately. For example, asking
  the bot to remember a project code and total two orders gives you
  the status and a separate total, even if the reviewer rejects the note.
- If the bot says it could not prepare a reply, check the workbench
  transcript for a final `reply_to_chat` call. The model must support
  function tools. Ordinary assistant text stays in the workbench.
- A safety notice means the request, an operation or the reply was
  blocked. Contact the person named in the notice if you need help.

To choose a contact, edit the connection under **IM → Agents → Approvals**.
Enter one Slack member ID in **Guardrail contact member ID**. The name
can appear in any authorized channel or DM. The bot does not send the
contact a message or give them approval rights. Leave it blank to refer
members to an administrator.

Automatic replies, scheduled work and independent memory proposals
do not generate these thread updates.

## Add Slack approvers

Open your connection under **IM → Agents** and expand **Approvals**.
Enable Slack **Interactivity** before using buttons.

### Use tiered approvals

Turn on **Use tiered approvals** and save the connection. This setting
defaults to off and applies to this connection only. Scheduling also
requires **Allow one-time follow-ups**.

| Request | Who decides |
|---|---|
| Read available memory, schedule a one-time reminder or check in this thread, or cancel your own pending request here | No approval under the usual agent settings |
| Publish a new one-time message in this channel | The requester clicks **Confirm post** or **Decline** on the original thread |
| Add a new note or append text in this channel | A qualified [DM reviewer](#send-private-requests-to-a-designated-reviewer) can choose **Channel only** or **Reject**. The owner can also review it in the workbench. |
| Share memory across channels, change existing text, or run a sensitive tool that needs approval | The workbench owner |

Each member can have five pending checks and create ten per hour across
the connection. Cancelling a check or transferring it to the owner through
a workbench edit frees a pending slot. The hourly count still includes
that check. A dynamic follow-up checks tool permissions
again when it runs. Stricter agent approvals and guardrails still apply.

Everyone in the thread can see a channel post confirmation. Check the
time, publication request and complete message or task before confirming.
Keep the task within 1,800 characters so the entire request fits on the card.
The owner can reject it in the workbench. If the review expires, request
a new time. There is no automatic rescheduling.

### Use the standard approval flow

Leave **Use tiered approvals** off. Enter **Approver member IDs** separated by spaces, commas or newlines
and save. Reviewers need access to the original conversation. In a DM
only the listed participant can decide in-thread. Set **Who can ask in
Slack** separately.

Channel approvers never receive memory review cards in the thread.
Without private reviews, the owner decides memory calls in the workbench.
Only eligible reads and follow-ups can request approval in the channel.
Shell commands, file writes and unclassified tools require a one-time
decision by the owner in the workbench. Select skills explicitly for IM.

Test **Approve** and **Reject** on
a harmless call. Each decision covers one call. If the card lacks detail
or the proposal is sensitive, ask the owner to review it in the workbench.
Buttons expire after a decision or timeout. Check **Sources and deliveries**
for **Approval expired**.

### Send private requests to a designated reviewer

1. In **IM → Agents**, edit the connection. Under **Approvals**, set
   **DM approver member ID** to a full member's Slack ID. Leave it empty
   to disable notifications. Enable Slack **Interactivity** and grant
   `im:write`. Set `--base-url` for links to the workbench.
2. Enable **Send channel and scheduled approvals by DM** to route reviews
   privately, including automatic replies and eligible memory proposals.
   Changing the member clears this extra permission. Save the connection.
3. Check **Deliveries** for the notification and decision. The first
   decision in Slack or the workbench wins. Slack replaces the buttons
   with the result. If a send is uncertain, check the DM before retrying.

The reviewer must belong to the source channel when receiving a card and
when clicking. To review new memory text they also need permission under
**Who can ask in Slack**. Choose a trusted reviewer and account for your
workspace's Slack retention policy.

If a channel request pauses to create or append to a note, check the
audience, path and full addition in the **Approval requested** DM.
**Requested by** identifies the Slack member who made the request.
**Excerpt from the request** marks text taken directly from the message.
Check an **Agent draft** for accuracy, especially any names or dates.
Under standard approvals, [choose the audience](#remember-a-fact-across-threads) or reject the
request to resume it in its original thread. Approval allows one attempt.
A competing file change prevents the write. A **Memory proposal** arrives
[after an automatic reply](#review-memory-proposals).
Deciding it sends no further reply.

If a pending card has no buttons, the owner must review it in the workbench.
This includes replacements, edits, moves, deletions and additions that
cannot be shown in full. Use **Open in workbench** when available.

For another member's private request, the reviewer sees the requester's
Slack ID and action type. A request to schedule or cancel a check also
shows the time and delivery mode. The task text, attachments, prior memory
and results stay out of the reviewer's DM. Reviews during scheduled
execution omit the recipient and brief. A link never grants access to the
workbench.

Shell commands, workspace writes and unrecognized tools require
workbench review in this private flow. If the reviewer cannot receive the
DM, use the workbench. There is no fallback to a channel card. A missing
DM for an independent memory proposal leaves follow-ups and task results
free to post. If you delete the conversation, pending proposals expire and
the bot still updates posted cards on the connected workspace. Review
child tasks and local work in the workbench.

## Let one app ask another

1. Use the same workbench owner to connect two internal apps in one Slack
   workspace. Invite both bots to a test channel and allow the original
   member and channel on both.
2. To let Researcher ask Analyst, select **Researcher** under **Analyst →
   Advanced → Collaboration**. Grant the reverse direction separately.
3. Ask Researcher to send a direct request on its own line using the
   connection name, e.g. `@Analyst please verify the total`. Check
   the final fragment for a live mention and the thread for Analyst's reply.

Relays require a Slack [app mention](https://docs.slack.dev/concepts/agent-design/).
Plain references, quotes, code and DMs cannot start one. Stopping closes
the chain. Only the handling app can acknowledge the stop. A new member
mention can start another chain.

Admins set **Slack relay limit** under **Settings → Server settings → IM**.
The default allows six handoffs per owner and thread after a human mention.
Set it to zero and save to disable relays across the server.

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

**Review delivery.** Before the first post, eligible calls can use
[private reviews](#send-private-requests-to-a-designated-reviewer).
Owners can open **Scheduled approvals → Review** under
[Agents or Scheduled](../tutorial/workbench.md#bookmark-a-view).
The first confirmed fragment publishes the conversation and opens the
thread. **Posted** requires receipts for all fragments. Select the schedule
for **Run history**. Its status filter covers the current page.

After a minute, unresolved sends show **Verify delivery** at the next
heartbeat. The connector checks [Slack history](https://docs.slack.dev/reference/methods/conversations.history/)
for the opening receipt. Under **Verify**, enter the exact timestamp and
choose **Mark as posted**. Slack must confirm the app, destination and
delivery reference. Matching text alone is insufficient. Unpublished
conversations expire seven days after resolution.

Editing or disabling a schedule cancels queued starts. Active runs keep
their destination. After downtime, each enabled schedule makes up at most
one missed tick.

### Pause automatic replies and schedules

As an admin, open **Settings → Server settings → IM**. Enable
**Pause automatic Slack replies and schedules** and confirm. Members can
review these settings but only admins can change them.

The pause suppresses unmentioned channel replies in both modes and skips
scheduled starts across the server. It requests a stop for automatic
replies and scheduled runs in progress, including their tasks, and closes
pending approvals for that work. Direct mentions and DMs still work.

To resume, choose **Manage in Settings** in the pause notice on **Agents**
or **Scheduled**, then turn off the pause. Only new work resumes. Pending
posts stay withheld and thread mute settings stay unchanged. Check
**Run history** for sends already in flight.

## Follow up once in Slack

**From Slack.** First enable **Allow one-time follow-ups** under **Approvals**
on the connection and save. Mention the agent in a channel or send a DM. Choose the
audience in the request.

- “@Helper, in 60 seconds remind me ‘Join the standup’.” A **Fixed reminder**
  sends the reviewed text. It skips generation and keeps delivery checks
  and guardrails.
- “@Helper, check the build in 30 minutes.” A **Dynamic follow-up** starts
  work at the chosen time. The reply stays in the original thread by
  default. DMs always use that thread.
- “@Helper, in 30 minutes post a new message in this channel summarizing
  the latest build of project Atlas.” This starts a new thread in the same
  channel. Include the details the agent will need. The new conversation
  does not inherit the request thread's history.

If approval is required, check the requester, local time, type, destination and text in the card.
For a new channel message, also check the quoted publication request.
The agent uses the requester's Slack time zone when available, with UTC as
the fallback. Specify a zone if you need a different one. A delay starts
at the Slack message timestamp and includes approval time. If the time
passes during review, the card expires. Ask again with a new time.

The confirmation stays in the request thread for both delivery modes.
Set up recurring schedules in the workbench.

The requester can click **Cancel follow-up** on the confirmation before
the check starts, even if it has queued. This takes effect directly.
Alternatively, ask “@Helper, cancel my 3 PM follow-up” in the same thread.
If that request awaits approval, clicking the original button cancels the
check and closes the outstanding approval.
Creating and cancelling by message follow the connection’s
[approval settings](#use-tiered-approvals).
The agent checks that the requester still has access when the check runs.

**From the workbench.** As owner, open the conversation and choose
**… → Schedule follow-up** beside
**Sources and deliveries**. Pick a time within 30 days, down to the second,
and a time zone. Select a UTC offset for a repeated daylight saving time.
Choose **Fixed reminder** to enter the message or **Dynamic follow-up**
to give the agent a task. Both reply in the original thread. Follow-ups
cannot relay.
If saving is interrupted, choose **Retry request** to check the same request.

Find checks under **Scheduled** with the **Once** label. **New channel post**
identifies a check that will start its own thread. You can edit the time
or text, or cancel before the agent starts. To change the type or destination,
cancel and make a new request. Only the owner can manage a check after
editing it in the workbench.
Use **… → Reschedule follow-up** for a queued check, even during a temporary
disconnect if the connection and thread are unchanged. If it starts first,
open **Run history** to find the running conversation and its approvals.

A timer queues the check when due. A scan on restart and every minute
recovers missed timers. A busy thread, disconnection, safety checks or
Slack delivery can delay the reply. The server skips checks that miss
the 15-minute start window. Running checks and
approvals can continue past it. Check **Run history** after connection
edits, lost access, thread deletion or a site-wide pause.

## Manage conversations and delivery

**Set access.** Start without a workspace. If files are needed, bind a
dedicated workspace under **Advanced → Workspace** and review each change
or command. Threads with a different workspace cannot use the new binding. Under **Advanced →
Shared MCP servers**, choose global servers assigned to the selected
agent or an allowed task agent. Each agent
can use only its own selections. Review **Available in IM** and
**Excluded from IM**. Slack actions are filtered by tool name. Share only
tools and data suitable for every allowed member.

**Protect private work.** Check the [memory audience](workbench-memory.md)
before approving. Channels on one connection share IM agent files.
DMs can use only their own chat and session files. Ordinary workbench
memory stays separate. Local workbench replies
in a Slack session can inform later Slack responses.
Join the live run to guide its answer. For
private work, fork first. The copy uses ordinary permissions and starts
without the Slack workspace. Review pending calls in the original session.

**Inspect a conversation.** Search by topic, assistant, channel or DM
partner. **Rename** changes only the workbench title. Expand **earlier
messages** to see Slack context. **Copy** copies the displayed question
alone. For the original request, open **Traces → Request** on a model call.

**Read the reply.** The conversation shows the checked Slack answer below
the folded steps. Expand the steps for tool arguments and results. Open
the reply receipt below the answer to check each part or file. A truncated
Slack post still shows the full answer in the workbench.

For a one-time request, open the separate reminder or follow-up receipt
to check its current time, time zone and destination. A confirmation can
fail to reach Slack even when the reminder is scheduled. Check this
receipt before requesting another reminder.

**Check delivery.** Expand the receipt under a Slack reply to review its
parts. Choose **Review deliveries** in the conversation banner to find
unconfirmed and failed deliveries even on older pages. Expand a run in
**Sources and deliveries** for the full timeline. Use **Retry delivery
history** if loading fails. For active scheduled work, choose **Stop run**
to cancel.

For recent history, open **IM → Agents → … → Deliveries** or **Verify**.
Expand a delivery for its version, IDs and timestamps. An unconfirmed
receipt can mean the post already arrived.
Check the exact part in Slack before acting. A failed receipt offers
**Retry** only for a part that can be sent again. Review a refreshed
receipt before submitting another decision.

- **A finished run still appears active.** Look for `IM outcome pending recovery`
  and the run ID in server logs. Restore database access and keep the server
  running. It retries the write every minute. Stopped or expired approvals
  stay closed. Restarting loses unsaved answers. The server can recover a
  saved approval or mark the run interrupted. Check side effects before rerunning.
- **Slack receipt missing.** Match the account, channel, thread root and
  message before confirming a timestamp. A matching remote reference can
  resolve the send automatically. Retrying may duplicate a post.
  For an archived conversation, confirm the original post or abandon it.
  A new conversation can continue while you check.
  [Uncertain file shares](#send-a-long-answer-as-a-file) cannot be retried.
  Abandoning cancels remaining fragments. Neither action reruns tools or
  the model.
- **Queued request missing after restart.** Direct requests expire after
  more than an hour offline. The queue records online time once a minute.
  Approval waits while online do not count. [Automatic replies](../reference/protocol.md#automatic-channel-replies)
  have a shorter deadline and stay silent after an interrupted run.

Deleting a conversation keeps Slack messages, IM agent and chat memory. To disconnect,
choose **… → Disable** or use the editor's danger zone. Resolve open
deliveries before deleting the installation. Deletion removes IM agent and chat memory
and leaves visible sessions as read-only histories for their owner.
See the [IM protocol](../reference/protocol.md#im-connections-and-thread-delivery).

## Allow background work

Background work starts disabled. Under **Advanced → Background tasks**, select
permitted agents, including the bound agent for self-delegation. On that
agent, enable **Tools & access → Spawn subagents & background tasks**.
For workflows, select every step's agent and the workflow. Grants are
rechecked at each step, approval and retry.

For long commands, bind a workspace. Enable **Tools & access → Run long
commands in the background** on the agent and **Advanced → Workspace →
Background commands** on the installation. Review each command separately.
Commands run once. Check side effects before requesting another run.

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

- Have two members use one global definition. Verify that each
  draft starts empty, then connect different bots. Change the response
  mode and apply it to only one connection. Confirm the other keeps its
  previous version, grants and thread context. Check that only an admin sees
  the other connection's status without access to its settings or messages.
- Write distinct test notes in each bot's IM agent and chat memory. Check that neither
  can read the other's files or notes from ordinary agent memory.
- Verify bot identities, mismatched tokens and revocation. Revoked connections
  must block new work and old approvals.
- Test DMs, threaded replies, mentions of both bots, titles and stop controls.
- Check relay notifications for direct, quoted and code-block mentions.
  Verify fragment order and one final mention on long replies.
- Decide a harmless approval simultaneously in Slack and the workbench.
  Confirm one decision and one result.
- In Active mode, ask for two fictional meeting tasks and a session note
  without mentioning the bot. Leave the [memory proposal](#review-memory-proposals)
  pending while a second allowed member asks a follow-up. Check both
  replies for the work alone, without a note path or review status. Reject
  the note and confirm the file was never created.
- Enable private reviews with a channel member. Approve a new test note
  by DM, reject another in the workbench and verify both card edits.
  Check for one write. For direct mentions, verify that the original
  status changes in place without showing note contents or controls.
  Remove the reviewer from the channel before clicking a fresh card and
  verify no decision occurs.
- Test silence, scheduled posts, immediate thread replies and receipt
  recovery after disconnecting. Verify message metadata and session history.
- Check memory, workspace and MCP access for each member. Try the same
  agent in a workbench chat and an IM thread. Verify that personal Slack
  search appears only in the workbench chat.
- Pause automatic replies. Verify that mentions and DMs still work.
  Choose **Manage in Settings** to resume and test a new follow-up.
  Confirm that members can read the IM settings without editing them.
