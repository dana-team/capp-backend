# Architecture

## Architecture

Multi-cluster API gateway for Capp resources, built with **Go + Gin**.

### Request Flow
```
Request → Recovery → Logging → Metrics → CORS → ClientVersion → RateLimit → Auth → ClusterResolution → ResourceHandler
```

The flow below describes Kubernetes authorization mode (the default).

1. **Auth middleware** validates the token (mode-dependent) and attaches a credential to context
2. **Cluster middleware** resolves `:cluster` param, checks health, builds a per-request scoped K8s client with the user's credential, validates namespace against allowed list. It also sets an admin client (`AdminK8sClientKey`, the cluster's own SA credential with no impersonation) for discovery-style listing such as namespaces. Context keys live in `internal/middleware/keys.go`.
3. **Resource handler** performs the CRUD operation using the scoped client

Handler tests use `internal/testutil` (fake controller-runtime clients with SAR allow/deny variants, `EngineHelper` for HTTP calls, and mock Auth/Cluster managers) instead of real clusters.

Backend-policy mode (LDAP, OpenShift or passthrough) installs a global chain from `internal/middleware/policy`: classify the registered method/route, authenticate nonpublic requests, authorize the operation/target, then prepare execution. It does not run Kubernetes-mode Auth/Cluster groups or install a generic admin client. Ordinary operations receive a namespace-bound execution client; aggregate/migration paths authorize each namespace separately. Missing authorization context must deny rather than fall back.

`internal/authorization` owns strict assignments, per-cluster namespace/policy observations and metadata-only UID association. `internal/server/authorization.go` owns startup/readiness/shutdown; HTTP work drains before workers stop. The namespace handler's narrow administration component owns system-client policy/quota/lifecycle access. Operator users OR groups authorize administration without granting ordinary resource access. See [backend-policy operations](docs/backend-policy.md) for contracts and recovery; implementation does not establish a shipped release or deployment validation.

### API Routes

> The `auth + cluster` annotations and permission-review descriptions below describe Kubernetes authorization mode. Backend-policy uses the global classification/role table, operator-only namespace mutations, and policy-filtered discovery. Capp and function metrics APIs are denied in that mode.

> **Rule:** Every route change or addition must also update `api/openapi.yaml`. Use the `gin-openapi-sync` skill to regenerate it when you have it (it is a user-level skill, not part of this repo); otherwise edit the spec by hand. No test checks the spec against the registered routes, so drift is only caught in review.

