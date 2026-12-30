# cappctl — CLI Reference Guide

`cappctl` is the command-line interface for the CAPP backend API. It manages Capp resources across multi-cluster Kubernetes/OpenShift environments.

---

## Building and Installing

```bash
# From the repo root
make build-cli          # produces bin/cappctl

# Or directly
go build -o bin/cappctl ./cmd/cappctl/
```

To embed a version string:

```bash
go build -ldflags "-X main.version=v1.2.3" -o bin/cappctl ./cmd/cappctl/
```

Add `bin/cappctl` to your `PATH`, or copy the binary to `/usr/local/bin/cappctl`.

### Version warnings

`cappctl` sends its version to the backend on every request (`User-Agent: cappctl/<version>`). When the CLI is at least one minor release behind the backend, for example `cappctl` v0.5.2 against backend v0.6.2, the command still runs, but `cappctl` prints this to stderr once:

```
warning: cappctl v0.5.2 is older than capp-backend v0.6.2; upgrade cappctl to v0.6 or later to avoid unexpected errors
```

The warning also appears when the request fails, since an outdated CLI is a likely cause. Patch-level differences, a newer CLI, and unversioned `dev` builds on either side produce no warning. Shell completion never prints it. The backend logs each outdated request as `outdated client` with the client name (`cappctl`), its version, the backend version and the response status. When the authentication chain supplies a verified user, the log also names that user; Kubernetes-mode passthrough has no verified username.

---

## Configuration File

`cappctl` stores named contexts in:

```
~/.config/cappctl/config.yaml
```

The file is written atomically with permissions `0600`. You can override the path with `--config`.

### File Format

```yaml
current-context: my-cluster
contexts:
  - name: my-cluster
    server: https://capp.example.com
    auth-mode: openshift
    token: eyJ...
    refresh-token: eyJ...
    token-expires-at: "2025-06-01T12:00:00Z"
    cluster: production
    namespace: my-team
  - name: local
    server: http://localhost:8080
    auth-mode: passthrough
    token: dev-token
```

Fields per context:

| Field             | Description                                          |
|-------------------|------------------------------------------------------|
| `name`            | Unique context identifier                            |
| `server`          | Backend base URL                                     |
| `auth-mode`       | One of `passthrough`, `openshift`, `ldap` |
| `token`           | Bearer access token                                  |
| `refresh-token`   | Refresh token (openshift mode)                       |
| `token-expires-at`| RFC3339 expiry time of the access token              |
| `cluster`         | Target cluster name                                  |
| `namespace`       | Default namespace                                    |

LDAP contexts store the access token, expiry, and context metadata only. They never store the password or a refresh token. A successful LDAP login replaces previous token/refresh metadata in the named context; a failed login leaves the existing context unchanged.

---

## Backend-policy deployments

Authorization mode is selected by the server, independently of the CLI's authentication mode. Backend-policy supports all three authentication providers with unchanged login commands: LDAP login and explicit re-login after expiry, OpenShift browser/password/direct-token login and refresh, or passthrough token import. No new authorization flag or second migration token is required. Backend-policy assignments replace user RoleBindings for API access; passthrough still requires a caller token accepted by the requested target. `GET /api/v1/auth/mode` reports authentication mode, not authorization mode.

Viewer/editor grants control reads; editor is required for mutations. Operator status alone grants no Capp access. All-namespace lists contain only authorized namespaces inside the cluster allowlist. Migration requires editor at both endpoints, including copy-only requests. A 403 `POLICY_DENIED` requires checking verified identity, assignments and namespace boundaries; a 503 `POLICY_UNAVAILABLE` can reflect initial synchronization or pending namespace association.

