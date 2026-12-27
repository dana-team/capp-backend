# Backend ImageBuild integration contracts

## Goal and scope

Define backend contracts for managing ImageBuild independently of Capp resources and receiving Git webhook requests addressed directly to a named ImageBuild. The backend accepts and records requests but does not execute builds or own build execution; it does not provision credentials or platform infrastructure, perform build preflight checks, expose logs, or implement automatic cross-cluster failover.

**Delivery phase:** [Image builder integration delivery plan](../plan.md) — 6: Backend ImageBuild integration

## Deliverables

### ImageBuild API resource

Provide a namespaced ImageBuild backend resource independent of any Capp. The API route identifies the target cluster and namespace, while the resource name identifies the ImageBuild. Create, full-replacement update, get, list, and delete operate through the existing namespace authorization and cluster-client boundaries. The response distinguishes desired configuration from read-only operator observation.

#### ImageBuild API resource contract

- The route supplies the cluster and namespace for the ImageBuild; callers do not provide a Capp reference in the payload, and the backend does not derive placement from a Capp.
- Build intent supports the operator's source/build modes, an untagged output repository, source and registry credential Secret references, the operator's `onPush` configuration, and an optional Capp `gitWebhook` Secret reference (`secretName` and `secretKey`). `gitWebhook` and `onPush` cannot be configured together. Output and request tags follow [Phase 5 output tag selection](../phase-5/lld.md#output-tag-selection). Secret values are never returned as ImageBuild configuration.
- A create or update rejects unsupported mode combinations, tagged or digest output references, missing required credential references, or a second active builder for the same configured output repository within the selected cluster before a Kubernetes write. Ownership is not coordinated across clusters in this phase. Multiple trigger tags within one ImageBuild may target the same tag; registry policy determines whether replacement succeeds.
- The authorized rebuild action requires an output tag and writes that tag to the Phase 5 rebuild-request annotation. The backend reports request-write failures; it does not claim that an accepted request has started or completed a build.
- PUT is full replacement for durable ImageBuild intent; omitted optional fields are cleared according to the API's existing JSON semantics.
- DELETE explicitly removes the authorized ImageBuild resource; Capp lifecycle operations do not delete it.
- Reads expose non-sensitive configuration, `status.conditions`, `status.buildRef`, `status.lastBuildRunRef`, `status.buildRunCounter`, `status.latestImage`, and `status.onPush` when present. Build status, webhook pending/last-triggered state, counters, and rebuild-request annotations are operator-owned transient state and are not persisted as backend desired state.
- Build failure, dependency failure, trust failure, and credential failure are returned as ImageBuild observations; backend operation failures remain ordinary API errors.

#### ImageBuild API resource acceptance cases

- An authorized create writes one ImageBuild in the cluster and namespace addressed by the route and returns accepted desired state even while the operator has not started the build.
- The request payload contains no Capp reference; changing or removing Capps does not affect ImageBuild creation or placement.
- Invalid build-mode or credential-reference combinations fail without creating or updating an ImageBuild.
- A read returns the operator's condition observations, build references, counter, and latest successful image without exposing Secret contents.
- Two active ImageBuild intents in the same cluster targeting the same configured output repository cannot both be accepted; separate clusters are not coordinated. One ImageBuild may publish different valid tags and may republish the same tag when registry policy allows it.
- An authorized on-demand request submits a valid Phase 5 request; invalid requests fail without creating a build request.
- An authorized delete removes the selected ImageBuild while retaining any history or published artifacts covered by the configured retention policy.
- Existing Capp routes and static/tracked image behavior remain independent; a Capp consumes output by its configured registry image reference without an ImageBuild association.

### On-demand rebuild request

Expose an authorized action for a named ImageBuild:

`POST /api/v1/clusters/{cluster}/namespaces/{namespace}/imagebuilds/{name}/rebuild`

The request body requires one valid output tag:

```json
{"tag":"release-1"}
```

The backend validates the tag and writes it as the value of `build.dana.io/rebuild-request` using a resource-version-aware update. It does not send source configuration or build settings; the operator captures those from the ImageBuild when it accepts the annotation. A successful response means the request annotation was written, not that a build started or completed. If a different tag already occupies the annotation or the operator queue is full, return a retryable response without overwriting the pending request.

#### On-demand rebuild acceptance cases

- A valid required tag is written to the request annotation and returned as accepted.
- Missing or invalid tags do not change the annotation.
- A different tag already in the annotation is not overwritten and returns a retryable response.
- A successful response does not claim that the operator has started or completed a build.

### Git webhook ingress

Provide a Capp-owned endpoint scoped to one ImageBuild:

`POST /api/v1/clusters/{cluster}/namespaces/{namespace}/imagebuilds/{name}/git-webhook`

The endpoint accepts a Capp-defined JSON payload with a required `tag` field. The URL identifies the target cluster, namespace, and ImageBuild, so the handler does not discover ImageBuilds. It authenticates the delivery using the `gitWebhook` reference on that ImageBuild, validates the supplied output tag, and writes it unchanged as the value of the Phase 5 single-slot rebuild-request annotation using a resource-version-aware update. The event does not select the source revision; the operator captures the ImageBuild's configured source and build inputs and publishes that configured source under the supplied tag. The existing Image Builder Operator provider webhook handler remains unchanged and independent.

Payload schema:

```json
{"tag":"release-1"}
```

`tag` is required, must be a string containing a valid container image tag, and is used unchanged. Unknown fields are ignored. The token value is stored in a Kubernetes Secret in the ImageBuild namespace and sent separately in `X-Gitlab-Token`, never in the body.

#### Git webhook ingress contract

- Reject malformed JSON, a missing `tag`, a non-string or invalid tag, and authentication failures. Validate the supplied tag against container image tag rules and use it unchanged; do not derive, rewrite, or normalize it.
- Configure an optional `gitWebhook` reference with both `secretName` and `secretKey`. The handler reads that key from the Secret in the target ImageBuild's namespace for each delivery. GitLab sends the token in `X-Gitlab-Token`; never include it in the request body, responses, or logs. The operator's separate `onPush.webhookSecretRef` remains unchanged.
- GitLab is the initial delivery provider and sends the configured authentication token in `X-Gitlab-Token`. Supporting another provider requires documenting its token-header mapping; the JSON payload schema remains `{ "tag": "..." }` and does not change ImageBuild configuration or the operator's provider webhook secret.
- The annotation carries only the caller-supplied tag. Git push `ref`, branch, tag name, and commit SHA do not determine the output tag.
- Write the tag to `build.dana.io/rebuild-request` with a resource-version-aware update; do not overwrite a different pending tag. If the slot is occupied or the operator queue is full, return a retryable response. If the same tag is already in the annotation, treat it as already accepted.
- A successful response means the tag is durably recorded in the target ImageBuild's request annotation, not that a build started or completed.
- The operator processes the request using the ImageBuild's configured revision and inputs captured when it accepts the annotation. The supplied tag selects the output tag only; it does not change the configured source revision. A sender may reuse a tag, and registry policy determines whether publishing replaces the image at that tag.
- The tag-only annotation does not carry webhook delivery identity. Duplicate delivery while the same tag is pending is idempotent; a retry after the operator has consumed the annotation may request another build. Do not promise event deduplication beyond the pending annotation.
- Resolve the configured Secret from the target namespace using the target cluster client, then update only the named ImageBuild's `build.dana.io/rebuild-request` annotation. The backend identity must have `get` access to the referenced Secret.
- The existing provider HTTP webhook handler remains an independent trigger path and is not changed or routed through this annotation.
- The webhook handler updates only the named ImageBuild's `build.dana.io/rebuild-request` annotation. User API operations continue to use caller authorization; webhook authentication does not grant general API access.
- Never return or log Secret values.

#### Git webhook ingress acceptance cases

- Any authenticated delivery with a valid `tag` is handled only for the ImageBuild named in the route.
- `{"tag":"release-1"}` writes `release-1` unchanged to the annotation; a missing, non-string, or invalid `tag` is rejected.
- The operator uses the ImageBuild's configured Git revision; the supplied output tag does not select a source commit.
- Events sent to another ImageBuild route are evaluated only against that resource; other ImageBuilds are neither discovered nor modified.
- Malformed, unauthenticated, missing-tag, or invalid-tag requests do not change the request annotation.
- A repeated event while its tag remains in the annotation is already accepted; after consumption, a repeated delivery may create another request. An occupied annotation with a different tag and a full operator queue return retryable failures.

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
- ImageBuild migration is explicit and independent of Capp migration. It does not silently move or fail over the resource; pending webhook state and rebuild-request annotations are not copied or replayed.
- User-managed credential Secrets are referenced but not copied; backend-managed dependencies follow their existing ownership rules. Capp migration independently preserves the Capp's registry image configuration.
- A desired-state recording failure does not undo a successful cluster write and is reported through the existing warning contract.

#### Desired-state recovery, rollback, and migration acceptance cases

- Backup and rollback retain build configuration and safe references, including the `gitWebhook` Secret name and key, while omitting operator status, webhook trigger state, and rebuild-request annotations; restoration does not replay old triggers or copy the Secret.
- Moving a Capp to another cluster does not create or move an ImageBuild; the Capp continues consuming its configured registry reference. Explicit ImageBuild migration is rejected while `gitWebhook` is configured; remove the reference before migration and configure a destination-namespace Secret reference after migration.
- Restoring after loss of the original ImageBuild permits a fresh operator observation without presenting the old attempt as current.
- A failed desired-state recording leaves the requested ImageBuild operation intact and returns a warning.

### Authorization and sensitive-data boundary

Apply the existing resource authorization and cluster-client boundary to ImageBuild reads, writes, and actions in the route-selected cluster and namespace. Capp operations retain independent authorization and do not trigger ImageBuild operations.

#### Authorization and sensitive-data boundary contract

- Every ImageBuild operation is authorized against the route-selected namespace, including list filtering and lifecycle actions; no Capp lookup is needed for authorization.
- Kubernetes access uses the caller's existing cluster credential and configured cluster client; the backend does not use a server-owned credential to bypass authorization.
- Secret names may appear where required to describe intent, but Secret values, tokens, generated credentials, and unrelated resource details never appear in responses, errors, history, or logs.
- Platform CA trust, mirrors, strategies, builders, and runtime dependencies are referenced as prerequisites and are not provisioned by this phase. ImageBuild source and registry preflight checks are defined in Phase 5 and owned by the operator.

#### Authorization and sensitive-data boundary acceptance cases

- A denied create, get, update, or list operation returns the existing authorization result without leaking configuration or Secret data.
- A permitted request uses the caller's namespace and cluster scope even when the backend manages multiple clusters.
- Webhook requests authenticate with the namespace Secret referenced by the named ImageBuild and can update trigger state only for the resource named in the route. The target cluster backend identity has permission to read that Secret.
- Failure messages for credential and trust problems contain operator-safe reasons only.

## Assumptions

- The Phase 5 ImageBuild API contract is authoritative for configuration, conditions, successful output, trigger state, and rebuild-request semantics. Capp backend owns webhook ingress and targets the named resource; the operator's provider HTTP webhook handler is unchanged.
- The existing namespaced resource handlers, desired-state tracking, authorization, and cluster manager are the extension points for ImageBuild lifecycle and placement. Capp image tracking remains an independent consumer of registry references.
- The ImageBuild resource is namespaced in the route-selected cluster and has one backend owner for its output publication boundary.
- Logs, cancellation, and build-history reconstruction remain out of scope for Phase 6 and require future operator/API support if requested. The authorized on-demand rebuild request is supported as a trigger request, not as a retry/cancel/history API.