```
/healthz, /readyz, /metrics, /docs, /openapi.yaml     (no auth)
GET    /api/v1/sizes                                   (no auth) — t-shirt size presets from config `cappSizes`
GET    /api/v1/cfunc/flavors                           (no auth) — flavor names only; exists only when resources.cfunc.enabled
GET    /api/v1/cfunc/sizes                             (no auth) — size names only; exists only when resources.cfunc.enabled

GET    /api/v1/auth/mode                               (no auth)
POST   /api/v1/auth/login                              (no auth)
POST   /api/v1/auth/refresh                            (no auth)
GET    /api/v1/auth/openshift/authorize                (no auth, openshift mode only)
POST   /api/v1/auth/openshift/callback                 (no auth, openshift mode only)
GET    /api/v1/clusters[/:cluster]                     (auth)

GET    /api/v1/clusters/:cluster/namespaces            (auth + cluster) — lists CAPP-labeled namespaces, filtered by SelfSubjectAccessReview
POST   /api/v1/clusters/:cluster/namespaces            (auth + cluster) — creates namespace with dana.io/capp-ns=true label; response includes canCreate field
GET    /api/v1/clusters/:cluster/namespaces/:namespace (auth + cluster)
PUT    /api/v1/clusters/:cluster/namespaces/:namespace (auth + cluster) — recreates the RoleBinding and ResourceQuota from the body (full replace); quota `cpu`/`memory` cap `requests.cpu`/`requests.memory`, and a quota still on the `limits.*` keys an earlier version wrote is read as the quota and moved to `requests.*` on its next PUT
PATCH  /api/v1/clusters/:cluster/namespaces/:namespace (auth + cluster) — updates the RoleBinding only; allowed for anyone who can create Capps in the namespace
DELETE /api/v1/clusters/:cluster/namespaces/:namespace (auth + cluster) — deletes empty namespace; 409 if Capps exist

GET    /api/v1/clusters/:cluster/capps                 (auth + cluster) — list all capps across namespaces
       /api/v1/clusters/:cluster/namespaces/:namespace/capps[/:name]         (CRUD)
POST   /api/v1/clusters/:cluster/namespaces/:namespace/capps/:name/rollout   (auth + cluster) — promote/abort/retry a staged rollout by setting the rcs.dana.io/rollout annotation; 202, applied asynchronously by the operator; 409 when status shows the action cannot apply
DELETE /api/v1/clusters/:cluster/namespaces/:namespace/capps/:name/rollout/strategy  (auth + cluster) — remove the rollout strategy; moves live traffic (operator promotes a Ready candidate, otherwise pins to stable)
POST   /api/v1/clusters/:cluster/namespaces/:namespace/capps/:name/migrate  (auth + cluster) — migrate Capp to another cluster/namespace with the managed Secrets/ConfigMaps it is bound to (`boundcapps.Referenced`, incl. `logSpec.passwordSecret`); a bound object already on the target that is managed and has the same content (Secret type+data, ConfigMap data+binaryData) is reused (`reusedSecrets`/`reusedConfigMaps`), anything else there is 409 before any write, and rollback deletes only what the request created; requires targetHostname on copy when source has a custom hostname
GET    /api/v1/clusters/:cluster/namespaces/:namespace/capps/:name/metrics            (auth + cluster) — list configured metrics (resources.observability.metrics); 501 if observability disabled
GET    /api/v1/clusters/:cluster/namespaces/:namespace/capps/:name/metrics/:metric    (auth + cluster) — run a configured metric (single `query` or up to 10 `series` lines, queried in parallel, returned in legend order) with $selector replaced by Capp namespace/name/cluster matchers; instant by default, range with start+end+step; Capp read is the authz check; 502 PROMETHEUS_QUERY_FAILED on upstream errors
GET    /api/v1/clusters/:cluster/namespaces/:namespace/capps/:name/logs     (auth + cluster) — SSE stream (text/event-stream) of the logs of every pod of the Capp (label rcs.dana.io/parent-capp), joining pods as they start; query pod, container, tailLines (default 100, max 1000) or, to resume, podSinceTime (repeated `<pod>=<time>`) plus sinceTime for pods not named; 503 LOG_STREAMS_BUSY over `resources.capps.maxLogStreams`; ends after 30 min with an `end` event; viewer or editor in backend-policy mode
GET    /api/v1/clusters/:cluster/namespaces/:namespace/capps/:name/revisions                     (auth + cluster) — list CappRevisions (label rcs.dana.io/cappName), newest first
GET    /api/v1/clusters/:cluster/namespaces/:namespace/capps/:name/revisions/:revision           (auth + cluster) — get revision by number (spec.revisionNumber, not object name)
POST   /api/v1/clusters/:cluster/namespaces/:namespace/capps/:name/revisions/:revision/rollback  (auth + cluster) — apply revision's spec/labels/annotations to live Capp
       /api/v1/clusters/:cluster/namespaces/:namespace/configmaps[/:name]    (CRUD)
GET    /api/v1/clusters/:cluster/namespaces/:namespace/configmaps/names     (auth + cluster) — list configmap names only
       /api/v1/clusters/:cluster/namespaces/:namespace/secrets[/:name]       (CRUD)
GET    /api/v1/clusters/:cluster/namespaces/:namespace/secrets/names         (auth + cluster) — list secret names only
GET    /api/v1/clusters/:cluster/namespaces/:namespace/{configmaps,secrets}/:name/bound  (auth + cluster) — Capps referencing the resource + the opted-in subset (`toReload`)
POST   /api/v1/clusters/:cluster/namespaces/:namespace/{capps,configmaps,secrets}/:name/drift/{revert,accept}  (auth + cluster) — body `{generation, liveVersion}` from the drift the caller saw, else 409 DRIFT_DETECTED; 501 unless desiredState.enabled
POST   /api/v1/clusters/:cluster/namespaces/:namespace/drift/{revert,accept}  (auth + cluster) — the namespace's own quota and membership; revert needs what PUT needs
POST   /api/v1/clusters/:cluster/namespaces/:namespace/drift/adopt  (auth + cluster) — record everything in the namespace that has no desired state yet; never replaces one
GET    /api/v1/clusters/:cluster/configmaps            (auth + cluster) — list all configmaps across namespaces (dana.io/capp-managed=true only)
GET    /api/v1/clusters/:cluster/secrets               (auth + cluster) — list all secrets across namespaces

# cfuncpools handler — routes exist only when resources.cfunc.enabled (default false)
GET    /api/v1/clusters/:cluster/cfunc/pools           (auth + cluster) — list cfunc pools (Fission Environments) across namespaces
       /api/v1/clusters/:cluster/namespaces/:namespace/cfunc/pools[/:name]   (CRUD) — DELETE is 409 while a Function in the namespace uses it

# cfuncfunctions handler — routes exist only when resources.cfunc.functions.enabled (default false)
GET    /api/v1/clusters/:cluster/cfunc/functions       (auth + cluster) — list cfunc functions across namespaces
       /api/v1/clusters/:cluster/namespaces/:namespace/cfunc/functions[/:name]   (CRUD) — one object = Fission Function + Package + triggers
POST   /api/v1/clusters/:cluster/namespaces/:namespace/cfunc/functions/:name/test  (auth + cluster) — one call through an http trigger to clusters[].cfuncRouterURL; 501 without it
GET    /api/v1/clusters/:cluster/namespaces/:namespace/cfunc/functions/:name/logs  (auth + cluster) — tail of the pods that serve the function now; viewer or editor in backend-policy mode
GET    /api/v1/clusters/:cluster/namespaces/:namespace/cfunc/functions/:name/metrics[/:metric]  (auth + cluster) — like the Capp metrics routes, from resources.observability.functionMetrics; 501 if none is configured; Function read is the authz check
```

