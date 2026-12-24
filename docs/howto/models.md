# Models

## Configuring the SDK

Everything the SDK acts on is passed in — `RunOptions`, the `Agent`, its
`ModelSettings`, the provider's constructor options — and the `agents` package
reads no environment variable of its own ([spec §2.14](../reference/spec.md#214-the-sdk-reads-no-environment-variable)),
so two differently-configured runs are safe in one process. The knobs that are
not about a single capability:

- **Model access** — a `ModelProvider` in `RunOptions.Model.Provider` or a `Model` per agent (`Agent.ModelImpl`).
- **Default model** — none is built in: name one per agent (`Agent.Model`) or on the provider (`WithDefaultModel`) — [choosing models per agent](#choosing-models-per-agent).
- **Provider knobs** — `ModelSettings` on the agent, overlaid per run — [model settings](#model-settings).
- **Tracing** and **logging** — both opt-in and both silent by default: [Tracing](tracing.md), [Logging](logging.md).
- **Failures** — Go errors with typed wrappers matched by `errors.As`; a failed run's partial state rides on `*agents.RunError` — [Results](results.md#errors).

A [`ModelProvider`](https://pkg.go.dev/github.com/zzir/agents-go/agents#ModelProvider)
resolves a model name to a [`Model`](https://pkg.go.dev/github.com/zzir/agents-go/agents#Model)
that serves blocking and streaming calls. Pick the constructor for the
endpoint you use. Changing the base URL alone leaves the protocol unchanged.

| Endpoint relative to the API base URL | Constructor in `models/openai` |
|---|---|
| `/responses` | [`NewProvider`](#the-openai-provider) |
| `/chat/completions` | [`NewChatCompletionsProvider`](#chat-completions) |

Both providers use Responses items and events in the runner, sessions and
tools. Neither switches protocols automatically.

## The OpenAI provider

```go
import (
    "github.com/openai/openai-go/v4/option"
    "github.com/zzir/agents-go/models/openai"
)

provider := openai.NewProvider()                       // OPENAI_API_KEY from env (openai-go's own default)
provider = openai.NewProvider(option.WithAPIKey("…"))  // any openai-go option
provider = openai.NewProvider(option.WithBaseURL("https://my-gateway.example.com/v1")) // a gateway or compatible endpoint
provider = provider.WithDefaultModel("gpt-4o-mini")    // model used when Agent.Model is empty
```

Unlike the Python SDK, this port ships **no built-in default model** ([differences](../explanation/migration_from_python.md)): a model must be named per agent (`Agent.Model`) or configured on the provider (`WithDefaultModel`). Resolving an agent that names no model, with no provider default set, returns a `*agents.UserError` — the caller is expected to be explicit about the model.

`openai.NewProvider` uses the **Responses API** (`openai.ResponsesModel`). Set `option.WithBaseURL` to the HTTPS endpoint of a compatible gateway. For local development, pass `option.WithUnsafeAllowHTTP()` alongside an HTTP URL pointing to `localhost` or a literal loopback IP. See [Retries, fallback, and multiple providers](#retries-fallback-and-multiple-providers) for combining gateways in one run.

**Upgrading from v3.** Update direct OpenAI SDK imports to `github.com/openai/openai-go/v4`, including `option` and `responses`. Types such as `agents.InputItem` alias v4 types, so v3 values are no longer assignable. See the [OpenAI Go v4 migration guide](https://github.com/openai/openai-go/blob/v4.15.0/docs/MIGRATION_4.0.0.md).

A response the API reports as `failed`, or `incomplete` for any reason other than the output-token limit, is a `*agents.ModelBehaviorError`.

## Chat Completions

For OpenAI Chat Completions, use `openai.NewChatCompletionsProvider()` with
`OPENAI_API_KEY`. For another endpoint, pass its API base URL and its own
key explicitly. Include any path prefix such as `/v1` in the base URL and
leave off `/chat/completions`. For example, to run DeepSeek Flash, set
`DEEPSEEK_API_KEY` and use the following configuration.

```go
import (
    "os"

    "github.com/openai/openai-go/v4/option"
    "github.com/zzir/agents-go/models/openai"
)

provider := openai.NewChatCompletionsProvider(
    option.WithBaseURL("https://api.deepseek.com"),
    option.WithAPIKey(os.Getenv("DEEPSEEK_API_KEY")),
).WithProviderID("deepseek-team").WithDefaultModel("deepseek-flash")
```

Pass `provider` in `RunOptions.Model.Provider`. To try the
[runnable example](../../examples/chatcompletions/main.go), run
`go run ./examples/chatcompletions` from the repository root. Pass
`-model <id>` to try another model on the same endpoint.

### Replaying reasoning across tool calls

Reopen the same [session](sessions.md) after a restart. Keep the provider ID,
endpoint and effective model name stable. For a pending tool approval, also
restore the saved [run state](human_in_the_loop.md#approvals-across-processes)
before approving the interruption.

Use `WithProviderID` to separate accounts or deployments behind one gateway.
Pick a unique, stable, non-secret ID and set it before resolving models.
Without an ID, the SDK treats the same scheme, host, port and path as one
provider. Credentials and URL query parameters do not distinguish accounts.
The workbench supplies the saved provider ID automatically.

The adapter checks each request independently, including fallback attempts.
On a switch, ordinary messages and tool results remain available. Reasoning
from the original provider stays in the session and can be replayed when
you switch back. Older model-only markers are skipped. If a destination
requires its own reasoning for past calls, start a new session there.

The following configurations worked with streamed tool calls and a
blocking follow-up after reopening SQLite. Pass the JSON object as
`ModelSettings.ExtraBody`. In the workbench, select `chat_completions`
and set the same object under `extra_body` in model settings.

| Model | API base URL | Extra body |
|---|---|---|
| `deepseek-flash` | `https://api.deepseek.com` | `{"thinking":{"type":"enabled"}}` |
| [`glm-5.3-flashx`](https://docs.bigmodel.cn/cn/guide/models/vlm/glm-5.3-flash) | `https://open.bigmodel.cn/api/paas/v4` | `{"thinking":{"type":"enabled","clear_thinking":false}}` |

For GLM streaming, add `"tool_stream": true` at the top level of the
same object. Omit it for a blocking call. A provider can return reasoning
on only some turns. The adapter replays the text it receives.

### What the adapter translates

- **History.** Use a [session](sessions.md) for multi-turn runs. The adapter
  sends messages for the projected history, groups assistant tool calls
  and pairs each result with its call ID. Treat SDK call IDs as opaque.
  Each call has a unique local ID. Use the ID on the interruption for
  approval. Chat restores the original ID on the call and its result.
  User messages support image URLs (including data URLs) and files by ID
  or data. Tool results must be text.
- **Tools and output.** A single assistant choice can contain parallel
  function calls. Handoffs use the same function tools. Structured outputs
  use `response_format` with a JSON schema. Check which features your
  endpoint and model accept.
  A gateway that accepts a tool schema may still ignore `strict`. Check
  the [DeepSeek tool documentation](https://api-docs.deepseek.com/guides/tool_calls/)
  before relying on server-side enforcement.
- **Streaming and usage.** The adapter requests `stream_options.include_usage`
  and reads usage even when it arrives after the final choice. It counts
  `prompt_tokens_details.cached_tokens` or, when absent, `prompt_cache_hit_tokens`
  as cached input. See [Streaming](streaming.md#raw-response-events).
- **Reasoning.** `Reasoning.Effort` maps to `reasoning_effort`. Endpoints
  that return `reasoning_content` can receive it again under the
  [replay rules](#replaying-reasoning-across-tool-calls). The exact model
  sent in the request counts, including an `extra_body.model` override.
  A different model name in the response does not change replay.
  Keep the complete assistant turn when filtering history. In particular,
  [DeepSeek thinking mode](https://api-docs.deepseek.com/guides/thinking_mode/)
  requires reasoning from prior turns when tools are supplied.
- **Output limits.** `ModelSettings.MaxTokens` sends `max_tokens`. If a model
  requires `max_completion_tokens`, leave `MaxTokens` unset and use
  `ExtraBody: map[string]any{"max_completion_tokens": 2048}`. Send only one
  limit. A `length` finish follows the [truncation rules](../reference/spec.md#27e-truncated-responses).
- **Unsupported settings.** Check `openai.ChatCompletionsCapabilities().Unsupported`
  before building a request. The adapter rejects `previous_response_id`,
  `conversation_id`, `truncation`, `context_management`, `response_include`
  and `reasoning.summary` with a `*agents.UserError`. The runner signals
  `UsePreviousResponseID` on the first turn so the adapter rejects it
  before any tool runs. Endpoint-specific restrictions can still produce
  an HTTP error.

### Migrating from Anthropic Messages

The SDK no longer ships `models/anthropic`. Choose a service that supports
Responses or Chat Completions, obtain its base URL, API key and model ID,
then replace the old import and constructor with the matching one above.
For Claude through [Anthropic’s OpenAI compatibility
layer](https://platform.claude.com/docs/en/cli-sdks-libraries/libraries/openai-sdk),
use Chat Completions with `https://api.anthropic.com/v1` and an Anthropic
API key. The layer does not return Claude thinking blocks or support
prompt caching. Remove Messages-specific thinking and cache options. Use
`openai.RetryableError` and `openai.RetryAfter` for retries. Run
`go mod tidy` and test your tool loop with the new model.

For a saved workbench provider, follow the
[provider migration steps](../reference/protocol.md#providers--apiv1providers).

## Choosing models per agent

```go
fast := &agents.Agent{Name: "triage", Model: "gpt-4o-mini"}
deep := &agents.Agent{Name: "analyst", Model: "gpt-4o"}
```

The run's provider resolves `Agent.Model` unless one of these overrides applies.

- `Agent.ModelImpl` — an explicit `Model` instance for this agent (highest precedence; this is also how you plug in a fake model for tests).
- `RunOptions.Model.Override` — one `Model` for every agent without `ModelImpl`.

## Retries, fallback, and multiple providers

A family of provider-agnostic decorators composes for resilience, multi-backend routing, and backend adaptation. None touch the run loop — they wrap a `Model` (or `ModelProvider`).

**Retry** — `agents.NewRetryModel(inner, policy)` retries transient failures with exponential backoff and jitter:

```go
policy := agents.RetryPolicy{
    MaxAttempts:    3,                     // total tries; 1 disables retry
    RetryIf:        openai.RetryableError, // retry 429/5xx/network, not 4xx or cancel
    RetryAfter:     openai.RetryAfter,     // honor a Retry-After header when present
    AttemptTimeout: 60 * time.Second,      // one attempt, until a stream's first output
    IdleTimeout:    30 * time.Second,      // silence between a stream's events
}
model := agents.NewRetryModel(primary, policy)
```

Without `RetryIf`, the default (`agents.DefaultRetryIf`) retries every error except context cancellation and deadline expiry (`context.Canceled`, `context.DeadlineExceeded`); `openai.RetryableError` adds OpenAI-aware status-code classification. `openai.RetryAfter` understands both `Retry-After-Ms` (milliseconds, checked first — what OpenAI actually sends on short rate limits) and `Retry-After` (seconds or HTTP-date); a server-suggested delay longer than the policy's `MaxDelay` ends the retries with that attempt's error rather than being clamped to the cap.

The two timeouts are the retry layer's own clocks, apart from the caller's `ctx`: an attempt they end is retried whatever `RetryIf` says, and when the attempts run out the error wraps `agents.ErrAttemptTimeout` or `agents.ErrIdleTimeout` — not `context.DeadlineExceeded`, which stays the caller's. A request that chains server-side state (`UsePreviousResponseID`, `ConversationID`) is retried only when the server answered it or the dial failed; a timeout or a connection severed after the send fails the run rather than risk landing the turn twice ([spec §2.16](../reference/spec.md#216-mcp-client-shared-connections-and-retry)).

> **One layer of retry.** `openai.NewProvider` and
> `openai.NewChatCompletionsProvider` set `WithMaxRetries(0)`. Both work
> with the policy above. Set `option.WithMaxRetries(n)` only if you want the
> transport to handle retries ([decisions §5.22](../explanation/decisions.md#522-retry-policy-lives-in-one-layer)).

**Fallback** — `agents.NewFallbackModel(primary, backups...)` tries each backend in order until one succeeds, joining all errors if none do. Wrap each backend in a retry first so it exhausts its own retries before the chain advances:

```go
model := agents.NewFallbackModel(
    agents.NewRetryModel(primary, policy),
    agents.NewRetryModel(backup, policy),
)
agent := &agents.Agent{Name: "assistant", ModelImpl: model}
```

By default every error except context cancellation advances the chain. That is wasteful for deterministic failures (an invalid schema fails identically on every backend), so `WithShouldFallback` narrows the classification:

```go
model := agents.NewFallbackModel(primary, backup).
    WithShouldFallback(openai.RetryableError) // only transient errors advance
```

`NewFallbackProvider` accepts the same configuration and propagates it to every model it produces.

**Routing by name.** Use `agents.NewRouterProvider` to route a model name
with a prefix to another provider. Here `provider` is the Chat Completions
provider from [the example above](#chat-completions).

```go
router := agents.NewRouterProvider(map[string]agents.ModelProvider{
    "deepseek": provider,
}).WithFallback(openai.NewProvider())

// "deepseek/deepseek-flash" resolves to provider.Model("deepseek-flash").
// "gpt-4o" uses the Responses provider.
res, err := agents.RunSync(ctx, agent, input, agents.RunOptions{
    Model: agents.ModelOptions{Provider: router},
})
```

> **Streaming caveat:** retry and fallback can only switch backends *before the first output event* — a stream that dies early is replaced like a failed blocking call, but once tokens have streamed a later error passes through unchanged ([decisions §5.16](../explanation/decisions.md#516-a-severed-stream-retries-only-before-output-with-the-preamble-held-back)).

**Stream-only backends** — `agents.NewStreamOnlyModel(inner)` / `agents.NewStreamOnlyProvider(inner)` adapt a backend that rejects non-streaming requests (the ChatGPT Codex backend answers a non-streaming POST with 400): `Respond` runs the request as an internal stream and assembles the final `ModelResponse` from the terminal event; `StreamResponse` passes through. Compose it innermost, directly on the backend it adapts — decorators above it then see blocking-call failures as ordinary `Respond` errors:

```go
provider := agents.NewRetryProvider(
    agents.NewStreamOnlyProvider(codexBackend), // innermost, next to the backend
    policy,
)
```

A runnable example is in `examples/fallback`.

## Model settings

Use [`ModelSettings`](https://pkg.go.dev/github.com/zzir/agents-go/agents#ModelSettings)
to configure the provider. A nil pointer leaves a field unset. This example
uses Responses. For Chat Completions, omit `Summary`.

```go
agent.ModelSettings = &agents.ModelSettings{
	Temperature: new(0.3),
	MaxTokens:   new(int64(2048)),
	Reasoning:   &agents.Reasoning{Effort: "medium", Summary: "auto"},
}
```

`RunOptions.Model.Settings` overlays per-run values over each agent's own (`Resolve` semantics):

```go
res, err := agents.RunSync(ctx, agent, input, agents.RunOptions{
	Model: agents.ModelOptions{Provider: provider, Settings: &agents.ModelSettings{Temperature: new(0.0)}},
})
```

Notes:

- `ToolChoice` of `"required"` or a specific tool name is automatically released after the agent calls a tool, preventing infinite loops — see [Agents](agents.md#stopping-after-tools-run). Any value other than `"auto"`/`"required"`/`"none"` is sent as a function tool name (the SDK has no provider-hosted tools).
- Both providers forward `PromptCacheKey` as `prompt_cache_key`. Set it
  explicitly or via `ExtraBody["prompt_cache_key"]`. The runner
  [leaves an empty key unset](../explanation/migration_from_python.md).
- `PromptCacheOptions` configures prompt caching. `Mode` is `"implicit"`
  (default) or `"explicit"`. `TTL` is the minimum cache-entry lifetime
  (currently only `"30m"`). On Responses, use `prompt_cache_breakpoint` on
  input content parts in explicit mode to choose which prefixes to cache.
- `ContextManagement` passes server-side context-management entries through to the Responses API — currently `ContextManagement{Type: "compaction", CompactThreshold: new(int64(...))}`, where a nil `CompactThreshold` leaves the threshold to the server. A nil/empty slice leaves it unset.
- The per-run overlay replaces `ExtraHeaders` / `ExtraQuery` / `ExtraBody` **wholesale** when the override sets them, rather than merging per key: a run-level `ExtraBody` shadows the agent's `ExtraBody` entirely, it does not union with it.

## Custom models

Implement `Model` to use any backend — return Responses-format output items and usage. The `models/modelkit` package holds the shared halves of that job: `modelkit.ParseInput` walks canonical input items into a neutral view, the item/event builders (`modelkit.MessageItem`, `modelkit.OutputItemDoneEvent`, `modelkit.CompletedEvent`, …) synthesize canonical output whose raw JSON round-trips, and `modelkit.Reject` enforces the fail-loud contract for unsupported settings. The golden test matrix in `modelkit/conformancetest` checks an adapter against the runner's consumption contract ([spec §2.15](../reference/spec.md#215-the-model-adapter-contract)) — both in-repo providers pass it. Event names come from the exported constants in `agents` (`agents.EventResponseCreated`, `agents.EventResponseOutputTextDelta`, `agents.EventResponseCompleted`, …), which spell the whole Responses stream vocabulary once — use them instead of string literals. A pass-through adapter that already holds a `responses.ResponseUsage` block can map it with `agents.UsageFromResponseUsage`, the same field table the runner and the conformance suite use.

```go
type myModel struct{}

func (myModel) Respond(ctx context.Context, req agents.ModelRequest) (*agents.ModelResponse, error) {
	// call your backend, translate to Responses output items
}
func (myModel) StreamResponse(ctx context.Context, req agents.ModelRequest) iter.Seq2[*agents.ResponseStreamEvent, error] {
	// yield Responses streaming events; end with a response.completed event
}
```

See [`ModelRequest`](https://pkg.go.dev/github.com/zzir/agents-go/agents#ModelRequest)
and [`ModelResponse`](https://pkg.go.dev/github.com/zzir/agents-go/agents#ModelResponse).
On a blocking call, populate `ModelResponse.RequestID` from the provider's
request ID header (`x-request-id` for OpenAI). Leave it empty when absent.
