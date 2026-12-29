---
name: capp-troubleshoot
description: Find out why a Capp on RCS is not Ready, keeps failing, or stopped serving after a change, using its status and revision history. Use when a deploy does not become Ready or the user reports a broken Capp.
---

# Troubleshoot a Capp

Diagnose first, change nothing until the user agrees. Every finding should
point at a field in a tool response, not a guess.

## 1. Read the current state

`capp_get` the Capp. Look at:

- `status.conditions`: every condition that is not `True`, with its `reason`
  and `message`. The message usually names the cause.
- `status.stateStatus`: whether the Capp is enabled or disabled. A disabled
  Capp (`state: disabled`) serves nothing by design.
- `status.rollout`, if present: a staged rollout may hold traffic on the old
  revision or have rolled back (see the capp-rollout skill).
- `warnings` and `drift`, if present.

## 2. Compare with what last worked

`list_capp_revisions` returns revisions newest first. `get_capp_revision`
on the newest and on the one before it, and compare image, env, resources,
port and volumes. A failure that started with the last change is usually in
the difference.

## 3. Match the symptom

| Symptom in conditions | Likely cause | What to check |
|---|---|---|
| Image pull errors (`ErrImagePull`, `ImagePullBackOff`, manifest unknown, unauthorized) | Wrong tag, or private registry without credentials | Image reference; `imagePullSecrets` names exist (`secret_list`) |
| Pods refused, `exceeded quota`, `forbidden` | Namespace quota too small for the size | `namespace_get` quota and used vs. the size from `capp_sizes` |
| Container never ready, health or probe failures | App listens on another port or on `localhost` | `containerPort` vs. the app's real port |
| gRPC calls fail although the Capp is ready | The container gets HTTP/1.1 | `containerProtocol` must be `h2c` |
| Container exits or restarts repeatedly | Crash on start: missing env var, bad config, missing Secret key | Env and secret references against `secret_list` / `configmap_get` |
| Revision missing, Secret or ConfigMap not found | A referenced object does not exist in the namespace | `secret_list`, `configmap_list` |
| Ready but requests time out | Requests longer than the route timeout | `routeSpec.routeTimeoutSeconds` |
| Slow first request after idle | Scale-to-zero cold start | `scaleSpec.minReplicas`; start-up time of the app |

capp-mcp has no log tool. When the conditions do not explain a crash, tell
the user to read the pod logs in the RCS UI (the Capp's logs view) or from
the API route `GET .../capps/<name>/logs`, and ask them to paste the error.

## 4. Propose a fix

State the cause, the evidence (the field and its value), and the change.
Then offer one of:

- Fix forward: change the spec with `capp_get` then `capp_update`, sending
  the full spec back (see the capp-deploy skill).
- Roll back: `rollback_capp` to the last revision that worked, by its
  revision number from `list_capp_revisions`.

Act only after the user says which. After acting, `capp_get` until Ready.
