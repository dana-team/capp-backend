# RCS in Claude Desktop

capp-mcp can hand out a Claude plugin and log users in through their browser,
so people who never use a terminal or `cappctl` can work with RCS from Claude
Desktop. The plugin adds an **RCS assistant** agent, the RCS skills
(`capp-deploy`, `capp-review`, `capp-rollout`, `capp-troubleshoot`) and the
RCS tools; the user signs in with the login they already use for RCS.

## For users

1. Open `https://<capp-mcp host>/plugin.zip` (your platform team gives you the
   link) and save `rcs-plugin.zip`.
2. In Claude Desktop: **Customize → Plugins → Add plugin → Upload plugin**, and
   choose the file.
3. Ask Claude about your apps on RCS. The first time, Claude opens the RCS
   sign-in page in your browser: sign in with your company account
   (OpenShift login, or username and password).

When the sign-in expires Claude opens the page again. After a capp-mcp upgrade,
download and upload the plugin again to get the new agent and skills (Claude
Desktop does not update an uploaded plugin by itself).

The assistant asks before anything that deletes, replaces, moves traffic,
rolls back or changes access, and Claude also asks for approval on those tools
(they are marked destructive). Every action runs as the signed-in user, so
nobody can do through Claude what they cannot do in the RCS UI.

## For operators

### capp-mcp

capp-mcp needs a public https address that the user's Claude can reach, and a
key that seals the login state (it scales across pods, so every replica needs
the same key):

```yaml
# helm/capp-mcp values
route:
  enabled: true
  hostname: capp-mcp.example.com   # publicURL defaults to https://<hostname>
oauth:
  enabled: true
  existingSecret: capp-mcp-oauth    # key "oauth-key": openssl rand -base64 32
```

| Value | Env | Meaning |
|---|---|---|
| `publicURL` | `CAPP_MCP_PUBLIC_URL` | External base URL. Required for OAuth; with OAuth on, also enables `GET /plugin.zip` (without the key the route stays off and capp-mcp logs a warning, since the plugin could not sign in). |
| `oauth.key` / `oauth.existingSecret` | `CAPP_MCP_OAUTH_KEY` | base64 of 32 bytes. Changing it signs everyone out. |
| `oauth.redirectUris` | `CAPP_MCP_OAUTH_REDIRECT_URIS` | Exact callbacks a client may register, https or an app's own scheme. Default: Claude's (`https://claude.ai/api/mcp/auth_callback`, `https://claude.com/api/mcp/auth_callback`) and Claude Desktop's (`claude://claude.ai/mcp-auth-callback/sdk`). A list set here replaces the default, so keep the entries you need. Loopback http callbacks are always allowed. |

With OAuth on, `POST /mcp` answers 401 with a `WWW-Authenticate` challenge
when the request has no token or one the backend refuses (checked with
`GET /api/v1/auth/whoami`, cached 30 s), which is what makes Claude start or
renew the login. A client that sends its own token, such as Claude Code with
`cappctl mcp-headers`, works as before.

`make build-plugin PUBLIC_URL=https://capp-mcp.example.com` (or
`capp-mcp --write-plugin=rcs-plugin.zip --public-url=...`) writes the same zip,
for an administrator who distributes it centrally instead of linking to
`/plugin.zip`. The capp-mcp at that URL must have the OAuth login on: the
plugin carries no token.

### capp-backend

The login follows the backend's `GET /api/v1/auth/mode`:

- **openshift**: the browser goes to the OpenShift login. capp-mcp's callback
  must be allowed by the backend and registered on the OAuth client:

  ```yaml
  # helm/capp-backend values
  config:
    auth:
      openshift:
        additionalRedirectUris:
          - https://capp-mcp.example.com/oauth/callback
  ```

  The chart adds each entry as a
  `serviceaccounts.openshift.io/oauth-redirecturi.extra-<n>` annotation on the
  service-account OAuth client. Claude refreshes the session with the OpenShift
  refresh token.
- **ldap**: capp-mcp shows a username and password page and checks it with
  `POST /api/v1/auth/login`. There is no refresh: the user signs in again when
  the token expires, after `auth.ldap` token lifetime. capp-mcp forwards the
  user's address in `X-Forwarded-For`, so the backend's per-IP rate limit
  counts users, not capp-mcp.
- **passthrough**: no browser login; the sign-in page says so. Use
  `cappctl mcp-headers` instead.

## How the login works

capp-mcp is an OAuth 2.1 authorization server (`internal/mcpserver/oauth`)
that brokers to capp-backend and issues the backend's own tokens, so RBAC,
`whoami` and audit see the real user.

```
Claude ──POST /mcp──────────────▶ capp-mcp: 401 + resource_metadata
Claude ──GET  /.well-known/*────▶ capp-mcp: endpoints
Claude ──POST /oauth/register───▶ capp-mcp: client_id (sealed registration)
browser ─GET  /oauth/authorize──▶ capp-mcp ── GET /auth/mode ──▶ backend
   openshift: 302 to OpenShift (state cookie) → /oauth/callback → POST /auth/openshift/callback
   ldap:      login page → POST /oauth/login → POST /auth/login
browser ◀─302 redirect_uri?code=…  (sealed: tokens + PKCE challenge, 60 s)
Claude ──POST /oauth/token──────▶ capp-mcp: backend access token (+ sealed refresh token)
```

Nothing is stored: client registrations, the pending login, codes and refresh
tokens are AES-GCM sealed values, each bound to its purpose. Consequences:

- A registration never expires and cannot be revoked one by one; rotate the
  key to drop them all.
- An authorization code is valid for 60 s and is not single-use (no shared
  store); PKCE (S256, required) makes a stolen code useless without the
  client's verifier.
- A refresh token is bound to the client it was issued to and is valid as long
  as the backend's refresh token is.

Only allow-listed redirect URIs can be registered, because the login page would
otherwise send a user's code to any site that registered itself.
