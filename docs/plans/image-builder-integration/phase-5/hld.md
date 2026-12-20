# Image Builder Operator rebuild tag architecture

## Goal and scope

Treat ImageBuild as a build blueprint. Configuration changes alone do not start a build. A new explicit rebuild request is expressed by setting the `build.dana.io/rebuild-request` annotation to the requested output tag. The operator uses the ImageBuild's configured Git source and build settings. `spec.output.image` names the output repository without a tag. Capp-owned webhook ingress is defined in [Phase 6](../phase-6/hld.md#architecture).

**References:** [delivery plan](../plan.md), [requirements](../requirements.md), [research](../research.md), [Phase 1 image tracking contract](../phase-1/lld.md#image-update-configuration)

## Build and output contract

`spec.output.image` identifies a writable image repository and must not include a tag or digest. A rebuild request supplies the output tag:

| Trigger | Source revision and inputs | Output tag |
|---|---|---|
| New on-demand annotation request | ImageBuild configuration captured when the operator accepts the request | Required annotation value |
| Phase 6 Capp-backend webhook request | ImageBuild configuration captured when the operator accepts the request | Required valid `tag` supplied in the webhook JSON body |
| Existing Image Builder Operator provider webhook | Full commit SHA from the push event | Full commit SHA from the push event |

The Phase 6 webhook request selects an output tag only. Its JSON body requires a valid `tag` string, which Capp-backend writes unchanged to the request annotation. Push-event `ref` and commit fields do not determine the output tag. The backend does not pass a source revision to the operator; the build uses the Git revision configured on the ImageBuild when the operator accepts the annotation.

For the existing operator provider webhook, the commit SHA is recorded for duplicate-event detection, pinned as the BuildRun's source revision, and used as the output tag. Pinning the source to the event SHA ensures a queued build uses the exact revision that triggered it, even if the configured branch advances before the build starts.

The operator durably captures accepted request tags and the corresponding ImageBuild inputs in its own queue before clearing the annotation. Invalid tags are rejected without a BuildRun; after recording the rejection, the operator clears the exact invalid value so it does not block future requests. In either case, it must not clear a different value written concurrently. Requests accepted during an active build remain queued with their captured inputs and tag. Reusing a tag may replace its image if registry policy permits. Successful builds record the published reference and digest when available; failures preserve the last successful observation.

## Responsibilities and flow

1. A caller or Capp-backend explicitly requests a rebuild by setting the request annotation to one valid output tag. Capp-backend targets the named ImageBuild directly; it does not discover ImageBuilds by repository or branch.
2. The operator validates the tag. For a valid tag, it captures the current ImageBuild inputs, durably queues the request, then clears that exact annotation value. For an invalid tag, it records the rejection and clears that exact value without creating a BuildRun. In both cases, a concurrent replacement is preserved.
3. When the request reaches the front of the queue, the operator creates a BuildRun from its captured inputs and publishes to the captured repository with the requested tag. Git source access and revision failures are reported by Shipwright as build failures; the operator does not run a separate Git preflight.
4. The existing operator provider webhook remains a separate trigger path, mutually exclusive with annotation rebuild requests on one ImageBuild. This phase renames its API/configuration from `OnCommit` to `OnPush` to describe Git push events; it keeps its provider HTTP parsing, authentication, matching, and trigger state. It pins the BuildRun source to the pushed commit SHA and publishes using that SHA as the output tag, so branch movement cannot change the source of a queued build. It is not routed through the new annotation.
5. Capp image tracking discovers published tags and applies its existing rollout behavior.

## Build failure handling

The operator does not preflight Git access or revision resolution. The BuildRun uses the source snapshot captured when its request was accepted, and Shipwright reports clone, authentication, and revision failures. Registry push access is reported as unverified; the actual build push determines whether publishing succeeds.

## Decisions

- Remove build-on-spec-change behavior. ImageBuild stores desired build configuration; only explicit requests cause builds.
- Use a single tag-valued request annotation for the new rebuild path. Do not require callers to provide request IDs, timestamps, source snapshots, webhook refs, or commit fields in the annotation. The operator creates any internal queue metadata it needs.
- Keep the existing Image Builder Operator provider webhook as a separate, mutually exclusive trigger mode per ImageBuild. Its API/configuration is renamed from `OnCommit` to `OnPush`; provider HTTP parsing, authentication, matching, and trigger state remain unchanged. OnPush pins the source to the pushed commit SHA and uses that SHA as the output tag, preserving the exact pushed source if the branch later advances. Phase 6 adds a separate Capp-backend HTTP endpoint that targets an ImageBuild and writes the requested tag annotation.
- Capp-backend validates the webhook's required `tag` against container image tag rules and writes it unchanged. The source revision remains the ImageBuild's configured revision captured at operator acceptance.
- Keep tag validation and publication behavior in the operator. Registry policy determines whether an existing tag can be replaced.
- Do not preflight Git or registry access. BuildRun results are authoritative and avoid checks that may not match the credentials, network path, or operation used by the build.

## Failure behavior

- Invalid tags are rejected and cleared after the rejection is recorded; they do not create a BuildRun.
- The request annotation is one slot. A writer must not overwrite a non-empty value; it reports a retryable conflict/full-request result and retries after the operator accepts and clears the current request.
- Registry, source, or build failures are reported as build failures and do not replace the last successful observation.
- Git access, revision, and registry push failures are reported as build failures. Registry access remains unverified before the build runs.
- Requests already accepted by the operator are queued and processed once. The annotation itself does not carry a webhook event identity or provide webhook-delivery deduplication after the tag has been consumed.

## Assumptions

- Registry credentials allow publishing to the configured repository; immutability is enforced by registry policy where required.
- Capp tracking is configured separately with compatible tag rules and registry access.
- The existing provider webhook path continues to work under its existing contract; its behavior is outside the new annotation request contract.
