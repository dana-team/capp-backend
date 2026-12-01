# Capp Migration Guide

Migrate a Capp and the Secrets and ConfigMaps it is bound to from one
cluster or namespace to another.

---

## Endpoint

```
POST /api/v1/clusters/:cluster/namespaces/:namespace/capps/:name/migrate
```

The `:cluster` and `:namespace` path parameters identify the **source** Capp.
The target is specified in the request body.

---

## Authorization

In backend-policy mode, migration requires an eligible **editor** assignment at both source and destination, including copy-only (`deleteSource=false`) and same-cluster requests. Each endpoint must pass its own cluster's `allowedNamespaces` boundary. Operator status alone grants no migration authority. The backend checks both endpoints before dependent resource reads or writes and uses each target's configured backend credential without impersonation or credential fallback.

LDAP and OpenShift reuse their verified identity; OpenShift verifies only at home. Passthrough verifies the same bearer token at both targets and checks the identity returned by each; source identity or operator membership cannot substitute for the destination's. Same-target requests reuse authentication but check both namespaces independently. There are no additional token or identity fields in the request.

Destination authorization failures return the same 403 (`error.details.reason: POLICY_DENIED`) status and body for unknown clusters, rejected destination tokens, unavailable destination reviewers, insufficient roles, excluded namespaces, missing or unsynchronized policy observations, and pending UID association. This conceals destination existence and readiness until access is established; legitimate callers must retry after policy readiness recovers. Destination health is checked only after policy authorization and the namespace boundary pass, so an authorized unhealthy destination still returns 503 (`CLUSTER_UNHEALTHY`). Source identity rejection returns 401 `UNAUTHORIZED`; a source reviewer outage returns 503 `INTERNAL_ERROR` with `identity verification is unavailable`. Source policy unavailability retains 503 (`POLICY_UNAVAILABLE`). Backend authorization does not guarantee Kubernetes infrastructure permissions or transactional migration. Existing cleanup and partial-failure behavior below still applies. Kubernetes authorization mode retains its caller credential/RBAC checks. See [backend-policy adoption](backend-policy.md) before switching modes.

---

## Request

```json
{
  "targetCluster": "production-west",
  "targetNamespace": "team-beta",
  "deleteSource": false,
  "targetHostname": "new-app.example.com"
}
```

| Field | Type | Required | Description |
|---|---|---|---|
| `targetCluster` | string | yes | Name of the target cluster. |
| `targetNamespace` | string | yes | Namespace on the target cluster. |
| `deleteSource` | boolean | no | Delete the source Capp after successful creation on the target. Defaults to `false`. When the delete fails, the response is still `200` with `"sourceDeleted": false` — the Capp exists on both clusters and you can retry the delete separately. |
| `targetHostname` | string | conditional | Replacement hostname for the target Capp. Required on copy (`deleteSource=false`) when the source has a custom hostname; must differ from the source. Optional on move (`deleteSource=true`) to rename the hostname. Must not be set when the source has no hostname. |

---

## Response

```json
{
  "name": "my-app",
  "sourceCluster": "production-east",
  "sourceNamespace": "team-alpha",
  "targetCluster": "production-west",
  "targetNamespace": "team-beta",
  "sourceDeleted": false,
  "copiedSecrets": ["db-creds"],
  "copiedConfigMaps": ["app-config"],
  "reusedSecrets": ["registry-pull"]
}
```

`copiedSecrets` and `copiedConfigMaps` list the bound resources this request
created in the target namespace. `reusedSecrets` and `reusedConfigMaps` list
bound resources that were already there and were used as they are (see below).

---

## Secrets and ConfigMaps

A migration carries the Secrets and ConfigMaps the Capp is **bound to in any
way**: env `valueFrom` (`secretKeyRef`, `configMapKeyRef`), `envFrom`, volumes,
projected volumes, `imagePullSecrets`, and the log shipping password Secret
(`logSpec.passwordSecret`). Only objects labeled `dana.io/capp-managed=true` are
copied; a bound object without the label is left out, and so is every managed
object the Capp is not bound to.

For each bound object, the target namespace decides what happens:

| On the target | Result |
|---|---|
| Missing | Created; listed in `copiedSecrets` / `copiedConfigMaps` |
| Managed, same content | Reused without a write; listed in `reusedSecrets` / `reusedConfigMaps` |
| Not managed (no `dana.io/capp-managed=true`) | `409 Conflict` before any write |
| Managed, different content | `409 Conflict` before any write |

