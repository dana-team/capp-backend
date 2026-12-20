# Robot tokens

Robot tokens let a CI pipeline deploy Capps in `authorization.mode: backend-policy` without
an AD account, a `cappctl login` step or a re-login every 900 seconds. A **robot** is a named,
non-human principal that belongs to one namespace on one cluster and has one role there,
`viewer` or `editor`. Its **token** is a long-lived bearer token, shown once.

Design and the reasons behind it: specs repo, `capp/designs/2026-12-01-robot-tokens.md`.

## Turning it on (operators)

```yaml
authorization:
  mode: backend-policy
  robots:
    enabled: true
    defaultTTLDays: 90   # lifetime when a create has no ttlDays
    maxTTLDays: 365      # upper bound, at most 3650; lowering it does not shorten existing tokens
    maxPerNamespace: 20  # expired and orphaned robots count too
```

Env overrides: `CAPP_AUTHORIZATION_ROBOTS_ENABLED`, `_DEFAULTTTLDAYS`, `_MAXTTLDAYS`,
`_MAXPERNAMESPACE`. Startup refuses `enabled: true` in Kubernetes authorization mode,
`defaultTTLDays > maxTTLDays`, `maxTTLDays` above 3650 and values below 1.

With the Helm chart, set `config.authorization.robots.enabled: true`. The chart then adds
`secrets` get/list/watch/create/update/delete to the namespaced Role it already creates in
each `policyNamespace`; the backend gets no cluster-wide access to Secrets. Restart all
replicas after changing the setting (there is no hot reload).

Turn robots on through the chart value, not only through `CAPP_AUTHORIZATION_ROBOTS_ENABLED`:
the chart cannot see environment variables, so the Secrets rule would be missing. A replica
with robots enabled reports not ready on `/readyz` until its robot watch has synchronized
once, so a missing rule shows up as a rollout that never becomes ready, not as robot calls
that fail with 503 forever. Once synchronized, a robot watch failure never makes a replica
unready.

**Kill switch:** `enabled: false` makes every robot token a 401 and removes the routes. The
robots stay stored and work again when it is turned back on.

### Where robots live and why any replica can verify them

Each robot is one Secret named `capp-robot-<id>` in the target's `policyNamespace` on the
origin cluster, labelled `rcs.dana.io/authorization=robot`. It holds the SHA-256 of the
token's secret part, never the token, plus the robot's cluster, namespace, namespace UID,
name, role, expiry and creator in annotations.

Every backend replica watches these Secrets itself. A token therefore works on whichever
replica the request lands on, whatever the number of replicas, and a delete or rotate stops
the old token on each replica as soon as that replica's watch sees it. Create, list and get
go to the API server, so a robot made through one replica is visible through all of them
straight away. Nothing about robots lives only in a replica's memory.

## Who can do what

| Action | Who |
|---|---|
| List, get | viewers and editors of the namespace, cluster operators |
| Create, rotate | editors of the namespace |
| Delete (revoke) | editors of the namespace, cluster operators |
| Anything on robots | never a robot |

A robot can do in its own namespace what a user with its role can do there, and nothing
else: no other namespace or cluster, no namespace administration, no robot management, no
migration to another namespace. It is never an operator.

## Creating a robot

With cappctl, logged in as an editor of the namespace:

```sh
cappctl create robots deployer --role editor --ttl-days 90 \
  --description "github actions deploy" --cluster prod --namespace team-a
```

It prints the token, and only the token, to stdout, so a script can capture it
(`TOKEN=$(cappctl create robots ...)`); the rest goes to stderr. Through the API:

```sh
curl -sS -X POST "$CAPP_SERVER/api/v1/clusters/prod/namespaces/team-a/robots" \
  -H "Authorization: Bearer $MY_TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"deployer","role":"editor","ttlDays":90,"description":"github actions deploy"}'
```

The `201` response carries `"token": "capp_rbt_..."`. Store it in your CI secret store at
once: the backend keeps only a hash and cannot show it again. The UI shows it once too, with
a copy button.

`name` is a DNS-1123 label; `ttlDays` is 1 to `maxTTLDays`; `description` is at most 256
characters.

**Lost response:** if the create response never arrived, a retry answers `409` with
`details.reason: ALREADY_EXISTS`. There is no way to see the token again; rotate the robot to
get a new one (or delete and create it).

## Using the token in CI

The token is an ordinary bearer token. Any `Authorization` header that contains
`capp_rbt_`, whatever its scheme or spacing, is checked as a robot token only and never
sent to LDAP, OpenShift or a TokenReview. With `cappctl`, set the server and token in the
environment; no `cappctl login` and no context are needed:

