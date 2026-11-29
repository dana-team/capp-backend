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
- Reject malformed or non-HTTPS bearer-token service URLs without contacting them and classify the challenge as `RegistryUnavailable`, preserving the HTTPS-only credential boundary.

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
- On a `CappConfig` update, list and requeue only Capps that currently configure `spec.imageUpdate`, applying the revised polling policy immediately without reconciling unrelated Capps.
- If the singleton `CappConfig` cannot be read, skip registry resolution and return that error through the existing rate-limited retry path; do not invent a fallback interval that could conceal a platform configuration failure.
- Grant the controller cluster-wide read/watch access to Secrets solely for registry discovery and referenced-Secret event mapping; it neither modifies Secrets nor injects registry credentials into workloads because Kubernetes RBAC cannot restrict a controller to dynamically referenced Secret names.
- On a transient Kubernetes API failure reading the referenced Secret, leave image-update status unchanged and return the API error for retry; only a confirmed `NotFound` result becomes a credential observation, preventing infrastructure failures from being misreported as registry outcomes.
- Extend the Helm chart to mount a platform-supplied registry CA ConfigMap into the controller and configure registry HTTPS requests to trust that bundle; do not create or validate the trust material.
- Resolve before overlaying the digest in the Capp configuration copied into the Knative Service, never mutating the user-owned Capp spec, and persist observations separately from `Available` and `RolloutSucceeded`.
- Keep `ImageUpdateResolved=True` after a successful digest resolution even when the later rollout cannot pull or start the image, separating completed discovery from rollout ownership.
- Wait for the normal poll after `NoMatchingTag`, a valid steady state; return transient registry failures through the controller's existing rate-limited requeue rather than introducing a feature-specific retry policy.
- Keep `status.imageUpdate` authoritative; emit de-duplicated Kubernetes Events only when a resolved digest changes or the resolution state transitions, avoiding per-poll Event noise.
- When a credential change resolves to the existing digest, refresh `lastObservedTime` and preserve a successful resolution condition without creating a revision, avoiding rollout churn.
- After a failed observation following a successful resolution, retain the prior selected tag and digest as the last known good result; use the condition and `lastObservedTime` to report the current failure without hiding the deployed image identity.
- Treat changes to `repository`, `containerName`, `credentialsSecretRef`, or tag-selection configuration as a new source observation: clear the prior selected tag and digest and set `ImageUpdateResolved=Unknown` with reason `Pending`; retain the observation when only `pollInterval` changes because scheduling does not change the image source.
- Clear `lastObservedTime` together with the selected tag and digest when a source-changing update enters `Pending`, because no completed attempt has yet observed the new source.
- Persist the `Unknown`/`Pending` status for a new source before beginning its registry request, then replace it with the completed outcome in the same reconciliation so prior results are never presented as observations of the new source.
- If the initial `Pending` status write fails, return that error and defer registry access until the new source state can be recorded.
- On a static-to-tracked transition, retain the target container's image from the existing derived Knative Service until resolution succeeds; do not apply the temporary empty static image from the Capp spec, which would create a spurious failed rollout without benefit.
- Make the platform-supplied registry CA bundle optional; when it is not configured, use the controller's system trust store so standard public-registry deployments require no additional trust material.
- Expose the optional registry CA bundle through Helm values for its operator-namespace ConfigMap name and data key; mount only that platform-supplied material, keeping trust ownership outside the operator.
- Require the optional registry CA ConfigMap name and data key to be configured together in Helm values, rejecting partial configuration because the trust bundle cannot be mounted unambiguously.
- When a registry CA ConfigMap name/key is configured, require that material to exist so the controller Pod fails visibly on a platform trust configuration error rather than silently falling back to system trust.
- Apply changes to the mounted registry CA bundle only after a controller restart; do not add ConfigMap watches or live TLS-client reload behavior in Phase 1 because the platform owns that shared trust material's rollout.
- Augment, rather than replace, the controller's system trust store with the configured registry CA bundle so private-registry trust does not break access to public registries.
- Index tracked Capps by their namespaced credential-Secret reference and use that index for Secret event mapping, so only Capps that consume the changed credential are requeued.
- Re-resolve on referenced Secret creation/deletion and updates to its type or `.dockerconfigjson` data, but ignore metadata-only updates because they cannot change registry authentication.
- When only the referenced Secret's credential data changes, retain the current selected tag, digest, and condition while re-resolving because the configured image source has not changed.
- When a tracked Capp is deleting, skip registry resolution, image-update status changes, and new poll scheduling; the existing controller lifecycle owns deletion.
- Snapshot the Capp generation and image-update source before registry access, then discard the result unless the latest Capp still matches that snapshot; this prevents an in-flight request for an old repository, selection rule, or credential reference from being applied or reported as current.
- Snapshot the referenced Secret resource version before registry access and discard the result if that version changes before persistence, ensuring observations never briefly report a superseded credential's outcome.
- Emit a de-duplicated `Normal` Event when resolution succeeds or its digest changes, and a `Warning` Event when the resolution state transitions to failure or its failure reason changes; leave repeated unchanged outcomes event-silent to prevent poll noise while surfacing a materially different remediation path.
- Deduplicate image-update Events by comparing the persisted prior `status.imageUpdate` condition and digest, rather than in-memory state, so deduplication remains correct across controller restarts.
- Persist the updated image-observation status before emitting its Event, so an Event never claims an outcome that failed to reach the Capp's recorded state.
- Use the same stable reason and sanitized message for an image-update Event as its persisted `ImageUpdateResolved` condition, keeping the two user-facing surfaces consistent.
- Attach image-update Events to the Capp, not the derived Knative Service, because registry observation belongs to the Capp API and its status.
- Treat Event emission as best-effort after status persistence; an Event-recording failure does not retry or alter the completed registry observation.
- Do not emit an Event for a source change entering `Unknown` with reason `Pending`; the Capp update provides the initiating audit trail, while Events begin with a completed observation outcome.
- Apply the same completed-observation status and Event rules to disabled tracked Capps; registry discovery remains useful for later enablement even though no workload is created or updated while disabled.
- When tracking is removed, clear only `status.imageUpdate` and `ImageUpdateResolved` without an image-update Event, preserving existing availability and rollout conditions because switching back to static mode is deliberate configuration cleanup rather than a completed registry observation.
- When a newly selected tag resolves to the existing digest, update `status.imageUpdate.selectedTag` but leave the derived Knative Service unchanged, creating no revision or Event because the immutable workload image has not changed.
- Set `ImageUpdateResolved.observedGeneration` to the current Capp generation on every completed observation, including a failure, so clients can determine that the condition reflects the latest desired configuration.
- Update `ImageUpdateResolved.lastTransitionTime` only when its status changes between `Unknown`, `True`, and `False`; do not reset it for a reason or message-only change, preserving standard Kubernetes condition semantics.
- Use conflict-retrying status patches that modify only `status.imageUpdate` and `ImageUpdateResolved`, preserving concurrent changes to existing rollout and availability status.
- Persist `ImageUpdateResolved=True` and the selected tag/digest after successful registry discovery even when the derived Knative Service update fails; return that application error for retry because observation and rollout application are independent outcomes.
- Persist a successful registry observation before applying its derived Knative Service template update, so an application error can retry independently without losing completed discovery state.
- Schedule the next normal poll one configured interval after the current observation completes, so slow registry calls do not trigger catch-up polling and every observation receives the full configured interval.
- Schedule Phase 1 normal polls at the exact configured interval, without per-Capp jitter or another undisclosed timing policy.
- Schedule `RequeueAfter=pollInterval` only while `spec.imageUpdate` remains configured; static Capps rely solely on the existing controller's reconciliation triggers.
- If `CappConfig.pollInterval` changes during an in-flight observation, use the latest interval when scheduling the next normal poll after that observation completes.
- Wait for the normal polling interval after `CredentialNotFound`, `CredentialInvalid`, `RegistryUnauthorized`, or `ManifestNotFound`, as with `NoMatchingTag`; reserve the existing rate-limited requeue for `RegistryUnavailable`, while Secret and Capp configuration changes still requeue immediately after remediation.
- Limit normalized status messages to safe configured identifiers: the repository, selected tag where relevant, and referenced Secret name for credential failures; exclude raw registry, TLS, HTTP, and token-service details.
- Use stable, normalized status messages for registry failures; log only whitelisted structured diagnostics—Capp identity, registry host, operation, failure category, safe HTTP status, transport cause, TLS issue/server name, and credential issue/Secret name where applicable—without raw errors, URLs/query strings, headers, bodies, Docker config data, passwords, or tokens.

