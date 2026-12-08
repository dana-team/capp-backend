# Image Builder Operator rebuild tags tasks

**Goal:** Let ImageBuilds publish distinct output tags from Git release pushes or authorized rebuild requests while preserving configured-output builds.

**Delivery phase:** [Image builder integration delivery plan](../plan.md) — 5: Image Builder Operator rebuild tags

## Tasks

### T01 — Add and validate ImageBuild output modes

**Problem:** ImageBuild currently has one output reference and rebuild behavior, so it cannot express the configured-output compatibility path or the release-tagged output path required by Phase 5.

**Outcome:** Add `spec.output.mode` with `Configured` as the effective default and `Versioned` as the release-tag mode, and reject invalid mode/reference/rebuild combinations before reconciliation.

- Docs: [ImageBuild output policy](lld.md#imagebuild-output-policy)

**Done when:**

- The API type and generated CRDs represent `Configured` and `Versioned`, with omitted mode retaining Configured behavior.
- Validation rejects unknown modes, digest-only output targets, and invalid Versioned combinations before a build is scheduled.
- Samples and user documentation explain both modes and their accepted output references.
- Focused API validation coverage includes compatibility defaults and invalid combinations.

### T02 — Reconcile configured and versioned build inputs

**Problem:** The controller currently creates builds from the configured Git revision and configured output reference whenever build inputs change, which would start unwanted Versioned builds and overwrite release output tags.

**Outcome:** Configured mode continues building spec changes to the configured reference, while Versioned mode waits for a trigger and can build its selected commit and output tag; each successful build records its exact published image without replacing the previous successful observation on failure.

- Depends on: T01
- Docs: [ImageBuild output policy](lld.md#imagebuild-output-policy), [Versioned tag compatibility](lld.md#versioned-tag-compatibility)

**Done when:**

- Configured mode builds changed inputs to its configured tagged or untagged reference, and retains the existing infrastructure default-tag behavior for an untagged repository.
- Versioned mode does not create a BuildRun for spec changes alone; trigger-selected source revision and output tag are used for that build.
- Successful builds record the resulting tagged image in `status.latestImage`; a failed build preserves the last successful observation.
- Distinct trigger tags remain addressable, and an explicit rebuild of an existing tag may replace its image.
- Focused controller and BuildRun tests cover spec changes, trigger inputs, successful publication, and failure observation.

### T03 — Accept authenticated branch and release-tag pushes

**Problem:** The webhook handler only matches configured branch refs and records `OnCommit` trigger state, so Versioned release tags cannot select a commit and output tag.

**Outcome:** GitHub and GitLab push events use the `OnPush` API and status names, match branch refs in Configured mode or tag refs in Versioned mode, and queue one effective build trigger per matching ref and commit.

- Depends on: T01
- Docs: [Git push webhook](lld.md#git-push-webhook)

**Done when:**

- The API mode, webhook configuration, labels, event types, and status subtree use `OnPush`/`onPush`, and obsolete `OnCommit` names are removed from generated CRDs, chart artifacts, and user documentation.
- Configured mode accepts only the configured branch ref; Versioned mode accepts tag refs with a non-empty commit SHA and ignores branch pushes.
- Authenticated matching events record the ref, commit SHA, and receive time; duplicate delivery for a ref and commit converges on one effective trigger.
- Unmatched events return 202, malformed payloads return 400, unauthenticated matching events return 401, and Kubernetes failures return 500 without changing pending trigger state.
- GitHub and GitLab tests cover authenticated branch/tag handling, duplicate delivery, malformed events, unmatched resources, and authentication failures.

### T04 — Process on-demand rebuild requests

**Problem:** ImageBuild has no user-requested rebuild path, preventing a user from publishing configured inputs under a requested Versioned output tag.

**Outcome:** A new rebuild-request annotation value is processed once; Configured requests use the configured output, and Versioned requests validate and publish the requested tag from the configured Git revision.

- Depends on: T02
- Docs: [On-demand rebuild request](lld.md#on-demand-rebuild-request)

#### Decisions

- **D01 — Rebuild-request annotation key:** Use `build.dana.io/rebuild-request`. **Why:** This follows the API-group prefix used by the operator's existing ImageBuild annotation keys.
- **D02 — Rebuild-request annotation lifecycle:** Remove the annotation after the request has been durably recorded as pending. **Why:** The Versioned annotation value is the output tag, so clearing it after capture permits a later request to reuse that tag while preserving queued requests.

**Done when:**

- Reconciliation of the same request value does not create another BuildRun, while a distinct request received during an active build remains pending and is processed with its own inputs.
- The controller removes the annotation only after the request is durably pending, leaving the queued request intact while a build is active.
- Configured requests build the configured Git revision and configured reference without requiring an output tag.
- Versioned requests require a valid container image tag, build the configured Git revision, and do not look up that tag in Git.
- Invalid Versioned request tags create no BuildRun, and focused controller tests cover duplicate, invalid, queued, and successful requests.

