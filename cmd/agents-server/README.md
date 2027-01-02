# agents-server — the agents-go workbench

The workbench's source: the Go server and, under `internal/web/frontend`, the
SPA it embeds. Its documentation lives with the rest of the project in
[`docs/`](../../docs/README.md); [Running the workbench](../../docs/tutorial/workbench.md)
goes from a release binary, or `make build` here, to a first session.
See [Providers](../../docs/reference/protocol.md#providers--apiv1providers)
for Responses and Chat Completions configuration and migration.

![screenshot](screenshot.png)

## Development loop

`make dev` starts the Vite dev server (`npm run dev` in
`internal/web/frontend`), which proxies `/api` and `/ws` to a backend on
`127.0.0.1:9527` — start one with `go run . --token X` (add `--db` for a
scratch database) and edit under `src/` with hot reload. `go run .` embeds
`internal/web/frontend/dist`, so it needs one build of the SPA first
(`make frontend`, or `go generate ./internal/web`). Both use
`npm install --ignore-scripts` followed by `npm run build` so the
`postbuild` hook can gzip the assets. Run `./scripts/frontend-smoke.sh` from
the repo root to check both commands offline with a fixture.

Run `./scripts/ci.sh --strict` at the repo root for
[full local CI](../../AGENTS.md#build-and-test). For the frontend alone,
run `./scripts/ci.sh frontend`. Both run
`npm run lint` before the build (`tsc --noEmit`, `vitest run`, `vite build`,
then gzip) and `npm audit --omit=dev --audit-level=high` afterward.
`package-lock.json` is gitignored, so CI audits the dependency tree it
resolved for that build. After dependency changes, also run
`npm audit --include=dev` in `internal/web/frontend` to check the tooling
used for linting, API generation, tests and builds.

See [Configure System Agents](../../docs/tutorial/workbench.md#configure-system-agents) for the built-in model tasks.
See [Organizing memory files](../../docs/howto/workbench-memory.md) for the
index, permissions and upgrade behavior.

See [MCP OAuth setup](../../docs/howto/mcp-oauth-troubleshooting.md) for
client registration, server capabilities and tool permissions.
Use [personal Slack MCP](../../docs/howto/workbench-im-slack.md#connect-personal-slack-mcp)
to search Slack from a private workbench chat.
[Create or share an IM agent](../../docs/howto/workbench-im-slack.md#create-and-share-an-im-agent)
and [install a private Slack connection](../../docs/howto/workbench-im-slack.md#install-the-slack-app)
for DMs, passive or active channel replies, relays and scheduled reports.
Review [background grants](../../docs/howto/workbench-im-slack.md#allow-background-work)
and [session tools](../../docs/howto/workbench-im-slack.md#let-an-agent-manage-local-sessions)
before delegating work. See [Upgrades and rollback](../../docs/howto/workbench-deploy.md#upgrades-and-rollback)
for database compatibility and backup steps.

## In this directory

- **Chat UI.** In `internal/web/frontend/src`, `app.tsx` owns navigation
  and dialogs. Start in `lib/useSessionController.ts` for session lifecycle
  and `lib/useRunActions.ts` for sending, stopping and deciding approvals.
  Both use one per-workbench store in `lib/useSessionState.ts`.
  `lib/useAgentSocket.ts` routes live events, `lib/useSessionReads.ts`
  reconciles stored history, and `lib/useTaskRouter.ts` follows the
  inspected child. Trace conversion lives in `lib/traceRows.ts`.
- **WebSocket.** Keep [Go messages](internal/protocol/messages.go),
  [TypeScript messages](internal/web/frontend/src/lib/protocol.ts) and
  [protocol semantics](../../docs/reference/protocol.md#websocket-protocol)
  in sync by hand. See [open changes](../../docs/reference/protocol.md#open-changes)
  for proposed events.
- **REST.** After changing handler annotations or API models, run
  `make openapi` here, then `npm run gen:api` in `internal/web/frontend`.
  Commit both `internal/docs/swagger.yaml` and
  `internal/web/frontend/src/generated/api/`. CI compares the entire generated directory, including extra files. Use Node.js 22.18 or later on the 22.x line.
- **Settings.** After changing the registry, run `make settings-doc` here
  to update the [runtime settings table](../../docs/reference/configuration.md#runtime-settings).
