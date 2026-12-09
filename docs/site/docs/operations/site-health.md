---
description: "Use HAPTIC as a health source for health-checked DNS and global load balancing: HAProxy replicas probe every site and withdraw a gray-failing one by majority, with hysteresis."
---

# Site health for DNS and global load balancing

Use site health when DNS publishes one address per load balancer, a *site*,
and a health-checked DNS service or a global server load balancer removes
a site while its check fails. Every HAProxy replica probes every site, and the
fleet calls a site *withdrawn* when a majority of the replicas calls it sick and
until it has stayed healthy for a while. The checker sees that verdict instead
of the outcome of its own single request.

A checker that removes a site only for the round in which its own check failed
handles a hard outage, but not a gray failure. With 20 to 40 % packet loss at
one site, its check fails only sometimes: the site flaps in and out of DNS, and
clients keep landing on it. The fleet's verdict is stable, so the site stays
withdrawn while it's degraded.

HAPTIC doesn't answer DNS queries, steer clients by location or latency, or
hold credentials to change DNS records. It gives your DNS service or global load balancer a
health signal it can trust.

## Before you start

- Each HAProxy pod can reach every site through an address of its own,
  usually a private address of the load balancer. If the chart's HAProxy
  NetworkPolicy is enabled, add egress to those addresses with
  `haproxy.networkPolicy.extraEgress`.
- HAProxy pods can reach each other on the site-health port, `8405` by default.
  The chart's HAProxy NetworkPolicy allows this between HAProxy pods only.
- Each replica finds the others through a DNS name that resolves to the ready
  HAProxy pods. While sites are declared, HAPTIC creates a headless Service
  for its HAProxy pods and uses its name. If you deploy HAProxy yourself, set
  `siteHealth.peers` to such a name.
- At least two HAProxy replicas run; three or more give a majority that survives
  one replica's own network trouble.
