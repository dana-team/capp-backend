# build and contribution

# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Commands

```bash
make build           # Build server binary → bin/server
make run             # Run locally with default config (config/config.yaml)
make test            # Unit tests with race detection (go test -v -race ./...)
make test-cover      # Generate HTML coverage report
make lint            # golangci-lint
make fmt             # gofmt
make vet             # go vet
make tidy            # go mod tidy (CI fails when it produces a diff)
make docker-build    # Build Docker image
make build-cli       # Build cappctl CLI binary → bin/cappctl
make build-capp-mcp  # Build capp-mcp binary → bin/capp-mcp
make run-capp-mcp    # Run capp-mcp against a local backend on :8080
make fetch-ui        # Re-download the embedded Scalar bundle (internal/server/ui/scalar.min.js)

go test -race -run TestConvertCoverage ./internal/resources/namespaced/capps/   # single test
```

`make build`/`run`/`build-cli`/`build-capp-mcp` run `fmt` and `vet` first. CI is split by path into three workflows: `test.yaml` (server; vets, lints and tests everything **except** `internal/cli`, `cmd/cappctl`, `internal/mcpserver`, `cmd/mcp`, plus `helm lint` and a `go mod tidy` diff check), `test-cli.yaml` (`./internal/cli/... ./cmd/cappctl/...`, also cross-builds Windows), and `test-capp-mcp.yaml` (`./internal/mcpserver/... ./cmd/mcp/...`). `make test` runs all of them locally. In each workflow the lint/test job and the build job run in parallel; the build job compiles the binary on the runner and packages it with the Dockerfile's `prebuilt` stage (`--build-arg BINARY=prebuilt`, copies `dist/<binary>`), and the release Docker jobs do the same. Go caching goes through `.github/actions/setup-go`, which keys the module + build cache per job (`cache-key`); do not switch back to setup-go's `cache: true`, whose single go.sum key makes jobs overwrite each other's build cache. Don't add `type=gha,mode=max` BuildKit caches for the Go images: their layers filled the 10 GB repo cache and evicted the Go caches. Local `docker build` (default `BINARY=builder`) compiles from source with BuildKit cache mounts. Every server build (`make build`/`run`, `deploy/Dockerfile`, the build steps in `test.yaml` and `release.yaml`) passes `-tags=nomsgpack,grpcnotrace` to drop gin's MessagePack codec and grpc's `x/net/trace` import (binary about 8% smaller); a new place that builds `cmd/server` needs the same tags. Tests, vet and lint run without them.

## Contribution Workflow

- **Commits and PR titles** use Conventional Commits with a scope: `feat(capps): ...`, `fix(authorization): ...`, `test(auth): ...`, `build(deps): ...`, `ci: ...`. Scopes in use: `capps`, `cappctl`, `mcp`, `namespaces`, `authorization`, `auth`, `cfunc`, `docs`, `helm`, `deps`. A PR is one squashed commit whose subject equals the PR title; review fixes are amended into it, not stacked as extra commits.
- **Merging** is done by Prow (`dana-prow-ci`): it needs an LGTM review plus approval from an `OWNERS` approver, then merges by itself. Releases are cut by pushing a `v*.*.*` tag (`release.yaml`).
- **A feature PR carries its own docs.** A route or DTO change updates `api/openapi.yaml` and this file in the same PR; a config change updates `config/config.yaml`, `helm/capp-backend/values.yaml` and the chart templates; a route agents should reach adds a `capp-mcp` tool; a user-facing CLI change updates `docs/cappctl.md`.
- **PR body** follows `## Summary` (or `## Why` / `## What` / `## How` for a larger change) → `## Breaking config changes` (a table of Helm values, only when needed) → `## Review focus` (the one decision the reviewer should check) → `## Testing`. The Testing section names the commands run (`make lint`, `TZ=UTC go test ./...`) and states plainly what was **not** verified (for example "not run against a real operator").
- **Large features are split into a stack** of small PRs, one layer each, in the order: dependency bump → API types/DTOs → endpoints → safety fixes → cappctl → capp-mcp. Each body ends with a `## Stack` list ("Part 3 of 6. Merge in order."). CI runs only on PRs that target `main`, so the upper parts of a stack must be verified locally.
- **Review comments** here are about behavior under failure and retry (a partial failure followed by a repeated request, two writes in the same second, a CI path filter that misses a moved package), not style. Answer each with the fixing commit and the new behavior.

