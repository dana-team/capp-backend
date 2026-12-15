# Backend ImageBuild integration tasks

**Goal:** Let authorized users manage namespaced ImageBuild blueprints, accept direct Git webhook requests for a named ImageBuild, and preserve durable intent without copying operator trigger state or Secret data.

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
- Request conversion validates supported mode combinations, untagged writable output repositories, required Secret names, and the one-active-builder-per-configured-output-repository boundary; PUT clears omitted optional intent according to existing full-replacement JSON semantics.
- Responses expose only non-sensitive desired configuration and the specified operator observations, including conditions, build references, counter, latest image, and `onPush` state; Secret data and unrelated errors are not returned.
- The REST/OpenAPI contract and focused handler/conversion/policy tests cover accepted create, invalid input, observation mapping, duplicate configured-output rejection, explicit delete, Capp independence, and denied operations without leaking configuration or Secret values.

### T02 — Support explicit on-demand rebuild requests

**Problem:** ImageBuild configuration changes no longer trigger builds, so users need an authorized request path for explicit builds.

**Outcome:** Expose an authorized on-demand rebuild request while leaving execution and operator-owned trigger processing with the Image Builder Operator.

**Done when:**

- The backend maps source, supported build modes, repository-only output, credential references, and supported webhook configuration without provisioning or expanding platform infrastructure. ImageBuild configuration changes alone do not trigger a build.
- An authorized rebuild request requires a valid output tag and writes that tag to the single Phase 5 rebuild-request annotation. It does not send a JSON request object; request annotations are removed only by operator lifecycle and are not persisted as durable backend intent.
- Capps consume published output through existing static-image or registry-tracking configuration, including from another supported cluster; Capp lifecycle does not create, move, publish, or delete an ImageBuild, and registry and rollout observations remain Capp-owned. Within one ImageBuild, same-tag triggers follow Phase 5 registry replacement behavior.
- Updating ImageBuild intent preserves one active builder per configured output repository and leaves unrelated ImageBuild ownership unchanged.
- Focused integration tests cover request validation, Capp independence, duplicate configured-output handling, and operator observation/error mapping.

### T03 — Accept direct Git webhook requests

**Problem:** Git providers need a Capp-owned endpoint that addresses one ImageBuild directly without changing the Image Builder Operator webhook implementation or discovering matching resources.

**Outcome:** Add an authenticated endpoint for GitLab standard push events and route each accepted event to the ImageBuild named in the URL.

**Done when:**

- The endpoint identifies the cluster, namespace, and ImageBuild in its path and accepts GitLab's standard push-event payload without requiring a Capp-specific schema or body transformation.
- Authenticate using a Capp-backend webhook token stored in Capp-backend's own secret configuration, separate from `ImageBuild.spec.onPush.webhookSecretRef`. GitLab is the initial provider and sends the token in `X-Gitlab-Token`.
- Accept branch pushes (`refs/heads/...`) and Git tag pushes (`refs/tags/...`). Derive the output tag from the ref name after the prefix and reject names that are invalid container image tags; do not derive the tag from a commit SHA.
- Write only the derived tag to the named ImageBuild's single rebuild-request annotation using a resource-version-aware update. Never overwrite a different pending tag; return a retryable response if the annotation slot or operator queue is full.
- The operator accepts the tag and builds its configured Git revision and captured inputs. The event ref selects the output tag, not the source revision; repeated pushes to the same ref reuse the same output tag.
- Acknowledge only after the annotation update is durable. A repeat delivery with the same tag while it remains pending is already accepted; after consumption, a repeated delivery may request another build.
- Use Capp-backend's configured secret source for webhook authentication and its cluster client only to update the named ImageBuild's rebuild-request annotation; do not discover other resources or modify the existing operator provider webhook.
- Focused endpoint coverage includes branch and tag push mapping, malformed/unsupported refs, invalid derived tags, unauthorized requests, named-resource-not-found, same-tag-pending, different-tag-pending, and full-queue cases.

### T04 — Preserve intent through desired state, rollback, migration, and authorization

**Problem:** ImageBuild configuration would be lost or made unsafe across backup, rollback, migration, and authorization paths unless it uses the existing desired-state boundaries and sensitive-data rules.

**Outcome:** Recover build intent and safe Secret references, re-establish fresh operator observation after restore, enforce route-selected namespace authorization across ImageBuild operations, and report desired-state warnings without undoing successful cluster writes.

**Done when:**

- Desired-state records and rollback retain ImageBuild intent, selected cluster/namespace identity, configured output publication intent, and names-only Secret references while excluding conditions, build references, counters, latest-image observations, webhook queues/deduplication history, rebuild-request annotations, and other operator status/transient trigger state.
- Capp migration does not move or create an ImageBuild. Explicit ImageBuild migration follows its own cluster constraints, does not silently fail over, does not copy/replay pending triggers, and follows existing ownership rules for user-managed and backend-managed credentials.
- A desired-state recording failure leaves a successful ImageBuild/Capp write intact and returns the established warning; restoration permits fresh operator observation rather than presenting stale status as current.
- Create, get, update, list, delete, rebuild, and webhook actions enforce their documented authorization boundary against the route-selected namespace and use the configured cluster client; denied requests and operator failures expose no Secret values or sensitive diagnostics.
- Focused desired-state, rollback, migration, policy, and sensitive-data tests cover backup/restore, original-cluster constraints, managed-credential ownership, warning behavior, and denied access.

