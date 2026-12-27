# Configuring the workbench

Configure `agents-server` at startup or while it runs
([invariant 54](../explanation/workbench-invariants.md#startup-and-configuration)).

| Configuration | Set via | Takes effect | For |
|---|---|---|---|
| **Process flags** | `agents-server --flag …` | At startup | Network, database, authentication and logging |
| **Environment** | `AGENTS_*` variables | At startup | Keeping secrets off the command line |
| **Runtime settings** | Server settings or API | Live | Policies, limits and attachment storage |

Check `agents-server --help` for flag defaults and `GET /api/v1/setting-defs`
for runtime defaults. The [settings table](#runtime-settings) is generated
from the [registry](../../cmd/agents-server/internal/settings/registry.go)
by running `make settings-doc` in `cmd/agents-server`.
For embedded Go programs, see [Configuring the SDK](../howto/models.md#configuring-the-sdk).

## Process flags

OAuth login requires `--base-url`, at least one provider's client ID and
secret, and at least one of `--allowed-domains`, `--allowed-emails` or
`--bootstrap-admin`. See [OAuth mode](../howto/workbench-auth.md#oauth-mode).

| Flag | Default | Meaning |
|---|---|---|
| `--host` | `127.0.0.1` | Bind address (`0.0.0.0` for LAN) |
| `--port` | `9527` | HTTP port |
| `--db` | `data.db` | SQLite path, or a `postgres://` / `postgresql://` DSN (or env, below) |
| `--base-url` | — | Public origin (`scheme://host[:port]`, no path) |
| `--auth` | `token` | `token` (one static token) or `oauth` (per-user login) |
| `--token` | auto-generated | Static token for token mode only. An explicit token conflicts with `--auth oauth`. |
| `--oauth-google-client-id` | — | Enables the Google login provider |
| `--oauth-google-client-secret` | — | Google secret (or env, below) |
| `--oauth-github-client-id` | — | Enables the GitHub login provider |
| `--oauth-github-client-secret` | — | GitHub secret (or env, below) |
| `--allowed-domains` | — | Comma-separated email domains admitted to OAuth |
| `--allowed-emails` | — | Comma-separated emails admitted to OAuth |
| `--bootstrap-admin` | — | Email that signs in as admin (the recovery hatch) |
| `--secret-key-file` | — | File containing the 32-byte credential-sealing key in base64 or hex |
| `--log-level` | `info` | `debug` / `info` / `warn` / `error` |
| `--log-format` | `text` | `text` / `json` |
| `--trusted-proxies` | none | Proxy IPs/CIDRs whose `X-Forwarded-For` is believed |
| `--audit-retention-days` | `0` (keep forever) | Prune audit entries older than N days |

## Environment variables

These variables supply defaults for the corresponding flags.

| Variable | Flag it backs | Holds |
|---|---|---|
| `AGENTS_DB` | `--db` | The database path or DSN (keeps a PostgreSQL password off argv) |
| `AGENTS_TOKEN` | `--token` | Static token, ignored in OAuth mode |
| `AGENTS_SECRET_KEY` | `--secret-key-file` | The 32-byte credential-sealing key (base64 or hex) |
| `AGENTS_OAUTH_GOOGLE_CLIENT_SECRET` | `--oauth-google-client-secret` | The Google OAuth client secret |
| `AGENTS_OAUTH_GITHUB_CLIENT_SECRET` | `--oauth-github-client-secret` | The GitHub OAuth client secret |

The runtime and client libraries also honor their own variables
([spec §2.14](spec.md#214-the-sdk-reads-no-environment-variable)).

- `HTTPS_PROXY`, `HTTP_PROXY` and `NO_PROXY` control the
  [outbound proxy](../howto/workbench-deploy.md#outbound-proxy).
- `TZ` selects the [server time zone](protocol.md#server-info--apiv1server-read-only)
  for cron triggers. A schedule can override it with `CRON_TZ=`.
- `OPENAI_BASE_URL` can affect [providers](protocol.md#providers--apiv1providers)
  with no explicit API base URL. Slack image requests use a separate default.
- `DOCKER_HOST` selects the Docker daemon when the sandbox's `host` is empty.
  `SSH_AUTH_SOCK` supplies the SSH agent for an `ssh://` sandbox with `ssh_use_agent`.

## Runtime settings

Admins can change shared policies under **Settings → Administration → Server settings**.
Members can review them under **Settings → Server settings**. The **IM** group
controls [automatic replies and schedules](../howto/workbench-im-slack.md#pause-automatic-replies-and-schedules)
and the [Slack relay limit](../howto/workbench-im-slack.md#let-one-app-ask-another).

For API updates with `PUT /api/v1/settings/:key`, permissions and how to restore
defaults, see the [settings API](protocol.md#settings--apiv1settings).
The table groups keys by their entry in the settings registry (invariant 40).

<!-- settings-table:begin — generated from internal/settings/registry.go by `make settings-doc` -->
| Key | Group | Default | Meaning |
|---|---|---|---|
| `system_memory_agent` | system_agents | `off` | Propose session notes or personal preferences from new messages. The owner reviews each diff before saving. |
| `system_command_review_agent` | system_agents | `off` | Review commands against the latest request. Decision agents provide advice only, including in limited auto mode. |
| `system_guardrail_agent` | system_agents | `off` | Review model guardrails. A disabled or unavailable reviewer stops guarded runs. |
| `system_title_agent` | system_agents | `current` | Name new personal sessions after the first accepted input. Only the selected model and provider are used. |
| `system_summary_agent` | system_agents | `off` | Summarize the active conversation on request. This sends recent messages to the selected provider. |
| `system_prompt` | prompt | — | Prepended to every agent unless it overrides it. Keep it tool-agnostic; machine-specific instructions go in a sandbox's Prompt. |
| `trace_retention_days` | tracing | `30` | Prune traces daily. Payloads expire with the session's last span. 0 keeps all. |
| `trace_payload_retention_days` | tracing | — | Days to keep payloads after the last span. Blank or 0 keeps them as long as the spans. |
| `trace_include_sensitive_data` | tracing | `true` | Record prompts, outputs and tool arguments in new runs' traces; off keeps timing and usage only. |
| `trace_span_data_kb` | tracing | `1024` | Larger items, tool arguments or results are stored as markers. |
| `log_sensitive_data` | logging | `false` | Include prompts, tool arguments and model output in SDK log records, shown at --log-level debug. |
| `approval_ttl_minutes` | limits | `1440` | Tool approval waits appear in the transcript. 0 disables the timeout. |
| `max_tasks_per_session` | limits | `6` | The session checks this limit on concurrent tasks at each launch. |
| `task_session_retention_days` | limits | — | Delete finished tasks and transcripts after this period. Results stay. 0 keeps all. |
| `max_terminals_per_sandbox` | limits | `4` (max `32`) | Maximum number of interactive terminals open at once in a sandbox. |
| `sandbox_idle_minutes` | limits | `30` | Stop containers with no run or terminal until the next run. 0 disables idle stop. |
| `im_pause_proactive` | im | `false` | Applies to both modes and discards pending sends. DMs and @mentions still work. |
| `im_relay_limit` | im | `6` (max `100`) | Peer requests per owner and thread since the last human mention. Set to 0 to disable relays. |
| `s3_endpoint` | storage | — | S3-compatible API endpoint image attachments are uploaded to. Save probes the bucket first; Clear turns image input off. |
| `s3_region` | storage | `auto` | Signing region. R2 and MinIO accept "auto"; AWS needs the bucket's real region. |
| `s3_bucket` | storage | — | Bucket the images live in. It must allow PUBLIC READS — providers fetch them anonymously, as can anyone with a link. |
| `s3_access_key_id` | storage | — | S3 access key ID |
| `s3_secret_access_key` | storage | — | S3 secret access key (**secret**: masked on read) |
| `s3_public_base_url` | storage | — | Public prefix object keys are appended to. Changing it (or the bucket) without moving objects breaks past sessions' images. |
| `s3_path_style` | storage | `false` | On puts the bucket in the URL path (MinIO); off uses virtual-hosted addressing (AWS, R2). |
<!-- settings-table:end -->

`system_prompt`'s per-agent override is
[invariant 67](../explanation/workbench-invariants.md#memory-and-context); the sweep behind
`task_session_retention_days` is
[invariant 72](../explanation/workbench-invariants.md#tasks-and-workflows); `max_tasks_per_session`
backs the SDK's `tasks.Config.MaxConcurrentPerParent` resolver.

The two payload limits decide what Replay can seed from. An element past
`trace_span_data_kb` (an input or reply item, a tool's arguments or result,
the system prompt) is stored as a marker, the rest of its span intact, and a
Replay of that call goes without it; the limit applies to new runs, and the
browser's live 256 KiB cap per span is separate
([`trace.span`](protocol.md#server--client)). A session past
`trace_payload_retention_days` keeps its spans' timing, usage and errors, so
the trace panel reads as before, but has no payloads to replay.

Admins configure the `storage` keys together via
[attachment storage](protocol.md#attachments--apiv1attachments).
