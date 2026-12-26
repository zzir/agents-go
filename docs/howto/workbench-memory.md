# Organizing memory files

Open **Settings → Resources → Memory** for shared or personal files.
Find session notes in the conversation's **Context** panel.

| Where | Who can use the note |
|---|---|
| Personal (`user`) | Your agents across ordinary sessions. Slack runs cannot read it. |
| Agents (`agent`) | Ordinary sessions using that agent. |
| Global (`global`) | Agents in ordinary sessions. Models have read-only access. |
| Chats (`chat`) | All threads in one Slack channel or DM on the same installation. Deleting the last thread leaves the files in place. |
| Session (`session`) | One conversation, including after compaction or a context reset. |

IM runs use only session and chat files, even when a workbench user starts
a local turn in a Slack thread. Two bots installed from the same
[IM agent](workbench-im-slack.md#create-and-share-an-im-agent) have
separate chat files in the same Slack channel.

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

Personal and agent proposal switches control writes. Review each change
again if its files changed after the proposal. See
[permissions and limits](../reference/protocol.md#memories--apiv1memories).

## Review session notes

An administrator can select a **Memory curator** under
[System Agents](../tutorial/workbench.md#configure-system-agents).
In a personal conversation, finish any pending tool reviews and wait for
the run to end. Open **Context → Session memory → Organize session notes**.

If the workbench detects credentials in `notes.md`, remove them before
asking again. Review the configured provider before sending any content.
[Credential masking](../reference/protocol.md#system-agents) is best effort.

The curator first checks for new facts, decisions or changed tasks. If
nothing changed, there should be no proposal. Before saving `notes.md`,
check the diff for missing identifiers, lost facts, outdated decisions
and credentials. Choose **Save notes** to
apply the displayed changes or **Discard** to keep the current file.
If the conversation or file changes, request a fresh proposal. See the
[review contract](../reference/protocol.md#session-note-review) for data
sent to the provider and review limits.

## Manage files

- Select a file to preview it. Choose **Edit** or its menu for **Source**
  and **Delete file**. Select the memory name for the overview or **Files**
  on a phone.
- Hover or focus a row to reveal the trash button. Touchscreens always
  show it. Check the paths before confirming. **Clear chat memory**
  removes all files for that location.
- Find **Refresh** under **New file**. Read-only views show **Refresh**
  and **Source** separately.

## Upgrading

Existing files keep their paths. If a file and folder share a legacy name
such as `a` and `a/b`, open `a` and `a/` separately and rename the file.
For pre-IM builds, check the [database upgrade steps](workbench-deploy.md#upgrades-and-rollback)
before switching versions.
