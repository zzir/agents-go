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

Use Go 1.27 and Node.js 22.18 or later on the 22.x line to match [CI](.github/workflows/ci.yml). Run the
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

Run `./scripts/ci.sh --strict` **before each commit**. It checks module
wiring, vets and race-tests both modules, builds and audits the frontend,
checks release binary size, runs the focused PostgreSQL checks, scans and
lints both modules and verifies the REST schema and TypeScript types. Review
`git diff --check` and the final diff, including any regenerated files.

- Put `govulncheck` and `golangci-lint` on PATH. Strict mode starts and
  removes a disposable PostgreSQL 16 container on a random loopback port
  unless `AGENTS_PG_TEST_DSN` points to a disposable database. Set
  `AGENTS_TEST_PG_DSN` to override the SDK database. Both need schema creation.
- `./scripts/ci.sh postgres` runs just the focused PostgreSQL checks. It runs all SDK
  `./sessions` tests, workbench `TestPG*` and `TestPostgres*` cases and selected
  shared tests for SQL behavior, concurrency, bridge, handler and IM.
  Name new PostgreSQL-specific tests with the `TestPG` prefix. Keep the
  shared selection in [ci.sh](scripts/ci.sh) and its offline test in sync.
- `./scripts/ci.sh postgres-full` runs SDK sessions and the complete store,
  bridge, handler and IM suites, including IM subpackages. Both PostgreSQL
  commands use the same disposable database setup as strict mode.
- For an intermediate check, `./scripts/ci.sh` without arguments skips
  unconfigured PostgreSQL suites and missing scan or lint tools. Report
  which checks ran, any skips and outstanding failures.
- Use `./scripts/ci.sh frontend` for the full frontend stage. After installing
  frontend dependencies, `./scripts/ci.sh generated` checks both API files.
- The frontend's `npm run build` runs type checking, Vitest, Vite and gzip.
  Use `npm test` for Vitest alone. The lockfile is intentionally ignored.
  For dependency changes also run `npm audit --include=dev` in the frontend
  directory to cover build and test dependencies.
- In scheduler tests, check the cron entry ID across a tick. Its next fire
  time advances normally. Check a fixed deadline only on a long interval.
- For Docker sandbox changes run
  `GOWORK=off go test -race -tags docker_integration ./sandbox/docker` with
  a running Docker daemon and the test images available.

### GitHub Actions

Aim for ordinary PRs to finish within three minutes. The `test` job
aggregates the checks selected by [ci-scope.sh](scripts/ci-scope.sh).
New pushes cancel superseded runs on the same PR. Every push to `main`
runs all standard CI jobs against the module versions in the checkout.

- Documentation changes get a diff check. The generated configuration
  reference also needs the server tests. Frontend-only PRs run lint,
  type checking, Vitest, Vite, gzip, audit and API type verification.
- Go changes run vet, ordinary tests, lint and vulnerability checks for
  the affected modules. SDK changes also exercise the server. Go jobs
  share one frontend bundle and verify both generated API files.
- Database paths add focused PostgreSQL checks. Concurrency-sensitive paths
  enable the race detector for their module. CI, build, dependency and
  unrecognized paths run all standard jobs, including the release size check.
  The [weekly workflow](.github/workflows/postgres.yml) and the
  [release workflow](.github/workflows/release.yml) run `postgres-full`.
- When changing selection rules, update and run `./scripts/ci-scope-test.sh`.
  Run `./scripts/ci-strict-test.sh` for local CI changes. Both run offline.

## SDK changes

- **Runner.** `Run`, `RunSync` and resumes share `launch` in
  [agents/run.go](agents/run.go) and one execution loop. A `RunStream` is
  single-use. Ranging it advances the run on the consumer's goroutine and
  stopping iteration stops the run. Preserve this for both fresh and
  [resumed runs](agents/run_state.go). Use `RunMiddleware` to wrap a run.
- **Models.** OpenAI Responses types from `openai-go/v4` are the canonical
  format. Keep Chat Completions translation inside `models/openai` and
  retries, fallback and routing in model decorators. Provider-hosted tools
  are outside the SDK's scope.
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
  `internal/web/frontend/src/generated/api/` when changed. Store field
  comments and handler `@Description` lines are public API text. Keep internal
  decision references out of them. For shape or media rules Swag cannot
  express, edit `internal/cmd/openapi`. Keep operation IDs stable. Review
  `internal/handler/testdata/operations.txt` and the precondition and client
  classifications in `internal/handler/routes_spec_test.go`. Keep generated
  SDK calls inside the browser API adapter.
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

1. Run `./scripts/release-check.sh "$VERSION"` to check compatibility.
   `./scripts/schema-compat.sh "$OLD_REF"` probes the old release's database
   against HEAD. Read its output even on exit 0. **The optional `--pg` probe
   empties the supplied database.** Use only a disposable test database.
2. `./scripts/release-prep.sh "$VERSION"` changes the server's SDK pin.
   Verify with `./scripts/release-prep.sh --verify "$VERSION"`, then run strict
   CI before committing and `./scripts/ci.sh postgres-full` before tagging.
   For a read-only layout check use
   `./scripts/release-prep.sh --check`.
3. After publication, `./scripts/consumer-smoke.sh "$VERSION"` checks new
   installs, upgrades from the split modules and documented install commands.
