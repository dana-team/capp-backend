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

The trigger-supplied tag selects the output tag for that build without changing the configured tag in the spec. A different tag creates a separate reference; the same tag targets that same reference. Every effective tag must satisfy container image tag syntax before a BuildRun is created. Successful builds record the exact published image reference and digest when available in `status.latestImage`; failures leave the last successful observation intact.

Any build trigger may target the configured tag or another valid tag. Ordinary builds, release pushes, and on-demand requests may therefore publish to the same tag; the last successful publish determines what the tag resolves to when registry policy permits replacement. The operator does not infer release policy from tag names. Users who need a fixed release artifact should enforce immutability in the registry or deploy by digest.

### Output tag acceptance cases

- `registry.example.com/team/app:dev` receives spec-change and configured-branch builds under `:dev`.
- A matching Git tag push for `v1.2.3` publishes the event commit as `registry.example.com/team/app:v1.2.3`.
- An on-demand request for `v2.0.0` publishes the configured Git revision as `:v2.0.0`; a request without a tag publishes to `:dev`.
- An on-demand request or release push may target `:dev`; a successful publish can move that tag subject to registry policy.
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
- Tag refs matching `refs/tags/<tag>` build the event commit and use `<tag>` as the output tag. The tag must be a valid container image tag; it may equal the configured output tag.
- Events without a non-empty commit SHA, unmatched refs, malformed payloads, or invalid tags are rejected without changing pending trigger state.
- Rename the webhook trigger status subtree from `status.onCommit` to `status.onPush`. It records `lastReceived`, a FIFO `pending` queue, the most recent 100 completed event keys, `lastTriggeredBuildRun`, and `triggerCounter`. Rename the event type to `ImageBuildPushEvent` with `Ref`, `CommitSHA`, and `ReceivedAt`.
- Reconciliation builds from the head of the pending queue and records its source commit and effective output reference when creating a BuildRun. Remove the event from the queue only after the BuildRun trigger is durably recorded.
- Deduplicate by `(ref, commit SHA)` while an event is pending, building, or among the 100 most recently completed events. Evict the oldest completed key when recording another completion. An event whose key has been evicted may trigger another build if redelivered; an intentional rebuild of the same commit uses the on-demand request path.
- Limit the pending queue to 100 events per ImageBuild. When full, reject the incoming event without changing queued state and return HTTP 503 so the provider can retry. A webhook matching multiple ImageBuilds may be accepted by some and rejected by others; retries are safe because accepted events are deduplicated.
- Unmatched events return HTTP 202; malformed payloads return 400; unauthenticated matching events return 401; Kubernetes failures return 500.

### Acceptance cases

- Authenticated GitHub and GitLab branch pushes for the configured repository publish the event commit to the configured tag.
- Authenticated GitHub and GitLab tag pushes publish the tag's commit under the matching image tag.
- Missing commit SHA, invalid authentication, malformed payloads, invalid image tags, or unmatched resources do not alter pending trigger state.
- `OnPush` is the only webhook rebuild mode and `onPush` is the only webhook configuration/status name.

## Tag compatibility and publication

Release Git tags are intended to be SemVer-compatible so Capp's existing image tracker can discover them. The operator validates container tag syntax; the Capp tracker applies configured SemVer range and prefix rules.

- Output reference is `<spec.output.image repository>:<effective tag>`.
- A release event's tag or an on-demand request's tag selects that build's output reference independently of the configured ordinary-build tag; if the selected tag is the same, it targets the same reference.
- Registry policy determines whether an existing release tag can be replaced. Prefer immutable registry rules for release tags; where unavailable, document that rebuilds can change the referenced image.
- The operator records the resulting image reference and digest when available. Deployments needing an exact artifact should use the digest.

### Acceptance cases

- A webhook tag `v1.2.3` publishes `registry.example.com/team/app:v1.2.3` from the tagged commit.
- An on-demand request for `v1.2.3` builds the configured Git revision under `:v1.2.3`, regardless of Git tag state.
- A webhook release tag or on-demand request may equal the configured tag; registry policy decides whether the publish can replace it.
- A registry rejection of a tag replacement is reported as build failure and does not replace the last successful observation.
