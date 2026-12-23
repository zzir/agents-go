# Maintaining agents-go with Codex

This repository contains the Go SDK at `github.com/zzir/agents-go` and a
self-hosted workbench with an embedded web UI. Start with the [documentation
map](docs/README.md) and the relevant part of the [architecture](docs/explanation/architecture.md).
The SDK shares concepts with OpenAI Agents for Python and evolves independently.

## Working in this repository

- Check `git status -sb` and the existing diff before editing. Keep unrelated
  changes intact. Follow the user's branch choice and keep each change focused.
- For new branches, start from `main` and use Gitflow names by default.
  Use `feature/<name>`, `release/<version>` or `hotfix/<name>`. An explicit
  branch name or base from the user takes precedence.
- Keep code, comments, documentation and commit messages in English. Respond
  to the user in their language.
- Check the relevant [scope](docs/explanation/scope.md) and [design
  decisions](docs/explanation/decisions.md) before changing a contract. Prefer
  concrete types and simple control flow. Add abstractions only for a current
  caller or a documented external contract.
- Add a regression test for a fix. Keep behavior, tests, generated files and
  the corresponding documentation together in the same commit.
- Use `type(scope): summary` with `feat`, `fix`, `refactor`, `test`, `docs` or
  `chore`. Mark breaking changes with `!`, as in `refactor(session)!: ...`.
  Split independent changes by purpose. Push, merge, tag or publish only when
  requested.

## Build and test

