# Image Builder Operator rebuild tag architecture

## Goal and scope

Enable the Image Builder Operator to publish each Git-tagged source release under a distinct output image tag that the existing Capp SemVer image tracker can discover. Builds can be triggered by Git webhooks or authorized user requests, with publication governed by the ImageBuild output mode. This phase changes Image Builder Operator publishing behavior; it does not change Container App Operator image-updater behavior.

**References:** [delivery plan](../plan.md) — Phase 5, *Image Builder Operator rebuild tags*; [requirements](../requirements.md); [research](../research.md); [Phase 1 HLD](../phase-1/hld.md#architecture); [Phase 1 image tracking contract](../phase-1/lld.md#image-update-configuration)

## Architecture

### Components

| Component | Responsibility | Boundary |
|-----------|----------------|----------|
| Git repository and GitHub or GitLab webhook | Supplies versioned source revisions. A pushed SemVer tag identifies the source commit and triggers one release build. | Source version is authored and governed in Git; the provider-specific webhook provides the tag ref and commit SHA. |
| Image Builder Operator webhook handler | Accepts tag push events for the configured repository, matches the configured source, and records the tagged ref and commit for reconciliation. | Does not infer a SemVer version from a branch name or invent version numbers. |
| ImageBuild controller and build strategy | Builds the source commit selected by the Git tag and publishes the image to the configured repository using the tag name. | Owns build execution and publication; does not alter Capp configuration or rollout behavior. |
| Container App Operator image tracker | Discovers the new output tag by the configured SemVer range and optional prefix, resolves it to a digest, and applies existing rollout behavior. | Remains unchanged; consumes published registry tags and does not know about Git webhooks or builds. |
| Container registry | Stores each versioned build as a distinct tag and serves tags and manifests to Capp clusters. | Cross-cluster artifact distribution boundary. |

### Main flow

1. A source author commits a release change and creates a SemVer Git tag, for example `v1.2.3`.
2. The author pushes that tag to the configured repository. GitHub sends a `push` event and GitLab sends a `Tag Push Hook`; each payload contains `ref: refs/tags/v1.2.3` and the target commit SHA.
3. The Image Builder Operator authenticates the event, matches its repository and configured source revision policy, and schedules a build for the commit identified by the tag.
4. The build strategy publishes the successful image to the configured output repository with tag `v1.2.3`, preserving earlier version tags.
5. Each Capp image tracker polls the registry, applies its SemVer prefix and range, resolves the selected tag to a digest, and delegates deployment to existing Capp rollout behavior.

## Key decisions

### Use Git SemVer tags as release identity

The Git tag is the version source of truth. The operator uses its name as the output image tag and the referenced commit as build input. One tag push therefore represents one release build and one immutable-by-convention version name, without requiring a separate branch push or an operator-maintained version counter.

**Tradeoff:** Rebuilding or moving an existing Git tag targets the same output tag and can replace its contents. Release tags must be governed as immutable, or the system must separately define how retagging is handled.

### Publish distinct output tags per source release

Each distinct Git SemVer tag maps to its matching output tag in the configured repository. This keeps previous release tags available so Capp SemVer tracking can discover and select the highest compatible version. The Container App Operator remains unchanged.

### Keep branch push behavior separate

Branch pushes identify commits but do not provide a SemVer release version. This release-tag flow does not assign SemVer versions to ordinary branch builds. Any branch-build output policy must remain separately defined and must not overwrite release tags.

### Name webhook rebuilds by their trigger type

The ImageBuild Operator currently calls its webhook rebuild mode `OnCommit`, but its webhook receives Git push events and Phase 5 uses both branch refs and tag refs. Rename the mode to `OnPush` as part of this phase and use output mode to select accepted refs: Configured accepts the configured branch, while Versioned accepts tag pushes. On-demand requests remain a separate trigger. This is an intentional API change; existing `OnCommit` values are not preserved because the operator has not shipped to production users.

## Failure modes

- Duplicate webhook delivery for the same tag and commit must not create conflicting output identities; it should converge on the same tag and source revision.
- A tag push that retargets an existing version can replace the image behind that tag unless the operator or registry rejects it. The release policy should treat published Git tags as immutable.
- Build, registry credential, or publication failures remain ImageBuild observations. Capp tracking continues to resolve the last successfully published matching tag and retains existing rollout behavior.

## Assumptions

- GitHub and GitLab tag push events are enabled and can reach the operator webhook endpoint.
- The Image Builder Operator will be extended to accept tag push events from both providers; current repository behavior accepts provider push events but matches branch refs only.
- The Image Builder Operator API will rename `OnCommit` rebuild configuration and related webhook-trigger state to `OnPush`; no `OnCommit` compatibility alias is required.
- Users manage release tag naming and ensure tags intended for Capp SemVer tracking follow the configured SemVer range and prefix.
- Capp image tracking is configured with a compatible SemVer range and prefix, and the deployment namespaces can read the output registry.
- A source tag is the release boundary: one tag maps to one output tag; each new release requires a new Git tag.
