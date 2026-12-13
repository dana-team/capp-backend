# Backend ImageBuild integration architecture

## Goal and scope

Enable authorized users to configure and observe a namespaced ImageBuild through a dedicated backend resource. The backend configures the ImageBuild custom resource in the cluster and namespace addressed by the API, preserves build intent, and exposes published output for independent Capp deployment and registry tracking. Build execution remains the responsibility of the ImageBuild Operator.

**References:** [delivery plan](../plan.md) — Phase 6, *Backend ImageBuild integration*; [requirements](../requirements.md); [research](../research.md); [Phase 2 HLD](../phase-2/hld.md#architecture); [ImageBuild API](https://github.com/dana-team/image-builder-operator/blob/d3c8789effe06e488f3519c44d4a674bc6e51e19/api/v1alpha1/imagebuild_types.go#L56)

The backend contract includes ImageBuild configuration, status, automatic rebuild on source changes, and an authorized way to submit an on-demand rebuild request. Logs, cancellation, and build-history reconstruction are out of scope for the initial contract. The backend configures the ImageBuild custom resource and observes the status fields provided by the ImageBuild Operator; it does not execute, queue, or deduplicate triggers itself.

## Architecture

### Components

| Component | Responsibility | Boundary |
|-----------|----------------|----------|
| ImageBuild API and backend service | Provides the dedicated ImageBuild resource contract, authorizes configuration and observation in the addressed cluster/namespace, and configures the ImageBuild resource. | Does not execute builds, resolve registry tags, provision credentials, or validate platform prerequisites. |
| ImageBuild resource | Represents the source, build strategy, output image, credentials, and lifecycle observation in its addressed namespace. | Owns build execution and reports build progress and successful-image status. |
| Capp API and desired-state tracker | Configures each Capp to consume a published image through the existing image deployment path. | Has no ImageBuild association or lifecycle ownership and does not mix build status into Capp rollout status. |
| MongoDB desired state | Persists ImageBuild intent needed to recover or inspect it. | Stores desired intent and safe references, not cluster-specific status as durable desired state. |
| Container App Operator | Consumes the successful output image through the configured static image or registry-tracking path and performs deployment rollout. | Owns image resolution, digest updates, and rollout behavior in each Capp cluster. |
| Platform build infrastructure | Supplies the OpenShift Builds Operator, Image Builder Operator, trust configuration, mirrors, strategies, and runtime dependencies. | Platform-managed prerequisite; the backend references it but does not provision or preflight it. |

### Main flow

1. An authorized user submits source-build intent to the ImageBuild API, including build mode, output image with its default tag, and credential references. The API path identifies the target cluster and namespace; the payload has no Capp reference.
2. The ImageBuild API validates the request, checks authorization in the addressed namespace, and persists ImageBuild intent.
3. The backend configures the ImageBuild custom resource in the addressed namespace without copying secret contents.
4. The ImageBuild Operator selects the output tag by trigger: ordinary/spec-change and branch-push builds use the configured default, Git tag pushes use the Git tag, and on-demand requests use their requested tag or the default. Trigger tags do not change the configured output image; the operator validates effective tags and publishes one tag per build.
5. The ImageBuild API observes ImageBuild status and exposes conditions, build references, the latest successful output-image reference/digest, and `onPush` state when provided. It does not persist status, pending webhook events, completed-event deduplication keys, counters, or request annotations as desired state.
6. A Capp independently configured with the published registry reference consumes that image through its existing static-image or registry-tracking path; a tracked Capp resolves the registry tag locally and applies its configured rollout behavior.
7. If a build fails, the backend exposes the failure while the operator retains the last successful image observation; a later spec change, configured `OnPush` event, or authorized on-demand request may cause a new operator-managed build. Same-tag publication may replace the image when registry policy permits; deployments requiring a fixed artifact use the observed digest. Failover to another cluster is not part of this phase.
8. An authorized delete explicitly removes an ImageBuild; Capp configuration and published artifacts remain independent and follow their existing lifecycle and retention policies.

## Key decisions

### Use the registry as the cross-cluster handoff

The ImageBuild runs in the cluster addressed by the ImageBuild API and publishes its successful image to the configured registry. Capps in any supported cluster consume that image through their existing static-image or registry-tracking behavior; they do not create duplicate ImageBuild resources or refer to the ImageBuild object. Build placement is independent of Capp placement.

**Tradeoff:** Cross-cluster deployment depends on registry reachability, credentials, and trust configuration in each deployment cluster.

### Keep ImageBuild as a separate backend resource

ImageBuild has an independent lifecycle and status model, so create, status, source-change rebuild configuration, and explicit deletion belong to a dedicated ImageBuild API. There is no Capp association: Capp image configuration independently identifies the published output. Explicit retry and cancel actions are not exposed because the pinned operator API does not define them.

**Tradeoff:** The backend cannot provide immediate retry or cancellation controls without a future ImageBuild Operator API extension.

### Keep one active builder per configured output repository

The backend prevents multiple active ImageBuild resources in the same cluster from owning the same configured output repository/publication boundary. This initial ownership check is cluster-scoped; separate clusters are not coordinated, so operators must avoid configuring the same repository in multiple clusters when exclusive ownership is required. Within one ImageBuild, Phase 5 permits multiple triggers to target the same tag; the last successful publish determines the registry pointer when registry policy permits replacement. The backend does not infer release immutability from tag names. Failover is excluded because selecting or coordinating another builder adds placement, duplicate-publication, credential, and cleanup complexity without being required for the initial feature.

**Tradeoff:** A prolonged outage of the selected build cluster blocks rebuilding until that cluster recovers or a separate migration/placement capability is introduced.

### Store build intent as recoverable desired state

ImageBuild configuration is recoverable desired state. Backup and rollback preserve configuration and safe credential references, but omit operator-owned pending/completed webhook event state and on-demand request annotations. Restores establish fresh operator observation; they do not replay or claim completion of old triggers. ImageBuild migration is independent of Capp migration and preserves the selected-cluster boundary; trigger queues are not copied between clusters.

**Tradeoff:** Restoring or migrating a build may require a new ImageBuild execution when the original build cluster or resource is unavailable.

## Failure and security boundaries

Invalid source/build-mode combinations, unauthorized operations, missing required references, and backend or cluster write failures are returned as backend operation failures. Build failures, unavailable dependencies, trust errors, and credential errors remain ImageBuild observations and do not expose secret content. The backend uses user-supplied credential references and does not provision credentials or platform infrastructure.

## Rollout stages

1. **Expose the dedicated ImageBuild resource** — Add the backend contract for configuring and observing an ImageBuild in a route-selected cluster and namespace.
2. **Configure automatic and on-demand rebuild** — Persist the `OnPush` configuration and expose an authorized on-demand rebuild request while preserving operator ownership of trigger queues and the one-active-builder-per-repository boundary.
3. **Expose successful builds to Capp deployment** — Persist the output-image relationship and integrate it with static-image or registry-tracking deployment behavior.
4. **Preserve and recover build intent** — Carry ImageBuild configuration through desired-state recovery, rollback, and ImageBuild migration without introducing automatic cross-cluster failover.

## Follow-up

Support migration of `OnPush` ImageBuilds only after the ImageBuild Operator provides a pause or disable operation. Until then, migration is limited to non-`OnPush` ImageBuilds with a terminal source build; migration creates a new destination build and does not allow concurrent builders for the same configured output repository. Pending webhook events and on-demand requests are operator-local trigger state and are not transferred or replayed by migration. Capp resources migrate independently and continue consuming their configured registry reference.

## Assumptions

- Required disconnected platform prerequisites and runtime dependencies are installed and maintained outside this phase.
- The ImageBuild API route identifies a target cluster and namespace; authorization is checked for that scope. Existing Capp desired-state, rollback, migration, authorization, and image-tracking boundaries remain independent.

