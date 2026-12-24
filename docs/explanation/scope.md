# Scope

## 1. Scope

### 1.1 What this is

The workbench lets engineers and small teams run agents on their own
infrastructure. Inspect the input to a model call, replay it with edits,
or fork the conversation at a turn. Prefer checks the host can enforce
and keep evaluation independent of the agent doing the work.

The [first session](../tutorial/workbench.md) needs one binary, an API key
and a browser. Keep that path in the [README](../../README.md) and tutorial
free of extra services. The UI is embedded and SQLite is the default.
Docker, PostgreSQL and team sign-in are optional.

Use the [Go SDK](../tutorial/quickstart.md) to embed the same runner in
your own application. Both entry points support
[Responses and Chat Completions](../howto/models.md).

### 1.2 Non-goals

| Area | Boundary |
|---|---|
| Hosting | You supply the server, compute, keys and storage. The workbench runs its own configured agents. It does not ingest traces or store sessions for external SDK programs. |
| Model APIs | Adapters translate to [Responses items](decisions.md#510-non-responses-backends-adapt-at-the-model-boundary). Provider-neutral message types, provider-hosted tools, Realtime and voice are out of scope. |
| Pricing and capabilities | `Usage` reports token counts. Applications maintain prices and model capabilities. |
| Agent coordination | Use [handoffs](../howto/handoffs.md) to switch agents. [Workflows](../howto/workflows.md) use fixed steps and a read-only graph. There is no graph editor, extensible step language or general orchestrator. |
| Coding assistants | Terminal and IDE assistants, Codex app-server compatibility and an Agents API `Model` adapter are [outside the project](decisions.md#586-hosted-harnesses-are-outside-the-sdk). |
| Sent messages | Regenerate a reply or fork the conversation. Editing a sent message would obscure which input produced the original reply. |

## 3. Capabilities deliberately not provided

- **Model defaults.** Choose a model or expect a `*UserError`. Set
  `ModelSettings` explicitly. Use `ExtraBody`, `ExtraHeaders` and `ExtraQuery`
  for request extensions.
- **Transport.** Both adapters use HTTP. The runner has no Responses
  WebSocket transport or `Model.Close` hook.
- **Session storage.** Entries are append-only. Branch for undo. For Redis
  or encryption, implement `session.Storage` and run the
  [conformance suite](../howto/sessions.md#choosing-an-implementation).
- **Task orchestration.** `Config.Continue` keeps one job in one session.
  Use `spawn_task` for parallel work and implement joins in the host.
  The SDK includes neither a REPL nor graph visualization.

## Roadmap

These workbench features are under consideration.

- **Multiple instances.** Run one server per database. [PostgreSQL enforces
  this](workbench-invariants.md#startup-and-configuration). Workers and live
  state are process-local. A second instance could duplicate work or interrupt
  live runs during recovery. Shared PostgreSQL deployments would need routing,
  leases, idempotent maintenance and migrations for rolling upgrades.
- **Pre-approval guardrails.** The workbench exposes `tool_input` and
  `tool_output`. Pre-approval checks and
  [per-tool guardrails](../howto/guardrails.md#placement-decides-scope)
  are SDK options.
- **Tool displays.** Cards recognize `apply_patch` by name. They do not yet
  use `display.renderer` to show terminal output.
