# Frontend ImageBuild integration architecture

## Goal and scope

Enable authorized users to configure, inspect, request builds for, and delete independent ImageBuild resources in the frontend. The frontend uses the backend's selected-cluster and namespace resource boundary; the Image Builder Operator executes builds. Capp image configuration and rollout remain independent. Logs, cancellation, queue management, build-history reconstruction, and cross-cluster failover are outside this design.

**References:** [Delivery plan](../plan.md#plan-phases) — Phase 8, *Frontend ImageBuild integration*; [requirements](../requirements.md); [Phase 6 backend architecture](../phase-6/hld.md#architecture) and [resource contract](../phase-6/lld.md#imagebuild-api-resource); [Phase 5 build and output contract](../phase-5/hld.md#build-and-output-contract); [Phase 7 client architecture](../phase-7/hld.md#architecture).

## Architecture

### Components

| Component | Responsibility | Boundary |
|-----------|----------------|----------|
| ImageBuild management views | Let users select a resource, edit build intent, request a supported rebuild, inspect observations, and confirm deletion. | A standalone resource experience; it does not create an association with a Capp. |
| Frontend API and query layer | Send authenticated resource operations and refresh observations for the selected cluster and namespace. | Backend responses are authoritative; cached observations are scoped to the selected resource and are not durable desired state. |
| Capp backend | Authorize and validate operations, persist intent, manage the named ImageBuild, and return operator observations. | Does not execute builds or provision credentials or infrastructure. |
| ImageBuild and its Operator | Hold build configuration, process supported triggers, publish images, and report observations. | Own build execution and trigger state; the frontend does not infer them. |
| Capp deployment path | Consume a configured registry image and report its own resolution and rollout. | Independent of ImageBuild placement, lifecycle, and build status. |

### Main flow

1. A user selects a cluster and namespace and opens the ImageBuild list or a named resource. The frontend requests authorized resources in that context and displays loading, empty, and error states.
2. The user creates or edits build intent, including source, build mode, an untagged output repository, and credential Secret references. The frontend submits the configuration to the backend without initiating a build.
3. The backend authorizes and validates the request, persists the accepted intent, and configures the ImageBuild. The frontend presents any returned warnings and treats acceptance as configuration saved, not build success.
4. The user supplies an output tag and requests an on-demand build, or an authenticated Git webhook sender addresses the ImageBuild through the Capp backend with an output tag. Both paths use the same backend rebuild-request mechanism. The backend accepts or rejects the request; acceptance is distinct from subsequent operator observations.
5. The frontend refreshes the resource after mutations and while the user inspects status. It displays available conditions, build references, trigger observations, and the latest successful output, including absent or partial status without inventing an outcome.
6. A user independently configures a Capp to consume the published registry reference. Capp tracking and rollout observations remain in their own context and do not follow automatically from a successful build.
7. A user confirms deletion of an ImageBuild. The backend deletes that resource; the frontend does not imply that Capps or published images were deleted.

## Key decisions

### Manage ImageBuild independently

Use a dedicated resource experience following the frontend's existing list, detail, and edit patterns. Cluster and namespace identify the build location explicitly. A published image is the handoff to separately configured Capps, including Capps in other supported clusters.

**Tradeoff:** Users coordinate the output reference and Capp image configuration themselves; the frontend cannot derive a Capp relationship from ImageBuild status.

### Separate desired configuration, trigger requests, and observations

Create and edit manage durable build intent; the on-demand build action is separate and requires a tag. The edit experience preserves the complete intended configuration because backend updates replace it, and it never sends read-only status as intent. Configuration changes alone do not start a build.

The frontend supports on-demand requests by submitting an output tag to the backend. The Capp backend's Git webhook handler also submits an output tag through this same rebuild-request mechanism, using its separately configured authentication and targeting the named ImageBuild. Both paths use the ImageBuild's configured source captured when the operator accepts the request. The frontend does not handle webhook authentication or provision or reveal the backend's token.

The frontend does not offer or configure the Image Builder Operator's separate OnPush provider-webhook mode. It submits on-demand rebuild requests through the same path regardless of OnPush configuration and does not add a mode-specific client-side guard. The Image Builder Operator policy controls whether OnPush is enabled and reports when that trigger is disabled. Configuration edits follow the backend's desired-state flow; the frontend does not add special handling for OnPush.

### Show observed outcomes without inference

A successful write or rebuild request means the backend accepted it, not that a build started or succeeded. The frontend distinguishes current build failure from the last successful published image and does not infer Capp rollout from publication. Missing, stale, or unavailable observations remain visibly unknown; refresh failures do not turn cached data into current status.

### Keep authorization and secrets at the backend boundary

The frontend sends the user's existing authentication context and refers to user-supplied Secrets by name. It does not retrieve or display Secret values for ImageBuild configuration. Backend authorization and validation remain authoritative even when the frontend provides usability checks or hides unavailable actions.

## Failure behavior

Authorization, invalid configuration, output ownership conflicts, unsupported operations, and transport or cluster write failures appear as operation errors. A full request slot or operator queue is reported as retryable; the frontend does not silently retry or claim acceptance. Operator-reported source, credential, trust, build, and registry failures appear as build observations, separate from API errors. An unavailable backend or partial status must not be presented as an empty resource list or a successful build.

## Rollout stages

These stages map to [Phase 8, Frontend ImageBuild integration](../plan.md#plan-phases), and depend on the Phase 6 backend contract.

1. **Manage build intent** — Expose scoped resource navigation and configuration with the independent ImageBuild lifecycle.
2. **Request and observe builds** — Add the supported explicit request and distinguish its acceptance from operator-reported progress and output.
3. **Connect the user journey to deployment** — Present the published registry reference as an independent input to existing Capp image configuration and status.
