# Disconnected build release artifacts tasks

**Goal:** Implement in the `capp-tools` repository a standalone, pinned, transferable AMD64 build artifact set for disconnected builds, while preserving the existing release download flow.

**Delivery phase:** [Image builder integration delivery plan](../plan.md#plan-phases) — 9: Disconnected build release artifacts

## Tasks

### T01 — Define and validate each release inventory

**Problem:** Disconnected releases have no authoritative compatible artifact set or concrete runtime coverage, so operators cannot identify a complete set or know which runtime versions it supports.

**Outcome:** Implement Python inventory generation and validation that pins the operator, strategy/helper, builder, run-image, and every AMD64 runtime artifact advertised by the exact pinned buildpacks, with immutable identities and destinations.

**Done when:**

- The inventory format records source identity, immutable digest or version and checksum, archive path, and intended internal destination for every required artifact. For each runtime, derive the archive basename and source URL from the exact pinned buildpack dependency metadata, and record the full intended mirror object path, preserving the host and path expected by `{originalHost}`.
- The collector accepts a Jammy Full builder image reference as an input option, defaulting to `paketobuildpacks/builder-jammy-full:latest`; Jammy Base images are unsupported. It resolves and records the immutable image digest, then reads runtime support and dependency metadata from that exact image; changing the Full image tag or digest can change the version matrix and inventory.
- Python, Go, JavaScript/Node.js, C#, and Java each list every Linux AMD64 runtime dependency and version advertised by the selected buildpacks in the pinned builder image. The release is incomplete if any advertised artifact is missing or unavailable. Runtime filenames and source URLs come from those exact pinned buildpack dependency definitions, not guesses based on language or version.
- Validation rejects missing artifacts, checksums, destination mappings, or compatibility evidence and detects runtime checksum mismatches against the recorded artifact identity.
- Focused Python checks show that changing an upstream mutable tag does not alter the digest-identified artifact and that incomplete inventories cannot be marked complete.
- Inventory generation accepts an optional positive integer runtime version limit. For example, a limit of `3` selects the latest three distinct versions for each runtime dependency, or all available versions when fewer than three exist. Omitting the option retains full collection.
- Selection uses version-aware ordering, not lexicographic string ordering; it is deterministic and retains every artifact required for each selected version. Invalid limits fail with an actionable error before downloading.
- The inventory records the limit and exact selected artifacts. Validation independently applies the recorded selection to pinned builder metadata and requires all selected payloads, checksums, destinations, and compatibility evidence; missing selected artifacts fail validation.
- A limited inventory is clearly identified as partial test coverage and cannot be represented as a complete disconnected release. Full releases continue to include every advertised Linux AMD64 runtime version as required by the phase 9 design.
- Focused checks cover version ordering, grouping by runtime, fewer versions than the limit, invalid limits, unchanged unlimited collection, selection-aware validation, and prevention of complete release claims.

### T02 — Package the pinned artifacts in a standalone ZIP

**Problem:** A validated inventory alone does not give platform operators the artifacts needed to install and mirror the disconnected build set.

**Outcome:** Implement a standalone disconnected bundle collector that invokes Python inventory, download, validation, and packaging logic and produces its own ZIP independently of `pull-releases.sh`.

**Done when:**

- The collector exposes the optional runtime version limit, passes it to inventory generation, and downloads only the selected runtime artifacts. Limited test collections cannot be published as complete disconnected releases.
- The bundle ZIP contains `release-inventory.json` at its root, image and runtime payloads at stable inventory-referenced paths, pinned operator installation artifacts, and a package-level checksum file covering the inventory and every payload.
- The collector exposes the Jammy Full builder image reference option and passes it to the Python inventory/download logic; its default is `paketobuildpacks/builder-jammy-full:latest`. The package includes the matching Jammy Full run image; Jammy Base builder and run images are not supported or packaged.
- During connected collection, each image archive is verified against its pinned reference; the inventory records that reference and each packaged payload’s intended internal registry or runtime-mirror destination. Runtime ZIP entries use stable paths such as `runtime/<archive-basename>`, while inventory mappings retain the full mirror object path required by the pinned buildpacks.
- Collection fails on download, archive, checksum, or inventory validation errors and does not present an incomplete package as complete.
- Collection is safe to rerun after partial failure: resolve and pin all release inputs once per run, download to temporary paths, verify each payload before promoting it, and create the final ZIP only after the full inventory validates. A failed run must not leave a stale or partial ZIP presented as current.
- Independent runtime and image downloads use bounded parallelism. Any required download failure fails collection with the affected artifact identified; packaging and final validation run only after all downloads complete.
- Offline inspection can verify inventory paths and packaged payload checksums; it relies on the image-to-registry-digest verification performed during connected collection. The existing `capp-tools` release collector and its ZIP remain available independently.
- Focused checks cover the collector interface, inventory-to-payload correspondence, connected image reference and digest checks, runtime checksums, offline package integrity verification, failure behavior, and independence from the existing release collection flow.

### T03 — Publish the disconnected bundle on its own cadence

**Problem:** The existing `pull-releases.yml` workflow manually publishes a public release asset under a fixed `release-artifacts` tag. Runtime artifacts change less often than `capp-tools` releases, so coupling bundle generation to every tool release would repeatedly download and republish an unchanged runtime set.

**Outcome:** Keep the existing tool release flow independent and publish a separately versioned, publicly downloadable disconnected bundle when its pinned builder or runtime artifact set changes. Use durable storage for the bundle and optional CI caching to avoid repeated downloads.

**Done when:**

- The existing `pull-releases.yml` manual collection flow remains available independently. The standalone disconnected bundle collector is invoked explicitly on its own cadence and published as a separate GitHub Release, without running automatically for every `capp-tools` release.
- The bundle release and ZIP filename identify the resolved builder image using its full repository/name and a digest prefix, for example `disconnected-build-paketobuildpacks-builder-jammy-full-sha256-abc123def456.zip`. The inventory records the full immutable builder digest and is authoritative.
- The completed disconnected bundle is a ZIP containing the inventory and all required payloads, downloadable without authentication; its inventory and checksums allow offline verification after download. `capp-tools` release documentation links to the latest compatible bundle where applicable.
- Store the bundle durably in object storage when it exceeds GitHub's per-release-asset limit, and link its versioned download from the corresponding GitHub Release. Smaller bundles may be attached directly. Document any storage and publication configuration needed by CI.
- CI may reuse cached payloads by immutable image digest or runtime checksum, verifying each reused payload before packaging. Cache misses or eviction trigger retrieval from the pinned source; the cache is an accelerator, not the authoritative release storage.
- A collection or integrity failure is surfaced as a failed release-artifact job and cannot publish a bundle presented as complete.
- Re-running collection for the same bundle identity uses the same pinned inputs and replaces or updates the published ZIP and its release link only after a newly collected bundle passes validation. A failed rerun must not leave an older bundle presented as the result of that run; a different resolved builder digest requires a different bundle identity.
- The existing manual collection flow and its current public release-asset behavior remain available without invoking disconnected bundle collection.
- Project release documentation explains where to download the disconnected bundle, how to verify it, and how a ZIP archive basename maps to the full runtime mirror object path.
- Focused workflow checks cover independent bundle publication, digest-based bundle naming, public ZIP download and release linking, cache hit and miss integrity, failed collection, and preservation of the existing `capp-tools` release flow.

### T04 — Explain the contents and use of the disconnected bundle

**Problem:** The external environment receives the ZIP and must identify each artifact's role and how its pipeline should consume it.

**Outcome:** Include a concise `README.md` at the ZIP root that explains the artifact directories and the external environment's next steps.

**Done when:**

- The README briefly describes the role of each artifact directory, including that image archives are imported into the internal registry and runtime archives are uploaded to the S3 runtime bucket.
- The README directs consumers to `release-inventory.json` for authoritative artifact identities, checksums, and exact destination paths; it does not duplicate those release-specific values.
- The README explains that runtime archives must be uploaded using the full mirror object paths from the inventory, preserving the layout required by the pinned buildpacks.
- The README is included at the root of the standalone disconnected bundle ZIP and describes that bundle.
