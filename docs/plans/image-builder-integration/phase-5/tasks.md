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
- Requests accepted during a build remain pending with their captured inputs and tag; internal queue metadata and status are operator-owned.
- Successful builds record the published reference and digest when available; failures preserve the last successful observation.

### T03 — Preserve the existing operator webhook path

**Outcome:** Keep the existing provider HTTP handler and its trigger contract independent from the new tag-valued rebuild annotation.

- Depends on: T01
- Docs: [Build request contract](lld.md#build-request-contract)

**Done when:**

- Existing provider parsing, authentication, matching, trigger state, and build behavior remain unchanged.
- The existing operator webhook handler is not changed to write `build.dana.io/rebuild-request` and is not routed through the new annotation request queue.
- The new Capp-backend webhook ingress and its annotation write are specified and implemented in Phase 6; Phase 5 defines only the operator behavior after the tag annotation is written.

### T04 — Validate Git source access during reconciliation

**Outcome:** Detect Git source access and revision problems before a requested build starts, without triggering a build on configuration changes. Registry push preflight is deferred as described in the LLD.

- Depends on: T02
- Docs: [Reconciliation preflight](lld.md#reconciliation-preflight)

**Done when:**

- Relevant ImageBuild or Git credential changes trigger Git source access and revision checks, without creating a BuildRun.
- Git source readiness is reported separately; registry output readiness is `Unverified`.
- A failed Git check prevents a requested BuildRun and provides a useful failure reason.
- Git checks use available credentials, CA trust, and network path where possible.
- The requested BuildRun proceeds when registry access is unverified; the actual push result determines build success.
