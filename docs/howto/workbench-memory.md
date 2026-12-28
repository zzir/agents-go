# Organizing memory files

Open **Settings → Resources → Memory** to manage shared or personal files.
Open **Context** in a conversation to inspect the current files. The lists
can change after the last model request. Expand a file to read it or
refresh a section to check for updates.

In a Slack channel, **Channel memory** covers all threads in that channel.
**IM agent memory** covers all authorized channels on the same connection.
In a direct message, **DM memory** replaces both sections. These shared
files are read-only in Context. **Session memory** stays with the current
thread. Session summaries and memory suggestions are for ordinary chats.

| Where | Who can use the note |
|---|---|
| Personal (`user`) | Your agents across ordinary sessions. Slack runs cannot read it. |
| Agents (`agent`) | Ordinary sessions using that agent. |
| Global (`global`) | Agents in ordinary sessions. Models have read-only access. |
| IM Agents (`im_agent`) | All authorized channels on one Slack connection, including channels added later. DMs cannot use it. |
| Chats (`chat`) | All threads in one Slack channel or DM on the same installation. Deleting the last thread leaves the files in place. |
| Session (`session`) | One conversation, including after compaction or a context reset. |

Open **IM Agents** and select a connection by name and ID to manage its
shared files. Channel tools see those files under `agent/`. Ordinary
Workbench agent files stay separate. Two connections using the same
[IM agent](workbench-im-slack.md#create-and-share-an-im-agent) share no
files. [Choose the destination when reviewing a Slack addition](workbench-im-slack.md#remember-a-fact-across-threads).

For automatic channel replies in **Active** mode, the connection owner
[reviews proposed changes](workbench-im-slack.md#review-memory-proposals)
under **IM → Agents** after delivery. Eligible changes can also go to a
[designated reviewer](workbench-im-slack.md#send-private-requests-to-a-designated-reviewer)
by DM. Files stay unchanged until approval.

## Create and use a file

1. If the index is missing, open the **New file** menu and choose
   **Create MEMORY.md**. Add stable facts and links to topics.
2. Choose **New file** and enter a path such as `topics/releases.md`.
   Folders appear automatically. Edit the path to move a file.
3. Enable **Tools & access → Memory & sessions → Memory tools** in the agent
   editor. Ask the agent to read a topic and check **Context**.

With a reader, each shared or personal scope contributes its index and
up to 100 paths in an 8 KiB listing. `memory_view` can read unlisted files.
Without a reader, the model receives up to 512 KiB of contents per scope,
index first. Both modes report omissions.

Personal and agent proposal switches control ordinary workbench writes. Review each change
again if its files changed after the proposal. See
[permissions and limits](../reference/protocol.md#memories--apiv1memories).

## Review session notes

An administrator can select a **Memory curator** under
[System Agents](../tutorial/workbench.md#configure-system-agents).
Finish pending tool reviews and wait for the run to end. Open **Context →
Session memory** in your own conversation. Decide which information to send
to the configured provider.

- **Organize session notes** uses new messages and `session/notes.md`.
  Check the proposed changes for missing identifiers, lost decisions and
  outstanding work before choosing **Save notes**.
- **Suggest personal preferences** uses only your new messages and your
  personal `MEMORY.md`. Enable **Memory tools** and **Model may propose
  personal memory** on the conversation's agent to offer this action.
  Keep one durable preference per `- ` line. Verify that it belongs in
  future chats, then choose **Save personal memory** or **Replace preference**.
  You can edit approved preferences in **Settings → Resources → Memory →
  Personal**. Other conversations can use them without reading this chat.

Expand **Session notes** or **Personal preferences** above the proposed
changes to see the target file. If loading notes or a summary fails,
choose **Retry** to read it again.

For example, a deadline for a single report belongs in the session. A
request to use metric units in all future chats can become a personal
preference. A correction should replace the old preference and leave
unrelated lines intact. **Discard** keeps the file and lets you retry.
If another chat updates the file first, choose **Refresh proposal** and
check the new diff. A stale proposal cannot overwrite that update.

The two actions track progress independently. Start the same action again
if more messages remain. A batch with no suggested changes advances
automatically. Nothing writes memory without your approval. The curator
does not revisit earlier messages after you edit a file manually.

Remove detected credentials from the target file before trying again.
[Credential masking](../reference/protocol.md#system-agents) is best effort.
See the [review contract](../reference/protocol.md#session-note-review)
for data sent to the provider and review limits.

## Manage files

- Select a file to preview it. Choose **Edit** or its menu for **Source**
  and **Delete file**. Select the memory name for the overview or **Files**
  on a phone.
- Hover or focus a row to reveal the trash button. Touchscreens always
  show it. Check the paths before confirming. **Clear chat memory**
  removes all files for that location. **Clear IM agent memory** clears
  the selected connection’s shared root. Both leave conversations intact.
- Find **Refresh** under **New file**. Read-only views show **Refresh**
  and **Source** separately.

## Upgrading

Existing files keep their paths. If a file and folder share a legacy name
such as `a` and `a/b`, open `a` and `a/` separately and rename the file.
For pre-IM builds, check the [database upgrade steps](workbench-deploy.md#upgrades-and-rollback)
before switching versions.
