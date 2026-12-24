# Deploying the workbench

Taking `agents-server` beyond `go run`. Start at
[Running the workbench](../tutorial/workbench.md) if you have not got it up yet.

### Requirements

Only sandboxes need anything beyond the binary: a Docker daemon — this
machine's, or a remote one over SSH or TCP — or any service speaking the E2B
API. The server shells out to no binary. Which daemon or service a sandbox
uses is its config, in
[Sandboxes](../reference/protocol.md#sandboxes--apiv1sandboxes). A source
build needs Go 1.27 and Node 22 — the versions CI and the release build pin
([building it](../tutorial/workbench.md#get-a-binary)).

### The container image

Published to GHCR and Docker Hub on each release:

```bash
docker run -p 9527:9527 -v agents-data:/data ghcr.io/zzir/agents-server:latest --host 0.0.0.0
```

Pass `--host 0.0.0.0` — the default `127.0.0.1` is unreachable from outside the
container. State persists in the `/data` volume (the default `data.db` lands
there) and the startup token is printed to the container logs. Any other flags
go on the same line; swap the image for `zzir/agents-server:latest` to pull from
Docker Hub. A sandbox of type `docker` inside the container still needs a
daemon to talk to — the host's socket mounted in, as
[`scripts/docker-compose.yml`](../../scripts/docker-compose.yml) does, or a
remote one over SSH or TCP. That compose file runs the container as
`user: root` — the image is distroless and non-root; root is what the mounted
socket needs — and ships `AGENTS_TOKEN=change-me-please` as a placeholder:
change it before the first start.

### Deployment

Standing alone on localhost, no flags are needed. Behind a TLS-terminating
reverse proxy, two things change:

- **`--base-url` is required for OAuth flows** — MCP server OAuth, and
  `--auth oauth` refuses to start without it. Every externally visible URL is
  derived from it, never from `Forwarded` / `X-Forwarded-*`, which a direct
  client could forge. Only a bare `scheme://host[:port]` is accepted; the app
  assumes it is mounted at the proxy's root.
- **`--trusted-proxies` is required behind a proxy.** It names who may set
  `X-Forwarded-For`, and that header is where the client IP for the rate
  budgets and the access log comes from. Without it every request arrives
  from the proxy's address, so the whole team shares one per-IP budget — and
  the server warns at startup when `--base-url` is set without it. The
  default trusts no proxy: a direct client could otherwise put any address
  in the header and dodge the budgets. (This overrides gin's trust-everyone
  default.)

The server itself speaks plain HTTP; TLS is the proxy's job, and so is HSTS:
the server sends the other security headers (CSP, `X-Frame-Options`,
`X-Content-Type-Options`, `Referrer-Policy`) but never
`Strict-Transport-Security`, which only the endpoint terminating TLS can
vouch for. Compression is
not: API responses go out gzip-compressed from 1 KiB when the client accepts
it, the UI's assets are pre-compressed at build, and the WebSocket stays
uncompressed by design — a proxy that compresses on its own gains nothing
there. Three per-IP
budgets exist, each answering `429` with code `rate_limited` when exceeded:

- **Credential guesses, 10/min.** A failed bearer on any authenticated route
  or on the WebSocket auth frame, a token login, a code exchange. A bearer
  that authenticates spends nothing — a signed-in client is never limited,
  however many tabs it opens — and an IP that has exhausted the budget is
  refused before its credential is checked.
- **OAuth flow steps, 60/min** (`oauth/*/start`, `oauth/*/callback`), burst
  30: they allocate server state per call but guess nothing.
- **Webhooks, 60/min** (`/hooks/:id`), burst 30.

`/auth/config` is a static fact and carries no budget.

### Outbound proxy

There is no proxy flag or setting: the server honors the variables Go's
`net/http` reads, and they cover every outbound request — model APIs, MCP
servers, skill imports, the attachment bucket, sandbox services and the OAuth
login exchange (decisions §5.89). Set them on the process and restart:

```bash
HTTPS_PROXY=http://127.0.0.1:7890 NO_PROXY=localhost,127.0.0.1 agents-server --auth oauth …
```

`socks5://` works too. In a container the proxy must listen on an address the
container can reach — `host.docker.internal` on Docker Desktop, the host's
LAN address otherwise — and the proxy must accept connections from it (a
loopback-only listener will not). List in `NO_PROXY` every HTTP endpoint the
proxy must not sit in front of: a LAN MCP server, a local model server,
MinIO, and a `DOCKER_HOST` reached over TCP. The compose file in
[`scripts/`](../../scripts/docker-compose.yml) carries the two lines commented out.

### Trust boundary

The model is **one team, one trust boundary**. Three consequences an operator
owns from outside the server:

- **Member-supplied URLs are not SSRF-guarded.** MCP server endpoints, provider
  base URLs and skill imports are outbound requests to addresses a member
  typed, with no private-network defence (decisions §5.29). Confine egress at
  the network — a firewall, or an allowlisting proxy set as the
  [outbound proxy](#outbound-proxy) — if members are not fully trusted or the
  server can reach an internal network.
- **Credentials are plaintext at rest without a key.** Set `AGENTS_SECRET_KEY`
  (or `--secret-key-file`) to seal provider keys and OAuth tokens; without it
  they are stored in the clear and the server warns once at startup.
  **Settings → Administration → Server settings** shows whether they are sealed.
- **Image attachments are world-readable by URL** — the bucket is public-read
  by design (decisions §5.42), the only protection an unguessable key.
- **A shared sandbox is a shared shell.** Every member who can pick one
  executes on that host under the credentials the server stores — the
  single-workspace model, not an oversight.

### Logging

Structured records over [`log/slog`](https://pkg.go.dev/log/slog), to stderr.
`--log-format json` emits one JSON object per record for a collector; `text` is
the terminal default. A bad `--log-level` or `--log-format` is a start-up
error, not a silent fallback — a typo must not quietly turn logging down.

The SDK's own run-loop records join the same stream, so turns, tool calls,
handoffs and compaction show up beside the server's; most of them are `Debug`,
so it takes `--log-level debug` to see them. Whether they carry session
content is `log_sensitive_data` — stderr — which is a different switch from
`trace_include_sensitive_data`, the database one
([runtime settings](../reference/configuration.md#runtime-settings)).

---

## Database

SQLite in WAL mode with a 5s busy timeout by default — both applied as PRAGMA
statements and verified when the database opens, because the two SQLite drivers
the build can pick disagree on DSN pragma syntax and silently drop what they
don't recognize. Give `--db`, or `AGENTS_DB` to keep the password off the
command line, a `postgres://` (or `postgresql://`) DSN to use PostgreSQL 16+
instead — same schema, created the same way; the Postgres pool is capped at 16
connections:

```bash
AGENTS_DB='postgres://user:pass@localhost:5432/agents?sslmode=disable' ./agents-server
```

Run **one instance per database**
([invariant 63](../explanation/workbench-invariants.md)): on PostgreSQL a
startup advisory lock refuses a second, and it lives on one long-held
connection — leave `idle_session_timeout` off for the workbench's role. On
SQLite the single-file assumption stands. Horizontal scaling is on the
[roadmap](../explanation/scope.md), not shipped.

Every id that names one of our entities is a `uuid` column: UUIDv4 for
ordinary entities, UUIDv7 for the append-heavy `entries`, `trace_events` and
`audit_events` — the latter two's ids double as the pagination cursors
(`before_id` / `before`). Order is read off an id only where nothing better
exists: a session's entries are read, forked and compacted in `seq` order, while
trace events have no `seq` and list by id, which is append order within one
process and nothing more. An identifier of foreign shape stays text — entry
ids (`e<seq>`), span ids (`span_<hex>`), a model's `tool_call_id`. "Unset" is
NULL, never `""`. The token-mode local account has the fixed id
`00000000-0000-0000-0000-000000000001`. A path id that is not a UUID answers
404 on both databases; inside a statement PostgreSQL still refuses one that
SQLite would store as text. [CI on PRs and main](../../AGENTS.md#github-actions) runs
all SDK session tests and selected workbench tests on PostgreSQL when
database checks apply. The weekly and release workflows run the complete
PostgreSQL suites.

Run `./scripts/ci.sh postgres` for the focused PostgreSQL checks or
`./scripts/ci.sh postgres-full` for the complete suites. Both start a
temporary PostgreSQL container unless you point `AGENTS_PG_TEST_DSN`
at an existing disposable database. The test role needs permission
to create schemas. Each fixture uses a fresh schema and drops it on cleanup.
To run just the SDK SQL suite, set `TEST_DATABASE_URL` to the test database
URL and run this command from the repository root.

```sh
AGENTS_TEST_PG_DSN="$TEST_DATABASE_URL" GOWORK=off go test -count=1 ./sessions
```

Tables are created automatically on startup:

| Table               | Description                                                                         |
|---------------------|-------------------------------------------------------------------------------------|
| `sessions`          | Sessions; `owner_id` is the one ownership column (see [Ownership and roles](workbench-auth.md#ownership-and-roles)) |
| `entries`           | Session entries (the transcript, annotations and compaction checkpoints)            |
| `append_points`     | Where each session stands: branch tip + highest sequence number (see invariant 26)  |
| `agent_configs`     | Agent configurations                                                                |
| `mcp_servers`       | MCP server configurations                                                           |
| `skills`            | Stored `SKILL.md` documents (name/description denormalized from frontmatter)        |
| `im_accounts`, `im_places`, `im_conversations` | Slack credentials, locations and thread mappings. See [Connecting Slack](workbench-im-slack.md). |
| `im_approvals`, `im_relays` | One-use card references and shared per-thread relay limits |
| `im_inbound`, `im_runs`, `im_outbound` | Receipt, execution and delivery records, including private messages |
| `im_schedules`, `im_schedule_runs`, `im_followups` | Recurring and one-time schedules, execution snapshots and the original thread and due time for each follow-up |
| `im_file_options`, `im_file_deliveries` | Long-reply file settings, reply digests, Slack file IDs, sharing stages and text fallback reasons |
| `im_image_bindings`, `im_image_disclosures` | Verified primary model and provider revision, and the DM notices that cover that revision |
| `im_image_inputs` | Temporary Slack file references and image processing status. The workbench keeps the image bytes in memory. |
| `session_orders` | Pending local instructions and the source session and generation |
| `memories` | Global, personal, agent, session and IM location memory files |
| `attachments`       | Image attachments: the bucket key and owner of each upload, and whether a message bound it |
| `settings`          | Global key-value settings                                                           |
| `sandboxes`         | Sandbox rows: where it runs (`docker` / `e2b`) and what runs on it                  |
| `workspaces`        | Per-user working trees on a sandbox (decisions §5.28); storage derived from the ids |
| `guardrails`        | Custom guardrail definitions                                                        |
| `trace_events`      | Trace spans (agent, generation, function, handoff, compaction) + run lineage; payload referenced from `trace_blobs`; pruned in batches by `trace_retention_days` |
| `trace_blobs`       | Payload elements of a session's spans (input items, replies, tool definitions, instructions): one row per distinct element per session, gzip-compressed when smaller; dropped with the session's last event or by `trace_payload_retention_days` |
| `pending_approvals` | Runs paused for human-in-the-loop tool approval (persisted so they survive restart) |
| `tasks`             | Background tasks — sub-agents spawned via `spawn_task`, workflow executions and background commands (`kind`, `state`) — durable identity and status |
| `providers`         | Model-API endpoints and their credentials; agents reference one |
| `workflows`         | Fixed step sequences (each step: agent + prompt, with a stable id); an execution is a `tasks` row |
| `audit_events`      | Who did what, to what, when — see [Audit log](workbench-auth.md#audit-log)                          |
| `wakeups`           | "This session is owed a turn carrying this" — the debt background work leaves behind; settled rows are pruned after 7 days |
| `context_profiles`  | One row per session: what its last build put in front of the transcript (prompt layers, tool surface) |
| `users`             | Accounts and roles (see [Ownership and roles](workbench-auth.md#ownership-and-roles))                |
| `identities`        | OAuth identities linked to a user                                                   |
| `auth_tokens`       | Session tokens and personal access tokens (hashes only)                             |
| `triggers`          | Cron and webhook starts filed on a session (see [Workflows](../reference/protocol.md#workflows--apiv1workflows)) |

Upgrading from v0.6.0 requires a fresh database on both SQLite and
PostgreSQL. Its `sessions` table lacks the IM origin and binding fields.
Back up the old database and keep the matching application version and
encryption key for rollback. Stop the old server before starting the new
one with a different database path or DSN. To roll back, stop the new
server before reopening the old database with the original version.
Startup creates missing tables and indexes, including the file and image
tables. Connections that predate these features have both options off.
After a restart, review **IM → Agents → Verify** before retrying interrupted sends.
Run one server per database. A second instance can mistake live sends for
interrupted deliveries.

**Check pending approvals before a rollback.** A database can have compatible
tables and still hold pauses the older server cannot read. This build writes
RunState 1.10 for every new or re-saved tool pause, even with overflow
recovery disabled. It reads 1.4 through 1.10. A server limited to 1.9
discards a 1.10 approval when someone tries to resolve it.

Pause new work and finish outstanding approvals with the writing version
before switching to an older server. If that is impossible, keep the new
database intact and restore the pre-upgrade backup with its matching binary
and key. Work since that backup will be absent from the restored database.
See the [RunState version window](../explanation/decisions.md#518-a-runstate-decodes-across-a-version-window-and-the-window-is-earned).

There is no migration mechanism yet
([decisions §5.59](../explanation/decisions.md#559-a-schema-change-recreates-the-database)):
a release that requires a different shape for an existing table or index
refuses an incompatible database at startup
([invariant 25](../explanation/workbench-invariants.md)) and the database must
be recreated. Before upgrading across one, export what you need — workspace
files with `GET /api/v1/workspaces/:id/export`, memories with
`GET /api/v1/memories`; sessions, users, tokens and the audit log have no
export. Back up the database file (or dump the PostgreSQL database) before any
upgrade. Each release's notes open with whether it refuses the previous
release's database, on SQLite and PostgreSQL; `./scripts/schema-compat.sh
<tag> [--pg <DSN>]` answers the same for a checkout (the PostgreSQL database
named is wiped first, so point it at a throwaway one).
