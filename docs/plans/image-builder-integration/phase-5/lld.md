# Image Builder Operator rebuild tag contracts

## Goal and scope

Define the tag-valued rebuild request annotation and output selection for ImageBuild. Capp-owned Git webhook ingress is a separate Phase 6 responsibility. The existing Image Builder Operator provider webhook remains a separate trigger path, mutually exclusive with annotation rebuild requests on one ImageBuild. Its API/configuration changes from `OnCommit` to `OnPush` in this release; provider HTTP parsing, authentication, matching, and trigger state stay the same. OnPush pins the pushed commit SHA as the BuildRun source revision and uses it as the output tag, so branch movement cannot change the source of a queued build.

**Delivery phase:** [Image builder integration delivery plan](../plan.md) — 5: Image Builder Operator rebuild tags

**Architecture:** [Phase 5 HLD](hld.md#build-and-output-contract).

## Build request contract

- Changes to ImageBuild spec or metadata do not trigger a build, except setting the recognized rebuild request annotation.
- The new request annotation is `build.dana.io/rebuild-request`; its value is one output tag, not JSON. The tag is required and validated by the operator before a BuildRun is created.
- A request uses the ImageBuild's configured Git revision and current build inputs when the operator accepts it. After acceptance, the operator snapshots those inputs and the requested tag into operator-owned queue state.
- The annotation is a single request slot. Writers must not replace a non-empty annotation. They use resource-version-aware updates and return a retryable conflict/full-request response until the operator accepts the current value or rejects and clears an invalid one.
- The operator records a request durably in `status.pendingRebuildRequests` before clearing its annotation. The status queue may retain internal request IDs, acceptance time, and captured source/build/output inputs; callers do not supply those fields.
- The operator processes an accepted request at most once. Requests accepted during an active build remain queued with their accepted inputs and tag. Bound the combined active and pending operator-owned requests to 100 per ImageBuild. If the queue is full, leave the annotation available for retry and report the queue-full condition.
- The existing operator provider webhook path remains separate and mutually exclusive with annotation rebuild requests on one ImageBuild. This release renames its API/configuration from `OnCommit` to `OnPush`, while preserving provider HTTP parsing, authentication, matching, and trigger state. OnPush pins the push commit SHA as the BuildRun source revision and uses it as the output tag; this preserves the exact pushed source if the configured branch moves before the queued build starts. It is not routed through, or represented by, the new tag annotation.

Example ImageBuild annotation:

```yaml
metadata:
  annotations:
    build.dana.io/rebuild-request: release-1
```

This requests a build from the ImageBuild's configured Git revision and publishes it as `<spec.output.image>:release-1`.

### ImageBuild API contract

- `spec.output.image` identifies a writable output repository without a tag or digest. Remove `spec.output.mode` and its output-mode enums.
- `metadata.annotations["build.dana.io/rebuild-request"]` contains one requested image tag. For a valid tag, the operator removes the annotation only after accepting it into its internal queue. For an invalid tag, it records the rejection and removes that exact value without creating a BuildRun. In both cases it preserves a different value written concurrently. The annotation and queue status are transient trigger state, excluded from durable backend desired state, backup, rollback, and migration.
- Phase 6 on-demand rebuild actions and webhook ingress write this same annotation. On-demand callers and webhook senders provide the tag. Webhook payloads require a valid `tag` string; Capp-backend writes it unchanged and does not place other event fields or a source revision in the annotation.
- A Phase 6 webhook-triggered request uses the ImageBuild's configured source revision and build inputs captured when the operator accepts the annotation. The supplied tag selects the output tag only and does not select the source revision.
- The annotation has one slot so a writer cannot append over an unaccepted request. A backend writer checks the slot and outstanding capacity before writing, uses a resource-version conflict retry, and acknowledges only after the annotation update succeeds. If occupied or full, it returns a retryable failure. If the existing annotation already contains the same tag, the backend may treat that write as already accepted while the value remains present.
- The tag-only annotation does not carry webhook delivery identity. A retry after the operator has consumed the annotation can request another build; webhook idempotency beyond the pending annotation is not guaranteed by this contract.

### Request annotation processing

1. A caller or the Phase 6 backend sets `build.dana.io/rebuild-request` to a tag. The backend does not persist the annotation as desired state.
2. On reconciliation, the operator validates the tag and checks that its accepted-plus-active queue has capacity. For an invalid tag, it records the rejection and clears that exact annotation value without creating a BuildRun. For a valid tag, it durably adds the request to status with an internal ID, acceptance time, and snapshots of the current source, build file, and output repository.
3. After either rejection or durable acceptance, the operator clears the annotation only if it still contains the exact value it processed. A concurrent replacement is not cleared or lost.
4. When no build is active, the operator creates a BuildRun from the captured inputs and publishes to the captured repository with the requested tag. Git access and revision failures are reported by the BuildRun; the operator does not run a separate Git preflight. It then records the request outcome and proceeds to the next queued request.

## Build failure handling

- The operator does not preflight Git access or revision resolution. The BuildRun uses the accepted request's captured source and inputs; Shipwright reports clone, authentication, and revision failures as build failures.
- Report registry output access as `Unverified`; do not run a registry push preflight or block a request based on it. The actual build push determines whether publishing succeeds.

## Output tag selection

`spec.output.image` must identify a writable repository without a tag or digest. Remove `spec.output.mode`. Each accepted explicit request produces one output reference:

| Request | Source revision | Effective tag |
|---|---|---|
| On-demand request annotation | Configured Git revision captured at acceptance | Required annotation value |
| Phase 6 Capp-backend webhook | Configured Git revision captured at acceptance | Required valid `tag` supplied in the webhook JSON body |
| Existing operator provider webhook | Full push commit SHA from the push event | Full push commit SHA |

The repository and selected tag must satisfy container image reference syntax before a BuildRun is created. Any valid tag may be reused; registry policy determines whether publishing replaces its current image. For OnPush, the commit SHA selects both the source revision and output tag. Pinning both to the event SHA ensures the image corresponds to the exact pushed commit even when the branch advances while the build waits in the queue.

Successful builds record the published image reference and digest when available in `status.latestImage`. Failures preserve the last successful observation.

### Acceptance cases

- A spec change alone creates no BuildRun.
- `spec.output.image` contains no tag or digest; a request without a tag creates no BuildRun.
- A tag-valued annotation request builds the configured source and inputs captured at acceptance under the requested tag.
- Invalid repository references or request tags create no BuildRun.
- The operator durably records accepted requests before clearing the annotation, and does not clear a different tag written concurrently.
- A writer cannot overwrite a non-empty annotation; a full slot or full accepted queue results in a retryable response.
- A distinct request accepted during a build runs afterward with its captured inputs and tag.
- A Phase 6 webhook supplies its output tag explicitly, while the operator uses the ImageBuild's configured source revision.
- The existing operator provider webhook pins its BuildRun source to the full pushed commit SHA and publishes under the same SHA; it is not routed through the tag-valued annotation.
- Git source failures are reported by the BuildRun; registry access is reported as unverified, with the actual push result authoritative.
- A registry rejection is reported as failure and preserves the last successful observation.
