# Upstream Watch

The Go SDK and [Python SDK](https://github.com/openai/openai-agents-python)
evolve independently. The [log](#log) records upstream reviews.
For current Go behavior, see the [spec](../reference/spec.md).

## Process

Review each upstream minor release.

1. Read the changelog and the diff of `src/agents/run.py`, `run_state.py`,
   `run_internal/`, `tool.py`, `memory/`, `sandbox/` and `retry.py`.
2. Record the release, review date and outcome for each notable change.
   Use **ported** with a PR link, **adapted** with the Go behavior,
   **declined** with the reason, or **deferred** with the missing use case.
3. Add permanent exclusions to [scope](scope.md) and adopted SDK rules to
   [the spec](../reference/spec.md) in the same change.

Check these sources when a change affects this project.

- [microsoft/agent-framework-go](https://github.com/microsoft/agent-framework-go)
- [earendil-works/pi](https://github.com/earendil-works/pi)
- [openai/codex](https://github.com/openai/codex)
- the [Claude Code changelog](https://github.com/anthropics/claude-code/blob/main/CHANGELOG.md)
- the [OpenAI API changelog](https://developers.openai.com/api/docs/changelog)

## Log

### Python SDK

| Reviewed | Version | Change | Decision | Notes |
|---|---|---|---|---|
| — | v0.18.2 | Baseline | — | [Python to Go migration guide](migration_from_python.md) |
| 2026-04-15 | v0.14.0 | `SandboxAgent` | declined | Any agent can use [sandbox tools](../howto/sandbox.md). |
| 2026-04-15 | v0.14.0 | Workspace tar snapshot and rehydrate | deferred | File copies on fork would need an import alongside `ExportTar`. |
| 2026-04-15 | v0.14.0 | Manifest seeding, `view_image` | deferred | No consumer |
| 2026-07-17 | v0.18.3 | Configurable task and turn spans | deferred | When the UI groups traces by turn |
| 2026-07-17 | v0.18.3 | Bound `$ref` expansion | adapted | [Strict conversion](../reference/spec.md#27h-schema-validation) visits shared nodes once and limits nodes and reference hops. |
| 2026-07-27 | v0.19.0 | Programmatic Tool Calling | declined | A hosted executor (scope §1.2, provider-hosted tools; decisions §5.4) |
| 2026-07-27 | v0.19.0 | Decorators, configuration coercion | declined | Python-specific |
| 2026-07-27 | v0.19.0 | Diagnostics redacted in logs | deferred | Review MCP, Docker SSH and E2B errors together. |
| 2026-08-05 | v0.19.4 | Final turn saved after output guardrails | ported | [Session persistence](../reference/spec.md#25-session-persistence-boundaries) |
| 2026-08-05 | v0.19.4 | A failed concurrent call cancels its siblings | ported | [Turn ordering](../reference/spec.md#22-ordering-within-a-turn) |
| 2026-08-11 | v0.20.0 | Default model `gpt-5.6-luna` | declined | scope §3: no built-in default model |
| 2026-08-11 | v0.20.0 | Mount-credential acknowledgement | declined | The mount mechanism it guards is not here |
| 2026-08-11 | v0.20.0 | Stateful retries | adapted | [Retry only after a response or failed dial](../reference/spec.md#model-retries). No approval hook. |
| 2026-08-11 | v0.20.0 | `RunState.add_input` runs input guardrails | adapted | Injected input passes the input guardrails before it is recorded (a97d9fd4; decisions §5.78) |
| 2026-08-11 | v0.20.0, v0.21.1 | Per-invocation approvals | adapted | [Call decisions outrank standing approvals](../reference/spec.md#approval). Call digests remain deferred. |
| 2026-08-11 | v0.20.0 | Raw usage payloads | deferred | No consumer |
| 2026-08-15 | v0.21.0 | Public testing kit | adapted | [Public session conformance suites](decisions.md#587-the-session-conformance-suites-are-public). The fake model stays internal. |
| 2026-08-16 | v0.21.1 | Model call timeouts | adapted | [Retry policy](../reference/spec.md#model-retries) sets attempt and idle timeouts. |
| 2026-08-16 | v0.21.1 | Run-scoped sandbox working directory | deferred | When parallel tasks share a container |
| 2026-08-16 | v0.21.1 | Docker sandbox without a network | ported | [Networking](../reference/spec.md#27o-a-docker-sandbox-runs-as-the-images-user-and-joins-no-network) |
| 2026-08-19 | v0.22.0 | Guardrail rejection of terminal tool output | adapted | [Withhold results](decisions.md#579-refused-turns-still-record-completed-tools) for `ToolResult.Terminate` only. |
| 2026-08-19 | v0.22.0 | Blocking response failures | adapted | Both paths handle [output-token limits](../reference/spec.md#27e-truncated-responses) separately. |
| 2026-09-08 | v0.22.1 | MCP server-wide guardrails | deferred | Tool guardrails already cover MCP calls. |
| 2026-09-08 | v0.22.1 | Unix-local environment isolation | ported | `LocalSandbox` inherits only `PATH`, `HOME` and `TMPDIR` |
| 2026-09-08 | v0.22.1 | The runner closes the providers it created | declined | scope §3: a `Model` has no lifecycle the runner manages |
| 2026-09-17 | v0.22.3 | Conditional approvals see validated tool arguments | deferred | `NeedsApprovalFunc` receives the arguments as the model sent them, before the tool validates |
| 2026-10-02 | v0.23.0 | Default tool failure details redacted | deferred | Models use the error to correct arguments. |
| 2026-10-02 | v0.23.0 | Function tool approvals scoped to their owning agent | deferred | Standing decisions use the tool name alone. |
| 2026-10-02 | v0.23.0 | Completed tool results kept when an approval resumes | ported | [Turn ordering](../reference/spec.md#22-ordering-within-a-turn) |
| 2026-10-02 | v0.23.0 | Tools resolved after the agent's start hook | ported | [Turn snapshots](../reference/spec.md#23b-turn-snapshots) |
| 2026-10-02 | v0.23.0 | Configurable MCP listing page limit | adapted | `tools/list` stops at a fixed page limit or repeated cursor. |
| — | v0.19–v0.23 | Realtime, voice, LiteLLM, extension sessions, hosted sandbox providers | declined | scope §1.2, §3 |
| — | v0.19–v0.23 | Chat Completions | adapted | Explicit adapter in [§5.142](decisions.md#5142-chat-completions-is-an-explicit-adapter). |

### Other sources

| Reviewed | Source | Version | Change | Decision | Notes |
|---|---|---|---|---|---|
| 2026-06-03 | OpenAI API | deprecations | Reusable prompt objects and `v1/prompts` shut down 2026-11-30 | adapted | `Agent.Prompt` removed in v0.5.0. Use [instructions](../howto/agents.md#dynamic-instructions). |
| 2026-08-31 | openai/codex | a9519cbcd | `update_plan` made opt-in | adapted | The workbench checklist is opt-in per agent (a8c4c127; decisions §5.82) |
| 2026-09-05 | openai/codex | 531f3836a | `codex mcp-server` removed | — | The Go SDK is an MCP client only. |
| 2026-09-11 | openai/codex | 68bc5369b | Worktrees on by default | — | — |
| 2026-09-24 | openai/codex | 12cb14f7b | Paginated history by default | — | — |
| 2026-09-10 | claude-code | v2.1.268 | Task-tracking tools offered only on older models, opt-in elsewhere | — | First step v2.1.233 (2026-08-14) |
| 2026-09-10 | OpenAI API | changelog | Hosted Agents API beta | declined | [Hosted harnesses](decisions.md#586-hosted-harnesses-are-outside-the-sdk) |
