# Backend ImageBuild integration contracts

## Goal and scope

Define the backend resource and persistence contracts for configuring and observing a namespaced ImageBuild independently of Capp resources. The API route selects the target cluster and namespace; the payload contains no Capp reference. The backend validates intent, writes the ImageBuild custom resource, exposes operator observations, and accepts an authorized on-demand rebuild request through the operator's supported request mechanism. It does not execute builds, implement trigger queues/deduplication, provide cancellation, provision credentials or platform infrastructure, perform preflight checks, expose logs, or implement automatic cross-cluster ImageBuild failover.

**Delivery phase:** [Image builder integration delivery plan](../plan.md) — 6: Backend ImageBuild integration

## Deliverables

### ImageBuild API resource

Provide a namespaced ImageBuild backend resource independent of any Capp. The API route identifies the target cluster and namespace, while the resource name identifies the ImageBuild. Create, full-replacement update, get, list, and delete operate through the existing namespace authorization and cluster-client boundaries. The response distinguishes desired configuration from read-only operator observation.

#### ImageBuild API resource contract

- The route supplies the cluster and namespace for the ImageBuild; callers do not provide a Capp reference in the payload, and the backend does not derive placement from a Capp.
- Build intent supports the operator's supported source/build modes, writable output image reference including a valid default tag, source and registry credential Secret references, and `OnPush` configuration. Output references follow [Phase 5 output tag selection](../phase-5/lld.md#output-tag-selection); a digest is observed build output, not a writable target. Secret references are names only and are never expanded or returned as Secret data.
- A create or update rejects unsupported mode combinations, invalid output references, missing required credential references, or a second active builder for the same configured output repository/publication boundary within the selected cluster before a Kubernetes write. Ownership is not coordinated across clusters in this phase. Multiple trigger tags within one ImageBuild may target the same tag; registry policy determines whether replacement succeeds.
- The authorized rebuild action submits the Phase 5 rebuild-request annotation to the ImageBuild resource. The backend validates a supplied tag and reports request-write failures; it does not track the annotation after the operator durably records it as pending.
- PUT is full replacement for durable ImageBuild intent; omitted optional fields are cleared according to the API's existing JSON semantics.
- DELETE explicitly removes the authorized ImageBuild resource; Capp lifecycle operations do not delete it.
- Reads expose non-sensitive configuration, `status.conditions`, `status.buildRef`, `status.lastBuildRunRef`, `status.buildRunCounter`, `status.latestImage`, and `status.onPush` when present. Build status, webhook pending/completed-event state, deduplication keys, counters, and rebuild-request annotations are operator-owned transient state and are not persisted as backend desired state.
- Build failure, dependency failure, trust failure, and credential failure are returned as ImageBuild observations; backend operation failures remain ordinary API errors.

#### ImageBuild API resource acceptance cases

- An authorized create writes one ImageBuild in the cluster and namespace addressed by the route and returns accepted desired state even while the operator has not started the build.
- The request payload contains no Capp reference; changing or removing Capps does not affect ImageBuild creation or placement.
- Invalid build-mode or credential-reference combinations fail without creating or updating an ImageBuild.
- A read returns the operator's condition observations, build references, counter, and latest successful image without exposing Secret contents.
- Two active ImageBuild intents in the same cluster targeting the same configured output repository cannot both be accepted; separate clusters are not coordinated. One ImageBuild may publish different valid tags and may republish the same tag when registry policy allows it.
- An authorized on-demand request submits a valid optional tag; an omitted or empty tag uses the configured default, and invalid tags fail without creating a build request.
- An authorized delete removes the selected ImageBuild while retaining any history or published artifacts covered by the configured retention policy.
- Existing Capp routes and static/tracked image behavior remain independent; a Capp consumes output by its configured registry image reference without an ImageBuild association.

### Independent Capp image consumption

Keep Capp deployment independent from ImageBuild lifecycle. A successful build publishes to the configured registry; users configure a Capp with the registry image reference, and existing Capp image tracking performs local resolution and rollout.

#### Independent Capp image-consumption contract

