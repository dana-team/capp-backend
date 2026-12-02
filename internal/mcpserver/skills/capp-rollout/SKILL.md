---
name: capp-rollout
description: Roll out a new version of a Capp on RCS gradually (staged traffic shifting), watch it, and promote, abort, retry or roll back. Use when the user wants a safe release of a change, or asks about an ongoing rollout.
---

# Staged rollout of a Capp

With a rollout strategy, a change to a Capp creates a candidate revision that
gets a growing share of traffic in stages, while the stable revision keeps the
rest. Without one, a change takes all traffic as soon as it is ready.

## 1. Plan the strategy

Agree on it with the user, then set `routeSpec.rolloutStrategy`:

- `stages`: a list of `percent` values for the candidate, each with a
  `duration` to hold it (such as `5m`). The last stage has no `duration`.
  A common plan is 10% for 5m, 50% for 10m, then 100%.
  A first stage of 0% gives a blue-green release: the candidate gets no
  traffic until promoted.
- `autoRollback`: return traffic to the stable revision when the candidate
  fails. Recommend it.
- `progressDeadline`: how long the candidate may take to become ready the
  first time (operator default `10m`).

The strategy and the new image or settings can go in one `capp_update`.
`capp_update` replaces the whole spec, so `capp_get` first and send everything
back (see the capp-deploy skill). Omitting `rolloutStrategy` in an update keeps
the current strategy.

## 2. Watch

`capp_get` every 30 seconds or so and read `status.rollout`:

- `phase`, `stageIndex` and `stageStartTime`: where the rollout is.
- `candidateRevision` and `stableRevision`, and `traffic` for the real split.
- `message`: why it is waiting or failed.

Report each stage change to the user. If the candidate's conditions turn
`False`, use the capp-troubleshoot skill on it.

## 3. Act

Every action moves live traffic. Act only when the user asked for that action,
or after you proposed it and the user said yes; never promote or abort on your
own while watching. Every action names the current candidate: pass `revision`
equal to `status.rollout.candidateRevision`, read just before acting.

- `capp_rollout` with `promote`: send the candidate 100% now, skipping the
  remaining stages.
- `capp_rollout` with `abort`: return all traffic to the stable revision.
- `capp_rollout` with `retry`: start a failed, rolled-back or aborted
  rollout again, or one held by a strategy change.

A 409 means the rollout's status does not allow that action now (for example
it already finished, or the candidate changed). `capp_get` again, tell the
user what changed, and do not repeat the call blindly. The action is applied
by the operator shortly after the call returns; confirm with `capp_get`.

## 4. Remove the strategy

`capp_rollout_strategy_remove` moves live traffic: a Ready candidate that is
rolling out is promoted to 100%; otherwise traffic is pinned to the stable
revision. Explain that and get the user's yes before calling it.

## 5. Roll back to an older version

When the stable revision itself is bad, `list_capp_revisions` (newest first),
pick the last good revision number with the user, compare it with
`get_capp_revision`, then `rollback_capp` to it. A rollback replaces the
whole spec with the old revision's, including its `rolloutStrategy` or the
lack of one, so check that field in the `get_capp_revision` response and tell
the user whether the rollback will be staged or take all traffic at once.
Call `rollback_capp` only after the user says yes to that revision.
