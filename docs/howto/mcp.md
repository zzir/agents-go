# Model context protocol (MCP)

[MCP](https://modelcontextprotocol.io/) is an open protocol for exposing tools (and other capabilities) to LLM applications. The `mcp` package connects an agent to MCP servers over the official [Go SDK](https://github.com/modelcontextprotocol/go-sdk): each server tool becomes a function tool the model can call.

The [SDK installation](../tutorial/quickstart.md#create-a-project) includes
the `mcp` package. Run `go mod tidy` after adding the transport imports below.

## Connecting a server

```go
import (
	"os/exec"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zzir/agents-go/mcp"
)

// stdio: launch the server as a subprocess
fsServer, err := mcp.NewWithTransport(ctx, "filesystem",
	&mcpsdk.CommandTransport{Command: exec.Command("npx", "-y", "@modelcontextprotocol/server-filesystem", dir)},
	mcp.Options{})
if err != nil { … }
defer fsServer.Close()

agent := &agents.Agent{
	Name:       "file assistant",
	MCPServers: []agents.MCPServer{fsServer},
}
```

`mcp.NewWithTransport` is the one constructor; the transport is the go-sdk's:
`mcpsdk.CommandTransport` (a subprocess over stdio),
`mcpsdk.StreamableClientTransport{Endpoint: …}` (streamable HTTP), an in-memory
pair for tests, the legacy SSE transport.

The agent lists each server's tools at the start of every turn, so servers may add or remove tools between turns.

## Options

Every field of [`mcp.Options`](https://pkg.go.dev/github.com/zzir/agents-go/mcp#Options) is documented on pkg.go.dev; the behaviors worth knowing:

- **Tool filtering**: `ToolFilter` decides per call whether a tool is exposed — it sees the run context and the tool's original name, and runs on every `ListTools` even when the list is cached.
- **`CacheToolsList`** enables caching on connections negotiated below
  `2026-07-28`. Call `server.InvalidateToolsCache()` for legacy servers that
  change tools silently. Newer sessions use the Go SDK's
  [page TTLs](https://modelcontextprotocol.io/specification/2026-07-28/server/utilities/caching)
  regardless of this option. Manual invalidation cannot evict those pages.
  Both paths honor `tools/list_changed` and reapply the filter on each turn.
- **`ToolNamePrefix`**: prepends a prefix to each exposed tool name so several servers can expose same-named tools without colliding; the server is still called with the original name.
- **`RequireApproval`**: decides per call whether a tool needs human approval, routing it through the [HITL](human_in_the_loop.md) flow like any `NeedsApproval` function tool. It receives the run context, the current agent (captured per `ListTools` call, so the predicate names the agent whose turn it is) and the tool's original name. For the common static list, `mcp.ApproveTools("a", "b")` builds the predicate.
- **`MaxRetryAttempts` / `RetryBackoffBase`** control [retries](../reference/spec.md#216-mcp-client-shared-connections-and-retry).
  A list request can retry a transport or server failure. A tool call
  can retry only after a failed dial. Use `0` for no retries or `-1` for
  unlimited retries.

Two more behaviors are automatic:

- **Required-argument validation**: before each `call_tool`, the client checks the model's arguments against the tool's schema `required` list. A missing key is a `*agents.UserError` raised *before* the server is touched. Because MCP-bridged tools carry `DefaultToolErrorFunction`, that error is fed back to the model as the tool output so it can retry, rather than aborting the run.
- For an empty `description`, the client tries `title`, then `annotations.title`.
  If both are absent, the description stays empty.

## Show progress during a call

Run [the local example](../../examples/mcpprogress/main.go) with
`go run ./examples/mcpprogress`. It uses an in-memory server and a scripted
model. No API key is needed.

When ranging `agents.Run`, handle `*agents.ToolProgressEvent` and append
`event.Result.Text()` to the display for `event.CallID`. Each line shows
the current amount, the total if known and the server's optional message.
The final tool result replaces this temporary display. Servers may omit
progress or send it faster than the [queue limit](../reference/spec.md#tool-and-task-defaults).

## OAuth

OAuth 2.1 for a streamable HTTP server is the transport's: set `OAuthHandler` on the go-sdk's `StreamableClientTransport` to an `auth.OAuthHandler` — the built-in `auth.NewAuthorizationCodeHandler` covers the standard authorization code + PKCE flow with optional dynamic client registration:

```go
import "github.com/modelcontextprotocol/go-sdk/auth"

handler, _ := auth.NewAuthorizationCodeHandler(&auth.AuthorizationCodeHandlerConfig{
	ClientIDMetadataDocumentConfig: &auth.ClientIDMetadataDocumentConfig{
		URL: "https://app.example.com/client-metadata.json",
	},
	RedirectURL:              "https://app.example.com/oauth/callback",
	AuthorizationCodeFetcher: myFetcher, // opens browser, waits for redirect
})

srv, _ := mcp.NewWithTransport(ctx, "my-server",
	&mcpsdk.StreamableClientTransport{Endpoint: endpoint, OAuthHandler: handler},
	mcp.Options{})
```

Host a [client metadata document](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization/client-registration)
with that exact URL as its client ID and the callback in its redirect list.
The [workbench](mcp-oauth-troubleshooting.md) can serve its own document.

## Prompts and resources

Protocol surface this package does not adapt — prompts, resources, and whatever the go-sdk grows next — is reached through the underlying client session (they are not agent tools — call them yourself, e.g. to seed instructions from a server-managed prompt):

```go
prompts, _ := server.Session().ListPrompts(ctx, nil)
p, _ := server.Session().GetPrompt(ctx, &mcpsdk.GetPromptParams{Name: "code_review", Arguments: map[string]string{"lang": "go"}})
// p.Messages -> turn into agent instructions or input

resources, _ := server.Session().ListResources(ctx, nil)
r, _ := server.Session().ReadResource(ctx, &mcpsdk.ReadResourceParams{URI: "file:///README.md"})
// r.Contents -> inject as context
```

## Behavior

- Each result block becomes a [tool output part](tools.md#structured--multimodal-output).
  Text stays text, with a single text block returned as a plain string. An
  `image` block or embedded `image/*` resource becomes image input. Other
  blocks become JSON text. For [Chat Completions](models.md#what-the-adapter-translates),
  use tools that return text only.
- `Options.UseStructuredContent` instead uses the server's `structuredContent` exclusively, as a single JSON text part, falling back to the content blocks when it is empty. It is off by default because most servers duplicate that data in the blocks.
- A server result flagged `isError` reaches the model as tool output and
  sets `ToolResult.IsError`. The [tool error handler](tools.md#error-handling)
  only handles Go errors such as a failed request. Set `FailureErrorFunction`
  to nil to make those errors abort the run.
- **A caller's cancellation does not cancel the request**: the connection is shared, so a request rides the connection's context and a cancelled caller returns at once while the request finishes in the background ([spec §2.16](../reference/spec.md#216-mcp-client-shared-connections-and-retry), [decisions §5.20](../explanation/decisions.md#520-callers-share-the-mcp-connection)).
- **`Options.Redial` makes a connection self-healing**: given a function that rebuilds the transport, a dead session is replaced in place for every holder, `tools/list` is re-issued and the redial reports a failed tool call rather than repeating it ([decisions §5.21](../explanation/decisions.md#521-mcp-reconnects-without-repeating-a-tool-call)). `Options.Logger` records the death, the redial and why one failed. A caller waits for a heal only as long as its own context, and a failed tool call starts one without waiting. `agents-server` wires both for its streamable HTTP servers from the stored config.
- `Options.ProtocolVersion` pins the protocol version the handshake speaks (`mcp.ProtocolVersions()` lists the choices; empty is the latest), for a server that drops the 2026-07-28 subscription stream ([decisions §5.90](../explanation/decisions.md#590-a-connections-protocol-version-is-pinned-per-server)).
- `Close()` shuts the session down; it is safe to call once finished with the server. It also ends the connection's context, so requests still in flight — including ones their caller has already abandoned — unwind with it.

Not modeled: provider-hosted MCP (OpenAI's server-side MCP tool), per the SDK's no-hosted-tools stance.
