---
description: "Look up every Prometheus metric HAPTIC's controller and agent export, from reconciliation and deployment to validation, leader election, and webhooks."
---

# Controller and agent metrics

Use this reference to build queries and investigate configuration delivery. For
scraping, dashboards, and alerts, start with [monitoring setup](monitoring.md).
Scope queries to your installation when Prometheus monitors more than one release.

## Reconciliation metrics

| Metric | Type | Description |
|--------|------|-------------|
| `haptic_reconciliation_total` | Counter | Total reconciliation cycles triggered |
| `haptic_reconciliation_duration_seconds` | Histogram | Time spent in reconciliation cycles, failed ones included |
| `haptic_reconciliation_errors_total` | Counter | Failed reconciliation cycles |
| `haptic_render_profiles` | Gauge | Distinct backend profiles (`defaults haptic-be-*`) in the most recent render. Backends of the same shape collapse onto one profile, so this tracks the config's structural size independently of the raw backend count. Leader-only; `0` on followers |
| `haptic_render_warnings` | Gauge | Current template-recorded warnings, labeled by `reason`, from the last successful reconciliation. Only the leader reports them; resolved reasons disappear. Alert on `sum by (reason) (haptic_render_warnings) > 0` to detect degraded routes such as `ServicePortNotFound` or `BackendUnresolved` |
| `haptic_render_total` | Counter | Reconcile renders by `cache_state`, including failed and discarded ones: `cold` re-evaluated every template, `warm` reused the incremental graph, `replay` reused the previous output unchanged. Counts on every replica, because followers render to keep their graph warm for a leadership change. A replica that keeps counting `cold` pays the full render cost on every change |
| `haptic_render_errors_total` | Counter | Reconcile renders that failed, by the `cache_state` they ran from. Each also counts in `haptic_render_total`. Counts on every replica, so a follower whose renders fail shows up here |
| `haptic_render_discarded_total` | Counter | Reconcile renders dropped without failing, by the `cache_state` they ran from and `reason`: `inputs_changed` when a watched or fetched input changed while the render ran (the newer state renders next), `output_refused` when HAProxy already refused the identical output. Each also counts in `haptic_render_total`, never in `haptic_render_errors_total`. A steady rate under churn is normal |

**Key queries:**

```promql
# Reconciliation rate per second
rate(haptic_reconciliation_total[5m])

# Average reconciliation duration
rate(haptic_reconciliation_duration_seconds_sum[5m]) /
rate(haptic_reconciliation_duration_seconds_count[5m])

# Success rate percentage
100 * (1 - (
  rate(haptic_reconciliation_errors_total[5m]) /
  rate(haptic_reconciliation_total[5m])
))
```

## Deployment metrics