- For in-band checks, each load balancer sends PROXY protocol to HAProxy's
  [PROXY-protocol ports](../haproxy-deployment.md#proxy-protocol), with the
  site's address as the connection's destination. Check which destination
  address your load balancer reports; it's normally the address DNS publishes.

## Declare the sites

Declare every site once per HAPTIC installation. This example has two zonal
load balancers for `vpn.example.com`, published as `203.0.113.10` and
`203.0.113.20`, which HAProxy reaches through `198.51.100.5` and `198.51.100.6`:

```yaml
controller:
  config:
    templatingSettings:
      extraContext:
        siteHealth:
          # Hosts that answer /.well-known/haptic/sites/<name> in the HTTP frontends
          statusHosts: [health.example.com]
          sites:
            zone-a:
              address: 203.0.113.10   # the address DNS publishes
              probe:
                address: 198.51.100.5     # where each replica probes the site
                host: vpn.example.com # Host header and TLS server name
                path: /healthz
            zone-b:
              address: 203.0.113.20
              probe:
                address: 198.51.100.6
                host: vpn.example.com
                path: /healthz
```

Every replica now probes `https://vpn.example.com/healthz` through
`198.51.100.5:443` and `198.51.100.6:443`, and verifies the certificate against the
system certificate authorities. The probe passes through the load balancer and HAProxy to your
application, so it fails when any part of that path fails.

| Setting | Default | Meaning |
|---------|---------|---------|
| `port` | `8405` | Listener for the replicas' votes and the status endpoint |
| `maxWithdrawnPercent` | `50` | The largest share of a group's sites that may be withdrawn, from 0 to 100, sites without an address included; when the majority verdict would withdraw more, none of the group's sites is withdrawn |
| `statusHosts` | none | Hosts on which the HTTP frontends answer the status endpoint |
| `peers` | the chart's headless Service | DNS name that resolves to the ready HAProxy pods; HAProxy resolves it at runtime and checks up to 64 of them |
| `sites.<name>.address` | none | The IPv4 or IPv6 address DNS publishes for the site; leave it out for a [site without an address](#sites-without-an-address) |
| `sites.<name>.group` | `default` | The [group](#group-sites-by-service) of sites that are alternatives to this one |
| `groups.<name>.maxWithdrawnPercent` | `maxWithdrawnPercent` | The withdrawal limit for that group |
| `sites.<name>.probe.address` | required | The address each replica probes the site through |
| `sites.<name>.probe.port` | `443`, or `80` without TLS | The probe's port |
| `sites.<name>.probe.host` | required | The probe's `Host` header and TLS server name |
| `sites.<name>.probe.path` | `/` | The probe's path |
| `sites.<name>.probe.status` | `200` | The status a healthy site returns |
| `sites.<name>.probe.text` | none | Text a healthy response body must contain |
| `sites.<name>.probe.tls` | `true` | `false` probes plain HTTP |
| `sites.<name>.interval` | `1s` | Time between probes |
| `sites.<name>.timeout` | `800ms` | The probe's connect and response timeout each |
| `sites.<name>.fall` | `2` | Consecutive failed probes before a replica calls the site sick |
| `sites.<name>.rise` | `120` | Consecutive successful probes before a replica calls a sick site healthy again |

A site or group name is a DNS label of up to 32 characters. HAPTIC rejects a
configuration with one site, a group with one site, a duplicate address or
probe target, settings for a group no site names, or an unknown setting, and
names the setting to fix.

### Group sites by service

Put sites in one group when they're alternatives to each other: the sites of
one service, where clients of a withdrawn site go to another site of the same
group. Sites without `group` share the group `default`, so a configuration for
one service needs no groups. The fleet applies the withdrawal limit and the
abstention of a replica that calls every site sick to each group on its own.

Without groups, sites of unrelated services would affect each other. With two
login load balancers and three relay servers in one group, two withdrawn relay
servers would use up the default 50 % limit and block withdrawing a gray-failing
login load balancer. A replica that sees the relay sites sick would also count
toward abstaining for the login sites. Separate groups keep both decisions
within one service:

```yaml
controller:
  config:
    templatingSettings:
      extraContext:
        siteHealth:
          groups:
            relay:
              maxWithdrawnPercent: 34   # one of the three relay servers
          sites:
            login-a:
              group: login
              address: 203.0.113.10
              probe: {address: 198.51.100.5, host: login.example.com, path: /healthz}
            login-b:
              group: login
              address: 203.0.113.20
              probe: {address: 198.51.100.6, host: login.example.com, path: /healthz}
            relay-a:
              group: relay
              probe: {address: 198.51.100.15, port: 8080, host: relay.example.com, path: /healthz, tls: false}
            relay-b:
              group: relay
              probe: {address: 198.51.100.16, port: 8080, host: relay.example.com, path: /healthz, tls: false}
            relay-c:
              group: relay
              probe: {address: 198.51.100.17, port: 8080, host: relay.example.com, path: /healthz, tls: false}
```

Each group needs at least two sites, one to withdraw and one to serve. A
group of one site could only be withdrawn with nothing left to take its
clients, so HAPTIC rejects it.

## Give the verdict to your checker

### In band: the checker's own request through each site

Use this when the checker fetches one URL through each site's address, as a
per-address HTTP health check does. Mark the checker's request on the Ingress
that serves the checked host:

```yaml
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: vpn
  namespace: edge
  annotations:
    haproxy-haptic.org/site-health-check: "path=/healthz; user-agent=ExampleDNS"
spec:
  ingressClassName: haptic
  rules:
    - host: vpn.example.com
      http:
        paths:
          - path: /
            pathType: Prefix
            backend:
              service:
                name: vpn-portal
                port:
                  number: 443
```

A request for `/healthz` on `vpn.example.com`, with a `User-Agent` containing
`ExampleDNS` and a site's address as its destination, gets `503` while that site
is withdrawn, and the access-log field `denied_by` is `site_withdrawn`.
Otherwise the request takes its normal route, so the checker still sees your
application's answer. Leave out `user-agent` to match any checker. Admission
rejects the annotation while no site has an address.

### Out of band: one status URL per site

Use this when the checker probes a URL per pool member, or when another system
needs the verdict, for example a service deciding whether to keep accepting
sessions at its site. Each replica answers
`/.well-known/haptic/sites/<name>`:

- on the site-health port of every HAProxy pod, for consumers inside the
  cluster (allow them in with `haproxy.networkPolicy.extraIngress`),
- on every `statusHosts` host in the HTTP and HTTPS frontends.

It returns `200 serving` or `503 withdrawn`, and `404` for an unknown site.

### Sites without an address

Leave out a site's `address` when nothing checks it in band, for example when
the service at each site reads its own site's verdict. Such a site is probed,
voted on, and answered on `/.well-known/haptic/sites/<name>` and in the
[metrics](#monitor-it) like any other site. No request's destination matches it, so the `site-health-check`
annotation never answers `503` for it.

It still takes part in its group's decision. A replica that calls every site of
the group sick, this one included, abstains for the group, and the group's
withdrawal limit counts sites with and without an address alike. With two sites
that have an address and one that doesn't in one group, the default limit of
50 % allows one withdrawn site among the three. Give such sites their own
[group](#group-sites-by-service) when they belong to another service.

This example declares a UDP service that runs at two sites, as its own group.
While its site is withdrawn, the service stops accepting new sessions and asks
its clients to reconnect to another site. Each replica probes an HTTP health endpoint that the
service serves on a stable address at each site:

```yaml
controller:
  config:
    templatingSettings:
      extraContext:
        siteHealth:
          sites:
            relay-a:
              group: relay
              probe:
                address: 198.51.100.15  # the service's health endpoint at site A
                port: 8080
                host: relay.example.com
                path: /healthz
                tls: false
            relay-b:
              group: relay
              probe:
                address: 198.51.100.16
                port: 8080
                host: relay.example.com
                path: /healthz
                tls: false
```

The service at site A asks `/.well-known/haptic/sites/relay-a` on the
site-health port or a status host and treats `503` as withdrawn.

A probe covers only the path that its HTTP request takes to the health
endpoint. It doesn't cover a path the service's own traffic takes without
HTTP, such as a UDP port forward in front of the service: if that forward
fails while the health endpoint still answers, the site stays serving.

### Checker examples

Configure the checker to treat any status other than `200` as unhealthy, and
let the verdict decide. The checker's own threshold can stay at one failure:
the fleet already applied the hysteresis.

| Checker | Mode | Configuration |
|---------|------|---------------|
| A DNS service's per-address HTTP(S) health check, for example Amazon Route 53 health checks by IP address | In band | One check per site: the site's address, host `vpn.example.com`, path `/healthz`; set `site-health-check` to that path |
| PowerDNS Lua records with `ifurlup` | In band | `ifurlup('https://vpn.example.com/healthz', {'203.0.113.10', '203.0.113.20'})`; set `site-health-check` to `path=/healthz` |
| A global load balancing monitor that targets a URL per pool member, for example a load-balancing monitor with a per-origin host header | Out of band | Per pool member, `https://health.example.com/.well-known/haptic/sites/<name>` expecting `200` |

## How the fleet decides

1. **Probe.** Each replica probes each site. It calls a site sick after `fall`
   consecutive failed probes, and healthy again after `rise` consecutive
   successful ones.
2. **Vote.** Each replica serves its votes on the site-health port and checks
   the votes of every ready HAProxy pod that `peers` resolves to, so every
   replica counts the same votes.
   Only pods that serve the same sites in the same groups vote. A replica that
   calls every site of a group sick abstains for that group by voting all of its
   sites healthy, because it's more likely cut off itself than every site of a
   service at once.
3. **Decide.** A site is withdrawn when all of these hold:
    - at least two replicas vote,
    - fewer than half of the voters call the site healthy,
    - the sites of its group withdrawn this way are at most the group's
      `maxWithdrawnPercent` of the group's sites.

| Situation | Result |
|-----------|--------|
| A majority of voters calls one site sick | Withdrawn until a majority calls it healthy again |
| Only a minority calls a site sick | Nothing is withdrawn |
| The majority verdict exceeds a group's limit, for example 3 of 4 sites at the default 50 % | Nothing is withdrawn in that group; other groups decide on their own |
| Every site of a group fails for every replica, for example a regional incident | Every replica abstains for that group; nothing is withdrawn in it |
| Fewer than two voters: one replica, or replicas that can't reach each other | Nothing is withdrawn |

Every degraded case fails open: the checker then sees the application's answer,
as without site health.

**Why votes travel over HTTP health checks.** Each replica's votes are ordinary
servers in a backend, checked with HAProxy's native health checks, so the count
of replicas calling a site healthy is `nbsrv()` of that backend, evaluated per
request without a lookup service. HAProxy discovers the replicas through DNS, so
a scale event or rollout needs no new configuration. The count is rebuilt from the replicas' current
votes; a replica that restarts or disappears stops counting within two failed
checks. Stick tables replicated through `peers` would make each replica's
counter the shared state, which drifts, survives a replica that's gone, and
can't express a majority of the voters that are up now.

## Detection and recovery times

The defaults are an interval of `1s`, `fall 2`, `rise 120`, and a timeout of
`800ms` for the connection and for the response each. They aim to withdraw a
site with 20 to 40 % packet loss within two minutes end to end, and to keep it
withdrawn until it has been healthy for two minutes.

**One lost handshake packet fails a probe.** An HTTPS probe exchanges a TCP
handshake, a TLS handshake, the request, and the response. A lost packet of the TCP
handshake is resent only after TCP's initial retransmission timeout of 1 second, which the
`800ms` connect timeout doesn't wait for. At packet loss *p*, the two packets that open the
connection alone fail a probe with probability *f* = 1 − (1 − *p*)²: 36 % at *p* = 20 %, and
64 % at *p* = 40 %. That's what a client feels too: a lost handshake packet stalls
its connection for at least a second.

**Two consecutive failures.** `fall` counts consecutive failures. The expected
number of probes until *F* consecutive failures is (*f*^−*F* − 1) / (1 − *f*):

| Probe failure rate *f* | Probes until 2 consecutive failures | At a 1 s interval |
|------------------------|-------------------------------------|-------------------|
| 20 % | 30 | 30 s |
| 36 % (20 % packet loss) | 10.5 | 11 s |
| 64 % (40 % packet loss) | 4 | 4 s |

A majority of three replicas needs the second-fastest one, which is earlier
than the average replica. Add about 2 seconds for the votes, up to one checker
round, and the record's DNS TTL. With a 10-second checker round and a 60-second
TTL, clients stop resolving the site within about 1.5 to 2 minutes at a 20 %
probe failure rate, and sooner at higher loss.

**A long healthy streak to recover.** A sick site comes back only after 120
consecutive successful probes, 2 minutes at a 1-second interval. A gray-failing
site practically never gets there: at a 20 % failure rate, 120 successes in a
row happen with probability 0.8¹²⁰ ≈ 2 · 10⁻¹². After the site recovers, the
checker sees `200` after the rise time, about 2 seconds of votes, and one
checker round.

**Trade-offs.** A larger `fall` makes a false withdrawal of a healthy site rarer
and slows detection. With `fall 2`, a healthy site that fails 0.1 % of probes
reaches two consecutive failures on one replica about every 11 days, and a
withdrawal needs a majority of replicas to do so within the same rise window.
With `fall 3`, detection at a 20 % failure rate takes 155 probes instead of 30.
A short outage that every replica sees, for example a 3-second restart of a load
balancer, withdraws the site for the rise time while the other sites serve. A
shorter timeout fails slow but working probes; keep it well above your
application's response time on the probe path.

## Monitor it

The verdicts are exported through [HAProxy's metrics](monitoring.md) as the
active servers of these backends:

| Backend | `haproxy_backend_active_servers` |
|---------|----------------------------------|
| `site-health_probe_<site>` | `1` while this replica's probe calls the site healthy |
| `site-health_votes_<site>` | Voters that call the site healthy |
| `site-health_voters` | Replicas this replica counts as voters |
| `site-health_within-limit_<group>` | `1` while the group's withdrawals are allowed; `0` while its withdrawal limit holds them all back |

Sites a majority of the voters calls sick, per replica. Such a site is withdrawn
while its group's `site-health_within-limit_<group>` is `1`:

```promql
(
  2 * haproxy_backend_active_servers{proxy=~"site-health_votes_.*"}
    < on (instance) group_left ()
  haproxy_backend_active_servers{proxy="site-health_voters"}
)
and on (instance) haproxy_backend_active_servers{proxy="site-health_voters"} >= 2
```

A group's withdrawal limit holds every withdrawal in it back:

```promql
haproxy_backend_active_servers{proxy=~"site-health_within-limit_.*"} == 0
```

A replica abstains for the group `relay` because its probes call every site of
that group sick:

```promql
sum by (instance) (haproxy_backend_active_servers{proxy=~"site-health_probe_relay-.*"}) == 0
```

The last query relies on the sites' names sharing a prefix; adjust the
`proxy` pattern to the names of your group's sites.

Fewer than two voters, so nothing can be withdrawn:

```promql
haproxy_backend_active_servers{proxy="site-health_voters"} < 2
```

## Troubleshooting

- **A site is always withdrawn.** Check its `site-health_probe_<site>` state on
  each replica and the reason in the HAProxy log (`Server ... is DOWN, reason:
  ...`). A wrong probe address, a NetworkPolicy without egress to it, or a
  certificate that doesn't match `probe.host` fails every probe.
- **Nothing is ever withdrawn.** Check that `site-health_voters` is at least 2
  on every replica; if it isn't, the replicas can't reach each other on the
  site-health port. For in-band checks, check that the checker's request reaches
  a PROXY-protocol port with the site's address as destination: the access log's
  `destination_ip` field shows the address HAProxy saw.
- **A site returns briefly after a HAProxy reload.** A reload starts every probe
  as healthy, so a sick site is withdrawn again after its next failed probe.
  HAPTIC applies most changes without a reload.
