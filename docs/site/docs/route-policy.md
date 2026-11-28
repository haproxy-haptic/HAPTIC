---
description: "Reference for HAProxyRoutePolicy: add IP filtering, JWT and API key authentication, rate limits, WAF, caching, or upstream credentials to Gateway API routes."
---

# HAProxyRoutePolicy reference

Use `HAProxyRoutePolicy` to configure source-address filtering, authentication,
shared rate limits, a web application firewall (WAF), HTTP caching, or an
upstream credential for HTTPRoute and GRPCRoute rules. The chart installs the CRD at API version
`haproxy-haptic.org/v1alpha1`. For a worked example, see
[Protect Gateway routes](operations/gateway-policies.md).

## Attachment

A rule attaches one policy through an `ExtensionRef` filter. Set `group` to
`haproxy-haptic.org`, `kind` to `HAProxyRoutePolicy`, and `name` to the policy name.
The policy must be in the route's namespace. Multiple policy filters on one rule,
backend-level attachments, and SSL passthrough combined with a policy are rejected.
There is no inherited policy or implicit merge.

A policy must configure at least one of `sourceAddress`, `authentication`,
`rateLimit`, `waf`, `cache`, or `upstreamAuthorization`. See
[Protect Gateway routes](./operations/gateway-policies.md) for a complete example.

## Source address

`sourceAddress` checks the client address observed by HAProxy. An `allow` list
admits only matching clients. A `deny` list rejects matching clients with 403 and
takes precedence when both lists match. Rules without a policy and rules whose
policy has no `sourceAddress` aren't affected.

```yaml
spec:
  sourceAddress:
    allow: [10.0.0.0/8, 2001:db8:1::/48]
    deny: [10.1.0.0/16, 2001:db8:1:2::/64]
```

Each list accepts up to 128 IPv4 or IPv6 addresses or CIDR ranges. Inline lists
and `configMapRef` are mutually exclusive.

To load the same `allow` and `deny` document from a ConfigMap, set
`sourceAddress.configMapRef.name`. The ConfigMap must be in the policy's namespace
and set `immutable: true`. The key defaults to `source-address.yaml`.

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: vpn-networks-v1
  namespace: apps
immutable: true
data:
  source-address.yaml: |
    allow: [100.64.0.0/10]
    deny: [100.64.0.0/16]
---
apiVersion: haproxy-haptic.org/v1alpha1
kind: HAProxyRoutePolicy
metadata:
  name: api-access
  namespace: apps
spec:
  sourceAddress:
    configMapRef:
      name: vpn-networks-v1
