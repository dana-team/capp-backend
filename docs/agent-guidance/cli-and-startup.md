# cli and startup

### Project Layout

```
cmd/
  server/main.go                # Server entry point, startup sequence
  cappctl/main.go               # CLI entry point
  mcp/main.go                   # capp-mcp entry point
internal/
  mcpserver/                    # capp-mcp ToolSets, bearer-token middleware, backend client wrapper
  testutil/                     # Fake K8s clients, Gin engine helpers, mock managers for handler tests
  server/                       # Gin engine setup, route registration, auth route handlers
  config/                       # Config structs, Viper loading, validation
  auth/                         # AuthManager implementations (passthrough, openshift, ldap)
  authorization/                # Policy parsing, snapshots, observation and UID association
  cluster/                      # ClusterManager, health checks, credential loading
  cfuncsource/                  # Clones a cfunc function's git repository in memory and returns the folder as a deterministic archive
  desiredstate/                 # Desired state records: projection, comparison, Secret sealing, MongoDB store
  middleware/                   # Auth, cluster, logging, metrics, CORS, rate limit, recovery
    policy/                     # Global API classification, authorization and scoped execution
  resources/                    # Resource handler registry
    consts/                     # Label and annotation keys (dana.io/capp-managed, rcs.dana.io/*, capp.dana.io/*)
    utils/                      # Shared handler errors (ErrContextMissing)
    cluster/
      namespaces/               # Mode-specific reads, membership, quota and namespace lifecycle
    namespaced/
      boundcapps/               # Finds Capps that reference a ConfigMap/Secret; restarts the opted-in ones
      capps/                    # Capp CRUD, migrate handler, DTO types, K8s conversion; metrics.go has the observability endpoints
        revisions/              # CappRevision list/get/rollback handler (reuses capps DTOs + BareFromK8s)
      configmaps/               # ConfigMap CRUD handler (dana.io/capp-managed=true filter on list)
      cfunc/pools/              # cfunc pool CRUD (Fission Environments); flavor/size → images/resources from config (opt-in)
      cfunc/functions/          # cfunc function CRUD, test call, logs (Fission Function + Package + HTTP/Time triggers) (opt-in)
      containerspec/            # Env-var and CPU/memory conversion shared by capps and cfunc pools
      secrets/                  # Secret CRUD handler
  cli/                          # cappctl CLI packages (no Gin/K8s imports)
    config/                     # ~/.config/cappctl/config.yaml read/write, context CRUD
    client/                     # HTTP client: auth header, JSON encode/decode, API error mapping
    output/                     # table/wide/json/yaml renderer
    resource/                   # ResourceCommand interface + registry
    root/                       # State struct, root Cobra command, PersistentPreRunE, token refresh
    auth/                       # login, logout, context commands
    capps/                      # Capps ResourceCommand: get/list/create/update/delete/migrate/rollback/rollout/drift
    capprevisions/              # CappRevisions ResourceCommand: get only
    imagebuilds/                # ImageBuilds ResourceCommand: get/create/update/delete/rebuild/migrate/drift
    cfunc/                      # pools and functions ResourceCommands (one generic handler), function invoke/logs, flavors, poolsizes
    driftcmd/                   # --on-drift and drift revert/accept, shared by the resources that have a desired state
  apierrors/                    # Canonical error types
pkg/api/                        # REST API DTOs (capps, namespaces, configmaps, secrets, boundcapps, clusters, cfunc, common); no imports, shared by server, cappctl and capp-mcp
pkg/k8s/                        # Kubernetes scheme builder (registers the Capp and Fission CRD types)
pkg/clientversion/              # backend↔client version check (known clients, User-Agent, warning header, minor comparison); no Gin/K8s imports
api/openapi.yaml                # OpenAPI 3.1 spec (embedded in binary)
helm/
  capp-backend/                 # Helm chart for the server (deployed as a Capp resource)
  capp-mcp/                     # Helm chart for capp-mcp (deployed as a Knative-autoscaled Capp)
deploy/                         # Dockerfiles (server, cappctl, capp-mcp) and reference manifests
```

### cappctl CLI

Binary at `cmd/cappctl/`. Built with Cobra. No Gin or K8s imports (enforced by depguard) — pure Go + stdlib.

