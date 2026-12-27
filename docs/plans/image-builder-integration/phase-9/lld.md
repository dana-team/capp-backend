# Disconnected build release artifact contracts

## Goal and scope

Define the pinned release inventory, transferable package, and acceptance evidence for disconnected AMD64 Buildfile and buildpack builds. Each release supports every Linux AMD64 runtime version advertised by its pinned builder image for Python, Go, JavaScript, C#, and Java; the inventory records the concrete versions for that release. The platform remains responsible for importing artifacts and configuring mirrors, strategies, proxies, credentials, and trust.

**Delivery phase:** [Image builder integration delivery plan](../plan.md#plan-phases) — 9: Disconnected build release artifacts

The package covers the OpenShift Builds Operator and Image Builder Operator artifacts, strategy and helper images, builder and run images, and buildpack runtime dependencies for the declared matrix. It does not include application source, application package dependencies, user Buildfiles, secrets, or platform configuration. See [Phase 9 architecture](hld.md#architecture) for ownership and compatibility rationale.

## Deliverables

### Compatible release inventory

Publish one inventory for each release package. The inventory is the authority for artifact identity, runtime coverage, and where each item is imported; independent version resolution is not sufficient to establish a compatible set.

#### Compatible release inventory contract

- Identify the release set and AMD64 platform target, and pin the OpenShift Builds Operator, Image Builder Operator, required strategy/helper images, buildpack builder image, and run image as one reviewed set.
- Record each image's source reference, immutable digest, archive path, and intended internal registry destination. A mutable tag may be recorded for human context but does not identify the artifact.
- Record each non-image artifact's immutable version, archive path, intended runtime-mirror path, and SHA-256 digest. Preserve the dependency URL path layout expected by the selected buildpacks.
- For each of Python, Go, JavaScript/Node.js, C#, and Java, list every Linux AMD64 runtime version advertised by the pinned builder image and the runtime artifacts required for each version. If any advertised artifact is missing or unavailable, the release is incomplete and must not claim the requested coverage.
- Record compatibility evidence against the exact pinned builder, run image, strategy/helper images, operator artifacts, and runtime dependencies. The evidence identifies the disconnected test environment and outcome for each declared language/version; it does not assert that an arbitrary platform is configured correctly.
- Mark the set complete only when every required artifact is present, its integrity check passes, every destination mapping is present, and every declared runtime case has passing disconnected evidence. Missing, mismatched, or unavailable items fail release collection.

#### Compatible release inventory acceptance cases

- Changing an upstream mutable tag after inventory creation does not change the artifact identified by its recorded digest or version and checksum.
- A missing image, runtime archive, checksum, destination mapping, or compatibility result prevents the package from being marked complete.
- The inventory's five language entries each identify the concrete versions resolved from the pinned builder image; a builder update that changes supported versions requires a newly reviewed inventory and evidence.
- A runtime archive whose SHA-256 differs from the inventory is rejected and reported with the affected artifact identity.

### Transferable release package

Produce a standalone ZIP containing the pinned disconnected build set. Its collector and publication are independent of the existing `capp-tools` release collection flow; the bundle must be independently identifiable and verifiable.

#### Transferable release package contract

- Include `release-inventory.json` at the package root and store artifacts under stable `images/` and `runtime/` paths referenced by that inventory. Include a package-level checksum file covering the inventory and every payload file.
- Include archived image payloads for the pinned operator, strategy/helper, builder, and run images. Each archive must be loadable by the supported container tooling and verified against the inventory digest during connected collection. Offline consumers rely on that verification and can check the packaged archive checksum.
- Include the pinned operator installation artifacts and all runtime archives referenced by the inventory. Do not require the disconnected importer to fetch an artifact or metadata from an external service.
- Preserve the inventory's source identity and destination mapping in the package so a platform operator can import each image and runtime artifact to its intended internal location without guessing from filenames.
- Fail collection on download, archive, checksum, or inventory validation errors. Do not emit a complete release package with silently skipped required artifacts.
- The collector does not import artifacts, alter cluster configuration, create credentials, or make platform availability claims.

#### Transferable release package acceptance cases

- A package can be inspected and its packaged payload checksums verified without network access; this does not independently verify image registry digests.
- Every inventory path resolves to exactly one packaged artifact, and every required payload is referenced by the inventory.
- During connected collection, image archives are verified against the recorded pinned references and digests; runtime archive checksums match the inventory. Image archives load with usable repository tags.
- A failed download or integrity check results in a failed collection and no complete package for that release set.
- The existing `capp-tools` release collection and its ZIP remain available independently of the disconnected bundle.

### Disconnected build coverage evidence

Establish that the declared release set can serve the supported build modes without external network access. Evidence is attached to the release inventory and is limited to the exact tested artifact set and runtime matrix.

#### Disconnected build coverage evidence contract

- Verify one Buildfile build using the packaged strategy/helper and operator artifacts with all required build inputs available internally.
- Verify a buildpack build for each of the five languages at every declared version, using the packaged builder/run images and runtime mirror contents.
- Run the cases with external network access unavailable. A case that succeeds only by reaching an upstream registry, runtime host, or package service does not establish disconnected coverage.
- Record the selected release inventory identity, language/version, build mode, result, and evidence reference for every case. Failed or unrun cases remain explicit and block a complete support claim.
- Keep application package dependencies and source compatibility outside this coverage claim; the platform must provide package proxies and users must supply compatible application inputs.

#### Disconnected build coverage evidence acceptance cases

- Each declared language/version build succeeds with external access unavailable and the runtime artifact is served from its intended internal mirror path.
- The Buildfile case resolves its strategy/helper and other build inputs from internal locations.
- Removing a required runtime artifact or disabling access to its internal mirror causes the relevant case to fail and prevents the affected coverage claim.
- A successful manual build for one runtime/version does not imply coverage for another version or language without its own evidence.
