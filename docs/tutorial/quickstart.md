# Quickstart

> **Pre-1.0 API notice.** Until v1.0.0 a minor release (v0.x.0) may rename or
> remove exported identifiers; a patch release never does — pin the minor.
> Breaking renames are batched, and the
> [release notes](https://github.com/zzir/agents-go/releases) carry every old
> spelling beside the new ([decisions §5.8](../explanation/decisions.md#58-breaking-changes-before-v1-require-a-minor-release)).

## Create a project

Use Go 1.27 or later. If you already use a split SDK release, see the
[upgrade steps](#upgrading-from-separate-sdk-modules).

```bash
mkdir my-agent && cd my-agent
go mod init my-agent
go get github.com/zzir/agents-go
export OPENAI_API_KEY=sk-...
```

## Create your first agent

Save the following as `main.go`. The triage agent uses each tutor's
`HandoffDescription` to choose a specialist. The provider supplies a
default model for all three agents. Choose a model your account can use
with the Responses API. For a `/chat/completions` endpoint, see
[Chat Completions](../howto/models.md#chat-completions).

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/models/openai"
)

func main() {
	ctx := context.Background()
	provider := openai.NewProvider().WithDefaultModel("gpt-6-luna")
	opts := agents.RunOptions{Model: agents.ModelOptions{Provider: provider}}

	historyTutor := &agents.Agent{
		Name:               "History Tutor",
		HandoffDescription: "Answers historical questions.",
		Instructions:       agents.StaticInstructions("Explain events in their historical context."),
	}
	mathTutor := &agents.Agent{
		Name:               "Math Tutor",
		HandoffDescription: "Helps with math problems.",
		Instructions:       agents.StaticInstructions("Explain how to solve the problem."),
	}
	triage := &agents.Agent{
		Name:         "Triage Agent",
		Instructions: agents.StaticInstructions("Hand off each question to the appropriate tutor."),
		Handoffs:     []agents.Handoff{agents.HandoffTo(historyTutor), agents.HandoffTo(mathTutor)},
	}

	res, err := agents.RunSync(ctx, triage, "What was the French Revolution?", opts)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(res.LastAgent.Name, res.FinalOutputString())
}
```

## Run the agent loop

```bash
go mod tidy
go run .
```

Look for `History Tutor` before the answer. Change the question to
`What is 15% of 80?` and run it again. The name printed by `res.LastAgent`
shows which agent answered after any [handoffs](../howto/handoffs.md).

## Return structured output

Try a typed answer from the history tutor. Replace the code from
`res, err := agents.RunSync(...)` through the print statement inside `main`
with the following snippet. Keep the call to `triage` so you can check which
tutor handled the question.

```go
type answer struct {
	Summary string   `json:"summary"`
	Sources []string `json:"sources"`
}

historyTutor.OutputType = agents.OutputType[answer]()

res, err := agents.RunSync(ctx, triage, "Who built the Colosseum?", opts)
if err != nil {
	log.Fatal(err)
}
if a, ok := agents.FinalOutputAs[answer](res); ok {
	fmt.Println(a.Summary, a.Sources)
} else {
	fmt.Println(res.LastAgent.Name, res.FinalOutputString())
}
```

See [Structured output types](../howto/agents.md#structured-output-types).

## Stream the run

Start again from the original `main.go`. Replace the same lines with the
loop below. `Run` starts work when you range over the stream. Watch the
agent change before the answer arrives.

```go
stream, _ := agents.Run(ctx, triage, "Tell me about the Roman Republic.", opts)
for event, err := range stream {
	if err != nil {
		log.Fatal(err)
	}
	switch e := event.(type) {
	case *agents.AgentUpdatedStreamEvent:
		fmt.Println("Agent:", e.NewAgent.Name)
	case *agents.RawResponsesStreamEvent:
		if e.Data.Type == agents.EventResponseOutputTextDelta {
			fmt.Print(e.Data.AsResponseOutputTextDelta().Delta)
		}
	}
}
fmt.Println()
```

The second return value is a [control handle](../howto/streaming.md#controlling-a-live-run)
for steering or stopping the run.

## Next steps

- [Add a function tool](../howto/tools.md#function-tools) with a typed argument struct.
- [Add a guardrail](../howto/guardrails.md#blocking-input-guardrails). Set `Blocking: true` to check input before the first model call.
- [Pause for approval](../howto/human_in_the_loop.md) and save the paused state to resume in another process.
- Explore [run options](../howto/running_agents.md#run-options), [results](../howto/results.md) and [runnable examples](examples.md).

## Upgrading from separate SDK modules

If your project uses v0.6.0 or an earlier release with separate SDK modules,
[replace any Anthropic imports](../howto/models.md#migrating-from-anthropic-messages)
before upgrading. Keep your other `github.com/zzir/agents-go/...` imports.
Retaining a submodule that the root module now provides can cause an
[`ambiguous import` error](https://go.dev/ref/mod#resolve-pkg-mod).

Update any direct [OpenAI Go imports to v4](../howto/models.md#the-openai-provider)
and remove local `replace` or `go.work` entries for the retired modules.
Set `VERSION` to a release tag or commit that includes the consolidation.
Run the following in the directory containing your application's `go.mod`.

```bash
: "${VERSION:?Set VERSION to the target tag or commit}"
sdk=github.com/zzir/agents-go
for pkg in mcp models/anthropic sandbox/docker sessions skills; do
    go mod edit -droprequire="$sdk/$pkg"
done
go get "$sdk@$VERSION"
go mod tidy
go test ./...
```

The loop removes both direct and indirect requirements from your `go.mod`.
If an old module returns, use `go mod graph` to find and upgrade the dependency
that still requires it.
