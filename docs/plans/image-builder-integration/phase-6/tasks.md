# Backend ImageBuild integration tasks

**Goal:** Let authorized users configure and observe one ImageBuild for a source Capp, deploy its successful output through existing Capp image behavior, and recover the intent safely without copying status or Secret data.

**Delivery phase:** [Image builder integration delivery plan](../plan.md) — 6: Backend ImageBuild integration

## Tasks

### T01 — Expose the namespaced ImageBuild resource

#### Decisions

- **D04 — ImageBuild naming:** Require the client to provide the ImageBuild resource name on create. **Why:** This follows Kubernetes resource conventions, makes get/update/delete URLs predictable, and gives the resource a stable identity independent of the source Capp association.

**Problem:** The backend has no API resource for source-build intent or ImageBuild operator observations, so users cannot configure a build beside a Capp or inspect its result through the existing authorized cluster boundary.

**Outcome:** Add full-replacement create, get, list, update, and delete support for a namespaced ImageBuild linked to exactly one same-cluster source Capp, including validation-before-write, explicit deletion, and safe observation mapping.

**Done when:**

- Authorized CRUD and list routes use the caller’s existing namespaced cluster client and authorization boundary, derive the build cluster from the source Capp, and reject a missing or cross-cluster source before a Kubernetes write.
- An authorized delete removes the selected ImageBuild through its own API operation; removing or replacing a Capp association does not delete the ImageBuild.
- Request conversion validates supported mode combinations, output references, required Secret names, and the one-active-builder publication boundary; PUT clears omitted optional intent according to existing full-replacement JSON semantics.
- Responses expose only non-sensitive desired configuration and the specified operator observations, including conditions, build references, counter, latest image, and on-commit state; Secret data and unrelated errors are not returned.
- The REST/OpenAPI contract and focused handler/conversion/policy tests cover accepted create, invalid input, observation mapping, duplicate-output rejection, explicit delete, association removal without deletion, and denied operations without leaking configuration or Secret values.

### T02 — Configure automatic rebuild and source association

**Problem:** A valid ImageBuild resource alone does not establish the source Capp association or preserve the operator configuration that triggers rebuilds from source changes.

**Outcome:** Wire build intent, source association, output publication intent, and automatic-rebuild settings into the ImageBuild custom resource and Capp-facing association while keeping build execution and status ownership with the operator.

**Done when:**

- The backend maps the pinned operator schema for source, supported build modes, output, credential references, and on-commit configuration without provisioning, expanding, or validating platform build infrastructure.
- The source Capp records only the association and deployment-facing output configuration needed by existing image behavior; it does not copy ImageBuild status into Capp rollout status.
- Updating or replacing intent updates the association and ImageBuild atomically from the API’s perspective, preserves one active builder per output publication boundary, and leaves unrelated ImageBuild ownership unchanged.
- Focused integration tests prove automatic-rebuild configuration, source association, replacement behavior, same-output conflict handling, and independent operator observation/error mapping.

### T03 — Publish successful output through existing Capp image deployment

**Problem:** A successful ImageBuild output is not yet connected to the existing static-image or registry-tracking deployment path, preventing the source Capp and Capps in other clusters from consuming the published image without duplicate builders.

**Outcome:** Expose the successful output relationship to Capp deployment while preserving local image resolution, credentials, rollout ownership, and independent registry/deployment observations.

**Done when:**

- A successful output reference can flow through the existing Capp static-image or registry-tracking path, including Capps in another supported cluster, without creating another ImageBuild resource.
- Registry reachability, credential, digest-resolution, and rollout results remain separate observations and cannot turn an ImageBuild failure or success into an unrelated Capp rollout state.
- Replacing or removing an association cannot publish or delete an unrelated ImageBuild, and the existing image deployment behavior remains compatible when no association is supplied.
- Focused tests cover successful output consumption, cross-cluster no-duplicate behavior, independent registry/rollout failure, and association removal/replacement ownership.

### T04 — Preserve intent through desired state, rollback, migration, and authorization

**Problem:** ImageBuild configuration and its Capp association would be lost or made unsafe across backup, rollback, migration, and authorization paths unless they use the existing desired-state boundaries and sensitive-data rules.

**Outcome:** Recover build intent and safe Secret references, re-establish fresh operator observation after restore, enforce source-namespace authorization across ImageBuild operations, and report desired-state warnings without undoing successful cluster writes.

**Done when:**

- Desired-state records and rollback retain ImageBuild intent, source association, output publication intent, and names-only Secret references while excluding conditions, build references, counters, latest-image observations, and other status/history.
- Migration preserves the association only on the original build cluster, does not create a second builder or silently fail over, and follows existing ownership rules for user-managed and backend-managed credentials.
- A desired-state recording failure leaves a successful ImageBuild/Capp write intact and returns the established warning; restoration permits fresh operator observation rather than presenting stale status as current.
- Create, get, update, list, and associated Capp operations enforce authorization against the source namespace and use the caller’s cluster credentials; denied requests and operator failures expose no Secret values or sensitive diagnostics.
- Focused desired-state, rollback, migration, policy, and sensitive-data tests cover backup/restore, original-cluster constraints, managed-credential ownership, warning behavior, and denied access.