### Key Patterns

**ResourceHandler interface** (`internal/resources/registry.go`): Pluggable handlers register routes and are enabled/disabled via config. Current handlers: `capps`, `capprevisions`, `namespaces`, `configmaps`, `secrets`, `cfuncpools`, `cfuncfunctions`. To add a new resource type, implement the interface, register it in `cmd/server/main.go`, and add its name to the `enabledResources` map there (plus a `ResourcesConfig` field and default in `internal/config/config.go`). The registry skips only names explicitly set to `false`; a handler missing from the map is always mounted. A new route also needs a rule in `internal/middleware/policy/routes.go` (an unlisted route is denied in backend-policy mode; `TestNewPolicyRouteCoverage` fails on one) and RBAC in both `helm/capp-backend/templates/capp-user-cr.yaml` (Kubernetes mode) and `clusterrole.yaml` (backend-policy mode).

**Desired state and drift** (`internal/desiredstate`, `internal/resources/tracking`, DTOs in `pkg/api/drift`, `desiredState` config, operator guide in `docs/desired-state.md`, decisions and their reasons in `docs/desired-state-design.md`): off by default; a nil `*tracking.Tracker` means disabled, and all its methods and those of `*tracking.Write` accept nil. Drift is computed only when an object is read, there is no watcher and no loop. `desiredstate.StateOf` projects the fields users own (`state.go`); the same projection of the live object is compared with the stored one, so a field the operator writes must be dropped there or it is permanent false drift. Labels and annotations are compared only for recorded keys. Records are JSON text, not BSON documents, because BSON loses `resource.Quantity`. **Write order:** `Begin` (reads the record, never fails the request) → optional `ResolveDrift`/`CheckDrift` → cluster write → `Save` with the object the cluster returned (detached from the request context; generation-guarded, and on a conflict it records what is live). **MongoDB is a backup and must never block a change:** when the record cannot be read, compared or saved, the write goes ahead, is not recorded, and carries a `DESIRED_STATE_FAILED` warning on a 2xx; an update that could not check drift must not be recorded even if MongoDB is back. Only revert, accept, adopt and `onDrift=revert` answer 503 (`Require`). `desiredstate.WithCooldown` leaves an unreachable store alone for 10s. Every handler that writes a tracked kind must do this; a write that only changes dropped fields (rollout action, bound-Capp restarts) must not. **Reads:** look at the store only after the cluster answered the caller's own read, so the cluster's access rules also cover desired state; lists across namespaces in backend-policy mode must use `policy.AggregateNamespaces`. **Updates of a drifted object** (PUT, namespace PATCH, rollout strategy removal) answer 409 `DRIFT_DETECTED` unless `?onDrift=accept|revert`, because they copy unmanaged live fields that would otherwise be recorded silently. `liveVersion` is a keyed hash of the projection, not a resourceVersion, which changes on every status update; its key is `desiredState.encryption.versionKey`, never an encryption key, so rotating the active key does not change it across replicas. **Deletes** pass the reader and object to `Write.Delete`/`Tracker.Forget`: on `ErrConflict` (an update recorded after `Begin`) they re-read the record and the object and delete at the latest generation while the object is gone or terminating, up to `saveAttempts`, then warn. ConfigMap/Secret lists call `FindUnlisted`, so a record whose object only lost `dana.io/capp-managed` is a `changed` missing entry with a `liveVersion`, not `missing`. Adopt that fails partway lists what it recorded in `details.adopted`. **Accept and adopt deliberately need only a read** (they change only MongoDB); `TestNewPolicyRouteCoverage` has an explicit exception for them. Accepting a missing object archives its record. Secret values are AES-256-GCM, bound to the object and data key, and never appear in drift. Namespace state comes from `NamespaceItem` (quota, and users or bindings by authorization mode) and is compared only on single reads, because the list reads swallow quota and RoleBinding errors. **Git sync was removed** in favour of this; leftover settings are ignored, and `gitops.enabled: true` (or `CAPP_GITOPS_ENABLED=true`) only logs a warning at startup and prints one in the chart's `NOTES.txt`. `k8s.LabelBackupToGit` survives only so that cleaning the leftover label is not drift.