"Same content" means the Secret `type` and `data`, or the ConfigMap `data` and
`binaryData`. Labels, annotations and `immutable` are not compared. The 409
names the object (`Secret "db" already exists on the target with different
content`), never its values.

This is what lets Capps that share a Secret or ConfigMap be migrated to the
same target one after another (as the UI's "Migrate Selected" does): the first
migration creates the object, the next ones reuse it. If the shared object was
changed on either side in between, the next migration answers 409 instead of
running the Capp on a copy it was not written for; align the two by hand and
retry.

When a migration fails after creating objects, it deletes only the objects it
created. A reused object is never deleted, because another Capp on the target
may run on it.

---

## DNS and hostname migration

When a Capp has a `routeSpec.hostname`, copying it without a different
`targetHostname` is rejected to prevent duplicate DNS CNAME records across
clusters.

**Copy (`deleteSource=false`):** `targetHostname` is required and must differ
from the source hostname. The target Capp is created with the new hostname and
no bypass annotation — the operator webhook validates global uniqueness.

**Move (`deleteSource=true`):** `targetHostname` is optional. If omitted, the
existing hostname is preserved via a bypass annotation that is removed after
the source is deleted. If `targetHostname` is provided and differs from the
source, the bypass annotation is skipped and the webhook validates the new
hostname.

`targetHostname` must not be set when the source has no hostname.

> **Prerequisite:** The `container-app-operator` must include bypass annotation
> support. See
> [container-app-operator#730](https://github.com/dana-team/container-app-operator/pull/730).

---

## Error responses

| Status | Condition |
|---|---|
| 400 | Invalid request body, same cluster and namespace as source, or invalid `targetHostname` (missing on copy with hostname, same as source on copy, or set when source has no hostname) |
| 401 | Missing, invalid or rejected source identity. |
| 403 | Endpoint allowlist/policy denial, Kubernetes-mode RBAC denial, execution permission failure, or target webhook rejection. Backend-policy also returns `POLICY_DENIED` for unknown destinations, rejected destination tokens, unavailable destination reviewers, and missing, unsynchronized, or pending destination policy state. |
| 404 | Source Capp not found; Kubernetes-mode destination validation also returns this for an unknown target cluster or missing target namespace |
| 409 | The Capp already exists on the target, or a bound Secret or ConfigMap exists there without the `dana.io/capp-managed` label or with different content |
| 500 | Internal server error |
| 503 | Source identity verification is unavailable (`INTERNAL_ERROR`, `identity verification is unavailable`), source policy state is unavailable (`POLICY_UNAVAILABLE`), or a cluster is unhealthy (`CLUSTER_UNHEALTHY`). Backend-policy checks destination health only after destination authorization succeeds. |

**Webhook rejections (403):** The target cluster may reject the Capp due to
hostname pattern mismatch or scale limit violations.
The webhook error message is returned directly. Adjust the Capp spec or the
target cluster's `CappConfig` to resolve.

---

## Limitations

- Only the managed Secrets and ConfigMaps the Capp is bound to are copied. A
  Secret the application reads without a spec reference (for example through
  the Kubernetes API) is not carried along.
- Status and Knative revision history are not migrated — the target Capp
  starts fresh.
- Rollback after a failure is best effort: if deleting an object the request
  created also fails, it stays on the target. Repeating the same request reuses
  it, because its content matches the source.

---

## Examples

### Copy a Capp with a custom hostname

```bash
curl -X POST \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"targetCluster": "production-west", "targetNamespace": "team-beta", "targetHostname": "new-app.example.com"}' \
  https://capp.example.com/api/v1/clusters/production-east/namespaces/team-alpha/capps/my-app/migrate
```

### Copy without a custom hostname

```bash
curl -X POST \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"targetCluster": "production-west", "targetNamespace": "team-beta"}' \
  https://capp.example.com/api/v1/clusters/production-east/namespaces/team-alpha/capps/my-app/migrate
```

### Migrate and delete the source

```bash
curl -X POST \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"targetCluster": "production-west", "targetNamespace": "team-beta", "deleteSource": true}' \
  https://capp.example.com/api/v1/clusters/production-east/namespaces/team-alpha/capps/my-app/migrate
```
