# Image Builder Operator rebuild tags tasks

**Goal:** Treat ImageBuild as a build blueprint and publish explicitly requested builds to configured or trigger-selected tags.

**Delivery phase:** [Image builder integration delivery plan](../plan.md) — 5: Image Builder Operator rebuild tags

## Tasks

### T01 — Define and validate output references

**Outcome:** Require an untagged writable output repository and a valid tag on every build request.

- Docs: [Output tag selection](lld.md#output-tag-selection)

**Done when:**

- The API and generated CRDs do not expose `spec.output.mode` or its output-mode enums.
- `spec.output.image` rejects references containing a tag or digest.
- Invalid request tags are rejected before creating a BuildRun.

### T02 — Build only on explicit requests

**Outcome:** Disable build-on-spec-change behavior and process tag-valued explicit rebuild requests through operator-owned queue state.

- Depends on: T01
- Docs: [Build request contract](lld.md#build-request-contract)

**Done when:**

- ImageBuild spec changes alone do not create a BuildRun.
- `build.dana.io/rebuild-request` contains one output tag, not a JSON request object; the operator does not require request IDs, timestamps, source snapshots, or webhook fields in the annotation.
- On-demand annotation requests use the configured source and inputs captured at operator acceptance and require a valid requested tag.
- The annotation is one slot: writers cannot overwrite a non-empty request and receive a retryable conflict/full-request result.
- The operator durably accepts each annotated tag into its internal processing queue before clearing the annotation, and does not clear a different tag written concurrently.
- Invalid tags are rejected without a BuildRun; after recording the rejection, the operator clears only the exact invalid annotation value so later requests are not blocked.
- Requests accepted during a build remain pending with their captured inputs and tag; internal queue metadata and status are operator-owned.
- Successful builds record the published reference and digest when available; failures preserve the last successful observation.

### T03 — Preserve the existing operator webhook path

**Outcome:** Keep the existing provider HTTP handler and its trigger contract independent from the new tag-valued rebuild annotation.

- Depends on: T01
- Docs: [Build request contract](lld.md#build-request-contract)

**Done when:**

- The `OnCommit` API/configuration is renamed to `OnPush`; provider HTTP parsing, authentication, matching, and trigger state remain unchanged. OnPush BuildRuns pin the pushed commit SHA as their source revision and publish under that SHA as the output tag, so a branch advance cannot change the source while a build is queued.
- `OnPush` and annotation rebuild requests are documented and enforced as mutually exclusive trigger modes for a given ImageBuild.
- The existing operator webhook handler is not changed to write `build.dana.io/rebuild-request` and is not routed through the new annotation request queue.
- The new Capp-backend webhook ingress and its annotation write are specified and implemented in Phase 6; webhook senders supply the required output tag, and Phase 5 defines only the operator behavior after the tag annotation is written.

### T04 — Report source and output failures through BuildRun

**Outcome:** Avoid separate Git and registry preflight calls; let the actual build operation determine source and output access.

- Depends on: T02
- Docs: [Build failure handling](lld.md#build-failure-handling)

**Done when:**

- Reconciliation does not contact Git solely to validate source access or revision.
- Clone, authentication, revision, and registry push errors are reported through BuildRun status.
- Registry output access remains unverified before a build; the actual push result determines success.
