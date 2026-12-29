---
description: "Review HAPTIC's RBAC, pod hardening, network exposure, forwarded headers, secrets handling, and admission validation before serving production traffic."
---

# Security

Configure permissions, credentials, pod security, and network access for your
HAPTIC installation. Review the defaults below before exposing production traffic.

## What the controller needs

### RBAC

The Helm chart creates a ServiceAccount, a ClusterRole, and a Role in the release
namespace. Role-based access control (RBAC) permissions depend on the enabled
libraries and watched resources.

The **ClusterRole** grants:

| Resource | Verbs | Purpose |
|----------|-------|---------|
| Each watched resource | get, list, watch | Read the resources declared by the configuration and enabled libraries |
| Watched resources with `statusPatch: true`, via `/status` | patch | Publish routing and policy conditions |
| `customresourcedefinitions` | get, list, watch | Load schemas and detect CRD changes |
| `events` | create, update, patch, delete | Publish template-generated Kubernetes Events |
| `services` | get, list, watch, create, update, patch, delete | Gateway library only: manage Services for Gateway listeners |
| `gatewayclasses` | create, update, patch, delete | Gateway library only: manage the configured GatewayClass |
| `pods`, and `pods/status` | get, list, watch; patch | [Pod readiness gate](pod-readiness-gate.md) only: read backend pods in every namespace and set the gate condition |

The **namespace Role** grants:

| Resource | Verbs | Purpose |
|----------|-------|---------|
| `pods` | get, list, watch | Discover the HAProxy fleet |
| `secrets` | get, list, watch, create, update, patch, delete | Read agent credentials and manage certificate Secrets |
| `leases` | get, create, update | Coordinate leadership |
| `haproxytemplateconfigs`, `haproxytemplatelibraries` | get, list, watch | Load the configuration and its libraries |
| `haproxytemplatelibraries` | patch | Set ownership references |
| `haproxytemplateconfigs/status` | update, patch | Report configuration validation status |
| `haproxycfgs`, `haproxymapfiles`, `haproxygeneralfiles`, `haproxycrtlistfiles` | get, list, watch, create, update, patch, delete | Publish and prune rendered artifacts |
| The four artifact kinds above, via `/status` | update, patch | Report deployment status |
| `services` | get, list, watch, create, update, patch, delete | Manage Services in the release namespace |
| `configmaps` | get, list, watch, create, update, patch, delete | Managed Varnish only: publish Varnish Configuration Language (VCL) |
| `statefulsets`, `deployments` | get, list, watch, create, update, patch, delete | Managed Varnish or Valkey only: manage workloads |
| `poddisruptionbudgets` | get, list, watch, create, update, patch, delete | Managed Varnish or Valkey with disruption budgets enabled |
| `horizontalpodautoscalers` | get, list, watch, create, update, patch, delete | Managed Varnish with autoscaling enabled |

Inspect your release's rendered grants with `helm get manifest haptic -n haptic`.
If you set `controller.rbac.create: false`, maintain these permissions yourself.
The chart sources are `templates/clusterrole.yaml`, `templates/role.yaml`, and
`templates/watched-resource-roles.yaml`. A watched resource that lists
`namespaces` gets a Role in each of those namespaces instead of a ClusterRole rule.

