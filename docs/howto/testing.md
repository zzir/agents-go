# Testing your agents

Use a scripted `agents.Model` to test instructions, tool calls and results
without an API key. The runner executes the real tools. Replace any tool
that could cause unwanted side effects in a test.

## A scripted model

Implement both `Model` methods. `agents.RunSync` calls `Respond` and
`agents.Run` calls `StreamResponse`. This example scripts only `Respond`.

```go
type scriptedModel struct {
	responses []*agents.ModelResponse // one per turn
	calls     int
}

func (m *scriptedModel) Respond(ctx context.Context, req agents.ModelRequest) (*agents.ModelResponse, error) {
	res := m.responses[m.calls]
	m.calls++
	return res, nil
}

func (m *scriptedModel) StreamResponse(ctx context.Context, req agents.ModelRequest) iter.Seq2[*agents.ResponseStreamEvent, error] {
	panic("this test suite only runs RunSync")
}
```

A turn's `ModelResponse` holds Responses-API output items: an assistant message
ends the run with that text as final output; a function-call item makes the run
execute your tool for real and feed its return value to the next scripted turn.
So "call the tool, then answer" is a two-response script.

Point the run at it with `ModelOptions.Override` and no provider is ever
consulted:

```go
res, err := agents.RunSync(context.Background(), newAgent(), "the answer?",
	agents.RunOptions{Model: agents.ModelOptions{Override: model}})
```

Handoff targets share the override. An explicit `Agent.ModelImpl` takes
[precedence](models.md#choosing-models-per-agent), so replace or clear
any real model instances before running an offline test.

Worth asserting beyond the final output: that the script was fully consumed (a
run that stopped earlier than the test assumed is exactly what a test should
catch), and — for order-sensitive tests — the kinds of `res.NewItems` in
sequence.

## When not to fake the model

A fake model stands in for the model. It does not stand in for anything else,
on purpose — a test that stubs out the run loop is testing the stub.

- **Testing a tool in isolation?** Call it directly. A `Tool`'s
  function is an ordinary Go function; you do not need a run to exercise it.
- **Testing against the real API?** Use a real provider and mark the test so it
  can be skipped without a key. Keep those few and separate from the fast suite.
- **Writing a `Model` implementation?** Run it through
  `modelkit/conformancetest` — the golden matrix every in-repo backend passes —
  plus tests against the provider's wire format. A scripted fake is a consumer
  of the `Model` interface, not a conformance suite for it.
- **Writing a session backend?** Run `agents/session/sessiontest` against it:
  `StorageConformance` for the `session.Storage`, `RepoConformance` for the
  `session.Repo` ([spec §2.5e2](../reference/spec.md#25e2-the-entry-lifecycle-contract));
  `examples/testing/storage_test.go` shows the two calls.

The worked version of this page is [examples/testing](../../examples/testing) — a scripted model, the agent's real tool, and a test that asserts both the answer and that the script was fully consumed. It needs no API key: `go test ./examples/testing`.