**Done when:**

- Tracking Capps reconcile on configuration changes, referenced credential changes, and the configured interval; changing `CappConfig` immediately requeues tracked Capps and applies the new interval without an operator restart, so a shorter interval does not wait for the prior schedule.
- Disabled Capps continue resolving their configured image without creating a workload, so enabling later uses the current resolved digest.
- Changing image-update configuration clears its prior selected tag and digest and sets `ImageUpdateResolved=Unknown` with reason `Pending`, preventing observations for the old source from appearing current.
- Each completed registry attempt updates `lastObservedTime`, including a failure, so status distinguishes a current failure from a stale controller.
- A changed digest updates only the named container and produces the existing rollout path; a changed selected tag with the same digest updates status only, producing no workload update or revision.
- Adding `spec.imageUpdate` removes the tracked container's static image as part of the same Capp update; retain its existing derived workload image until a new digest resolves. A newly tracked Capp without an existing workload does not deploy until resolution succeeds.
- Removing `spec.imageUpdate` with a static image for the formerly tracked container in the same update stops the overlay and switches that container to static-image mode.
- Removing `spec.imageUpdate` clears `status.imageUpdate` and `ImageUpdateResolved`, which apply only while tracking is configured, avoiding stale observations.
- `ImageUpdateResolved` records successful tag/digest observations and the defined retryable failures without changing the existing image; a rollout failure retains the last resolved tag and digest.
- Image resolution changes only the derived Knative Service and Capp status, so GitOps reconciliation of the Capp cannot overwrite the selected digest or report drift.
- The Helm chart can mount the platform-provided registry CA bundle into the controller, and registry HTTPS requests trust that bundle without the operator provisioning or validating it.
- Unit and integration coverage exercises exact-tag changes, SemVer selection, unchanged digests, multi-container targeting, credentials and selection failures, and a rollout that cannot pull the updated image.

