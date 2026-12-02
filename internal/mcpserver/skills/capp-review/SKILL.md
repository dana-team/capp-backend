---
name: capp-review
description: Review an application's source code, Dockerfile and config and report whether it is ready to run as a Capp (a Knative-based service on RCS). Use before a first deploy or when a Capp misbehaves in ways that point at the code. Reports only; never edits files.
---

# Capp readiness review

A Capp runs the container as a Knative service: it receives traffic over HTTP
on one port, scales with requests (to zero when idle), and replaces its pods on
every change. Code written for a long-lived VM often breaks under those rules.
This review finds where.

**Report only.** Do not edit, create or delete files, and do not open pull
requests. The user decides what to change.

## Steps

1. Find the entry point, the HTTP server setup, the Dockerfile (or other image
   build), and configuration loading. Read them before judging.
2. Call `capp_sizes` to know the size presets (small, medium, large) the app
   must fit, if you have access to a cluster. If the call fails, say so and
   judge sizing from the code alone.
3. Go through every check below. For each one, decide pass, warning or
   failure, and note the file and line that shows it.
4. Write the report (format at the end).

## Checks

### Port
- The server listens on the port from the `PORT` environment variable, or on
  a port that can be configured, not one hard-coded deep in the code.
- The port is not one Knative reserves: 8008, 8012, 8013, 8022, 9090, 9091.
  capp-backend rejects those in `containerPort`.
- It listens on all interfaces (`0.0.0.0` or `::`), not `localhost`.
- gRPC or HTTP/2 cleartext servers need the container port named `h2c`.
  Neither capp-mcp nor capp-backend can set a port name (they only keep one
  that exists), so report it as a step the user's platform team must do on
  the Capp outside these tools.

### State and storage
- No data the app needs later is kept on the local filesystem or in process
  memory. Pods are replaced on every new revision and removed when scaled to
  zero, so that data is lost. Durable data belongs in a database, object
  store, or an `nfsVolumes` mount.
- Sessions, caches and locks that must be shared across replicas live outside
  the process (several replicas run at once).
- Writes to temporary files go under a writable path (`/tmp`); the rest of the
  filesystem may be read-only.

### Startup and shutdown
- Start-up is fast: after scale-to-zero, the first request waits for it.
  Flag heavy work at start (large downloads, migrations, cache warm-up).
- The app handles SIGTERM: stops accepting, finishes in-flight requests, then
  exits. A process that ignores it is killed mid-request.
- If a readiness or health path exists, it answers only when the app can serve.

### Request model
- Work happens inside requests. Background loops, cron-like timers, queue
  consumers or websockets held open stop when the Capp scales to zero.
  Either move that work elsewhere or note that the deploy needs
  `scaleSpec.minReplicas` of at least 1.
- Requests that can run longer than the route's default timeout need
  `routeSpec.routeTimeoutSeconds`; name the slowest endpoint you found.

### Configuration and secrets
- Configuration comes from environment variables or mounted files, not from
  values compiled into the image.
- No credentials, tokens or keys in the code, the Dockerfile, or committed
  config files. They belong in a Secret, referenced with `secretKeyRef` or a
  secret volume.

### Image
- The image runs as a non-root user and works under an arbitrary UID
  (OpenShift assigns one): files it writes must be group-writable by group 0.
- The base image is pinned to a tag or digest, not `latest`.
- The Dockerfile `EXPOSE`s the port the app listens on.

### Logging
- Logs go to stdout and stderr, not to files.

### Resources
- Memory and CPU the code needs (heap settings such as `-Xmx`, worker counts,
  in-memory data) fit one of the size presets from `capp_sizes`. Name the
  smallest preset that fits, or say custom resources are needed and why.

## Report format

Start with one line: **Ready**, **Ready with warnings**, or **Not ready**.

Then a table, failures first:

| Severity | Where | Finding | Suggested change |
|----------|-------|---------|------------------|
| failure  | `server.go:42` | Listens on hard-coded port 80 | Read `PORT`, default 8080 |

Finish with the deploy settings the findings imply (size, `containerPort`,
`minReplicas`, `routeTimeoutSeconds`, Secrets to create), so the user can
continue with the capp-deploy skill.
