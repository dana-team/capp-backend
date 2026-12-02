# Backend image updater integration architecture

## Goal and scope

Enable authorized users to configure and observe the Phase 1 Capp image-tracking contract through the backend. Persist that desired configuration through MongoDB-backed desired state, CappRevision rollback, and migration.

This phase does not build images, resolve registry tags, provision credentials, or alter rollout behavior. Those remain respectively future ImageBuild work and Phase 1 operator responsibilities.

**References:** [delivery plan](../plan.md) — Phase 2, *Backend image updater integration*; [requirements](../requirements.md); [Phase 1 HLD](../phase-1/hld.md#architecture); [Phase 1 contract](../phase-1/lld.md#capp-image-update-contract); [desired state](../../../desired-state.md)

## Architecture

### Components

| Component | Responsibility | Boundary |
|-----------|----------------|----------|
| Capp API | Validates and maps static-image or tracked-image intent between API clients and the Capp custom resource. | Does not query a registry or create a deployment. |
| Container App Operator | Resolves tracking intent, updates the derived workload image, and reports resolution and rollout state. | Owns registry interaction and rollout reconciliation. |
| Desired-state tracker and MongoDB | Records successful Capp writes and reports drift on reads. | Stores desired spec, labels, and annotations; excludes status. |
| Lifecycle operations | Roll back a CappRevision or create the target resources for a migration. | Preserve desired tracking configuration and establish new target-cluster observation. |

### Main flow

1. A user creates or updates a Capp with either a static image or the Phase 1 image-tracking configuration.
2. The backend writes the validated Capp configuration to the user's authorized cluster.
3. The desired-state tracker records the written Capp in MongoDB. If that record cannot be written, the Capp change succeeds with a desired-state warning.
4. The operator resolves the tracked image and applies the selected digest through its existing workload and rollout reconciliation.
5. The backend returns configured tracking intent, registry-resolution status, rollout status, and—when enabled—desired-state drift.

## Key decisions

### Keep registry resolution in the operator

The backend persists the tracking policy, while the operator selects tags and resolves digests. This preserves the Phase 1 control boundary and lets every cluster reconcile its own registry access and rollout.

**Tradeoff:** A write confirms the desired policy, not a resolved or deployable image. Clients use observed operator status to determine the outcome.

### Make tracking configuration part of desired state

The entire Capp spec is the desired-state unit, so tracking configuration is backed up in MongoDB without a separate image-tracking store. CappRevision rollback restores a prior spec; migration records the created target Capp as its new desired state. Neither operation transfers `status.imageUpdate`, because it is target-cluster observation.

**Tradeoff:** Ordinary writes remain available during a MongoDB outage but are not backed up until the resulting drift is resolved.

## Failure and security boundaries

The backend rejects an invalid image-source mode before writing the Capp. It never returns or logs Secret content. Registry, trust, credential, tag-selection, and manifest-resolution failures are reported by the operator and retain the previous derived image. Migration preserves the Secret reference and copies it only if backend-managed; otherwise the target operator reports a credential failure.

## Rollout stages

1. **Expose the tracked-image contract** — Carry Phase 1 configuration and status through the Capp API.
2. **Preserve tracked-image intent through lifecycle operations** — Include it in MongoDB desired state, CappRevision rollback, and migration.

