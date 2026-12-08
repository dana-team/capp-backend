# Backend ImageBuild integration contracts

## Goal and scope

Define the backend resource and persistence contracts for configuring, observing, and associating one ImageBuild with a source Capp. The backend validates intent, selects the source Capp's cluster, writes the ImageBuild custom resource, and exposes operator observations. It does not execute builds, provide explicit retry or cancellation actions, provision credentials or platform infrastructure, perform preflight checks, expose logs, or implement cross-cluster ImageBuild failover.

**Delivery phase:** [Image builder integration delivery plan](../plan.md) — 6: Backend ImageBuild integration

## Deliverables

### ImageBuild API resource

Provide a namespaced ImageBuild backend resource linked to exactly one source Capp. Create, full-replacement update, get, list, and delete operate through the existing namespaced authorization and cluster-client boundaries. The response distinguishes desired configuration from read-only operator observation.

#### ImageBuild API resource contract

- The API resource identifies the source Capp by same-cluster namespace/name and derives the build cluster from that Capp's placement; callers cannot select an alternate build cluster.
- Build intent supports the operator's supported source/build modes, output image reference, source and registry credential Secret references, and automatic-rebuild configuration. Output references follow the [Phase 5 ImageBuild output policy](../phase-5/lld.md#imagebuild-output-policy); a digest is observed build output, not a writable target. Secret references are names only and are never expanded or returned as Secret data.
- A create or update rejects missing source Capp references, unsupported mode combinations, invalid output references, missing required credential references, or a second active builder for the same output publication boundary before a Kubernetes write.
- PUT is full replacement for durable ImageBuild intent; omitted optional fields are cleared according to the API's existing JSON semantics.
- DELETE explicitly removes the authorized ImageBuild resource; removing or replacing a Capp association does not delete the ImageBuild.
- Reads expose non-sensitive configuration, `status.conditions`, `status.buildRef`, `status.lastBuildRunRef`, `status.buildRunCounter`, `status.latestImage`, and `status.onCommit` when present. Build status is observation and is not persisted as desired state.
- Build failure, dependency failure, trust failure, and credential failure are returned as ImageBuild observations; backend operation failures remain ordinary API errors.

#### ImageBuild API resource acceptance cases

- An authorized create writes one ImageBuild beside the source Capp and returns accepted desired state even while the operator has not started the build.
- A source Capp in another cluster is rejected when the request attempts to place or reference an ImageBuild there.
- Invalid source/build-mode or credential-reference combinations fail without creating or updating an ImageBuild.
- A read returns the operator's condition observations, build references, counter, and latest successful image without exposing Secret contents.
- Two active ImageBuild intents targeting the same output image cannot both be accepted.
- An authorized delete removes the selected ImageBuild while retaining any history or published artifacts covered by the configured retention policy.
- Existing Capp routes and static/tracked image behavior remain compatible when no ImageBuild association is supplied.

### Capp association and successful-image deployment

Associate ImageBuild intent with the source Capp while preserving the existing Capp image deployment path. A successful build publishes to the configured registry; the backend exposes the output relationship, and Capp image tracking performs local resolution and rollout.

#### Capp association and successful-image deployment contract

- The source Capp stores only the ImageBuild association and deployment-facing output-image configuration required by the existing static-image or registry-tracking path; it does not copy ImageBuild status into Capp rollout status.
- A successful output reference is usable by Capps in other supported clusters through the registry; those clusters do not create ImageBuild resources.
- Registry reachability, credentials, digest resolution, and rollout results remain independent observations and are not converted into ImageBuild success.
- Removing or replacing the association never deletes the ImageBuild; deletion is available only through the explicit authorized ImageBuild delete operation.

#### Capp association and successful-image deployment acceptance cases

- A successful ImageBuild exposes the output reference and the source Capp can deploy it through existing image behavior.
- A registry or rollout failure is visible independently from successful build status.
- A Capp in another cluster can consume the published image without a duplicate ImageBuild.
- Replacing or removing an association cannot cause an unrelated ImageBuild to publish or be deleted unexpectedly.

### Desired-state recovery, rollback, and migration

Persist recoverable ImageBuild intent and the Capp association using the existing desired-state, revision, rollback, and migration boundaries.

#### Desired-state recovery, rollback, and migration contract

- Desired state records ImageBuild configuration, source Capp association, output publication intent, and safe Secret references; it excludes current ImageBuild status and BuildRun observation fields.
- Revision rollback restores intent and association, then lets the target cluster establish fresh ImageBuild observation; it does not restore stale success or failure status.
- Migration preserves the association only when the source Capp remains on its original build cluster; it does not silently move or fail over the ImageBuild.
- User-managed credential Secrets are referenced but not copied; backend-managed dependencies follow the existing Capp migration ownership rules.
- A desired-state recording failure does not undo a successful cluster write and is reported through the existing warning contract.

#### Desired-state recovery, rollback, and migration acceptance cases

- Backup and rollback retain build configuration and safe references while omitting status and history.
- Migration to a different deployment cluster does not create a second builder and reports the original build-cluster constraint.
- Restoring after loss of the original ImageBuild permits a fresh operator observation without presenting the old attempt as current.
- A failed desired-state recording leaves the requested ImageBuild operation intact and returns a warning.

### Authorization and sensitive-data boundary

Apply the existing namespaced resource authorization and caller cluster credential flow to ImageBuild reads, writes, actions, and associated Capp operations.

#### Authorization and sensitive-data boundary contract

- Every ImageBuild operation is authorized against the source Capp namespace and resource, including list filtering and lifecycle actions.
- Kubernetes access uses the caller's existing cluster credential and configured cluster client; the backend does not use a server-owned credential to bypass authorization.
- Secret names may appear where required to describe intent, but Secret values, tokens, generated credentials, and unrelated resource details never appear in responses, errors, history, or logs.
- Platform CA trust, mirrors, strategies, builders, and runtime dependencies are referenced as prerequisites and are neither provisioned nor validated by this phase.

#### Authorization and sensitive-data boundary acceptance cases

- A denied create, get, update, or list operation returns the existing authorization result without leaking configuration or Secret data.
- A permitted request uses the caller's namespace and cluster scope even when the backend manages multiple clusters.
- Failure messages for credential and trust problems contain operator-safe reasons only.

## Assumptions

- The pinned ImageBuild Operator API remains the authoritative schema for configuration, conditions, successful output, and on-commit rebuild state. It does not provide explicit retry, cancellation, or history contracts in this phase.
- The existing `internal/resources/namespaced/capps` handlers, `pkg/api/capps` DTO conventions, `internal/resources/tracking.Tracker`, and `cluster.ClusterManager` are the extension points for association, desired state, authorization, and placement.
- The ImageBuild resource is namespaced beside the source Capp and has one backend owner for its output publication boundary.
- Logs, explicit retry, cancellation, and build-history reconstruction remain out of scope for Phase 6 and require future operator/API support if requested.
