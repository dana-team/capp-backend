---
name: capp-deploy
description: Deploy a container image as a Capp on RCS through capp-backend, or change an existing Capp's image or settings, and wait until it is Ready. Use when the user wants an app running on a cluster.
---

# Deploy a Capp

Every call runs with the user's own token, so a 403 means the user lacks
access there, not that the tool is broken. Say so and stop.

## 1. Choose where

1. `cluster_list`: pick the cluster. Prefer one that is healthy. Ask the user
   if more than one fits.
2. `namespace_list` on that cluster: pick an existing namespace. Never create
   one in this skill. If the user has none that fits, stop and tell them to
   get a namespace first (from their platform team or the RCS UI).
3. `capp_list` with the namespace: if a Capp of that name exists, this is an
   update (section 4), not a create.

## 2. Gather what the Capp needs

Ask the user for anything you cannot infer. Do not invent values.

- **Image**: a full reference with a tag or digest, not `latest`.
- **Port** (`containerPort`): the port the app listens on. Knative's default
  is 8080. 8008, 8012, 8013, 8022, 9090 and 9091 are reserved and rejected.
- **Protocol** (`containerProtocol`): `h2c` for a gRPC server, otherwise leave
  it out.
- **Size**: call `capp_sizes` and pick `small`, `medium` or `large`. Use
  `customResources` only when no preset fits. Set one or the other, never both.
- **Environment**: plain values in `env`. Anything secret goes through a
  Secret: check it exists with `secret_list` and reference it with
  `valueFrom.secretKeyRef`. Never put a secret value in `env` directly.
  To inject every key of a ConfigMap or Secret as variables, use `envFrom`
  with `configMapRef.name` or `secretRef.name`.
  Config files can come from a ConfigMap (`configmap_list`,
  `configmap_create`) mounted with `configMapVolumes`.
- **Private registry**: the pull Secret names go in `imagePullSecrets`.
- **Route**: `routeSpec.hostname` for a custom DNS name, `tlsEnabled` for
  HTTPS, `routeTimeoutSeconds` for long requests.
- **Scaling**: `scaleSpec.metric` (concurrency by default; rps, cpu or
  memory), `minReplicas` (set at least 1 if the app does background work or
  cannot afford a cold start), `maxReplicas`, `activationScale` (replicas to
  start when scaling up from zero; works only when `minReplicas` is left out).
- **Reload**: set `reloadOnBoundResourceChange` if the app should restart
  when a Secret or ConfigMap it uses changes.

If the capp-review skill ran earlier, take its suggested settings.

## 3. Create

Show the user the full request (cluster, namespace and body) and get a yes,
then call `capp_create`.

## 4. Update an existing Capp

`capp_update` replaces the whole spec: every list field you leave out (env,
volumes, `imagePullSecrets` and the rest) is cleared, except `envFrom`, which
is kept when left out and cleared by an empty list. So:

1. `capp_get` the Capp.
2. Build the update from that response: keep every field a create accepts
   (`name`, `image`, `containerName`, `containerPort`,
   `containerProtocol`, `size`, `scaleSpec`,
   `state`, `env`, `envFrom`, `volumeMounts`, `routeSpec`, `logSpec`, `nfsVolumes`,
   `secretVolumes`, `configMapVolumes`, `imagePullSecrets`,
   `reloadOnBoundResourceChange`) and drop the read-only ones (`status`,
   `uid`, `createdAt`, `resourceVersion`, `labels`, `annotations`,
   `warnings`, `drift`, `resources`). `capp_update` rejects unknown fields.
3. Change only what the user asked for. `resources` is read-only: to change
   CPU or memory, send a different `size`, or `customResources` with `size`
   left out. Never send both.
4. Send the result to `capp_update` with the cluster and namespace.

A 409 `DRIFT_DETECTED` means someone changed the Capp outside the API. Show
the drift and ask the user whether to keep the live changes
(`onDrift=accept`) or discard them (`onDrift=revert`). Do not choose for them.

## 5. Wait for Ready

Call `capp_get` every 10 to 15 seconds, for up to about 5 minutes. Read
`status.conditions`. Done when the Ready condition is `True`.

- Report where the app answers: the custom `routeSpec.hostname` if set.
  capp-mcp does not return the generated address, so otherwise point the user
  to the Capp's page in the RCS UI.
- If a condition turns `False`, or it is still not Ready after 5 minutes,
  switch to the capp-troubleshoot skill. Do not keep re-applying the same spec.
- Mention any `warnings` in the response to the user.