**Command tree:**
```
cappctl login / logout
cappctl context list | use <name> | current
cappctl mcp-headers
cappctl completion bash|zsh|fish|powershell
cappctl get      capps [name] [--bound-to secret/<name>|configmap/<name>]
cappctl create   capps
cappctl update   capps <name>
cappctl delete   capps <name>
cappctl migrate  capps <name>
cappctl rollback capps <name> --to-revision N [-y]
cappctl rollout  capps <name> --action promote|abort|retry [--revision REV] [-y]
cappctl rollout  capps <name> --remove-strategy [-y] [--on-drift accept|revert]
cappctl drift    revert|accept capps <name> [-y]
cappctl drift    revert|accept imagebuilds <name> [-y]
cappctl drift    adopt
cappctl get      capprevisions --capp <name> [revision]
cappctl get      imagebuilds [name] [-A]
cappctl create   imagebuilds <name> -f FILE
cappctl update   imagebuilds <name> -f FILE [--on-drift accept|revert]
cappctl rebuild  imagebuilds <name> --tag TAG
cappctl migrate  imagebuilds <name> --target-cluster C --target-namespace N [--delete-source] [-y]
cappctl delete   imagebuilds <name>
cappctl get      flavors | poolsizes
cappctl get      pools|functions [name] [-A]
cappctl create   pools|functions <name> -f FILE
cappctl update   pools|functions <name> -f FILE
cappctl delete   pools|functions <name> [-y]
cappctl invoke   functions <name> [-X METHOD] [-d BODY|@FILE] [-H "Name: value"] [--trigger T]
cappctl logs     functions <name> [--lines N]
```

**Global flags:** `--server`, `--token`, `--cluster`, `--namespace`, `--context`, `--output` (table|wide|json|yaml), `--insecure`

**Env var overrides (CI-friendly):** `CAPP_SERVER`, `CAPP_TOKEN`, `CAPP_CLUSTER`, `CAPP_NAMESPACE`

**Config file:** `~/.config/cappctl/config.yaml` (0600, atomic write). Stores named contexts with server URL, auth mode, access token, expiry, cluster, and namespace; OpenShift contexts may also have a refresh token. LDAP login clears previous refresh credentials and never persists the password.

**LDAP login:** `cappctl login --auth-mode ldap` supports `--username` with LDAP-only `--password-stdin`, or `--token` import. Stdin is bounded to 16 KiB raw bytes, validated as UTF-8, and has at most one terminal LF/CRLF removed; other bytes are preserved. Reject empty passwords, `--password` (even empty), and token/password-flag combinations. Explicit/detected non-LDAP modes reject `--password-stdin` before reading input or starting an interactive flow. LDAP login requires verified HTTPS, rejects `--insecure`, never prompts/opens a browser, and rejects all credential-request redirects without saving a context. Imported JWT `exp` must be usable, positive, numeric, and in the future; parsing it without signature verification supplies local metadata only, never authentication.

**Token expiry and refresh:** `PersistentPreRunE` in `internal/cli/root/root.go` checks selected context tokens before authenticated commands. OpenShift contexts with refresh credentials refresh when expiry is at most 30 seconds away. LDAP contexts never refresh or silently reauthenticate: at or after known expiry, return exactly `LDAP access token expired; run cappctl login again` before handler/network execution. Unexpired LDAP tokens remain usable within the last 30 seconds. Preserve flag > environment > context precedence; `--token`/`CAPP_TOKEN` overrides do not inherit expired active/named context metadata, including when using its server. Backend verification still applies to overrides.

**LDAP automation and trust:** Use a dedicated AD account and supply stdin from a secret store, as shown in [docs/cappctl.md](docs/cappctl.md#ldap). Repeat login explicitly on expiry; stop on rejected credentials and rotate stale secrets rather than retrying. Install private backend HTTPS CAs in the trust store of the workstation/container running the CLI. `auth.ldap.caCert` is the backend's directory trust setting, not CLI backend trust. Preserve existing OpenShift password/browser/direct-token and passthrough behavior. Run `make lint` and `make test` after CLI documentation changes as well as code changes.

**MCP integration:** `cappctl mcp-headers` (`internal/cli/auth/headers.go`) prints `{"Authorization": "Bearer <token>"}` after the same root authentication checks as resource commands. Expired LDAP context tokens produce a nonzero exit and no headers; the helper cannot renew them. Explicit login must precede reconnecting after LDAP expiry. OpenShift refresh remains supported. Configure a Claude Code MCP `headersHelper` with `"headersHelper": "cappctl mcp-headers --context <name>"`; see [the CLI reference](docs/cappctl.md#mcp--claude-code).

**Adding a resource:** implement `ResourceCommand` interface (`internal/cli/resource/handler.go`), call `registry.Register` in `cmd/cappctl/main.go`. No other files change. The interface requires `RegisterMigrateCommand(parent *cobra.Command)`, `RegisterRollbackCommand(parent *cobra.Command)`, `RegisterRolloutCommand(parent *cobra.Command)` and `RegisterDriftCommand(revert, accept *cobra.Command)` — implement as no-ops if migrate, rollback, rollout or drift is not applicable to the resource.

### Startup Sequence
1. Load config (YAML + env vars) → validate
2. Init zap logger
3. Build K8s scheme (register CRD types)
4. Create ClusterManager → connect to clusters → start health checks
5. Connect the desired state store (if `desiredState.enabled`; MongoDB being down does not fail startup)
6. Build resource handler registry
7. Call `server.New`: construct the authorization runtime in backend-policy mode → create AuthManager (based on `auth.mode`) using the runtime's clients when available → assemble the Gin server → start namespace/policy observers and UID workers in backend-policy mode
8. Start auth background cleanup (if the auth manager implements it) → listen on :8080
9. Graceful shutdown on SIGTERM/SIGINT (30s drain)

