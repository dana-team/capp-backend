# CLI and MCP image updater integration architecture

## Goal and scope

Enable authorized users to configure, inspect, and manage Capp image tracking through the CLI and MCP surfaces using the Phase 2 backend contract. This phase does not resolve registry tags, deploy images, or add a separate tracking model.

**References:** [delivery plan](../plan.md) — Phase 3, *CLI and MCP image updater integration*; [requirements](../requirements.md); [Phase 1 HLD](../phase-1/hld.md#architecture); [Phase 2 HLD](../phase-2/hld.md#architecture)

## Architecture

### Components

| Component | Responsibility | Boundary |
|-----------|----------------|----------|
| CLI | Exposes image-source configuration and observed tracking status for scripted and interactive use. | Calls backend APIs; does not access registries or cluster resources directly. |
| MCP server | Exposes the same authorized configuration and observation capabilities as tools for agent workflows. | Reuses backend authorization and response semantics. |
| Capp backend | Validates requests, applies Capp desired state, and returns operator and desired-state observations. | Owns API authorization and lifecycle semantics. |
| Container App Operator | Resolves the configured image reference and applies the selected digest. | Owns registry access and rollout reconciliation. |

### Main flow

1. A user or agent selects a static image or image-tracking configuration through the CLI or MCP.
2. The CLI or MCP sends the request to the backend using the existing Capp API and authorization context.
3. The backend validates the mutually exclusive image-source mode and writes the Capp desired configuration.
4. The operator observes tracking configuration, resolves the selected image, and updates the derived workload image.
5. The CLI or MCP reads backend responses to show configured intent, registry-resolution state, rollout state, and applicable desired-state drift.

## Key decisions

### Keep CLI and MCP contract-aligned

Both surfaces use the backend’s image-source fields, validation, authorization, and status model rather than implementing separate tracking behavior. This keeps scripted and agent workflows consistent with the API and frontend.

### Treat writes as desired-state operations

A successful configure command confirms that the backend accepted the desired policy, not that a registry image was resolved or deployed. Status and follow-up reads provide the observed outcome.

## Failure and security boundaries

Invalid source combinations, unauthorized requests, and backend write failures are returned as command/tool errors. Registry, credential, tag-selection, and rollout failures remain operator observations and do not cause the CLI or MCP to expose secret content. The surfaces pass credential references only; they do not provision or inspect credentials.

## Assumptions

- Existing CLI and MCP authorization and Capp resource conventions can carry the Phase 2 image-tracking fields and status.
