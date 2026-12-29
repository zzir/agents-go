# Sessions

Reuse a session to [carry history between runs](#session-semantics).

```go
sess := session.NewInMemorySession()
opts := agents.RunOptions{
	Conversation: agents.ConversationOptions{Session: sess},
	Model:        agents.ModelOptions{Provider: p},
}
for _, question := range []string{"What city is the Golden Gate Bridge in?", "What state is it in?"} {
	res, err := agents.RunSync(ctx, agent, question, opts)
	if err != nil {
		return err
	}
	fmt.Println(res.FinalOutputString())
}
```

## Three layers

`session.Storage` reads and writes entries. `session.Session` selects the
active history, and a [projector](#projection-what-the-model-reads) maps
entries to model input. A separate [`session.Repo`](#managing-many-sessions)
manages session lifecycles. See the [architecture](../explanation/architecture.md#sessions-are-three-layers)
and [package reference](https://pkg.go.dev/github.com/zzir/agents-go/agents/session).

Each entry has a kind that determines how the session uses it.

| Kind | What it holds |
|---|---|
| `item` | A Responses item — the conversation itself |
| `annotation` | A notice for the reader, such as an error or cancellation |
| `compaction` | A checkpoint identifying folded entries and their replacements |
| `terminal` | Interactive terminal output |
| `update` | An amendment to an earlier entry's display ([below](#entries-are-append-only)) |
| `leaf` | A switch to a different [active branch](#branching) |

## Reading: cursors, not offsets

```go
cursor := session.Cursor{Limit: 50}
for {
	page, err := sess.Entries(ctx, cursor)
	if err != nil {
		return err
	}
	if len(page) == 0 {
		break
	}
	// Process the page before advancing the cursor.
	cursor.AfterSeq = page[len(page)-1].Seq
}
```

Use the last entry's `Seq` as the cursor. [Sequence numbers](../reference/spec.md#sequence-numbers)
can have gaps. A **negative** limit takes the most recent N entries.
[`ContextEntries`](../reference/spec.md#25c-session-layering) reads the active
branch, keeping compaction checkpoints and skipping entries they summarize.

Use `session.ItemText` to read one input item or `session.UserText` to
join user-authored text across a slice.

## Managing many sessions

A `session.Repo` owns which sessions exist, separately from what each one holds.

```go
repo := session.NewInMemoryRepo()                // or sessions.NewRepo(db)
sess, _ := repo.Create(ctx, session.CreateOptions{Title: "New session"})
list, _ := repo.List(ctx, session.ListOptions{})  // hidden sessions left out
```

`List` returns the most recently changed sessions first. Set `IncludeHidden`
to see background sessions and `Limit` to cap the results. Opening a
[missing session](../reference/spec.md#25e-session-lifecycles) returns
`session.ErrNotFound`.

## Optional storage capabilities

Implement `CompactionAware` if the store handles its own compaction.
Verify [storage contracts](../reference/spec.md#25c-session-layering)
with [`sessiontest`](testing.md).

## Projection: what the model reads

By default the model sees conversation items and summaries of
[compacted history](#run-level-compaction). To include terminal commands,
add a `session.Projector` for terminal entries.

```go
opts.Conversation.Projectors = map[session.EntryKind]session.Projector{
	session.EntryKindTerminal: func(e session.Entry) ([]agents.InputItem, error) {
		var p struct{ Command string `json:"command"` }
		if err := json.Unmarshal(e.Payload, &p); err != nil { return nil, err }
		return agents.InputItemsFromText("$ " + p.Command), nil
	},
}
```

Map a kind to `nil` to hide it. Checkpoints and updates have
[fixed handling](../reference/spec.md#25b-session-entries).
See [examples/projector](../../examples/projector/main.go).

## Entries are append-only

To update a tool card after a task finishes, append its new display by
call ID. If you have the entry ID, use `session.NewUpdateEntry` instead.

```go
upd, err := session.NewCallUpdateEntry(callID, agents.ItemDisplay{Text: "done"})
if err != nil {
	return err
}
if err := sess.Append(ctx, upd); err != nil {
	return err
}
```

Read with `session.FoldUpdates(entries)`. Updates can arrive before the
target, and the last update wins per field.

## Choosing an implementation

All backends use the same `*session.Session` API. Wrap a `session.Storage`
with `session.NewSession` or use `session.NewInMemorySession()` directly.

| Implementation | Storage | Dependencies | Package | Use when |
|---|---|---|---|---|
| `InMemoryStorage` | memory | none | `agents/session` | tests, short-lived chats |
| `sessions` (SQLite) | `.db` file | bun + driver | `sessions` | durable local history in one file |
| `sessions` (PostgreSQL) | server | bun + driver | `sessions` | concurrent processes, shared/production storage |
| `openai.ConversationsSession` | OpenAI server | openai-go | `models/openai` | history lives in the OpenAI Conversations API |

## Built-in implementations

### InMemorySession

`session.NewInMemorySession()` — goroutine-safe, process-lifetime history. Ideal for tests. Treat returned items as read-only (they share underlying pointers with the store).

### SQL sessions (SQLite / PostgreSQL)

The SDK's `sessions` package backs a `Session` with a SQL database via
[uptrace/bun](https://bun.uptrace.dev). Run `go mod tidy` after adding the
import to resolve the database drivers.

```go
import (
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/sessions"
)

// SQLite with the pure-Go driver.
db, err := sessions.OpenSQLite("file:agents.db")
if err != nil {
	return err
}
defer db.Close()

if err := sessions.CreateSchema(ctx, db); err != nil {
	return err
}
opts.Conversation.Session = session.NewSession(sessions.New(db, "user-123"))
```

For PostgreSQL, replace the SQLite connection setup with
`db := sessions.OpenPostgres(sqldb)` and manage the lifetime of your
`*sql.DB`. Schema creation and session binding are the same. See
[sessions/example](../../sessions/example/main.go).

One `*bun.DB` can serve many sessions, a repo and a task store. On SQLite,
`OpenSQLite`, `New` and `NewRepo` cap the pool at one connection. Each
`agent_entries` row belongs to a `(session_id, gen)` pair. Reopen a
repo-created session with `repo.Open(ctx, id)` because `sessions.New(db, id)`
uses a separate [direct scope](../reference/spec.md#25e2-the-entry-lifecycle-contract).

Run `sessions.CreateSchema` again when upgrading an existing database. It adds
`agent_session_floors` without rewriting entries. After `Clear`, this table
keeps only the session ID, generation and last sequence number until the next
append or deletion of that generation. An older version that already cleared
the entries left no sequence number to recover. For those sessions, start
with an empty [cursor](../reference/spec.md#sequence-numbers).

### OpenAI Conversations (server-side)

`openai.ConversationsSession` stores history **server-side** under an OpenAI conversation ID — there is no local store at all. The conversation is created lazily on first use unless you attach an existing one:

```go
import "github.com/zzir/agents-go/models/openai"

conv := openai.NewConversationsSession() // reads OPENAI_API_KEY; or pass option.WithAPIKey(...)
// conv.SetConversationID("conv_existing")             // resume a known conversation
// id, _ := conv.ConversationID(ctx)                   // read/create the server-side ID
sess := session.NewSession(conv)                       // it is a Storage; a run takes a *session.Session

opts.Conversation.Session = sess
res, err := agents.RunSync(ctx, agent, "Remember my name is Ada.", opts)
```

`Clear` deletes the remote conversation. The next use creates a new one.
Messages, calls and results round-trip, but server-specific item types
may not. The adapter strips `provider_data` and optional IDs, keeps
reasoning IDs and omits reasoning without an ID or `encrypted_content`.
See [examples/conversations](../../examples/conversations/main.go).

### Run-level compaction

Set a strategy on the run to shrink the model's input while retaining
the original entries.

```go
strategy := &compaction.PipelineStrategy{Strategies: []compaction.Strategy{
	&compaction.ToolResultStrategy{Trigger: compaction.TokensExceed(60_000)},  // summarize older tool calls
	&compaction.TruncationStrategy{Trigger: compaction.TokensExceed(100_000)}, // then whole exchanges
}}
opts.Compaction = agents.CompactionOptions{Compactor: compaction.New(strategy)}
```

`TruncationStrategy` drops the oldest groups first and keeps system
groups unless `DropSystem` is true. Leave `CompactionOptions.Points` at
zero for all [three compaction points](../reference/spec.md#25f-compaction).
Keep `CompactAtSavePoint` enabled for long tool loops.
See [examples/runcompaction](../../examples/runcompaction/main.go).

### When the estimate is wrong

Allow up to two retries when a model reports context overflow.

```go
opts.Exec.Overflow = agents.OverflowPolicy{MaxRetries: 2}
```

The [retry budget](../reference/spec.md#25g-context-overflow) spans
approval pauses. If the run has already retried once, resuming with
these options leaves one retry. Retries are off by default.

### Telling the model its budget

Show the model its remaining window without saving a notice in history.

```go
opts.Model.InputFilter = agents.ContextBudget{
	Window:   200_000, // the model's context window, in tokens
	Occupied: last,    // previous call's token count (int64), 0 = unknown
}.InputFilter()
```

For handoffs across models, set `WindowFor` to return the active agent's
window. `Window` is the fallback. The [notice](../reference/spec.md#budget-and-history)
requires known usage and window size and local control of the input.

### Searching what the model no longer sees

Add read-only tools to retrieve saved history, including compacted turns.

```go
agent.Tools = append(agent.Tools, history.Tools(history.For(sess), "")...)
```

1. Use `history_search` to search the active branch, newest first.
   Omit the query to list recent items. Pass `before` to page back.
2. Pass a result's `id` to `history_read`. For long items, use `offset`
   and `limit` to read a character range.

Use `history.Resolver` for other scopes such as background task transcripts.
Storage that omits folded entries from `Entries` must implement
`session.HistorySearcher`. See [examples/contextmanagement](../../examples/contextmanagement/main.go).

### Giving the model a memory

Mount each scope under a name. In this example the model can keep its own
working notes under `session/`. A change under `agent/` waits for approval.

```go
store := memory.NewInMemoryStore()
scopes := []memory.ScopeSpec{
	{Scope: memory.Scope{Kind: "session", ID: sessionID}, Name: "session", Writable: true,
		Describe: "this conversation's working notes; they survive compaction."},
	{Scope: memory.Scope{Kind: "agent", ID: "planner"}, Name: "agent", Writable: true, Approve: true,
		Describe: "what future conversations should know; a write waits for approval."},
}
agent.Tools = append(agent.Tools, memory.Tools(scopes, memory.Static(store))...)
```

Ask the model to call `memory_append` with
`{"path":"session/research/cities.md","text":"Lima"}`, then browse
`session/` with `memory_view`. Use the same tool on the file to read numbered
lines. For long files, pass `start_line` and `end_line` (inclusive, negative
counts from the end) or continue with the character `offset` shown in a
truncated result. Search a directory with `memory_search`, for example
`{"path":"session/research/","query":"lima"}`.

Use `memory_write` for whole files and `memory_edit` with `old_text` and
`new_text` for one exact replacement. To rename a file, give `memory_move` its
`path` and `to`, both under the same mount. A directory passed to
`memory_delete` removes its entire subtree. End the path with `/` to require
a directory. To resolve a legacy name collision, move the file first.

Leave `Writable` false for reference material. A writable mount with
`Approve` set follows the usual [approval flow](human_in_the_loop.md).
For a versioned review, decode the proposed tool arguments with
`memory.ParseChange`, capture `memory.TargetVersions` from the reviewed
listing, then supply that slice as `Change.Expected` in the store's `Apply`.
A stale proposal returns `memory.ErrConflict`. Check custom stores with
`memorytest.Run` ([memory contract](../reference/spec.md#memory)).

For dynamic mounts, pass a `memory.Resolver` that opens the appropriate store
and scope at call time. The [workbench](../reference/protocol.md#memories--apiv1memories)
uses this to bind notes to the session, agent and person.
`memory.Snapshot` renders a scope as a single bounded text for a reset.

### Letting the model reset its context

Give the model `new_context` to request a reset at the next save point.
The SDK compactor keeps system groups and the latest visible user message.
Use `ResetSummary` to carry notes into the new context.

```go
compactor := compaction.New(strategy)
compactor.ResetSummary = func(ctx context.Context) (string, error) {
	return memory.Snapshot(ctx, store, sessionScope, 20_000)
}
agent.Tools = append(agent.Tools, agents.NewContextTool())
opts.Compaction = agents.CompactionOptions{Compactor: compactor}
```

Use `compaction.New(nil)` for resets without automatic compaction.
Self-compacting stores handle [reset requests](../reference/spec.md#context-resets)
themselves. For the server's modes, see [workbench compaction](../reference/protocol.md#session-compaction).

## Recovering from a crash

If a crash leaves a tool call without a result, run `session.Recover`
before continuing. For a planned [approval pause](human_in_the_loop.md),
resume the saved `RunState` instead.

```go
report, err := session.Recover(ctx, sess, session.RecoveryPolicy{
	RetrySafe: agents.RetrySafeNames(agent.Tools),
})
if err != nil {
	return err
}
log.Printf("repaired %d calls, %d eligible for retry", len(report.Repaired), len(report.Retryable))
```

[Recovery](../reference/spec.md#25h-crash-recovery) appends an error result
for each interrupted call unless the policy marks it safe to retry.
It never reruns a tool.

## Session semantics

| Task | What to do |
|---|---|
| Check what survived cancellation | Read the [saved turns](../reference/spec.md#25-session-persistence-boundaries). On a stream, [`ItemsPersistedEvent`](streaming.md#the-persistence-event) confirms a save. |
| Resume an approval | Pass the same session to `ResumeRun`. Pending calls are saved with their results. |
| Change the next agent's input | Use a [handoff filter](handoffs.md#input-filters). The session retains the original conversation. |
| Limit initial history | Set `Conversation.HistoryLimit` to a positive entry count. The limit applies after compaction and keeps [Chat turns](../reference/spec.md#chat-completions) together. |
| Edit a question | Branch from its parent entry and send the corrected question. |

## Branching

To regenerate an answer, branch from the user's message. An empty item
slice requests a new answer. Passing `""` adds an empty user message.

```go
opts.Conversation.Session = sess
if err := sess.Branch(ctx, userEntryID); err != nil {
	return err
}
res, err := agents.RunSync(ctx, agent, []agents.InputItem{}, opts)
```

To show earlier answers, read the whole log and identify the active branch.

```go
all, _ := sess.Entries(ctx, session.Cursor{}) // everything, abandoned attempts included
leaf := session.LeafOf(all)                   // the active tip
path := session.ActiveBranchOf(all)           // root → leaf, the active branch only
```

A [branch switch](../reference/spec.md#25d-sessions-are-trees) appends a leaf
entry. Both attempts stay in the session. Stored entries without parent
links start separate roots, except for leaf moves.
Use `Entries` to inspect all roots.
Only the active path contributes to model context and history search.
See [examples/branching](../../examples/branching/main.go).

## Copying a branch into another session

Choose an entry ID from `Entries` and append the path to a fresh session.
Preserve entry IDs so display updates still reach their targets.

```go
all, _ := src.Entries(ctx, session.Cursor{})
path := session.PathToLeaf(all, "sess-1-e5") // or session.ActiveBranchOf(all)
dst.Append(ctx, path...)                     // dst: a fresh session
```

## Multiple sessions

One session = one conversation. Key sessions by conversation ID:

```go
func sessionFor(db *bun.DB, userID, threadID string) *session.Session {
	return session.NewSession(sessions.New(db, userID+"-"+threadID))
}
```
