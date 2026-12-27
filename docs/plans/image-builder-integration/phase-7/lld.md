# CLI and MCP ImageBuild contracts

## Goal and scope

Expose the Phase 6 independent ImageBuild resource through `cappctl` and MCP with matching create, replace, read, list, rebuild-request, and delete behavior. Both clients use the shared backend API and preserve the caller's cluster, namespace, and authorization context. They report operator observations without implying a build or Capp rollout has completed.

**Delivery phase:** [Image builder integration delivery plan](../plan.md) — 7: CLI and MCP ImageBuild integration

**Architecture:** [Phase 7 HLD](hld.md#architecture); [Phase 6 HLD](../phase-6/hld.md#architecture); [Phase 6 contracts](../phase-6/lld.md#imagebuild-api-resource); [Phase 5 HLD](../phase-5/hld.md#architecture); [requirements](../requirements.md)

## Deliverables

### Shared API client and resource model

Both surfaces use one ImageBuild DTO and the Phase 6 API. This keeps resource intent, observations, and backend behavior consistent.

#### Shared API client and resource model contract

- List/create use `/api/v1/clusters/{cluster}/namespaces/{namespace}/imagebuilds`; get/PUT/delete append `/{name}`; rebuild requests POST to `/{name}/rebuild`.
- Create and PUT send `name` and durable `spec` using Phase 6 fields and enum values: `source`, `buildFile`, `output`, and optional `rebuild`, `onPush`, and `gitWebhook` trigger configuration. `gitWebhook` contains a namespace Secret name and key; clients never send Secret values. OnPush configuration requires `rebuild.mode` to be `OnPush` together with `onPush`; this durable mode is not a rebuild request. `gitWebhook` cannot be combined with `onPush`. The output image is an untagged repository. PUT is full replacement; omitted optional intent is cleared. Rebuild requests and their tags are a separate action and are never included in create or PUT intent.
- `onPush` is a distinct trigger mode, mutually exclusive with annotation-based rebuild requests and `gitWebhook` for one ImageBuild. OnPush builds pin both the BuildRun source revision and output tag to the pushed commit SHA; clients preserve this configuration and describe its behavior without changing it.
- Responses retain `name`, `namespace`, non-sensitive `spec`, optional read-only `status`, and returned list/drift/warning fields. Operator status is never sent back as intent.
- Rebuild is a separate action requiring a valid `tag`; the backend writes it to the Phase 5 single-slot rebuild-request annotation. A different pending tag or a full operator queue is an error that can be retried. A successful response indicates request acceptance only, not build start or completion.
- Requests use the caller's existing authenticated backend client. Clients do not access Kubernetes, registries, or Secret data.

#### Shared API client and resource model acceptance cases

- CLI and MCP serialize equivalent intent to the same routes and preserve the same response fields.
- Omitted optional PUT fields clear previous intent. Backend validation, authorization, conflict, and transport errors remain errors.
- Secret values are neither accepted as credential fields nor returned; reference names may appear in configuration.

### `cappctl` ImageBuild lifecycle

Provide an `imagebuilds` resource command following existing resource-command conventions for cluster and namespace selection, authentication, rendering, and errors. Human-readable output summarizes configuration and observed build state; JSON/YAML output retains the complete non-sensitive backend response.

#### `cappctl` ImageBuild lifecycle contract

- Expose list, get, create, full-replacement update, rebuild request, and explicit delete as `imagebuilds` resource commands. Use existing cluster/namespace selection, authentication, output, and error conventions.
- Human-readable output summarizes desired configuration and returned conditions/latest successful image. JSON/YAML retains the complete non-sensitive response, including partial or unknown status fields.
- Local validation supports argument usability only; backend validation is authoritative. Standard command errors preserve backend failures.
- Configuration help and examples explain that `onPush` and annotation rebuild requests are mutually exclusive, and that OnPush pins source revision and output tag to the pushed commit SHA.

#### `cappctl` ImageBuild lifecycle acceptance cases

- Lifecycle commands use the selected cluster and namespace; missing required selectors fail before a request, and backend failures remain command errors.
- Partial or absent status is not inferred. Build failure is shown as an ImageBuild observation, distinct from command/API failure; rebuild success is described as accepted only.

### MCP ImageBuild tools

Expose the same lifecycle capabilities as MCP tools, using the authenticated backend client resolved from the caller context. Tool inputs make cluster and namespace explicit and return the shared response shape for automation.

#### MCP ImageBuild tools contract

- Provide list, get, create, full-replacement update, rebuild-request, and delete tools matching the CLI and Phase 6 routes. Inputs include explicit cluster and namespace.
- Tool descriptions document full replacement, Secret-name-only references, and the distinction between accepted requests and build outcomes.
- Tool descriptions document the mutually exclusive trigger modes and OnPush's pushed-commit source and output pinning.
- Return the complete non-sensitive response, including status and warnings. Use tool errors for backend failures and the caller's existing identity; do not substitute server credentials.

#### MCP ImageBuild tools acceptance cases

- Each tool uses its supplied target and maps to the corresponding backend operation; authorization, validation, conflict, not-found, and transport failures are tool errors.
- Create/update match CLI serialization and replacement behavior, including the `gitWebhook` reference. Rebuild output indicates acceptance; later reads provide operator observations.

### Aligned observations

- Both surfaces distinguish accepted backend operations from operator build outcomes. They derive summaries only from returned status and do not infer success from missing or partial fields.
- A build failure remains distinct from the last successful image when both are present. Image publication does not imply registry resolution or Capp rollout.
- Logs, cancellation, queue management, deduplication, and build-history reconstruction remain unavailable; the only supported action is the Phase 6 rebuild request.

#### Aligned observations acceptance cases

- Equivalent responses communicate the same desired-state/build-outcome distinction; missing status produces no fabricated state.
- A failed build does not relabel the last successful image, and neither surface reports Capp rollout success based on ImageBuild status.
