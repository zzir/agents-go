# MCP OAuth in the workbench

In **Settings → Resources → MCP servers**, choose **Authentication → OAuth**
and save the server.
Select **Authorize** to open the [SDK's OAuth flow](mcp.md#oauth) or
**Connect** to reconnect a server with a saved grant.

If you see `no configured client registration methods are supported by the
authorization server`, register a client with the provider. Set the redirect
URI to `<base-url>/api/v1/mcp-servers/oauth/callback`. Enter the **Client ID**
and, if required, **Client secret**. The **Scopes** field only applies to
dynamic registration. A pre-registered client uses the server's metadata.

Changing the endpoint, auth mode or Client ID drops the stored authorization —
the grant was minted for the previous identity — so the next connect prompts
again. What each status means is in
[the wire surface](../reference/protocol.md#mcp-servers--apiv1mcp-servers).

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
  scopes. For dynamic registration, review **Scopes**. For a pre-registered
  client, check the provider's configuration and metadata.

### Start over

Choose **Retry** while the row says **Authorizing…** to replace the
[pending attempt](../reference/protocol.md#mcp-servers--apiv1mcp-servers).
To re-authorize with a different account, **Clear auth** in the server's edit
form first.