- A Capp stores only its existing deployment-facing image configuration; it does not store an ImageBuild association or copy ImageBuild status into Capp rollout status.
- A successful output reference is usable by Capps in any supported clusters through the registry; those clusters do not need to access or create the ImageBuild resource.
- Registry reachability, credentials, digest resolution, and rollout results remain independent observations and are not converted into ImageBuild success.
- Updating or deleting a Capp never changes the ImageBuild; deletion is available only through the explicit authorized ImageBuild delete operation.

#### Independent Capp image-consumption acceptance cases

- A successful ImageBuild publishes an output reference that a Capp can independently configure through existing image behavior.
- A registry or rollout failure is visible independently from successful build status.
- A Capp in another cluster can consume the published image without a duplicate ImageBuild.
- Updating or deleting a Capp cannot cause an ImageBuild to publish or be deleted unexpectedly.

### Desired-state recovery, rollback, and migration

Persist recoverable ImageBuild intent using the existing desired-state, rollback, and migration boundaries. Capp desired state independently preserves its image configuration.

#### Desired-state recovery, rollback, and migration contract

- Desired state records ImageBuild configuration, selected cluster/namespace identity, output publication intent, and safe Secret references; it excludes current ImageBuild status and BuildRun observation fields.
- Rollback restores ImageBuild intent in its selected cluster/namespace and lets the operator establish fresh observation; it does not restore stale success or failure status.
- ImageBuild migration is explicit and independent of Capp migration. It does not silently move or fail over the resource; pending webhook events, completed-event deduplication history, and rebuild-request annotations are not copied or replayed.
- User-managed credential Secrets are referenced but not copied; backend-managed dependencies follow their existing ownership rules. Capp migration independently preserves the Capp's registry image configuration.
- A desired-state recording failure does not undo a successful cluster write and is reported through the existing warning contract.

#### Desired-state recovery, rollback, and migration acceptance cases

- Backup and rollback retain build configuration and safe references while omitting operator status, webhook queue/deduplication state, and rebuild-request annotations; restoration does not replay old triggers.
- Moving a Capp to another cluster does not create or move an ImageBuild; the Capp continues consuming its configured registry reference. Explicit ImageBuild migration reports its own source-cluster constraint.
- Restoring after loss of the original ImageBuild permits a fresh operator observation without presenting the old attempt as current.
- A failed desired-state recording leaves the requested ImageBuild operation intact and returns a warning.

### Authorization and sensitive-data boundary

Apply the existing resource authorization and cluster-client boundary to ImageBuild reads, writes, and actions in the route-selected cluster and namespace. Capp operations retain independent authorization and do not trigger ImageBuild operations.

#### Authorization and sensitive-data boundary contract

- Every ImageBuild operation is authorized against the route-selected namespace, including list filtering and lifecycle actions; no Capp lookup is needed for authorization.
- Kubernetes access uses the caller's existing cluster credential and configured cluster client; the backend does not use a server-owned credential to bypass authorization.
- Secret names may appear where required to describe intent, but Secret values, tokens, generated credentials, and unrelated resource details never appear in responses, errors, history, or logs.
- Platform CA trust, mirrors, strategies, builders, and runtime dependencies are referenced as prerequisites and are neither provisioned nor validated by this phase.

#### Authorization and sensitive-data boundary acceptance cases

- A denied create, get, update, or list operation returns the existing authorization result without leaking configuration or Secret data.
- A permitted request uses the caller's namespace and cluster scope even when the backend manages multiple clusters.
- Failure messages for credential and trust problems contain operator-safe reasons only.

## Assumptions

- The pinned ImageBuild Operator API remains the authoritative schema for configuration, conditions, successful output, on-push state, and the rebuild-request annotation contract. Phase 5 defines branch/tag webhook handling, tag selection, and operator-owned deduplication/queue semantics; the backend does not duplicate these mechanisms.
- The existing namespaced resource handlers, desired-state tracking, authorization, and cluster manager are the extension points for ImageBuild lifecycle and placement. Capp image tracking remains an independent consumer of registry references.
- The ImageBuild resource is namespaced in the route-selected cluster and has one backend owner for its output publication boundary.
- Logs, cancellation, and build-history reconstruction remain out of scope for Phase 6 and require future operator/API support if requested. The authorized on-demand rebuild request is supported as a trigger request, not as a retry/cancel/history API.
