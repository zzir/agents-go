# MCP OAuth in the workbench

In **Settings → Resources → MCP servers**, choose **Authentication → OAuth**
and save the server.
Select **Authorize** to open the [SDK's OAuth flow](mcp.md#oauth) or
**Connect** to reconnect a server with a saved grant.

If you see `no configured client registration methods are supported by the
authorization server`, register a client with the provider. Set the redirect
URI to `<base-url>/api/v1/mcp-servers/oauth/callback`. Enter the **Client ID**
and, if required, **Client secret**. **Scopes** limits the request for
both pre-registered and dynamically registered clients. Leave it empty
to accept the server's suggestion. The official Slack MCP server defaults
to `search:read.im` and `im:history` for direct messages.

Changing the endpoint, auth mode, client ID or effective scope set requires
authorization again. When reducing access, also revoke the previous grant
at the provider. See [connection states](../reference/protocol.md#mcp-servers--apiv1mcp-servers).

## Choose tools for agents

Edit a connected server and open **Tool permissions**. New servers in
the editor start with all tools off. Existing servers without a selection
allow every tool. Changing **Enabled** for the first time fixes the list,
so tools the server adds later stay off. Save to apply it to every agent
using this server. Separate configurations can have different selections.

Check **Trust as read-only** only for tools you have reviewed. It allows
planning and skips approval under **Ask before changes**. **Always ask**
still requires approval. The provider's hint is advisory. Disabling a
tool removes its trust. The IM column shows the additional Slack policy.
Changing tool permissions preserves OAuth grants and cannot cancel a call
already sent to the provider.

## The sign-in popup never appeared

The panel opens the popup on the click itself, but a browser set to block
popups still blocks it. The row keeps the authorization URL for the flow it
started: while it is `needs_auth` or `authorizing`, an **Open sign-in page**
link sits beside the button and opens the same page in a tab. Finish there;
the panel's polling picks the result up (the popup's own notification is only
a shortcut). The ChatGPT sign-in under Providers offers the same link beside
its paste field.

## A server stuck at "authorizing"

Check the server log (`--log-level info`). A successful interactive login
writes three lines in order.

1. `mcp oauth authorization URL issued; awaiting browser callback` — carries
   the exact `redirect_uri` the authorization server must send the browser
   back to.
2. `mcp oauth callback: authorization code delivered to the pending connection`.
3. `mcp oauth interactive connect established`.

### No callback line at all

Only the panel's `GET /mcp-servers` poll repeats: the browser never reached
the callback. Two causes:

- The authorization server rejected the `redirect_uri` — a pre-registered
  `oauth_client_id` whose allowed callback does not list this exact path.
  Register the path the first log line names.
- The browser cannot reach the origin the `redirect_uri` names: behind a
  reverse proxy without `--base-url` the URI names the backend, not what the
  browser loaded, since forwarding headers are never consulted. Set
  `--base-url` ([deploying](workbench-deploy.md#deployment)).

A callback that arrives but cannot be matched logs
`mcp oauth callback: could not deliver authorization code` with the reason.

### The code was delivered, then `mcp oauth interactive connect ended without connecting`

If the error says `authorization completed but was not accepted`, the SDK
requested a second authorization during the same connection attempt.
The workbench allows one popup per attempt. Check `has_oauth_token` in
the server's row from `GET /mcp-servers`.

- **`false`** — no saved token is available. Check the authorization
  server's metadata. If the callback includes `iss`, check that the
  server advertises `authorization_response_iss_parameter_supported`
  and that its `issuer` matches the callback value. This can differ when
  a gateway proxies the identity provider's endpoints.
- **`true`** — a saved token exists. Check the token's audience and required
  scopes. Review **Scopes** and the provider's configuration. For a
  [personal Slack assistant](workbench-im-slack.md#use-a-personal-assistant),
  check the workspace and user you authorized.

### Start over

Choose **Retry** while the row says **Authorizing…** to replace the
[pending attempt](../reference/protocol.md#mcp-servers--apiv1mcp-servers).
To re-authorize with a different account, **Clear auth** in the server's edit
form first.
