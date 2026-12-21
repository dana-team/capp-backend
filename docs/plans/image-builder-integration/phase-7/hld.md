# CLI and MCP ImageBuild integration architecture

## Goal and scope

Enable authorized users and agents to create, update, inspect, request rebuilds for, and delete independent ImageBuild resources through the CLI and MCP surfaces. Both clients use the Phase 6 backend resource contract; the ImageBuild Operator remains responsible for build execution and trigger handling. This phase does not add a Capp-to-ImageBuild association, cross-cluster failover, logs, cancellation, or build-history reconstruction.

**References:** [delivery plan](../plan.md) — Phase 7, *CLI and MCP ImageBuild integration*; [requirements](../requirements.md); [Phase 6 HLD](../phase-6/hld.md#architecture); [Phase 5 HLD](../phase-5/hld.md#architecture); [Phase 3 HLD](../phase-3/hld.md#architecture)

## Architecture

### Components

| Component | Responsibility | Boundary |
|-----------|----------------|----------|
| CLI | Provides command-line access to ImageBuild configuration, observation, lifecycle, and supported rebuild requests. | Calls the backend using existing cluster, namespace, authentication, output, and error conventions; does not access Kubernetes or registries directly. |
| MCP server | Provides agent tools for the same ImageBuild capabilities and observations. | Uses the caller's authorization context and the same backend resource semantics as the CLI. |
| Shared API client and DTOs | Carries ImageBuild intent and backend responses consistently across the CLI and MCP. | Mirrors the Phase 6 API contract; does not create a second validation or lifecycle model. |
| Capp backend | Authorizes operations in the route-selected cluster and namespace, validates intent, manages the ImageBuild resource, and returns operator observations. | Does not execute builds, own trigger queues, provision credentials, or infer Capp relationships. |
| ImageBuild resource and Operator | Store build intent, execute builds, handle configured triggers and rebuild requests, and report build status and successful output. | Own build execution and trigger semantics; the clients only request supported actions and display observations. |

### Main flow

1. A user or agent selects the cluster and namespace and submits ImageBuild configuration through the CLI or MCP, including source/build mode, an untagged output repository, credential Secret references, and supported trigger configuration.
2. The CLI or MCP sends the request to the backend through the shared client contract, carrying the caller's authentication context.
3. The backend authorizes the caller for the selected namespace, validates the requested configuration and output ownership constraints, then persists intent and configures the ImageBuild resource.
4. The ImageBuild Operator observes the resource and executes builds in response to explicit requests or configured push events; configuration changes alone do not start a build. The client reports accepted configuration as desired state, not as a successful build or deployment.
5. The user or agent reads the ImageBuild through the CLI or MCP. The backend returns non-sensitive configuration and operator status; the CLI provides a human-readable summary, and both clients preserve the complete response for automation.
6. For an on-demand rebuild, the client submits the required output tag. The backend forwards the request; the client does not track trigger queues or claim that a build has started or completed.
7. A Capp independently consumes the successful published registry reference through existing static-image or tracking behavior. ImageBuild status and Capp rollout status remain separately observable.

## Key decisions

### Use one ImageBuild resource model across CLI and MCP

Both surfaces expose the independent, namespaced resource defined by Phase 6, using the same shared DTOs, backend routes, authorization behavior, and status fields. Configuration and lifecycle operations stay grouped with ImageBuild rather than being embedded in Capp commands or tools. This keeps agent and scripted workflows consistent with the backend and leaves resource placement explicit.

### Report accepted intent separately from build outcome

A successful create, update, or rebuild request means the backend accepted the operation. Build progress, failures, and the latest successful image come from subsequent backend observations. A published image does not imply that any Capp has pulled or rolled out that image.

### Keep clients thin at security and validation boundaries

Clients pass credential Secret names as references and never read, transmit, or display secret contents. Backend authorization and validation remain authoritative; CLI-side checks may improve flag usability but do not replace backend decisions. MCP forwards the caller's identity through the existing backend path rather than using server-owned cluster credentials.

**Tradeoff:** Backend validation errors can require a round trip before the user sees some invalid configurations, but the CLI and MCP remain aligned with the authoritative API contract.

### Preserve operator ownership of triggers and lifecycle observations

The CLI and MCP may submit the on-demand rebuild request supported by the backend contract, separately from durable ImageBuild configuration. The configured `onPush` trigger and annotation-based rebuild requests are mutually exclusive for one ImageBuild; OnPush builds pin their source revision and output tag to the pushed commit SHA. Clients do not implement retries, cancellation, queueing, event deduplication, or history reconstruction. Status fields remain read-only operator observations, and deletion is an explicit ImageBuild operation independent of Capp lifecycle.

## Failure and security boundaries

Authorization denials, invalid configuration, conflicting active output ownership, and backend or cluster write failures surface as command or tool errors. Build, registry, dependency, trust, and credential failures appear as ImageBuild observations and remain distinct from client operation errors. Responses and errors may include credential reference names when needed but never Secret values. Unsupported actions or backend versions fail through the normal error path rather than silently changing the requested operation.

## Rollout stages

1. **Expose ImageBuild lifecycle through the CLI** — Add the CLI surface for configuring, observing, requesting supported rebuilds, and deleting the Phase 6 resource.
2. **Expose the same resource through MCP** — Add agent tools using the shared client contract and caller authorization context.
3. **Align human-readable and structured observations** — Present concise status summaries while retaining the complete non-sensitive backend response for automation.
