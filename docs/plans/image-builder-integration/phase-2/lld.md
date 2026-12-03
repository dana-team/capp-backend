# Backend image updater integration contracts

## Goal and scope

Define the Phase 2 backend API, persistence, rollback, and migration contracts that expose the Phase 1 Capp image-tracking configuration and observation. This phase neither resolves registry images nor creates credentials; those remain operator and user responsibilities.

**Delivery phase:** [Image builder integration delivery plan](../plan.md) — 2: Backend image updater integration

**Architecture:** [Phase 2 HLD](hld.md#architecture); [Phase 1 image-update contract](../phase-1/lld.md#capp-image-update-contract)

## Deliverables

### Capp API image-tracking representation

Expose Phase 1 tracking intent and observation through the Capp API.

#### Capp API image-tracking representation contract

| API field | Contract |
|---|---|
| `imageUpdate` | Optional object on create, full-replacement update, and read/revision responses. Absent means static-image mode. |
| tracked container | Derived from the top-level `containerName`; `imageUpdate` does not expose a duplicate `containerName` field. |
| `imageUpdate.repository` | Required registry repository without tag or digest. |
| `imageUpdate.credentialsSecretRef` | Required same-namespace Secret name; returned unchanged and never expanded with Secret data. |
| `imageUpdate.tag` or `imageUpdate.semver` | Exactly one selector: an exact tag or a SemVer range with an optional `prefix`. |
| `status.imageUpdate` | Read-only operator observation containing `selectedTag`, `resolvedDigest`, `lastObservedTime`, `observedSecretResourceVersion`, and `conditions`. Condition entries use the existing `ConditionResponse` shape. |

Static mode requires `image` and no `imageUpdate`. Tracked mode requires `containerName` and `imageUpdate`, and no `image`. The backend derives `CappSpec.ImageUpdate.ContainerName` from `containerName`; the operator owns selection, resolution, polling, and rollout.

Invalid modes fail before a Kubernetes write. PUT remains a full replacement. Responses and logs must not disclose Secret data.

#### Capp API image-tracking representation acceptance cases

- An exact tag or SemVer configuration round-trips without a backend registry call; tracked mode derives its CRD target from `containerName`.
- Invalid selector or image-mode combinations fail before writing a Capp.
- Reads return non-sensitive `ImageUpdateResolved` observation independently of rollout status.
- Static Capps remain readable and updatable.

### Desired-state persistence and revision restore

Preserve tracking intent through desired state and revision rollback; do not persist observation.

#### Desired-state persistence and revision restore contract

The MongoDB tracker records the post-write Capp spec, including `spec.imageUpdate`, after create, update, and rollback. A CappRevision exposes and restores that intent. Neither flow copies `status.imageUpdate`. Recording failure leaves the Kubernetes write intact and is returned in `warnings`.

#### Desired-state persistence and revision restore acceptance cases

- Desired state and a restored revision retain tracking configuration, but not observation.
- A recording failure leaves the successful Capp write intact and returns a warning.

### Migration of tracked Capps

Migrate tracking configuration without carrying target-cluster observation.

#### Migration of tracked Capps contract

`prepareCapp` retains `spec.imageUpdate` and clears `status`. A referenced credential Secret is copied only when it is bound and backend-managed; a user-managed Secret is not copied. `recordMigrated` records the target Capp and newly copied dependencies in MongoDB; deleting the source forgets its desired state. Recording failures are warnings and do not undo a successful target creation.

#### Migration of tracked Capps acceptance cases

- Migration retains `imageUpdate`, clears observation, and reports only copied managed dependencies.
- An unavailable user-managed credential is not disclosed or copied; target observation reports its failure.
- A target write cleans up newly copied dependencies on failure; a desired-state recording failure returns a warning.

## Assumptions

- Phase 2 continues to expose the backend's one-container Capp API; supporting Phase 1's multi-container capability requires a separate backend API expansion.