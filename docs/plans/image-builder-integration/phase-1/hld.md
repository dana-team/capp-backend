# Container App Operator image updater architecture

## Goal and scope

Enable a Capp to track either a user-configured exact tag or the preferred tag from a semver range, then deploy its immutable resolved digest.

**References:** [delivery plan](../plan.md) — Phase 1, *Container App Operator image updater*; [requirements](../requirements.md); [registry-tracking research](../research.md#requirements-and-design-follow-up)

## Architecture

### Components

| Component | Responsibility | Boundary |
|-----------|----------------|----------|
| Capp custom resource | Persists registry reference, tag-discovery policy, credential reference, and tracking status. | Durable user intent and observable state. |
| Container App Operator | Polls the registry, selects and resolves an image, updates the Capp workload image, and records outcomes. | Reconciles Capps in its cluster. |
| Registry | Supplies tags and manifests through user-supplied credentials and platform-provided trust. | Image distribution boundary. |
| Existing Capp rollout controller | Creates and progresses the revision for the updated image. | Owns rollout and rollback behavior. |

### Main flow

1. A user configures a registry reference, credential reference, and either an exact tag or a semver range with an optional tag prefix on a Capp.
2. The operator polls the registry on configuration changes and its scheduled interval.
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

### Preserve declarative fallback image intent

The image in the Capp configuration remains user-owned fallback intent. While image tracking is configured, the operator overlays the resolved digest only while deriving the Knative Service template and never writes it back to the Capp spec. Removing image tracking stops that overlay and uses the fallback image again. A user who wants to retain the last resolved image updates the fallback image to that digest in the same Capp update that removes tracking.

### Preserve existing rollout ownership

The updater only changes the desired image. Existing Capp revision, traffic, readiness, and rollback behavior decides whether that image becomes serving. Status keeps registry observation and rollout outcomes distinct.

## Failure and security boundaries

On registry, trust, credential, tag-selection, or manifest-resolution failure, the operator leaves the previously deployed digest unchanged and records a non-sensitive reason for retry. It reads only the configured user-supplied credential reference and must not expose secret data in the Capp spec, status, events, or logs. Platform-provided registry infrastructure and trust remain prerequisites, not operator-managed resources.

## Assumptions

- The registry can list tags and resolve each selected tag to an immutable digest.
- Existing Capp rollout behavior accepts a digest-pinned image reference.
- This is proposed architecture only; no Phase 1 implementation or validation is established.
