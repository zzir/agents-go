<div align="center">

# agents-go workbench

**Agent went wrong? See what the model saw, replay it, fork it.**

Local, one binary, no account. Your own model keys. MIT.

[![Release](https://img.shields.io/github/v/release/zzir/agents-go)](https://github.com/zzir/agents-go/releases)
[![CI](https://github.com/zzir/agents-go/actions/workflows/ci.yml/badge.svg)](https://github.com/zzir/agents-go/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/zzir/agents-go/agents.svg)](https://pkg.go.dev/github.com/zzir/agents-go/agents)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

[Get started](#get-started) ·
[What you get](#what-you-get) ·
[Docs](docs/) ·
[Examples](docs/tutorial/examples.md)

</div>

![A session with the Inspector open beside it: the trace of one run, a generation expanded](cmd/agents-server/screenshot.png)

## Get started

Download `agents-server` from [Releases](https://github.com/zzir/agents-go/releases), then:

```bash
./agents-server
```

Open `http://127.0.0.1:9527` and paste the token it printed. The first
session needs only the binary, a browser and a model provider.

1. Choose **Connect a model** and [add a provider](docs/tutorial/workbench.md#add-a-provider-and-an-agent).
   If one is already available, choose **Create an agent**.
2. Name the agent, pick a model or enter its ID, then choose **Create and
   start session**.
3. Send a message. Open **… (More response actions)** below the reply.
   Choose **Trace** to inspect the model call or **Replay** to edit a
   recorded request and compare the results.

## What you get

- **Transcript** keeps completed turns after cancellation and pending approvals across restarts. Queue a message to steer a live run.
- **Traces** show model calls, tools, handoffs and guardrails with timing, token usage and errors.
- **[Replay](docs/tutorial/workbench.md#replay-a-model-call)** compares one edited model call with the original. Tools stay idle and the session stays unchanged.
- **Context** shows measured token usage and estimates the next request. Enable history tools to search compacted turns and [memory files](docs/howto/workbench-memory.md) to keep notes across runs.
- **Fork** continues a conversation in a new session. **Regenerate** tries another answer in the same session. For regular chats, both share the original workspace files.
- **Approvals** let you review tool calls and reject them with a reason. For commands, you can approve once or grant trust for the session.
- **[Sandboxes](docs/tutorial/workbench.md#give-it-a-sandbox)** run commands in Docker on a local or remote daemon, or in an E2B-compatible service.
- **[Slack](docs/howto/workbench-im-slack.md)** supports [personal search](docs/howto/workbench-im-slack.md#connect-personal-slack-mcp) in workbench chats. [Share IM agents](docs/howto/workbench-im-slack.md#create-and-share-an-im-agent) while keeping each Slack connection private. A bot can [answer mentions or join relevant discussions](docs/howto/workbench-im-slack.md#choose-when-to-reply) and [schedule reports](docs/howto/workbench-im-slack.md#schedule-a-slack-message).

The workbench also supports [MCP servers with OAuth](docs/howto/mcp-oauth-troubleshooting.md), Agent Skills, background
tasks, [workflows](docs/howto/workflows.md), [images](docs/howto/attachments.md)
and [team sign-in](docs/howto/workbench-auth.md). Back up your database
before upgrading. [Incompatible schema changes](docs/howto/workbench-deploy.md#upgrades-and-rollback)
require a fresh database.

## Embed the runtime

Use the same runner in your Go program independently of the workbench.

```bash
go get github.com/zzir/agents-go
```

One SDK version covers the runner, model providers, MCP, sandboxes, SQL
sessions and skills. If you use the former submodules, follow the
[upgrade steps](docs/tutorial/quickstart.md#upgrading-from-separate-sdk-modules).

```go
agent := &agents.Agent{
	Name:         "assistant",
	Instructions: agents.StaticInstructions("You are a helpful assistant."),
	Model:        "gpt-6-luna",
}

res, err := agents.RunSync(ctx, agent, "Hello!", agents.RunOptions{
	Model: agents.ModelOptions{Provider: openai.NewProvider()}, // reads OPENAI_API_KEY
})
if err != nil {
	log.Fatal(err)
}
fmt.Println(res.FinalOutputString())
```

`openai.NewProvider()` uses Responses. For an endpoint that serves
`/chat/completions`, use [`openai.NewChatCompletionsProvider`](docs/howto/models.md#chat-completions).
The [Quickstart](docs/tutorial/quickstart.md) continues from here. The
[examples guide](docs/tutorial/examples.md) lists runnable programs for each capability.
The API is pre-1.0: pin a version, and read the
[release notes](https://github.com/zzir/agents-go/releases) before moving.

## Docs

- [Running the workbench](docs/tutorial/workbench.md) — from a binary to a first session, then sandboxes and teams
- [Quickstart](docs/tutorial/quickstart.md) — the SDK, in Go
- [Design spec](docs/reference/spec.md) and [decisions](docs/explanation/decisions.md) — what is always true, and why
- [The map](docs/) — everything, sorted by what you came for

## License

[MIT](LICENSE)
