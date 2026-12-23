# Organizing memory files

Open **Settings → Resources → Memory**. Choose Personal for facts specific to you,
an agent for facts shared by everyone using it, or Global for site-wide
guidance. Your permissions determine which files you can change.

1. If the index is missing, open the arrow next to **New file** and choose
   **Create MEMORY.md**. Add stable facts and links to topic files.
2. Choose **New file** to write a topic such as `topics/releases.md`. Folders
   appear with the first file inside them. Edit a path to move a file.
3. In the agent editor, enable **Tools & access → Memory & sessions → Memory tools**.
   Ask it to read a topic and check
   **Context** to see what the run received. Use the session tree there
   for working notes that belong to one conversation.

Select a file in the tree to preview it. Choose **Edit** to change the file
or open the arrow next to it for **Source** and, if permitted, **Delete file**.
Select the memory name in the path to return to the overview. On a phone,
**Files** takes you back to the tree.

To delete a file or folder, hover over its row or focus it with the keyboard
to reveal the trash button. On touchscreens the button stays visible.
Review the paths in the confirmation before deleting.

To update the file list, choose **Refresh** from the **New file** menu.
In read-only memory, **Refresh** and **Source** appear as separate buttons.

Each shared or personal mount holds 200 files. The index can use 8 KiB
and other files 64 KiB each. A session has 100 files of up to 1,000,000
bytes. It keeps its existing reset snapshot budget.

## Upgrading

The memory change alone leaves existing rows in place. The [Slack schema](workbench-deploy.md)
requires a fresh database when upgrading from a pre-IM build. Export any
memory files you need and preserve a backup first.

With a reader installed, each eligible mount
contributes its index and up to 100 other paths within 8 KiB of directory
text. Old files without an index remain readable with `memory_view`.
Without a reader the agent receives up to 512 KiB of bodies per mount,
index first. Omitted files are counted. Inspect conflicting legacy keys
like `a` and `a/b` by opening `a` and `a/` separately. Rename the file
to resolve the conflict.

The agent and personal proposal switches affect writing only. A proposal
shows the change before approval. Recheck any proposal whose files changed.
See the [memory API](../reference/protocol.md#memories--apiv1memories).
