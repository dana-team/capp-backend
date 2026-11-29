# Container App Operator image updater tasks

**Goal:** Add the Phase 1 Capp registry-tracking capability as a validated public API that resolves a configured image to a digest and lets the existing rollout controller deploy it. The tasks keep configuration, registry selection, and reconciliation wiring independently reviewable.

**Delivery phase:** [Image builder integration delivery plan](../plan.md) — 1: Container App Operator image updater

## Tasks

### T01 — Define and validate registry-tracking configuration

**Problem:** Capps and the singleton CappConfig cannot yet express the tracked container, registry credentials, selection policy, polling interval, or registry-observation status required by Phase 1.

**Outcome:** The API schema accepts documented, admission-validated, mutually exclusive static- or tracked-image configuration and defines its status fields; automatic registry resolution, status observations, and deployment still depend on [T03](#t03-reconcile-tracked-images-and-report-observation-status).

- Docs: [Capp image-update contract](lld.md#capp-image-update-contract), [Platform polling configuration](lld.md#platform-polling-configuration), [Reconciliation and status](lld.md#reconciliation-and-status)

**Implementation:**

- Add the API types and kubebuilder markers, preserving the distinction between omitted and empty user values; use CRD defaulting to persist the effective five-minute polling interval for users and tools.
- Extend the existing admission path for cross-field selection, named-container validation, mutually exclusive static- and tracked-image modes, and a repository with an explicit registry host but no tag or digest, preventing ambiguous external-registry access; model the credential as a same-namespace name-only reference without an ownership-label restriction, preserving Secret isolation and user credential ownership; defer Secret availability and shape, registry access, and post-admission Secret changes to reconciliation.
- Regenerate deepcopy and CRD artifacts, propagate them to the Helm chart, and add user-guide coverage.

**Done when:**

- `Capp.spec.imageUpdate`, `Capp.status.imageUpdate`, and `CappConfig.spec.imageUpdate.pollInterval` represent the LLD contract, including the five-minute default and one-minute lower bound.
- Omitting `spec.imageUpdate` preserves existing Capp behavior and omits image-update status and conditions, keeping tracking opt-in and backward-compatible.
- `credentialsSecretRef` is used only for registry discovery; workload image pulls continue to use explicitly configured `imagePullSecrets` or the ServiceAccount, avoiding implicit credential injection.
- `status.imageUpdate.resolvedDigest` stores only the immutable digest; `spec.imageUpdate.repository` supplies the repository, avoiding duplicated references.
- A newly configured tracked Capp reports `ImageUpdateResolved=Unknown` with reason `Pending` until its first registry observation completes, distinguishing an unchecked configuration from success or failure.
- `ImageUpdateResolved` does not contribute to `Ready`, preserving `Ready` as a workload-capability summary rather than a registry-observation result.
- Credential failure messages name the referenced Secret when useful for remediation, but never expose its data or registry authentication details.
- A Secret with an invalid type or missing `.dockerconfigjson` key reports `CredentialInvalid`, distinguishing it from a missing Secret.
- A Docker configuration with no credential matching the configured registry host reports `CredentialInvalid`; `RegistryUnauthorized` means the registry rejected an applicable credential.
- `semver.prefix` is a literal, case-sensitive leading string, avoiding pattern-matching ambiguity during tag selection.
- Exact-tag tracking accepts any valid OCI tag, including mutable release channels such as `stable`, `latest`, and `main`.
- Admission accepts standard repositories with an explicit registry host, optional port, and nested paths. It rejects an empty `imageUpdate.containerName`, a `containerName` absent from the template, an image set on the tracked container, an image missing from any non-tracked container, a repository without an explicit registry host or with a tag or digest, an empty credential reference, and every invalid `tag`/`semver` combination.
- Admission accepts atomic static-to-tracked and tracked-to-static transitions and rejects any dual static/tracked image declaration for the tracked container.
- Generated CRDs, Helm CRDs, and the user guide describe the supported configuration, its credential boundary, and the separate registry-observation versus rollout conditions.

### T02 — Resolve a selected registry image deterministically

**Problem:** The operator has no isolated component that can authenticate with a supplied pull secret, select either an exact tag or highest matching SemVer tag, and resolve that tag to an immutable digest.

**Outcome:** A tested registry resolver returns a selected tag and digest or the LLD-defined non-sensitive failure category; deployment and status persistence still depend on [T03](#t03-reconcile-tracked-images-and-report-observation-status).

- Depends on: T01
- Docs: [Capp image-update contract](lld.md#capp-image-update-contract), [Reconciliation and status](lld.md#reconciliation-and-status)

**Implementation:**

- Reuse available registry, SemVer, and standard-library parsing dependencies where they meet the contract; do not reimplement established behavior such as URL parsing or normalization, and keep registry transport behind a narrow testable interface.
- Convert Docker configuration JSON only into transport credentials and return stable, non-sensitive outcomes that map to the required status reasons.
- Treat `semver.prefix` as a case-sensitive eligibility filter before removing it for SemVer evaluation, so the configured tag namespace is selected deliberately.
- Use `Masterminds/semver` constraint semantics for prereleases, so prereleases are eligible only when the configured range explicitly permits them.
- Select exactly one highest matching SemVer tag; when multiple eligible tags normalize to that version, use a deterministic lexical tie-breaker on the original tag, so registry tag-list order cannot change the selected image. Return `NoMatchingTag` when no tag is eligible.
- Resolve a multi-platform tag to its top-level OCI image-index digest rather than a platform-specific child manifest, preserving immutable references while allowing the workload runtime to select its matching architecture.
- Match Docker configuration `auths` entries to the configured registry by exact normalized host and port, allowing only a scheme and trailing `/v1/` path to be stripped. Do not treat different hosts as aliases, so credentials are never sent to another registry.
- Support inline Docker credentials expressed as `auth`, `username`/`password`, or `identitytoken`; reject `credsStore` and `credHelpers`, because a controller cannot safely run a client-side credential-helper binary from a Secret.
- When a matching credential entry contains multiple supported fields, pass it unchanged to the registry library and use that library's authentication precedence, including its identity-token flow, rather than introducing operator-specific precedence.
- Classify a missing selected-tag manifest as `ManifestNotFound` and a missing or empty SemVer tag listing as `NoMatchingTag`; classify other non-auth registry failures, including TLS, DNS, timeout, and 5xx errors, as `RegistryUnavailable`.
- Use HTTPS only for production registry access; tests use the transport interface or a TLS registry with a test CA, avoiding a plaintext HTTP or insecure-registry API that could expose credentials.
- Validate credentials only for the configured registry’s matching `auths` entry. Ignore malformed entries for unrelated registries, but report `CredentialInvalid` for a malformed matching entry.
- If multiple `auths` entries normalize to the configured registry and contain different credentials, report `CredentialInvalid` rather than choosing one, preserving a single deterministic credential selection.
- Fetch every registry tag-list page before SemVer selection, so the highest eligible tag is not missed because of pagination order or page boundaries.
- Bound each complete registry observation, including tag listing and manifest resolution, to 30 seconds; classify a timeout as `RegistryUnavailable`, preventing an unresponsive registry from indefinitely blocking reconciliation.
- Do not impose a separate tag or page-count limit; inspect all pages until the complete-observation deadline, so a large repository cannot silently omit the highest matching version.
- Return typed stable failure categories with sanitized messages for status mapping; keep raw registry, transport, and authentication errors internal to safe diagnostics so Secret data and authentication details cannot enter status or ordinary error paths.
- Permit the standard HTTPS Docker Registry v2 bearer-token exchange with the challenged token-service URL, while sending manifest and tag-list requests only to the configured registry host and never forwarding credentials through arbitrary redirects.
- Parse candidate SemVer tags with the selected library's supported normalization after prefix removal, so shorthand tags such as `1.2` normalize to `1.2.0` and can advance through later versions such as `1.3` and `1.4` within the configured range.
- When `semver.prefix` is omitted, do not implicitly accept another prefix such as `v`; users configure the literal prefix explicitly to select that tag namespace.
- Return the original selected registry tag, not its normalized comparison version, so status identifies the actionable tag actually resolved.
- Resolve any registry manifest digest without validating workload compatibility, leaving image-pull and startup failures to the existing rollout path and keeping the resolver limited to immutable reference resolution.
- Resolve the selected tag's descriptor with `HEAD` and fall back to `GET` only when `HEAD` is unsupported, retaining compatibility with registries that reject metadata-only lookups within the same observation deadline.
- Propagate caller cancellation without classifying it as a registry failure, so an interrupted reconciliation does not create a false observation status or overwrite the prior result.
- Return only the registry library's validated immutable descriptor digest; treat a successful response without a valid digest as `RegistryUnavailable` rather than constructing a digest locally.
- Classify registry rate limiting (`429 Too Many Requests`) as `RegistryUnavailable` without resolver-level waiting or retries, leaving the controller's standard rate-limited requeue behavior to T03.
- Map `401 Unauthorized` and `403 Forbidden` from the registry or its approved bearer-token service to `RegistryUnauthorized` when a matching credential was supplied, distinguishing registry rejection from an unusable credential Secret.

**Done when:**

- The resolver accepts only the configured same-namespace `kubernetes.io/dockerconfigjson` Secret, lists tags when SemVer selection is configured, and resolves the selected tag to a digest.
- Exact tags and SemVer ranges, optional prefixes, invalid tags, prerelease handling, and tag-or-digest changes follow the LLD selection rules.
- Missing or malformed credentials, authorization, registry availability, empty selection, and missing manifests are classified without returning or logging credential data.

### T03 — Reconcile tracked images and report observation status

**Problem:** A configured Capp is not polled, its selected digest cannot update only the intended workload container, and registry observations are not recorded separately from rollout results.

**Outcome:** The Capp controller polls and reacts to relevant configuration changes, overlays `<repository>@<digest>` only in the configured container of its derived Knative Service template, and persists registry-observation status while the Git-owned Capp spec and existing rollout ownership remain unchanged.

- Depends on: T01, T02
- Docs: [Reconciliation and status](lld.md#reconciliation-and-status), [Platform polling configuration contract](lld.md#platform-polling-configuration-contract)

**Implementation:**

- Reuse the CappConfig watch and add targeted credential-Secret event mapping so only affected Capps requeue; adjust RBAC only for discovery reads.
- Extend the Helm chart to mount a platform-supplied registry CA ConfigMap into the controller and configure registry HTTPS requests to trust that bundle; do not create or validate the trust material.
- Resolve before overlaying the digest in the Capp configuration copied into the Knative Service, never mutating the user-owned Capp spec, and persist observations separately from `Available` and `RolloutSucceeded`.
- Keep `ImageUpdateResolved=True` after a successful digest resolution even when the later rollout cannot pull or start the image, separating completed discovery from rollout ownership.
- Wait for the normal poll after `NoMatchingTag`, a valid steady state; return transient registry failures through the controller's existing rate-limited requeue rather than introducing a feature-specific retry policy.
- Keep `status.imageUpdate` authoritative; emit de-duplicated Kubernetes Events only when a resolved digest changes or the resolution state transitions, avoiding per-poll Event noise.
- When a credential change resolves to the existing digest, refresh `lastObservedTime` and preserve a successful resolution condition without creating a revision, avoiding rollout churn.
- Use stable, normalized status messages for registry failures; log sanitized client and TLS diagnostics for troubleshooting without exposing Secret data.

**Done when:**

- Tracking Capps reconcile on configuration changes, referenced credential changes, and the configured interval; changing `CappConfig` immediately requeues tracked Capps and applies the new interval without an operator restart, so a shorter interval does not wait for the prior schedule.
- Disabled Capps continue resolving their configured image without creating a workload, so enabling later uses the current resolved digest.
- Changing image-update configuration clears its prior selected tag and digest and sets `ImageUpdateResolved=Unknown` with reason `Pending`, preventing observations for the old source from appearing current.
- Each completed registry attempt updates `lastObservedTime`, including a failure, so status distinguishes a current failure from a stale controller.
- A changed selected tag or digest updates only the named container and produces the existing rollout path; an unchanged digest produces no workload update or revision.
- Adding `spec.imageUpdate` removes the tracked container's static image as part of the same Capp update; retain its existing derived workload image until a new digest resolves. A newly tracked Capp without an existing workload does not deploy until resolution succeeds.
- Removing `spec.imageUpdate` with a static image for the formerly tracked container in the same update stops the overlay and switches that container to static-image mode.
- Removing `spec.imageUpdate` clears `status.imageUpdate` and `ImageUpdateResolved`, which apply only while tracking is configured, avoiding stale observations.
- `ImageUpdateResolved` records successful tag/digest observations and the defined retryable failures without changing the existing image; a rollout failure retains the last resolved tag and digest.
- Image resolution changes only the derived Knative Service and Capp status, so GitOps reconciliation of the Capp cannot overwrite the selected digest or report drift.
- The Helm chart can mount the platform-provided registry CA bundle into the controller, and registry HTTPS requests trust that bundle without the operator provisioning or validating it.
- Unit and integration coverage exercises exact-tag changes, SemVer selection, unchanged digests, multi-container targeting, credentials and selection failures, and a rollout that cannot pull the updated image.

