# Deploying the workbench

Taking `agents-server` beyond `go run`. Start at
[Running the workbench](../tutorial/workbench.md) if you have not got it up yet.

### Requirements

The release binary includes the UI and uses SQLite by default.
[Building from source](../tutorial/workbench.md#build-from-source) needs Go 1.27
and Node.js 22. Optional [sandboxes](../reference/protocol.md#sandboxes--apiv1sandboxes)
need a local Docker daemon, a remote daemon over SSH or TCP, or an
E2B-compatible service. [Image uploads](attachments.md) require an
S3-compatible bucket.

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

The default local setup needs no flags. Behind a reverse proxy, configure
the public origin and client IP handling.

- **`--base-url`** sets the public origin for OAuth callbacks. Use
  `scheme://host[:port]` and serve the app at the root. OAuth sign-in
  requires this flag at startup. MCP OAuth falls back to the direct
  request's scheme and host and ignores forwarding headers.
- **`--trusted-proxies`** lists the proxy IPs or CIDRs allowed to supply
  `X-Forwarded-For` for rate limits and access logs. The default trusts no
  proxy, so proxied clients share the proxy's IP limits. Setting
  `--base-url` alone triggers a startup warning.

Configure TLS and HSTS on the proxy. The server speaks plain HTTP and
sets CSP, `X-Frame-Options`, `X-Content-Type-Options` and `Referrer-Policy`.
It serves precompressed UI assets and gzips API responses from 1 KiB for
clients that accept gzip. Run events, replay streams and WebSocket traffic
stay uncompressed.

Each row below has a separate per-IP limit. Exceeding one returns `429`
with code `rate_limited`.

| What counts | Per minute | Burst |
|---|---:|---:|
| Failed bearer checks across REST and WebSocket authentication | 10 | 10 |
| All token login and code exchange requests combined | 10 | 10 |
| OAuth login starts and callbacks combined | 60 | 30 |
| Webhooks (`/hooks/:id`) | 60 | 30 |

After too many failed bearer checks, the server refuses new authenticated
requests and WebSocket upgrades from that IP before checking credentials.
`/auth/config` has no rate limit.

### Outbound proxy

There is no proxy flag or setting: the server honors the variables Go's
`net/http` reads, and they cover every outbound request — model APIs, MCP
servers, skill imports, the attachment bucket, sandbox services and the OAuth
login exchange (decisions §5.89). Set them on the process and restart:

```bash
HTTPS_PROXY=http://127.0.0.1:7890 NO_PROXY=localhost,127.0.0.1 ./agents-server
```

`socks5://` works too. In a container the proxy must listen on an address the
container can reach — `host.docker.internal` on Docker Desktop, the host's
LAN address otherwise — and the proxy must accept connections from it (a
loopback-only listener will not). List in `NO_PROXY` every HTTP endpoint the
proxy must not sit in front of: a LAN MCP server, a local model server,
MinIO, and a `DOCKER_HOST` reached over TCP. The compose file in
[`scripts/`](../../scripts/docker-compose.yml) carries the two lines commented out.

### Trust boundary

The workbench assumes **one team, one trust boundary**.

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
- **A sandbox connects to shared infrastructure.** Members can create
  personal [workspaces](../reference/protocol.md#workspaces--apiv1workspaces)
  on it using the server's stored credentials. Sessions bound to the same
  workspace share its files and running environment.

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
([invariant 63](../explanation/workbench-invariants.md#startup-and-configuration)): on PostgreSQL a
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
`./scripts/ci.sh postgres-full` for the complete suites. Both commands and
`./scripts/ci.sh --strict` start a temporary PostgreSQL container and remove
it together with its anonymous data volume on exit, including test failures.
Set `AGENTS_PG_TEST_DSN` to use an existing disposable database and skip
Docker startup and cleanup. The test role needs permission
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
| `append_points`     | Branch tip and highest sequence number. [Required for every nonempty session](../explanation/workbench-invariants.md#storage-and-concurrency). |
| `agent_configs`     | Agent configurations                                                                |
| `mcp_servers`       | MCP server configurations                                                           |
| `skills`            | Stored `SKILL.md` documents (name/description denormalized from frontmatter)        |
| `im_accounts`, `im_places`, `im_conversations` | Slack credentials, locations and thread mappings. See [Connecting Slack](workbench-im-slack.md). |
| `im_definitions` | [Private and global IM behavior](workbench-im-slack.md#create-and-share-an-im-agent), author and version |
| `im_connection_snapshots` | Definition ID, name, revision and response mode applied to each private connection |
| `im_session_titles` | Manual title overrides and original agent names for Slack mentions |
| `im_approvals`, `im_relays` | One-use card references and per-owner, per-thread relay counts and stop state |
| `im_dm_approvers`, `im_unified_reviewers`, `im_approval_dms` | Private reviewers, explicit grants for channel and scheduled reviews, and links from DM cards to decisions |
| `im_guardrail_contacts` | Optional Slack member ID shown in safety notices for a connection |
| `im_card_updates` | Verified destinations and pending edits for approval cards and thread status |
| `im_memory_proposals` | Temporary versioned memory changes awaiting delivery and review |
| `im_inbound`, `im_runs`, `im_outbound` | Receipt, execution and delivery records, including private messages |
| `im_schedules`, `im_schedule_runs`, `im_followups` | Recurring and one-time schedules, execution snapshots and follow-up targets |
| `im_file_options`, `im_file_deliveries` | Long-reply file settings, reply checksums, Slack file IDs, sharing stages and text fallback reasons |
| `im_image_bindings`, `im_image_disclosures` | Verified primary model and provider revision, and the DM notices that cover that revision |
| `im_image_inputs` | Temporary Slack file references and image processing status. The workbench keeps the image bytes in memory. |
| `session_note_proposals` | One pending session or personal file diff per ordinary session |
| `session_note_progress` | Last reviewed message per session and destination |
| `session_summaries` | Latest display summary with owner, generation and branch leaf |
| `session_orders` | Pending local instructions and the source session and generation |
| `memories` | Global, personal, agent, session, IM connection and location memory files |
| `attachments`       | Image attachments: the bucket key and owner of each upload, and whether a message bound it |
| `settings` | [Server policies](../reference/configuration.md#runtime-settings), including the IM pause and Slack relay limit |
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

## Upgrades and rollback

The reviewed-write schema changes the workbench tables. Back up the prior
database and its credential key. Stage the server and embedded UI together
on a **fresh** database. An incompatible schema fails startup. Keep the
old database intact and stop its writers before switching traffic. To
roll back, stop the new instance and restore the previous binary, database
and key together. Writes made after cutover require separate reconciliation.

This release breaks the REST contract. Update external clients from the
[served schema](../reference/protocol.md#openapi) and refresh browser tabs
at cutover. Mixing earlier clients and the new server is unsupported.
Old timestamps, numeric edit versions in JSON or query strings and echoed
read-only fields cannot authorize a write. See
[reviewed configuration writes](../reference/protocol.md#reviewed-configuration-writes)
and [private Slack connections](../reference/protocol.md#private-slack-connections).

Validate the new instance before admitting traffic. Sign in as a member
and an admin, read a private record and submit two saves from the same
revision. Expect one success and one `409`. Check installation ownership,
masked credentials and runtime status. Recover an uncertain command by
checking its receipt or execution history before deciding to run again.

For compatible databases, startup checks the schema and
leaves agent settings unchanged. Before starting, replace wildcard approvals
with `approval_mode: "always"`, store guardrail names as a JSON array and
supply each [fallback](../reference/protocol.md#agents--apiv1agents)
as a provider ID with an optional model. Remove any inline keys.
Restart command pauses saved before executor
pinning. Check [guardrail names](../reference/protocol.md#guardrails--apiv1guardrails)
for collisions with reserved names.

On the first startup with [history pagination](../reference/protocol.md#message-pagination),
allow extra time and disk space to index existing messages and trace events.
The server builds the two indexes automatically on compatible databases.
Later startups reuse them.

**Upgrading a database with the previous IM schema requires a fresh
database.** The relay key now includes the connection owner, and
connection names are unique per owner. There is no conversion of
previous Slack accounts to definitions and reviewed connections.
Back up the old installation before switching. Recreate the
[IM agents and connections](workbench-im-slack.md#create-and-share-an-im-agent)
and verify their access lists before enabling them.

**Upgrading from v0.6.0 requires a fresh SQLite or PostgreSQL database.**
Its `sessions` table lacks the IM origin and binding fields. Startup creates
missing tables and indexes but refuses incompatible schemas
([decisions §5.59](../explanation/decisions.md#559-incompatible-schemas-require-a-fresh-database)).
Check the release notes or run `./scripts/schema-compat.sh <tag>` for a
checkout. The optional `--pg <DSN>` probe **empties the specified database**.
Use a disposable database for that probe.

1. Before switching databases, export workspace files with
   `GET /api/v1/workspaces/:id/export` and save any
   [memory files](../reference/protocol.md#memories--apiv1memories) you need.
   Sessions, users, tokens and the audit log have no bulk export.
2. Stop the old server and back up the database. Keep the matching binary
   and encryption key for rollback.
3. Start the new server with a different database path or DSN if a fresh
   database is required. After a restart, check **IM → Agents → Verify**
   before retrying interrupted sends.

**Before reverting to a release with admin-only Slack installations**,
disable member connections and drain sockets, pending decisions and queued
deliveries. Check the actual restored database with a local Slack substitute.
An older binary may connect before checking the owner. Stay on this release
if a downgrade could restore suspended or retired installations.

**Check pending approvals before changing versions.** The database tables
can match even when a pending approval uses a different
[RunState schema](../reference/spec.md#resuming-a-paused-run). Resolving
such an approval discards it and requires starting the run again.

Pause new work and finish outstanding approvals and Slack status deliveries
with the writing version before upgrading or rolling back. If that is
impossible, keep the new database intact, stop the new server and restore
the pre-upgrade backup with its matching binary and key. Work since that
backup will be absent from the restored database.
