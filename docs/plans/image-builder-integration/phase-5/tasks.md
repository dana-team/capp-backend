# Image Builder Operator rebuild tags tasks

**Goal:** Let ImageBuild publish ordinary builds to a configured image tag and publish release or requested builds to separate tags in the same image repository.

**Delivery phase:** [Image builder integration delivery plan](../plan.md) — 5: Image Builder Operator rebuild tags

## Tasks

### T01 — Define and validate output references

**Problem:** ImageBuild currently has one output reference and cannot express both a configured ordinary-build tag and trigger-supplied release or rebuild tags.

**Outcome:** Require a valid tagged output image reference as the repository and ordinary-build default; remove the output mode distinction and validate effective trigger tags.

- Docs: [Output tag selection](lld.md#output-tag-selection)

**Done when:**

- The API and generated CRDs do not expose `spec.output.mode` or `Configured`/`Versioned` output enums.
- `spec.output.image` must identify a writable repository and valid tag; digest-only and untagged output references are rejected.
- Validation accepts valid trigger-supplied tags independently of the configured output tag and rejects invalid tags before creating a BuildRun.
- Samples and user documentation show a configured ordinary tag and separate release/request tags.
- Focused API validation coverage checks configured and effective tag validity.

### T02 — Reconcile ordinary and trigger-selected builds

**Problem:** The controller currently publishes every build to the configured image reference and cannot publish release or requested tags as additional outputs.

**Outcome:** Spec-change and branch builds use the configured output tag; Git tag pushes and tagged on-demand requests use their supplied tags in the same repository. Successful builds record their exact published image without replacing the prior successful observation on failure.

- Depends on: T01
- Docs: [Output tag selection](lld.md#output-tag-selection), [Tag compatibility and publication](lld.md#tag-compatibility-and-publication)

**Done when:**

- Build-input spec changes use the configured Git revision and configured output tag.
- Branch push builds use the event commit and configured output tag.
- Git tag push builds use the event commit and Git tag as the output tag.
- On-demand builds use the configured Git revision and requested tag, or the configured output tag when no tag is requested.
- A trigger-supplied tag does not mutate or override the configured ordinary-build output tag.
- Successful builds record the exact published image reference and digest when available in `status.latestImage`; failures preserve the last successful observation.
- Focused controller and BuildRun coverage exercises source/tag selection and success/failure observations.

### T03 — Accept authenticated branch and release-tag pushes

**Problem:** The webhook handler only matches configured branch refs and cannot select the commit and output tag from a release event.

**Outcome:** GitHub and GitLab push events use the `OnPush` API and status names, match configured branch or valid tag refs, and queue one effective trigger per ref and commit.

- Depends on: T01
- Docs: [Git push webhook](lld.md#git-push-webhook)

**Done when:**

- The API mode, webhook configuration, labels, event types, and status subtree use `OnPush`/`onPush`; obsolete `OnCommit` names are removed from generated CRDs, chart artifacts, and user documentation.
- Branch refs matching the configured source revision select the event commit and configured output tag.
- Valid release tag refs with a non-empty commit SHA select the event commit and same-named output tag, even when it equals the configured output tag; registry policy determines whether that publish can replace the tag.
- Authenticated matching events record ref, commit SHA, and receive time. Duplicate `(ref, commit SHA)` deliveries are ignored while pending, building, or among the 100 most recently completed events; distinct events remain queued in arrival order and are processed once each.
- Unmatched events return 202; malformed payloads return 400; unauthenticated matching events return 401; Kubernetes failures return 500 without changing pending trigger state.
- GitHub and GitLab coverage includes branch/tag events, missing commit SHA, duplicates during pending/building/recently-completed states, malformed payloads, unmatched resources, authentication failures, invalid output tags, ordered queue processing, full-queue rejection, and safe retries after partial acceptance across matching ImageBuilds.

### T04 — Process on-demand rebuild requests

**Problem:** ImageBuild has no user-requested rebuild path for publishing configured source under an additional output tag.

**Outcome:** A rebuild-request annotation is processed once; a non-empty value selects a separate output tag, and an omitted value uses the configured ordinary-build tag.

- Depends on: T02
- Docs: [On-demand rebuild request](lld.md#on-demand-rebuild-request)

#### Decisions

- **D01 — Rebuild-request annotation key:** Use `build.dana.io/rebuild-request`, following the API-group prefix used by existing ImageBuild annotation keys.
- **D02 — Rebuild-request annotation lifecycle:** Remove the annotation after the request is durably recorded as pending. This allows a later request to reuse the same tag while preserving queued requests.

**Done when:**

- Reconciliation of the same request value does not create another BuildRun; a distinct request during an active build remains pending and is processed with its captured source inputs and effective tag.
- The annotation is removed only after the request is durably pending.
- A valid requested tag publishes the configured Git revision to that tag without looking up the tag in Git; an omitted tag uses the configured output tag.
- Invalid request tags create no BuildRun.
- Registry rejection when publishing to an immutable existing tag is reported as a build failure; mutable registries may permit replacement and this behavior is documented.
- Focused controller coverage checks duplicate, invalid, queued, configured-tag, and requested-tag behavior.
