# Backend ImageBuild integration architecture

## Goal and scope

Enable authorized users to configure and observe a namespaced ImageBuild through a dedicated backend resource, and receive Git webhook requests addressed directly to that resource. ImageBuild is a blueprint: configuration changes do not start builds; explicit requests do. Build execution remains the responsibility of the Image Builder Operator.

**References:** [delivery plan](../plan.md) — Phase 6, *Backend ImageBuild integration*; [requirements](../requirements.md); [research](../research.md); [Phase 2 HLD](../phase-2/hld.md#architecture); [Phase 5 ImageBuild API and request contract](../phase-5/lld.md#imagebuild-api-contract)

The backend configures the ImageBuild custom resource, exposes operator status, accepts authorized on-demand requests, and provides Capp-owned Git webhook ingress. Logs, cancellation, and build-history reconstruction are out of scope. The backend does not execute builds or discover ImageBuild resources to match webhook events.

## Architecture

### Components

| Component | Responsibility | Boundary |
|-----------|----------------|----------|
| ImageBuild API and backend service | Manages the named ImageBuild and receives authenticated GitLab push-event webhooks routed to it directly. | Does not execute builds or discover resources to match webhook events. |
| ImageBuild resource and Operator | Store build intent, process explicit build requests, execute builds, and report observations. | Configuration changes alone do not trigger builds. |
| Capp API and desired-state tracker | Configures each Capp to consume a published image through the existing image deployment path. | Has no ImageBuild association or lifecycle ownership and does not mix build status into Capp rollout status. |
| MongoDB desired state | Persists ImageBuild intent needed to recover or inspect it. | Stores desired intent and safe references, not cluster-specific status as durable desired state. |
| Container App Operator | Consumes the successful output image through the configured static image or registry-tracking path and performs deployment rollout. | Owns image resolution, digest updates, and rollout behavior in each Capp cluster. |
| Platform build infrastructure | Supplies the OpenShift Builds Operator, Image Builder Operator, trust configuration, mirrors, strategies, and runtime dependencies. | Platform-managed prerequisite; the backend references it but does not provision it. |

### Main flow

1. An authorized user creates or updates a namespaced ImageBuild blueprint through the resource API. The route selects the cluster and namespace; the payload has no Capp reference. Configuration changes do not start builds.
2. The backend validates and persists the intent, then configures the ImageBuild without copying Secret contents.
3. GitLab sends an authenticated webhook to a Capp-backend URL that identifies the target ImageBuild, with a JSON body containing the required output `tag`. The backend validates the tag and writes it unchanged to the ImageBuild's single rebuild-request annotation. The operator uses the ImageBuild's configured source and build settings captured when it accepts the annotation; the webhook does not select the source revision. The existing Image Builder Operator provider webhook remains a separate, unchanged trigger path.
4. An authorized user may also submit an on-demand request. Either explicit request is processed by the Image Builder Operator, which builds and publishes the output.
5. The backend exposes operator conditions, build references, latest successful output, and trigger status without persisting operator-owned trigger state as desired state.
6. Capps independently consume the published registry reference through existing static-image or tracking behavior. Build failure preserves the last successful ImageBuild observation; tag replacement follows registry policy.
7. An authorized delete removes only the ImageBuild; Capp configuration and published artifacts remain independent.

## Key decisions

### Use the registry as the cross-cluster handoff

The ImageBuild runs in the cluster addressed by the ImageBuild API and publishes its successful image to the configured registry. Capps in any supported cluster consume that image through their existing static-image or registry-tracking behavior; they do not create duplicate ImageBuild resources or refer to the ImageBuild object. Build placement is independent of Capp placement.

**Tradeoff:** Cross-cluster deployment depends on registry reachability, credentials, and trust configuration in each deployment cluster.

### Keep ImageBuild as a separate backend resource

ImageBuild has an independent lifecycle and status model, so configuration, status, explicit build requests, and deletion belong to a dedicated ImageBuild API. There is no Capp association: Capp image configuration independently identifies the published output. Explicit retry and cancel actions are not exposed because the pinned operator API does not define them.

**Tradeoff:** The backend cannot provide immediate retry or cancellation controls without a future ImageBuild Operator API extension.

### Keep one active builder per configured output repository

The backend prevents multiple active ImageBuild resources in the same cluster from owning the same configured output repository/publication boundary. This initial ownership check is cluster-scoped; separate clusters are not coordinated, so operators must avoid configuring the same repository in multiple clusters when exclusive ownership is required. Within one ImageBuild, Phase 5 permits multiple triggers to target the same tag; the last successful publish determines the registry pointer when registry policy permits replacement. The backend does not infer release immutability from tag names. Failover is excluded because selecting or coordinating another builder adds placement, duplicate-publication, credential, and cleanup complexity without being required for the initial feature.

**Tradeoff:** A prolonged outage of the selected build cluster blocks rebuilding until that cluster recovers or a separate migration/placement capability is introduced.

### Route webhooks directly to an ImageBuild

The webhook URL identifies the target cluster, namespace, and ImageBuild name. The JSON payload schema is `{"tag":"release-1"}`: `tag` is required, must be a string containing a valid container image tag, and is used unchanged. The target ImageBuild may reference a namespace Secret name and key in `gitWebhook`; the sender provides that Secret value in `X-Gitlab-Token`. This configuration cannot be combined with the operator's separate `onPush` configuration. The backend writes the supplied tag to the target resource's rebuild-request annotation. It performs no ImageBuild discovery, and push-event `ref` or commit fields do not select the output tag or source revision. The operator builds its configured source revision captured when it accepts the annotation.

### Store build intent as recoverable desired state

ImageBuild configuration is recoverable desired state. Backup and rollback preserve configuration and safe credential references, including the Capp webhook Secret name and key, but omit operator-owned webhook trigger state and on-demand request annotations. Secret values are not copied. Restores establish fresh operator observation; they do not replay or claim completion of old triggers. ImageBuild migration is independent of Capp migration and preserves the selected-cluster boundary; trigger queues are not copied between clusters. Migration is rejected while a `gitWebhook` reference is configured; remove it before migration and configure a destination Secret reference afterward.

**Tradeoff:** Restoring or migrating a build may require a new ImageBuild execution when the original build cluster or resource is unavailable.

## Failure and security boundaries

Invalid source/build-mode combinations, unauthorized operations, missing required references, and backend or cluster write failures are returned as backend operation failures. Build failures, unavailable dependencies, trust errors, and credential errors remain ImageBuild observations and do not expose secret content. The backend uses user-supplied credential references and does not provision credentials or platform infrastructure.

## Rollout stages

1. **Expose the dedicated ImageBuild resource** — Add the backend contract for configuring and observing an ImageBuild in a route-selected cluster and namespace.
2. **Accept explicit build requests** — Expose an authorized on-demand request and direct Git webhook ingress for a named ImageBuild; configuration changes alone do not trigger builds.
3. **Expose successful builds to Capp deployment** — Persist the output-image relationship and integrate it with static-image or registry-tracking deployment behavior.
4. **Preserve and recover build intent** — Carry ImageBuild configuration through desired-state recovery, rollback, and ImageBuild migration without introducing automatic cross-cluster failover.

## Follow-up

Support migration of `OnPush` ImageBuilds only after the ImageBuild Operator provides a pause or disable operation. Until then, migration is limited to non-`OnPush` ImageBuilds with a terminal source build; migration creates a new destination build and does not allow concurrent builders for the same configured output repository. Pending webhook events and on-demand requests are operator-local trigger state and are not transferred or replayed by migration. Capp resources migrate independently and continue consuming their configured registry reference.

## Assumptions

- Required disconnected platform prerequisites and runtime dependencies are installed and maintained outside this phase.
- The ImageBuild API route identifies a target cluster and namespace; authorization is checked for that scope. Existing Capp desired-state, rollback, migration, authorization, and image-tracking boundaries remain independent.

