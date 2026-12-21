# CLI and MCP ImageBuild integration tasks

**Goal:** Let users and agents configure and inspect independent ImageBuild resources, request supported rebuilds, and delete resources through `cappctl` and MCP while preserving the distinction between accepted requests and observed build results.

**Delivery phase:** [Image builder integration delivery plan](../plan.md) — 7: CLI and MCP ImageBuild integration

## Tasks

### T01 — Manage ImageBuild resources with cappctl

**Problem:** Users cannot manage the Phase 6 ImageBuild resource through the CLI, so they cannot configure source builds or inspect build observations using the established cluster, namespace, authentication, and output conventions.

**Outcome:** Add ImageBuild list, get, create, full-replacement update, rebuild-request, and delete commands backed by a shared ImageBuild DTO and API client, with human-readable summaries and complete structured responses.

**Depends on:** [Phase 6 T01](../phase-6/tasks.md#t01--expose-the-namespaced-imagebuild-resource) for the ImageBuild resource routes and response contract; [Phase 6 T02](../phase-6/tasks.md#t02--support-explicit-on-demand-rebuild-requests) for the rebuild-request route.

**Done when:**

- Commands use the selected cluster, namespace, and authenticated backend client, and preserve backend authorization, validation, conflict, not-found, and transport failures as command errors.
- Create and update send the Phase 6 intent fields; update is full replacement, Secret fields contain names only, and operator status is never sent as intent.
- Rebuild requests use the separate action with a valid output tag; they are not create/update fields. Explain that `onPush` and annotation rebuild requests are mutually exclusive, and OnPush pins source revision and output tag to the pushed commit SHA.
- Rebuild requires a valid output tag and reports acceptance only; missing or partial status does not imply build completion, and a published image does not imply Capp rollout.
- Human-readable output summarizes only returned configuration and observations; JSON/YAML preserves the complete non-sensitive response, including warnings and partial or unknown status fields.
- `docs/cappctl.md` documents the ImageBuild lifecycle commands and demonstrates configuration, status inspection, rebuild acceptance, and deletion.
- Focused CLI and shared-client tests cover route and payload mapping, replacement semantics, error propagation, structured output, sensitive-data boundaries, and observation summaries.

### T02 — Manage ImageBuild resources through MCP

**Problem:** Agents have no MCP tools for the Phase 6 ImageBuild resource, preventing authorized automation from managing the same build intent and observations available through the CLI.

**Outcome:** Add MCP list, get, create, full-replacement update, rebuild-request, and delete tools that use the shared ImageBuild client and return the complete non-sensitive backend response under the caller's authorization context.

**Depends on:** [T01 — Manage ImageBuild resources with cappctl](#t01--manage-imagebuild-resources-with-cappctl), which establishes the shared DTO and API client; [Phase 6 T01](../phase-6/tasks.md#t01--expose-the-namespaced-imagebuild-resource) for the resource routes and response contract; [Phase 6 T02](../phase-6/tasks.md#t02--support-explicit-on-demand-rebuild-requests) for the rebuild-request route.

**Done when:**

- Tool inputs explicitly identify cluster and namespace, and each operation uses the authenticated backend client resolved from the caller context without server-owned cluster credentials.
- Tool descriptions explain full replacement, Secret-name-only references, and that successful create, update, or rebuild calls acknowledge accepted requests rather than build outcomes.
- Tool descriptions explain that `onPush` and annotation rebuild requests are mutually exclusive, and that OnPush pins the build source and output tag to the pushed commit SHA.
- Tool outputs preserve the shared response, including warnings and partial status; backend authorization, validation, conflict, not-found, and transport failures are tool errors.
- Returned observations distinguish a failed build from the last successful image and never claim Capp rollout success; absent or partial fields produce no inferred state.
- MCP tool documentation describes supported operations and their limits, including the absence of logs, cancellation, queue management, and build-history reconstruction.
- Focused MCP tests cover target and route mapping, serialization equivalence with the CLI, caller authorization propagation, errors, and accepted-request versus observed-build semantics.
