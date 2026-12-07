# Backend ImageBuild integration architecture

## Goal and scope

Enable authorized users to configure and observe an ImageBuild through a dedicated backend resource. The backend configures the ImageBuild custom resource beside the source Capp, preserves build intent and the Capp-to-build association, and exposes automatically produced builds for deployment and registry tracking. Build execution remains the responsibility of the ImageBuild Operator.

**References:** [delivery plan](../plan.md) — Phase 6, *Backend ImageBuild integration*; [requirements](../requirements.md); [research](../research.md); [Phase 2 HLD](../phase-2/hld.md#architecture); [ImageBuild API](https://github.com/dana-team/image-builder-operator/blob/d3c8789effe06e488f3519c44d4a674bc6e51e19/api/v1alpha1/imagebuild_types.go#L56)

The backend contract includes ImageBuild configuration, status, and automatic rebuild on source changes. Logs, explicit retry actions, cancellation, and build-history reconstruction are out of scope for the initial contract. The backend configures the ImageBuild custom resource and observes the status fields provided by the ImageBuild Operator.

## Architecture

### Components

| Component | Responsibility | Boundary |
|-----------|----------------|----------|
| ImageBuild API and backend service | Provides the dedicated ImageBuild resource contract, authorizes configuration and observation, derives the build location from the source Capp placement, and configures the ImageBuild resource. | Does not execute builds, resolve registry tags, provision credentials, or validate platform prerequisites. |
| ImageBuild resource | Represents the source, build strategy, output image, credentials, and lifecycle observation beside the source Capp. | Owns build execution and reports build progress and successful-image status. |
| Capp API and desired-state tracker | Keeps the Capp-to-ImageBuild association and consumes the successful output through the existing image deployment path. | Does not own ImageBuild lifecycle actions or mix build status into Capp rollout status. |
| MongoDB desired state | Persists ImageBuild intent and the Capp association needed to recover or inspect it. | Stores desired intent and safe references, not cluster-specific status as durable desired state. |
| Container App Operator | Consumes the successful output image through the configured static image or registry-tracking path and performs deployment rollout. | Owns image resolution, digest updates, and rollout behavior in each Capp cluster. |
| Platform build infrastructure | Supplies the OpenShift Builds Operator, Image Builder Operator, trust configuration, mirrors, strategies, and runtime dependencies. | Platform-managed prerequisite; the backend references it but does not provision or preflight it. |

### Main flow

1. An authorized user submits source-build intent to the ImageBuild API, including the source Capp, build mode, output image, and credential references.
2. The ImageBuild API validates the request, checks authorization, derives the build cluster from the source Capp's placement, and persists the ImageBuild intent and Capp association.
3. The backend configures the ImageBuild custom resource beside the source Capp without copying secret contents.
4. The ImageBuild Operator automatically executes and, when configured, rebuilds from source changes using the platform-provided disconnected inputs.
5. The ImageBuild API observes ImageBuild status and exposes conditions, build references, the successful output-image reference, and on-commit state when provided.
6. The Capp API associates the successful output image with the source Capp deployment path; a tracked Capp resolves the registry tag locally and applies its configured rollout behavior.
7. If a build fails, the backend exposes the failure; a later spec change or configured on-commit event may cause a new operator-managed build. Failover to another cluster is not part of this phase.
8. An authorized delete explicitly removes an ImageBuild; removing or replacing its Capp association does not delete it, and retention-managed history or published artifacts remain governed by the retention policy.

## Key decisions

### Use the registry as the cross-cluster handoff

The ImageBuild runs in the source Capp's cluster and publishes its successful image to the configured registry. Capps in other supported clusters consume that image through their existing static-image or registry-tracking behavior and do not create duplicate ImageBuild resources. The source Capp's placement, rather than a user-selected or random cluster, determines where the build runs.

**Tradeoff:** Cross-cluster deployment depends on registry reachability, credentials, and trust configuration in each deployment cluster.

### Keep ImageBuild as a separate backend resource

ImageBuild has an independent lifecycle and status model, so create, status, source-change rebuild configuration, and explicit deletion belong to a dedicated ImageBuild API. Removing or replacing a Capp association does not delete the ImageBuild. Explicit retry and cancel actions are not exposed because the pinned operator API does not define them. Capp retains only the association and deployment-facing image configuration. This follows the separation between the backend Capp API and the Image Builder Operator API.

**Tradeoff:** The backend cannot provide immediate retry or cancellation controls without a future ImageBuild Operator API extension.

### Keep one active builder per output image

The backend treats the ImageBuild association and output image as a serialized publication boundary. It configures the ImageBuild resource so the ImageBuild Operator controls execution and automatic rebuilds on the source Capp's cluster. Failover is excluded because selecting or coordinating another builder adds placement, duplicate-publication, credential, and cleanup complexity without being required for the initial feature.

**Tradeoff:** A prolonged outage of the source Capp's cluster blocks rebuilding until that cluster recovers or a separate migration/placement capability is introduced.

### Store build intent and association as recoverable desired state

ImageBuild configuration and its association with the source Capp are recoverable desired state. Backup, rollback, and migration preserve the configuration and safe credential references; ImageBuild status is re-established by the target cluster rather than copied as if it were current observation.

**Tradeoff:** Restoring or migrating a build may require a new ImageBuild execution when the original build cluster or resource is unavailable.

## Failure and security boundaries

Invalid source/build-mode combinations, unauthorized operations, missing required references, and backend or cluster write failures are returned as backend operation failures. Build failures, unavailable dependencies, trust errors, and credential errors remain ImageBuild observations and do not expose secret content. The backend uses user-supplied credential references and does not provision credentials or platform infrastructure.

## Rollout stages

1. **Expose the dedicated ImageBuild resource** — Add the backend contract for configuring and observing an ImageBuild beside the source Capp.
2. **Configure automatic rebuild** — Persist the ImageBuild custom-resource configuration that causes the ImageBuild Operator to rebuild from source changes while preserving the one-active-builder publication boundary.
3. **Expose successful builds to Capp deployment** — Persist the output-image relationship and integrate it with static-image or registry-tracking deployment behavior.
4. **Preserve and recover build intent** — Carry ImageBuild configuration through desired-state recovery, rollback, and migration without introducing cross-cluster ImageBuild failover.

## Follow-up

Support migration of `OnCommit` ImageBuilds only after the ImageBuild Operator provides a pause or disable operation. Until then, migration is limited to non-`OnCommit` ImageBuilds with a terminal source build; migration creates a new destination build and does not allow concurrent builders for the shared output image.

## Assumptions

- Required disconnected platform prerequisites and runtime dependencies are installed and maintained outside this phase.
- The existing Capp desired-state, rollback, migration, authorization, and image-tracking boundaries remain the source of truth for those concerns.

