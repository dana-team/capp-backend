# Frontend ImageBuild integration contracts

## Goal and scope

Let authorized users manage independent ImageBuilds, request builds, inspect operator observations, and choose an ImageBuild output repository when configuring Capp image updates. The selected cluster and namespace locate the ImageBuild. Logs, cancellation, queue management, build history, webhook setup, and cross-cluster failover are outside this phase.

**Delivery phase:** [Image builder integration delivery plan](../plan.md#plan-phases) — 8: Frontend ImageBuild integration

## Deliverables

### Scoped resource navigation and reads

Provide list and detail views in the selected cluster and namespace, independent of Capp navigation. Use the existing authenticated frontend API client and query patterns; backend responses determine access and resource state.
#### Scoped resource navigation and reads contract

- List via `GET /api/v1/clusters/{cluster}/namespaces/{namespace}/imagebuilds`; get appends `/{name}`. Require a selected cluster and namespace before requesting either route.
- Scope cached data and in-flight results to backend, cluster, namespace, and, for detail, name. Switching context must not display a previous target's data as the new target's data.
- Distinguish loading, a successful empty list, not found, access denied, and other request failures. An unsuccessful read is not an empty list.
- Refresh detail while it is being inspected and refresh affected list and detail data after mutations. If refresh fails, label any retained observation as stale or unavailable; do not present it as current.
- Preserve and present backend warnings and applicable drift information using existing frontend conventions. A warning accompanying a successful operation is not a failed operation.

#### Scoped resource navigation and reads acceptance cases

- Changing cluster, namespace, or name cannot show another target's resource as the current result, including when an earlier request finishes late.
- Empty, denied, unavailable, and not-found responses produce distinct states. A failed refresh identifies retained data as stale or unavailable.
- A successful write with a desired-state warning shows both the accepted operation and the warning.

### Build configuration

Create and edit durable build intent without starting a build. Support the source and build modes in the Phase 6 contract, including Buildfile and supported build-without-Buildfile capabilities.

#### Build configuration contract

- Create sends `POST` to the list route; edit sends `PUT` to the named route. Both send `name` and durable `spec`; PUT replaces the entire intent and omitted optional fields are cleared.
- Provide inputs for source, build mode, an untagged output repository, and applicable source and registry credential Secret names. Do not fetch or display Secret values. Backend validation and authorization are authoritative.
- Initialize edit from the complete returned intent and preserve fields the form does not edit, including existing `rebuild` and `onPush` configuration. Do not offer configuration of the operator's separate OnPush provider webhook. Never include status, warnings, drift, or transient request state in intent.
- Do not silently submit a partial replacement when the returned intent cannot be represented or safely preserved. Explain the limitation and leave the resource unchanged.
- Show backend validation, conflict, authorization, and transport errors against the operation. Preserve entered values for correction; on success describe configuration as saved, not a build as successful.

#### Build configuration acceptance cases

- Creating or editing configuration sends the selected target and complete intent without status or a rebuild request; saving alone does not request a build.
- Editing an existing resource preserves untouched optional intent, including OnPush settings; intentionally cleared supported fields are omitted or cleared according to backend replacement semantics.
- Unsupported intent that cannot be preserved blocks the replacement with an explanation. Invalid repository, mode, credential reference, ownership conflict, or denied writes remain visible errors with input retained.
- A credential field holds a Secret name and no Secret value is retrieved or displayed.

### On-demand build request

Offer a separate build request with a user-supplied output tag. Configuration changes and build requests have distinct outcomes

#### On-demand build request contract

- Send `POST /api/v1/clusters/{cluster}/namespaces/{namespace}/imagebuilds/{name}/rebuild` with JSON `{"tag":"<tag>"}`. Require a tag; backend validation is authoritative and the tag is not rewritten.
- Submit through the same action regardless of OnPush configuration; do not add a mode-specific frontend guard. The operator's OnPush and annotation trigger modes are mutually exclusive; backend and operator behavior remains authoritative.
- Describe a successful response as a request accepted by the backend, not as a started or successful build. Refresh observations after acceptance.
- Show an occupied request slot or full queue as a retryable error. Do not silently retry, overwrite a request, or claim acceptance on failure. Surface unsupported-operation and other backend errors.

#### On-demand build request acceptance cases

- A valid tag is sent unchanged to the selected named resource; missing or backend-rejected invalid tags do not produce an acceptance message.
- An OnPush-configured resource uses the same frontend action and displays the returned backend or operator outcome without a client-side mode guard.
- Accepted, retryable, denied, unsupported, and transport-failure responses remain distinct. A successful response does not report build start or completion.

### Build observations and Capp handoff

Show the operator's observations separately from request and configuration results. Make each ImageBuild's configured output repository available for selection in Capp Image Updater configuration.

#### Build observations and Capp handoff contract

- Display available `status.conditions`, `status.buildRef`, `status.lastBuildRunRef`, `status.buildRunCounter`, `status.latestImage`, and `status.onPush` observations when returned. Missing or partial fields are unknown or unavailable, not evidence of success or failure.
- Present operator-reported source, credentials, trust, build, and registry failures as observations separate from API errors. Label `latestImage` as the last successful output even when a later build failed; show the returned reference and digest when available.
- In the Capp form, provide an optional Image Updater section with an ImageBuild output repository dropdown. Scope the ImageBuild choices by a user-selected source cluster and namespace, which may differ from the Capp's deployment target.
- Populate the Capp Image Updater repository field from the selected ImageBuild's configured output repository (`spec.output`), without adding a tag or digest. The user separately selects the tracked container and configures registry credentials and tag or SemVer selection.
- Treat this as a form convenience only: save the Capp through its existing configuration flow and do not create an ImageBuild association or change the ImageBuild. ImageBuild status and build success do not determine the repository choice or imply Capp registry resolution or rollout.
- Keep the existing published `latestImage` observation available for inspection, but do not use it as the Image Updater repository dropdown value.

#### Build observations and Capp handoff acceptance cases

- Missing or partial status does not fabricate an outcome; an operator failure and a previous successful image are displayed independently.
- The dropdown lists configured output repositories for the selected ImageBuild source cluster and namespace; selecting one populates the repository without a tag or digest.
- Changing the ImageBuild source cluster or namespace cannot leave choices from the previous scope visible as current. Read failures remain distinct from an empty list.
- A Capp can use an ImageBuild output repository from a different supported cluster; the choice does not associate or mutate the ImageBuild. The ImageBuild view does not report a Capp rollout as successful from build status.

### Explicit deletion

Allow a user to confirm deletion of the selected ImageBuild independently of Capp resources.

#### Explicit deletion contract

- Require confirmation identifying the resource and its cluster and namespace before sending `DELETE` to the named route. Cancellation sends no request.
- On success refresh the scoped list and remove the deleted detail from current presentation. Surface returned warnings and failures; do not imply deletion of Capps or published images.

#### Explicit deletion acceptance cases

- Cancel sends no delete; confirmation targets only the selected resource. A denied or failed delete remains an error and does not remove it from the view as if successful.
- Successful deletion returns to an updated list and communicates any backend warning without claiming published artifacts or Capps were deleted.
