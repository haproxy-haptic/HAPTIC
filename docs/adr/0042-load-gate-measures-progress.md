# ADR-0042: The startup load gate measures progress, not total time

## Status

Accepted (2026-12-30), issue #944. Amends the startup and liveness probes of
[ADR-0028](0028-probes-judge-the-serving-iteration.md).

## Context

A starting controller runs its configuration's whole `validationTests` suite
before it serves. Two clocks bounded that run: `LOAD_GATE_TIMEOUT`, four fifths
of the startup probe's window (240 s), and the probe itself (300 s). The suite's
duration depends on the test count and on the CPU the node has left, so neither
clock can tell a slow run from a stuck one. A 1,260-test suite needed 480
CPU-seconds, and a node with less than two free cores never finished it: the gate
stopped after 1,073 to 1,193 passed tests, the retry in the same container had 45 s
left, and the next container started again from the first test.

[ADR-0029](0029-cold-renders-run-to-completion.md) met the same shape with cold
renders: a bounded retry of the same work can't converge once that work costs more
than the bound.

## Decision

1. **The load gate has no total limit.** It stops when no `validationTest` has
   finished for `LOAD_GATE_TIMEOUT`. The chart still derives that value from the
   startup probe's window, so a longer `failureThreshold` allows more time per
   test. The live change gate keeps its total budget, because its coordinator
   waits for it.
2. **A stalled gate is inconclusive, not a rejection.** Without a failed test the
   status is `Unknown` / `ValidationInconclusive`, and the message names the tests
   still running and the setting. A failed test is `LoadGateFailed` as before, also
   when the run stalled later. The controller serves in neither case.
3. **`/livez` passes while the startup progresses.** It judges the time since the
   last finished test (or since the attempt began) against `LOAD_GATE_TIMEOUT` plus
   45 s. Only the first gate run of a startup extends that time: a retry repeats
   work, so a configuration that can't start still restarts the pod.
4. **The startup probe asks `/livez`** and hands over to the liveness probe, which
   has no total limit. `/healthz` and `/readyz` don't change, so no replica is
   Ready before its suite passed. If the values point the liveness probe elsewhere,
   the chart keeps the startup probe on `/healthz`: another endpoint would restart
   the container during startup.

A reinitialization runs the gate only when the served CRDs changed. The previous
iteration keeps serving meanwhile. `/healthz` and `/readyz` keep their fixed grace
window, so a follower stops validating against its previous configuration as early
as before, but progress now keeps it from being restarted. A leader keeps the rules
of ADR-0028: it serves on while no sibling has converged, and is restarted once one
has.

## RULE #2 delta

No test is skipped, shortened, or carried over between runs, and nothing becomes
Ready earlier. A suite that finishes is judged by the same tests. What changes is
that a run without a verdict gets the time to reach one.

## Alternatives considered

**Keep results across retries.** The live gate does this within one process. Across
containers the finished tests would have to be stored on a volume together with
everything that decides them: configuration, schemas, HAProxy binary, and
controller build. A wrong match would pass a test that never ran. It also still
needs the node to finish some tests per window, and restarts the container to get
there.

**A larger window or a budget per test.** Moves the limit without removing it. The
cost of a test varies with the node by more than any factor that would still notice
a stuck suite in useful time.

**A very long startup probe on `/healthz`.** A controller that hangs outside the
gate would be noticed only at the end of that window, and values that set
`failureThreshold` would keep the total limit.

## Consequences

- A slow start can outlast the Deployment's `progressDeadlineSeconds` (600 s by
  default). Kubernetes then reports `ProgressDeadlineExceeded` and rolls nothing
  back; the condition clears when the pod becomes Ready. Tools that wait for the
  rollout, such as `helm --wait`, keep their own limit.
- A configuration that fails its tests restarts the pod about five minutes after
  the first run ended instead of five minutes after the container started.
- No new setting, permission, or background loop.
