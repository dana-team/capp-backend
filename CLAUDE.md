# Repository instructions

This repository is a Go + Gin multi-cluster API gateway.

## Commands

```bash
make build          # Build the server
make test           # Run the full test suite with race detection
make lint           # Run golangci-lint
make fmt            # Format Go code
make vet             # Run go vet
make tidy            # Run go mod tidy; CI requires no resulting diff
make build-cli      # Build cappctl
make build-capp-mcp # Build capp-mcp
```

Run the narrowest relevant tests while developing, then run `make test` and
`make lint` before handoff. Build commands apply the repository's required Go
build tags; tests, vet, and lint do not.

## Change rules

- Keep changes minimal and follow existing package patterns.
- Route or DTO changes must update `api/openapi.yaml`.
- Configuration changes must update the sample config and Helm values/templates.
- User-facing CLI changes must update `docs/cappctl.md`.
- Add or update tests for distinct project-owned behavior and regression cases.
- Do not commit, push, or create/update a pull request unless explicitly asked.

## Architecture pointers

- Server startup and routes: `cmd/server` and `internal/server`.
- Configuration and validation: `internal/config`.
- Authentication and authorization: `internal/auth`, `internal/authorization`,
  and `internal/middleware/policy`.
- Kubernetes cluster access: `internal/cluster`.
- Resource handlers: `internal/resources`.
- CLI: `internal/cli` and `cmd/cappctl`.
- MCP server: `internal/mcpserver` and `cmd/mcp`.
- Shared API DTOs: `pkg/api`.

Read the relevant package documentation under `docs/` before changing a
specialized subsystem, especially backend policy, desired state, cfunc, or
CLI behavior.

Detailed repository guidance is split under `docs/agent-guidance/`. Read only
the relevant guidance file when working on a specialized subsystem; do not
load unrelated guidance.
