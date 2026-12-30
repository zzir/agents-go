# Human-in-the-loop

Some tools should not run without a human's sign-off. Mark a tool as requiring approval and the run **pauses before executing it**: you get the pending calls back, record approve/reject decisions, and resume — in the same process or, via serialization, in a completely different one.

## Requiring approval

```go
deleteRepo := agents.NewTool("delete_repo", "Permanently delete a repository.",
	func(ctx context.Context, tc *agents.ToolContext, args deleteArgs) (string, error) {
		return doDelete(args.Name)
	})
deleteRepo.NeedsApproval = true
```

Or decide per call from the arguments:

```go
deleteRepo.NeedsApprovalFunc = func(ctx context.Context, rc *agents.RunContext, argsJSON, callID string) (bool, error) {
	return strings.Contains(argsJSON, `"prod"`), nil // only prod deletions need approval
}
```

## The interrupt → decide → resume loop

A direct approval request pauses the entire batch before any tool runs.
A [nested agent](../reference/spec.md#28-nested-agent-as-tool-attribution)
can pause after sibling tools have run. Resume skips those completed calls.

```go
res, err := agents.RunSync(ctx, agent, "delete the prod repo", opts)
if err != nil {
	log.Fatal(err)
}

for len(res.Interruptions) > 0 {
	for _, item := range res.Interruptions {
		fmt.Printf("approve %s(%s)? ", item.ToolName, item.Arguments)
		if askHuman() {
			res.State.Approve(item, false)
		} else {
			res.State.Reject(item, false, "denied by operator")
		}
	}
	res, err = agents.ResumeRunSync(ctx, res.State, opts)
	if err != nil {
		log.Fatal(err)
	}
}
fmt.Println(res.FinalOutputString())
```

- `RunResult.Interruptions` lists the pending calls (`ToolName`, `CallID`, raw `Arguments`).
- `RunResult.State` is the resumable `*RunState`; record decisions on it with `Approve` / `Reject`.
- `Reject`'s message (default: `"Tool execution was not approved."`) is sent to the model as the tool output so it can adapt.
- Pass `always=true` to `Approve`/`Reject` to apply the decision to **future calls of that tool by the same agent** in the run; a decision recorded for one call still wins over it.
- A resumed run can pause again (new approval-gated calls), hence the loop. The turn budget continues counting from where the run paused.
- Streams pause the same way: range to the end, read `Interruptions`/`State` off the `*RunCompletedEvent`'s result, and resume with `ResumeRun` (a stream) or `ResumeRunSync` (the result alone). `ResumeRunWith(ctx, state, opts, ctrl)` resumes on a `RunControl` you already hold instead of minting a new one, so a stop requested through it and input queued on it carry into the resumed run — what a middleware resuming in-chain does with the `Control` it received in `RunInput`. The resumed stream does not re-emit the paused turn's own items — it picks up with the approved tools' outputs and every later turn.
- Once a call has an explicit approve/reject decision, resuming does **not** re-invoke `NeedsApprovalFunc` for it — the checker's side effects and errors cannot re-fire for an already-resolved call.

## Pre-approval guardrails

By default a tool's [input guardrails](guardrails.md#placement-decides-scope) run only after approval, right before execution. `RunOptions.Exec.PreApprovalToolInputGuardrails` also runs them **before** the approval interruption is surfaced:

```go
res, err := agents.RunSync(ctx, agent, input, agents.RunOptions{
	Exec: agents.ExecOptions{PreApprovalToolInputGuardrails: true},
	// ...
})
```

`Replace` sends the guardrail's message to the model as the tool output,
skipping approval and execution. `Trip` stops the run. Calls that pass
repeat the checks immediately before execution after approval.

For an agent used as a tool, pass the specific interruption object to
`State.Approve` or `State.Reject`. One-time choices stay with the child
that paused, even if a sibling or parent uses the same tool name and ID.
After restoring a run, take the interruption from the restored state.

## Approvals across processes

`RunState` serializes to JSON, so the approval can happen hours later in another process (a ticket queue, a Slack button, …):

```go
// Process A: pause and persist
data, _ := json.Marshal(res.State)
store.Save(runID, data)

// Process B: restore, decide, resume
state, err := agents.RunStateFromJSON(data, map[string]*agents.Agent{
	"assistant": assistant, // every agent that participated, by name
})
if err != nil { … }
state.Approve(state.Interruptions[0], false)
res, err := agents.ResumeRunSync(ctx, state, opts)
```

Use the same [RunState schema](../reference/spec.md#resuming-a-paused-run)
in both processes. Finish pending runs before switching schemas.

Rebuild the executable agents in the new process. By default,
`RunStateFromJSON` uses each saved agent name to look up its `*Agent`.
Include every agent that participated in the run, including nested tools.

The state also keeps queued input and the server
conversation cursor ([spec §2.11b](../reference/spec.md#211b-run-control)).
The original `MaxTurns` wins over `RunOptions.Exec.MaxTurns` on resume.
A saved zero selects the default. Restored items retain `Kind` and
`Display()`. Their `Raw` field is nil.

### Agents with the same name

If two agents in the pause share a name, default serialization fails.
Give each a stable key using the agent pointers passed to the runner
after applying any transforms.
For example, two agents named `Helper` can use distinct configuration IDs.

```go
data, err := res.State.MarshalJSONWithAgentKeys(map[*agents.Agent]string{
    entry:  "team-42",
    target: "shared-17",
})
if err != nil { return err }
store.Save(runID, data)

// After a restart, use the same keys with the rebuilt agents.
state, err := agents.RunStateFromJSON(data, map[string]*agents.Agent{
    "team-42":   rebuiltEntry,
    "shared-17": rebuiltTarget,
})
if err != nil { return err }
state.Approve(state.Interruptions[0], false)
```

Use the keyed method at every pause. If a store also holds older
name-based states, record which registry to use with each pause.
See the [runnable example](../../examples/hitl/main.go). The
[workbench](../reference/protocol.md#approvals--apiv1approvals)
handles configuration IDs automatically.

### Rebuilding transformed agents

Rebuild each agent with its tools and approval policies before restoring
the run. The registry supplies the live agent objects. A serialized pause
cannot recreate a tool handler or its dependencies.

Use `RunState.Extra` for application data that travels with the pause.
For example, set `res.State.Extra["app:ticket"]` to a JSON-encoded ticket ID
before marshaling the state. Initialize the map if it is nil and preserve
other keys. Read the same key after `RunStateFromJSON`. Persist any updates
that must survive a crash between pauses separately.

## Sessions and approvals

With a [Session](sessions.md), pass the same `Session` in `ResumeRun`'s options; what is saved at the pause and what is held back until resume is [Session semantics](sessions.md#session-semantics).