Use Go 1.27 and Node.js 22 to match [CI](.github/workflows/ci.yml). Run the
commands below from the repository root. There are exactly [two Go
modules](docs/explanation/architecture.md#module-boundaries).

- The root SDK includes all libraries, optional backends and examples. The
  root `./...` pattern stops at the server module.
- `cmd/agents-server` depends on the SDK. Keep its SDK version requirement and
  `replace github.com/zzir/agents-go => ../..`. Keep workbench imports out of
  the SDK. A local, ignored `go.work` needs only `.` and `./cmd/agents-server`.

Run focused tests while editing. For example, these exercise the runner,
the SDK and the separate server module, respectively.

```sh
GOWORK=off go test -race ./agents -run '^TestRun_ToolCallThenFinal$'
GOWORK=off go test -race ./...

# A fresh checkout needs the embedded frontend before the server can compile.
(cd cmd/agents-server/internal/web/frontend && npm install --ignore-scripts && npm run lint && npm run build)
(cd cmd/agents-server && GOWORK=off go test -race ./...)
```

Run `./scripts/ci.sh` **before each commit**. It disables workspace mode,
checks module wiring, vets and tests both modules with the race detector,
builds the frontend, audits production dependencies, checks the release
binary size and regenerates the REST schema and TypeScript types. Review
`git diff --check` and the final diff, including any regenerated files.

- The frontend's `npm run build` runs type checking, Vitest, Vite and gzip.
  Use `npm test` for Vitest alone. The lockfile is intentionally ignored.
  For dependency changes also run `npm audit --include=dev` in the frontend
  directory to cover build and test dependencies.
- In scheduler tests, check the cron entry ID across a tick. Its next fire
  time advances normally. Check a fixed deadline only on a long interval.
- Set `AGENTS_PG_TEST_DSN` to a disposable PostgreSQL database for local CI.
  It runs SDK sessions and server store, bridge, handler and IM suites after
  the SQLite race tests. `AGENTS_TEST_PG_DSN` overrides the SDK database
  or enables just the SDK PostgreSQL suite. Both require schema creation.
- Local CI runs `govulncheck` and `golangci-lint` in both modules when available.
  The workflow also tests the root module against `openai-go/v4@latest`.
  Report which checks ran, any skips and outstanding failures.
- For Docker sandbox changes run
  `GOWORK=off go test -race -tags docker_integration ./sandbox/docker` with
  a running Docker daemon and the test images available.

## SDK changes

- **Runner.** `Run`, `RunSync` and resumes share `launch` in
  [agents/run.go](agents/run.go) and one execution loop. A `RunStream` is
  single-use. Ranging it advances the run on the consumer's goroutine and
  stopping iteration stops the run. Preserve this for both fresh and
  [resumed runs](agents/run_state.go). Use `RunMiddleware` to wrap a run.
- **Models.** OpenAI Responses types from `openai-go/v4` are the canonical
  format. Translate other formats inside their adapters, as in
  `models/anthropic`. Keep retries, fallback and routing in model decorators.
  Chat Completions and provider-hosted tools are outside the SDK's scope.
- **Tools.** Use the concrete `*Tool` and `NewTool[Args, Result]`. Preserve
  approval and resume behavior when changing execution. Keep the MCP seam at
  `agents.MCPServer` so the `agents` package stays independent of `mcp`.
- **Sessions.** Keep storage, session semantics and projection separate in
  `agents/session`. Entries form an append-only tree linked by `ParentID`.
  Append display updates and compaction checkpoints, preserving prior entries
  and branches. SQL storage lives in `sessions`.
- **Asynchronous work.** Preserve persisted wake-ups and atomic terminal
  claims in `agents/tasks`. Report dropped fan-out events with `*GapError`.
- **Tests.** Put new black-box runner tests in `package agents_test` and use
  `internal/agentstest` for scripted models and assertions. Internal
  `package agents` tests use their own `fakeModel` to avoid an import cycle.
  Run the appropriate conformance suite for new backends under
  `models/modelkit/conformancetest`, `agents/session/sessiontest`,
  `agents/tasks/conformancetest` or `sandbox/sandboxtest`.

## Workbench changes

Paths in this section are relative to [cmd/agents-server](cmd/agents-server/README.md).
Start at `cmd/wire.go` for composition, `internal/handler` for API and access
checks, `internal/bridge` for SDK integration and `internal/store` for
persistence. Check the [workbench invariants](docs/explanation/workbench-invariants.md)
when a change spans handlers, panels or users.

- **REST.** Edit handler annotations and model comments, then run
  `make openapi` and `(cd internal/web/frontend && npm run gen:api)` in that
  order. Commit both `internal/docs/swagger.yaml` and
  `internal/web/frontend/src/lib/apiTypes.gen.ts` when changed. Store field
  comments and handler `@Description` lines are public API text. Keep internal
  decision references out of them.
- **WebSocket.** Update `internal/protocol/messages.go` and
  `internal/web/frontend/src/lib/protocol.ts` together by hand. Cover both
  sides with tests and update [protocol semantics](docs/reference/protocol.md).
- **Settings.** After a registry change run `make settings-doc` and review
  the generated table in [configuration.md](docs/reference/configuration.md).
- **Model context.** Keep new default tools, preambles and reminders opt-in
  until their benefit is measured (decisions §5.82). Keep provider tests local
  and use TLS for authenticated OpenAI test servers.

## Documentation and comments

- Follow the [spec change rules](docs/reference/spec.md#7-change-rules).
  Record SDK behavior in §2 and defaults in §4. Keep assertion bullets to
  three lines. Move resolved questions out of §6 when implementing them.
- Give each decision a permanent §5 number. Record the decision, rejected
  alternatives, accepted cost and a link to the rule. Keep entries within
  40 lines for SDK changes and 30 for workbench changes. Workbench invariants
  get one rule in at most six lines. Preserve existing numbers, including
  short retirement notes for removed features.
- Give each fact one home and link to it elsewhere. Use `docs/tutorial/` for
  guided learning, `docs/howto/` for tasks, `docs/reference/` for contracts and
  `docs/explanation/` for rationale. Update relevant guides and README links
  when usage changes. Add a runnable example under `examples/` for a new
  public capability.
- Verify paths, symbols and defaults against the implementation. Search
  `docs/`, both READMEs and `examples/` for old names and check surrounding
  snippets manually. CI does not compile arbitrary Markdown snippets.
- Keep internal comments to one or two lines. Explain a non-obvious constraint
  or point to a rule such as `spec §2.7f`. Keep history in Git and rationale in
  the decisions document. Reserve longer Go doc comments for examples and
  caller-visible caveats.
- For each upstream Python minor release, follow the [upstream review
  process](docs/explanation/upstream_watch.md#process) and record the outcome.

## Releases

Use one root tag `vX.Y.Z` for the SDK. Before v1, exported API breaks require
a minor release (decisions §5.8). For a requested release set `VERSION` to
the intended tag.

1. `./scripts/schema-compat.sh "$OLD_REF"` probes the old release's database
   against HEAD. Read its output even on exit 0. **The optional `--pg` probe
   empties the supplied database.** Use only a disposable test database.
2. `./scripts/release.sh prepare "$VERSION"` checks module wiring and SDK
   compatibility before updating the server's SDK pin. Run
   `./scripts/release.sh verify "$VERSION"` and CI before committing.
   For a read-only preflight use `./scripts/release.sh check "$VERSION"`.
   Omit the version to check only module wiring.
3. After publication, `./scripts/consumer-smoke.sh "$VERSION"` checks new
   installs, upgrades from the split modules and documented install commands.