```sh
export CAPP_SERVER=https://capp-backend.example.com
export CAPP_TOKEN="$ROBOT_TOKEN"      # from the CI secret store
export CAPP_CLUSTER=prod CAPP_NAMESPACE=team-a
cappctl update capps my-app --image "ghcr.io/myorg/my-app:$GIT_SHA"
```

Do not pass a robot token to `cappctl login --token`; that flag imports LDAP JWTs.

GitHub Actions:

```yaml
- name: Deploy
  env:
    CAPP_SERVER: https://capp-backend.example.com
    CAPP_TOKEN: ${{ secrets.CAPP_ROBOT_TOKEN }}
    CAPP_CLUSTER: prod
    CAPP_NAMESPACE: team-a
  run: cappctl update capps my-app --image "ghcr.io/myorg/my-app:${{ github.sha }}"
```

GitLab CI (store the token as a masked, protected variable `CAPP_ROBOT_TOKEN`):

```yaml
deploy:
  variables:
    CAPP_SERVER: https://capp-backend.example.com
    CAPP_CLUSTER: prod
    CAPP_NAMESPACE: team-a
  script:
    - CAPP_TOKEN="$CAPP_ROBOT_TOKEN" cappctl update capps my-app --image "registry.example.com/my-app:$CI_COMMIT_SHA"
```

### Responses a pipeline should handle

| Response | Meaning | What to do |
|---|---|---|
| 401 `token has expired` | The token's expiry passed | Rotate, update the CI secret |
| 401 `request is not authenticated` | Unknown, deleted, rotated or mistyped token | Check the secret; rotate if needed |
| 403 `POLICY_DENIED` | Outside its namespace or role, or its namespace was recreated | Use the right robot / namespace |
| 503 `POLICY_UNAVAILABLE` | A backend replica has not finished starting, or its robot watch has failed for over 2 minutes | Retry with backoff |

## Rotating

```sh
cappctl rotate robots deployer --cluster prod --namespace team-a   # asks first; -y skips
```

or through the API:

```sh
curl -sS -X POST "$CAPP_SERVER/api/v1/clusters/prod/namespaces/team-a/robots/deployer/rotate" \
  -H "Authorization: Bearer $MY_TOKEN"
```

Rotate returns a new token and resets the expiry. The old token stops working right away
(as each replica observes the change); there is no overlap window. A replica whose robot
watch fails keeps answering from its cache for up to 2 minutes, then answers 503 for the
robots of that policy namespace until the watch recovers, so a revoked token cannot keep
working from a stale cache. The order is: rotate,
update the CI secret, rerun the pipeline. An optional body `{"ttlDays": N}` sets a new
lifetime; without it the robot keeps its lifetime, capped at the current `maxTTLDays`.
Two rotates at the same time: one answers `409`; read and retry.

## Expiry, deletion and orphans

`cappctl get robots` lists the namespace's robots with their role, expiry and status
(`active`, `expired` or `orphaned`); it never shows a token. `cappctl delete robots <name>`
revokes one.

- Expired robots are not deleted. They stay listed with `"expired": true` until someone
  rotates or deletes them, so a failing pipeline has something to look at.
- Deleting a namespace through the API also deletes its robots, as a best effort: after the
  namespace and its policy are deleted, and for at most 5 seconds, so a slow API server
  cannot hold the response open. Robots it misses are orphans (below).
- A robot whose namespace was deleted and created again is listed with `"orphaned": true`.
  It grants nothing (robots are bound to the namespace UID) and cannot be rotated: delete
  it and create it again.
- Robots of a namespace that no longer exists at all (deleted outside the API, or a cleanup
  that failed) grant nothing, but the API cannot reach them because the namespace is gone.
  An operator can remove them on the origin cluster:
  `kubectl -n <policyNamespace> get secrets -l rcs.dana.io/authorization=robot` shows the
  cluster and namespace of each in its annotations.

## Secret scanning

Every token matches

```
capp_rbt_[a-z2-7]{26}_[A-Za-z0-9_-]{43}
```

Add this pattern to GitHub secret scanning custom patterns or gitleaks. A leaked token
reaches only its robot's namespace with its role; delete or rotate the robot to revoke it.

## Audit and metrics

- Requests by a robot are audited with `caller: robot:<namespace>/<name>`,
  `authProvider: robot` and `identityAuthority: robot:<cluster>`.
- Create, rotate and delete log `robot mutation` with the action, caller, robot ID, role
  and expiry. Tokens and hashes are never logged.
- `capp_backend_robot_auth_total{result="ok|invalid|expired|unavailable"}` counts
  verifications.

## capp-mcp

capp-mcp has read-only `robot_list` and `robot_get` tools, so an agent can see which robots a
namespace has and whether they are expired or orphaned. It has no tool that creates, rotates or
deletes a robot, because create and rotate return a token that would land in the model's
context.
