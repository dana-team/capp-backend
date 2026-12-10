# Backend ImageBuild integration tasks

**Goal:** Let authorized users configure, observe, and request rebuilds from a namespaced ImageBuild independently of Capps, publish output for Capps to consume through existing image behavior, and recover durable intent safely without copying operator trigger state or Secret data.

**Delivery phase:** [Image builder integration delivery plan](../plan.md) — 6: Backend ImageBuild integration

## Tasks

### T01 — Expose the namespaced ImageBuild resource

#### Decisions

- **D04 — ImageBuild naming:** Require the client to provide the ImageBuild resource name on create. **Why:** This follows Kubernetes resource conventions and makes get/update/delete URLs predictable.

**Problem:** The backend has no API resource for source-build intent or ImageBuild operator observations, so users cannot configure a build in a selected cluster/namespace or inspect its result through the existing authorized resource boundary.

**Outcome:** Add full-replacement create, get, list, update, and delete support for an independent namespaced ImageBuild, with cluster and namespace selected by the API route, including validation-before-write, explicit deletion, and safe observation mapping.

**Done when:**

- Authorized CRUD and list routes use the route-selected cluster, namespace authorization, and existing cluster client; the payload contains no Capp reference and placement is not derived from a Capp.
- An authorized delete removes the selected ImageBuild through its own API operation; Capp creation, replacement, or deletion does not affect the ImageBuild.
- Request conversion validates supported mode combinations, writable output references with valid default tags, required Secret names, and the one-active-builder-per-configured-output-repository boundary; PUT clears omitted optional intent according to existing full-replacement JSON semantics.
- Responses expose only non-sensitive desired configuration and the specified operator observations, including conditions, build references, counter, latest image, and `onPush` state; Secret data and unrelated errors are not returned.
- The REST/OpenAPI contract and focused handler/conversion/policy tests cover accepted create, invalid input, observation mapping, duplicate configured-output rejection, explicit delete, Capp independence, and denied operations without leaking configuration or Secret values.

### T02 — Configure automatic and on-demand rebuild

**Problem:** A valid ImageBuild resource must preserve the operator configuration that triggers rebuilds from source changes and expose an authorized request path for on-demand builds.

**Outcome:** Wire build intent, output publication intent, `OnPush` settings, and an authorized on-demand rebuild request into the ImageBuild custom resource while keeping build execution, trigger selection, queues, and status ownership with the operator.

**Done when:**

- The backend maps the pinned operator schema for source, supported build modes, output, credential references, and `OnPush` configuration without provisioning, expanding, or validating platform build infrastructure. Phase 5 trigger rules determine source revision and effective output tag; trigger tags do not mutate the configured default.
- An authorized rebuild request writes the supported rebuild-request annotation, with an optional validated image tag; empty/omitted uses the configured default. Request annotations are removed only by operator lifecycle and are not persisted as durable backend intent.
- Capp resources have no ImageBuild association; they independently configure the published registry image through existing image behavior. Within one ImageBuild, same-tag triggers follow Phase 5 registry replacement behavior.
- Updating ImageBuild intent preserves one active builder per configured output repository and leaves unrelated ImageBuild ownership unchanged.
- Focused integration tests prove automatic-rebuild configuration, on-demand request validation, Capp independence, duplicate configured-output handling, and independent operator observation/error mapping.

### T03 — Publish successful output through existing Capp image deployment

**Problem:** Users need to consume a successful ImageBuild output through existing static-image or registry-tracking deployment paths without coupling Capp lifecycle to ImageBuild lifecycle.

**Outcome:** Expose the successful output relationship to Capp deployment while preserving local image resolution, credentials, rollout ownership, and independent registry/deployment observations.

**Done when:**

- A successful output reference can be configured independently on Capps in any supported cluster through the existing static-image or registry-tracking path; deployment does not create another ImageBuild resource.
- Registry reachability, credential, digest-resolution, and rollout results remain separate observations and cannot turn an ImageBuild failure or success into an unrelated Capp rollout state.
- Capp create, update, migration, or deletion cannot publish, move, or delete an ImageBuild.
- Focused tests cover independent successful output consumption, cross-cluster use, registry/rollout failure separation, and Capp/ImageBuild lifecycle independence.

### T04 — Preserve intent through desired state, rollback, migration, and authorization

**Problem:** ImageBuild configuration would be lost or made unsafe across backup, rollback, migration, and authorization paths unless it uses the existing desired-state boundaries and sensitive-data rules.

**Outcome:** Recover build intent and safe Secret references, re-establish fresh operator observation after restore, enforce route-selected namespace authorization across ImageBuild operations, and report desired-state warnings without undoing successful cluster writes.

**Done when:**

- Desired-state records and rollback retain ImageBuild intent, selected cluster/namespace identity, configured output publication intent, and names-only Secret references while excluding conditions, build references, counters, latest-image observations, webhook queues/deduplication history, rebuild-request annotations, and other operator status/transient trigger state.
- Capp migration does not move or create an ImageBuild. Explicit ImageBuild migration follows its own cluster constraints, does not silently fail over, does not copy/replay pending triggers, and follows existing ownership rules for user-managed and backend-managed credentials.
- A desired-state recording failure leaves a successful ImageBuild/Capp write intact and returns the established warning; restoration permits fresh operator observation rather than presenting stale status as current.
- Create, get, update, list, delete, and rebuild actions enforce authorization against the route-selected namespace and use the configured cluster client; denied requests and operator failures expose no Secret values or sensitive diagnostics.
- Focused desired-state, rollback, migration, policy, and sensitive-data tests cover backup/restore, original-cluster constraints, managed-credential ownership, warning behavior, and denied access.

