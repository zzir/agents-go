# Guardrails

A guardrail inspects a run at one or more **stages** and decides whether to let
it proceed, substitute the content, or halt. [`agents.Guardrail`](https://pkg.go.dev/github.com/zzir/agents-go/agents#Guardrail)
is a name, the stages it inspects, an optional `Blocking` flag and a `Run` func.

There is one guardrail type for every stage. A content scanner that should see
the input, the tool arguments and the final output is **one value**, not three:

```go
scanner := agents.Guardrail{
    Name:   "pii",
    Stages: []agents.GuardrailStage{agents.StageInput, agents.StageToolInput, agents.StageOutput},
    Run: func(ctx context.Context, rc *agents.RunContext, p agents.GuardrailPayload) (agents.GuardrailDecision, error) {
        if containsPII(p) {
            return agents.Trip("pii detected"), nil
        }
        return agents.Allow(nil), nil
    },
}
```

## Stages

| Stage | When it runs | What it inspects |
|---|---|---|
| `StageInput` | Before or alongside the first model call, then before recording input from `Steer`, `NextTurn` or `FollowUp` | `p.Input` |
| `StageOutput` | After the final output is produced, before it is persisted | `p.Output` |
| `StageToolInput` | Before the tool runs, on the raw argument JSON | `p.ToolName`, `p.Arguments` |
| `StageToolOutput` | After the tool runs, before its result reaches the model | `p.ToolName`, `p.Output` |

Use `p.ToolCallCount` at either tool stage to require a call to run alone.
It includes every function call in the original response, even if another
call needs approval. See the [guardrail example](../../examples/guardrails/main.go).

## Decisions

| Decision | Effect |
|---|---|
| `Allow(info)` | Proceed unchanged. |
| `Replace(msg, info)` | Substitute `msg` for the inspected content and continue. |
| `Trip(info)` | Halt the run with a `*GuardrailTripwireError`. |

**`Replace` does not redact history.** Replacing initial input changes the
model's view, including loaded history. The session keeps the original new
input. An output replacement changes `FinalOutput` while the original message
remains in the session and `NewItems`. Injected input is screened before
storage. See [guardrail timing](../reference/spec.md#26-guardrails).

`OutputInfo` rides along on every decision, including `Allow`, so callers can
read a guardrail's diagnostics whether or not it fired.

## Placement decides scope

| Where | Scope |
|---|---|
| `RunOptions.Guardrails` | The whole run, consulted first at every stage. |
| `Agent.Guardrails` | That agent's turns. Tool stages cover **every** tool the agent exposes. |
| `Tool.Guardrails` | That tool only. Only its tool stages are consulted. |

## Blocking input guardrails

By default a `StageInput` guardrail runs **concurrently** with the first model
call; a tripwire cancels that call, so the run fails without waiting for it.

Set `Blocking: true` to make it a gate that runs to completion first. Use this
when a tripwire must prevent any token spend at all:

```go
agents.Guardrail{
    Name:     "gate",
    Stages:   []agents.GuardrailStage{agents.StageInput},
    Blocking: true,
    Run:      ...,
}
```

Injected input always waits for its checks before recording. Other stages
ignore `Blocking`.

## Ordering

The runner lists run-level guardrails before the agent's. Output checks
and each group of input checks run concurrently and fail fast. Within a
group the first declared replacement wins. Tool checks run in order and
stop at the first `Replace` or `Trip` ([spec §2.6](../reference/spec.md#26-guardrails)).

## Inspecting results

Every consulted guardrail produces a `GuardrailResult`, allowing decisions
included:

```go
res, err := agents.RunSync(ctx, agent, "hi", opts)
if err != nil {
    log.Fatal(err)
}
for _, g := range res.GuardrailResults {
    fmt.Println(g.Stage, g.Guardrail.Name, g.Decision.Action, g.Decision.OutputInfo)
}
```

Filter by `g.Stage` for one stage. Tool-stage results also carry `ToolName`,
`ToolCallID` and `Arguments`.

Results survive a human-in-the-loop pause: `RunState.GuardrailResults` carries
them across serialization, so a resumed run still reports them. The
serialization is lossy — a decoded result holds a name-only stub guardrail,
because the live `Run` func does not round-trip.

## Errors vs tripwires

A guardrail returning an **error** aborts the run with that error: the guardrail
itself failed. A guardrail returning `Trip(...)` aborts with a
`*GuardrailTripwireError`: the guardrail worked and the content was rejected.

```go
var tw *agents.GuardrailTripwireError
if errors.As(err, &tw) {
    fmt.Println(tw.Stage(), tw.Result.Guardrail.Name, tw.Result.Decision.OutputInfo)
}
```

A panicking guardrail is recovered and reported as that guardrail's error — it
never crashes the process.

A refused final output is not saved to the session. When the refused turn ran
a tool (`ToolResult.Terminate`), the turn is saved with the tool's output
replaced by a notice, so the next run knows the tool already ran
([spec §2.5](../reference/spec.md#25-session-persistence-boundaries)).

A runnable program covering all of this — one guardrail across three stages, plus a `Blocking` gate — is [examples/guardrails](../../examples/guardrails/main.go).

## Check new input and handoffs

Use `p.NewInput` to scan just the submitted batch. Use `p.Input` to include
loaded history at run start. To gate each handoff, set
`ExecOptions.RunHandoffInputGuardrails` and attach input checks to targets.
The target checks its filtered request synchronously, including history
retained by the filters. Both fields contain that view. A replacement
becomes the target's local input. If that call overflows, the target checks
the rebuilt input again before retrying. See the [example](../../examples/guardrails/main.go).
