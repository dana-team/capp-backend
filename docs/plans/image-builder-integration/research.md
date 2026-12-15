# How should ImageBuild integrate with Capp in a disconnected environment?

**Answer:** Build once in a selected cluster; each Capp tracks the shared registry tag and deploys its resolved digest locally.

Research basis for requirements and planning; recommendations below are not an approved design.

## Scope and baseline

Confirmed scope: **Python, Go, JavaScript, C# and Java**, with both Dockerfile and buildpack builds, delivered as a Capp feature.

Existing platform prerequisites, confirmed by the user: OpenShift Builds Operator, separately deployed IBO with CA trust, internal GitLab, JFrog, an S3 runtime bucket, and a package proxy.

**Baseline:** Main-branch snapshots inspected on 2026-11-23:

| Project | Inspected revision | Role in this research |
|---|---|---|
| `capp-backend` | main [`72bd026`][b-rev] | API/OpenAPI, resource handlers, authorization, CLI/MCP, backup and migration |
| `capp-frontend` | main [`1877b94`][f-rev] | Capp build configuration, status/history and image selection |
| `image-builder-operator` | main [`d3c8789`][i-rev] | Existing build API, lifecycle and successful-image status |
| `container-app-operator` | main [`ce8588d`][o-rev] | Capp reference, image reconciliation, deployment/rollback interaction |
| `cnb-builder` | main [`14359a1`][c-rev] | Supporting tool and reference for runtime mirrors; no repository changes or delivery in scope |
| `capp-tools` | main [`8271ed3`][t-rev] | IBO and OpenShift Builds Operator artifacts; build dependencies as needed |

## Findings

1. **Use the registry as the cross-cluster boundary.** `capp-backend` creates one ImageBuild in the Capp user namespace on the selected build cluster. Every Capp operator tracks the configured registry tag and deploys the resolved digest locally. Other clusters need no ImageBuild, and the Capp and IBO APIs remain independent. [Capp schema][o-api].

2. **Keep one active builder.** Multiple active ImageBuilds can duplicate builds and race on the output tag. Failover recreates the ImageBuild in another cluster. [ImageBuild API][i-api]; [reconciliation][i-controller].

   **Agreed design direction:** Treat ImageBuild as a build blueprint. Changes to the ImageBuild resource do not themselves trigger builds. A new rebuild request is a single output tag in `build.dana.io/rebuild-request`; the operator captures the configured source and build inputs when it accepts that tag. The existing Image Builder Operator provider webhook remains unchanged and independent. In Phase 6, `capp-backend` receives authenticated webhook requests through a URL that identifies the target ImageBuild, without resource discovery. The JSON payload requires the sender to supply a valid `tag`, which the backend writes unchanged to the rebuild annotation. The operator continues to build the configured source revision captured at acceptance. The backend uses its own webhook secret, separate from the operator's webhook secret.

3. **Registry updates use existing Capp behavior.** The updater changes Capp’s desired image digest; Capp then creates a revision and follows its configured rollout without build-specific promotion logic.

   **New finding:** ImageBuild rebuilds currently publish to the configured output tag, so a new source tag can replace the image at that same tag instead of creating a separately discoverable output tag. The proposed image-builder-operator change is to publish a distinct output tag for each new source tag. This is independent of Capp image-updater, whose existing exact-tag and SemVer discovery remains unchanged. Whether same-tag overwrite is removed or retained as an explicit option remains to be decided.

4. **Preserve explicit image references.** Add registry tracking as an optional Capp image source. [API][b-api]; [UI][f-image].

   Backup, rollback and migration must preserve the Capp tracking configuration; the ImageBuild remains scoped to its build cluster. [Backup][b-backup]; [rollback][b-rollback]; [migration][b-migrate].

