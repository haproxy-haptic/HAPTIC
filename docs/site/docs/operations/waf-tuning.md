---
description: "Run a WAF policy in detect mode, find would-block rules with Prometheus metrics and access logs, exclude false positives, then switch to blocking."
---

# Tune WAF rules before blocking requests

Start a [WAF policy](waf-policies.md) in `enforcement: detect` mode to observe
rule matches before blocking requests. Review legitimate traffic, narrow any
false-positive exclusions, then switch to `deny`.

A policy without `enforcement` uses `waf.dispatch.defaultEnforcement`. A
self-service catalog can set a different enforcement only when
`waf.ingressPermissions.allowEnforcementOverride` is `true`; otherwise leave
`enforcement` out of self-service policies.

You need a configured policy, access logs, and [Prometheus monitoring](monitoring.md).
The examples use policy `my-policy`; select your policy in the queries. Apply
changes through the [catalog that defines it](waf-policies.md#configure-a-trusted-catalog).

## Read the per-rule hit metrics

The hub serves Prometheus metrics on `spoaHub.hub.metricsAddr` (default `127.0.0.1:9095` inside the HAProxy pod). The waf plugin (v0.7.0+) exports:

| Metric | Labels | Meaning |
| ------ | ------ | ------- |
| `plugin_waf_rule_hits_total` | `phase`, `rule_id`, `severity`, `app` | Every rule that matched, on every evaluation — including traffic that was allowed. This is the detect-mode signal. |
| `plugin_waf_denials_total` | `phase`, `rule_id`, `app` | Requests denied, labeled with the single interrupting rule. Stays flat in detect mode. |
| `plugin_waf_evaluations_total` | `phase`, `action`, `app` | All evaluations by outcome. |

The `app` label is the Coraza application: `policy:<name>` for a trusted-catalog policy, `policy:<namespace>/<name>` for a self-service policy, and `<namespace>/<name>` for route-local rules. Rules that declare no severity (the ruleset's administrative and reporting rules) carry `severity="none"`.

With the default Vector sidecar, the hub listens on loopback. Vector re-exports
its metrics on port `9598`; the [bundled PodMonitor](monitoring.md#enable-the-bundled-monitoring)
scrapes that endpoint. If Vector is disabled, the hub exposes port `9095` for
direct scraping. To inspect the default loopback endpoint from the pod:

```console
kubectl exec -n haptic deployment/haptic-haproxy -c haproxy -- \
  sh -c 'command -v curl >/dev/null && curl -s 127.0.0.1:9095/metrics || wget -qO- 127.0.0.1:9095/metrics' \
  | grep plugin_waf_rule_hits_total
```

## Identify would-block rules

In detect mode, a request is "would block" when its accumulated anomaly score crosses the ruleset's threshold — visible as hits on the blocking-evaluation rules `949110`/`949111`. Over a representative traffic window (a week that includes your batch jobs and deploys is a good default):

```promql
# How often would this policy have blocked?
sum by (app) (increase(plugin_waf_rule_hits_total{rule_id=~"94911[01]"}[7d]))

# Which rules fired at all, worst first?
sort_desc(sum by (rule_id, severity) (
  increase(plugin_waf_rule_hits_total{app="policy:my-policy", severity!="none"}[7d])
))
```

Classify the hits before changing enforcement. Check that the observation
window includes normal application traffic and that logs and metrics are being
collected. No recorded hits alone doesn't prove that a policy is suitable.

## Classify hits from the access log

Rule-hit metrics tell you *which* rules fire. To tie a rule hit to one request, read HAProxy's JSON access log — every request already carries the WAF verdict, correlated with `req_id`:

| Field | Answers |
| ----- | ------- |
| `waf_rule_id` | which Core Rule Set (CRS) rule interrupted, for the one 403 a user complained about |
| `waf_score` | The request's anomaly score compared with the policy threshold |
| `waf_rules_hit` | how many rules matched on this request — one noisy rule, or twenty |
| `waf_rule_ids` | **which rules** put the request over the threshold, most severe first: `930130,920420`. In anomaly mode `waf_rule_id` is the scoring rule `949110` |
| `waf_matched_var` | **which request fields** the rules matched on, as names: `ARGS_GET:id,REQUEST_LINE`, or `ARGS:id` with the Rust engine. Never the values |
| `waf_action` | `allow` or `deny`, so detect-mode traffic is distinguishable |
| `denied_by` | `waf` when the WAF blocked the request |

These fields are enabled with Coraza. See [access logging](access-logging.md)
for collection and destination settings.

A policy that [only observes bodies](waf-policies.md#observe-request-bodies) adds the
[`waf_body_*` fields](#observe-bodies).

`waf_matched_var` names up to five request fields, with the reported rule's
fields first. It contains field names rather than their values.

Clients choose the names of arguments, JSON and XML keys, form parts, cookies,
and headers, so a name can itself contain request content. `<withheld>` replaces
such a name, as in `ARGS:<withheld>`, when either of these applies:

- The argument or cookie has no value, as in `?hunter2` or a form body without
  `=`.
- The name isn't a plain identifier like `category`, `filter[name]`, or
  `json.user.id`. It has other characters, more than three digits in one word,
  or more than 100 characters.

The sizes of uploaded files are always reported as `FILES_SIZES:<withheld>`, and
matches in XML bodies as `XML:/*` or `XML://@*`.

If legitimate requests trigger a rule on a withheld name, find the field in your
application's own requests, or exclude the whole collection from that rule on the
affected path. A client that sends content as a plain name with a value, such as
`?alice=1`, still gets that name logged.

```json
{"waf_action":"deny","waf_rule_id":942100,"waf_score":5,"waf_rules_hit":3,
 "waf_matched_var":"ARGS_GET:id,REQUEST_LINE","denied_by":"waf"}
```

This example reports rule 942100 and the `id` query argument. If you confirm
that legitimate values in this field trigger the rule, you can exclude that
field while retaining the rule for other inputs:

```yaml
my-policy:
  ruleExclusions:
    - rules: [942100]
      excludeTarget: "ARGS:id"
```

If other applications share `my-policy`, put the exclusion in a policy that
[extends](waf-policies.md#extend-a-policy) it, and select that policy on the
affected route only:

```yaml
my-app:
  extends: my-policy
  ruleExclusions:
    - rules: [942100]
      excludeTarget: "ARGS:id"
```

## Exclude false positives

Use `ruleExclusions` for specific rules or fields and `allowedMethods` for
legitimate HTTP methods. Both work in self-service catalogs. Prefer excluding
the request field or path that triggers a rule over disabling the whole rule,
which removes its check from every input.

`ruleExclusions` covers the full range from a whole attack category down to a single rule on a single path. You supply only rule IDs or CRS tags, an exact target variable, and a literal path; the chart writes the CRS directive:

```yaml
my-policy:
  ruleExclusions:
    # drop a request field from a whole attack category (a search box
    # tripping SQL-injection and XSS):
    - tags: [attack-sqli, attack-xss]
      excludeTarget: "ARGS:q"
    # disable one rule only on matching paths (a git host, where CRS rule
    # 930130 fires on every .git/ git-over-HTTP URL):
    - rules: [930130]
      onPathContains: ".git/"        # or onPathPrefix / onPathExact / onPathSuffix
    # drop one parameter from a single rule (optionally path-scoped):
    - rules: [941320]
      excludeTarget: "ARGS:wp_post"
    # disable a rule everywhere in this app:
    - rules: [913100]
```

Exclusions can't disable CRS setup, scoring, or correlation rules
(900000–901999, 949xxx, 959xxx, 980xxx, 990xxx+). Use exact variable names;
regex collection keys such as `ARGS:/regex/` are rejected.

Widen the method allowlist when a whole class of hits comes from a method the app legitimately uses (`PUT`, `PATCH`, `DELETE` on an HTTP API) — set the policy's `allowedMethods` instead of excluding rule targets one by one.

## See the value a rule matched on

To recognize the same matched value across requests, enable rule-match logging
with `matched_data_log = "hash"`. This records a hash in place of that value.
Keep your other plugin parameters: setting `params` replaces the whole block.

```yaml
spoaHub:
  plugins:
    waf:
      params: |
        detect_only = false
        transaction_ttl_ms = 10000
        max_cached_transactions = 1024
        rule_match_log = true
        matched_data_log = "hash"
        expose_matched_data = false
```

The line carries `sha256:<hex>` in place of the value, plus the rule id and the rule's own message.

!!! warning "Matched values can contain credentials"
    `matched_data_log = "truncate"` writes request content to the plugin's logs.
    Prefer field names or hashes. If you need literal values, restrict access
    and retention for the destination before enabling collection.

When you need the literal value, return it through SPOE rather than logging it in the hub. Set `expose_matched_data = true` (the value is capped by `matched_data_max_bytes`, default 128 bytes) and the plugin hands the matched data back to HAProxy in `txn.hub.waf.data`:

```yaml
spoaHub:
  plugins:
    waf:
      params: |
        detect_only = false
        transaction_ttl_ms = 10000
        max_cached_transactions = 1024
        rule_match_log = false
        matched_data_log = "none"
        expose_matched_data = true
```

Then add it to the access log with a `log-fields-*` snippet. Contribute it as a snippet rather than through `accessLog.fields`, because a log-format item is evaluated when the line is written — after the WAF has run — while `accessLog.fields` captures at request time:

```yaml
controller:
  config:
    templateSnippets:
      log-fields-900-waf-matched-data:
        template: |-
          %(waf_data)[var(txn.hub.waf.data)]
```

Route this access log to a restricted destination through `accessLog.targets`.

## Last resort: the Coraza audit log

Both WAF engines support the serial JSON configuration below. Use the Go engine for native-format or concurrent audit logs.

When you need the full transaction — every matched rule with its target and the request metadata together — enable Coraza's own audit engine through the trusted policy's `secLang`. A self-service catalog can't: ask the administrator to adopt the policy, or to enable the log in the shared directives.

Set `SecAuditLogParts` explicitly when enabling this log. The example below
omits request and response bodies, but still records headers, query strings,
and matched values. These can contain credentials or personal data.

```yaml
my-policy:
  enforcement: detect
  secLang: |
    SecAuditEngine RelevantOnly
    SecAuditLogParts ABFHKZ
    SecAuditLog /dev/stdout
    SecAuditLogFormat JSON
```

The spoa-hub container writes one JSON record for each transaction selected by `RelevantOnly`. The status filter uses the interruption status, including the status a rule would return in detection-only mode.

```console
kubectl logs -n haptic deployment/haptic-haproxy -c spoa-hub | grep '"transaction"'
```

The audit writer writes directly to `SecAuditLog`; hub log levels and
`accessLog.targets` don't control it. Choose a mounted file destination instead
of `/dev/stdout` if these records must stay out of your general log collection.

Turn it off once the policy is tuned.

## Enable blocking {#flip-to-deny}

After checking the policy against representative legitimate traffic, set
`enforcement: deny` in its catalog and apply the change. Watch
`plugin_waf_denials_total` and investigate unexpected blocks through the
access log's `waf_rule_id` and `denied_by` fields. Disable any temporary
matched-value or audit logging after the investigation.

## Move from observing to enforcing bodies {#observe-bodies}

A policy can block on metadata while it only [observes request
bodies](waf-policies.md#observe-request-bodies). The `waf_*` fields then describe the
enforced metadata check, and these fields describe the check of the complete
request:

| Field | Answers |
| ----- | ------- |
| `waf_body_verdict` | What enforcement would have answered; see the next table. Empty when the request wasn't evaluated, for example because the metadata check refused it |
| `waf_body_score` | The anomaly score of the **complete** request, metadata included. Subtract `waf_score` for the part the body added |
| `waf_body_rule_id`, `waf_body_rules_hit`, `waf_body_rule_ids` | The same as their `waf_*` counterparts, for the complete request |
| `waf_body_matched_var` | The request fields the rules matched on, for the complete request, under the same rules for names as [`waf_matched_var`](#classify-hits-from-the-access-log) |

| `waf_body_verdict` | Enforcement would |
| ------------------ | ----------------- |
| `allow` | Let the request pass |
| `waf` | Refuse it with `403` because of its score or a rule |
| `waf_body_content_type` | Refuse it: `mode: json` requires a JSON media type |
| `waf_body_duplicate_content_length`, `waf_body_chunked` | Refuse it: the body length is ambiguous or undeclared |
| `waf_body_too_large` | Refuse it: the body exceeds `maxBytes` |
| `waf_body_incomplete` | Refuse it unless the rest of the body arrives in time |
| `waf_status_400`, `waf_status_413` | Refuse it: the WAF engine can't parse the body, or, with `engine: go`, the body is exactly `maxBytes` long |
| `waf_unavailable` | Answer `503`: the WAF gave no verdict |

Only `allow` says anything about the content of a body, and only for a body that
was read completely. With any other verdict that starts with `waf_`, the content
was never fully inspected, so a `waf_action` of `allow` on the same request
proves nothing about that body.

To move a policy to enforcement:

1. Set `requestBody.enforcement: detect` and collect representative traffic.
2. Find requests that enforcement would refuse. In JSON access logs:

    ```console
    kubectl logs -n haptic deployment/haptic-haproxy -c haproxy \
      | grep -E '"waf_body_verdict": ?"waf'
    ```

3. For `waf`, exclude the false positives named by `waf_body_rule_ids` and
   `waf_body_matched_var`. For `waf_body_too_large`, raise
   `requestBody.maxBytes`. For `waf_body_chunked`, have the client send a
   `Content-Length`, or select a policy with `mode: none`.
4. When only unwanted requests remain, remove `requestBody.enforcement`. Bodies
   then follow the policy's `enforcement: deny`.

In the hub metrics, the check of the complete request has its own `app` label,
`policy:<name>:body`. `plugin_waf_denials_total` counts the requests it would
refuse, although they pass.

## Throttle repeat offenders {#repeat-offenders}

A scanner sends many requests, and most of them score below the blocking
threshold or miss the rules entirely. The client penalty adds up each client's
anomaly scores across all HAProxy pods and refuses the client for a while once
the total crosses a limit, so the WAF doesn't have to catch every single probe.

The scores live in the shared rate-limit store, so the penalty needs
[shared rate limiting](spoa-hub.md):

```yaml
rateLimit:
  shared:
    enabled: true
controller:
  config:
    templatingSettings:
      extraContext:
        waf:
          clientPenalty:
            mode: detect    # off, detect, or deny
            scoreLimit: 50
            window: 1m
```

Every inspected request adds its `waf_score` to a score for the client (its
IPv4 address or IPv6 `/64`, see `clientKey.ipv6PrefixLength`) and WAF policy. The score drains continuously at `scoreLimit` per `window`. While
the score stays at or above `scoreLimit`, `deny` answers every request from that client
to routes using that policy with `429` before the WAF runs, and the access log
records `denied_by: waf_client_penalty`. A penalty lasts at most one `window`
after the client's last scored request.

Start with `detect`. It refuses nothing and sets the `waf_client_penalty`
access-log field to `detect` on requests from a client over the limit;
with `deny` the field reads `deny` on refused requests.

Raise `scoreLimit` until legitimate clients no longer show
`waf_client_penalty`, then switch to `deny`. Size the limit for shared
addresses: all users behind one shared gateway or forward proxy count as one
client.

!!! note
    - A pod learns of a score added on another pod within the rate-limit
      plugin's sync interval, 200 ms by default. After it, the pod answers
      from its last verdict while it refreshes that verdict in the background,
      for up to `meter_stale_ms` (30 s by default), so the read stays off the
      store; a penalty is never served past the moment the score drains.
    - Routes without a named policy use the default rule set and share one
      score per client.
    - Routes whose WAF policy is in `detect` mode still add to the score but are
      never refused.
    - Clients on a route's rate-limit allowlist are exempt.
    - Requests the WAF couldn't inspect add nothing.
    - When the store can't answer, requests are allowed and the access log
      records `rate_limit_degraded`.