[Watch selectors](../watching-resources.md#narrowing-the-watch) limit what templates
consume; they don't narrow the ServiceAccount's RBAC permissions.

### Read Secrets only in the release namespace

By default the ClusterRole lets the controller read every Secret in the cluster,
because an Ingress or Gateway can reference a TLS or authentication Secret in its
own namespace. RBAC can't limit access by Secret type. If your routes use only the
default or a wildcard certificate from the release namespace, and no per-route
certificate or authentication Secrets, limit Secret access to that namespace:

```yaml
controller:
  rbac:
    releaseNamespaceSecretsOnly: true
```

With this setting:

- The ClusterRole has no `secrets` rule. A Role and RoleBinding ending in
  `-watch` grant `get`, `list`, and `watch` on Secrets in the release namespace.
- The controller watches Secrets only in the release namespace.
- The admission webhook rejects an Ingress, Gateway, route, or policy that
  references a Secret in another namespace:

  ```text
  secrets team-a/web-tls cannot be read: controller.rbac.releaseNamespaceSecretsOnly limits the secrets watch to haptic. Reference secrets in haptic, or change controller.rbac.releaseNamespaceSecretsOnly
  ```

- `defaultSSLCertificate.namespace` must stay empty, which keeps the default
  certificate in the release namespace.

Before you turn it on, remove Secret references outside the release namespace.
When the controller loads this setting, it withholds an object that still has
such a reference, so its routes stop serving, and records an `InputRejected` event. See
[rejected resource changes](input-isolation.md).

Changing this setting on an existing installation updates permissions and watch
configuration separately. During a Helm upgrade or GitOps sync, cluster-wide
Secret access can be removed before every controller has loaded the narrower
watch. That ordering can produce Secret-watch `Forbidden` warnings; the setting
doesn't provide an atomic transition between permissions and watches.

Confirm the narrowed access:

```bash
kubectl auth can-i list secrets --all-namespaces \
  --as=system:serviceaccount:haptic:haptic
```

The answer is `no`. Replace `haptic:haptic` with your release namespace and the
controller's ServiceAccount name.

If warnings continue after the upgrade or sync, check the applied watch scope
and the permissions in the release namespace. These commands use the default
configuration name and the `haptic` release and namespace:

```bash
kubectl --namespace haptic get haproxytemplateconfig haptic-config \
  -o jsonpath='{.spec.watchedResources.secrets.namespaces}{"\n"}'
kubectl auth can-i list secrets --namespace haptic \
  --as=system:serviceaccount:haptic:haptic
kubectl auth can-i watch secrets --namespace haptic \
  --as=system:serviceaccount:haptic:haptic
```

Expect only `haptic` in the watch scope and two `yes` answers. A different scope
or a missing grant needs a configuration or RBAC correction. These checks don't establish
which scope each running watcher uses. If they match but warnings continue,
collect logs from each controller replica for further diagnosis.

### Credentials

The chart encrypts controller-to-agent requests with mutual TLS (mTLS). Each end
checks its peer's certificate authority and distinct DNS subject alternative name.
Agent control requests require the controller identity; a Basic-auth password
doesn't grant access in TLS mode. Both peers require TLS 1.3.

The chart renews its agent certificates automatically. Monitor renewal failures
and protect the issuer Secret, which contains the private certificate-authority
key. To supply your own certificates, set `haproxy.agent.tls.managed: false` and
manage their renewal yourself. See [agent certificates](agent-certificates.md)
for Secret formats, rotation, and recovery.

The chart still creates the Secret named by `--secret-name` or `SECRET_NAME` for
controller bootstrap compatibility. Its `dataplane_username` and
`dataplane_password` authenticate the agent only when
`haproxy.agent.tls.enabled: false`. That mode uses plain HTTP. The controller
reloads password changes live; legacy agents read them at startup, so password
rotation requires a coordinated pod rollout and can interrupt configuration
updates to a mixed fleet.

!!! warning "Secrets with offline Helm rendering"
    `helm template` and Argo CD can't preserve generated Secrets through `lookup`.
    Supply a stable `credentials.dataplane.password` through your deployment's
    secret management. Agent TLS identities are generated at runtime and remain
    stable across offline renders.

Debug endpoints expose configuration and rendered files, which can contain
credentials. Limit `pods/portforward` access to trusted operators. See
[accessing diagnostics](debugging.md#accessing-the-server).

## Pod hardening

The chart ships with a restrictive default pod spec. The relevant `securityContext` (container-level) / `controller.podSpec.podSecurityContext` (pod-level) defaults:

| Setting | Default |
|---------|---------|
| `runAsNonRoot` | `true` |
| `runAsUser` / `runAsGroup` / `fsGroup` | `65532` (`nonroot`) |
| `readOnlyRootFilesystem` | `true` |
| `allowPrivilegeEscalation` | `false` |
| `capabilities.drop` | `[ALL]` |
| `seccompProfile.type` | `RuntimeDefault` |

The controller writes temporary files (for `haproxy -c` validation) to `/tmp`, which is mounted as an `emptyDir`. Everything else is read-only.

The chart is compatible with the "restricted" Pod Security Standard out of the box:

```yaml
apiVersion: v1
kind: Namespace
metadata:
  name: haptic
  labels:
    pod-security.kubernetes.io/enforce: restricted
    pod-security.kubernetes.io/warn: restricted
```

### HAProxy pod hardening

The HAProxy pods the chart deploys also run restricted: `runAsNonRoot: true`, `allowPrivilegeEscalation: false`, `capabilities.drop: [ALL]`, and `seccompProfile.type: RuntimeDefault` — compatible with the restricted Pod Security Standard. The chart auto-derives the UID from `haproxy.enterprise.enabled` and applies it identically as `runAsUser`, `runAsGroup`, and `fsGroup`: community images use `99` (the `haproxy` user), enterprise images use `1000` (the `hapee-lb` user).

!!! warning "HAProxy binds privileged ports 80 and 443"
    HAProxy binds the literal `:80` and `:443`. Community images drop all capabilities and run non-root, so binding these privileged ports relies on the node permitting unprivileged low-port binds — the kernel `sysctl` `net.ipv4.ip_unprivileged_port_start` must be `<= 80` (the default in kind and Docker). On a cluster that keeps the kernel default of `1024`, either lower that `sysctl` or add `CAP_NET_BIND_SERVICE` to the HAProxy container's capabilities. Enterprise images run as UID `1000` and their binaries carry `CAP_NET_BIND_SERVICE` file capabilities, so the chart adds that capability automatically when `haproxy.enterprise.enabled: true`.

## Network exposure

The controller pod exposes these ports by default:

| Port | Endpoint | Notes |
|------|----------|-------|
| `8080` | `/healthz`, `/readyz`, `/livez`, `/debug/vars`, `/debug/events`, `/debug/pprof/` | `controller.ports.healthz` configures the process, pod, Service, probes, and policy together. The health paths serve probes and controller replicas, which read each other's `/healthz`; `/debug/*` accepts loopback connections only. Restrict `pods/portforward` with RBAC |
| `9090` | `/metrics` | `controller.ports.metrics` configures the process, pod, Service, and monitors together; set it to `0` to disable metrics |
| `9443` | Validating webhook over HTTPS | Required when the webhook is enabled |

Outbound, the controller talks to the Kubernetes API server and to the agent on
each HAProxy pod (default port `5555`). Mutual TLS protects deployment requests,
including the TLS private keys carried as auxiliary files. Disabling agent TLS
requires equivalent network encryption, such as an encrypted Container Network
Interface (CNI) or service mesh.

NetworkPolicies are enabled by default. Two defaults need attention when you
restrict access:

- Controller egress allows connections to all cluster pods. Replace
  `controller.networkPolicy.egress.additionalRules` with the destinations your
  templates need.
- `haproxy.networkPolicy.allowExternal: true` allows ingress on all HAProxy pod
  ports, including dynamically configured Gateway listeners.

Controller metrics ingress is disabled until you set
`controller.networkPolicy.ingress.monitoring.enabled: true`. See
[network access](networking.md) for complete rules, cache and rate-limit store
policies, and Prometheus selectors.

## Forwarded headers

Backends such as GitLab and Keycloak take the client address from
`X-Forwarded-For` and the scheme from `X-Forwarded-Proto`. HAPTIC sets these
headers itself on every HTTP listener, for Ingress and Gateway routes alike, so a
client can't forge them:

| Header | What the backend receives |
|--------|---------------------------|
| `X-Forwarded-For` | The client address. A value the client sent is dropped. |
| `X-Forwarded-Proto` | `https` when HAPTIC terminated TLS, otherwise `http`. |
| `X-Forwarded-Host`, `X-Forwarded-Port` | Nothing. A value the client sent is dropped. |
| `Forwarded`, `X-Forwarded-Prefix`, `X-Forwarded-Server`, `X-Real-IP`, `X-Client-IP`, `Client-IP` | Nothing. A value the client sent is dropped. |

With [PROXY protocol](../haproxy-deployment.md#proxy-protocol), the client
address is the one the load balancer reports.

HAPTIC doesn't set `X-Forwarded-Port`: its listeners bind container ports behind
the HAProxy Service, so the port it sees isn't always the port the client used.
`X-Forwarded-Host` would repeat the `Host` header.

HAPTIC removes or replaces the headers in this table, except `X-Forwarded-For`,
before operator `frontend-extra-*` snippets run, so these snippets can set their
own values. Other header names, including vendor-specific client-address headers,
pass through; configure your backend to trust only the headers your proxy sets.
`X-Forwarded-For` remains subject to the [per-route policy](../libraries/base.md#forwarded-headers),
which runs after these snippets.

### Trust an L7 load balancer

If an L7 load balancer or a content delivery network in front of HAPTIC sets
these headers, list its source addresses. From a listed source, HAPTIC keeps all
headers in the table and appends the address it received the request from to
`X-Forwarded-For`. It still sets `X-Forwarded-Proto` when the request has none.

```yaml
controller:
  config:
    templatingSettings:
      extraContext:
        forwardedHeaders:
          trustedProxies:
            - 10.0.0.0/8
            - 2001:db8::/32
```

List only the proxies: a client that connects from a listed address can set
every one of these headers.

### Per-route exceptions

An Ingress can choose its own `X-Forwarded-For` handling with
[`haproxy-haptic.org/forwardfor`](../libraries/haptic-annotations.md#headers-cors-and-access-control),
[`haproxy-ingress.github.io/forwardfor`](../libraries/haproxy-ingress.md#haproxy-ingressgithubioforwardfor),
or [`haproxy.org/forwarded-for`](../libraries/haproxytech.md#haproxyorgforwarded-for).
The values that keep the client's header (`add`, `ifmissing`, and `ignore` for
the native annotation) bring forged addresses back for that route's backend.
An Ingress whose `src-ip-header` names `X-Forwarded-For` already trusts that
header, so HAPTIC keeps the client's `X-Forwarded-For` for its routes.
For the other headers in the table, `src-ip-header` reads the sanitized value:
it can use a trusted proxy's header or a value written by an operator snippet.
The annotation alone doesn't exempt client input from header filtering. An operator
snippet that deletes the header prevents it from changing the source address.
Headers outside this table remain client-controlled unless your proxy or
operator snippet overwrites them. Restrict direct access when you rely on a
proxy to supply one of those headers.

For example, if your L7 proxy connects from `192.0.2.10` and overwrites
`X-Real-IP`, put its address in your Helm values:

```yaml
controller:
  config:
    templatingSettings:
      extraContext:
        forwardedHeaders:
          trustedProxies:
            - 192.0.2.10/32
```

For an existing `app` Service on port 80, this Ingress selects that header:

```yaml
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: app
  annotations:
    haproxy-haptic.org/src-ip-header: X-Real-IP
spec:
  ingressClassName: haptic
  rules:
    - host: app.example.com
      http:
        paths:
          - path: /
            pathType: Prefix
            backend:
              service:
                name: app
                port:
                  number: 80
```

With PROXY protocol, the trust check uses the reported source address. If an
L7 proxy reaches HAPTIC through an L4 load balancer, list the L7 proxy's address
carried in the PROXY header. A direct client behind an L4 load balancer still isn't
trusted; its address already comes from PROXY protocol and doesn't need
`src-ip-header`.

## IP blocklists

HAPTIC can refuse clients whose address is on a public blocklist of known bad
actors. Blocklists are off by default. Enable them in your Helm values:

```yaml
controller:
  config:
    templatingSettings:
      extraContext:
        ipBlocklists:
          enabled: true
```

The controller then fetches the two Spamhaus Don't Route Or Peer (DROP) lists and HAProxy closes
connections from listed addresses on every listener: HTTP, HTTPS, TLS
passthrough, and Gateway TCP and TLS listeners. With
[PROXY protocol](../haproxy-deployment.md#proxy-protocol), HAProxy judges the
address the load balancer reports.

The controller fetches the lists over HTTPS. If you restricted
`controller.networkPolicy.egress`, allow port `443` to the list hosts. Each
controller replica fetches its own copy.

### Bundled lists

The chart ships these lists. Only the Spamhaus DROP lists start enabled, because
they name whole networks run by criminal operations and rarely affect legitimate
clients. The other lists name single hosts, which can be shared or reassigned.
You accept a list's terms of use by enabling it.

| List | Enabled | Contents |
|------|---------|----------|
| `spamhaus-drop-v4`, `spamhaus-drop-v6` | Yes | Networks hijacked by or leased to criminal operations ([terms](https://www.spamhaus.org/drop/terms/)) |
| `abuse-ch-feodo` | No | Active botnet command-and-control servers |
| `ipsum-level-5` | No | Addresses that appear on five or more other blocklists |
| `emerging-threats-compromised` | No | Hosts reported as compromised |
| `cins-army` | No | Addresses with a poor reputation score in the Collective Intelligence Network Security (CINS) sensor network |
| `blocklist-de` | No | Addresses reported for attacks within the last 48 hours; many are dynamic |
| `tor-exits` | No | Tor exit nodes; a policy choice, since Tor users aren't bad actors |

### Change the lists

`lists` is a map keyed by list name, so your values merge with the bundled
lists. This example enables one bundled list, disables another, adds a list from
a URL, and adds addresses inline:

```yaml
controller:
  config:
    templatingSettings:
      extraContext:
        ipBlocklists:
          enabled: true
          lists:
            ipsum-level-5:
              enabled: true
            spamhaus-drop-v6:
              enabled: false
            <list-name>:
              enabled: true
              url: https://<host>/<path>
              refreshInterval: 1h
            <other-list-name>:
              enabled: true
              entries:
                - 192.0.2.10
                - 2001:db8::/32
```

Every list needs `enabled` and a `url`, `entries`, or both. A URL must use HTTPS
and return one IP address or CIDR per line; `#` and `;` start a comment. HAPTIC
fetches a list again every `refreshInterval`, which defaults to the top-level
`ipBlocklists.refreshInterval` (`6h`). List updates reach HAProxy without a
reload.

### Exempt addresses

Addresses under `exempt` are never refused, even when a list names them. The
defaults exempt loopback, private, and link-local ranges, plus the shared range
`100.64.0.0/10`. Add your
own the same way:

```yaml
controller:
  config:
    templatingSettings:
      extraContext:
        ipBlocklists:
          exempt:
            <name>:
              enabled: true
              cidr: 203.0.113.0/24
```

### Failed and faulty lists

A list that can't be fetched doesn't stop configuration changes. HAProxy keeps
the last version HAPTIC accepted, or runs without that list until its first
successful fetch.

HAPTIC refuses a response that would block the wrong clients and keeps the
previous version:

- A line that isn't an IP address or CIDR, such as an error page.
- An entry broader than `/8` for IPv4 or `/16` for IPv6.

A refused update of a list HAPTIC already uses records an `HTTPContentRejected`
Warning Event on the `HAProxyTemplateConfig`.

### Clients behind a load balancer

Behind an L7 load balancer or content delivery network, HAProxy sees the proxy's
address. List the proxy under
[`forwardedHeaders.trustedProxies`](#trust-an-l7-load-balancer). HAPTIC then
also checks the last `X-Forwarded-For` entry of requests from that proxy, which
is the address the proxy received the request from. If that address is itself a
trusted proxy, HAPTIC checks the entry before it. Earlier entries aren't
checked, because a client can write them.

For an Ingress with a `src-ip-header` annotation, HAPTIC checks the address
taken from that header.

These requests receive `403`, and the access log reports
`denied_by: ip_blocklist`.

Each list has its own map file, `ip-blocklist-<list-name>.map`. To find the list
that names an address, search these map files for it.

## Client connection limits

HAPTIC can limit how many new connections one client address opens across all
HAProxy pods. It counts each connection once, in the shared rate-limit store, so
the budget holds no matter which pod a connection reaches. A client over its
budget gets `429`, and every pod then closes its new connections before the TLS
handshake until `denyFor` has passed.

Limits are off by default. They need the [shared rate limiter](spoa-hub.md) and
the real client address. Start with `detect`, which refuses nothing:

```yaml
rateLimit:
  shared:
    enabled: true
controller:
  config:
    templatingSettings:
      extraContext:
        clientConnections:
          mode: detect
          limit: 100
          period: 10s
          denyFor: 1m
```

In `detect` mode the access log sets `client_connections: detect` on the first
request of each connection over the budget. Raise `limit` until legitimate
traffic doesn't appear there, then set `mode: deny`. Refused requests log
`denied_by: client_connections`.

### How a refusal reaches every pod

The shared store decides; a pod only copies the decision:

1. On a connection's first request, the pod asks the shared store whether the
   address is within `limit` new connections per `period`. Later requests on
   the same connection, including HTTP/2 streams, aren't counted.
2. When the store refuses, the pod answers `429` and records the address in a
   local table that expires after `denyFor`. The table holds no counts.
3. A pod with the address in its table closes the client's new connections
   before the TLS handshake.

Each pod learns about a refused client from that client's next connection to
it, so a flooding address costs each pod at most one handshake per `denyFor`.
Closed connections don't appear in the access log. HAProxy counts them in
`haproxy_frontend_denied_connections_total`, or
`haproxy_frontend_denied_sessions_total` behind PROXY protocol.

If the shared store or the SPOA hub can't answer, the connection is allowed and
the access log sets `rate_limit_degraded`. Set `rateLimit.shared.failClosed:
true` to refuse instead, with `denied_by: client_connections_unavailable`.

### Real client addresses

The limit is keyed on the connection's source address, which an Ingress
`src-ip-header` or an operator `set-src` doesn't change, so HAProxy must see the
client's address:

- With [PROXY protocol](../haproxy-deployment.md#proxy-protocol), HAProxy
  checks the address the load balancer reports. A refused client is then closed
  after the TLS handshake instead of before it, because the PROXY header is read
  first.
- With `externalTrafficPolicy: Local` on the HAProxy Service, the source
  address is the client's.
- Otherwise, clients arrive from a node's address. The default `exempt` entries
  cover the private ranges, so these connections aren't limited.

Behind an L7 load balancer or content delivery network, every connection comes
from the proxy. Add the proxy's ranges to `exempt`, or the proxy's own
connections share one budget.

### Exempt client addresses

`exempt` lists addresses that are never counted or refused, keyed by a name of
your choice. Each entry needs `enabled` and `cidr`. The defaults exempt
loopback and private IPv4 ranges:

```yaml
clientConnections:
  exempt:
    office: {enabled: true, cidr: 203.0.113.0/24}
    private-10: {enabled: false, cidr: 10.0.0.0/8}
```

### Clients that stall the handshake

A client that opens connections and never finishes the TLS handshake holds a
connection slot until `timeout client` expires, 50 seconds by default. Set
`timeoutClientHandshake` to free those slots sooner:

```yaml
controller:
  config:
    templatingSettings:
      extraContext:
        timeoutClientHandshake: 5s
```

### Limits

- HAPTIC can't cap how many connections one client holds open at once across
  pods: HAProxy doesn't tell the shared store when a connection closes. Cap them
  [on each pod](#open-connections-per-client) instead.
- Connections are counted on HTTP and HTTPS listeners. TLS passthrough and
  Gateway TCP and TLS listeners refuse addresses that were refused on HTTP or
  HTTPS, but don't count connections themselves.
- An IPv6 client is counted by its `/64`, because one subscriber gets at least
  that many addresses. Set `clientKey.ipv6PrefixLength` to count a shorter or
  longer prefix as one client. `exempt` still matches the full address.

## Open connections per client

Each HAProxy pod accepts a limited number of connections (`maxconn`). A client
that opens connections slowly stays within the
[new-connection limit](#client-connection-limits) but can still use them all up,
the more easily the longer idle connections are kept alive. HAPTIC can cap how
many connections one client address holds open on a pod.

The cap is off by default. It needs the real client address, as
[described above](#real-client-addresses), but not the shared rate limiter.
Start with `detect`, which refuses nothing:

```yaml
controller:
  config:
    templatingSettings:
      extraContext:
        clientOpenConnections:
          mode: detect    # off, detect, or deny
          limit: 200
```

In `detect` mode, the access log sets `client_open_connections` to the client's
number of open connections on every request while it exceeds `limit`. Users
behind one shared address, such as a company network or a mobile carrier, count
as one client, so raise `limit` until legitimate traffic doesn't appear there.
Then set `mode: deny`.

In `deny` mode, HAProxy closes a client's connections above `limit` and accepts
new ones as soon as others close. Closed connections don't appear in the access
log. HAProxy counts them in `haproxy_frontend_denied_connections_total` when it
closes them before the TLS handshake, and otherwise, such as behind PROXY
protocol, in `haproxy_frontend_denied_sessions_total`.

- The count is per pod, like the connection slots it protects. A client whose
  connections spread over three pods can hold up to three times `limit`.
- Connections count on every client-facing listener, including TLS passthrough
  and Gateway TCP and TLS listeners. Those two have no HTTP request to log, so
  `detect` can't report their clients.
- An HTTP/2 connection counts once, however many requests it carries.
- `exempt` works as for the
  [new-connection limit](#exempt-client-addresses), with its own entries.

## Client error penalty

A client that probes for paths, guesses credentials, or enumerates resources
collects many error responses. The client error penalty counts each client's
error responses across all routes and HAProxy pods and holds the client back on
every route once the count reaches a limit, before the request reaches a rate
limit, the WAF or a backend.

The count lives in the shared rate-limit store, so the penalty needs the
[shared rate limiter](spoa-hub.md). Start with `detect`, which refuses nothing:

```yaml
rateLimit:
  shared:
    enabled: true
controller:
  config:
    templatingSettings:
      extraContext:
        clientErrorPenalty:
          mode: detect    # off, detect, or deny
          limit: 100
          window: 1m
          statuses: ["400-428", "430-499"]
```

Each error response with a status in `statuses` adds one to the count of the
client (its IPv4 address or IPv6 `/64`, see
[`clientKey.ipv6PrefixLength`](../reference.md#shared-request-rate-limiting)).
The count drains continuously at `limit` per `window`. While it's at or above
`limit`:

- `detect` sets the `client_error_penalty` access-log field to `detect`.
- `deny` answers every request from the client with `429` and a `Retry-After`
  header, on every route, and the access log records
  `denied_by: client_error_penalty` and `client_error_penalty: deny`.

A client that collects errors slower than `limit` per `window` is never held
back. One that goes over is refused until its count drains below `limit` again,
which takes `window / limit` for each error above it and at most one `window`
after its last counted error. The penalty's own refusals don't count.

Raise `limit` until legitimate clients no longer show `client_error_penalty`,
then switch to `deny`. Size the limit for shared addresses: all users behind
one gateway or forward proxy count as one client.

### Choose the statuses

`statuses` lists codes such as `404` and ranges such as `400-428`, from `400`
to `599`. The default counts every `4xx` except `429`, so a backend's own rate
limit doesn't add to the penalty. Narrow the list when an application answers
legitimate requests with errors, for example an API that returns `404` for
resources that don't exist yet or `409` and `422` for rejected writes:

```yaml
clientErrorPenalty:
  statuses: [401, 403, 404, 405]
```

Count `5xx` statuses only if a client can trigger them on purpose; a failing
backend would otherwise hold back its own users.

### What counts

A request counts once, for the error response it gets, whoever produced it:

- Responses from a backend, including a configured default backend.
- The `404` that HAPTIC returns for a request that matches no route, the most
  common answer to a scanner probing unknown hosts or a bare IP address.
- HAPTIC's own refusals, such as source-address and IP-blocklist `403`s, WAF
  denials and body checks, the `401` of basic, JWT, API-key, and external
  authentication, route policies such as `allowed-methods`, and request-schema
  errors. Rate-limit `429`s count only if you list `429`.

These never count:

- The penalty's own `429`s, so a held-back client can't extend its own penalty,
  even with `429` in `statuses`.
- Errors HAProxy generates when a backend fails, such as `502`, `503` and
  `504`, and HAPTIC's `503` for a dependency that's unavailable. They describe
  the service, not the client.
- `421 Misdirected Request`, which browsers trigger on purpose when they reuse a
  connection for another host.
- Refusals that run before HAPTIC identifies the client: the forwarded-header
  checks and the rules ahead of the rate-limit allowlist.
- Basic authentication that a backend section evaluates, as on a route that
  combines it with an IP allowlist through `satisfy: any`.

In your own templates, a refusal written with the `Refusal` macro counts the
same way. For another kind of error response, call
`RefusalHook(status, condition, "frontend")` right before it.

A client that a route's
[`rate-limit-allowlist`](../libraries/haptic-annotations.md#rate-and-bandwidth-limiting) exempts is neither
counted nor refused on that route.

### When the store can't answer

If the shared store or the SPOA hub can't answer, the request is allowed and the
access log sets `rate_limit_degraded`. Set `rateLimit.shared.failClosed: true`
to refuse it instead, with `429`, `denied_by: client_error_penalty_unavailable`
and `client_error_penalty: unavailable`. A response whose count the store
couldn't record also sets `rate_limit_degraded`.

!!! note
    - A pod learns of errors counted on another pod within the rate-limit
      plugin's sync interval, 200 ms by default. See the
      [WAF client penalty](waf-tuning.md#repeat-offenders), which reads its
      score the same way.
    - Counting a response waits for the shared store, so a counted error
      response reaches the client one store round trip later.

## Secrets in templates

Templates can read Secrets included in your watches. Decode `.data` values with
`b64decode`. This example reads a password hash into an HAProxy userlist; it
doesn't enable authentication on a route by itself. For that, use the
[basic-auth setup](../annotations.md#quick-start-basic-authentication).

<div class="pg-embed" markdown data-tab="haproxy.cfg" data-controls="tabs,resources" data-focus="20" data-title="Watched Secret → userlist" data-height="480">

<p class="pg-task">Run the example and find the decoded password hash in the generated userlist.</p>

```yaml
apiVersion: haproxy-haptic.org/v1alpha1
kind: HAProxyTemplateConfig
metadata:
  name: secret-userlist-demo
spec:
  watchedResources:
    secrets:
      apiVersion: v1
      resources: secrets
      indexBy:
        - metadata.namespace
        - metadata.name
  haproxyConfig:
    template: |
      global
        log stdout format raw local0
      defaults
        mode http
        timeout connect 5s
        timeout client 30s
        timeout server 30s
      {%- var secret = resources.secrets.GetSingle("auth", "basic-auth") %}
      {%- if secret != nil %}
      userlist authenticated_users
          user admin password {{ secret.data.password_hash | b64decode() }}
      {%- end %}
```

```yaml
apiVersion: v1
kind: List
items:
  - apiVersion: v1
    kind: Secret
    metadata:
      name: basic-auth
      namespace: auth
    data:
      password_hash: JDJ5JDA1JFp0MENrMXFZdzhwMXNRbTltUjNuUWVKOHlxM3ZKaEY1eEo4ZFEwb1YyYk43Y1gxa0w5bVNl
```

</div>

Store password hashes in the Secret. To generate a bcrypt hash interactively:

```bash
htpasswd -n -B -C 10 admin | cut -d: -f2
```

Hash checks cost CPU on authentication and configuration parsing. Choose a work factor for your authentication policy and measure it; see [Password hash performance](./performance.md#password-hash-performance).

## Basic-auth password hashes

The bundled basic-auth annotations accept these hash formats by default. Each
command prompts for the password:

| Format | Prefix | Generate with |
| --- | --- | --- |
| bcrypt | `$2a$`, `$2b$`, `$2y$` | `htpasswd -nB <user>` |
| SHA-512 crypt | `$6$` | `openssl passwd -6` |
| SHA-256 crypt | `$5$` | `openssl passwd -5` |
| yescrypt | `$y$` | `mkpasswd -m yescrypt` |

HAPTIC refuses every other credential with an error that names the Ingress and
the Secret. The admission webhook denies a new or changed Ingress that
references such a Secret. If a Secret already in the cluster holds one, HAPTIC
applies no configuration changes until you replace the hash. The default refuses:

- `$apr1$` (Apache MD5, the `htpasswd -m` format). HAProxy can't verify it, so
  every login would fail.
- `$1$` (MD5-crypt) and Data Encryption Standard (DES) crypt. HAProxy verifies them, but they're fast
  enough to crack offline, and DES crypt ignores everything after the eighth
  password character.
- Plaintext, including `user::password` lines in an htpasswd file.

To accept another format while you migrate, widen both patterns in your values.
This example also accepts `$1$`:

```yaml
controller:
  config:
    templatingSettings:
      extraContext:
        annotationCompatibility:
          basicAuth:
            passwordHashValidation:
              regex: '^\$(2[aby]|1|5|6|y)\$[./0-9A-Za-z$=]+$'
        hapticPasswordHashRegex: '^\$(2[aby]|1|5|6|y)\$[./0-9A-Za-z$=]+$'
```

`annotationCompatibility.basicAuth.passwordHashValidation.regex` applies to the
`haproxy.org`, `haproxy-ingress.github.io`, and `nginx.ingress.kubernetes.io`
annotations; `hapticPasswordHashRegex` applies to `haproxy-haptic.org`
annotations.

## Annotation input as a trust boundary

Most annotation values reach the config as validated or escaped data: CIDR-list annotations are parsed as CIDRs, and header, cookie, SNI, and rewrite-target values are checked against a strict character set that rejects control characters, so they can't break out of their directive and inject arbitrary HAProxy config. Invalid values reject the proposed resource change. If a watched change prevents complete configuration validation, [input isolation](input-isolation.md) keeps its previous validated revision while independent valid changes continue.

[Raw configuration annotations](#raw-configuration-annotations) are the exception, and HAPTIC rejects them by default.

### Secret references across namespaces

The controller reads Secrets cluster-wide, so a Secret reference in an
annotation decides whose credentials a route uses. The `haproxy-haptic.org`
annotations read private material only from the Ingress's own namespace:

| Annotation | Secret holds | Other namespace |
| --- | --- | --- |
| `auth-secret` | Basic-auth credentials | Rejected |
| `api-key-secret` | API keys | Rejected |
| `hmac-secret` | HMAC shared key | Rejected |
| `consumer-groups-secret` | Consumer-to-group mapping | Rejected |
| `backend-crt-secret` | Upstream client certificate and key | Rejected |
| `request-schema-secret` | JSON Schema | Rejected |
| `backend-ca-secret` | Upstream CA bundle | Allowed |
| `auth-tls-secret` | Client CA bundle | Allowed |
| `jwt-secret` | JWT public key | Allowed |

A rejected reference fails admission. An Ingress that already has one keeps no
access to the Secret: its route answers `503` and gets a Warning Event. `name`
and `namespace/name` naming the Ingress's namespace both work. To use a Secret
from another namespace, copy it into the Ingress's namespace.

The `haproxy.org`, `haproxy-ingress.github.io`, and `nginx.ingress.kubernetes.io`
annotation libraries keep their upstream controllers' behavior, which accepts a
`namespace/name` reference to a Secret in any namespace. Anyone who can write an
Ingress that those libraries process can make a route use another namespace's
credentials. Disable the libraries you don't use, or limit Secret access with
[`releaseNamespaceSecretsOnly`](#read-secrets-only-in-the-release-namespace).

A Gateway's `spec.tls.backend.clientCertificateRef` follows Gateway API rules: a
Secret in another namespace needs a ReferenceGrant in that namespace. Without
one, the Gateway reports `ResolvedRefs: False` with reason `RefNotPermitted`, and
routes attached to it answer `503` instead of connecting without the
certificate.

### Raw configuration annotations

These annotations insert their value into `haproxy.cfg` verbatim:

| Prefix | Annotations |
|---|---|
| `haproxy-haptic.org/` | `config-global`, `config-defaults`, `config-frontend`, `config-backend` |
| `haproxy-ingress.github.io/` | `config-global`, `config-defaults`, `config-frontend`, `config-backend` |
| `haproxy.org/` | `backend-config-snippet` |
| `nginx.ingress.kubernetes.io/` | `configuration-snippet` |

Their directives can affect every host the controller serves. The backend
annotations aren't narrower: a backend directive can serve any file HAProxy can
read, TLS private keys included, and the value can start a new `global` or
`defaults` section.

By default, the admission webhook denies a new or edited Ingress that sets one
of these annotations. An Ingress that already carries one is
[rejected](input-isolation.md): it gets an `InputRejected` Warning Event and
keeps its previous validated revision, or stays inactive if it has none. Other
Ingresses keep serving. An annotation of a disabled annotation library has no
effect and isn't rejected.

To accept raw configuration annotations, set:

```yaml
controller:
  config:
    templatingSettings:
      extraContext:
        ingressPermissions:
          allowRawHAProxyConfig: true
```

Set it only if everyone who can create or edit an Ingress in a watched namespace
may also edit the HAProxy configuration.

While [WAF governance](waf-policies.md#require-a-policy-on-every-ingress) is
active, `extraContext.waf.ingressPermissions.allowRawHAProxyConfig` must also be
`true`. Neither setting can accept what the other rejects:

| `ingressPermissions.allowRawHAProxyConfig` | WAF governance | `waf.ingressPermissions.allowRawHAProxyConfig` | Raw configuration annotations |
|---|---|---|---|
| `false` (default) | Active or inactive | `true` or `false` | Rejected |
| `true` | Inactive | `true` or `false` (ignored) | Accepted |
| `true` | Active | `false` (default) | Rejected |
| `true` | Active | `true` | Accepted |

### Host aliases claim hostnames

Host alias annotations let an Ingress serve hostnames that aren't in its rules:
`haproxy-haptic.org/host-alias`, `haproxy-haptic.org/host-alias-regex`,
`haproxy-ingress.github.io/server-alias`, `haproxy-ingress.github.io/server-alias-regex`,
and `nginx.ingress.kubernetes.io/server-alias`. HAPTIC routes them as follows:

- An exact alias claims its hostname unless an older Ingress already claims it, as a
  rule host or as an alias. The newer Ingress gets a `RouteConflict` Warning Event.
  The older claim keeps winning, so an alias also keeps another Ingress from taking
  that hostname later.
- An alias regex matches the whole hostname. It applies only to a hostname that no
  rule host, wildcard rule host, or exact alias matches, and never to a Gateway
  listener.

An Ingress in any watched namespace can therefore claim every hostname that no other
Ingress has claimed yet. If your tenants mustn't do that, allow these annotations only
in the namespaces you trust.

#### Restrict host aliases with governance

These [governance rules](governance.md#scope-a-rule-to-namespaces) reject a new or
edited Ingress that sets a host alias annotation outside the `platform` namespace.
Replace `platform` with your trusted namespaces:

```yaml
controller:
  config:
    templatingSettings:
      extraContext:
        governance:
          enabled: true
          rules:
            host-alias-platform-only:
              enabled: true
              resource: ingresses
              path: metadata.annotations['haproxy-haptic.org/host-alias']
              pattern: '^$'
              exemptNamespaces: [platform]
              message: host aliases are allowed only in platform namespaces
            host-alias-regex-platform-only:
              enabled: true
              resource: ingresses
              path: metadata.annotations['haproxy-haptic.org/host-alias-regex']
              pattern: '^$'
              exemptNamespaces: [platform]
              message: host aliases are allowed only in platform namespaces
            server-alias-platform-only:
              enabled: true
              resource: ingresses
              path: metadata.annotations['haproxy-ingress.github.io/server-alias']
              pattern: '^$'
              exemptNamespaces: [platform]
              message: host aliases are allowed only in platform namespaces
            server-alias-regex-platform-only:
              enabled: true
              resource: ingresses
              path: metadata.annotations['haproxy-ingress.github.io/server-alias-regex']
              pattern: '^$'
              exemptNamespaces: [platform]
              message: host aliases are allowed only in platform namespaces
            nginx-server-alias-platform-only:
              enabled: true
              resource: ingresses
              path: metadata.annotations['nginx.ingress.kubernetes.io/server-alias']
              pattern: '^$'
              exemptNamespaces: [platform]
              message: host aliases are allowed only in platform namespaces
```

A rule doesn't remove an alias from an Ingress that already has one: that Ingress
keeps serving the alias and gets a `GovernanceViolation` Warning Event. List those
Events and remove the annotations:

```bash
kubectl get events --all-namespaces --field-selector reason=GovernanceViolation
```

#### Restrict host aliases with a ValidatingAdmissionPolicy

To enforce the restriction in the Kubernetes API server, independently of HAPTIC, use a
`ValidatingAdmissionPolicy` (Kubernetes 1.30 or later). It denies the annotations
in every namespace that doesn't have the label `example.com/host-aliases=allowed`.
Make sure that tenants can't label their own namespaces.

```yaml
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingAdmissionPolicy
metadata:
  name: restrict-host-alias-annotations
spec:
  failurePolicy: Fail
  matchConstraints:
    resourceRules:
      - apiGroups: ["networking.k8s.io"]
        apiVersions: ["v1"]
        operations: ["CREATE", "UPDATE"]
        resources: ["ingresses"]
    namespaceSelector:
      matchExpressions:
        - {key: example.com/host-aliases, operator: NotIn, values: ["allowed"]}
  validations:
    - expression: >-
        !has(object.metadata.annotations) ||
        !object.metadata.annotations.exists(k, k in [
          'haproxy-haptic.org/host-alias', 'haproxy-haptic.org/host-alias-regex',
          'haproxy-ingress.github.io/server-alias', 'haproxy-ingress.github.io/server-alias-regex',
          'nginx.ingress.kubernetes.io/server-alias'])
      message: Host alias annotations are allowed only in namespaces labelled example.com/host-aliases=allowed.
---
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingAdmissionPolicyBinding
metadata:
  name: restrict-host-alias-annotations
spec:
  policyName: restrict-host-alias-annotations
  validationActions: [Deny]
```

Label each namespace that may use host aliases:

```bash
read -r -p "Namespace allowed to use host aliases: " alias_namespace
kubectl label namespace "$alias_namespace" example.com/host-aliases=allowed
```

Like the governance rules, the policy checks only creates and updates; it doesn't
remove an alias from an existing Ingress.

### Ingress authors and Secrets

[`haproxy-haptic.org/upstream-authorization-secret`](../libraries/haptic-annotations.md#send-a-credential-to-the-upstream)
sends a Secret's `authorization` value to the Ingress's backend. Because the Ingress
author also picks the backend, anyone who can create or edit an Ingress in a
namespace can read that namespace's Secrets this way, even without RBAC access to
Secrets. HAPTIC accepts only Secrets in the Ingress's own namespace.

If Ingress authors in a namespace mustn't read its Secrets, reject the annotation
there with a [governance rule](governance.md#scope-a-rule-to-namespaces) or an
admission policy, as for host aliases above.

[`HAProxyRoutePolicy` `upstreamAuthorization`](../route-policy.md#upstream-credential)
does the same for Gateway routes: anyone who can write an `HAProxyRoutePolicy` and
a route in a namespace can send that namespace's immutable Secrets to a backend
they choose. Grant `haproxyroutepolicies` write access only to users who may read
the namespace's Secrets.

## Admission validation coverage

The admission webhook renders the proposed state and runs `haproxy -c` before
accepting creates and updates for watched resources with
`enableValidationWebhook: true`. The bundled libraries enable this for Ingress
and Gateway routing resources and BackendTLSPolicy. See
[Webhook integration](../watching-resources.md#validating-webhook-scope).

The Gateway library leaves GatewayClass admission disabled because the controller
manages the configured class itself. GatewayClass changes therefore reach
reconciliation without a HAPTIC admission check; config-load tests don't validate
arbitrary future changes to live resources. For checks during reconciliation, see
[Render validation](./debugging.md#haproxy-refused-the-config-the-fleet-was-given-configvalidatedfalse).

## Audit trail

Kubernetes audit logs can record who changes HAPTIC configuration and which
Secrets the controller reads. A cluster administrator must add these rules to
the API server's [audit policy](https://kubernetes.io/docs/tasks/debug/debug-cluster/audit/);
this isn't a resource you apply with `kubectl`.

The following policy uses `Metadata` to record identities and operations without
recording configuration or Secret contents. It targets the default `haptic`
release in namespace `haptic`:

```yaml
apiVersion: audit.k8s.io/v1
kind: Policy
rules:
  - level: Metadata
    resources:
      - group: haproxy-haptic.org
        resources: ["haproxytemplateconfigs", "haproxytemplatelibraries"]
  - level: Metadata
    users: ["system:serviceaccount:haptic:haptic"]
    resources:
      - group: ""
        resources: ["secrets"]
```

Put these rules before broader rules in an existing policy: Kubernetes uses the
first matching rule. If you use a different release name or ServiceAccount,
check the account used by the controller and update the `users` entry:

```bash
kubectl get deployment haptic-controller --namespace haptic \
  -o jsonpath='{.spec.template.spec.serviceAccountName}{"\n"}'
```

## Checklist

Before exposing a HAPTIC deployment to production traffic:

- [ ] Default mutual TLS retained, with failed certificate-renewal Jobs monitored. If you supply external certificates, monitor their expiry and manage CA rotation.
- [ ] RBAC that limits `pods/portforward` access to loopback-only `/debug/*` endpoints.
- [ ] Watched-resource selectors scoped to the namespaces you intend to serve.
- [ ] `extraContext.ingressPermissions.allowRawHAProxyConfig` left `false` unless every Ingress writer may edit the HAProxy configuration.
- [ ] `controller.rbac.releaseNamespaceSecretsOnly: true` if your routes reference no Secrets outside the release namespace.
- [ ] Release namespace labelled with `pod-security.kubernetes.io/enforce=restricted`.
- [ ] NetworkPolicy allowing DNS, Kubernetes API, agent traffic, and any configured HTTP resources.
- [ ] `extraContext.forwardedHeaders.trustedProxies` lists every L7 proxy in front of HAPTIC, and nothing else.
- [ ] Audit policy in place for `HAProxyTemplateConfig` changes.

## See also

- [Networking](./networking.md) — NetworkPolicy mechanics: default rules, hardening, replacement policies
- [Monitoring](./monitoring.md) — signals for auth failures, webhook drops, leader flaps
- [Debugging](./debugging.md) — accessing `/debug/*` safely
- [High Availability](./high-availability.md) — leader election RBAC and lease ownership
