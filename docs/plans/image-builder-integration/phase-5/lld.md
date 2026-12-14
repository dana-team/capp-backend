# Image Builder Operator rebuild tag contracts

## Goal and scope

Define explicit build requests and output tag selection for ImageBuild. Git webhook ingress and its payload schema belong to [Phase 6](../phase-6/lld.md).

**Delivery phase:** [Image builder integration delivery plan](../plan.md) — 5: Image Builder Operator rebuild tags

**Architecture:** [Phase 5 HLD](hld.md#build-and-output-contract).

## Build request contract

- Changes to ImageBuild spec or metadata do not trigger a build, except for a recognized explicit request annotation.
- Explicit build requests use the ImageBuild request annotation. On-demand requests select the configured Git revision and provide an output tag; webhook requests include the event ref, commit SHA, and output tag derived from that SHA.
- The request annotation supports a bounded list of distinct pending requests so updates cannot overwrite unprocessed requests. The operator durably accepts and processes each request once, retaining accepted inputs and effective tag if a build is active.
- A request is processed at most once. Requests arriving during an active build remain pending and retain their accepted source revision, inputs, and effective tag.
- A request must be durably recorded before its annotation is cleared or its webhook delivery is acknowledged as accepted.

### ImageBuild API contract

- `spec.onPush.webhookSecretRef` references the namespaced Secret key used to authenticate provider deliveries received by the operator webhook handler. Capp-backend may also append validated webhook events using the same request contract.
- Capp-backend appends explicit requests as JSON entries in the `capp.dana.io/imagebuild-requests` metadata annotation. Each entry contains `id`, `kind`, `sourceRevision`, `outputTag`, and `receivedAt` (RFC 3339); webhook entries also contain `ref` and `commitSHA`. `kind` is `OnDemand` or `OnPush`.
- Use resource-version conflict retries when appending or removing entries. The operator removes an entry only after recording it in operator-owned queue state. The endpoint may acknowledge once the annotation append succeeds durably.
- Limit the combined annotation and operator-owned pending queues to 100 uncompleted requests per ImageBuild; return a retryable failure when full. Deduplicate webhook requests by `(ref, commitSHA)` while pending, processing, or among the 100 most recently completed events.

Example webhook request entry:

```json
{
  "id": "<unique-request-id>",
  "kind": "OnPush",
  "sourceRevision": "<commit-sha>",
  "outputTag": "<commit-sha>",
  "receivedAt": "<RFC-3339 timestamp>",
  "ref": "refs/heads/main",
  "commitSHA": "<commit-sha>"
}
```
- `status.pendingRebuildRequests` is the operator-owned queue for all accepted on-demand and webhook builds. Retain completed request IDs and webhook event identities for deduplication.
- Request annotations and operator queue status are transient trigger state; they are excluded from durable backend desired state, backup, rollback, and migration.

### Request annotation processing

- Capp-backend appends a validated webhook request to the named ImageBuild's request annotation using conflict-safe updates and acknowledges only after it is durably recorded.
- The operator watches ImageBuild metadata updates, transfers each annotated request into its durable processing queue, and removes the annotation entry only after acceptance. Keep unprocessed requests intact.
- Each webhook request retains its ref, commit SHA, effective output tag, and receive time. Build the accepted commit SHA, not merely the configured branch revision, and publish with the event's effective tag.
- Keep the existing provider handler's parsing and authentication behavior. After authentication, it appends the event to the shared request annotation; the controller transfers it into `status.pendingRebuildRequests` and processes it through the same queue as on-demand requests.

## Reconciliation preflight

- On relevant ImageBuild or referenced credential changes, verify access to the configured Git repository and resolution of its configured revision.
- Recheck Git access before processing a build request. A failed Git check blocks BuildRun creation; report the failure reason in the Git source readiness condition.
- Report registry output access as `Unverified`; do not run a registry push preflight or block a request based on it. The actual build push determines whether publishing succeeds.
- Use available Git credentials, CA trust, and network path where possible. A successful preflight does not guarantee those remain available when the build runs.

### Deferred registry push preflight

Registry push preflight is a follow-up. A non-mutating token-scope check may not reflect the authentication flow, URL layout, or permissions used by the build, including on JFrog Artifactory. Treating that false negative as a hard failure could block a build whose actual push would succeed. Revisit after the supported JFrog registry URL styles and credential formats are specified and the check is validated against them; do not create an upload session just to probe access.

## Output tag selection

`spec.output.image` must identify a writable repository without a tag or digest. Remove `spec.output.mode`. Each explicit request must resolve to a valid output tag and produces one output reference:

| Request | Source revision | Effective tag |
|---|---|---|
| On-demand annotation request | Configured Git revision | Required requested tag |
| Webhook request | Event revision | Full commit SHA |

The repository and request tag must satisfy container image reference syntax before a BuildRun is created. Any valid tag may be reused; registry policy determines whether publishing replaces its current image.

Successful builds record the published image reference and digest when available in `status.latestImage`. Failures preserve the last successful observation.

### Acceptance cases

- A spec change alone creates no BuildRun.
- `spec.output.image` contains no tag or digest, and requests without a tag create no BuildRun.
- Annotation requests build configured source under the required requested tag.
- Webhook requests build the supplied revision under its full commit SHA as the output tag recorded with the queued request.
- Invalid repository references or request tags create no BuildRun.
- Failed Git preflight is visible and prevents a BuildRun; registry access is reported as unverified, with the actual push result authoritative.
- Duplicate requests do not create duplicate builds; a distinct request during a build is processed afterward with its accepted inputs.
- A registry rejection is reported as failure and preserves the last successful observation.
