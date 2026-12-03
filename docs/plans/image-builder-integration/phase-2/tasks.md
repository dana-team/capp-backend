# Backend image updater integration tasks

**Goal:** Expose Phase 1 Capp image-tracking intent and observation through the backend, then preserve that intent through desired-state recovery and migration without copying operator observation or user-managed credentials.

**Delivery phase:** [Image builder integration delivery plan](../plan.md) — 2: Backend image updater integration

## Tasks

### T01 — Expose tracked-image Capps through the backend API

**Problem:** The backend's Capp request and response models only support a static container image, so API clients cannot configure Phase 1 image tracking or inspect its safe operator observation.

**Outcome:** Create, full-replacement update, read, and revision responses carry the documented `imageUpdate` intent and read-only observation; registry resolution and deployment remain the operator's responsibility.

**Implementation:**

- Update the operator dependency to its released Phase 1 API, then add request and response DTOs for tracking intent and non-sensitive observation.
- Use the latest released `container-app-operator` version that includes `imageUpdate`, rather than a branch or pseudo-version, so the backend remains reproducible and independently buildable.
- Map the API's single `containerName` into the CRD's tracking target; validate static/tracked mode and selector combinations before create or full-replacement update writes.
- Convert status without exposing Secret data, keep static Capps compatible, and document the public REST shape in the embedded OpenAPI specification.

**Done when:**

- The backend consumes the released Phase 1 operator API types and maps the one-container API's `containerName` into `spec.imageUpdate.containerName` without exposing a second container-name field.
- Create and PUT reject invalid static/tracked mode and selector combinations before a Kubernetes write; PUT remains a full replacement.
- Read and revision responses round-trip tracking intent and expose only the specified non-sensitive `status.imageUpdate` fields and condition shape.
- Static Capps remain readable and updatable, and focused conversion and handler coverage proves both image modes, validation-before-write, and observation mapping.
- The embedded OpenAPI contract describes the request, response, and read-only status fields consistently with the API.

### T02 — Preserve tracking intent in desired state and rollback

**Problem:** Image-tracking intent must survive backup and revision restore, while target-cluster observation must not become desired state or historical API data.

**Outcome:** Desired-state writes and CappRevision rollback retain `spec.imageUpdate` through the existing whole-spec paths and omit `status.imageUpdate`; migration remains a separate concern in [T03](#t03-migrate-tracked-capps-and-managed-credentials).

**Implementation:**

- Exercise the existing whole-spec desired-state and revision paths with a tracked Capp to prove intent is retained without recording status.
- Cover rollback and desired-state write warnings so the established successful-write behavior remains explicit for tracked Capps.
- Keep `DESIRED_STATE_FAILED` generic when recording fails, rather than identifying image tracking, to preserve the existing API contract and avoid credential-related context in warnings.

**Done when:**

- Desired-state records created after create, update, and rollback retain image-tracking intent but exclude the operator's image-update observation.
- CappRevision read responses expose the recorded intent, and rollback restores it to the live Capp without restoring status.
- A desired-state recording failure leaves the successful write intact and returns the established warning for the affected write path.
- Focused desired-state and revision tests prove the applicable persistence, restore, and warning behavior.

### T03 — Migrate tracked Capps and managed credentials

**Problem:** Migration currently discovers dependencies from pod and log-shipping references, so it would omit an image-tracking credential even when the backend owns that Secret.

**Outcome:** Migration preserves `spec.imageUpdate`, clears target observation, and includes its credential Secret only when it is backend-managed; user-managed credentials remain untouched for the target operator to observe.

**Implementation:**

- Treat the tracking credential as a bound Secret for lifecycle and migration discovery without making it a workload dependency.
- Reuse the existing managed-dependency copy, cleanup, and desired-state recording flow; only backend-managed Secrets are eligible for copying.
- Fail when a same-named managed target Secret has different content, rather than overwriting it, so migration cannot implicitly replace target credentials.

**Done when:**

- Target Capp creation retains image-tracking intent and clears all source-cluster observation.
- A referenced backend-managed credential Secret is planned, copied, recorded, and reported with other created dependencies; a user-managed or unavailable credential is neither copied nor disclosed.
- Target creation failure cleans up only dependencies newly created by that request, and desired-state recording failure remains a warning after successful target creation.
- Focused binding and migration tests cover managed, user-managed, missing, and target-write-failure credential cases.
