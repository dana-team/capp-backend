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

**Outcome:** Disable build-on-spec-change behavior and process explicit requests from the bounded ImageBuild request annotation without losing pending requests.

- Depends on: T01
- Docs: [Build request contract](lld.md#build-request-contract)

**Done when:**

- ImageBuild spec changes alone do not create a BuildRun.
- On-demand annotation requests use the configured source and inputs and require a requested tag.
- The operator durably accepts each annotated request into its processing queue before removing it from the request annotation; duplicates do not create duplicate builds.
- Requests received during a build remain pending with their accepted inputs and tag.
- Successful builds record the published reference and digest when available; failures preserve the last successful observation.

### T03 — Preserve webhook-triggered builds

**Outcome:** Preserve the operator's provider HTTP handler and align it with the shared ImageBuild request annotation consumed by the controller.

- Depends on: T01
- Docs: [Build request contract](lld.md#build-request-contract)

**Done when:**

- A webhook request builds its supplied source revision using the output tag derived by the Capp backend from the full commit SHA and stored with the request.
- Capp-backend appends each event through conflict-safe annotation updates and acknowledges it only after durable recording; pending events are not overwritten.
- The operator transfers annotation requests into its durable queue, deduplicates them, builds each event's commit SHA, and uses its derived output tag.
- The operator handler keeps provider parsing and authentication, then appends authenticated events to the shared request annotation; the controller transfers them into its durable queue.
- Queue capacity and deduplication follow the Phase 6 webhook ingress contract.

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
