# Image Builder Operator rebuild tag contracts

## Goal and scope

Define ImageBuild output modes and Git webhook or user-requested build contracts.

**Delivery phase:** [Image builder integration delivery plan](../plan.md) — 5: Image Builder Operator rebuild tags

**Architecture:** [Phase 5 HLD](hld.md#architecture). The Phase 5 architecture is inline in its HLD.

## Deliverables

### ImageBuild output policy

Add an explicit policy for publishing to the configured image reference or, in Versioned mode, a trigger-supplied output tag.

#### Output policy contract

- Add `spec.output.mode` with `Configured` and `Versioned`; existing resources default to `Configured` for compatibility.
- `Configured` accepts a repository reference with or without a tag. Digest-only references are not writable build targets; an untagged repository uses the build infrastructure's default output tag. Build-input spec changes, matching branch pushes, and on-demand requests build the configured Git revision to this reference; branch pushes and requests cannot override the image or tag.
- `Versioned` requires a repository-only output reference, `spec.rebuild.mode: OnPush`, and `spec.onPush.webhookSecretRef`. It builds only on a matching Git tag push or on-demand request. Spec changes are reconciled and validated but do not start a build; updated build inputs apply to the next trigger.
- Invalid mode or mode/reference combinations are rejected before reconciliation. Successful builds report their resulting image through `status.latestImage`.

#### Output policy acceptance cases

- An existing resource without `spec.output.mode` keeps Configured behavior; a digest-only target is rejected.
- Configured mode uses the configured reference for a matching branch push or on-demand request; requests cannot override the image or tag.
- Versioned mode does not build on spec changes or branch pushes; it builds on a matching tag push or on-demand request.

### On-demand rebuild request

Allow an authorized user to request a build through ImageBuild metadata.

#### On-demand rebuild contract

- Each new rebuild-request annotation value represents one request; reconciling the same value does not create another BuildRun.
- In Versioned mode, an on-demand request uses the current configured build inputs and requested output tag, even if those inputs changed since the previous build.
- Configured-mode requests build the configured Git revision to the configured reference. A configured tag is reused; an untagged reference uses the build infrastructure's default output tag.
- Versioned mode requires a valid container image tag, builds the configured Git revision, and uses the requested tag only for the output image. It does not look up that tag in Git.
- Rebuilding an existing output tag is explicit and may replace the image behind that tag. Requests arriving during an active build remain pending and are processed with their own inputs.

#### On-demand rebuild acceptance cases

- A Versioned request without a valid output tag creates no BuildRun; a valid request publishes the configured source revision under that tag. Configured-mode requests need no tag.
- Reconciliation does not duplicate a request, and a distinct request received during a build is processed afterward.

### Git push webhook

Use Git push webhooks for both output modes, selecting branch or tag refs according to mode.

#### Git webhook contract

- Rename `spec.onCommit` to `spec.onPush`; `spec.onPush.webhookSecretRef` configures authentication. `spec.rebuild.mode: OnPush` enables webhook rebuilds. GitHub and GitLab push events use provider authentication and repository matching.
- A Versioned release event has `ref: refs/tags/<tag>` and a non-empty commit SHA. The tag selects both the source commit and output image tag.
- Configured mode accepts branch refs matching `refs/heads/<spec.source.git.revision>` and builds the configured reference. Versioned mode accepts tag refs and ignores branch pushes.
- A spec update in Versioned mode does not create a webhook trigger or BuildRun; the next tag push builds the tagged commit with the current build configuration, and the next on-demand request uses the current configured Git revision and request tag.
- Rename the webhook trigger status subtree from `status.onCommit` to `status.onPush`. It records `lastReceived`, `pending`, `lastTriggeredBuildRun`, and `triggerCounter`. Rename the event type to `ImageBuildPushEvent` with `Ref`, `CommitSHA`, and `ReceivedAt`; `Ref` identifies the branch or tag. Reconciliation builds from the pending event and records the triggering commit when it creates a BuildRun.
- Duplicate delivery for the same tag and commit converges on one effective build trigger. Unmatched events return HTTP 202; malformed payloads return 400, unauthenticated matching events return 401, and Kubernetes failures return 500.

#### Git webhook acceptance cases

- Authenticated GitHub and GitLab tag pushes for the configured repository trigger the same source commit and output tag.
- Invalid authentication, malformed tag events, or unmatched resources do not change pending trigger state; a configured branch push still triggers Configured mode.
- `OnPush` is the only webhook rebuild mode and `onPush` is the only webhook config/status field name.

### Versioned tag compatibility

Publish each Versioned build under its trigger-supplied tag using SemVer-compatible release tag names.

#### Publication contract

- Webhook builds use the event commit and Git tag. On-demand builds use the configured Git revision and requested output tag.
- The output reference is `<spec.output.image repository>:<tag>`. Tags must be valid container image tags. Successful builds update `status.latestImage`; failed builds do not replace the last successful observation.
- Distinct tags remain separately addressable. Retrying or explicitly rebuilding the same tag may replace its image.

#### Publication acceptance cases

- A webhook tag `v1.2.3` publishes `registry.example.com/team/app:v1.2.3` from the tagged commit; an on-demand request for the same output tag uses the configured Git revision regardless of Git tag state.
- A tag invalid as an image tag does not publish; a failed build leaves prior published tags available.