```

Rotate the lists by creating a new immutable ConfigMap and changing the reference.
Admission validates the affected routes before accepting the change. A missing,
mutable, empty, or malformed document, including an invalid CIDR, denies the
affected rules with 503 during reconciliation. Invalid inline CIDRs also fail
closed. Restoring a valid reference or dependency restores enforcement.

## Authentication

When both `authentication.jwt` and `authentication.apiKey` are configured, both
checks must pass. Missing or invalid request credentials return 401; invalid
policy configuration returns 503 for the affected rule.

Credential Secrets must set [`immutable: true`](https://kubernetes.io/docs/concepts/configuration/secret/#immutable-secrets). Kubernetes prevents changes to
their contents. Admission validates credentials when you attach a policy or
change an attached policy.
Rotate credentials by creating a new immutable Secret and changing `secretRef.name`;
see [Rotate credentials](./operations/gateway-policies.md#rotate-credentials).
A deleted Secret or a mutable replacement makes the affected rules return 503.

### JWT

JSON Web Tokens (JWTs) use the `Authorization: Bearer` header. The Secret named by `secretRef.name`
must be in the policy's namespace and contain one PEM public key in `pubkey.pem`.
RSA keys require at least 2048 bits. ECDSA curves must match the selected algorithm.

| Field under `authentication.jwt` | Default | Meaning |
| --- | --- | --- |
| `secretRef.name` | Required | Public-key Secret |
| `algorithm` | `RS256` | `RS256`, `RS384`, `RS512`, `PS256`, `PS384`, `PS512`, `ES256`, `ES384`, or `ES512` |
| `issuer` | Unset | Required `iss` value when configured |
| `audience` | Unset | Required `aud` string or exact member of an `aud` string array; identifiers starting with `[` aren't supported |
| `resourceMetadata` | Unset | `{configMapRef: {name, key}, path}` serves a same-namespace ConfigMap as public OAuth metadata and adds a Bearer discovery challenge to JWT `401` responses. The key defaults to `metadata.json`; the path defaults to the resource-path discovery URL. |
| `allowedGroups` | Unset | Permit an exact match in the group claim's string or string array; otherwise return `403`. Up to 32 names of 1–256 characters from `!` (U+0021) through `~` (U+007E), without a leading `[` |
| `groupsClaim` | `groups` when `allowedGroups` is set | Top-level claim name; up to 128 letters, digits, underscores, or hyphens |
| `requiredClaims` | `[]` | Claims that must be present; use `[exp, sub]` for expiring tokens with a consumer identity |
| `forwardClaims` | `[]` | List of `{claim, header}` entries copied into request headers after verification |

Present `exp` and `nbf` claims are checked. JWT `sub` supplies the authenticated
consumer identity. Forwarded headers must be distinct and can't overwrite
`Authorization` or an API-key credential header.

### API key

| Field under `authentication.apiKey` | Default | Meaning |
| --- | --- | --- |
| `secretRef.name` | Required | Same-namespace Secret containing a `keys` entry |
| `header` | `X-API-Key` | Request header carrying the key |
| `consumerHeader` | Unset | Header receiving the verified consumer identity |

`keys` contains newline-separated `key:consumer` entries. A bare key uses itself
as the consumer identity. Duplicate keys with different consumers are invalid.
A configured consumer header replaces the caller's value. When JWT and API-key
authentication both apply, JWT `sub` supplies the consumer identity for forwarded
headers, rate limits, and cache partitioning. The API-key consumer is used when
the JWT has no `sub` claim.

## Shared rate limit

Requires `rateLimit.shared.enabled=true` and the shared rate-limit SPOA plugin.
The chart can manage Valkey with `rateLimit.shared.managedStore.enabled=true`.

| Field under `rateLimit` | Default | Meaning |
| --- | --- | --- |
| `requests` | Required | Positive request budget per period |
| `period` | `1s` | Positive duration with `ms`, `s`, `m`, `h`, or `d` suffix |
| `burst` | `requests` | Positive burst capacity |
| `algorithm` | `token-bucket` | `token-bucket` uses distributed leases; `gcra` checks the shared store for each decision |
| `key` | `ip` | Partition by source IP or authenticated `consumer` |

A policy's budget is shared by all its attached rules and replicas. The refill
horizon, `burst × period ÷ requests`, must not exceed 3600 seconds. Consumer limits
require authentication and reject requests with no authenticated consumer.

## WAF

`waf.policy` selects a web application firewall (WAF) policy. With no
`waf.catalogRef`, it selects an administrator's inline policy or a policy from an
immutable trusted catalog. `waf.catalogRef.name` selects an immutable ConfigMap in
the route policy's namespace; `waf.catalogRef.key` defaults to `policies.yaml`.
Explicit catalog references require `waf.policies.selfService.enabled=true`.

Rotate a catalog by creating a new immutable ConfigMap and changing the policy
reference. Admission validates the affected routes before accepting the change.
Kubernetes rejects data updates to the old catalog. Missing, mutable, or malformed
catalogs fail closed, including after deletion and recreation under the same name.
Existing WAF permissions and limits apply, including
`waf.ingressPermissions.allowPolicySelection`. Distinct catalog entries share the
namespace and cluster budgets with Ingress catalogs. A self-service policy can't
weaken a `default-on` deny baseline, and unless
`waf.ingressPermissions.allowEnforcementOverride` is `true` it must use
`waf.dispatch.defaultEnforcement`. The route policy doesn't override enforcement
mode.

Requires `spoaHub.plugins.coraza.enabled=true`. GRPCRoute requires the selected
catalog policy's `requestBody.mode` to be `none`. See the
[WAF catalog documentation](./operations/waf-policies.md).

## HTTP response cache

Requires `cache.varnish.enabled=true`. Caching applies to GET and HEAD requests;
GRPCRoute rejects this setting.

| Field under `cache` | Default | Meaning |
| --- | --- | --- |
| `ttlSeconds` | Origin `Cache-Control` | Non-negative cache lifetime in seconds |
| `maxObjectSizeBytes` | Cache default | Positive maximum object size |
| `varyHeaders` | `[]` | Additional request headers included in the cache key |

Each route rule has a separate cache partition, including rules that rewrite to
the same origin URL. Authenticated caching also partitions by verified consumer
and rejects requests without one. Key components are encoded separately so
separator characters can't merge distinct identities. Reserved `X-Haptic-*`
headers can't be used as `varyHeaders`.

## Upstream credential

`upstreamAuthorization` sends the backend a credential your callers never see.
HAPTIC replaces the request's `Authorization` header with the Secret's
`authorization` value after every client check has read the caller's header, so
the caller's token never reaches the backend either. It works like the
[`upstream-authorization-secret`](libraries/haptic-annotations.md#send-a-credential-to-the-upstream)
Ingress annotation.

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: git-deploy-v1
  namespace: catalog
immutable: true
stringData:
  authorization: Basic Z2l0bGFiK2RlcGxveS10b2tlbi00MjpnbGR0LXh4eA==
---
apiVersion: haproxy-haptic.org/v1alpha1
kind: HAProxyRoutePolicy
metadata:
  name: catalog-git
  namespace: catalog
spec:
  authentication:
    apiKey:
      secretRef:
        name: catalog-keys
  upstreamAuthorization:
    secretRef:
      name: git-deploy-v1
```

- The Secret must be in the policy's namespace and set `immutable: true`, like
  [credential Secrets](#authentication). A mutable Secret makes the attached rules
  return 503, and admission rejects the policy change.
- The value uses printable characters from `!` through `~` and spaces, without
  line breaks, at most 8192 bytes. A missing Secret, a missing `authorization`
  key, or an invalid value returns 503 and records a Warning Event on the route.
  Admission accepts the policy, so you can apply it before its Secret.
- Rotate the credential by creating a new immutable Secret and changing
  `secretRef.name`.
- The value is stored only in a Secret that HAPTIC publishes in its own
  namespace, never in the rendered `haproxy.cfg` or an `HAProxyMapFile`.
- `TRACE` requests return 405, so the backend can't echo the credential back.

## Filter order and failures

Source-address filtering precedes authentication, quota checks, WAF inspection,
and a configured `RequestRedirect`. Gateway CORS preflight handling returns before
authentication; browsers don't send application credentials in preflight requests.
Source-address filtering still applies to preflight, and actual requests still
pass the attached policy.

Missing and invalid dependencies deny the affected rule with 503. Route status
sets `Accepted=False` when all rules are invalid, `PartiallyInvalid=True` when
some remain valid, and `ResolvedRefs=False` for unresolved policy or credential
references. Fixing the dependency restores enforcement without changing the
attachment.

JWT `resourceMetadata` uses the same [document and discovery rules](libraries/haptic-annotations.md#oauth-protected-resource-discovery) as the Ingress annotations. Set the document's `resource` to an HTTPS URL on the route's host. Discovery is scoped to the Gateway listeners that accept the route. Removing or invalidating a referenced ConfigMap makes the policy invalid; protected traffic remains denied.
