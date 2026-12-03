# CLI and MCP image updater integration contracts

## Goal and scope

Expose the Phase 2 Capp image-source configuration and operator observations through `cappctl` and `capp-mcp`. A successful write means the backend accepted desired state; it does not mean registry resolution, image pull, or rollout succeeded.

**Delivery phase:** [Image builder integration delivery plan](../plan.md) — 3: CLI and MCP image updater integration

## Deliverables

### Shared client image-source contract

The CLI and MCP use the shared `pkg/api/capps` DTOs and existing Capp REST routes. They do not introduce client-side registry calls, credential reads, tag selection, or rollout decisions.

#### Shared client image-source contract

- Create and update requests represent exactly one image mode: static `image`, or `imageUpdate` with `containerName`, `repository`, `credentialsSecretRef`, and exactly one of `tag` or `semver`.
- The client sends `credentialsSecretRef` as a same-namespace Secret name and never sends or displays Secret data.
- Reads preserve the backend response, including configured `imageUpdate`, read-only `status.imageUpdate`, rollout status, and applicable drift information.
- Backend validation and authorization errors are returned unchanged through the existing client error path; clients do not duplicate validation rules that could diverge from the API.
- Older backends that reject `imageUpdate` remain ordinary command/tool failures; the clients do not silently fall back to static-image behavior.

#### Shared client image-source acceptance cases

- Static and tracked requests round-trip through create/update and get without a client-side registry call.
- Invalid mutually exclusive fields are rejected by the backend and surfaced as a failed command/tool call.
- A successful tracked write is reported as accepted desired state even when the subsequent status contains `NoMatchingTag`, `ManifestNotFound`, credential, or rollout failure conditions.
- Returned status never contains Secret values.

### `cappctl` image tracking

Extend the existing `capps` create, update, get, and output behavior so scripted users can configure and inspect image tracking using the existing cluster, namespace, authentication, output, and error conventions.

#### `cappctl` image tracking contract

- Create and update expose fields for repository, credential Secret name, exact tag, SemVer range, and optional SemVer prefix; the command rejects conflicting selector flags before sending a request.
- Switching source mode is represented in the full Capp request: tracked mode omits the static image, and static mode omits `imageUpdate`.
- `get capps` table and wide output identify static versus tracked configuration and show non-sensitive selected tag, resolved digest, resolution condition, and rollout outcome when present.
- JSON and YAML output remain faithful to the API DTO and include the complete non-sensitive `imageUpdate` configuration and `status.imageUpdate` observation.
- Command errors use the existing nonzero exit and stderr behavior; successful writes do not claim deployment completion.
- Existing Capp flags and output for unrelated configuration remain compatible.

#### `cappctl` image tracking acceptance cases

- Create and update accept an exact tag and a SemVer selector with prefix, and reject both selectors together.
- `get` displays a configured tracked source whose registry observation is pending or failed without treating the observation as absent.
- A resolved digest with an unhealthy rollout shows both facts independently.
- Static Capp create/update/get behavior and existing output formats remain unchanged when image tracking is omitted.
- Unauthorized create, update, and get operations fail through the existing authentication/authorization path without leaking credential content.

### `capp-mcp` image tracking tools

Extend the existing Capp ToolSet so agents can create, update, and inspect image tracking through the same backend routes and authorization context as the CLI.

#### `capp-mcp` image tracking contract

- Existing Capp create/update/get tools accept the shared image-source fields and document that `image` and `imageUpdate` are mutually exclusive.
- Tool schemas make selector exclusivity and credential-reference semantics discoverable without accepting Secret values.
- Tool responses return the backend DTO, including configured intent, `status.imageUpdate`, rollout state, and drift where the route provides it.
- Tool errors preserve backend authorization, validation, and write-failure semantics; a successful write is not described as a completed rollout.
- MCP requests forward the caller bearer token through the existing `Backend` client and do not use a server-owned Kubernetes credential for resource access.

#### `capp-mcp` image tracking acceptance cases

- An agent can create and update static or tracked Capps using the existing Capp tools and receives the same response shape as the REST API.
- Invalid source combinations produce a tool error before a successful result is returned.
- A read returns resolution and rollout conditions independently, including failed observation without exposing Secret data.
- Authorization is enforced by the backend for each tool call; a denied call does not reveal resource or credential details.
- Existing non-image Capp tools and their schemas remain compatible.

## Assumptions

- The Phase 2 backend routes and shared `pkg/api/capps` types are the source of truth for field names and response shapes.
- The repository’s existing `capps` CLI command and `CappToolSet` remain the owning extension points; no separate image-tracking command or MCP ToolSet is required unless an approved API usability decision adds one.
- Human-readable table columns may summarize status, while JSON/YAML and MCP responses retain the backend fields needed for automation.
- CLI and MCP implementation changes, tests, and reference documentation are proposed work; this draft establishes neither implementation nor validation status.
