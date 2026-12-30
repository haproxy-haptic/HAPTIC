# Changelog

All notable changes to HAPTIC — the controller and its Helm chart — are
documented in this file. Controller changes are listed first; chart changes
(values, templates, chart defaults) follow under each release's "Helm chart"
subsection.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Changed

- Startup validation that ends without a failed test, because no test finished in time or the resource schemas weren't available, sets the `HAProxyTemplateConfig` status to `Unknown` (`ValidationInconclusive`) instead of `Invalid` (`LoadGateFailed`). The message names the tests that were still running and the setting that allows more time.
- `LOAD_GATE_TIMEOUT` limits the time without a finished validation test instead of the whole startup validation.

### Fixed

- A starting controller no longer restarts forever when its node is too slow to run all validation tests within the startup probe's window. It keeps running while tests finish, logs its progress, and stops only when no test finishes for 4 minutes ([#944](https://github.com/haproxy-haptic/HAPTIC/issues/944)).

### Helm chart

#### Changed

- `controller.startupProbe` requests `/livez`, which passes while startup validation progresses. `controller.startupProbe.failureThreshold` now sets how long the controller waits for the next finished validation test. If your values set `controller.livenessProbe.httpGet.path` to something other than `/livez`, the startup probe stays on `/healthz` and the whole startup must still fit into its window.

## [0.21.0] - 2026-12-30

### Helm chart

#### Added

