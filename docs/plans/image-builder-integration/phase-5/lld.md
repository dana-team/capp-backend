# Image Builder Operator rebuild tag contracts

## Goal and scope

Define output tag selection and the Git webhook and on-demand build contracts for ImageBuild.

**Delivery phase:** [Image builder integration delivery plan](../plan.md) — 5: Image Builder Operator rebuild tags

**Architecture:** [Phase 5 HLD](hld.md#architecture).

## Output tag selection

`spec.output.image` must be a writable image reference containing a repository and valid default tag. Digest-only references are invalid build targets. Remove `spec.output.mode`; the build trigger determines the output tag:

| Trigger | Source revision | Effective output tag |
|---|---|---|
| Build-input spec change | Configured Git revision | Tag in `spec.output.image` |
| Matching branch push | Event commit | Tag in `spec.output.image` |
| Matching Git tag push | Event commit | Git tag name |
| On-demand rebuild | Configured Git revision | Requested tag if supplied; otherwise tag in `spec.output.image` |

The trigger-supplied tag selects the output tag for that build without changing the configured tag in the spec. A different tag creates a separate reference; the same tag targets the configured reference and may be rejected by immutable registry policy. Every effective tag must satisfy container image tag syntax before a BuildRun is created. Successful builds record the exact published image reference and digest when available in `status.latestImage`; failures leave the last successful observation intact.

The configured tag may be reused for ordinary builds. Release tags should be protected by registry-enforced immutability where available. Registry capabilities differ, so the operator does not promise that release tags cannot be replaced. If replacement is permitted, repeated delivery or an explicit rebuild may move the tag; the produced image digest remains the stable artifact identity.

### Output tag acceptance cases

- `registry.example.com/team/app:dev` receives spec-change and configured-branch builds under `:dev`.
- A matching Git tag push for `v1.2.3` publishes the event commit as `registry.example.com/team/app:v1.2.3`, leaving `:dev` as a distinct tag.
- An on-demand request for `v2.0.0` publishes the configured Git revision as `:v2.0.0`; a request without a tag publishes to `:dev`.
- An invalid configured or trigger-supplied tag creates no BuildRun.

## On-demand rebuild request

An authorized user requests a rebuild through ImageBuild metadata.

### Request contract

- Each new rebuild-request annotation value represents one request; reconciling the same value does not create another BuildRun.
- The request builds the current configured Git revision and build inputs.
- A non-empty request value selects the output tag. An empty or omitted value selects the tag configured in `spec.output.image`.
- The request value is a tag only; it cannot override the output repository or select a Git revision.
- Rebuilding an existing tag is explicit. If registry policy permits replacement, it can replace the image behind that tag; registry-enforced immutable tags may reject the publish.
- Requests arriving during an active build remain pending and are processed with their captured inputs and effective output tag.

### Acceptance cases

- A valid requested tag publishes configured source under that tag; a request without a tag publishes under the configured default tag.
- An invalid requested tag creates no BuildRun.
- Reconciliation does not duplicate a request, and a distinct request received during a build is processed afterward.

## Git push webhook

Use authenticated Git push webhooks for configured branch builds and release-tag builds.

### Webhook contract

- Rename `spec.onCommit` to `spec.onPush`; `spec.onPush.webhookSecretRef` configures authentication. `spec.rebuild.mode: OnPush` enables webhook rebuilds.
- GitHub and GitLab push events are matched against the configured repository and source policy.
- Branch refs matching `refs/heads/<spec.source.git.revision>` build the event commit and use the tag in `spec.output.image`.
- Tag refs matching `refs/tags/<tag>` build the event commit and use `<tag>` as the output tag. The tag must be a valid container image tag and must differ from the configured output tag.
- Events without a non-empty commit SHA, unmatched refs, malformed payloads, invalid tags, or a tag equal to the configured output tag are rejected without changing pending trigger state.
- Rename the webhook trigger status subtree from `status.onCommit` to `status.onPush`. It records `lastReceived`, `pending`, `lastTriggeredBuildRun`, and `triggerCounter`. Rename the event type to `ImageBuildPushEvent` with `Ref`, `CommitSHA`, and `ReceivedAt`.
- Reconciliation builds from the pending event and records its source commit and effective output reference when creating a BuildRun.
- Duplicate delivery for the same ref and commit converges on one effective build trigger. A different commit or tag remains a distinct trigger.
- Unmatched events return HTTP 202; malformed payloads return 400; unauthenticated matching events return 401; Kubernetes failures return 500.

### Acceptance cases

- Authenticated GitHub and GitLab branch pushes for the configured repository publish the event commit to the configured tag.
- Authenticated GitHub and GitLab tag pushes publish the tag's commit under the matching image tag.
- Missing commit SHA, invalid authentication, malformed payloads, invalid image tags, tag collisions with the configured output tag, or unmatched resources do not alter pending trigger state.
- `OnPush` is the only webhook rebuild mode and `onPush` is the only webhook configuration/status name.

## Tag compatibility and publication

Release Git tags are intended to be SemVer-compatible so Capp's existing image tracker can discover them. The operator validates container tag syntax; the Capp tracker applies configured SemVer range and prefix rules.

- Output reference is `<spec.output.image repository>:<effective tag>`.
- A release event's tag or an on-demand request's tag selects that build's output reference independently of the configured ordinary-build tag; if the selected tag is the same, it targets the same reference.
- Registry policy determines whether an existing release tag can be replaced. Prefer immutable registry rules for release tags; where unavailable, document that rebuilds can change the referenced image.
- The operator records the resulting image reference and digest when available. Deployments needing an exact artifact should use the digest.

### Acceptance cases

- A webhook tag `v1.2.3` publishes `registry.example.com/team/app:v1.2.3` from the tagged commit while the configured `:dev` output remains separately addressable.
- An on-demand request for `v1.2.3` builds the configured Git revision under `:v1.2.3`, regardless of Git tag state.
- A registry rejection of an immutable-tag overwrite is reported as build failure and does not replace the last successful observation.
