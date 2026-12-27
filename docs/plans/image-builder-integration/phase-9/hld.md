# Disconnected build release artifacts architecture

## Goal and scope

Deliver a compatible, pinned set of artifacts for disconnected AMD64 builds with a Buildfile or with buildpacks for Python, Go, JavaScript, C#, and Java. The release carries the build dependencies and the information needed to place them in platform-managed infrastructure. Application source, application-specific dependencies and Buildfiles remain the user's responsibility; provisioning infrastructure, credentials, and trust remains outside this design.

**References:** [delivery plan](../plan.md#plan-phases) — Phase 9, *Disconnected build release artifacts*; [requirements](../requirements.md); [research](../research.md#findings); [backend platform boundary](../phase-6/hld.md#architecture)

## Architecture

### Components

| Component | Responsibility | Boundary |
|-----------|----------------|----------|
| Release inventory | Defines one compatible release set, its AMD64 runtime coverage, immutable artifact identities, and destination mappings. | Describes the complete build dependency set; it contains no credentials or environment-specific secrets. |
| Disconnected bundle collector | Collects the pinned release set and produces a standalone transferable ZIP with its inventory. | Runs in a connected environment independently of the existing `capp-tools` release collector; it does not configure the disconnected platform. |
| Build execution artifacts | Provide the OpenShift Builds Operator and Image Builder Operator artifacts, build strategies and their helper images, and buildpack builder and run images. | The platform installs or mirrors these artifacts; ImageBuild and Shipwright execute builds. |
| Runtime dependency artifacts | Provide the runtime archives and other buildpack dependencies for the declared AMD64 language versions. | The platform imports them into its runtime mirror; application package dependencies remain available through platform-managed sources. |
| Disconnected platform | Hosts the registry, runtime mirror, package proxies, build infrastructure and trust configuration. | Owns import and configuration; users supply source and registry credentials. |

### Main flow

1. The release owner selects a compatible set of operator, strategy, builder, run-image, and runtime dependency versions and records the supported AMD64 language versions in the release inventory.
2. The release collector obtains the identified artifacts and packages them with their identities, integrity information and intended registry or runtime-mirror destinations.
3. The platform operator transfers the package into the disconnected environment and imports its images and runtime artifacts into the corresponding internal services. The platform configures strategies, mirrors, proxies and trust to use those services.
4. An ImageBuild request uses the platform's configured build strategy. Buildfile builds use available internal inputs; buildpack builds use the pinned builder, run image and mirrored runtime dependencies. Successful images are published to the platform registry for Capp consumption.

## Key decisions

### Release a compatible set, not independently selected latest versions

The inventory pins the operator and build infrastructure artifacts together with the exact builder, run image, strategy/helper images and runtime dependencies they require. Image references use immutable digests and non-image artifacts have immutable versions and integrity identifiers. The inventory records the mapping needed to preserve runtime mirror paths and to point strategies at imported images. A missing, mismatched or unavailable required artifact prevents the set from being presented as complete.

**Tradeoff:** Updating one dependency requires reassessing and republishing the compatible set instead of automatically picking up its newest release.

### Declare runtime coverage per release

Each release identifies every Linux AMD64 runtime version advertised by the pinned builder for all five languages and includes every dependency needed for that coverage. The source material does not establish a version list or prove coverage for all five languages. The release must establish that list and evidence of disconnected compatibility before claiming support; no particular version is promised by this design.

### Keep delivery separate from platform operation

The package supplies artifacts and destination information, while the platform owns import, configuration, availability and ongoing operation of its registry, runtime mirror, package proxies, build services and CA trust. Build credentials are user supplied. This preserves the existing platform boundary and avoids making the release collector responsible for cluster-specific infrastructure.

**Tradeoff:** A complete package alone cannot ensure a successful build: platform configuration and application dependencies must also be available and compatible.

## Failure boundaries

The collector must report missing artifacts, failed integrity checks or an incomplete compatibility inventory as release failures rather than silently shipping a partial build set. After import, missing mirrors, inaccessible credentials, trust failures or unavailable application dependencies surface through the existing build failure path. The release inventory does not establish that a particular disconnected deployment is configured correctly.

## Rollout stages

1. **Define the release set:** Establish the AMD64 support matrix and compatible artifact inventory, including runtime mirror destinations. This supports [Phase 9, Disconnected build release artifacts](../plan.md#plan-phases).
2. **Deliver and establish coverage:** Package the pinned set for transfer and establish evidence that the declared capabilities work without Internet access. This also supports [Phase 9, Disconnected build release artifacts](../plan.md#plan-phases).