| Metric | Type | Description |
|--------|------|-------------|
| `haptic_deployment_total` | Counter | Total deployment attempts |
| `haptic_deployment_duration_seconds` | Histogram | Time spent deploying to HAProxy |
| `haptic_deployment_errors_total` | Counter | Failed deployments |
| `haptic_retained_config_active` | Gauge | `1` after the leader validates a retained checkpoint and schedules recovery for new HAProxy pods while rendering is blocked. Returns to `0` after a successful current render converges across the fleet, or when leadership ends. Followers report `0`. This gauge doesn't mean that every replacement pod has become Ready |
| `haptic_haproxy_reloads_total` | Counter | HAProxy reloads the agents reported, by `reason` (see [Reload reasons](#reload-reasons)). Counts reloads an apply performed and those between applies: a paced reload firing, a read-back divergence, a restarted HAProxy container. The leader counts each pod from its first state read in its term |
| `haptic_deploy_apply_total` | Counter | Applies an agent accepted, by `pod` and by the `mode` it reported: `runtime`, `file_only`, `reload`, `scheduled` or `noop`. The reload-free share of a rollout is the `runtime`+`file_only`+`noop` fraction. A pod's series are deleted once it leaves the fleet |
| `haptic_apply_rejected_total` | Counter | Applies an agent refused or rolled back, by `pod`. Every increment carries HAProxy's own message in a Warning event and the pod's status condition. A pod's series is deleted once it leaves the fleet |
| `haptic_agent_version_skew_total` | Counter | Applies to a pod whose agent speaks a different API major (full state plus a reload) or doesn't execute an op kind (a reload only for changes that need it). Can increase during a rolling upgrade; should stop increasing once versions match |

**Key queries:**

```promql
# Deployment rate
rate(haptic_deployment_total[5m])

# HAProxy reload rate — the capacity/SLO signal (a reload forks the process)
sum by (reason) (rate(haptic_haproxy_reloads_total[5m]))

# Applies by what they did to the pod — `runtime` is the reload-free lane
sum by (mode) (rate(haptic_deploy_apply_total[5m]))

# Pods rejecting applies, worst first
topk(5, sum by (pod) (rate(haptic_apply_rejected_total[5m])))

# 95th percentile deployment latency
histogram_quantile(0.95, rate(haptic_deployment_duration_seconds_bucket[5m]))

# Deployment success rate
100 * (1 - (
  rate(haptic_deployment_errors_total[5m]) /
  rate(haptic_deployment_total[5m])
))
```

## Fleet convergence & config staleness

Use fleet convergence to check whether a change reached every HAProxy pod.
A failed attempt can recover on retry; persistent divergence means some pods
still lack the desired configuration. These gauges report only on the leader.

| Metric | Type | Description |
|--------|------|-------------|
| `haptic_haproxy_fleet_size` | Gauge | HAProxy pods the last deployment targeted |
| `haptic_haproxy_fleet_converged` | Gauge | HAProxy pods now at the desired config. Alert on `haptic_haproxy_fleet_converged < haptic_haproxy_fleet_size` |
| `haptic_last_full_sync_timestamp_seconds` | Gauge | Unix timestamp (seconds) of the last time the whole fleet converged. Seeded to controller start time, so before the first full sync staleness reads as uptime rather than the whole epoch. In steady state (no config or pod changes) it advances with the periodic drift-prevention deploy, so any staleness threshold you alert on must exceed `spec.dataplane.driftPreventionInterval` (default `60s`) |
| `haptic_deployment_consecutive_failures` | Gauge | Consecutive deployments that didn't fully converge the fleet; resets to 0 on the first full sync |

**Key queries:**

```promql
# Pods not yet at the desired config right now (0 = fully converged)
haptic_haproxy_fleet_size - haptic_haproxy_fleet_converged

# How long since the whole fleet last converged (config staleness, seconds)
time() - haptic_last_full_sync_timestamp_seconds

# Deploys that failed to fully converge, back to back — alert on this instead of
# the error counter, now that transient deploy failures self-heal
haptic_deployment_consecutive_failures
```

The bundled [`HAProxyFleetDiverged` alert](monitoring.md#alerting-rules) detects pods that remain behind the desired configuration. If you add an alert on `time() - haptic_last_full_sync_timestamp_seconds`, set its threshold above your `driftPreventionInterval` to avoid alerting between scheduled checks.

## Runtime operation metrics

The controller counts what it asked the fleet to run without a reload. A change
the render couldn't express as a runtime op is a reload, and the reasons for
that are in the pod's status.

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `haptic_runtime_backend_ops_total` | Counter | `op` | Backend lifecycle operations the fleet applied at runtime, by op kind |
| `haptic_runtime_server_ops_total` | Counter | `op` | Server lifecycle operations the fleet applied at runtime, by op kind |
| `haptic_runtime_backend_fallback_total` | Counter | `reason` | Runtime backend batches a pod reloaded instead of running, by reason (`name_collision`: a fresh backend whose name a not-yet-deleted one still holds; `op_rejected`: any other refusal) |
| `haptic_runtime_map_divergence_total` | Counter | `map` | Runtime maps whose post-apply read-back disagreed with the desired content, forcing a reload fallback. The `map` label names the file, so one map dominating the rate points at the template that builds it |

**Key queries:**

```promql
# Server changes applied without a reload
sum by (op) (rate(haptic_runtime_server_ops_total[5m]))

# Route adds and removes that stayed reload-free
sum by (op) (rate(haptic_runtime_backend_ops_total[5m]))

# Backend batches that fell back to a reload, by reason
sum by (reason) (rate(haptic_runtime_backend_fallback_total[5m]))
```

## Agent metrics

Each agent serves its own `/metrics` on the pod's `agent-metrics` port, scraped
by the bundled PodMonitor. These are per-pod facts the controller can't see:
what the agent did with an apply after it accepted it.

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `haptic_agent_apply_total` | Counter | `mode` | Applies this agent completed, by outcome mode |
| `haptic_agent_apply_rejected_total` | Counter | `stage` | Applies this agent refused or rolled back, by the stage that failed |
| `haptic_agent_reloads_total` | Counter | `result`, `reason` | HAProxy reloads on this pod, by `reason` (see [Reload reasons](#reload-reasons)). `result="ok"` started a new worker; `result="failed"` is a reload HAProxy refused or the master socket didn't answer |
| `haptic_agent_rollbacks_total` | Counter | — | Applies whose file set was restored to the last known good |
| `haptic_agent_op_errors_total` | Counter | `kind` | Runtime ops HAProxy rejected, by op kind |
| `haptic_agent_invariant_violations_total` | Counter | `name` | Invariants the agent observed failing. Any increment is a defect — alert on it |
| `haptic_agent_deferred_deletes_total` | Counter | `kind`, `outcome` | Deferred runtime deletes, by object kind and whether they completed |
| `haptic_agent_generation` | Gauge | — | The agent's apply generation, which increases by one per successful apply |
| `haptic_agent_map_divergence_total` | Counter | — | Read-backs that found the running state different from the desired one; the controller counts the same events per `map` in `haptic_runtime_map_divergence_total` |

**Key queries:**

```promql
# Reload-free applies, fleet-wide
sum(rate(haptic_agent_apply_total{mode="runtime"}[5m]))

# Where applies are failing, by stage
sum by (stage) (rate(haptic_agent_apply_rejected_total[5m]))

# Any invariant violation at all
sum by (name) (increase(haptic_agent_invariant_violations_total[1h])) > 0
```

The controller and the agents count the same applies from either end: `haptic_deploy_apply_total{pod,mode}` on the controller, `haptic_agent_apply_total{mode}` on each pod. They agree in steady state; a difference is an apply one side never saw.

### Reload reasons

Every new HAProxy worker is counted once, under the reason that started it. The
agent counts it in `haptic_agent_reloads_total{result="ok",reason}` and reports
the same count to the controller, which adds it to
`haptic_haproxy_reloads_total{reason}`.

| Reason | Cause |
|--------|-------|
| `requested` | The controller's apply asked for a reload: a change HAProxy can't apply at runtime, or a pod without a known baseline (a new pod, a new leader without the pod's plan, a rejected previous apply) |
| `revert` | The controller reverted the pod to its last known good set after HAProxy refused a render |
| `rollback` | An apply failed after its runtime ops had already changed the worker, so the agent reloaded the last known good set |
| `crash_recovery` | The agent restarted in the middle of an apply and reloaded what was on disk |
| `divergence` | A read-back after runtime ops found the worker holding something other than the applied files |
| `unknown_baseline`, `worker_changed` | The agent couldn't run the controller's runtime ops against the worker it found |
| `op_rejected`, `unknown_op`, `backend_still_draining`, `deferred_delete_commit` | HAProxy refused a runtime op, or the agent couldn't run or finish one, so the agent reloaded instead |
| `external` | A new worker the agent didn't start: a restarted HAProxy container, or a reload signalled from outside HAPTIC |

A paced reload counts under the reason it was scheduled for, when it fires.
Any `external` reload is one no HAPTIC component caused. To find a reload
without a known cause:

```promql
# Reloads by reason, fleet-wide
sum by (reason) (increase(haptic_agent_reloads_total{result="ok"}[1h]))

# Reloads HAPTIC didn't start
sum by (pod) (increase(haptic_agent_reloads_total{result="ok",reason="external"}[1h])) > 0

# The controller's count; matches the sum above once each pod was read in the current leadership term
sum by (reason) (increase(haptic_haproxy_reloads_total[1h]))
```

A reload that happens between the last state read of one leader and the first
of the next is in the agents' count only. The controller log line `Reload
required` names the controller's reasons for each `requested` reload.

## Go runtime and process metrics

The controller's and the agent's `/metrics` endpoints also serve the standard
Go runtime (`go_*`) and process (`process_*`) series of the Prometheus Go
client, such as `go_memstats_heap_inuse_bytes`, `go_gc_duration_seconds`,
`go_goroutines` and `process_resident_memory_bytes`. Use them to find out
where a container's memory goes when it rises:

- `go_memstats_heap_inuse_bytes` includes garbage the next GC frees, so
  compare its lows over a few hours: lows that keep rising point to objects
  the process retains.
- `process_resident_memory_bytes` that grows while
  `go_memstats_heap_inuse_bytes` and `go_memstats_stack_inuse_bytes` stay flat
  points to memory outside the Go heap.
- `go_memstats_heap_idle_bytes` minus `go_memstats_heap_released_bytes` is
  heap memory the runtime holds but doesn't use and hasn't returned to the
  operating system yet.

For a heap profile at one moment, see
[debug endpoints](../development/debug-endpoints.md).

## Where the old metrics went

| Removed | Replacement |
|---------|-------------|
| `haptic_dataplane_api_operations_total` | `haptic_deploy_apply_total{pod,mode}` — applies, by what the pod did with them |
| `haptic_runtime_fast_path_fires_total` | `haptic_deploy_apply_total{mode="runtime"}` |
| `haptic_runtime_fast_path_applies_total` | `haptic_runtime_server_ops_total` |
| `haptic_runtime_fast_path_failures_total` | `haptic_agent_op_errors_total{kind}` on the pod, `haptic_apply_rejected_total{pod}` on the controller |
| `haptic_runtime_fast_path_server_updates_total` | `haptic_runtime_server_ops_total{op}` |
| `haptic_deploy_runtime_divergence_total` | `haptic_runtime_map_divergence_total{map}`, which now also covers what the agent reads back after its own ops |

Track HAProxy validation failures with
`haptic_config_rejected_total{validator="haproxy"}`.

## Validation metrics

HAPTIC validates twice. It validates your `HAProxyTemplateConfig` when it loads or changes, and HAProxy checks every configuration rendered from it. `haptic_config_validated` and `haptic_config_validation_total` report the first; `haptic_validation_total` and `haptic_validation_errors_total` report the second.

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `haptic_config_validated` | Gauge | `status`, `reason` | The `Validated` condition of the `HAProxyTemplateConfig` as this replica sees it. Every known `status` and `reason` pair is exported; the current one is `1`, the others `0`. All are `0` until the replica has a verdict. See [config validation state](#config-validation-state). |
| `haptic_config_validation_total` | Counter | `result` | Verdicts this replica reached on its `HAProxyTemplateConfig`, the startup load gate included. `result` is `valid`, `invalid`, or `inconclusive`. Each retry counts. After a live suite times out, the replica retries unfinished tests with backoff while the candidate, effective configuration, schemas, and HAProxy binary stay the same. |
| `haptic_validation_total` | Counter | — | HAProxy's verdicts on rendered configurations: render gate checks and failed render validations. Leader-only. |
| `haptic_validation_errors_total` | Counter | — | Rendered configurations HAProxy refused or couldn't check. Leader-only. A `HAProxyTemplateConfig` that fails or can't finish validation doesn't count here, so this counter stays `0` while your configuration is `Unknown`. |
| `haptic_haproxy_checks_total` | Counter | `validator`, `result` | `haproxy -c` processes this replica ran, on leader and followers. `validator` is `input` (input acceptance, every render), `render_gate`, `retained`, `http_content`, or `admission`. `result` is `passed`, `refused`, `error`, or `cancelled`. |
| `haptic_haproxy_checks_reused_total` | Counter | `validator`, `result` | Checks answered without a process, because HAProxy had already judged the identical config, files, flags, and binary. Admission resolves server names, so it reuses a verdict only for `controller.config.controller.admissionVerdictMaxAge` (default `30s`). |

### Config validation state

`haptic_config_validated` has one series per state the `Validated` condition can take:

| `status` | `reason` | Meaning |
|----------|----------|---------|
| `True` | `ValidationSucceeded` | The newest configuration passed validation. |
| `False` | `ConfigInvalid` | A validator rejected the newest configuration. The previous one keeps running. |
| `False` | `HAProxyValidationFailed` | HAProxy refused a configuration rendered from it. Only the leader reports this state. |
| `False` | `LoadGateFailed` | The startup load gate rejected the configuration, so the controller can't start with it. |
| `Unknown` | `ValidationInconclusive` | Validation couldn't reach a verdict, for example because fetching resource schemas timed out or the startup load gate stalled. The previous configuration keeps running while HAPTIC retries. |

Every replica validates the configuration itself and reports its own verdict. The leader's series matches the condition it writes on the `HAProxyTemplateConfig`. A follower whose verdict differs from the leader's keeps running its previous configuration, so alert on every replica. The series survive a controller reinitialization.

The labels hold only these values, so each replica exports five series. Read the cause from the condition message and the `HAProxyTemplateConfig` Warning events.

**Key queries:**

```promql
# Current state per replica
haptic_config_validated == 1

# Replicas whose newest configuration is not validated
haptic_config_validated{status="True"} == 0

# Inconclusive validations per second
rate(haptic_config_validation_total{result="inconclusive"}[5m])

# Render validation rate on the leader
rate(haptic_validation_total[5m])

# Render validation success rate
100 * (1 - (
  rate(haptic_validation_errors_total[5m]) /
  rate(haptic_validation_total[5m])
))

# haproxy -c processes per second, per replica and validator
sum by (pod, validator) (rate(haptic_haproxy_checks_total[5m]))
```

**Alert when the configuration stays unvalidated for 10 minutes:**

```yaml
- alert: HAProxyControllerConfigNotValidated
  expr: haptic_config_validated{status="True"} == 0
  for: 10m
  labels:
    severity: warning
  annotations:
    summary: "HAProxyTemplateConfig not validated for 10 minutes"
    description: "Controller {{ $labels.pod }} has not validated its newest HAProxyTemplateConfig for 10m, so the latest change isn't live. Check the HAProxyTemplateConfig's Validated condition and Warning events for the cause."
```

The expression selects a single series per replica, so the pending period keeps running when the reason changes, for example from `ValidationInconclusive` to `ConfigInvalid`. The chart ships this rule as `HAProxyControllerConfigNotValidated`.

## Resource metrics

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `haptic_resource_count` | Gauge | `type` | Current count of watched resources |
| `haptic_haproxy_pods_rejected_total` | Counter | `reason` | HAProxy pods refused admission by the discovery component. Persistent non-zero growth typically means the controller can't talk to the deployed HAProxy pods (for example, the bundled HAProxy major.minor differs from the chart's `haproxyVersion`). |
| `haptic_http_content_rejected_total` | Counter | — | Pending `http.Fetch` content rejected before acceptance. Previously accepted content stays active. Check the `HTTPContentRejected` Warning Event on the HAProxyTemplateConfig and fix the fetched content or its template. |
| `haptic_http_content_revoked_total` | Counter | — | `http.Fetch` content taken back because HAProxy refused a configuration containing it. The URL falls back to its previous content, or renders without content until it's accepted again. Check the `HTTPContentRevoked` and `RenderRefusedByHAProxy` Events to find the refused configuration. |
| `haptic_blob_content_revoked_total` | Counter | — | `blob.Fetch` blobs taken back because HAProxy refused a configuration containing them. The source falls back to its previous blob, or to an empty handle. Check the `BlobContentRevoked` and `RenderRefusedByHAProxy` Events. |
| `haptic_blob_fetch_errors_total` | Counter | — | `blob.Fetch` downloads that failed after their retries, including blobs refused for their size, pinned digest, or missing archive member. The source keeps its accepted blob. The controller log names the URL and the error. |
| `haptic_config_rejected_total` | Counter | `validator` | Configuration refused by a validation gate. The `validator` label names which check rejected it: `basic`, `template`, `jsonpath` or `validationtests` for a `HAProxyTemplateConfig` load, `coordinator` when a validator timed out, and `haproxy` when the render gate's own `haproxy -c` refused a rendered config. Non-zero growth means the leader is refusing new config and continuing on the last-good one — **alert on it**: the operator's latest change isn't live. |
| `haptic_config_pinned` | Gauge | | `1` while the render gate holds renders HAProxy refused twice in a row. The pods keep serving the last configuration HAProxy accepted, and nothing new reaches them until the input the `ConfigValidated` condition names is fixed. Leader-only; `0` on followers. |
| `haptic_rejected_watched_inputs` | Gauge | `resource_type`, `namespace`, `name` | `1` for each resource whose change is held at its previous validated revision. Independent valid changes continue. Inspect `inputRejections` on the controller's debug interface for the errors. |
| `haptic_component_mailbox_depth` | Gauge | `component` | Events waiting in a component's coalescing mailbox. A sustained increase indicates that the component is falling behind. |

**Key queries:**

```promql
# All resource counts
haptic_resource_count

# Specific resource types
haptic_resource_count{type="ingresses"}
haptic_resource_count{type="services"}
haptic_resource_count{type="haproxy-pods"}

# Resource count changes
delta(haptic_resource_count[1h])

# Rejected HAProxy pods, broken down by reason
sum by (reason) (rate(haptic_haproxy_pods_rejected_total[5m]))

# Config rejected (leader refusing new config) — alert if > 0
sum by (validator) (rate(haptic_config_rejected_total[5m]))

# Renders held because HAProxy refused two in a row — alert if > 0
haptic_config_pinned
```

## Event metrics

| Metric | Type | Description |
|--------|------|-------------|
| `haptic_event_subscribers` | Gauge | Active event subscribers |
| `haptic_events_published_total` | Counter | Selected controller events; not a count of every internal event |

**Key queries:**

```promql
# Event publishing rate
rate(haptic_events_published_total[5m])

# Subscriber count (should be constant)
haptic_event_subscribers

# Subscriber changes (indicates component restarts)
delta(haptic_event_subscribers[5m])
```

## Leader election metrics

| Metric | Type | Description |
|--------|------|-------------|
| `haptic_leader_election_is_leader` | Gauge | 1 if this replica is leader, 0 otherwise |
| `haptic_leader_election_transitions_total` | Counter | Leadership transitions (gain/loss) |
| `haptic_leader_election_time_as_leader_seconds_total` | Counter | Cumulative time as leader |

**Key queries:**

```promql
# Current leader count (should be exactly 1)
sum by (namespace, job) (haptic_leader_election_is_leader)

# Identify leader pod
haptic_leader_election_is_leader == 1

# Leadership transition rate
rate(haptic_leader_election_transitions_total[1h])

# Average time as leader per transition
haptic_leader_election_time_as_leader_seconds_total /
haptic_leader_election_transitions_total
```

Scope these queries to one Helm release. The bundled ServiceMonitor uses a
separate Service for each release. If you customize scraping, retain an
equivalent release label when counting leaders.

## Webhook metrics

Exposed when the validating admission webhook is enabled (`controller.webhook.enabled=true`).

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `haptic_webhook_requests_total` | Counter | `gvk`, `result` | Total admission requests by GroupVersionKind and result |
| `haptic_webhook_request_duration_seconds` | Histogram | — | Time spent processing webhook requests |
| `haptic_admission_render_slot_wait_seconds` | Histogram | — | Time an admission dry-run render waited for a render slot before rendering. Each replica runs one admission render per two cores at a time; a rising p95 means admissions are queueing behind each other. |
| `haptic_webhook_validation_total` | Counter | `gvk`, `result` | Validation outcomes per GVK. `result` is `allowed`, `denied`, or `unregistered`. An unregistered request is denied with status 503; growth of the fixed `<unregistered>` series means a webhook rule and the installed validators disagree. |

**Key queries:**

```promql
# Denial rate per resource kind
sum by (gvk) (rate(haptic_webhook_validation_total{result="denied"}[5m]))

# 95th percentile webhook latency (must stay well under the 9s admission timeout)
histogram_quantile(0.95, rate(haptic_webhook_request_duration_seconds_bucket[5m]))

# 95th percentile of that latency spent queueing for a render slot
histogram_quantile(0.95, rate(haptic_admission_render_slot_wait_seconds_bucket[5m]))
```

## Reconciliation queue

| Metric | Type | Description |
|--------|------|-------------|
| `haptic_reconciliation_queue_wait_seconds` | Histogram | Time a triggered reconciliation waits in the coordinator queue before processing starts; rising values indicate the controller can't keep up with change volume |

## Event bus backpressure

These complement `haptic_events_published_total` / `haptic_event_subscribers` from above.

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `haptic_events_dropped_critical_total` | Counter | — | Critical event drops that can interrupt configuration delivery |
| `haptic_events_dropped_observability_total` | Gauge | — | Drops from observability-only subscribers (expected under load, non-alerting) |
| `haptic_events_dropped_by_subscriber_total` | Counter | `subscriber`, `event_type` | Critical per-subscriber drop counts; a series appears after its first drop |

## Build info

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `haptic_build_info` | Gauge | `version`, `haproxy_version`, `go_version` | Always `1`; useful for joining build metadata into other queries |

```promql
# Attach the version from the same scraped controller
haptic_reconciliation_total * on(job, instance) group_left(version) haptic_build_info
```
