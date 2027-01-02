# Authentication — the workbench

REST requests authenticate with a Bearer token in the `Authorization` header:

- `Authorization: Bearer <token>`

A `?token=<token>` query parameter is not accepted for REST — a token in a URL
leaks into browser history and proxy logs. The WebSocket instead authenticates
at the application level, via its first message
([WebSocket protocol](../reference/protocol.md#websocket-protocol)), resolved
by the same credential check as REST.

The routes live under `/api/v1/auth`; their shapes are in the OpenAPI
document. What a schema cannot say about them:

- `POST /auth/login` validates the static token and is `400` in OAuth mode;
  the `/auth/tokens` routes are `400` in token mode, where the static compare
  is the whole check and a PAT could be minted but never authenticate.
- A **plaintext credential is shown once**: the session token rides only the
  `POST /auth/exchange` response, a PAT (`ags_p_…`) only its create response.
  The OAuth callback redirects into the SPA with a one-time
  `#auth_code=…`, or `#auth_error=<tag>` (`state_mismatch`, `cancelled`,
  `exchange_failed`, `not_allowed`, `disabled`, `login_failed`).
- For `PATCH /auth/users/:id`, keep the user's `revision` from the
  reviewed list and send it in `Expected-Revision`. Recheck role and
  disabled state after a conflict. The change answers `204` with no body, refuses one's own
  account and the local one, and is `409` when the change would leave no
  enabled admin; disabling also revokes every token the account holds.
- `GET /auth/user-labels` (id, name, email) is admin-only, like
  `GET /auth/users`: it serves the admin panel's owner pickers.
- `POST /auth/logout` revokes the session token it is called with; a PAT
  presented to it is left standing.
- In token mode the static token is logged at startup only when the server
  generated it; one passed by `--token` or `AGENTS_TOKEN` is never logged.
- A credential the database cannot resolve (an outage) answers `503
  unavailable`, never `401`: the token stays valid, the per-IP guess budget is
  not charged, and open WebSockets stay up
  ([invariant 71](../explanation/workbench-invariants.md#credentials-and-connections)).

### OAuth mode

`--auth oauth` replaces the single static token with per-user sign-in through
Google and/or GitHub, and database-backed credentials:

```bash
./agents-server --auth oauth --base-url https://agents.example.com \
  --oauth-google-client-id XXX.apps.googleusercontent.com \
  --oauth-google-client-secret '...' \
  --oauth-github-client-id '...' \
  --oauth-github-client-secret '...' \
  --allowed-domains example.com
```

Each provider is optional and one is required; the login page shows a button
per configured provider.

- **Admission is an explicit allowlist** — `--allowed-domains` and/or
  `--allowed-emails` (matched against the provider-verified email, lowercased);
  starting with neither and no `--bootstrap-admin` is a startup error, never
  allow-everyone — the bootstrap admin alone is an allowlist of one. A domain
  with an `@` in it, or an address without one, is a startup error too.
  The address is the whole check whichever provider signed the person in: a
  GitHub account is admitted by its primary verified address, never by
  organization or handle
  ([decisions §5.64](../explanation/decisions.md#564-oauth-sign-in-requires-a-verified-email)).
- **Who is the admin is decided one of two ways.** `--bootstrap-admin <email>`
  names them: implicitly admitted, admin on every login (the recovery hatch),
  and with it set nobody else becomes admin by signing in. Without it, the
  first account created is the admin and later ones are members — a race
  anyone on an allowed domain can win, which the server warns about at
  startup while no account exists. (Two people's simultaneous first logins
  are serialized, so there is one first.)
- **Logins with the same verified email merge into one account** across
  providers; the (provider, subject) identity is the primary key of a login.
  Google reports the address it verified. GitHub's is the account's primary
  address, read from `/user/emails` and taken only when verified: the
  profile's public email is not consulted, and an unverified primary is
  refused rather than replaced by a verified secondary. A GitHub account
  without a display name is named by its login.
- **Profile pictures.** The browser loads `avatar_url` from `/auth/me` or
  shows initials when the URL is missing. The CSP includes the picture
  hosts of configured providers (`https://*.googleusercontent.com` for
  Google and `https://avatars.githubusercontent.com` for GitHub).
- **A login belongs to the browser that started it.** `start` sets one
  HttpOnly cookie (`__Host-agents_oauth` on https, `SameSite=Lax`, ten
  minutes) holding a nonce the pending login remembers; the callback must
  present it, or the `state` — valid as it may be — is a mismatch. Without
  that, an insider's own callback URL opened in a colleague's browser would
  sign the colleague into the insider's account. The cookie is the login
  flow's alone: API requests authenticate by Bearer, never by cookie.
- **Sessions are rows, not JWTs**: a 30-day sliding expiry under a 90-day
  ceiling no amount of use extends, revoked by `/auth/logout`, cleaned hourly.
  The callback hands the SPA a one-time code in the URL fragment; the session
  token itself never appears in a URL.
- **Off-boarding is a switch, not a deletion.** `PATCH /auth/users/:id
  {disabled: true}` keeps the account and everything it owns but refuses
  every credential of theirs — sessions, PATs, a fresh OAuth login
  (`#auth_error=disabled`) — and revokes what they hold; `{disabled: false}`
  lets them back in. `DELETE /auth/users/:id/tokens` signs one out everywhere
  without disabling. Neither the local account nor one's own account is
  managed this way, and the change that would leave no enabled admin is
  refused — `--bootstrap-admin` remains the recovery hatch.
- **A revocation reaches live connections.** REST authenticates every
  request; a WebSocket authenticates once, so each inbound frame resolves
  its credential again before acting — a revoked token, an expired session
  or a changed role closes the connection (close code 1008) instead, and
  the reconnect's auth frame decides afresh. Signing out, revoking a PAT
  and changing a role also close the user's connections outright (the web
  terminal included); a still-valid credential reconnects and carries on.
  The UI uses one `/auth/me` request to verify the stored login and load
  the profile. It fetches the profile again on socket reconnect to pick
  up role changes. A temporary failure lets you retry without signing out.
- **Where the browser keeps the token.** In OAuth mode the session token
  lives in `localStorage`, so every tab shares the 30-day session and a
  sign-out in one tab reloads the others; token mode keeps the static token
  in `sessionStorage`, gone with the tab. An OAuth sign-in started from a
  deep link (`#/session/…`) returns to that view after the code exchange.
- **`--token` is refused in OAuth mode** — programmatic access uses the
  personal access tokens below. The redirect URI to register with a provider
  is `<base-url>/api/v1/auth/oauth/<provider>/callback`, `google` or
  `github`; a GitHub OAuth App holds one callback URL, so each environment
  registers its own app.
- A client secret can come from the environment instead of the flag
  ([configuration reference](../reference/configuration.md#environment-variables)).
  Secrets configure the process only; they are never stored in the database.

**Personal access tokens** (`/auth/tokens`) are OAuth mode's programmatic
credential for curl, scripts and CI: a PAT authenticates everywhere a session
token does, REST and the WS auth frame alike, and `expires_in_days: 0` never
expires.

### Browser sign-in changes

A change of credential invalidates shared reads and cached results.
A write already in flight might still commit. Sign back in as the original
owner and check the target before retrying. A denied operation (`403`)
keeps the login unless the profile endpoint itself rejects it. Never put
session tokens, personal access tokens or callback codes into cache keys,
error reports, traces or screenshots.

### Browser drafts

The composer restores unsent text, uploaded image references and agent and
workspace choices for the same account in the same browser profile. Signing
out keeps these drafts. Token mode uses one local account for everyone who
signs in with the static token.

If a connection drops or another tab changes accounts before a message
can be sent, return to the original account and conversation to retry.
For a first message, open **New**. An ordinary draft clears when the
browser sends the message, before the server starts the run. A workflow
command clears when the workflow starts and leaves images in the draft.

People with access to the browser profile can inspect its local storage.
Use separate browser profiles on a shared device. The workbench ignores
older drafts with no recorded owner. To remove all local drafts, including
those older copies, close the workbench tabs and clear the workbench's site
data in the browser. This also clears sign-in and browser preferences.

### Ownership and roles

Token mode signs everyone in as the local admin. In [OAuth mode](#oauth-mode),
`--bootstrap-admin` designates the admin. Without it, the first account
created becomes admin. See [Authorization](../reference/protocol.md#authorization)
for what admins and members can read and change.

Review the [deployment trust boundary](workbench-deploy.md#trust-boundary)
before sharing infrastructure with a team.
In Settings, admins can filter Agents, Model connections, MCP servers and Skills by
owner. Each list opens on **Show: Mine**. Select **All** in that menu to
include other members' rows. Team controls are under **Administration**. See
[invariant 61](../explanation/workbench-invariants.md#forms-and-navigation) and
[the tutorial](../tutorial/workbench.md#the-rest-of-the-hub).

Under **IM → Agents**, members can
[create private IM agents and duplicate global ones](workbench-im-slack.md#create-and-share-an-im-agent).
Both roles can manage their own Slack connections. Only admins can publish
behavior, set site limits, suspend installations and release abandoned bindings.
Sharing an IM agent gives its author no access to another user's installation.

**Switching auth modes preserves ownership.** Sessions from the other mode
stay with accounts that can no longer sign in. Admins can find ordinary
sessions in the Sessions panel (`GET /sessions?all=true`) and transfer them
with `PUT /sessions/:id/owner` after all runs and tasks stop. If a workspace
is bound, the new owner must own it. Slack and protected management chats
stay with their owners and are omitted from the cross-owner listing.

### Audit log

Admins can read **Audit logs** in Settings or call `GET /auth/audit`.
Pass the last event ID as `?before=<id>` for the next page. Set
`--audit-retention-days` at startup to limit retention. The default of 0
keeps events indefinitely ([invariant 54](../explanation/workbench-invariants.md#startup-and-configuration)).

The server records successful `POST`, `PUT`, `PATCH` and `DELETE` requests
under `/api/v1` as `METHOD /route/pattern` in `audit_events`. Each row
identifies the actor and client IP. Login and code exchange name the
account that signed in. The resource is usually the first path parameter
or the ID created by the request. Details can include an approval verdict,
scope and tool. Request bodies and secrets stay out of the log.

The following actions have their own records, including two workspace
reads. Manual trigger starts use the ordinary API request record.

| Action | Actor | Resource | Detail |
|---|---|---|---|
| `ws.run.create` | Connection user | Session ID | — |
| `ws.approval` | Connection user | Tool call ID | Verdict, scope and tool |
| `terminal.open` | Connection user | Workspace ID | Workspace name and owner ID |
| `workspace.host`, `workspace.export` | Requesting user | Workspace ID | Workspace name |
| `management.<resource>.<operation>` | Session owner | Target ID when known | Operation, agent, run and decision or outcome |
| `trigger.fire` | Session owner | Trigger ID | Source and started run or task ID |
| `trigger.im.fire` | Schedule owner | Schedule ID | Execution ID and initial status |

### Routes without bearer authentication

The MCP OAuth callback (`GET /api/v1/mcp-servers/oauth/callback`) and
[client metadata document](mcp-oauth-troubleshooting.md#register-the-workbench)
accept requests without bearer authentication. So do the OpenAPI document
(`GET /api/v1/openapi.yaml`), the `config`, `login`, `exchange` and `oauth/*`
routes above, and `GET /health`.
The ChatGPT login callback is deliberately absent: its redirect lands on
`localhost`, never on this server, and the user pastes the resulting URL back
through the authenticated `/providers/:id/chatgpt/complete` route
([decisions §5.41](../explanation/decisions.md#541-chatgpt-provider-sign-in-uses-a-pasted-callback)).
Webhook triggers (`POST /hooks/:id`) live outside `/api/` for the same reason a
callback does — the caller is another system, with no token — and prove
themselves by HMAC signature instead
([Workflows](../reference/protocol.md#workflows--apiv1workflows)).