OpenShift verifies tokens at its home authority; passthrough verifies at each requested target and may resolve the same token to different users/groups. In backend-policy mode, rejected identities return 401; unavailable reviewers return 503 `INTERNAL_ERROR` with `identity verification is unavailable`. Passthrough cluster discovery omits unavailable targets when another target accepts; the response does not identify these omissions. It returns 503 if none accept and any reviewer is unavailable, 401 if all reject, or an empty successful list when accepted identities have no visible targets. Migration conceals destination rejection or reviewer outage behind 403 `POLICY_DENIED`; source reviewer outages retain 503. See [provider verification](backend-policy.md#provider-verification-and-discovery).

Use the namespace HTTP API for operator membership/quota workflows and full bindings/revision handling. See [backend-policy operations](backend-policy.md#existing-namespace-api) for examples, recovery and deployment prerequisites. Kubernetes-mode CLI usage remains unchanged.

---

## CI with a robot token

In backend-policy deployments with robots enabled, a pipeline uses a robot token
(`capp_rbt_...`) instead of a user login. Set `CAPP_SERVER` and `CAPP_TOKEN` (plus
`CAPP_CLUSTER` and `CAPP_NAMESPACE`); with both set, cappctl needs no context and no
`cappctl login`, and it never parses the token:

```bash
CAPP_SERVER=https://capp-backend.example.com CAPP_TOKEN="$ROBOT_TOKEN" \
  CAPP_CLUSTER=prod CAPP_NAMESPACE=team-a \
  cappctl update capps my-app --image ghcr.io/myorg/my-app:v1.3.0
```

Do not import a robot token with `cappctl login --token`. To create, rotate and delete
robots, see [Robots](#robots) below or the [robots guide](robots.md).

## Global Flags

These flags apply to every command.

| Flag            | Env var          | Default                              | Description                              |
|-----------------|------------------|--------------------------------------|------------------------------------------|
| `--config`      | —                | `~/.config/cappctl/config.yaml`      | Path to config file                      |
| `--context`     | —                | current context                      | Named context to use                     |
| `--server`      | `CAPP_SERVER`    | from context                         | Backend URL                              |
| `--token`       | `CAPP_TOKEN`     | from context                         | Bearer token                             |
| `--cluster`     | `CAPP_CLUSTER`   | from context                         | Target cluster name                      |
| `--namespace`   | `CAPP_NAMESPACE` | from context                         | Target namespace                         |
| `--output`, `-o`| —                | `table`                              | Output format: `table`, `wide`, `json`, `yaml` |
| `--insecure`    | —                | `false`                              | Skip TLS certificate verification        |

**Resolution order for server/token/cluster/namespace on authenticated commands:** flag > environment variable > selected context (`--context`, or the active context).

A `--token` or `CAPP_TOKEN` override does not inherit the selected LDAP context's expiry, including when its server URL comes from that context. The backend still verifies the supplied token. `login` requires explicit `--server` and `--context`; use its `--token` flag for token import.

---

## Environment Variable Overrides

For CI/CD pipelines or scripting, you can bypass the config file entirely:

```bash
export CAPP_SERVER=https://capp.example.com
export CAPP_TOKEN=eyJ...
export CAPP_CLUSTER=production
export CAPP_NAMESPACE=my-team

cappctl get capps
```

---

## Authentication Modes

The server exposes its active auth mode at `GET /api/v1/auth/mode`. `cappctl login` auto-detects it if `--auth-mode` is omitted.

### passthrough

The token is used as-is as a bearer token on every API request. No server-side login call is made.

```bash
cappctl login --server https://capp.example.com --context dev --auth-mode passthrough --token <raw-token>
```

### openshift

Three login paths are available:

**Password (challenge-response):** Uses the built-in `openshift-challenging-client` — the same mechanism as `oc login`. No browser required. Works with any IDP that supports Basic auth challenges (HTPasswd, LDAP, etc.).

```bash
# Interactive (prompts for password)
cappctl login --server https://capp.example.com --context ocp --auth-mode openshift \
  --username alice

# Scripted (--password is hidden from --help)
cappctl login --server https://capp.example.com --context ocp --auth-mode openshift \
  --username alice --password hunter2
```

> Note: password login issues an implicit-grant token — no refresh token is returned. Re-run `login` when the token expires.

**Browser flow:** `cappctl` fetches an authorization URL and opens it in your browser (Linux: `xdg-open`, Windows: `rundll32`). After consent, the token is captured automatically via a local callback server on port 18085.

```bash
cappctl login --server https://capp.example.com --context ocp --auth-mode openshift
```

**Direct token:** Pass a raw OpenShift bearer token obtained externally (e.g. `oc whoami -t`).

```bash
cappctl login --server https://capp.example.com --context ocp --auth-mode openshift \
  --token "$(oc whoami -t)"
```

### ldap

LDAP login requires certificate-verified HTTPS and rejects `--insecure`. Install the backend's issuing CA in the CLI runtime's trust store when using a private CA; see [Backend CA trust](#backend-ca-trust).

**Password from stdin:** Supply `--username` and `--password-stdin`. This flow works without a TTY and never prompts or opens a browser. For a dedicated AD automation account, read the password from a secret-store mount:

```bash
cappctl login --server https://capp.example.com --context ldap-ci \
  --auth-mode ldap --username capp-automation --password-stdin \
  --cluster production --namespace my-team < /run/secrets/capp-ldap-password &&
  cappctl get capps --context ldap-ci
```

The secret store supplies the mounted file; `cappctl` does not create or persist a password file. The resource command runs only after login succeeds. Stop automation on rejected credentials and rotate stale secrets rather than retrying bad passwords. Never log passwords or tokens.

Before running automation, ensure the account's canonical username or resolved groups match the required Kubernetes User/Group RoleBindings (Kubernetes mode) or application role bindings (backend-policy mode); directory search privileges alone grant no Capp permissions. Directory operators own account-lockout policy and recovery. Platform operators must configure distributed login-abuse controls at the gateway: the backend's optional per-IP, per-instance limiter cannot prevent account lockout from attempts across clients or replicas. LDAP provides no ADFS SSO or MFA.

Stdin rules:

- Read through EOF, up to **16 KiB of raw input**, including any final newline; reject overflow and invalid UTF-8 before sending credentials.
- Remove at most one trailing LF or CRLF. Preserve all remaining bytes, including spaces, tabs, and embedded newlines; reject an empty result.
- Reject `--password`, including an explicitly empty value. `--password-stdin` is LDAP-only and is rejected in explicit or auto-detected OpenShift/passthrough mode before reading stdin or entering an interactive flow.
- Reject every credential-request redirect, including same-origin redirects and HTTPS-to-HTTP redirects. Point `--server` at the final HTTPS backend URL; redirect failures do not save a context.

**Import an access token:** If an external login process already obtained an LDAP access JWT, import it without a password exchange:

```bash
cappctl login --server https://capp.example.com --context ldap-ci \
  --auth-mode ldap --token "$LDAP_ACCESS_TOKEN" \
  --cluster production --namespace my-team
```

Do not combine `--token` with `--username`, `--password`, or `--password-stdin`, even if those flags have empty or false values. Import requires a well-formed JWT with a usable positive numeric `exp` in the future. Malformed tokens and missing, nonnumeric, nonpositive, expired, or unpersistable expiry values are rejected without saving.

The CLI parses imported expiry **without verifying the signature**, solely as untrusted local metadata. Import does not authenticate the token or establish its identity or permissions; the backend verifies signature, issuer, audience, purpose, and identity when the token is used. Password login instead records the backend response's `expiresAt`.

LDAP access-token lifetime is configured on the backend with `auth.ldap.tokenTTLSeconds` (default **900 seconds / 15 minutes**). The CLI has no token-lifetime flag. See [LDAP expiry and re-login](#ldap-expiry-and-re-login) for resource and MCP behavior.

---

## Login

```
cappctl login [flags]
```

Authenticates and saves credentials to a named context. The context is set as current after a successful login.

**Required flags:**

| Flag          | Description                                 |
|---------------|---------------------------------------------|
| `--server`    | Backend base URL                            |
| `--context`   | Name to save this context under             |

**Optional flags:**

| Flag          | Description                                              |
|---------------|----------------------------------------------------------|
| `--auth-mode` | `passthrough`, `openshift`, or `ldap` (auto-detected if omitted) |
| `--token`     | Passthrough/OpenShift bearer token or LDAP access JWT import |
| `--cluster`   | Target cluster (when required by auth mode)              |
| `--namespace` | Default namespace to store in the context                |
| `--username`  | Username for OpenShift password login; required for LDAP password login |
| `--password-stdin` | Read LDAP password from stdin; required with LDAP `--username` |
| `--insecure`  | Skip TLS certificate verification; rejected for LDAP login |

**Examples:**

```bash
# Auto-detect an OpenShift backend and use browser login
cappctl login --server https://capp.example.com --context prod

# Passthrough with a bearer token
cappctl login --server https://capp.example.com --context prod \
  --auth-mode passthrough --token $TOKEN

# Store a default namespace
cappctl login --server https://capp.example.com --context prod \
  --auth-mode passthrough --token $TOKEN --namespace my-team
```

---

## Logout

```
cappctl logout [--context <name>]
```

Clears stored credentials (token, refresh token, expiry) from a context without deleting the context entry. Useful for invalidating a session without losing server/cluster settings.

```bash
cappctl logout                     # clears current context
cappctl logout --context staging   # clears a specific context
```

---

## Context Management

### List contexts

```
cappctl context list
```

Prints all configured contexts. The active context is marked with `*`.

```
* prod    https://capp.example.com   openshift
  local   http://localhost:8080       passthrough
```

### Switch context

```
cappctl context use <name>
```

Sets the named context as current and saves the config.

```bash
cappctl context use staging
```

### Print current context

```
cappctl context current
```

Prints the name of the active context, or `(none)` if unset.

---

## Token Refresh

For OpenShift contexts with refresh credentials, `cappctl` automatically refreshes the access token before authenticated commands when the token expires within 30 seconds.

Refresh flow:
1. `PersistentPreRunE` reads the selected context's `token-expires-at` when using its token.
2. If `time.Until(expiry) <= 30s`, it calls `POST /api/v1/auth/refresh` with the refresh token.
3. The new token pair is saved back to the config file.
4. The refreshed token is used for the current request.

If the refresh token is set but `token-expires-at` is zero (unknown expiry), a warning is printed to stderr and the existing token is used without refreshing:

```
warning: refresh token set but token expiry unknown; skipping refresh
```

### LDAP expiry and re-login

LDAP contexts never refresh or silently reauthenticate. Before resource commands and `mcp-headers`, the CLI checks the selected context token's known expiry. At or after that instant it exits with:

```text
LDAP access token expired; run cappctl login again
```

The command handler does not run, no resource/refresh request is sent, and `mcp-headers` emits no headers. A token remains usable until its expiry, including within the last 30 seconds. This applies to both password-login and imported tokens. Contexts with unknown expiry defer token validation to the backend.

Repeat the [LDAP login](#ldap) from the secret store, or import a newly obtained token, then rerun the command. Automation must obtain a fresh token explicitly; rerunning `mcp-headers` alone cannot renew an LDAP token. Flag/environment token overrides follow the precedence described under [Global Flags](#global-flags).

---

## MCP / Claude Code

`cappctl mcp-headers` prints a JSON object containing the selected bearer token for the active (or `--context`-named) context, or a flag/environment override. It uses the same authentication checks as resource commands: OpenShift refresh credentials enable [automatic refresh](#token-refresh), while [expired LDAP context tokens](#ldap-expiry-and-re-login) cause a nonzero exit with no headers. A successful invocation does not itself authenticate the token with the backend.

```
cappctl mcp-headers [--context <name>]
```

**Example:**

```bash
cappctl mcp-headers --context prod
```

```json
{"Authorization":"Bearer eyJhbGciOiJSUzI1NiIsInR5cCI6IkpXVCJ9..."}
```

Wire this command into the Claude Code MCP `headersHelper` configuration below. Each invocation reads the current saved credentials. With LDAP, complete an explicit login before reconnecting after expiry; the helper never reads a password or renews an LDAP token. OpenShift contexts with refresh credentials retain automatic refresh.

```bash
claude mcp add-json capp-mcp '{
  "type": "http",
  "url": "https://capp-mcp.example.com",
  "headersHelper": "cappctl mcp-headers --context prod"
}' --scope user
```

`--scope user` makes the server available across all your projects without committing anything to a repo. Make sure `cappctl` is on `PATH` so the helper command resolves.

---

## Output Formats

Controlled by `--output` / `-o`. Valid values:

| Format  | Description                                           |
|---------|-------------------------------------------------------|
| `table` | Human-readable aligned table (default)                |
| `wide`  | Table with additional columns (e.g. UID for capps)    |
| `json`  | Indented JSON                                         |
| `yaml`  | YAML                                                  |

```bash
cappctl get capps --output json
cappctl get capps -o yaml
cappctl get capps -o wide
```

An invalid format value is rejected immediately with an error message before any API call is made.

---

## Capps

Capps are the primary resource managed by cappctl. All capp commands require `--cluster` (from flag, env `CAPP_CLUSTER`, or context).

### Get / List

```
cappctl get capps [name] [flags]
```

Without a name: lists all Capps. With a name: fetches a single Capp (requires `--namespace`).

**Flags:**

| Flag               | Description                          |
|--------------------|--------------------------------------|
| `-A`, `--all-namespaces` | List across all namespaces (no --namespace needed) |
| `--bound-to` | List the Capps that reference a Secret or ConfigMap: `secret/<name>` or `configmap/<name>` (`cm/<name>`). Requires `--namespace`; cannot be combined with a name or `-A` |

**Examples:**

```bash
# List capps in current namespace
cappctl get capps --cluster prod --namespace my-team

# List all capps across all namespaces
cappctl get capps --cluster prod -A

# Get a single capp by name
cappctl get capps my-app --cluster prod --namespace my-team

# JSON output
cappctl get capps --cluster prod -A -o json

# Which Capps use a Secret, and which of them restart when it changes
cappctl get capps --cluster prod --namespace my-team --bound-to secret/db-creds
```

Table columns: `NAME`, `NAMESPACE`, `IMAGE`, `STATE`, `METRIC`, `AGE`
Wide adds: `UID`, `ROLLOUT`, `RELOAD-ON-CHANGE`

With `--bound-to` the table is `NAME`, `RELOADS`; `-o json|yaml` prints `{boundCapps, toReload}`. A Secret or ConfigMap cannot be deleted through capp-backend while any Capp references it.

### Create

```
cappctl create capps [flags]
```

**Required flags:** `--name`, `--image`, `--cluster`, `--namespace`

**Optional flags:**

| Flag              | Description                                             |
|-------------------|---------------------------------------------------------|
| `--metric`              | Scale metric: `concurrency`, `cpu`, `memory`, `rps`    |
| `--state`               | Initial state: `enabled` or `disabled`                  |
| `--min-replicas`        | Minimum replica count                                   |
| `--activation-scale`    | Replicas to start when scaling up from zero (at least 1, up to the cluster's maximum). Applies only while the Capp has no minimum replica count; `--min-replicas 0` counts as one. Requires container-app-operator v1.1.1 or later on the cluster; an older CRD silently drops it |
| `--scale-delay-seconds` | Delay before scaling down to zero                       |
| `--container-name`      | Container name                                          |
| `--container-port`      | Port the container listens on (Knative default `8080` if never set). Omitting it on update keeps the current port |
| `--container-protocol`  | Protocol the container serves: `http1` (default) or `h2c`, which gRPC needs. Omitting it on update keeps the current protocol; `http1` turns `h2c` off |
| `--env`                 | Environment variable `KEY=VALUE` (repeatable)           |
| `--env-from`            | Inject every key of a ConfigMap or Secret as an environment variable: `configmap/<name>[:PREFIX]` or `secret/<name>[:PREFIX]` (repeatable). The last source wins on a repeated key, and `--env` wins over all of them. On update it replaces all sources, and `--env-from ""` removes them |
| `--reload-on-bound-change` | Restart the Capp when a Secret or ConfigMap it uses (env, envFrom, volumes, imagePullSecrets) is updated through capp-backend. On update, `--reload-on-bound-change=false` turns it off; omitting the flag keeps the current setting |

**Example:**

```bash
cappctl create capps \
  --cluster prod \
  --namespace my-team \
  --name my-app \
  --image ghcr.io/myorg/my-app:v1.2.3 \
  --metric cpu \
  --state enabled \
  --min-replicas 1 \
  --env DB_HOST=postgres \
  --env DB_PORT=5432
```

### Update

```
cappctl update capps <name> [flags]
```

Fetches the current Capp state, applies only the changed flags, and sends a PUT. Fields not specified on the command line are preserved.

**Optional flags:** same as create (except `--name`, which is the positional argument).

**Example:**

```bash
# Update image only
cappctl update capps my-app --cluster prod --namespace my-team --image ghcr.io/myorg/my-app:v1.3.0

# Scale down and disable
cappctl update capps my-app --cluster prod --namespace my-team --state disabled --min-replicas 0

# Replace all env vars
cappctl update capps my-app --cluster prod --namespace my-team --env DB_HOST=newhost --env DB_PORT=5433

# Inject a whole ConfigMap, and a Secret with a prefix
cappctl update capps my-app --cluster prod --namespace my-team --env-from configmap/app-env --env-from secret/db:DB_
```

#### When the Capp has drifted

If [desired state](desired-state.md) is enabled and somebody changed the Capp directly in the cluster, `update` fails and lists the differences. Choose what to do with them:

```bash
cappctl update capps my-app --image web:2 --on-drift accept   # keep the live changes
cappctl update capps my-app --image web:2 --on-drift revert   # discard them first
```

`rollout capps <name> --remove-strategy` takes the same flag. Pipelines that must not stop on drift need to pass one of the two values.

### Drift

Requires a backend with [desired state](desired-state.md) enabled. `get capps -o wide` has a `DRIFT` column.

```bash
cappctl drift revert capps my-app [-y]   # make the cluster match the desired state
cappctl drift accept capps my-app [-y]   # make the desired state match the cluster
cappctl drift adopt                      # record everything in the namespace that has no desired state
```

`revert` and `accept` show the differences and ask for confirmation. They fail when the Capp changes between showing and confirming. `revert` recreates a Capp that is missing.

### Delete

```
cappctl delete capps <name> [flags]
```

Prompts for confirmation before deleting. Use `--yes` / `-y` to skip.

**Flags:**

| Flag       | Short | Description                  |
|------------|-------|------------------------------|
| `--yes`    | `-y`  | Skip confirmation prompt     |

**Example:**

```bash
cappctl delete capps my-app --cluster prod --namespace my-team
# → Delete Capp "my-app" in namespace "my-team" on cluster "prod"? [y/N]

cappctl delete capps my-app --cluster prod --namespace my-team -y
```

### Migrate

```
cappctl migrate capps <name> [flags]
```

Migrates a Capp to another cluster or namespace. Copies the Capp and the managed Secrets/ConfigMaps it is bound to; a bound object already on the target, managed and with the same content (for example from migrating another Capp that shares it), is reused and counted as "reused on target". Optionally deletes the source Capp after migration.

**Required flags:**

| Flag                 | Description                          |
|----------------------|--------------------------------------|
| `--target-cluster`   | Target cluster name                  |
| `--target-namespace` | Target namespace                     |

**Optional flags:**

| Flag                 | Short | Description                                         |
|----------------------|-------|-----------------------------------------------------|
| `--target-hostname`  |       | Replacement hostname for the target Capp; required on copy when source has a hostname |
| `--delete-source`    |       | Delete the source Capp after migration               |
| `--yes`              | `-y`  | Skip confirmation prompt (only applies with `--delete-source`) |

**Examples:**

```bash
# Copy a Capp without a custom hostname
cappctl migrate capps my-app --cluster east --namespace team-a \
  --target-cluster west --target-namespace team-a

# Copy a Capp with a custom hostname (required when source has one)
cappctl migrate capps my-app --cluster east --namespace team-a \
  --target-cluster west --target-namespace team-a \
  --target-hostname new-app.example.com

# Move and rename hostname
cappctl migrate capps my-app --cluster east --namespace team-a \
  --target-cluster west --target-namespace team-b --delete-source \
  --target-hostname new-app.example.com -y

# Move keeping the same hostname
cappctl migrate capps my-app --cluster east --namespace team-a \
  --target-cluster west --target-namespace team-b --delete-source
# → Migrate Capp "my-app" from east/team-a to west/team-b and DELETE source? [y/N]
```

### Staged rollouts

Requires container-app-operator v0.12.0 or later on the cluster. An older CRD silently drops the strategy, so check that it appears in the command's output.

Set a strategy with `create` or `update`. `--rollout-stage` takes `PERCENT[:DURATION]`, is repeatable, and replaces all existing stages. Every stage except the last needs a duration. The operator's webhook rejects other invalid combinations.

```bash
# Canary: 10% for 5 minutes, 50% for 10 minutes, then 100%
cappctl update capps my-app \
  --rollout-stage 10:5m --rollout-stage 50:10m --rollout-stage 100 \
  --rollout-auto-rollback --rollout-progress-deadline 10m

# Blue-green: the candidate gets no traffic until promoted
cappctl update capps my-app --rollout-stage 0
```

Updating a Capp without these flags keeps its strategy. See the rollout's state with `cappctl get capps my-app -o yaml` under `status.rollout`, or its phase with `-o wide`.

Act on the current candidate with `cappctl rollout`:

```bash
# Prompts with the current candidate's name
cappctl rollout capps my-app --action promote

# Automation must name the revision
cappctl rollout capps my-app --action abort --revision my-app-00002 -y

# Restart a Failed, RolledBack or Aborted rollout, or one held by a strategy change
cappctl rollout capps my-app --action retry
```

The operator applies actions asynchronously. An action the Capp's status shows cannot apply fails immediately, for example when the revision is no longer the candidate. A promote of a candidate that is not Ready is accepted and then rejected only by a `RolloutPromoteRejected` Warning event, visible with `kubectl get events`.

Removing the strategy moves live traffic:

```bash
cappctl rollout capps my-app --remove-strategy
```

If a Ready candidate is rolling out, it is promoted to 100%. Otherwise traffic is pinned to the stable revision until a newer revision is Ready. `cappctl rollback` to a revision that has no strategy removes the strategy with the same effect.

---

## Robots

Robot tokens are long-lived, namespace-scoped bearer tokens for CI in backend-policy
deployments with `authorization.robots.enabled`; see [robots](robots.md). These commands use
your own login: editors of the namespace may create, rotate and delete; viewers may list and
get; cluster operators may list, get and delete. A robot token cannot manage robots.

```
cappctl get    robots [name]
cappctl create robots <name> --role viewer|editor [--ttl-days N] [--description TEXT]
cappctl rotate robots <name> [--ttl-days N] [-y]
cappctl delete robots <name> [-y]
```

`create` and `rotate` print the token once. In table output stdout carries only the token
and everything else goes to stderr, so a script can capture it; with `-o json` or `-o yaml`
the whole response, token included, goes to stdout. The backend keeps only a hash, so store
the token in your CI secret store straight away. `get` never shows a token.

| Flag | Command | Description |
|------|---------|-------------|
| `--role` | create | `viewer` or `editor` (required) |
| `--ttl-days` | create, rotate | Token lifetime in days. Create defaults to the backend's `defaultTTLDays`; rotate keeps the robot's lifetime, capped at `maxTTLDays` |
| `--description` | create | Free text up to 256 characters |
| `--yes`, `-y` | rotate, delete | Skip the confirmation prompt |

`rotate` asks for confirmation on stderr, because the old token stops working at once and
there is no overlap: rotate, update the CI secret, rerun the pipeline. If a create response
was lost, a retry answers 409 `ALREADY_EXISTS`; rotate the robot to get a token. A robot
whose namespace was deleted and created again shows as `orphaned`, grants nothing and cannot
be rotated: delete it and create it again.

```bash
TOKEN=$(cappctl create robots deployer --role editor --ttl-days 90 --cluster prod --namespace team-a)
cappctl get robots --cluster prod --namespace team-a
# NAME       ROLE     STATUS   EXPIRES      AGE
# deployer   editor   active   2027-03-16   0s
cappctl rotate robots deployer --cluster prod --namespace team-a -y > new-token.txt
cappctl delete robots deployer --cluster prod --namespace team-a
```

---

## Insecure TLS

For OpenShift/passthrough development, `--insecure` permits a self-signed or untrusted server certificate:

```bash
cappctl login --server https://local.dev:8443 --context dev --insecure --auth-mode passthrough --token test
cappctl get capps --cluster local --insecure
```

The flag must be passed to every command (it is not saved to the context). For persistent insecure access, set it in a shell alias or wrapper script.

### Backend CA trust

LDAP login rejects `--insecure`. Install the private CA that issued the backend HTTPS certificate in the OS trust store used by `cappctl`, on the workstation or inside the automation container where it runs. For example, on Fedora/RHEL, an administrator can install a PEM CA certificate with:

```bash
sudo install -m 0644 capp-backend-ca.crt /etc/pki/ca-trust/source/anchors/capp-backend-ca.crt
sudo update-ca-trust extract
```

Use your operating system's equivalent CA-installation procedure elsewhere, then run `cappctl login` over HTTPS without `--insecure`. The certificate must also match the hostname in `--server`. The CLI has no CA flag; it uses the runtime's trust store.

The backend setting `auth.ldap.caCert` establishes trust for the backend's **LDAPS directory connections**. It does not install the backend HTTPS CA for the CLI. Configure these two trust relationships separately.

---
## Shell Completion

`cappctl` supports tab completion for bash, zsh, fish, and PowerShell.

### Bash
```bash
# Current session only
source <(cappctl completion bash)

# Permanent (Linux)
cappctl completion bash > /etc/bash_completion.d/cappctl

# Permanent (macOS)
cappctl completion bash > $(brew --prefix)/etc/bash_completion.d/cappctl
```

### Zsh
```bash
# Current session only
source <(cappctl completion zsh)

# Permanent — add to ~/.zshrc if not already there:
mkdir -p ~/.zsh/completions
cappctl completion zsh > ~/.zsh/completions/_cappctl
echo 'fpath=(~/.zsh/completions $fpath)' >> ~/.zshrc
echo 'autoload -U compinit && compinit' >> ~/.zshrc
source ~/.zshrc
```

### Fish
```bash
cappctl completion fish > ~/.config/fish/completions/cappctl.fish
```

### PowerShell
```powershell
cappctl completion powershell | Out-String | Invoke-Expression
# To persist, add the above line to your PowerShell profile ($PROFILE)
```

---

## Quick Start

```bash
# 1. Log in
cappctl login --server https://capp.example.com --context prod \
  --auth-mode passthrough --token $TOKEN --namespace my-team

# 2. Check current context
cappctl context current

# 3. List all Capps
cappctl get capps -A

# 4. Create a Capp
cappctl create capps --name hello --image nginx:latest

# 5. Update the image
cappctl update capps hello --image nginx:1.27

# 6. Delete the Capp
cappctl delete capps hello -y

# 7. Log out
cappctl logout
```

### ImageBuild lifecycle

ImageBuilds are independent of Capps. Configure durable intent in a JSON or YAML file; credential references contain Secret names, not Secret values:

```yaml
name: app-build
spec:
  source:
    type: Git
    git:
      url: https://github.com/example/app.git
      revision: main
      cloneSecret: git-credentials
  buildFile:
    mode: Present
  output:
    image: registry.example.com/team/app
    pushSecret: registry-credentials
  gitWebhook:
    secretName: app-build-webhook
    secretKey: token
```

```sh
cappctl create imagebuilds app-build -f imagebuild.yaml
cappctl get imagebuilds
cappctl get imagebuilds -A
cappctl get imagebuilds app-build -o yaml
cappctl update imagebuilds app-build -f imagebuild.yaml
cappctl rebuild imagebuilds app-build --tag release-1
cappctl migrate imagebuilds app-build --target-cluster west --target-namespace team-b [--delete-source] [-y]
cappctl drift revert|accept imagebuilds app-build [-y]
cappctl delete imagebuilds app-build
```

`migrate` copies the ImageBuild, or moves it with `--delete-source`, which asks for confirmation unless you pass `-y`. Two ImageBuilds of one cluster cannot share an output image repository, so within a cluster only a move works. The referenced Secrets are not copied; create them at the destination. The backend refuses an ImageBuild that has no finished build or a pending one, and one that uses `onPush` or `gitWebhook`.

With [desired state](desired-state.md) enabled, an update of an ImageBuild that was changed outside the API fails and lists the differences. Repeat it with `--on-drift accept` or `--on-drift revert`. The file replaces the whole configuration either way. `get imagebuilds -o wide` has a `DRIFT` column.

Create the `app-build-webhook` Secret in the ImageBuild namespace with the `token` key set to a random webhook token. Send requests to `/api/v1/clusters/<cluster>/namespaces/<namespace>/imagebuilds/app-build/git-webhook` with that token in `X-Gitlab-Token` and a JSON body such as `{"tag":"release-1"}`. Standard GitLab push payloads do not contain this top-level `tag` field; use a webhook payload template or an intermediary that supplies the intended output tag. Capp reads the referenced Secret when a webhook arrives. This reference is separate from `onPush`, which configures the Image Builder Operator webhook; the two trigger modes cannot be enabled together.

The backend identity configured for the target cluster must have Kubernetes `get` permission on the referenced Secret in the ImageBuild namespace. In Kubernetes authorization mode, grant this permission to that backend identity; webhook requests do not use the credentials of the user who configured the ImageBuild.

Select the cluster and namespace through flags or the active context. `get imagebuilds` without a name lists every namespace you can read when you pass `-A` (`--all-namespaces`) or select no namespace, and the table then shows each ImageBuild's namespace; `-A` cannot be combined with a name. Update replaces the entire configuration, clearing omitted optional fields. Configuration changes do not start a build. A rebuild response means the request was accepted, not that a build started or completed; inspect status separately. A published image does not imply a Capp rollout.

OnPush requires `spec.rebuild.mode: OnPush` and `spec.onPush` webhook Secret name and key. OnPush and annotation rebuild requests are mutually exclusive. OnPush pins the build source revision and output tag to the pushed commit SHA.

### cfunc pools and functions

These commands need a backend with `resources.cfunc.enabled`, and with `resources.cfunc.functions.enabled` for functions. Otherwise they fail with 404.

A **pool** is a set of warm pods of one language runtime. A **function** is code from a git repository that runs in a pool of its own namespace, plus the triggers that call it. Describe both in a JSON or YAML file:

```yaml
# pool.yaml
flavor: python        # cappctl get flavors
size: small           # cappctl get poolsizes; optional
poolSize: 2           # warm pods; optional
env:
  - name: LOG_LEVEL
    value: info
```

```yaml
# function.yaml
pool: py
source:
  url: https://git.example.com/team/functions.git
  ref: main
  path: hello
timeoutSeconds: 30
secretVolumes:
  - secretName: db-credentials
triggers:
  - name: web
    type: http
    methods: [GET, POST]
  - name: nightly
    type: cron
    schedule: "0 2 * * *"
```

```sh
cappctl get flavors
cappctl get poolsizes

cappctl create pools py -f pool.yaml
cappctl create functions hello -f function.yaml
cappctl get pools [name] [-A]
cappctl get functions [name] [-A]
cappctl update functions hello -f function.yaml
cappctl delete functions hello [-y]
cappctl delete pools py [-y]
```

- `-f -` reads the file from stdin. Unknown fields are refused, and a `name` in the file must match the argument.
- `update` replaces the whole configuration, so a field left out is reset or cleared.
- `get` without a name lists every namespace you can read when you pass `-A` or select no namespace. `-o wide` adds columns.
- The backend clones the code before it answers a create or an update of a function, so either can take a minute. The build runs after that: the `BUILD` column shows its state, and `-o yaml` its log.
- When a create reports that the function is saved but something else failed, run `update` with the same file to finish it.
- A pool cannot be deleted while a function uses it.

#### Invoke a function

`invoke` sends one HTTP request to a function through one of its http triggers:

```sh
cappctl invoke functions hello
cappctl invoke functions hello -X POST -H "Content-Type: application/json" -d '{"name":"dana"}'
cappctl invoke functions hello -X PUT -d @body.json --trigger api
echo '{"name":"dana"}' | cappctl invoke functions hello -X POST -d @-
```

| Flag | Short | Description |
|---|---|---|
| `--method` | `-X` | HTTP method. The trigger must serve it. Default: the trigger's first method, also when you send a body |
| `--data` | `-d` | Request body, `@FILE` to read it from a file, or `@-` for stdin. UTF-8 text only |
| `--header` | `-H` | Request header `Name: value` (repeatable). No `Content-Type` is set unless you send one |
| `--trigger` | | The http trigger to call. Required when the function has more than one |

The answer's body goes to stdout and its status line to stderr, so you can pipe the body. `-o wide` adds the response headers, and `-o json` or `-o yaml` prints the whole answer to stdout. The command succeeds when the function answered, whatever the status code; check `statusCode` in the JSON output in scripts.

A function without an http trigger, or a trigger whose path has a variable, cannot be invoked. The backend needs `cfuncRouterURL` for the cluster, or it answers 501.

#### Logs

```sh
cappctl logs functions hello [--lines 200]
```

Prints the end of the log of each pod that serves the function now, newest pod first (100 lines each by default, at most 1000). An idle pod is removed together with its log, so only recent calls show.
