# Container App Operator image updater architecture

## Goal and scope

Enable a Capp to track either a user-configured exact tag or the preferred tag from a semver range, then deploy its immutable resolved digest.

**References:** [delivery plan](../plan.md) — Phase 1, *Container App Operator image updater*; [requirements](../requirements.md); [registry-tracking research](../research.md#requirements-and-design-follow-up)

## Architecture

### Components

| Component | Responsibility | Boundary |
|-----------|----------------|----------|
| Capp custom resource | Persists either a static image or registry reference, tag-discovery policy, credential reference, and tracking status. | Git- and user-owned desired state plus observable state. |
| Container App Operator | Polls the registry, selects and resolves an image, renders the Capp workload image, and records outcomes. | Reconciles Capps in its cluster without mutating the Capp spec. |
| Registry | Supplies tags and manifests through user-supplied credentials and platform-provided trust. | Image distribution boundary. |
| Existing Capp rollout controller | Creates and progresses the revision for the updated image. | Owns rollout and rollback behavior. |

### Main flow

1. A user configures either a static container image or a registry reference, credential reference, and either an exact tag or a semver range with an optional tag prefix on a Capp.
2. The operator polls the registry when the tracked image source or credential changes and on its scheduled interval; unrelated reconciliations reuse a fresh observation.
3. The operator uses the exact tag, or filters tags by prefix and selects the highest tag matching the semver range, then resolves the selected tag to an immutable digest.
4. The operator derives the Capp workload template from its configuration, overlaying the selected digest only when the selected tag or resolved digest differs from the last deployed result; it does not mutate the Capp spec.
5. Existing Capp rollout behavior creates and progresses the resulting revision.
6. The operator reports discovery, resolution, and rollout state separately in Capp status.

## Key decisions

### Support exact-tag and semver discovery

Users choose one discovery policy. Exact-tag tracking follows a tag such as `stable`, `latest`, or `main`. Semver discovery selects the highest tag matching a configured range and optional prefix such as `v`. Both policies resolve the selected tag to a digest before deployment.

### Poll and detect both tag and digest changes

Polling is the initial discovery mechanism. Each poll selects a tag and resolves it to a digest. A new revision is requested when the selected tag changes or when the selected tag resolves to a different digest; the latter detects a re-published mutable tag.

**Tradeoff:** New images are discovered at the polling interval and increase registry traffic. Webhooks can later accelerate discovery without changing selection or deployment semantics.

### Deploy only digest-pinned images

The configured discovery policy expresses user intent; the operator overlays the selected tag's resolved digest into the derived workload template. Status records the selected tag, resolved digest, and last observation time.

### Use mutually exclusive static and tracked image modes

For a tracked container, `spec.imageUpdate` is the sole image-selection intent and the container has no static `image`. Without tracking, the container has a user-owned static `image`. The operator overlays the resolved digest only while deriving the Knative Service template and never writes it back to the Capp spec. Switching modes is an atomic Capp update. Removing tracking therefore supplies a static `image` in that update; adding tracking removes it. This avoids a stale secondary image declaration and lets GitOps retain ownership of the Capp spec.

### Preserve existing rollout ownership

The updater changes only the derived workload image. Existing Capp revision, traffic, readiness, and rollback behavior decides whether that image becomes serving. Status keeps registry observation and rollout outcomes distinct.

## Failure and security boundaries

On registry, trust, credential, tag-selection, or manifest-resolution failure, the operator leaves the previously deployed derived image unchanged and records a non-sensitive reason for retry. A newly tracked Capp with no previous workload remains undeployed until resolution succeeds. It reads only the configured user-supplied credential reference and must not expose secret data in the Capp spec, status, events, or logs. Platform-provided registry infrastructure and trust remain prerequisites, not operator-managed resources.

## Assumptions

- The registry can list tags and resolve each selected tag to an immutable digest.
- Existing Capp rollout behavior accepts a digest-pinned image reference.
- This is proposed architecture only; no Phase 1 implementation or validation is established.
