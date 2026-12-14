# Image Builder Operator rebuild tag architecture

## Goal and scope

Treat ImageBuild as a build blueprint. Configuration changes alone do not start builds; an explicit annotation or webhook request does. `spec.output.image` names the output repository without a tag. Annotation requests provide a tag; webhook requests use the full commit SHA as the tag. Capp webhook ingress is defined in [Phase 6](../phase-6/hld.md#architecture).

**References:** [delivery plan](../plan.md), [requirements](../requirements.md), [research](../research.md), [Phase 1 image tracking contract](../phase-1/lld.md#image-update-configuration)

## Build and output contract

`spec.output.image` identifies a writable image repository and must not include a tag or digest. Each build publishes one request-selected tag:

| Explicit trigger | Source revision | Output tag |
|---|---|---|
| Annotation request | Configured Git revision | Required request tag |
| Webhook request | Revision supplied by the webhook trigger | Full commit SHA |

Updating build inputs does not trigger a build. A later explicit request uses the current inputs; a request already accepted for processing uses the inputs captured when it was accepted.

Reusing a tag may replace its image if registry policy permits. Successful builds record the published reference and digest when available; failures preserve the last successful observation.

## Responsibilities and flow

1. A caller explicitly requests a build through the supported annotation or webhook path.
2. The ImageBuild Operator processes the request, selects its source revision and output tag, then builds and publishes.
3. `capp-backend` appends each validated webhook event to the named ImageBuild's bounded request annotation. The existing operator provider handler also remains available: it parses and authenticates provider deliveries, then appends them using the same request format. The operator controller consumes requests from the annotation through its single durable queue.
4. Capp image tracking discovers published tags and applies its existing rollout behavior.

## Reconciliation validation

Reconciliation checks access to the configured Git source and resolution of its configured revision without starting a build. A failed Git check blocks a build request. Registry push preflight is deferred; output readiness is reported as unverified and the actual build push is authoritative. Checks use available credentials, trust settings, and network path where possible; a successful Git check is a preflight signal, since access may change before a build runs.

## Decisions

- Remove build-on-spec-change behavior. ImageBuild stores desired build configuration; only explicit requests cause builds.
- Keep the Image Builder Operator webhook implementation unchanged. Capp backend ingress is responsible for receiving the defined Git webhook and targeting the ImageBuild directly.
- Keep tag validation and publication behavior in the operator. The operator validates required request tags; registry policy determines whether an existing tag can be replaced.
- Defer registry push preflight. Provider-specific checks can produce false negatives and block builds that could publish successfully. Revisit a non-mutating JFrog check after supported endpoint layouts and credential forms are defined and verified.

## Failure behavior

- Invalid effective tags do not create a build.
- Registry, source, or build failures are reported as build failures and do not replace the last successful observation.
- Failed Git preflight checks are reported in readiness and prevent the requested BuildRun from starting. Registry access remains unverified; an actual push failure is reported as a build failure.
- Duplicate requests and requests arriving during an active build follow the request deduplication and queueing contract in the LLD.

## Assumptions

- Registry credentials allow publishing to the configured repository; immutability is enforced by registry policy where required.
- Capp tracking is configured separately with compatible tag rules and registry access.
