# Frontend ImageBuild integration tasks

**Goal:** Let users manage independent ImageBuilds, request and inspect builds, and use their output repositories in Capp image tracking.

**Delivery phase:** [Image builder integration delivery plan](../plan.md#plan-phases) — 8: Frontend ImageBuild integration

## Tasks

### T01 — Inspect ImageBuilds in a selected scope

**Problem:** Users cannot browse independent ImageBuilds or distinguish their operator observations from API failures in the frontend.

**Outcome:** Provide authenticated ImageBuild list and detail navigation with scoped, refreshable configuration and build observations; configuration changes and build requests follow in later tasks.

**Depends on:** [Phase 6 T01](../phase-6/tasks.md#t01--expose-the-namespaced-imagebuild-resource) for resource reads and observations and [Phase 6 T04](../phase-6/tasks.md#t04--preserve-intent-through-desired-state-rollback-migration-and-authorization) for authorization, drift, and warnings.

**Done when:**

- Navigation and routes expose the list and named detail independently of Capps, and authenticated reads require a selected cluster and namespace. Cached and in-flight results include backend, cluster, namespace, and detail name so a late response cannot appear under another target.
- Loading, empty list, not found, access denied, and other failures are distinct. Detail refreshes while inspected, and a failed refresh labels retained observations stale or unavailable; warnings and applicable drift are visible.
- Detail shows returned conditions, build references, counter, OnPush state, and latest image reference and digest when available. Missing fields remain unknown; operator failures are separate from API errors, and the latest image is identified as the last successful output even after a later failure.
- Focused frontend checks cover target changes and late responses, read states, refresh failure, partial status, and a failed build alongside a previous successful image. User documentation explains navigation and the meaning of observations.

### T02 — Save ImageBuild configuration

**Problem:** Users cannot create or safely replace durable source-build intent through the frontend without requesting a build.

**Outcome:** Provide create and edit flows for supported ImageBuild configuration, preserving untouched intent on replacement and reporting the result as configuration saved.

**Depends on:** [T01 — Inspect ImageBuilds in a selected scope](#t01--inspect-imagebuilds-in-a-selected-scope) and [Phase 6 T01](../phase-6/tasks.md#t01--expose-the-namespaced-imagebuild-resource).

**Done when:**

- Create and edit are reachable from the scoped resource experience and submit the name and complete durable spec to the selected target, using POST and full-replacement PUT respectively. Source, Buildfile and supported build-without-Buildfile modes, untagged output repository, and applicable source and registry Secret names are configurable; Secret values are never fetched or displayed.
- Editing initializes from the complete returned intent, preserves unedited fields including `rebuild` and `onPush`, and blocks replacement with an explanation when intent cannot be represented or safely preserved. Deliberately cleared supported fields follow replacement semantics; status, warnings, drift, and transient request state are excluded.
- Saving does not request a build. Validation, conflict, authorization, and transport errors remain visible with entered values retained; a successful save refreshes affected list and detail data and presents any warning alongside acceptance.
- Focused checks cover supported modes, create and replacement payloads, preserved and cleared fields, unsupported intent, error recovery, warning handling, and the Secret boundary. User documentation covers configuring and editing an ImageBuild and distinguishes saving from requesting a build.

### T03 — Request an on-demand build

**Problem:** Saving an ImageBuild does not start a build, and users need a separate way to request one with an output tag.

**Outcome:** Offer a tagged build request for the selected ImageBuild and report backend acceptance independently from subsequent operator observations.

**Depends on:** [T01 — Inspect ImageBuilds in a selected scope](#t01--inspect-imagebuilds-in-a-selected-scope) and [Phase 6 T02](../phase-6/tasks.md#t02--support-explicit-on-demand-rebuild-requests).

**Done when:**

- The resource experience submits a required user-supplied tag unchanged to the named rebuild endpoint, using the same action whether or not OnPush is configured; backend validation and operator behavior remain authoritative.
- An accepted response says the request was accepted, not started or completed, and refreshes affected list and detail observations. Occupied slots and full queues are retryable errors without automatic retry; invalid tags, denial, unsupported operation, and transport failures remain distinct errors without an acceptance message.
- Focused checks cover the selected target, missing and unchanged tags, OnPush, accepted and failed requests, retryable responses, and observation refresh. User documentation explains request acceptance and how to inspect the resulting observations.

### T04 — Delete an ImageBuild explicitly

**Problem:** Users need to remove an independent ImageBuild without implying that its Capps or published images are deleted.

**Outcome:** Provide a confirmed deletion action for the selected ImageBuild and return to an updated scoped list after success.

**Depends on:** [T01 — Inspect ImageBuilds in a selected scope](#t01--inspect-imagebuilds-in-a-selected-scope) and [Phase 6 T01](../phase-6/tasks.md#t01--expose-the-namespaced-imagebuild-resource).

**Done when:**

- Confirmation identifies the name, cluster, and namespace; cancellation sends no request, and confirmation deletes only that target. A failed or denied request remains visible and does not remove the resource as if successful.
- Success removes the deleted detail from current presentation, refreshes the scoped list, and displays any returned warning without claiming that Capps or published images were deleted.
- Focused checks cover cancellation, target selection, failed deletion, successful list refresh, and warnings. User documentation explains the confirmation and deletion boundary.

### T05 — Select an ImageBuild repository for Capp tracking

**Problem:** Users configuring a tracked Capp must manually transfer an ImageBuild output repository, including when the build is in a different cluster.

**Outcome:** Offer a scoped ImageBuild repository choice in the existing Capp Image Updater form while keeping build and Capp lifecycles independent.

**Depends on:** [T01 — Inspect ImageBuilds in a selected scope](#t01--inspect-imagebuilds-in-a-selected-scope) for scoped reads and [Phase 4 of the delivery plan](../plan.md#plan-phases) for frontend Image Updater configuration.

**Done when:**

- The optional Image Updater form lets the user select a source cluster and namespace independently of the Capp target and lists the configured output repositories of ImageBuilds in that scope. Changing scope cannot present old choices as current, and failed reads are distinct from an empty list.
- Selecting an ImageBuild fills the existing repository field from its configured `spec.output`, without a tag or digest; the user separately configures the tracked container, registry credentials, and tag or SemVer selection. The published `latestImage` remains available for inspection and is not the dropdown value.
- Saving uses the existing Capp configuration flow and neither associates nor mutates an ImageBuild. Build status does not determine the choice or imply registry resolution or Capp rollout.
- Focused checks cover cross-cluster selection, scope changes and late reads, empty and failed reads, repository-only mapping, existing Capp save behavior, and ImageBuild independence. User documentation explains the handoff and independent build, registry, and rollout outcomes.
