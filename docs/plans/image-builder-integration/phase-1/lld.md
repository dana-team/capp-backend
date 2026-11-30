# Container App Operator image updater contracts

## Goal and scope

Define the Phase 1 Capp and CappConfig contracts for polling one tracked container, selecting an image tag, and deploying its resolved digest. Multi-container tracking is out of scope.

**Delivery phase:** [Image builder integration delivery plan](../plan.md) — 1: Container App Operator image updater

**Architecture:** [Phase 1 HLD](hld.md#architecture)


## Deliverables

### Capp image-update contract

Add an optional `spec.imageUpdate` object. Its presence enables tracked-image mode for exactly one named container; omitting it preserves static-image mode.

#### Capp image-update contract

| Field | Contract |
|-------|----------|
| `containerName` | Required. Names one container in `spec.configurationSpec.template.spec.containers`. |
| `repository` | Required registry repository, without a tag or digest. |
| `credentialsSecretRef` | Required same-namespace reference to a user-supplied `kubernetes.io/dockerconfigjson` Secret for registry discovery. |
| `tag` | Optional exact tag, such as `stable`. Mutually exclusive with `semver`. |
| `semver.range` | Optional `Masterminds/semver` constraint. Mutually exclusive with `tag`; selects the highest matching registry tag. |
| `semver.prefix` | Optional prefix removed before SemVer evaluation, such as `v`. |

Exactly one of `tag` or `semver` is required. An exact tag is resolved on every poll; a SemVer constraint supports comparators, `~`, `^`, and wildcards. It excludes tags that do not parse after prefix removal and prereleases unless the constraint explicitly includes one. The operator overlays `<repository>@<digest>` only for `containerName` while deriving the Knative Service template; it does not write the resolved image to the Capp spec.

Static and tracked image modes are mutually exclusive for the tracked container. Without `spec.imageUpdate`, every container requires a user-owned `image`. With `spec.imageUpdate`, its `containerName` must name a container with no `image`; every other container still requires one. `credentialsSecretRef` is not injected into the workload. Image pulling relies on the existing `imagePullSecrets` or default ServiceAccount configuration. Switching modes is an atomic Capp update: adding `spec.imageUpdate` removes the target container's `image`, and removing `spec.imageUpdate` adds a static `image`. A Capp with no matching named container, an image set for the tracked container, a missing image for another container, or invalid selection fields is rejected at admission.

#### Capp image-update acceptance cases

- An exact tag rolls out a new revision when its resolved digest changes.
- A SemVer range selects the highest matching tag; a changed selected tag updates status, while only a changed digest rolls out a new revision.
- An unchanged resolved digest creates no revision.
- A Capp with multiple containers updates only the configured `containerName`.
- A registry lookup can succeed while the existing workload pull configuration makes the rollout fail.
- An untracked Capp uses its configured image.
- A tracked Capp has no configured image for its tracked container, and removing tracking with a static image in the same update switches that container to static-image mode.

### Platform polling configuration

Add `spec.imageUpdate.pollInterval` to the singleton `CappConfig`. It is the sole polling interval for all tracked Capps in the cluster; Capps cannot override it. CRD validation requires at least one minute, and the field defaults to five minutes when omitted for compatibility with existing `CappConfig` objects.

#### Platform polling configuration contract

The operator watches `CappConfig` updates and requeues every Capp so all shared configuration changes take effect without restart. Tracked Capps apply an updated polling interval on that reconciliation. It reads the existing singleton through `GetCappConfig`; no new configuration resource is introduced.

#### Platform polling configuration acceptance cases

- An omitted interval uses the five-minute default.
- An interval below one minute is rejected at admission.
- Changing the interval changes the next scheduled reconciliation for tracked Capps.

### Reconciliation and status

On a tracked image-source or credential change and each poll, the operator reads the referenced Secret, discovers the selected tag, resolves its manifest digest, and compares `<repository>@<digest>` with the named container's effective derived image. Unrelated reconciliations reuse an observation while its source, credential Secret resource version, and polling interval remain current. A mismatch updates that container in the derived Knative Service template; a match does not create a revision. Registry, trust, credential, selection, and resolution failures leave the Capp spec and existing workload image unchanged and schedule a retry. A newly tracked Capp without an existing workload is not deployed until resolution succeeds.

#### Reconciliation and status contract

Add `status.imageUpdate` with `selectedTag`, `resolvedDigest`, `lastObservedTime`, `observedSecretResourceVersion`, and `conditions`. Its `ImageUpdateResolved` condition is `True` with reason `Resolved` after a successful lookup; it is `False` with one of `CredentialNotFound`, `CredentialInvalid`, `RegistryUnauthorized`, `RegistryUnavailable`, `NoMatchingTag`, or `ManifestNotFound` otherwise. Messages must not contain Secret data.

`CredentialInvalid` covers a Secret with the wrong type, missing `.dockerconfigjson` key, invalid Docker configuration, or no credential matching the configured registry host. `RegistryUnauthorized` means the registry rejected an applicable credential.

Existing Capp `Available` and `RolloutSucceeded` conditions remain the deployment outcome; `ImageUpdateResolved` reports registry observation only. The operator records a selected tag and digest after successful resolution even when the subsequent rollout is unhealthy.

#### Reconciliation and status acceptance cases

- Missing, malformed, or unauthorized credentials report the corresponding condition reason without changing the workload image.
- No SemVer candidate reports `NoMatchingTag` without changing the workload image.
- A resolved digest is recorded before the existing rollout controller reports the new revision outcome.
- A rollout failure does not erase the resolved tag or digest.
- A static-to-tracked transition that cannot resolve an image preserves the existing workload image without adding a second image declaration to the Capp spec.
- A GitOps reconciliation of the Capp does not drift after image resolution because the operator changes only the derived Knative Service and status.

## Assumptions

- The registry supports tag listing and manifest resolution by tag.
- Existing Capp rollout behavior creates a revision when the named container image changes.
