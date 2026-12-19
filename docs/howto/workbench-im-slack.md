# Connecting Slack to the workbench

Use one internal Slack app per IM agent. You need permission to install apps
in the target workspace and an administrator account in the workbench.
The administrator who creates a connection can see its conversations,
including DMs, and its location memory. Tell members who that is and how to
request deletion.

## Install the Slack app

1. Open **IM → New IM agent**. Enter a name (up to 35 characters) and a
   description (up to 300). Select **Generate manifest → Copy JSON**.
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
   off to save a draft.

[Socket Mode](https://docs.slack.dev/apis/events-api/using-socket-mode/)
uses outbound HTTPS and WebSocket connections. Allow them through your
[proxy](workbench-deploy.md#outbound-proxy). Slack needs no inbound webhook
URL. Configure `AGENTS_SECRET_KEY` or `--secret-key-file` before saving to
encrypt the tokens at rest. Without a key the database stores them in plain
text. The workbench masks configured tokens in either mode.

## Check the installation

After you select an agent and enable the connection, refresh **IM**. Wait for
**connected**. Open **Edit** and verify the workspace, app and bot user IDs.
To rotate tokens, edit the same connection and replace the relevant value.
Use a new connection for a different workspace or bot.

- Send a DM from an allowed member. To continue, reply in the same thread.
  Each new top-level message starts another topic.
- Mention the bot in the test channel. Mention it again on every follow-up.
  Other messages in that thread can be included as context. Every channel
  member can see replies and approval notices. An attachment is shown by name
  only.
- Try stopping a long task. Slack shows a native stop control while processing
  when [agent sessions](https://docs.slack.dev/ai/agent-sessions/) are available
  and the app subscribes to `agent_session_stopped`. Check the thread for a
  fallback button if native status is unavailable.

## Diagnose a connection

| Symptom | What to check |
| --- | --- |
| `invalid_auth`, `account_inactive` or `link_disabled` | Check installation, revocation and Socket Mode settings. Update and save the connection after fixing them. |
| `app_identity_mismatch` | Both tokens must come from the same app. Check the bot's [app ID](https://docs.slack.dev/reference/methods/bots.info/) against the app that issued the app-level token. |
| `installation_or_access_mismatch` | Check the previously verified identity, whether another connection already uses it, and whether the owner and selected agent are still eligible. |
| Connected but silent | Check the Slack member ID, the allowlist, channel membership and event subscriptions. Use a bot-only installation. The connector requires the event's [authorization](https://docs.slack.dev/apis/events-api/) to identify the installed bot. |
| Missing permissions or history | Compare the installed scopes with the generated manifest, then reinstall after changes. DM verification uses [`im:read`](https://docs.slack.dev/reference/methods/conversations.info/). Thread history uses [`conversations.replies`](https://docs.slack.dev/reference/methods/conversations.replies/). |
## Add Slack approvers

In **IM → Edit → Approver member IDs**, enter the Slack IDs of the people
who can review requests in this app's conversations. They need access to the
original conversation. An approver can review a DM only when they are its
participant. Manage permission to ask questions separately under **Who can ask**.

Keep **Interactivity** enabled in the Slack app. Test with a harmless tool
request that needs approval. The card in the thread offers **Approve** and
**Reject** for one call. Verify the action before approving it. If the public
summary gives too little detail, ask the workbench owner to review it in
the session. Sensitive proposals can require workbench review. Once the
decision is recorded or expires, the old buttons lose their authority.

## Let one app ask another

1. Connect two internal apps to the same Slack workspace. Invite both bots
   to the same test channel. Allow the original member and channel on both.
2. To let Researcher ask Analyst, edit **Analyst → Incoming Slack relays**
   and select **Researcher**. Grant the reverse direction separately if needed.
3. In that channel, ask Researcher to request a check from Analyst. Use the
   exact, unique workbench name in a direct request on a separate line,
   such as `@Analyst please verify the total` or `请 @Analyst 核对总数`.
   Check the last reply fragment for the live Slack mention and look for
   Analyst's reply in the same thread.

Relays require Slack to send an [app mention](https://docs.slack.dev/concepts/agent-design/).
Plain references, quoted requests, code and DMs do not start a relay.
The default limit is six handoffs per thread after a human mention.
Set **Slack relay limit** to zero to turn off relays.

## Manage conversations and delivery

Choose an agent with memory tools enabled. Start without a workspace. If
you need files, bind a dedicated workspace and review each proposed change
or command. Existing threads retain their workspace. Share only team MCP
servers whose tools and data are appropriate for every allowed member.

In an IM conversation a new workbench turn replies locally. Its contents
can still inform a later Slack response. To affect a live Slack answer,
explicitly join that run. To work privately, fork the session first. The
copy uses ordinary permissions and starts without the Slack workspace.
Review pending tool calls in the original session.

If a reply is missing, inspect **IM** for the affected installation. Match
the account, channel, root and message before confirming the posted timestamp.
A matching remote reference can clear an unknown send automatically. When
you cannot establish receipt, retrying may duplicate a post. Abandoning
cancels the remaining fragments. Neither action repeats model or tool work.
Check external effects before requesting a new run after an interruption.

Deleting a conversation leaves Slack messages and location memory in place.
Manage shared files under **Memory**. Disable the installation and resolve
open deliveries before deleting it. Deletion removes its location memory
and leaves visible sessions as read-only histories for their owner.
