# Manage workbench settings in chat

Start with a private agent you own. A shared agent cannot manage settings.
Members can manage their own private resources and Slack bots. Only admins
can change site guardrails, global or private agent memory files and
sandboxes through these tools. Existing personal memory rules still apply.

## Grant only the actions you need

1. Edit the private agent. Choose a provider you own or a shared provider
   controlled by an active administrator. Check fallback routes too.
   Select specific skills or choose none.
2. Enable **Workbench management** and select actions for each resource.
   **List** searches summaries. **Read** opens a known ID. **Create**,
   **Edit** and **Delete** each permit a separate type of proposal.
   The form suggests related checks. Clear any you do not need.
3. Save and start a new direct conversation. Grants do not follow a
   handoff, a workflow, a scheduled task or a message from Slack.

For example, grant **List** on providers and **Create** on agents.
Ask the agent to list providers, then propose a private agent using one
of those IDs. You can do this without exposing provider details. To
edit an existing agent by name, add **List**, **Read** and **Edit** on
agents. Check the [full resource table](../reference/protocol.md#workbench-management).

## Review a change

Check the operation, target, before and after values and side effects.
For example, a routing change may affect a live Slack installation.
Remove explicit references before deleting a dependency. Follow the handoff
chain too. If an edit would change a management agent indirectly, make it
yourself in settings. For workflows, include the existing step ID on every
rename or move. A workflow used by a live bot must keep its steps within
that bot's task permissions.

Before removing an agent or disabling its Slack memory support, rebind
any IM definitions, installations and task grants. A chat proposal cannot
disconnect a bot. Review any triggers and pending session orders that would
be removed. Deleting an agent with memory files also requires **Delete** on
memory. Remove those files yourself if you do not delegate that permission.
Editing an imported skill can stop future sync. Changing a discovered skill
can affect other ordinary runs.

Choose **Approve once** or reject the change. In OAuth mode decide from
your signed-in browser session. Every client with the static token shares
one identity. If the configuration or its dependencies changed, inspect
the current state and request a fresh proposal. After a disconnect, check
the saved configuration and audit record before asking for another write.

## Complete setup yourself

- **Providers and MCP**. Check the exact destination and the
  [deployment trust boundary](workbench-deploy.md#trust-boundary).
  Enter credentials or complete OAuth in settings. Disable and disconnect
  an MCP server before changing it in chat. Verify selected tools and
  read-only trust before reconnecting.
- **Slack**. Read the IM definition to obtain its version, then request
  a disabled connection. Review the audience, workspace, approval rules,
  tools and scheduled work. Follow the [Slack guide](workbench-im-slack.md)
  to install and verify the bot. Activate it or apply a newer definition
  yourself. Removing the definition does not uninstall existing copies.
  Deleting a stopped connection removes shared files and delivery state
  and leaves the conversation history detached and read-only.
- **Sandboxes**. Check the host, image or template, network and limits.
  Enter a fresh E2B key only in the password field for the reviewed
  service. Resolve the other calls in that pause first. Request changes that
  need distinct credentials in separate turns. Never paste credentials into
  chat. Changing runtime settings
  can replace instances and close terminals after the save. A rename or
  prompt-only edit keeps them. Run live tests separately.

## Withdraw access

Disable the grant before sharing or transferring the agent. Start a
new conversation after a permission, owner or route change. Old management
chats stay protected. The workbench skips automatic titles for these
chats and disables separate summary, note, skill draft and manual
compaction requests. Automatic compaction inside the authorized run
uses the same provider checks. Start an ordinary chat for tasks that
need a separate model to process the transcript.

When upgrading from workflow authoring, follow the
[workflow migration steps](workflows.md) and review
[rollback constraints](workbench-deploy.md#upgrades-and-rollback).
