# Image Builder Operator rebuild tag architecture

## Goal and scope

Treat ImageBuild as a build blueprint. Configuration changes alone do not start a build. A new explicit rebuild request is expressed by setting the `build.dana.io/rebuild-request` annotation to the requested output tag. The operator uses the ImageBuild's configured Git source and build settings. `spec.output.image` names the output repository without a tag. Capp-owned webhook ingress is defined in [Phase 6](../phase-6/hld.md#architecture).

**References:** [delivery plan](../plan.md), [requirements](../requirements.md), [research](../research.md), [Phase 1 image tracking contract](../phase-1/lld.md#image-update-configuration)

## Build and output contract

`spec.output.image` identifies a writable image repository and must not include a tag or digest. A rebuild request supplies the output tag:

| Trigger | Source revision and inputs | Output tag |
|---|---|---|
| New on-demand annotation request | ImageBuild configuration captured when the operator accepts the request | Required annotation value |
| Phase 6 Capp-backend webhook request | ImageBuild configuration captured when the operator accepts the request | Branch or Git tag name derived from the webhook `ref` |
| Existing Image Builder Operator provider webhook | Existing behavior and contract, unchanged by this feature | Existing behavior and contract, unchanged by this feature |

The Phase 6 webhook request selects an output tag only. Capp-backend derives the tag from the branch or Git tag name in the push event's `ref` and writes it to the request annotation. It does not pass a source revision to the operator; the build uses the Git revision configured on the ImageBuild when the operator accepts the annotation. Repeated pushes to the same ref reuse the same output tag.

The operator durably captures accepted request tags and the corresponding ImageBuild inputs in its own queue before clearing the annotation. Requests accepted during an active build remain queued with their captured inputs and tag. Reusing a tag may replace its image if registry policy permits. Successful builds record the published reference and digest when available; failures preserve the last successful observation.

## Responsibilities and flow

1. A caller or Capp-backend explicitly requests a rebuild by setting the request annotation to one valid output tag. Capp-backend targets the named ImageBuild directly; it does not discover ImageBuilds by repository or branch.
2. The operator validates the tag, captures the current ImageBuild inputs, and durably queues the request. It clears the annotation only after queue acceptance.
3. When the request reaches the front of the queue, the operator checks the captured Git source, creates a BuildRun, and publishes to the configured repository with the requested tag.
4. The existing operator provider webhook remains a separate, existing trigger path. Phase 5 does not replace it, route it through the new annotation, or change its provider HTTP behavior.
5. Capp image tracking discovers published tags and applies its existing rollout behavior.

## Reconciliation validation

Reconciliation checks access to the Git source and resolution of the configured revision without starting a build. A failed Git check blocks a queued rebuild. Registry push preflight is deferred; output readiness is reported as unverified and the actual build push is authoritative. Checks use available credentials, trust settings, and network path where possible; a successful Git check is a preflight signal, since access may change before a build runs.

## Decisions

- Remove build-on-spec-change behavior. ImageBuild stores desired build configuration; only explicit requests cause builds.
- Use a single tag-valued request annotation for the new rebuild path. Do not require callers to provide request IDs, timestamps, source snapshots, webhook refs, or commit fields in the annotation. The operator creates any internal queue metadata it needs.
- Keep the existing Image Builder Operator provider webhook path independent and unchanged. Phase 6 adds a separate Capp-backend HTTP endpoint that targets an ImageBuild and writes the requested tag annotation.
- Capp-backend maps branch and Git tag push refs to output tags by removing the `refs/heads/` or `refs/tags/` prefix. The resulting name must be a valid image tag. The source revision remains the ImageBuild's configured revision captured at operator acceptance.
- Keep tag validation and publication behavior in the operator. Registry policy determines whether an existing tag can be replaced.
- Defer registry push preflight. Provider-specific checks can produce false negatives and block builds that could publish successfully. Revisit a non-mutating JFrog check after supported endpoint layouts and credential forms are defined and verified.

## Failure behavior

- Invalid tags do not create a BuildRun.
- The request annotation is one slot. A writer must not overwrite a non-empty value; it reports a retryable conflict/full-request result and retries after the operator accepts and clears the current request.
- Registry, source, or build failures are reported as build failures and do not replace the last successful observation.
- Failed Git preflight checks are reported in readiness and prevent the requested BuildRun from starting. Registry access remains unverified; an actual push failure is reported as a build failure.
- Requests already accepted by the operator are queued and processed once. The annotation itself does not carry a webhook event identity or provide webhook-delivery deduplication after the tag has been consumed.

## Assumptions

- Registry credentials allow publishing to the configured repository; immutability is enforced by registry policy where required.
- Capp tracking is configured separately with compatible tag rules and registry access.
- The existing provider webhook path continues to work under its existing contract; its behavior is outside the new annotation request contract.
