# Image Builder Operator rebuild tag architecture

## Goal and scope

Enable ImageBuild to publish ordinary builds to a configured image tag and release builds to distinct tags supplied by Git release events or explicit rebuild requests. Capp's existing SemVer image tracker can discover release tags. This phase changes Image Builder Operator publishing behavior; it does not change Container App Operator image-updater behavior.

**References:** [delivery plan](../plan.md) — Phase 5, *Image Builder Operator rebuild tags*; [requirements](../requirements.md); [research](../research.md); [Phase 1 HLD](../phase-1/hld.md#architecture); [Phase 1 image tracking contract](../phase-1/lld.md#image-update-configuration)

## Architecture

### Components

| Component | Responsibility | Boundary |
|-----------|----------------|----------|
| Git repository and GitHub or GitLab webhook | Supplies branch commits and release tag refs. A release tag identifies the source commit and output tag. | Source version is authored and governed in Git; the provider webhook supplies the ref and commit SHA. |
| Image Builder Operator webhook handler | Authenticates push events, matches the configured repository and source policy, and records matching branch or tag events for reconciliation. | Does not infer release versions from branch names or invent version numbers. |
| ImageBuild controller and build strategy | Selects source revision and output tag from the build trigger, builds, and publishes to the configured image repository. | Owns build execution and publication; does not alter Capp configuration or rollout behavior. |
| Container App Operator image tracker | Discovers output tags by configured SemVer range and optional prefix, resolves a selected tag to a digest, and applies existing rollout behavior. | Remains unchanged; consumes published registry tags and does not know about Git webhooks or builds. |
| Container registry | Stores tagged image manifests and serves tags and digests to Capp clusters. | Cross-cluster artifact distribution boundary. |

### Output tag contract

`spec.output.image` identifies the image repository and the default tag for ordinary builds. It must include a valid tag; digest-only references are not writable build targets. Each build publishes exactly one output tag in that repository:

| Build trigger | Source revision | Output tag |
|---|---|---|
| Build-input spec change | Configured Git revision | Tag from `spec.output.image` |
| Matching branch push | Commit from the branch event | Tag from `spec.output.image` |
| Git release-tag push | Commit from the tag event | Git tag name |
| On-demand rebuild request | Configured Git revision | Requested tag, or the tag from `spec.output.image` when the request omits one |

A trigger-supplied tag selects the tag for that build; it never changes the configured default in the spec. If it differs from the configured tag, it publishes a separate image reference. If it is the same tag, it targets the same reference. For example, with `spec.output.image: registry.example.com/team/app:dev`, a branch build publishes `:dev`, a Git tag push for `v1.2.3` publishes `:v1.2.3`, and an on-demand request for `dev` explicitly rebuilds `:dev`.

Tags are registry pointers and may be mutable. Ordinary builds, release events, and on-demand rebuilds may target the same tag; whichever publish succeeds last determines what that tag resolves to. Registry policy may reject replacement, and the operator reports that as a build failure. The operator does not infer release policy from tag names or prevent reuse. The exact image produced by a successful build is recorded in status by its published reference and digest when available; deployments requiring a fixed artifact should use the digest.

### Main flow

1. The operator builds ordinary changes to the tag configured in `spec.output.image`.
2. A source author creates and pushes a Git release tag, for example `v1.2.3`. GitHub or GitLab sends the tag ref and target commit SHA.
3. The webhook handler authenticates the event, matches the configured repository, validates the tag, and records the event for reconciliation.
4. The controller builds the event commit and publishes it to the configured repository under `v1.2.3`.
5. Capp image trackers poll the registry, apply their SemVer prefix and range, resolve a selected tag to a digest, and use existing rollout behavior.

## Key decisions

### Use the trigger to select a release tag

Remove the output mode distinction. Branch and spec-change builds use the configured default tag; release webhooks use their Git tag; on-demand requests may name a tag or use the configured default. The tag is determined by the build trigger, not by a mode that changes webhook, reconciliation, and request behavior.

### Let trigger policy select the output tag

The configured output tag is the default for ordinary builds. A release event or explicit rebuild may select any valid tag, including the configured default. This keeps operator validation focused on writable image references and valid tag syntax; registry policy governs whether publishing over an existing tag is allowed. Users who require a release tag to remain fixed should enforce immutability in the registry or deploy by digest.

### Release immutability is a registry policy

The operator validates tags and records the resulting image but cannot guarantee registry-level immutability portably. Configure the registry to reject replacement of release tags. Where that is unavailable, repeated Git tag delivery or an on-demand rebuild can replace the image at that tag; document this limitation and use image digests for pinned deployments.

### Name webhook rebuilds by their trigger type

Rename the webhook rebuild mode from `OnCommit` to `OnPush`, and rename related API and status fields from `onCommit` to `onPush`. Both configured-branch pushes and Git release-tag pushes are push events. This is an intentional API change; existing `OnCommit` values are not preserved because the operator has not shipped to production users.

## Failure modes

- Duplicate webhook delivery for the same ref and commit must converge on one effective trigger while it is pending, building, or among the 100 most recently completed events. Distinct events remain queued in arrival order and are processed once each. Each ImageBuild accepts up to 100 pending events; a full queue rejects new events for provider retry, and retries remain safe if the webhook matched other ImageBuilds that already accepted it.
- A malformed, invalid, or non-container-compatible Git tag does not create a build.
- A registry may reject a publish because a release tag is immutable or credentials are insufficient. The build reports failure and must not claim that the tag was published.
- Where registry policy allows replacement, any build targeting a tag can move it to a different image. The successful build's digest is the stable identity of the produced artifact.
- Build or publication failures do not replace the last successful ImageBuild observation. Capp tracking continues to resolve available registry tags and retains existing rollout behavior.

## Assumptions

- GitHub and GitLab push webhooks are enabled and can reach the operator endpoint.
- The Image Builder Operator accepts authenticated branch and tag push events from both providers.
- Users configure an ordinary-build image tag in `spec.output.image` and manage release tag naming to fit the registry's container tag rules and Capp's SemVer range/prefix.
- Registry credentials permit publishing ordinary and release tags to the configured repository; registry immutability is configured independently where supported.
- Deployment namespaces can read the output registry, and Capp tracking is configured with a compatible SemVer range and prefix.