- A WAF policy with `enforcement: deny` can set `requestBody.enforcement: detect` to observe request bodies while it keeps blocking on the URL, headers and other metadata. The metadata check runs first and without the body, and the new `waf_body_*` access-log fields show what enforced body inspection would have answered. See [observe request bodies](https://haproxy-haptic.org/docs/latest/operations/waf-policies/#observe-request-bodies).

#### Security

- The bundled WAF plugin is v0.13.2. The `waf_matched_var` access-log field no longer contains request content that a client sent as a field name, such as a query string without `=`; it shows `<withheld>` instead, as in `ARGS:<withheld>`. See [classify hits from the access log](https://haproxy-haptic.org/docs/latest/operations/waf-tuning/#classify-hits-from-the-access-log).

#### Fixed

- With the Go WAF engine, `waf_matched_var` includes matches in XML bodies (`XML:/*`, `XML://@*`).

## [0.20.0] - 2026-12-29

### Helm chart

#### Added

- `extraContext.clientOpenConnections` caps how many connections one client address holds open on each HAProxy pod, so a client can't use up the pod's connection slots. It's off by default. `detect` logs clients above `limit` in the new `client_open_connections` access-log field, and `deny` closes their extra connections. See [open connections per client](https://haproxy-haptic.org/docs/latest/operations/security/#open-connections-per-client).

#### Fixed

- `extraContext.clientConnections` counts and refuses clients by the address in the PROXY protocol header. Since 0.17.1 it judged the load balancer's address, so with a private load balancer address no client was limited, and with a public one all clients shared one budget. Plain HTTP connections, and HTTPS connections while TLS passthrough is in use, had no address and weren't limited. The `client_ip_peer` access-log field had the same error.

## [0.19.0] - 2026-12-26

### Helm chart

#### Changed

- The bundled maxmind plugin is v0.8.0. It reports each GeoIP database's build time and the time the spoa-hub loaded it as `plugin_maxmind_database_build_timestamp_seconds{database}` and `plugin_maxmind_database_loaded_timestamp_seconds{database}`, so the age of the served data is `time() - plugin_maxmind_database_build_timestamp_seconds`.

## [0.18.0] - 2026-12-26

### Helm chart

#### Added

- `extraContext.clientErrorPenalty` holds back clients that collect too many error responses, such as scanners probing for paths or unknown hosts, or credential stuffing, on every route. Each counted response (by default every `4xx` except `429`), from a backend, from HAPTIC's own refusals or the `404` for a request no route matches, adds to the client's count in the shared rate-limit store, which drains at `limit` per `window`; in `deny` mode a client at the limit gets `429` with `Retry-After`, and the `client_error_penalty` access-log field records `detect` or `deny`. Needs `rateLimit.shared.enabled`.
- Templates can run rules right before a request-time error response through the `refusal-hooks-*` extension point, which `Refusal` renders and `RefusalHook` renders for other error responses.
- `rateLimit.shared.managedStore.podSpec` sets the managed Valkey store's `priorityClassName`, `nodeSelector`, `tolerations`, `affinity` and `topologySpreadConstraints`. An empty field keeps the chart default; a set `affinity` or `topologySpreadConstraints` replaces that field's default.

#### Changed

- The managed rate-limit store spreads its pods across zones (`topology.kubernetes.io/zone`, `ScheduleAnyway`) as well as nodes, so one zone outage no longer takes every Valkey pod and Sentinel. With shared rate limiting on, the upgrade changes the store's pod template and its pods roll one at a time; each replacement is placed by the new spread where the cluster has room.

## [0.17.1] - 2026-12-24

### Helm chart

#### Fixed

- `haproxy-haptic.org/src-ip-header` and `haproxy.org/src-ip-header` set the client address before any rule reads it. The rate-limit allowlists, source-range access control, the SPOA hub's shared and client rate limits, the WAF and the GeoIP lookup used to judge the address of the proxy in front of HAProxy on such routes. The client connection limit keys on the TCP peer, also after an operator snippet's `set-src`.

## [0.17.0] - 2026-12-24

### Helm chart

#### Added

- `extraContext.clientRateLimits` gives classes of clients a fleet-wide budget across all routes, charged per client in addition to the route's own budget. A limit selects requests by a transaction variable that an earlier template sets, so any template can classify clients, by reputation, country or anything else a request carries. A refusal answers `429` with the limit's `Retry-After` and names the limit in the `client_rate_limit` access-log field. Needs `rateLimit.shared.enabled`.

#### Changed

- Per-client limits count an IPv6 client by its `/64` instead of its full address, which changes how existing limits behave. An IPv6 client used to get a fresh budget from each address of its prefix, which made every limit free to evade. This applies to the shared and per-pod rate limits keyed on the client (including the haproxy.org, ingress-nginx and haproxy-ingress compatibility annotations), `clientConnections`, `waf.clientPenalty` and `bandwidth-limit-scope: client`. IPv4 clients and IPv6 addresses that embed an IPv4 address (IPv4-mapped, IPv4-compatible, 6to4) still key on the full address. `extraContext.clientKey.ipv6PrefixLength` (default `64`, 1 to 128) sets the prefix; `128` restores the previous keying. Allowlists, blocklists and exemptions still match the full address. Budgets that were counted per address start again under the new key after the upgrade.

#### Fixed

- `DispatchSharedRateLimit` can be called more than once for one request. Each call clears the previous call's hub results before its own exchange, so a second budget whose exchange times out or finds the hub down reads as unavailable instead of inheriting the first call's verdict. The `X-RateLimit-*` headers and the `rate_limit_allowed` and `rate_limit_remaining` log fields report the last dispatched budget.

## [0.16.2] - 2026-12-23

### Helm chart

#### Fixed

- The plugins' derived concurrency ceiling (`maxConcurrency` of `waf` and `api-gateway`) no longer counts the sidecar memory the maxmind plugin holds. The databases' `maxSize` (or `blobs.maxSize` without one) and the lookup cache (256 bytes per `cacheSize` entry) come off the memory before the 8 MiB per call. Raising the hub's memory for GeoIP databases used to raise the ceiling as if it were room for more concurrent calls.

## [0.16.1] - 2026-12-23

### Helm chart

#### Fixed

- The bundled GeoIP validation tests pass in a deployment that sets `extraContext.maxmind.cacheSize` or `lockDatabases`. The deployment's values used to reach the tests' 64 MiB memory checks, so the controller refused the configuration.

## [0.16.0] - 2026-12-23

### Added

- `blob.Fetch` takes `http.Fetch`'s authentication map as an optional third argument, so a template can download a blob from a registry that needs a bearer token or a username and password.
- `blob.Fetch` sources of one `tar.gz` archive that differ only in `member` no longer conflict: each member is its own blob, and members with the same URL, options and credential share one download that extracts all of them.

### Changed

- `http.Fetch` and `blob.Fetch` drop credentials on a redirect that changes the scheme, not only on one that changes the host or port.
- A rotated `http.Fetch` or `blob.Fetch` credential no longer replaces the source: the accepted content keeps serving while the URL is downloaded again with the new credential, and stays if the new credential is refused.
- The controller is built against Kubernetes client libraries 0.38.0 and updated Go dependencies, including client-native 6.4.8, gRPC 1.86.0 and klauspost/compress 1.21.0.

### Helm chart

#### Added

- `extraContext.maxmind.databases.<name>.auth` downloads a database with a bearer token or a username and password from a Secret in the release namespace. The credential never leaves the Secret and isn't sent to a redirect target on another origin.
- `extraContext.maxmind.lockDatabases` locks the GeoIP databases in the spoa-hub's memory, so no lookup reads from disk. Locked databases count twice against `spoaHub.resources.limits.memory`, since a reload locks a new version before it releases the old one, and locking needs a `RLIMIT_MEMLOCK` from the container runtime. A refused lock leaves the databases serving unlocked.
- `extraContext.maxmind.cacheSize` enables the maxmind plugin's LRU cache of lookup results (default `0`, off). Each entry counts 256 bytes against `spoaHub.resources.limits.memory`.

#### Changed

- GeoIP lookups run once per connection: the first request of a connection sends the client address to the maxmind plugin, and later requests and HTTP/2 streams of that connection reuse the results from session variables. `txn.hub.maxmind.<outputVar>` and its `_status` stay the interface. A new database version reaches an existing connection only when the client reconnects. While any lookup sets an `input` other than `ip`, every request is still looked up.
- The agent drops a blob's pages from the page cache after writing it, so the memory of a GeoIP database is charged to the spoa-hub that reads it, not to the agent.
- The bundled maxmind plugin is v0.7.0. It memory-maps the GeoIP databases instead of copying them into the spoa-hub's memory, so their pages are reclaimable page cache. The chart no longer counts database sizes against the spoa-hub memory limit: it requires 64 MiB plus the lookup cache, where it used to require 64 MiB plus twice the databases. Memory above that keeps the databases cached; a lookup on a page the kernel dropped reads it from disk.

#### Fixed

- A new GeoIP database version now takes effect when the spoa-hub reloads the maxmind plugin. The plugin used to keep serving the version it first loaded until the HAProxy pod restarted.

## [0.15.2] - 2026-12-17

### Security

- Controller images now use HAProxy 3.0.33, 3.2.29, 3.3.20, 3.4.10 or 3.5.1 for configuration validation.

### Helm chart

#### Security

- The chart selects the same patched HAProxy versions for traffic handling. The default moves from 3.4.9 to 3.4.10. The [upstream fixes](https://www.mail-archive.com/haproxy@formilux.org/msg47926.html) address request smuggling, rule bypass and client certificate verification bypass. If you set `haproxy.image.tag` or maintain your own `haproxyPatchVersions` map, update those values too.

#### Fixed

- TCPRoute now divides each backend’s weight across its ready endpoints. Scaling one Service no longer multiplies its share of TCP connections.

## [0.15.1] - 2026-12-17

### Security

- Update the bundled SPOA hub and fingerprinting, mirror, rate limiter, SSO authentication, and WAF plugins to use patched Rust dependencies and a Go 1.27.5 WAF build.
- Update the controller’s Go HTTP dependencies, including golang.org/x/net 0.65.0.

## [0.15.0] - 2026-12-12

### Security

- The controller is built with Go 1.27.5, which fixes GO-2026-7037, GO-2026-7038, GO-2026-7039, GO-2026-7049, GO-2026-7051 and GO-2026-7052 in net/http, its HTTP/2 implementation, mime/multipart and encoding/json; govulncheck finds the mime/multipart one reachable through the admission webhook's HTTP server.

### Helm chart

#### Added

- `haproxy-haptic.org/queue-priority-source-ranges` serves queued requests from the listed client CIDRs first while a backend's servers are at their `maxconn` ([#877](https://github.com/haproxy-haptic/HAPTIC/issues/877)).

## [0.14.1] - 2026-12-11

### Fixed

- `HAProxyCfg.status.deployedToPods[].workerOpsPlanID` records the plan a pod serves after runtime operations, also across a failed sync. It was never written, so after a runtime-only apply the entry showed only a running plan that trails the applied one and never counted as a worker receipt for retained recovery ([#866](https://github.com/haproxy-haptic/HAPTIC/issues/866)).

### Helm chart

#### Fixed

- The access log's `waf_error`, `rate_limit_error`, `client_connections_error` and `waf_client_penalty_error` carry HAProxy's SPOE error code as a number. Since 0.14.0 they logged `true`, because HAProxy keeps the code in a boolean sample ([#867](https://github.com/haproxy-haptic/HAPTIC/issues/867)).

## [0.14.0] - 2026-12-11

### Security

- The controller uses golang.org/x/net 0.64.0, which fixes GO-2026-7051: excessive CPU consumption in IDNA processing, reachable through its outbound HTTPS transport.

### Helm chart

#### Added

- The access log records why the SPOA hub gave no verdict: `waf_error` and `rate_limit_error` carry HAProxy's SPOE error code (`option set-on-error`) for the WAF and the shared rate limit, and `client_connections_error` and `waf_client_penalty_error` for those controls when enabled. Before, a `503` with `denied_by=waf_unavailable` had no cause in any log or metric when the request never reached the hub ([#856](https://github.com/haproxy-haptic/HAPTIC/issues/856)).

#### Fixed

- A new HAProxy pod turns Ready only once its SPOA hub runs a configuration from the controller. During an upgrade, the new pods received the previous release's render while the new templates validated. Their hub rejected it and kept its bootstrap WAF, which has no applications, so fail-closed routes answered `503` ([#852](https://github.com/haproxy-haptic/HAPTIC/issues/852)). A later rejection keeps a running pod Ready, as before. The gate reads `/ready` from the bundled SPOA hub, now v0.14.0, and needs `spoaHub.hub.metricsAddr` set, which it is by default.

## [0.13.1] - 2026-12-10

### Fixed

- Pre-rollout preparation keeps the existing validators sidecar until the templates are applied. A newer sidecar no longer starts on the previous release's configuration, which could crash it and stall the upgrade ([#848](https://github.com/haproxy-haptic/HAPTIC/issues/848)).

## [0.13.0] - 2026-12-09

### Added

- The bundled SPOA hub reports `spoa_frame_receive_delay_seconds` and `spoa_frame_reply_delay_seconds` by `message`: how long a frame took from HAProxy starting to process its message until the hub read it and until the hub answered it. The chart's SPOE messages send HAProxy's start as `hub.started_us`, which plugins never see. These show WAF verdicts lost to time spent before the hub, such as SPOP connection setup or CPU contention, which the hub's own latency metrics do not include.
- A `collapse_blank_lines` post-processor replaces each run of empty or whitespace-only lines with one empty line in a single pass ([#824](https://github.com/haproxy-haptic/HAPTIC/issues/824)).
- The controller's and the agent's `/metrics` endpoints serve the Go runtime (`go_*`) and process (`process_*`) series, so heap, GC and goroutine trends are visible over time ([#802](https://github.com/haproxy-haptic/HAPTIC/issues/802)).
- Select a built-in or managed HTTP hardening profile for the chart’s HTTP traffic listeners with `extraContext.httpFrontendHardeningProfile` on HAProxy 3.5. HAPTIC applies edits to flags in managed profiles through the runtime socket; children inherit edits unless they override the flag. See [HTTP hardening profiles](https://haproxy-haptic.org/docs/dev/operations/haproxy-versions/#managed-http-hardening-profiles).
- Select `haproxyVersion: "3.5"` for HAProxy Community 3.5. Eligible backend and endpoint removals drain in HAProxy, runtime server creation inherits backend defaults, and the bundled JWT policy uses the dedicated public-key verifier once the fleet reaches 3.5. The chart default remains 3.4 LTS.
- A server record's `template` key declares a `server-template` of that many slots. Any change to it reloads, since `add`, `set` and `del server` cannot address the slots as one. `currentConfig` lists no entry for it, since its slots get their names and addresses at runtime.
- `blob.Fetch(url, options)` downloads a binary file, such as a GeoIP database, to the controller's disk with the new `--blob-dir` flag. It refreshes, unpacks gzip or one tar.gz member, enforces `maxSize` (capped by `--blob-max-size`) and an optional SHA-256 pin, and accepts each version like `http.Fetch` content. The handle's `path` is where the data plane reads the blob. Metrics `haptic_blob_fetch_errors_total` and `haptic_blob_content_revoked_total`, and the `BlobContentRevoked` Warning Event, report failures ([#743](https://github.com/haproxy-haptic/HAPTIC/issues/743)).
- The agent stores content-addressed blobs with `--blob-dir` (`PUT` and `GET /v1/blobs/{sha256}`, bounded by `--blob-max-size`, default 256 MiB) and refuses an apply naming `required_blobs` it lacks with `missing_blobs`. The controller streams each blob a pod lacks before an apply and takes a lost blob back from a pod that holds it. `capabilities.supports_blobs` is true once every pod's agent stores blobs; until then `blob.Fetch` returns an empty handle ([#743](https://github.com/haproxy-haptic/HAPTIC/issues/743)).
- The WAF guide includes a gRPC policy that enforces metadata rules while preserving client and server streaming.
- The access log's `waf_rule_ids` names the scoring rules behind a WAF verdict, most severe first (`930130,920420`). In CRS's anomaly mode `waf_rule_id` is the scoring rule 949110 for every request over the threshold ([#692](https://github.com/haproxy-haptic/HAPTIC/issues/692)). A custom hub image needs WAF plugin v0.11.0 or later; with an older plugin the field stays empty and is dropped.
- `haptic_haproxy_reloads_total` and `haptic_agent_reloads_total` carry a `reason` label, such as `requested`, `op_rejected`, `divergence` or `external` for a new worker the agent didn't start. `/v1/state` and apply answers report the pod's reload counts by reason. See [Reload reasons](https://haproxy-haptic.org/docs/dev/operations/metrics-reference/#reload-reasons) ([#793](https://github.com/haproxy-haptic/HAPTIC/issues/793)).
- Templates can declare a map sensitive with `planRegistry.SensitiveMap()` or the `RegisterMap` option `sensitive`. HAPTIC publishes it as a Kubernetes Secret, keeps its entries out of `HAProxyCfg`, `currentFiles`, and CLI output, and still delivers it to HAProxy. Validation tests read it through the `sensitive-map:<name>` target.

### Fixed

- The controller compiles the template engine once per configuration and shares it among the template check, the validation tests and the renderer.
- A replica that never led no longer warns "Lost leadership", emits a `leader.lost` event or counts a `haptic_leader_election_transitions_total` transition when it leaves the election, as every follower did on a config change or shutdown.
- The "Taking leadership with a cold graph" warning names why the warm-up left no graph: it failed, was cancelled, was discarded because an input changed, was skipped, is still running or has not run yet. Before, it always pointed at a render-warmer error, also when none was logged.
- The controller's first render after start holds each watched resource once as a graph input and once decoded. Before, it also kept the encoded input, a second graph copy and a cache-key copy, and copied every input again at commit, so start-up memory peaked well above the watched data ([#819](https://github.com/haproxy-haptic/HAPTIC/issues/819)).
- The bundled SPOA hub keeps reading a connection while a frame on it waits for a full plugin. Before, the frames HAProxy pipelined behind it sat unread while their `timeout processing` ran, and during a burst the hub evaluated them after HAProxy had already continued the requests without a verdict ([#817](https://github.com/haproxy-haptic/HAPTIC/issues/817)).
- The bundled SPOA hub no longer evaluates frames whose SPOE agent's `timeout processing` has passed; the chart sends each agent's timeout to the hub as its frame deadline, and `spoa_messages_expired_total` counts the skipped messages by `message` ([#812](https://github.com/haproxy-haptic/HAPTIC/issues/812)).
- The bundled SPOA hub admits a burst of plain requests up to each plugin's concurrency limit, and keeps a lightly loaded plugin's adaptive limit when an occasional call runs slowly, so requests no longer wait until HAProxy's processing timeout without a WAF verdict.
- Admission no longer renders and checks the configuration for an object that no watched resource selects before or after the change, such as an Ingress of another class ([#795](https://github.com/haproxy-haptic/HAPTIC/issues/795)).
- The controller no longer keeps every `validationTest`'s rendered output while the startup load gate and live config validation run the suite. With about 1,100 tests, start-up memory peaked at twice what the suite needs ([#794](https://github.com/haproxy-haptic/HAPTIC/issues/794)).
- `haptic_render_errors_total` counts only renders that failed. A render stopped because an input changed while it ran, or whose output HAProxy had already refused, counts in the new `haptic_render_discarded_total` by `cache_state` and `reason` instead. Before, these raised the error counter with nothing logged above Debug ([#792](https://github.com/haproxy-haptic/HAPTIC/issues/792)).
- `haptic_haproxy_reloads_total` counts every reload the agents report. Before, it missed paced reloads, read-back and rollback reloads, crash recovery and restarted HAProxy containers, so it could stay flat while pods reloaded ([#793](https://github.com/haproxy-haptic/HAPTIC/issues/793)).
- The pre-rollout hook no longer waits for the existing controller to become Ready before applying the incoming templates. It waits until every controller Pod runs the validated build. Before, a controller that its current configuration kept unready, for example one watching Secrets in a namespace that doesn't exist, timed out every hook attempt, so an upgrade with the fixed configuration could never be applied ([#783](https://github.com/haproxy-haptic/HAPTIC/issues/783)).
- A HAProxy pod terminating during a deployment no longer applies the `deployFailed` status variant. Before, the Ingress library cleared `status.loadBalancer.ingress` on every Ingress of the class until the retry a few seconds later, and external-dns with `--policy=sync` deleted their DNS records ([#781](https://github.com/haproxy-haptic/HAPTIC/issues/781)).
- A rolling update of the managed shared rate-limit store, such as a Valkey image bump, keeps a writable primary. A pod is Ready only once it is the primary or an in-sync replica, a primary hands its role to a replica through Sentinel before it exits, and a starting pod follows only a master that reports itself as one. Before, a roll could leave two replicas replicating from each other, and the store had no primary for about 45 seconds ([#773](https://github.com/haproxy-haptic/HAPTIC/issues/773)).
- A standby controller no longer takes over leadership with its previous configuration while it is loading a configuration change. Taking over in that window rolled the fleet back to the previous configuration for a few seconds and, with session tickets enabled, replaced the TLS session-ticket keys, so existing sessions could not resume.
- The managed shared rate-limit store's Valkey and Sentinel pods meet Pod Security Admission's restricted level: they run as the image's valkey user with no privilege escalation, no capabilities, the default seccomp profile and a read-only root filesystem. A namespace that enforces restricted refused them before, so the store never started and every SPOA sidecar fell back to its emergency limiter.
- Live config validation resumes the unfinished fixture tests after a suite timeout. Each replica keeps its own progress for the same candidate, effective configuration, schemas and HAProxy version ([#732](https://github.com/haproxy-haptic/HAPTIC/issues/732)).
- Pre-rollout preparation updates the controller and its existing validators sidecar together, preventing mixed-version admission checks and a second rollout for image-only upgrades ([#724](https://github.com/haproxy-haptic/HAPTIC/issues/724)).
- The hosted playground resumes stalled engine downloads using byte ranges and verifies the reconstructed engine before rendering ([#713](https://github.com/haproxy-haptic/HAPTIC/issues/713)).
- The agent no longer echoes a rejected map key or value in its error message.
- Shared rate limiting no longer stays on per-pod budgets for an extra cooldown after a Valkey failover (rate-limit plugin v0.4.3, [#668](https://github.com/haproxy-haptic/HAPTIC/issues/668)).
- Admission can complete a valid write or server-side dry run through one authenticated controller peer when the local external validator stalls or refuses connections. If neither replica can validate, the client receives a retryable error ([#727](https://github.com/haproxy-haptic/HAPTIC/issues/727)).

### Changed

- The bundled SPOA hub is v0.13.1 (was v0.13.0), and its plugins are new releases built with Rust 1.100: WAF v0.13.0 (was coraza v0.10.1), api-gateway v0.1.2, external-auth v0.6.2, fingerprinting v0.3.2, maxmind v0.5.2, mirror v0.6.2, rate-limit v0.6.2 and sso-auth v0.4.3. The mirror plugin's HTTPS client uses the aws-lc-rs crypto provider instead of ring.
- The bundled SPOA hub and its plugins use less CPU and memory per request: release builds optimized with request profiles on AMD64, ARM64 and ARMv7, jemalloc, blocking workers started on demand, fewer allocations when decoding HAProxy messages, reused metric handles, and serial WAF calls kept on one worker under sustained single-CPU load.
- The access log's `waf_rules_hit` and the per-rule WAF metric no longer count routine OWASP CRS bookkeeping matches by default.
- Admission, HTTP-store promotion and input selection run `haproxy -c` and the rendered-output validators at the same time, so validation takes the longer of the two instead of their sum. A configuration both refuse still reports HAProxy's error ([#822](https://github.com/haproxy-haptic/HAPTIC/issues/822)).
- Templates compile each `regexp()` pattern and each `regex_search` pattern with a counted repeat such as `{0,62}` once per engine instead of on every call. The `regex_search` cache bounds the total size of the programs it keeps rather than each one ([#824](https://github.com/haproxy-haptic/HAPTIC/issues/824)).
- Admission reuses HAProxy's strict-DNS verdict on an identical configuration for `controller.config.controller.admissionVerdictMaxAge` (default `30s`, `0` checks every admission), so repeated server-side dry runs of an unchanged object no longer each run `haproxy -c`. Reused checks count in `haptic_haproxy_checks_reused_total{validator="admission"}` ([#810](https://github.com/haproxy-haptic/HAPTIC/issues/810)).
- The bundled SPOA hub no longer exports `spoa_inflight_gate_capacity`. `spoa_backpressure_waits_total` and `spoa_backpressure_wait_seconds` now count waits for a plugin slot.
- A deploy that changes nothing no longer re-applies each HAProxy pod's unchanged `HAProxyCfg` status entry. The controller skips the apply while its informer cache shows the entry as the pod last applied it; drift-prevention rounds still verify every entry with live reads ([#791](https://github.com/haproxy-haptic/HAPTIC/issues/791)).
- Adding or removing a TLS certificate updates HAProxy at runtime instead of reloading it, wherever its crt-list line lands. A change to the default certificate, or one that would change which line serves an SNI name two lines share, still reloads.
- `haptic_rejected_watched_inputs` carries `resource_type`, `namespace`, and `name` labels, one series per rejected resource, so an alert names the resource to fix.

### Security

- The bundled SPOA hub and its api-gateway and sso-auth plugins use serde_json 1.0.157, which fixes RUSTSEC-2026-0649.
- Validation output (`haptic validate`, the startup load gate, and admission errors) no longer shows secret-file or SSL certificate content: the determinism check names a differing file without diffing it, and failed `secret:` and `cert:` assertions show no preview ([#675](https://github.com/haproxy-haptic/HAPTIC/issues/675)).
- Templates can register key material HAProxy reads with `fileRegistry.Register("sensitive-file", …)`. HAPTIC publishes it as a Kubernetes Secret, writes it to `ssl/`, and keeps it out of `HAProxyCfg`, `currentFiles`, and CLI output; templates read it back through `currentSensitiveFiles` ([#674](https://github.com/haproxy-haptic/HAPTIC/issues/674)).
- `haptic validate --dump-rendered` and `--snapshot-dir` list SSL certificates, secret files, and sensitive maps by name only; they no longer print certificate private keys or other secret content ([#689](https://github.com/haproxy-haptic/HAPTIC/issues/689)).
- A `k8sResources` entry with `sensitive: true` keeps its rendered output out of validation output: the determinism check names the template without diffing it, and failed `k8s:` assertions show no content; `--dump-rendered` and `--snapshot-dir` list it by name only ([#690](https://github.com/haproxy-haptic/HAPTIC/issues/690)).

### Helm chart

#### Added

- Site health makes HAPTIC a health source for health-checked DNS and global load balancing: every HAProxy replica probes each site in `extraContext.siteHealth.sites`, and the fleet withdraws a site a majority calls sick until it has been healthy for 2 minutes. Checkers read the verdict from `/.well-known/haptic/sites/<name>`, or get `503` on their own request through a withdrawn site where an Ingress sets `haproxy-haptic.org/site-health-check`. Fewer than two voters, a replica that sees every site of a group sick, and a verdict above the group's `maxWithdrawnPercent` withdraw nothing; `sites.<name>.group` keeps the sites of unrelated services from holding each other back. A site may leave out `address`: it is still probed and served on its status endpoint, but never answers the in-band check. Replicas exchange votes on `extraContext.siteHealth.port` (8405), which the HAProxy NetworkPolicy opens between HAProxy pods only. See [Site health for DNS and global load balancing](https://haproxy-haptic.org/docs/dev/operations/site-health/).
- `controller.config.controller.admissionVerdictMaxAge` sets how long admission reuses a strict-DNS `haproxy -c` verdict (default `30s`) ([#810](https://github.com/haproxy-haptic/HAPTIC/issues/810)).
- On HAProxy 3.5+, HTTP access logs identify the hardening rule that rejected client or backend traffic. HTTP and TCP access logs also identify the worker that handled the connection.
- The access log's `tls_group` names the key exchange group a TLS connection negotiated, such as `X25519` or `X25519MLKEM768`. It needs HAProxy 3.2 or later.
- `extraContext.clientConnections` limits how many new connections one client address opens across all HAProxy pods, counted in the shared rate-limit store. In `deny` mode a client over the budget gets `429`, and every pod then closes its new connections before the TLS handshake for `denyFor`. `detect` only records the `client_connections` access-log field. `extraContext.timeoutClientHandshake` sets HAProxy's `timeout client-hs` ([#760](https://github.com/haproxy-haptic/HAPTIC/issues/760)).
- `haproxy.autoscaling` scales the HAProxy Deployment with a plain HorizontalPodAutoscaler on the `haproxy` container's CPU, without KEDA, and leaves `replicas` off the Deployment while on ([#761](https://github.com/haproxy-haptic/HAPTIC/issues/761)).
- `haproxy.keda.annotations` sets annotations on the ScaledObject, merged over `commonAnnotations`. With `scaledobject.keda.sh/transfer-hpa-ownership: "true"` and `haproxy.keda.advanced.horizontalPodAutoscalerConfig.name`, KEDA adopts the HPA of `haproxy.autoscaling` when you switch to KEDA, so `replicas` never returns to the Deployment.
- `haproxy-haptic.org/externalname-slots` sets the slot count of an Ingress's `ExternalName` backends, from 1 to 64 (default 8). A slot keeps its address while it stays in the answer or within the 5-minute hold, even when its health check fails, so a name whose addresses can fail together needs more slots to keep the backend up. An out-of-range value is rejected at admission; at reconcile the backend keeps the default and the Ingress gets a warning Event.
- `extraContext.waf.clientPenalty` throttles clients that keep triggering WAF rules: anomaly scores add up per client IP and WAF policy in the shared rate-limit store, and a client at `scoreLimit` gets `429` from every HAProxy pod before the WAF runs. `detect` mode only records the `waf_client_penalty` access-log field. Requires `rateLimit.shared.enabled`.
- `extraContext.ipBlocklists` refuses clients whose address is on a public blocklist. It's off by default; when enabled, the Spamhaus DROP lists apply, and further bundled or custom lists are opt-in.
- `extraContext.maxmind.databases` and `extraContext.maxmind.lookups` deliver GeoIP databases to the bundled maxmind plugin: the controller downloads and refreshes each database, and every request gets each lookup's result as `txn.hub.maxmind.<outputVar>`. Lookup paths can index arrays, such as `[subdivisions, "0", iso_code]`. Declaring a database enables the plugin ([#743](https://github.com/haproxy-haptic/HAPTIC/issues/743)).
- `blobs.enabled` gives the controller and each HAProxy pod a disk-backed `blobs` volume of `blobs.sizeLimit` at `/var/lib/haptic/blobs`, read-only in the validator and the spoa-hub, and starts the controller and the agent with `--blob-dir`; `blobs.maxSize` caps one blob. It's on whenever `extraContext.maxmind.databases` is set ([#743](https://github.com/haproxy-haptic/HAPTIC/issues/743)).
- Set `spoaHub.plugins.waf.engine: rust` to inspect requests and validate WAF policies with the bundled Rust engine, which follows ModSecurity v3 rather than Go Coraza. Go Coraza remains the default.
- `haproxy-haptic.org/upstream-authorization-secret` replaces the request's `Authorization` header with a value from a Secret in the Ingress's namespace, after every client check ([#672](https://github.com/haproxy-haptic/HAPTIC/issues/672)).
- `HAProxyRoutePolicy` `spec.upstreamAuthorization.secretRef` does the same for HTTPRoute and GRPCRoute rules, from an immutable Secret in the policy's namespace ([#676](https://github.com/haproxy-haptic/HAPTIC/issues/676)).
- WAF policies accept `extends: <policy>` to build on a trusted policy, so a per-route exclusion no longer copies the whole baseline; self-service policies can extend trusted ones ([#694](https://github.com/haproxy-haptic/HAPTIC/issues/694)).

#### Changed

- **BREAKING:** The SPOA hub's WAF plugin is renamed from `coraza` to `waf`: move `spoaHub.plugins.coraza` to `spoaHub.plugins.waf`, read its variables as `txn.hub.waf.*`, and update dashboards and alerts from `plugin_coraza_*` to `plugin_waf_*` metrics. A render that still sets `spoaHub.plugins.coraza` fails.
- `spoaHub.plugins.waf.maxQueue` defaults to `64` instead of `0`. A burst of parallel requests above the WAF plugin's adaptive concurrency limit, such as a package manager fetching many index files at once, now waits for a slot within `timeoutMs` instead of being answered `overloaded` and marked `waf_degraded`. Set `0` to restore the previous behaviour.
- The base library collapses blank lines in `haproxy.cfg` with `collapse_blank_lines` instead of a regular-expression template; the output is unchanged and the step is about 20 times faster ([#824](https://github.com/haproxy-haptic/HAPTIC/issues/824)).
- **BREAKING:** `vector.socketPath` is removed because HAProxy now reaches Vector over loopback UDP. A render that still sets it fails until you delete it from your values.
- Backends without an explicit algorithm use `balance random` (power of two choices) instead of `roundrobin`, steering requests away from loaded pods. Set `haproxy-haptic.org/load-balance: roundrobin` to keep the previous distribution.
- **BREAKING:** `haproxy-haptic.org/auth-secret`, `api-key-secret`, `hmac-secret`, `consumer-groups-secret`, `backend-crt-secret`, and `request-schema-secret` read Secrets only from the Ingress's namespace. Admission rejects a reference to another namespace, and an existing Ingress with one answers `503` with a Warning Event. To migrate, copy the Secret into the Ingress's namespace and reference it by name. `backend-ca-secret`, `auth-tls-secret`, and `jwt-secret` still accept other namespaces.
- HAProxy always listens on `haproxy.ports.http` and `haproxy.ports.https`, even with no Ingress or Gateway; a request that matches no route gets `404` and HTTPS uses the default certificate. Adding the first route or removing the last no longer reloads HAProxy. `ingressDefaultHTTPS: false` now only keeps hosts without `spec.tls` out of the global HTTPS redirect.
- **BREAKING:** while `waf.ingressPermissions.allowEnforcementOverride` is `false` (the default), a self-service WAF policy whose `enforcement` differs from `waf.dispatch.defaultEnforcement` can't be selected: admission rejects a route or catalog change that would select it, and an existing route selecting it answers `503` with a `WafPolicyUnavailable` Event. A release whose enforcement matches can still serve the policy ([#749](https://github.com/haproxy-haptic/HAPTIC/issues/749)). Remove `enforcement` from the policy, or set `allowEnforcementOverride: true` ([#693](https://github.com/haproxy-haptic/HAPTIC/issues/693)).
- A backend of an `ExternalName` Service is a `server-template` of 8 slots resolved through the new `dns-pool` resolvers section instead of one server. Each slot holds a distinct address of the name's answer, so traffic spreads over up to 8 of its A records. `dns-pool` keeps an address 5 minutes after it left the answer (`hold obsolete 300s`), so names that answer a few addresses of a large pool at a time, such as object-store endpoints, no longer move the server on almost every lookup and log `IP changed` each time. DNS changes stay runtime-only: the rendered configuration doesn't change, so they never reload HAProxy. The slots carry no `guid`. The `dns` section is unchanged.
- `spoaHub.resources.limits.memory` defaults to `384Mi` (was `256Mi`), enough for the 64 distinct WAF policies `selfService.limits.maxTotalPolicies` allows by default. With 48 or more, the sidecar was OOM-killed on reload ([#698](https://github.com/haproxy-haptic/HAPTIC/issues/698)).

#### Fixed

- With trace export enabled, an upgrade no longer makes new controllers run the `validationTests` suite twice. The chart wrote its version into the HAProxyTemplateConfig as `tracing.otlp.serviceVersion`, so each upgrade also changed the config. The `service.version` span attribute now defaults to the running controller's version, which templates read as `runtimeEnvironment.ControllerVersion` ([#823](https://github.com/haproxy-haptic/HAPTIC/issues/823)).
- With both `controller.templateLibraries.gateway` and `controller.templateLibraries.hapticAnnotations` disabled, the configuration renders again instead of failing with `incremental group "jwt-resource-metadata" is not configured`. This also fixes the playground's Ingress and vendor-annotation presets.
- WAF routes with deny enforcement return HTTP 503 when inspection is unavailable, including when Coraza times out.
- An invalid self-service WAF catalog no longer makes admission reject every Ingress and configuration change. Admission still rejects the catalog itself and any Ingress that selects a policy from it.
- Fetched OWASP Core Rule Sets load their matching setup file before rule evaluation and honor per-policy CRS tuning and path-scoped exclusions.
- An Ingress can now be applied alongside its self-service WAF policy. Admission warns if the policy is still missing, and the reconciled route returns `503` until the policy is available ([#703](https://github.com/haproxy-haptic/HAPTIC/issues/703)).
- HAProxy sends access-log records to the Vector sidecar over UDP on `127.0.0.1:9514` instead of a Unix datagram socket, whose 10-record queue dropped records on every reload ([#677](https://github.com/haproxy-haptic/HAPTIC/issues/677)).
- Vector exports `haptic_access_log_dropped_records_total`, and the `HAProxyAccessLogRecordsDropped` alert fires on it.
- A WAF policy that leaves out `enforcement` uses `waf.dispatch.defaultEnforcement` instead of `deny`, so a self-service policy no longer starts blocking routes under a `detect` installation ([#693](https://github.com/haproxy-haptic/HAPTIC/issues/693)).
- WAF policies whose directives differ only in comments share one compiled Core Rule Set, and the base rule set is compiled only when a request can reach Coraza without a policy ([#698](https://github.com/haproxy-haptic/HAPTIC/issues/698)).
- A render fails, naming the required size, when the distinct WAF rule sets need more than `spoaHub.resources.limits.memory`, instead of OOM-killing the `spoa-hub` sidecar in every HAProxy pod on the next reload ([#698](https://github.com/haproxy-haptic/HAPTIC/issues/698)).

#### Security

- A Gateway HTTPS listener whose client-certificate validation can't be resolved no longer has its certificate served, unverified, on the default HTTPS port.
- A Gateway's cross-namespace `spec.tls.backend.clientCertificateRef` without a ReferenceGrant is no longer loaded; routes attached to a Gateway with an invalid client certificate reference answer `503` instead of connecting without it, and a route takes the certificate only from a parent Gateway that accepted it.
- `haproxy-haptic.org/backend-crt-secret` naming a missing Secret, or one without `tls.crt` or `tls.key`, answers `503` with a Warning Event instead of connecting to the upstream without the client certificate.
- Native annotation errors and Events no longer include Secret data such as usernames, consumer-groups lines, or sso-auth discovery URLs; they name the Secret and the line or entry instead.
- A bare API key in an `api-key-secret` or `HAProxyRoutePolicy` API-key Secret gets the consumer id `key-<first 12 hex digits of its SHA-256>` instead of the key itself, so the key no longer reaches the access log or the forwarded consumer header. Consumer-groups and per-consumer rate limits that named a bare key must use the new id, or give the key an explicit `:<consumer>`.
- HMAC shared keys (`hmac-secret`) and API keys (`api-key-secret`, `HAProxyRoutePolicy` API keys) are published in Secrets instead of plaintext `HAProxyMapFile` objects.
- TLS session-ticket keys (`extraContext.tls.sessionTickets`) are published in a Secret instead of a plaintext `HAProxyGeneralFile`, so reading HAPTIC's output objects no longer lets anyone decrypt recorded resumed sessions ([#674](https://github.com/haproxy-haptic/HAPTIC/issues/674)).
- WAF `ruleExclusions` path selectors match the decoded, normalized request path only, so a client can no longer trigger an exclusion on any path through the query string, `..`, `\`, `;`, double encoding, or control and non-ASCII characters; `onPathExact` now also matches requests that carry a query string, and selectors that can never match are rejected ([#696](https://github.com/haproxy-haptic/HAPTIC/issues/696)).

## [0.12.0] - 2026-11-10

### Changed

- `haptic preflight --resources` lists the Warning Events its render records.

### Fixed

- Playground downloads recover from stalled transfers, and the entry page opens the current stable release.

### Helm chart

#### Added

- `HAProxyRoutePolicy.spec.sourceAddress` restricts attached HTTPRoute and GRPCRoute rules with inline or immutable-ConfigMap IPv4/IPv6 allow and deny lists, with invalid rules failing closed ([#662](https://github.com/haproxy-haptic/HAPTIC/issues/662)).
- Serve additional TLS Secrets from the controller namespace by SNI through `controller.config.templatingSettings.extraContext.tls.additionalCertificates` ([#640](https://github.com/haproxy-haptic/HAPTIC/issues/640)).
- `haproxy-haptic.org/redirect-scheme`, `-host`, `-port`, `-path`, `-path-prefix`, `-query`, and `-code` redirect an Ingress's routes to a target built from the request, so a host alias keeps the path and query ([#643](https://github.com/haproxy-haptic/HAPTIC/issues/643)).
- `haproxy-haptic.org/backend-ca-secret: "@system-ca"` verifies an Ingress upstream against HAProxy's system CA store ([#653](https://github.com/haproxy-haptic/HAPTIC/issues/653)).
- `haproxy-haptic.org/response-remove-header` and `haproxy-haptic.org/request-remove-header` remove response and request headers by exact name or `<prefix>*` family ([#648](https://github.com/haproxy-haptic/HAPTIC/issues/648)).

#### Changed

- **BREAKING:** `haproxy-haptic.org/https-redirect`, `https-redirect-code`, `https-redirect-port`, `permanent-redirect`, `permanent-redirect-code`, `temporary-redirect`, and `temporary-redirect-code` are removed in favor of `redirect-*`; admission rejects them. See [Removed annotations](https://haproxy-haptic.org/docs/latest/libraries/haptic-annotations/#removed-annotations) for the migration.

#### Fixed

- Header annotations reject changes to `Content-Length`, `Transfer-Encoding`, and request `Host`, including removal prefixes that match them, preventing dropped request bodies and invalid response framing ([#654](https://github.com/haproxy-haptic/HAPTIC/issues/654)).
- Admission refusals consistently say the affected resource is rejected instead of describing reconcile-only skipped, fallback, or 503 behavior ([#655](https://github.com/haproxy-haptic/HAPTIC/issues/655), [#660](https://github.com/haproxy-haptic/HAPTIC/issues/660)).
- Disabling the SPOA hub removes mirror and shared rate-limit dispatch directives, keeping active HTTPS frontends valid.
- A JWT metadata ConfigMap that is invalid, names a host the Ingress doesn't serve, or conflicts with another document returns `503` for that Ingress with a `JWTMetadataInvalid` Warning Event, instead of stopping the configuration from rendering and failing admission of unrelated Ingresses ([#644](https://github.com/haproxy-haptic/HAPTIC/issues/644)).
- `haproxy.org/request-redirect` keeps the request path and query, adds `http://` to a bare host, and applies only to the Ingress's routes, as upstream does.
- A Service of `type: ExternalName` referenced by an Ingress, Gateway route, or default backend now emits a `server` line for `spec.externalName` with runtime DNS resolution via `resolvers dns`, instead of rendering an empty backend that answers `503` ([#647](https://github.com/haproxy-haptic/HAPTIC/issues/647)).

## [0.11.0] - 2026-11-04

### Added

- Templates can decode JSON with `parse_json` and parse URL components with `parse_url`.
- Templates can convert JSON Web Key Sets to PEM public keys with `jwks_public_keys`.
- `json_string_array_pattern` produces a regular expression for exact membership in JSON string arrays.

### Fixed

- HAProxy reloads keep runtime inventories consistent with the serving worker, preventing stale map updates during WAF policy rotation ([#635](https://github.com/haproxy-haptic/HAPTIC/issues/635)).
- Live config changes retry timed-out validation tests and keep the last good config active until the full suite passes ([#631](https://github.com/haproxy-haptic/HAPTIC/issues/631)).
- Preflight resource checks fetch HTTP inputs, including JWKS URLs, and preserve non-critical fetch failure behavior ([#619](https://github.com/haproxy-haptic/HAPTIC/issues/619)).
- HTTP input refreshes can withdraw signing keys when unrelated routing inputs are invalid, and retry unchanged content after transient validation failures.
- Admission accepts new HTTP inputs when templates handle fetch errors; rendering checks the full configuration before reporting a template error.
- Replacing an active render with a newer resource snapshot no longer reports a configuration failure.

### Helm chart

#### Added

- `haproxy-haptic.org/jwt-jwks-url` refreshes signing keys from an approved HTTPS JWKS endpoint and selects the token's `kid`, supporting overlapping keys during rotation ([#608](https://github.com/haproxy-haptic/HAPTIC/issues/608)).
- JWT routes can require group membership through `jwt-allowed-groups` and `jwt-groups-claim`, or route-policy `allowedGroups` and `groupsClaim`; verified tokens without a permitted group receive `403` ([#610](https://github.com/haproxy-haptic/HAPTIC/issues/610)).
- JWT routes can serve OAuth protected-resource metadata from a ConfigMap and advertise it with Bearer challenges that distinguish missing and invalid tokens ([#611](https://github.com/haproxy-haptic/HAPTIC/issues/611)).

#### Fixed

- An unavailable OTLP collector no longer blocks access logs or request metrics in the Vector sidecar ([#622](https://github.com/haproxy-haptic/HAPTIC/issues/622)).
- JWT requests without a Bearer token log `denied_by=jwt_missing` separately from invalid tokens ([#623](https://github.com/haproxy-haptic/HAPTIC/issues/623)).
- JWT audience validation accepts an exact member of a string-array `aud` claim and rejects non-string values ([#609](https://github.com/haproxy-haptic/HAPTIC/issues/609)).
- Validation tests use the deployed resource names and selectors with `nameOverride`, `fullnameOverride`, and aliased chart dependencies ([#618](https://github.com/haproxy-haptic/HAPTIC/issues/618)).

## [0.10.0] - 2026-11-02

### Added

- `fileRegistry.Register("secret", …)` delivers a file to sidecars under `spec.dataplane.secretsDir` (default `/etc/haproxy/secrets`) without a reload. Its content is published only as a Kubernetes Secret, readable resources carry a keyed digest instead of a content digest, and the `secret:<name>` validation test target asserts on it.
- `haptic preflight --resources <path>` and `--resources-from-cluster` also render the configuration against the resources the controller will watch and run `haproxy -c` on the result ([#586](https://github.com/haproxy-haptic/HAPTIC/issues/586)).

### Fixed

- A map or file whose template reads a watched resource directly (such as with `GetSingle`) or fetches over HTTP now picks up changes to that input after a render reused its previous output; before, it could keep stale content indefinitely ([#604](https://github.com/haproxy-haptic/HAPTIC/issues/604)).
- A render no longer panics when a template imports a snippet exporting a `var` function both directly and from inside a macro; the snippet now initializes at whichever import runs first ([#585](https://github.com/haproxy-haptic/HAPTIC/issues/585)).
- After a release was only partly applied, the pre-rollout hook failed every later sync or upgrade with "finish the current apply before upgrading". It now validates the incoming release and applies it, which completes the partial one ([#559](https://github.com/haproxy-haptic/HAPTIC/issues/559)).

### Helm chart

#### Added

- Gateway API v1.7.0 support, including its `sessionPersistence` shape; `sessionPersistence.cookie.path` sets the cookie's `Path`.
- A `secret-storage` tmpfs volume at `/etc/haproxy/secrets`, mounted in the agent and SPOA hub containers but not in the HAProxy container.
- `haproxy-haptic.org/sso-auth` signs users in with OpenID Connect through the SPOA hub's sso-auth plugin, using a provider Secret in the Ingress's namespace; `sso-auth-allowed-groups` admits only members of the listed groups, and `pass-token` forwards the ID or access token as `Authorization: Bearer` and refreshes it ([#548](https://github.com/haproxy-haptic/HAPTIC/issues/548)).
- `controller.config.templatingSettings.extraContext.ssoAuth.allowedIssuers` lists the identity providers sso-auth provider Secrets may use.
- Governance rules take a label `selector` to apply only to matching resources, and `defaultFrom` to pick a default by a value of the resource such as its hosts ([#582](https://github.com/haproxy-haptic/HAPTIC/issues/582)).
- `haproxy-haptic.org/error-pages` names a ConfigMap whose pages replace the `401`, `403`, `413`, and `429` HAProxy sends when it refuses a request and the `500`, `502`, `503`, and `504` it generates for the Ingress's backends, as a static `file` or an `lf-file` limited to operator-allowed expressions ([#571](https://github.com/haproxy-haptic/HAPTIC/issues/571), [#577](https://github.com/haproxy-haptic/HAPTIC/issues/577), [#578](https://github.com/haproxy-haptic/HAPTIC/issues/578)).
- `controller.config.templatingSettings.extraContext.customResponses.defaultErrorPages` names a ConfigMap whose error pages apply to every Ingress; an Ingress's own `error-pages` override it per status code ([#583](https://github.com/haproxy-haptic/HAPTIC/issues/583)).
- `controller.config.templatingSettings.extraContext.tls.requireSniHostMatch` and the `haproxy-haptic.org/require-sni-host-match` annotation answer `421` when an HTTPS request's Host differs from its TLS SNI ([#567](https://github.com/haproxy-haptic/HAPTIC/issues/567)).
- `vector.requestMetrics.serverLabel: counters` adds the `server` label to `requests_total` only, keeping it off the histograms ([#564](https://github.com/haproxy-haptic/HAPTIC/issues/564)).

#### Changed

- The CRDs moved from `crds/` to the `haptic-crds` subchart (`charts/haptic-crds/crds/`), which keeps them out of the Helm release Secret; Helm still installs them, and the `apply-crds` hook still upgrades them ([#588](https://github.com/haproxy-haptic/HAPTIC/issues/588)).
- Update the bundled Vector image to 0.61.0.
- The controller requests `500m` CPU instead of `100m`, so its startup validation finishes within the startup probe on a busy node ([#570](https://github.com/haproxy-haptic/HAPTIC/issues/570)).

#### Fixed

- Restart the controllers when the SPOA hub plugin set changes, so their validator stops rejecting configurations that use a newly enabled plugin ([#546](https://github.com/haproxy-haptic/HAPTIC/issues/546)).
- The `oauth` annotations of the HAPTIC and haproxy-ingress libraries send the request's path and query as `rd` to oauth2-proxy's sign-in instead of the literal `%[path]`; a trailing `$escaped_request_uri` in any `auth-signin` URL is expanded the same way ([#550](https://github.com/haproxy-haptic/HAPTIC/issues/550)).
- The `oauth` annotations no longer apply external authentication to the Ingress's own oauth2-proxy path, which redirected browsers in a loop ([#551](https://github.com/haproxy-haptic/HAPTIC/issues/551)).
- The `vector` and `spoa-hub` sidecar health checks no longer trigger Falco's "Redirect STDOUT/STDIN to Network Connection in Container" rule every few seconds ([#555](https://github.com/haproxy-haptic/HAPTIC/issues/555)).
- Source allow-lists and deny-lists of every annotation family are enforced before the SPOA hub, so a refused client is denied before WAF, external authentication or OIDC sign-in ([#568](https://github.com/haproxy-haptic/HAPTIC/issues/568)).

#### Security

- Plain HTTP to an Ingress that requires a client certificate is redirected to HTTPS instead of being served without verification; only ACME HTTP-01 challenge requests stay on HTTP.

## [0.9.0] - 2026-10-30

HAPTIC 0.9 pins release charts to signed image digests, splits the Grafana
dashboard into controller and traffic views, and fixes request-metric data loss
in the Vector sidecar.

**Before upgrading:** if you install from an image mirror, check that it keeps
the original image index. Read the
[upgrade notes](./docs/site/docs/upgrade-notes.md#upgrading-to-09).

### Helm chart

#### Added

- Optional `vector.requestMetrics.serverLabel` identifies the selected upstream server in request counters and duration histograms ([#533](https://github.com/haproxy-haptic/HAPTIC/issues/533)).

#### Changed

- Published release charts select matching multi-platform controller image digests by default, including agents and lifecycle hooks; explicit image tags and digests retain precedence ([#527](https://github.com/haproxy-haptic/HAPTIC/issues/527)).
- The built-in Grafana dashboard is split into controller and traffic dashboards, adding route, status, termination-state, latency, throughput, and backend-target panels. The `haptic.json` ConfigMap key and `haptic` UID remain the controller view; `haptic-traffic.json` and UID `haptic-traffic` are new.
- Request counters use the conventional `_requests_total` name; the unsuffixed counter remains as a compatibility alias ([#531](https://github.com/haproxy-haptic/HAPTIC/issues/531)).

#### Fixed

- Prometheus no longer drops Vector request metrics as out-of-order samples: the exporters omit sample timestamps ([#537](https://github.com/haproxy-haptic/HAPTIC/issues/537)).
- Vector keeps request histogram counts when a configuration reload changes the metric pipeline inputs ([#532](https://github.com/haproxy-haptic/HAPTIC/issues/532)).
- Vector forwards newline-terminated access logs without extra blank stdout records ([#534](https://github.com/haproxy-haptic/HAPTIC/issues/534)).
- Grafana panels read registered configuration-validation outcomes and observability-drop counts instead of an absent histogram and an event-dependent subscriber series ([#530](https://github.com/haproxy-haptic/HAPTIC/issues/530)).

## [0.8.1] - 2026-10-29

### Fixed

- Identical configuration updates no longer discard passing validation results or restart retry backoff, avoiding redundant tests and false timeout rejections ([#522](https://github.com/haproxy-haptic/HAPTIC/issues/522)).

### Known issues

- An intermittent `HTTPRouteRequestMirror` conformance failure remains under investigation: affected runs did not observe mirrored requests in backend logs ([#517](https://github.com/haproxy-haptic/HAPTIC/issues/517)).

## [0.8.0] - 2026-10-28

HAPTIC 0.8 adds client-certificate identity checks and headers for Ingress,
and serves TLSRoute termination and passthrough listeners on the same port.
It also closes Ingress client-certificate verification bypasses and tightens
trust of client-address headers.

**Before upgrading:** if you use `src-ip-header`, check which proxies may set
that header. Routes protected by client-certificate verification now enforce it
when using the default TLS certificate too. Read the
[upgrade notes](./docs/site/docs/upgrade-notes.md#upgrading-to-08).

### Added

- `validationTests.<name>.useDeploymentWatchScopes` checks fixtures against configured watch namespaces, including expected out-of-scope lookup rejections in `haptic preflight`.

### Fixed

- Validation tests no longer reject deterministic auxiliary files because their generated section markers change between renders.

### Security

- Build with Go 1.27.3 to reject compromised intermediate certificates in TLS verification (CVE-2026-111943).
- Update `golang.org/x/net` to 0.62.0 for HTML parsing and rendering security fixes ([#519](https://github.com/haproxy-haptic/HAPTIC/pull/519)).

### Helm chart

#### Added

- Serve TLSRoute termination and passthrough listeners on one port with isolated certificates and client-validation policies.
- `haproxy-haptic.org/auth-tls-match-subject` limits a host to client certificates whose subject DN matches a regular expression.
- `haproxy-haptic.org/auth-tls-cn-header` forwards the verified client certificate's CN in a request header you name, such as `X-Scope-OrgID`.
- Pin controller, agent, and lifecycle hook images with `controller.image.digest`.

#### Changed

- **BREAKING:** `src-ip-header` no longer trusts client-sent `X-Real-IP`, `X-Client-IP`, or `Client-IP` by itself. List the L7 proxy in `forwardedHeaders.trustedProxies` or produce the header in an operator snippet; L4 PROXY-protocol client addresses need no header annotation.
- Update the bundled Vector image to 0.60.0.

#### Fixed

- Forward Ingress client-certificate headers on resumed TLS sessions and when annotation libraries coexist.
- HTTPRoute hostname specificity takes precedence over path length and header conditions when routes intersect the same listener hostname.
- Keep TLS passthrough listener isolation on the shared HTTPS address after routes are removed or listener modes change; unmatched Gateway names still reach Ingress routes.

#### Security

- Enforce Ingress client-certificate verification with default TLS certificates, including when the certificate names the protected host.
- Reject requests to a client-certificate-protected Ingress with `421` when TLS SNI names another host or is absent, instead of bypassing verification.
- Drop untrusted client-sent `Forwarded`, `X-Forwarded-Prefix`, `X-Forwarded-Server`, `X-Real-IP`, `X-Client-IP`, and `Client-IP` headers, while preserving trusted proxies and operator header changes ([#490](https://github.com/haproxy-haptic/HAPTIC/issues/490)).

### Known issues

- An intermittent `HTTPRouteRequestMirror` conformance failure remains under investigation: affected runs did not observe mirrored requests in backend logs ([#517](https://github.com/haproxy-haptic/HAPTIC/issues/517)).

## [0.7.0] - 2026-10-20

HAPTIC 0.7 hardens two trust boundaries: raw HAProxy configuration annotations,
which let an Ingress writer change the configuration for every host, need an
explicit opt-in, and every HTTP frontend replaces client-sent forwarded headers,
so clients can't forge their address. Chart upgrades roll the controller to the
new image before applying new templates.

**Before upgrading:** check your Ingresses for raw configuration annotations and
`haproxy-ingress.github.io/forwardfor`, and list any L7 proxies in front of
HAPTIC. Read the [upgrade notes](./docs/site/docs/upgrade-notes.md#upgrading-to-07).

### Added

- `watchedResources.<name>.namespaces` restricts watches and template lookups to listed namespaces; `namespacesSetting` identifies the setting in rejection messages.
- Metrics:
    - `haptic_config_validated{status,reason}`: each replica's `Validated` condition, one series per state, so an alert can match a configuration stuck at `Unknown` or `False`.
    - `haptic_config_validation_total{result}`: `valid`, `invalid`, and `inconclusive` verdicts on the `HAProxyTemplateConfig`, the startup load gate included. `haptic_validation_errors_total` counts only HAProxy's verdicts on rendered configurations.
- `on_own_lines(render_glob "prefix-*")` template function: renders the matching snippets so that each starts on a new line.

### Changed

- `haptic_render_total` and `haptic_render_errors_total` export every `cache_state` at zero, and `haptic_config_rejected_total` every `validator`, so `increase()` and the `HAProxyControllerConfigRejected` alert see the first failure.
- A change to a server's `maxconn` is applied with HAProxy's runtime API instead of a reload.
- The controller logs `Reload required` at INFO with the pod and the reasons whenever it reloads a pod, instead of only at DEBUG.

### Fixed

- `haptic preflight` validates sidecar configurations even when a restrictive umask would prevent the container user from reading temporary files.
- When an upgrade adds runtime operations, older agents still apply supported runtime changes without a reload.
- Frequent per-pod status writes no longer block publication of a changed `HAProxyCfg` with resource-version conflicts.
- An unchanged successful render-gate verdict no longer rewrites `HAProxyCfg` status on every render.
- A change to the credentials Secret that leaves `dataplane_username` and `dataplane_password` unchanged, such as every Helm upgrade, no longer restarts the controller iteration, which briefly doubled controller memory and could OOMKill large installs ([#456](https://github.com/haproxy-haptic/HAPTIC/issues/456)).
- A controller container restarted during its startup validation no longer fails every `validationTest` with `no space left on device`. Each test's scratch files are removed when it finishes, instead of when the whole suite does.
- A controller could stop deploying, leaving HAProxy pods unready, when the render gate's verdict reached the deployment scheduler before the render it named. Each component now receives an event before any reaction to it.
- A configuration change on a large install no longer hands leadership to a replica with a cold render graph while the warm-up render is still running, which delayed deployments until the new leader rendered from scratch.
- Deployments no longer contend with leader Lease renewals or log spurious `Failed to update lease` errors.
- A new leader preserves the latest configuration validation verdict instead of reporting an older accepted configuration as valid over a newer rejected or unvalidated generation.
- Configuration changes fetch watched-resource schemas in parallel, and API discovery timeouts leave validation inconclusive and retry it instead of rejecting templates that use typed fields.
- Admission denials show the governance rule's message and the watched object; other render errors identify the watched object without exposing encoded cache keys.
- Startup-validation messages describe retrying NotReady pods and stalled rollouts instead of claiming the controller exits on rejection.
- A deployment cancelled because the HAProxy pod set changed no longer logs `context canceled` errors, emits `ApplyFailed` Pod events, or counts in `haptic_deployment_errors_total` ([#430](https://github.com/haproxy-haptic/HAPTIC/issues/430)).
- Expected events log at INFO instead of WARN: config publisher API calls cancelled by its own shutdown, the wait for the render gate's first verdict after a start or configuration change, and a leader drained during a configuration hand-over ([#444](https://github.com/haproxy-haptic/HAPTIC/issues/444), [#445](https://github.com/haproxy-haptic/HAPTIC/issues/445), [#453](https://github.com/haproxy-haptic/HAPTIC/issues/453)).

### Helm chart

#### Added

- `extraContext.forwardedHeaders.trustedProxies`: the L7 load balancers whose `X-Forwarded-For`, `-Proto`, `-Host`, and `-Port` headers HAPTIC keeps.
- `controller.rbac.releaseNamespaceSecretsOnly` limits Secret reads to the release namespace and rejects references elsewhere.
- A watched resource that lists `namespaces` is granted by a Role in each listed namespace instead of the ClusterRole.
- `HAProxyControllerConfigNotValidated` alert (`controller.monitoring.prometheusRule.defaultRules.configNotValidated`): a replica hasn't validated its newest `HAProxyTemplateConfig` for 10 minutes.

#### Changed

- The pre-upgrade hook rolls the controller Deployment to the new image before Helm applies new templates, so old replicas no longer reject a valid incoming configuration. See [controller preparation](./docs/site/docs/deploying-with-helm.md#controller-preparation) for custom image tags and deployments without hooks.
- **BREAKING:** haproxy-ingress: `haproxy-ingress.github.io/forwardfor: add` replaces the client's `X-Forwarded-For` and `update` appends to it, as upstream does; HAPTIC had them the other way round. [Check your Ingresses](./docs/site/docs/upgrade-notes.md#3-check-haproxy-ingressgithubioforwardfor) before upgrading.
- An Ingress that sets `X-Forwarded-For` handling through annotations from two families is rejected at admission, like other mixed-family features.
- A `helm upgrade` that changes only the chart version no longer changes the `HAProxyTemplateConfig`, so running controllers don't start a new iteration mid-rollout. The controller-managed HAProxy Service drops its `helm.sh/chart`, `app.kubernetes.io/version`, and `app.kubernetes.io/managed-by` labels.
- Controller pods no longer carry the `helm.sh/chart` and `app.kubernetes.io/version` labels; the Deployment keeps them. A chart upgrade then rolls the controllers once instead of twice; the upgrade to 0.7.0 itself still rolls them twice ([#467](https://github.com/haproxy-haptic/HAPTIC/issues/467)).

#### Fixed

- Preflight compiles Varnish configurations with the deployed image when caching is enabled and a released fixture image when it is disabled.
- Custom TCP frontends that accept PROXY protocol pass validation when the built-in HTTP/HTTPS PROXY listeners are disabled.
- `haproxy.org/pod-maxconn` and `haproxy-haptic.org/pod-maxconn` set `maxconn` on each server line, so a change in the ready HAProxy pod count (for example during a rollout) updates it at runtime instead of reloading every HAProxy pod ([#474](https://github.com/haproxy-haptic/HAPTIC/issues/474)).
- `haproxy-haptic.org/forwardfor` and `haproxy-ingress.github.io/forwardfor`: `add` and `update` no longer send the client address twice, and `ifmissing` and `ignore` no longer append it to the client's header.
- haproxytech: `haproxy.org/forwarded-for: "false"` forwards the client's `X-Forwarded-For` unchanged; it was ignored.
- A snippet at an extension point starts on its own line whether or not its template begins or ends with a newline. A `frontend-extra-*` or other snippet without a leading newline could join the previous line and fail validation.

#### Security

- **BREAKING:** Raw HAProxy configuration annotations (`haproxy-haptic.org/config-*`, `haproxy-ingress.github.io/config-*`, `haproxy.org/backend-config-snippet`, and `nginx.ingress.kubernetes.io/configuration-snippet`) are rejected unless `controller.config.templatingSettings.extraContext.ingressPermissions.allowRawHAProxyConfig` is `true`. Any Ingress writer in a watched namespace could otherwise change the configuration for every host or read HAProxy's TLS keys. `waf.ingressPermissions.allowRawHAProxyConfig` can only narrow it. [Check your Ingresses](./docs/site/docs/upgrade-notes.md#upgrading-to-07) before upgrading.
- WAF governance's `allowRawHAProxyConfig: false` also rejects raw configuration annotations when the `hapticAnnotations` library is disabled.
- **BREAKING:** Every HTTP frontend replaces a client-sent `X-Forwarded-For` with the client address, sets `X-Forwarded-Proto` to `https` or `http`, and drops a client-sent `X-Forwarded-Host` and `X-Forwarded-Port`, so clients can't forge their address or scheme ([#406](https://github.com/haproxy-haptic/HAPTIC/issues/406)). `X-Forwarded-Host`, `-Port`, and `-Proto` set by `frontend-extra-*` snippets are kept. Behind an L7 load balancer, [list it in `trustedProxies`](./docs/site/docs/upgrade-notes.md#upgrading-to-07); `trustedProxies: ["0.0.0.0/0", "::/0"]` restores the old `X-Forwarded-For` handling.

## [0.6.0] - 2026-10-18

HAPTIC 0.6 moves to GitHub, requires Kubernetes 1.35 or newer, and drops
HAProxy 3.1. It ships security updates for Go, HAProxy, and the bundled Coraza
WAF plugin, and makes retained recovery hold up through ordinary leader changes
and critical `http.Fetch` outages.

**Before upgrading:** check your Kubernetes version, move off HAProxy 3.1, and
remove any `registry.gitlab.com` image overrides. Read the
[upgrade notes](./docs/site/docs/upgrade-notes.md#upgrading-to-06).

### Added

- Metrics:
    - `haptic_render_errors_total`: failed reconcile renders on every replica, by cache state.
    - `haptic_haproxy_checks_total` and `haptic_haproxy_checks_reused_total`: `haproxy -c` runs per validator and result on every replica, and the runs answered by an identical input's verdict instead.
    - `haptic_admission_render_slot_wait_seconds`: how long admission dry runs queue for a render slot.
- Select several validation tests in one run by repeating `haptic validate --test`.
- `MUTEX_PROFILE_FRACTION` and `BLOCK_PROFILE_RATE` enable the mutex and block profiles on `/debug/pprof`.

### Changed

- **BREAKING:** The Go module path is now `github.com/haproxy-haptic/HAPTIC` (was `gitlab.com/haproxy-haptic/haptic`). Programs that import HAPTIC packages must update their import paths.
- Development, issues, releases, and container images moved to GitHub: [github.com/haproxy-haptic/HAPTIC](https://github.com/haproxy-haptic/HAPTIC) and `ghcr.io/haproxy-haptic`. Releases up to 0.5.0 are available there with their original digests and signatures.
- Reconciliation CPU and latency no longer grow with the size of the watched set: input isolation inspects only the resources changed since its last capture.
- The leader runs `haproxy -c` once per render instead of twice: the render gate reuses the verdict input acceptance just gave the identical config and files.
- Recovery checkpoints share unchanged auxiliary files instead of copying every map, file, and certificate Secret, and publications read auxiliary files with one list per kind. Steady deployment churn no longer creates a full object set per checkpoint, and most of the controller's API requests are gone.
- Drift prevention no longer re-applies every HAProxy pod's unchanged status to the `HAProxyCfg` and each auxiliary file every interval: it reads them live and corrects only entries that changed. On an idle fleet this removes about two thirds of the controller's API requests.
- Startup validation may use 80% of the controller's startup probe window (240 seconds by default) instead of a fixed 120 seconds, so a large validation-test suite on a small node no longer crash-loops the controller.
- Failed renders count in `haptic_render_total`, and failed reconciliations in `haptic_reconciliation_duration_seconds`. A follower warns when its renders start failing.
- `haptic_webhook_request_duration_seconds` buckets extend to 30 seconds, so latencies near the admission timeout are measurable.
- Validation test totals and results are logged at INFO.
- Fewer allocations during input isolation, validation, and rendering.

### Fixed

- Retained recovery:
    - A leader that stops gracefully finishes its deployment in progress, including a pending HAProxy reload, and saves its recovery checkpoint before it releases the Lease. Previously, after an ordinary leader change, replacement HAProxy pods could stay NotReady with `RetainedConfigUnavailable` while rendering was blocked.
    - A verified `/v1/state` read that overlapped an apply could restore the dataplane agent's previous file set, so the pod reported `disk_is_the_desired_set` until it restarted and new pods could not recover from the checkpoint.
    - Recovery starts after leader failover when a critical HTTP source is unavailable, including with large watched sets.
    - Pruned checkpoints are recreated when their configuration is deployed again, and retained configurations no longer exceed the storage limit once recovery plans are included.
- Critical `http.Fetch` outages: a replica without the source's content no longer renders, or re-reads every watched resource, on every change. It refetches the source every `interval` (30 seconds by default) and renders when the source answers.
- A standby replica that became leader after more than 1.5 × `driftPreventionInterval` failed liveness until it deployed, so the kubelet restarted it, for example while a critical `http.Fetch` source was down.
- An idle drift-prevention round no longer resends and rewrites every file on every HAProxy pod: the dataplane agent's verified read keeps a file's proof while the file still has the bytes, mode, and owner the agent wrote.
- Valid changes are no longer denied with a timeout during heavy resource churn: a CPU stays free for each admission render.
- A schema fetch timeout no longer rejects a valid HAProxyTemplateConfig change for good: it shows `Validated=Unknown` (`ValidationInconclusive`) and is validated again with backoff. Schema reads fetch only the watched CRDs.
- A configuration that fails `haproxy -c` or rendering independently of watched resources is reported after two checks at startup instead of one per watched object.
- A cold render cancelled while a template published a shared value no longer deadlocks the replica's first render, which left admission denied.
- Shared rate limiting no longer falls back to per-pod budgets for 5 seconds after one slow store reply (rate-limit plugin v0.4.2).
- The dataplane agent no longer reports ready before its admin and drain sockets exist, and no longer stalls 30 seconds when HAProxy is still starting its worker.
- `/livez` and `/readyz` say why a component is unhealthy.
- Auxiliary-file `deployedToPods` entries name only the pods that run each file. A pod's entry no longer goes missing until the next drift check when its status lands before or while its configuration is published, and no longer lands on the previous configuration's files.
- Queued events no longer delay controller shutdown.
- The playground escapes quotes in resource, annotation, and template names, so a shared link cannot inject HTML attributes.
- A new leader deploys a critical `http.Fetch` source's first content as soon as its replica accepts it. Previously, if the content was accepted just after the leader's first render, HAProxy pods stayed NotReady until the next drift-prevention round (60 seconds by default), for example right after the controller started.

### Security

- Go 1.27.2 and its HTTP/2 dependency fix HTTP, TLS, and filesystem vulnerabilities.
- HAProxy 3.0.30, 3.2.26, 3.3.17, and 3.4.7 fix HTTP/2 PING frame handling and an over-long HTTP/1 chunk-size line, both marked major upstream.
- The bundled Coraza SPOA plugin v0.10.1 is built against Coraza v3.8.1 and fixes WAF bypass and crash vulnerabilities (GHSA-6gcq-wc29-5xf2, GHSA-6r3q-mjv7-xr8m, and ten Medium advisories). It also stops a memory leak when the validator rechecks an invalid WAF policy.

### Helm chart

#### Added

- Opt-in Pod readiness gate `haproxy-haptic.org/load-balancer-ready` (`controller.templateLibraries.kubernetesBackends.podReadinessGate.enabled`): a gated pod becomes Ready only once every HAProxy pod routes to it, so single-replica rollouts drop no requests.

#### Changed

- **BREAKING:** The chart requires Kubernetes 1.35 or newer; 1.33 is past its upstream end of life and 1.34 reaches it on 2026-10-27. [Check your cluster version](./docs/site/docs/upgrade-notes.md#upgrading-to-06) before upgrading.
- **BREAKING:** HAProxy 3.1 is no longer supported: it is past its upstream end of life and misses the 2026-10-14 HTTP/1 and HTTP/2 fixes. Helm rejects `haproxyVersion: "3.1"`; [switch to 3.2 or 3.4](./docs/site/docs/upgrade-notes.md#upgrading-to-06) before upgrading.
- Default controller, SPOA hub, and Varnish images come from `ghcr.io/haproxy-haptic/haptic`, and the chart is published at `oci://ghcr.io/haproxy-haptic/haptic/charts/haptic`; its `home` and `sources` links point to GitHub.
- Render the Helm chart faster by avoiding repeated YAML serialization of template libraries.
- Default controller, SPOA hub, and Varnish images come from `ghcr.io/haproxy-haptic/haptic`, and the chart is published at `oci://ghcr.io/haproxy-haptic/haptic/charts/haptic`.
- The chart renders faster.

#### Fixed

- The controller NetworkPolicy accepts webhook calls from any source by default. Its `0.0.0.0/0` and `::/0` rules don't match node traffic on Cilium, so admission calls from other nodes timed out. `controller.networkPolicy.ingress.webhook.from` still restricts the webhook port when set.
- With several releases in one cluster, each release's Ingress and Gateway status listed every release's load balancer addresses, so external-dns published names with other releases' IPs. Each controller now watches only its own release's load balancer Services.
- TLS Gateways use isolated service addresses and pod ports, so they can't route to another Gateway's TLSRoutes.
- Gateway API: TLSRoutes keep their hostname specificity after listener intersection, with older routes winning ties.
- Pre-rollout validation and the load gate no longer fail with `vector.enabled=false`, `vector.requestMetrics` features off, `spoaHub.enabled=false`, or the mirror plugin off.
- haproxy-ingress: an Ingress with `haproxy-ingress.github.io/waf` or `waf-mode` fails the render when `spoaHub.enabled=false` instead of being served without WAF inspection.
- nginx-ingress: `nginx.ingress.kubernetes.io/enable-modsecurity: "true"` sends the route to the Coraza WAF in detect mode, like ingress-nginx's default; it was ignored.

## [0.5.0] - 2026-10-08

HAPTIC 0.5 can restore HAProxy capacity during a controller restart or leader
change even when rendering is blocked. New pods load a retained, acknowledged
configuration after ownership, freshness, and current-HAProxy validation checks.

**Before upgrading:** retained recovery needs a successful deployment by a 0.5
controller before it can protect replacement pods. Read the
[upgrade notes](./docs/site/docs/upgrade-notes.md#upgrading-to-05) for this requirement
and the limits of serving retained endpoint lists.

### Added

- New HAProxy pods can load an acknowledged configuration retained in Kubernetes when a fresh leader cannot render, with current-binary validation, Warning events, and `haptic_retained_config_active`.
- `/healthz` includes the last render failure without changing startup, readiness, or liveness decisions.

### Fixed

- Reduce controller startup time and temporary allocations while preserving every validation check and the existing memory budget.
- Endpoint updates and admission requests no longer wait for each other's HAProxy validation checks.
- Prevent repeated status writes across reconciliation phases from making valid Kubernetes updates time out.
- Verified agent-state reads no longer race HAProxy reloads and invalidate the confirmed worker configuration.

### Helm chart

#### Added

- The bundled PrometheusRule alerts when a controller uses retained configuration while rendering is blocked.

#### Fixed

- Gateway API: catch-all GRPCRoutes select the most specific hostname even when a broader route is older or its name sorts first.

## [0.4.1] - 2026-10-07

### Fixed

- Admission no longer mistakes unchanged inputs for conflicting updates, which could reject valid changes under load.
- Repaired fetched HTTP lists can pass validation and replace the previously accepted content.
- Rejected watched-resource changes emit a Kubernetes Warning event on the affected resource.
- Fetched HTTP content rejected before acceptance emits an `HTTPContentRejected` Warning event on the HAProxyTemplateConfig and increments `haptic_http_content_rejected_total`.

## [0.4.0] - 2026-10-06

HAPTIC 0.4 adds Gateway external authorization, header-based session persistence,
and weighted TLS routing. It rejects invalid Helm values, improves controller
startup at large route counts, and keeps independent routing updates moving when
a watched resource is invalid or external HTTP content awaits validation.

**Before upgrading:** check your Helm values, rename underscore-containing
`auth-headers-request` entries, and review Gateway route timeouts. The
[upgrade notes](./docs/site/docs/upgrade-notes.md#upgrading-to-04) cover each change.

### Added

- `haptic_http_content_revoked_total` metric and `HTTPContentRevoked` Warning Event: `http.Fetch` content is taken back when HAProxy refuses a configuration containing it.

### Changed

- Controllers use less CPU to validate a configuration before loading it, reducing startup time.
- Publishing a route change reuses unchanged auxiliary-file objects and pod-status entries; changed files are published in parallel, and cleanup avoids repeatedly reading the full configuration.
- Deploying renders leave new `http.Fetch` content out until its background fetch and validation succeed; a `critical: true` source without accepted content fails the render.

### Fixed

- Isolate invalid watched resource changes so independent endpoint updates and admission requests can continue through complete configuration validation.
- Prevent overlapping renders from repeatedly rewriting unchanged status conditions and blocking resource updates.
- Preserve event correlation for updates triggered by external HTTP content.
- Lower controller memory at large route counts: a controller restarting with 3,000 Ingresses completes within a 3 GiB limit instead of being `OOMKilled` on every attempt.
- A restarted controller whose first full render takes longer than the render timeout now finishes it instead of retrying it forever, so it deploys and validates admission requests again.
- A replica still running its first full render leaves the admission webhook Service while another replica can validate; alone, it denies requests with a message that says why.
- External auth forwards request headers whose names contain a dash, such as `X-Api-Key` from `auth-headers-request` and the default `X-Forwarded-For`/`-Proto`/`-Host`/`-Uri`; only `Authorization` and `Cookie` reached the auth service before (external-auth plugin v0.6.0).
- New `http.Fetch` content is accepted while watched resources change or concurrent renders read the same source; valid responses are no longer discarded or kept pending indefinitely.
- A failed `critical: true` `http.Fetch` fails the render as documented; before, `{{ http.Fetch(...) }}` rendered the source as empty.

### Helm chart

#### Added

- Governance rules take `namespaces` and `exemptNamespaces` to apply a single rule only in, or everywhere except, the listed namespaces.
- Gateway API: header-based session persistence (`sessionPersistence.type: Header`) on HTTPRoute and GRPCRoute.
- Gateway API: TLSRoute rules split connections across several `backendRefs` by `weight`; an invalid ref's share is rejected.
- Gateway API: `sessionPersistence.cookie.lifetimeType: Permanent` sets the cookie's `Max-Age`.
- Gateway API: `RetryBackoffUnsupported` Warning event on a route that sets `retry.backoff`, which HAProxy can't enforce.
- Gateway API: HTTPRoute `ExternalAuth` filter (`protocol: HTTP`) through the SPOA hub external-auth plugin; a rule whose filter can't be enforced answers `500` and its route status reports why.

#### Fixed

- Invalid Gateway TLS options no longer reject admission for unrelated resources.
- `extraContext.tls.ciphers`, `ciphersuites`, and `minVersion` install; a chart guard rejected the documented TLS policy keys.
- A WAF policy catalog set only through `waf.policies.configMapRefs` fails the install when the SPOA hub or the `hapticAnnotations` library is disabled, instead of rendering without the WAF.
- An HTTPRoute or GRPCRoute no longer inherits Ingress annotation features (external auth, access control, CORS, method and header requirements, request validation and others) from an Ingress with the same namespace and name.
- Gateway API: `retry` and `sessionPersistence` apply to their own route rule; rules of one route sharing a Service no longer all take the first rule's policy. Such a rule's backend is named with a `_r<rule index>` suffix.
- Gateway API: an HTTPRoute `retry.codes` entry HAProxy can't retry on, such as `507`, no longer breaks the configuration; HAPTIC drops it and records a `RetryCodeUnsupported` Warning event.
- Gateway API: a session name with spaces or other characters HAProxy can't take is rejected instead of being written into the configuration.
- Gateway API: `sessionPersistence` timeouts with several units, such as `1h30m`, apply in full instead of only their first unit.

#### Changed

- **BREAKING:** Gateway route timeouts follow HAProxy Unified Gateway: `request` is ignored and only `backendRequest` sets server inactivity; zero uses HAProxy's maximum timeout. Overall request deadlines remain unsupported.
- **BREAKING:** The chart ships a strict `values.schema.json`: Helm rejects unknown keys and wrongly typed values on install, upgrade, and template instead of ignoring them. [Check your values](./docs/site/docs/upgrade-notes.md#upgrading-to-04) before upgrading.
- **BREAKING:** `haproxy-haptic.org/auth-headers-request` and `haproxy-ingress.github.io/auth-headers-request` no longer forward header names containing `_`: admission rejects them and an existing Ingress gets an `InvalidAuthHeader` Warning Event. [Rename them](./docs/site/docs/upgrade-notes.md#3-check-auth-headers-request-header-names) before upgrading.

#### Security

- The pre-rollout validation hook's values Secret no longer contains the generated agent password and webhook private key.

## [0.3.0] - 2026-10-05

HAPTIC 0.3 serves HTTP/3 by default, keeps admission validation available while
a new configuration fails to load, and runs validationTests independently of
your deployment values.

**Before upgrading:** rename the changed `extraContext` keys, replace basic-auth
hashes HAPTIC now refuses, check host alias annotations, allow UDP on the
HTTPS port, and update custom templates and monitoring. The
[upgrade notes](./docs/site/docs/upgrade-notes.md#upgrading-to-03) give one
step for every **BREAKING** change below.

### Added

- `templatingSettings.testExtraContext`: the extraContext validationTests render with in place of `extraContext`.
- `http.Fetch` option `acceptStatus`: statuses besides 200 whose response body is the content.
- `http.Pending(url)`: whether an empty `http.Fetch` result is new content waiting to be accepted rather than a failed fetch; validationTest `httpResources` entries take `pending: true` to test it.
- `/readyz` and `/livez` health endpoints that judge the configuration a replica serves; `/healthz` keeps judging the newest one.
- The playground migration report classifies each key of a pasted ingress-nginx controller ConfigMap against the migration guide's ConfigMap table.

### Changed

- **BREAKING:** validationTest assertions no longer see `templatingSettings.extraContext`; they render with library defaults, `testExtraContext`, `_global` and their own `extraContext`. A test asserting output of your own values must set them in its `extraContext`, `_global` or `testExtraContext`.
- Each validationTest also renders its fixtures with your extraContext, which must render and, where the test asserts `haproxy_valid`, pass `haproxy -c`; the live validationTests budget grows from 100 ms to 175 ms per test to cover it.
- **BREAKING:** `trim` is the `trim(s, cutset)` builtin in every render path; use `strip(s)` to trim whitespace.
- **BREAKING:** The agent rejects an apply manifest without `identity_version: 1` with `400` instead of downgrading it to a reload. Clients built against `pkg/dataplane/agent/api` must set it.

### Removed

- **BREAKING:** The `http.Fetch` option `delay`; a call that sets it fails. Rename it to `interval`.
- **BREAKING:** The `strings_replace` template function; use `replace`.
- **BREAKING:** The `haptic_events_dropped_total` metric; use `haptic_events_dropped_critical_total`.

### Fixed

- A configuration reload that keeps failing no longer denies every admission request cluster-wide: the leading replica keeps serving and validating the previous configuration until a replica starts the new one.
- Overriding a value a bundled validationTest asserts the default of (`haproxy.ports.http`/`https`, `hardStopAfter`, `tune.bufsize`, `sslRedirectDefault`, basic-auth hash validation) no longer fails the configuration at load.
- Watched resources finish their initial sync only after every listed resource reached the store, so the first render after startup can't miss resources.
- Release the leader lease when a controller shuts down during a configuration hand-over, so a standby replica takes over within seconds instead of after the lease expires.
- Stop reporting normal controller shutdown cancellations and leadership handover as failures.
- Endpoint and other resource changes reach HAProxy within its retry window during rolling restarts and while resources keep changing, also while new `http.Fetch` content waits to be accepted, so requests no longer fail with 503 on a stopped pod.
- Renders scale linearly with the number of watched resources: a one-Ingress change among 3,000 Ingresses renders in 0.24 s instead of 1.5 s.

### Helm chart

#### Added

- HTTP/3 (QUIC), on by default: every TLS-terminating HTTPS listener, Gateway HTTPS listeners included, also listens on UDP and is advertised with `alt-svc`. The HAProxy and Gateway Services gain a UDP port with the HTTPS port's number; firewalls and load balancers must allow UDP 443. Disable with `extraContext.http3.enabled: false`.
- nginx-ingress library: `proxy-request-buffering`, `limit-burst-multiplier`, `affinity-mode` and `auth-tls-match-cn` annotations.
- nginx-ingress library: `custom-http-errors` replaces listed upstream error responses with pages fetched from the default backend, or from `extraContext.nginxDefaultBackendService`.
- nginx-ingress library: `proxy-buffer-size` records a `ProxyBufferSizeExceeded` Warning Event when the response headers can't fit HAProxy's buffer.
- An Ingress annotation under an enabled vendor library's prefix that the library doesn't know records an `UnknownAnnotation` Warning Event; nginx-ingress migration coverage classifies every annotation in the ingress-nginx reference.

#### Changed

- **BREAKING:** Rename extraContext `timeout_connect`, `timeout_client`, `timeout_server`, `timeout_http_request` and `timeout_http_keep_alive` to `timeoutConnect`, `timeoutClient`, `timeoutServer`, `timeoutHttpRequest` and `timeoutHttpKeepAlive`; the old keys fail the install.
- **BREAKING:** Rename extraContext `ssl_redirect_default` to `sslRedirectDefault`, now a boolean; the old key and a quoted value fail the install.
- **BREAKING:** Remove extraContext `hapticHstsMaxAge`; `haproxy-haptic.org/hsts` without `hsts-max-age` uses `tls.hsts.maxAge`, so its default `max-age` drops from two years to one.
- **BREAKING:** Basic-auth Secrets accept only bcrypt, SHA-256/SHA-512 crypt and yescrypt hashes by default, for every `auth-secret` annotation including nginx-ingress; `$apr1$`, `$1$`, DES crypt and plaintext are refused with an error naming the Ingress. Before upgrading, regenerate such hashes with `htpasswd -nB <user>` or `openssl passwd -6`.
- **BREAKING for Varnish users:** Varnish runs as a bundled non-root image that locks shared memory; cluster policy must allow `IPC_LOCK`.
- Response headers the chart adds (`Server`, HSTS, Ingress custom response headers, routing diagnostics) are set with `http-after-response`, so error pages HAProxy generates or replaces carry them too.
- Probe controller readiness on `/readyz` and liveness on `/livez`; the controller NetworkPolicy lets controller replicas reach each other's health port.
- Set `testExtraContext` to the extraContext computed from the chart defaults, keeping the deployment's library set, HAProxy version and feature switches.
- The controller dashboard's events-dropped panel splits drops by subscriber.
- Update the default HAProxy images to 3.0.29, 3.2.25, 3.3.16 and 3.4.6.

#### Fixed

- nginx-ingress: `use-regex` and `rewrite-target` route regex paths as case-insensitive regexes, and `$N` in `rewrite-target` now refers to the path's capture groups; before, the path matched as a literal prefix and `$2` was always empty.
- Increase the bundled validator memory limit to 256 MiB to accommodate large configuration inputs.
- Apply idle-connection draining only to HTTP frontends, avoiding warnings from TCP listeners.
- Derive the cache dispatcher timeout from application timeouts and retries without forcing reloads for route timeout changes.
- Use direct Valkey health probes to prevent orphaned probe processes and spurious child-process warnings.

#### Security

- **BREAKING:** `haproxy-haptic.org/host-alias-regex` and `haproxy-ingress.github.io/server-alias-regex` match the whole hostname and never apply to Gateway listeners; before, a regex matched any part of a hostname and could capture a Gateway listener's requests. A regex relying on a partial match stops matching; widen it, for example `example\.com` to `.*example\.com`. A regex whose groups don't close within it is rejected.
- **BREAKING:** `haproxy-haptic.org/host-alias`, `haproxy-ingress.github.io/server-alias` and `nginx.ingress.kubernetes.io/server-alias` reject a value that isn't a hostname, such as one with a port, path or underscore; aliases are matched case-insensitively.
- A host alias for a hostname an older Ingress already claims, as a rule host or an alias, is no longer routed and records a `RouteConflict` Warning Event; before, both entries reached the host map and either could win.

## [0.2.2] - 2026-10-03

### Fixed

- After a rolling upgrade, the config's `Validated` status could stay `False` (`LoadGateFailed`) when an old controller pod wrote it after the new leader; the leader now restores its own verdict.

### Helm chart

#### Security

- Regex paths (`haproxy-haptic.org/path-type: regex`, `haproxy-ingress.github.io/path-type: regex`, Gateway `RegularExpression`) match only on their own host; a top-level `|` or an early `)` in the path could capture other hosts' requests. A regex path whose groups don't close within it is now rejected, and a leading `^` now matches.

## [0.2.1] - 2026-10-01

### Changed

- Refine the HAPTIC logo with centered, scalable artwork that preserves the template-tag symbol.

### Fixed

- Avoid excessive controller memory use on Linux nodes with transparent huge pages enabled.
- Prevent standby controllers from restarting when HAProxy discovery events accumulate.
- Complete pod-status cleanup across auxiliary files after HAProxy replacement, including recovery from interrupted updates.
- Keep admission validation available while a terminating controller drains requests.
- Documentation version menus retain older stable releases and remove prereleases after their final release is published.
- The playground's default starter renders correctly on first load and when restoring an older saved session.

### Helm chart

#### Changed

- Allow HAProxy connections up to 60 seconds to drain after reloads and give controller and HAProxy pods 90 seconds to terminate.
- Update the default cache image to Varnish 9.1 and shared rate-limit storage to Valkey 9.2.

#### Fixed

- Close idle HTTP connections after their next response during reloads, avoiding abrupt disconnects for clients reusing a connection.
- Prefer the more specific HTTPRoute or GRPCRoute hostname when multiple routes intersect the same listener hostname.
- Keep HTTP and gRPC routes isolated between Gateways with overlapping hostnames.

## [0.2.0] - 2026-09-24

Changes since 0.1.0, including the 0.2.0 alpha series.

HAPTIC 0.2 expands Gateway API routing and application policies, adds checks
before deployment and fleet diagnostics, and applies more routing changes
without reloading HAProxy. You can try custom templates in the browser before
installing the controller.

**Before upgrading:** Kubernetes 1.33 or newer is required. Migrate Helm values,
custom templates, and monitoring integrations using the
[upgrade notes](./docs/site/docs/upgrade-notes.md#upgrading-to-02). Preserve your
existing routing class names and explicitly enable any vendor annotation
libraries you use. Read the
[rollback limits](./docs/site/docs/deploying-with-helm.md#recover-a-failed-upgrade)
before changing the chart's resource schemas.

### Added

- Custom status templates can declare ownership of list entries, preserving entries written by other controllers.
- Templates can inspect PEM public keys with `public_key_info` and parse one YAML document with `parse_yaml`.
- `haptic doctor` checks live fleet state and creates diagnostic bundles without Secret values or rendered configuration.
- HAProxy 3.4 support, including runtime addition and removal of eligible backends without a reload.
- Typed watched-resource access and collection pipelines for custom templates, reusable `HAProxyTemplateLibrary` resources, and template-defined Kubernetes resources.
- Runtime discovery of watched API versions and schemas, including automatic adaptation when watched CRDs are installed, upgraded, or removed.
- Pluggable output validators and enforcement of embedded validation tests whenever configuration loads or changes.
- `haptic preflight` validates chart values before deployment, `haptic diff` predicts reloads, and `haptic agent state` inspects a pod's deployed configuration.
- A browser playground and editable documentation examples with a full-window editor and first-edit guidance for trying templates without a cluster.
- A portable agent skill for template customization, resource watches, and validation, with installation instructions and versioned downloads.

### Changed

- **BREAKING:** The `haptic` binary and per-pod HAPTIC agent replace `haptic-controller` and the HAProxy Data Plane API. Eligible map, certificate, and server updates apply at runtime; rejected reloads restore the last working files.
- **BREAKING:** Custom templates use `currentConfig.ServerIndex`, validation fixtures use `currentServers`, and `statusPatch` takes the resource object. Use `toJSON` for composite values instead of implicit string conversion.
- Incremental rendering, smaller resource caches, and warm follower replicas reduce repeated work, memory use, and leadership-transition delays.
- Controller metrics now cover agent operations and fleet convergence; update dashboards using the [metric migration table](./docs/site/docs/operations/metrics-reference.md#where-the-old-metrics-went).

### Fixed

- Playground downloads include all rendered maps, certificates, and error files; local try-out supports configurations without hostname maps and publishes ports on localhost.
- Avoid rejecting valid resource updates when the admission cache has not yet observed a newly created dependency.
- Preserve the full connection-drain quiet period when HAProxy counter reads or agent scheduling are delayed.
- Playground previews include status, events, applied resources, and reload impact.
- Leadership handover preserves the validated configuration result when startup events arrive out of order, allowing stale upgrade validation failures to clear.
- Pending reload follow-ups observe already accepted configurations without resending updates that can collide with the reload.
- Large runtime updates complete all operation batches before map read-back and plan publication, avoiding false divergence and fallback reloads during bulk route removal.
- Validation worker concurrency accounts for the memory limit, preventing parallel HAProxy checks from exhausting preflight containers on large nodes.
- Incremental templates read optional scalar fields consistently, including explicit false and zero values.
- Optional HTTP fetch failures can publish validated output without poisoning the incremental cache.
- Templates that take variable addresses inside nested functions now keep references to the correct values.

### Security

- Map replacements remain atomic, and pending reloads retain denial entries until their replacement enforcement can run.
- Missing or invalid WAF catalogs deny affected routes instead of retaining their previous enforcement.
- Controller-to-agent mutual TLS supports live certificate replacement and bounded CA trust overlap; agent diagnostics use a local read-only socket.
- Admission requests have payload limits; HTTP redirects and diagnostics no longer expose credentials or auxiliary-file contents.

### Known limitations

- Backend TLS certificate verification uses the configured SNI hostname; independent certificate SAN matching is unsupported. See [Gateway API coverage](./docs/site/docs/operations/gateway-conformance.md#coverage).

### Helm chart

#### Added

- `HAProxyRoutePolicy` attaches JWT/API-key authentication, shared rate limits, WAF catalogs, and private HTTP caching to Gateway route rules; credential and catalog rotation use validated references to immutable objects.
- `credentials.existingSecret` uses externally managed credentials without generating random values during GitOps rendering.
- Gateway API TLSRoute, TCPRoute, ListenerSet, backend TLS, frontend client-certificate authentication, and request mirroring.
- Native `haproxy-haptic.org/*` annotations for API-key, JWT, and HMAC authentication, shared rate limiting, Varnish caching, opt-in response compression, request-schema validation, and reusable WAF policies.
- NGINX Ingress annotation compatibility and expanded HAProxy Ingress annotation support, including external authentication and rate limiting.
- Governance rules for enforcing administrator-defined policies on watched resources.
- Vector request metrics and optional distributed tracing, with route and backend identity in access logs and spans.
- Pre-rollout configuration validation and automatic CRD upgrades through Helm hooks; webhook certificates no longer require cert-manager.

#### Changed

- **BREAKING:** Kubernetes 1.33 or newer is required. Native sidecars and connection draining keep HAProxy's dependencies available during shutdown.
- **BREAKING:** Controller workload and pod settings move under `controller.*` and `*.podSpec.*`; agent settings replace `haproxy.dataplane.*`, and certificates move to `defaultSSLCertificate`. See the upgrade guide for removed values and replacements.
- **BREAKING:** IngressClass and GatewayClass names default to `haptic` instead of `haproxy`; vendor annotation libraries require explicit enablement.
- **BREAKING:** Access logs use JSON, and rendered manifests contain separate template-library resources.
- HAProxy defaults to 3.4, HTTP/HTTPS pod ports to 80/443, and backend connection timeout to 100 ms. Ingress HTTPS is enabled by default; request replay defaults to idempotent methods.
- Route policies use shared rules and maps, and servers use pod names instead of reserved slots, allowing eligible changes without reloads. Hash-based balancing defaults to consistent hashing.
- Controller memory requests and limits increase to 1 GiB; pre-rollout validation also has a 1 GiB limit.

#### Fixed

- Gateway route and backend TLS policy status updates preserve entries owned by other controllers, including concurrent updates.
- Gateway route status retains explicitly selected parent ports and each parent's condition timestamps.
- Gateway routes without filters avoid policy-template execution; compact route and backend names retain route-kind and cross-namespace identity.
- Ingress and Gateway JWT authentication accept the same normalized PEM public keys when sharing a Secret.
- Admission webhook names support watch keys containing underscores or uppercase letters.
- Gateway rule filters and backends keep route kinds and target namespaces distinct when resource names match.
- Named Service ports resolve correctly, and exact Ingress paths preserve trailing slashes.

#### Security

- TCPRoute backends enforce BackendTLSPolicy CA and hostname verification.
- BackendTLSPolicy rejects unsupported certificate identities and blocks affected backends instead of verifying a different hostname.
- Agent mutual TLS is enabled by default, with automatic CA and identity renewal, optional cert-manager provisioning, or externally supplied Secrets.
- Route and annotation values are validated to prevent HAProxy configuration injection; the default NetworkPolicy restricts access to management ports.

## [0.1.0] - 2026-03-09

### Added

- **Template-driven HAProxy configuration**: Generate HAProxy configs using Scriggo templates (Go-based, Jinja2-like syntax) with full access to Kubernetes resources, built-in utility functions, and modular template snippets
- **Embedded validation tests**: Declarative test fixtures and assertions for testing HAProxy configurations within template libraries; run via `haptic-controller validate --test <name>`
- **Dry-run validation webhook**: Admission webhook that intercepts CREATE/UPDATE on opted-in watched resources (Ingress, HTTPRoute, GRPCRoute by default), renders templates with the proposed object overlaid on the live store, and rejects the write if rendering or HAProxy validation fails
- **Multi-architecture container images**: `linux/amd64`, `linux/arm64`, `linux/arm/v7`
- **HAProxy version support**: 3.0, 3.1, 3.2, 3.3 — version-specific images tagged accordingly
- **Supply chain security**: Container images, binaries, and Helm charts signed with Cosign (keyless OIDC); SBOM attestations in SPDX format
- **Prometheus metrics**: Reconciliation timing, template rendering duration, validation results, and Kubernetes API latencies
- **Leader election for high availability**: Multiple controller replicas with automatic leader election; hot-standby replicas continue watching and validating; configurable failover timing
- **Stall detection**: Components detect when blocked and report unhealthy via `/healthz`, enabling automatic pod restart via Kubernetes liveness probes
- **Configurable deployment timeout**: `deploymentTimeout` in dataplane config (default: 30s) to recover from stuck deployments
- **Server slot preservation**: Preserve HAProxy server slots during rolling deployments to enable zero-reload runtime API updates via `currentConfig` template context
- **HAProxy Ingress annotation compatibility**: 56 `haproxy-ingress.github.io/*` annotations via the haproxy-ingress template library
- **Dataplane API concurrency limiting**: `maxParallel` config option to limit concurrent API operations, preventing timeouts for large configurations
- **CRD content compression**: HAProxyCfg content compressed with zstd when exceeding `configPublishing.compressionThreshold` (default 1 MiB), reducing etcd storage
- **HAProxyGeneralFile CRD**: Publish general files (error pages, etc.) as Kubernetes custom resources with compression support
- **HAProxyCRTListFile CRD**: Publish crt-list files as Kubernetes custom resources with compression support
- **`semver_gte` template filter**: Version comparison for gating features on HAProxy version (e.g., `semver_gte(haproxyVersion, "3.3")`)
- **Template-driven status patches**: Templates can register status patches for any Kubernetes resource via `statusPatch()` function, with outcome-keyed variants (`rendered`, `deployed`, `renderFailed`, `deployFailed`) applied automatically based on pipeline phase
- **Backend diff field diagnostics**: Reconciliation log now includes which BackendBase fields caused backend updates, aiding diagnosis of false diffs from parser round-trip asymmetries
- **Status patch helper functions**: `condition()`, `transitionTime()`, and `toJSON()` template functions for building Kubernetes status conditions with stable transition timestamps

### Changed

- **Reconciliation triggering**: Leading-edge triggering with a 5s refractory period; no latency for isolated changes, bursts during that window are batched into a single reconciliation
- **Parallel Dataplane API operations**: Operations execute in parallel within each priority group, reducing sync time for large configurations
- **Balance directive**: `balance roundrobin` moved to `defaults` section to prevent silent behavior change when upgrading to HAProxy 3.3 (which changed the default balance algorithm from `roundrobin` to `random`)
- **Go runtime 1.26.1**: Green Tea GC replaces manual GOGC tuning

### Helm chart

#### Added

- Initial Helm chart deploying the controller and HAProxy pods (2 replicas by default)
- Separate controller Service (ClusterIP for operational endpoints) and HAProxy Service (configurable LoadBalancer/ClusterIP)
- Default NetworkPolicy for HAProxy instances
- Leader election support with configurable replica count
- Default SSL certificate configuration via `controller.defaultSSLCertificate`
- Modular template library system with composable libraries merged at Helm render time (enable/disable via `controller.templateLibraries.<name>.enabled`):
    - `base.yaml`: Core HAProxy template structure with extension points
    - `ingress.yaml`: Kubernetes Ingress support (path types: Exact, Prefix, ImplementationSpecific; TLS termination; default backend)
    - `gateway.yaml`: Gateway API support — HTTPRoute and GRPCRoute are watched and routed; traffic splitting, request/response header modification, URL rewrites, and Gateway/Route status patches are emitted. TLS/TCP/UDP listeners are reflected in each Gateway's `supportedKinds` status but TLSRoute/TCPRoute/UDPRoute resources are not watched or routed
    - `haproxytech.yaml`: `haproxy.org/*` annotation compatibility (backend config snippets, SSL passthrough, CORS, basic auth)
    - `ssl.yaml`: TLS/SSL features
    - `haproxy-ingress.yaml`: 56 `haproxy-ingress.github.io/*` annotation compatibility (enabled by default)
- Gateway API status reporting: Gateway conditions (Accepted, Programmed), listener status, HTTPRoute/GRPCRoute parent status with Accepted and ResolvedRefs conditions
- Ingress status reporting: LoadBalancer addresses propagated to Ingress `.status.loadBalancer`
- HAProxy built-in Prometheus exporter enabled by default on the status frontend (`/metrics` on port 8404)
- Grafana dashboard annotations for leader transitions and controller pod starts
- Auto-generated Dataplane API credentials stored in a Secret (deterministic 32-char SHA256 of release-name + namespace; preserved across upgrades from the existing Secret)
- `haproxy.sysctls` for setting kernel parameters on HAProxy pods via pod-level securityContext
- `haproxy.podAnnotations` for custom pod annotations on HAProxy pods (supports Helm template expressions)
- `haproxy.shareProcessNamespace` to enable process namespace sharing between containers (required for signal-based sidecar reload, e.g., SPIFFE/SPIRE mTLS agents)
- `haproxy.shmStats.enabled` to persist stats counters across HAProxy reloads via shared memory (requires HAProxy 3.3+); automatically provisions `/dev/shm` emptyDir volume with auto-calculated size
- `haproxy.nbthread` to control HAProxy thread count (auto-calculated from CPU requests by default)
- `haproxy.dataplane.validateConfig` to control server-side config validation
- `haproxy.dataplane.debugSocketPath` to enable Unix socket for runtime profiling of the Dataplane API sidecar
- `controller.config.dataplane.maxParallel` to limit concurrent Dataplane API operations
- `controller.statusPatches.enabled` to disable status patch writes during migration from another ingress controller
- `extraDeploy` for deploying arbitrary Kubernetes resources alongside the chart (supports Helm templating)
- `extraEnv`, `haproxy.extraEnv`, `haproxy.dataplane.extraEnv` for custom environment variables on all containers
- `global-settings-*`, `defaults-settings-*`, and `frontend-extra-*` extension points for customizing HAProxy global/defaults sections and early frontend directives via template snippets
- `status-patches-*` and `status-extra-*` extension points for custom status and Prometheus endpoint configuration
- `template` post-processor type for declarative output transformations in `postProcessing`
- `guid` directives on all frontends, backends, and servers for stable object identification

#### Changed

- Dataplane API credentials consolidated into `credentials.dataplane` section; auto-generated if not provided
- Basic auth userlists are named `auth_<secretNs>_<secretName>` and deduplicated per Secret; each Ingress references its userlist via `http_auth()`. Differs from the official HAProxy Ingress Controller's per-Ingress `{namespace}-{ingressName}` naming so multiple Ingresses sharing the same Secret produce a single userlist (significant speedup for bcrypt hashes)
- Production-ready default resource requests and limits: controller (100m CPU / 512Mi memory), HAProxy (250m CPU / 1Gi memory), dataplane sidecar (50m CPU / 256Mi memory)
- `sidecars`, `extraVolumes`, `extraVolumeMounts` and their `haproxy.*` counterparts support Helm template expressions

#### Removed

- `image.appendHaproxyVersion` value (HAProxy version suffix is now always included in controller image tag)
- `haproxy.dataplane.credentials` section (use `credentials.dataplane` instead)