5. **Platform manages mirrors and CA trust; users supply credentials.** The user confirmed that a Kyverno policy creates a CA ConfigMap with a fixed, predictable name in each namespace. Shared strategies supply build configuration. [Strategy runbook](../../../../cnb-builder/docs/runbooks/shipwright-mirror-bucket-verification.md#phase-3--apply-the-clusterbuildstrategy).

   The Capp user namespace on the build cluster needs registry and source repository credentials. Deployment-only Capp namespaces need registry credentials. Backend creates resources with these references and reports results, without provisioning infrastructure or running preflight checks. Phase 6 webhook authentication uses a Capp-backend-owned secret, separate from the ImageBuild's operator webhook secret reference.

6. **Disconnected build inputs have clear ownership.** Platform must mirror buildpack builder/run and Shipwright strategy/helper images, maintain runtime artifacts for supported languages, versions and architectures, and configure buildpack package proxies. Users provide Dockerfiles that work with available internal sources. [Runtime inventory](../../../../cnb-builder/docs/runbooks/offline-mirrored-bucket-builder.md#keeping-the-bucket-in-sync-with-the-builder-image); [strategies][i-strategies].

7. **Extend `capp-tools` for disconnected delivery.** Bundle OpenShift Builds Operator and IBO artifacts, plus build dependencies as needed. Current collection omits IBO and builder/runtime artifacts and selects releases independently; prefer a compatible pinned set. [Release script][t-select].

## Environment validation

The user confirmed that the manual ImageBuild test passed in the disconnected external environment. This validates the tested platform flow, not the future Capp integration or coverage of every runtime.

## Next step

Use this research and the confirmed scope as the basis for the cross-project requirements document, followed by plan and design documents.

<a id="open"></a>

## Requirements and design follow-up

- **Backend authorization:** Define access rules and permissions for ImageBuild operations. [Existing role][b-rbac].
- **Credential references:** Select build credentials in the build namespace and registry credentials in each deployment namespace; keep CA distribution platform-managed.
- **Build placement and failover:** Define primary build-cluster selection and manual recreation in another cluster.
- **Registry tracking:** Define polling, credentials, status and tag discovery, including how versioned tags such as `v1.2.3` are ordered to select the latest image.
- **Runtime support:** Define supported architectures and a version policy (for example, the two latest supported versions). Verify buildpack coverage and offline dependencies for all five runtimes.
- **Build actions and interfaces:** Choose history/logs, rebuild, retry or cancel, and UI/API versus CLI/MCP support. Confirm IBO capabilities before promising each action.
- **Explicit build requests:** The Phase 5 design now defines a tag-valued single annotation slot and an operator-owned queue that snapshots ImageBuild inputs at acceptance. Remaining follow-up is to validate the occupied-slot, queue-capacity, and webhook retry behavior against implementation.
- **Git webhook ingress:** The Phase 6 design requires a caller-supplied valid `tag` in the JSON body, targets one ImageBuild by URL, and authenticates with a Capp-backend-owned secret separate from the operator webhook secret reference. Git event refs do not determine the tag. The endpoint does not discover resources or match source fields.
- **Lifecycle requirements:** Define first-build, failure, retention and unlink/deletion behavior. Decide backup/migration scope, preservation guarantees and restore mechanics.
- **Release planning:** Inventory builder/run, strategy/helper images and runtime archives against existing registry/bucket contents; establish versions, export ownership and packaging.

[b-rev]: https://github.com/dana-team/capp-backend/commit/72bd0262a16780e3b84a9f4b354cc64a421fea43
[f-rev]: https://github.com/dana-team/capp-frontend/commit/1877b948c66a9014a4bf242e25043d390e0c288e
[i-rev]: https://github.com/dana-team/image-builder-operator/commit/d3c8789effe06e488f3519c44d4a674bc6e51e19
[o-rev]: https://github.com/dana-team/container-app-operator/commit/ce8588d304d6507065f5639add3fbce95d4bc4f7
[c-rev]: https://github.com/dana-team/cnb-builder/commit/14359a1a2cebf5a2926e8b4d36f88f561fa75cff
[t-rev]: https://github.com/dana-team/capp-tools/commit/8271ed32543bda308142e34ccd34a4c1ced9da1d
[o-api]: https://github.com/dana-team/container-app-operator/blob/ce8588d304d6507065f5639add3fbce95d4bc4f7/api/v1alpha1/capp_types.go#L70
[i-api]: https://github.com/dana-team/image-builder-operator/blob/d3c8789effe06e488f3519c44d4a674bc6e51e19/api/v1alpha1/imagebuild_types.go#L56
[i-controller]: https://github.com/dana-team/image-builder-operator/blob/d3c8789effe06e488f3519c44d4a674bc6e51e19/internal/controller/imagebuild/controller.go#L95
[b-api]: https://github.com/dana-team/capp-backend/blob/72bd0262a16780e3b84a9f4b354cc64a421fea43/internal/resources/namespaced/capps/types.go#L157
[f-image]: https://github.com/dana-team/capp-frontend/blob/1877b948c66a9014a4bf242e25043d390e0c288e/src/components/capps/sections/ConfigurationSection.tsx#L369
[b-backup]: https://github.com/dana-team/capp-backend/blob/72bd0262a16780e3b84a9f4b354cc64a421fea43/internal/resources/namespaced/capps/values.go#L10
[b-rollback]: https://github.com/dana-team/capp-backend/blob/72bd0262a16780e3b84a9f4b354cc64a421fea43/internal/resources/namespaced/capps/revisions/handler.go#L89
[b-migrate]: https://github.com/dana-team/capp-backend/blob/72bd0262a16780e3b84a9f4b354cc64a421fea43/internal/resources/namespaced/capps/handler.go#L483
[i-strategies]: https://github.com/dana-team/image-builder-operator/blob/d3c8789effe06e488f3519c44d4a674bc6e51e19/hack/shipwright/strategies.yaml#L1
[b-rbac]: https://github.com/dana-team/capp-backend/blob/72bd0262a16780e3b84a9f4b354cc64a421fea43/helm/capp-backend/templates/capp-user-cr.yaml#L7
[t-select]: https://github.com/dana-team/capp-tools/blob/8271ed32543bda308142e34ccd34a4c1ced9da1d/pull-releases.sh#L92
