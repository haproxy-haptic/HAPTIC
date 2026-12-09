{{/*
Validate chart values whose authoritative owner is the controller workload or
the managed HAProxy fleet. In particular, reject historical duplicate paths:
keeping two writable values for one runtime setting lets manifests render while
the process listens somewhere else.
*/}}
{{- define "haptic.controller.validateValues" -}}
{{- $controller := .Values.controller -}}
{{- $movedRootValues := dict
      "replicaCount" "controller.replicaCount"
      "image" "controller.image"
      "deploymentAnnotations" "controller.deploymentAnnotations"
      "updateStrategy" "controller.updateStrategy"
      "minReadySeconds" "controller.minReadySeconds"
      "revisionHistoryLimit" "controller.revisionHistoryLimit"
      "serviceAccount" "controller.serviceAccount"
      "rbac" "controller.rbac"
      "service" "controller.service"
      "securityContext" "controller.securityContext"
      "resources" "controller.resources"
      "extraEnv" "controller.extraEnv"
      "extraVolumes" "controller.extraVolumes"
      "extraVolumeMounts" "controller.extraVolumeMounts"
      "initContainers" "controller.initContainers"
      "sidecars" "controller.sidecars"
      "lifecycle" "controller.lifecycle"
      "livenessProbe" "controller.livenessProbe"
      "readinessProbe" "controller.readinessProbe"
      "startupProbe" "controller.startupProbe"
      "autoscaling" "controller.autoscaling"
      "podDisruptionBudget" "controller.podDisruptionBudget"
      "monitoring" "controller.monitoring"
      "networkPolicy" "controller.networkPolicy"
      "webhook" "controller.webhook" -}}
{{- range $old, $new := $movedRootValues -}}
  {{- if hasKey $.Values $old -}}{{- fail (printf "%s moved to %s so every workload setting has an explicit component owner." $old $new) -}}{{- end -}}
{{- end -}}
{{- if hasKey $controller "crdName" -}}{{- fail "controller.crdName was renamed to controller.configName because it names a HAProxyTemplateConfig object, not a CRD." -}}{{- end -}}
{{- if hasKey $controller "debugPort" -}}{{- fail "controller.debugPort was removed; controller.ports.healthz is now the single source of truth for the /healthz and /debug listener." -}}{{- end -}}
{{- if hasKey $controller "statusPatches" -}}{{- fail "controller.statusPatches moved to controller.config.templatingSettings.extraContext.statusPatches because status writes are template-library behavior." -}}{{- end -}}
{{- if hasKey $controller "apiGateway" -}}{{- fail "controller.apiGateway moved to controller.config.templatingSettings.extraContext.apiGateway because request-schema validation is template-library behavior; body limits live under extraContext.requestBodyInspection.haproxyBuffer." -}}{{- end -}}

{{- if or (gt (len $controller.configName) 253) (not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$" $controller.configName)) -}}
  {{- fail "controller.configName must be a valid non-empty Kubernetes DNS subdomain no longer than 253 characters." -}}
{{- end -}}

{{- $ports := $controller.ports | default dict -}}
{{- $seenPorts := dict -}}
{{- range $field := list "healthz" "metrics" "webhook" -}}
  {{- $raw := index $ports $field | toString -}}
  {{- if not (regexMatch "^[0-9]+$" $raw) -}}{{- fail (printf "controller.ports.%s must be an integer between %d and 65535." $field (ternary 0 1 (eq $field "metrics"))) -}}{{- end -}}
  {{- $port := int $raw -}}
  {{- $minimum := ternary 0 1 (eq $field "metrics") -}}
  {{- if or (lt $port $minimum) (gt $port 65535) -}}{{- fail (printf "controller.ports.%s must be between %d and 65535." $field $minimum) -}}{{- end -}}
  {{- if gt $port 0 -}}
    {{- $portKey := toString $port -}}
    {{- if hasKey $seenPorts $portKey -}}{{- fail (printf "controller.ports.%s duplicates controller.ports.%s (%d); controller listeners must use distinct ports." $field (index $seenPorts $portKey) $port) -}}{{- end -}}
    {{- $_ := set $seenPorts $portKey $field -}}
  {{- end -}}
{{- end -}}
{{- if and (eq (int $ports.metrics) 0) (or $controller.monitoring.serviceMonitor.enabled $controller.monitoring.podMonitor.enabled $controller.monitoring.prometheusRule.enabled) -}}
  {{- fail "controller.ports.metrics=0 cannot be combined with ServiceMonitor, PodMonitor, or PrometheusRule monitoring; enable the metrics listener or disable those resources." -}}
{{- end -}}
{{- if and (eq (int $ports.metrics) 0) $controller.networkPolicy.enabled $controller.networkPolicy.ingress.monitoring.enabled -}}
  {{- fail "controller.ports.metrics=0 cannot be combined with controller.networkPolicy.ingress.monitoring.enabled; the monitoring ingress rule would reference port 0, which Kubernetes rejects." -}}
{{- end -}}

{{- $config := $controller.config | default dict -}}
{{- $runtimeController := $config.controller | default dict -}}
{{- if hasKey $runtimeController "healthzPort" -}}{{- fail "controller.config.controller.healthzPort was a no-op and has been removed; use controller.ports.healthz." -}}{{- end -}}
{{- if hasKey $runtimeController "metricsPort" -}}{{- fail "controller.config.controller.metricsPort was a no-op and has been removed; use controller.ports.metrics." -}}{{- end -}}

{{- $dataplane := $config.dataplane | default dict -}}
{{- if hasKey $dataplane "port" -}}{{- fail "controller.config.dataplane.port was removed; haproxy.ports.dataplane is now the single source of truth for both the agent listener and the controller connection." -}}{{- end -}}
{{- if hasKey $config "routing" -}}{{- fail "controller.config.routing moved to controller.config.templatingSettings.extraContext.routing because it controls template-library behavior; use extraContext.routing.regexMatchOrder." -}}{{- end -}}

{{- $extraContext := dig "templatingSettings" "extraContext" dict $config -}}
{{- range $legacy := list "debug" "statusPatchesDisabled" "password_hash_validation_regex" "password_hash_validation_error_message" "hstsEnabled" "hstsMaxAge" "hstsIncludeSubdomains" "hstsPreload" -}}
  {{- if hasKey $extraContext $legacy -}}{{- fail (printf "controller.config.templatingSettings.extraContext.%s uses a removed flat value; use the structured diagnostics, statusPatches, annotationCompatibility, or tls tree documented in the chart values reference." $legacy) -}}{{- end -}}
{{- end -}}
{{- range $legacy, $current := dict "timeout_connect" "timeoutConnect" "timeout_client" "timeoutClient" "timeout_server" "timeoutServer" "timeout_http_request" "timeoutHttpRequest" "timeout_http_keep_alive" "timeoutHttpKeepAlive" "ssl_redirect_default" "sslRedirectDefault" "hapticHstsMaxAge" "tls.hsts.maxAge" -}}
  {{- if hasKey $extraContext $legacy -}}{{- fail (printf "controller.config.templatingSettings.extraContext.%s was renamed in 0.3.0 and no longer has any effect. Rename it to %s." $legacy $current) -}}{{- end -}}
{{- end -}}
{{- if and (hasKey $extraContext "sslRedirectDefault") (not (kindIs "bool" $extraContext.sslRedirectDefault)) -}}{{- fail (printf "controller.config.templatingSettings.extraContext.sslRedirectDefault is %q, not a boolean, so it would never enable the redirect. Set it to true or false without quotes." (toString $extraContext.sslRedirectDefault)) -}}{{- end -}}
{{- range $reserved := list "cache" "rateLimit" "spoaHub" "controllerName" "gatewayClassResource" "haproxyVersion" "controllerNamespace" "annotationLibraries" -}}
  {{- if hasKey $extraContext $reserved -}}{{- fail (printf "controller.config.templatingSettings.extraContext.%s is chart-managed; configure its component-owned Helm value instead of overriding the generated runtime context." $reserved) -}}{{- end -}}
{{- end -}}


{{- /* Prometheus exporter query defaults. values.schema.json checks the
       structure; base.yaml's util-prometheus-exporter-query repeats these
       checks for the CR path. */ -}}
{{- $pe := $extraContext.prometheusExporter | default dict -}}
{{- $peEx := $pe.excludeMetrics | default dict -}}
{{- range $name := (keys $peEx | sortAlpha) -}}
  {{- $ex := get $peEx $name -}}
  {{- if hasKey $ex "pattern" -}}{{- fail (printf "controller.config.templatingSettings.extraContext.prometheusExporter.excludeMetrics.%s has a `pattern`. HAProxy's exporter filters by exact name only, so list the families instead." $name) -}}{{- end -}}
  {{- /* Required, not defaulted: an entry that forgets it would sit inert. */ -}}
  {{- if not (hasKey $ex "enabled") -}}{{- fail (printf "controller.config.templatingSettings.extraContext.prometheusExporter.excludeMetrics.%s has no `enabled`. It is required, so that an entry cannot sit inert and silently exclude nothing — set `enabled: false` to keep it and turn it off." $name) -}}{{- end -}}
  {{- if and (hasKey $ex "requires") (not (regexMatch "^[A-Za-z_][A-Za-z0-9_]*(\\.[A-Za-z_][A-Za-z0-9_]*)*$" ($ex.requires | toString))) -}}{{- fail (printf "controller.config.templatingSettings.extraContext.prometheusExporter.excludeMetrics.%s.requires must be a dotted extraContext path such as `vector.requestMetrics.enabled`, got %q." $name $ex.requires) -}}{{- end -}}
  {{- if not $ex.enabled -}}{{- continue -}}{{- end -}}
  {{- if eq (len ($ex.families | default list)) 0 -}}{{- fail (printf "controller.config.templatingSettings.extraContext.prometheusExporter.excludeMetrics.%s is enabled but lists no `families`." $name) -}}{{- end -}}
  {{- /* HAProxy IGNORES an unknown name silently, and set-query takes a log-format
         string, so anything but a bare name is refused. */ -}}
  {{- range $fam := $ex.families -}}
    {{- if not (regexMatch "^[a-zA-Z_][a-zA-Z0-9_]*$" ($fam | toString)) -}}{{- fail (printf "controller.config.templatingSettings.extraContext.prometheusExporter.excludeMetrics.%s.families entry %q is not a bare metric name. It becomes HAProxy's `metrics=-<name>` scrape parameter, where anything else is ignored silently or corrupts the query." $name ($fam | toString)) -}}{{- end -}}
  {{- end -}}
{{- end -}}

{{- /* Access log. The same checks exist Scriggo-side in base.yaml's
       util-log-format-http, because the HAProxyTemplateConfig CR is a
       first-class API that bypasses Helm entirely. */ -}}
{{- $accessLog := $extraContext.accessLog | default dict -}}
{{- /* Log targets. values.schema.json checks structure and enums;
       base.yaml's util-access-log-targets repeats them for the CR path. */ -}}
{{- /* Keyed by target name, not a list: Helm replaces a list wholesale, so an
       operator adding one target would drop every target the chart ships. */ -}}
{{- $logTargets := $accessLog.targets | default dict -}}
{{- /* An ABSENT key takes the chart default; an explicitly EMPTY map would fall
       back to stdout, the one destination this knob exists to move records off.
       Only Helm can see this: an empty map merged over a non-empty one is a
       no-op, so the render-side guard never observes it. */ -}}
{{- if and (hasKey $accessLog "targets") (eq (len $logTargets) 0) -}}{{- fail "controller.config.templatingSettings.extraContext.accessLog.targets is empty. Name at least one target — use {stdout: {address: stdout}} for the chart default; an empty map would silently fall back to stdout, which is what this setting exists to move the access log away from." -}}{{- end -}}
{{- /* The level is a MAX severity filter and access records are emitted at info,
       so notice and above silently drop every record while haproxy -c returns 0. */ -}}
{{- $logLevels := list "info" "debug" -}}
{{- /* Ring names this chart will emit. A `log ring@<name>` with no such ring
       passes haproxy -c and then makes HAProxy refuse to start, so an address may
       only reference a ring declared here. */ -}}
{{- $declaredRings := dict -}}
{{- $seenLogLines := dict -}}
{{- range $tname := (keys $logTargets | sortAlpha) -}}
  {{- $target := get $logTargets $tname -}}
  {{- if kindIs "map" $target -}}
    {{- $r := $target.ring | default dict -}}
    {{- if and (kindIs "map" $r) (gt (len $r) 0) -}}
      {{- $ringName := $r.name | default "accesslog" | toString -}}
      {{- if hasKey $declaredRings $ringName -}}{{- fail (printf "controller.config.templatingSettings.extraContext.accessLog.targets.%s.ring.name %q is declared by an earlier target. Two ring sections cannot share a name." $tname $ringName) -}}{{- end -}}
      {{- $_ := set $declaredRings $ringName true -}}
    {{- end -}}
  {{- end -}}
{{- end -}}
{{- range $tname := (keys $logTargets | sortAlpha) -}}
  {{- $target := get $logTargets $tname -}}
  {{- $addr := $target.address | default "" -}}
  {{- if and (hasKey $target "level") (not (has $target.level $logLevels)) -}}{{- fail (printf "controller.config.templatingSettings.extraContext.accessLog.targets.%s.level %q is invalid. Valid: %s. The level is a maximum-severity filter and access records are emitted at info, so a stricter level silently drops every one of them." $tname (toString $target.level) (join ", " $logLevels)) -}}{{- end -}}
  {{- $ring := $target.ring | default dict -}}
  {{- if and (ne $addr "") (gt (len $ring) 0) -}}{{- fail (printf "controller.config.templatingSettings.extraContext.accessLog.targets.%s sets both address and ring. A ring target logs to ring@<name>, so set one or the other." $tname) -}}{{- end -}}
  {{- if and (eq $addr "") (eq (len $ring) 0) -}}{{- fail (printf "controller.config.templatingSettings.extraContext.accessLog.targets.%s needs an address (stdout, stderr, fd@<n>, <host>:<port>, /path/to.sock or ring@<name>) or a ring." $tname) -}}{{- end -}}
  {{- if and (ne $addr "") (not (regexMatch "^(stdout|stderr|fd@[0-9]+|ring@[A-Za-z_][A-Za-z0-9_-]{0,63}|/[^[:space:]]+|\\[[0-9A-Fa-f:]+\\]:[0-9]{1,5}|[0-9A-Za-z._-]+:[0-9]{1,5})$" $addr)) -}}{{- fail (printf "controller.config.templatingSettings.extraContext.accessLog.targets.%s.address %q is not a valid HAProxy log target." $tname $addr) -}}{{- end -}}
  {{- /* A 5-digit shape match is not enough: HAProxy hard-ALERTs above 65535, so
         the value would pass here and take down the controller's config load. */ -}}
  {{- /* Skip an absolute path: it is a UNIX socket, and a colon is a legal
         filename character, so trailing digits there are part of the name. */ -}}
  {{- $addrPort := "" -}}
  {{- if not (hasPrefix "/" $addr) -}}{{- $addrPort = regexFind ":[0-9]{1,5}$" $addr -}}{{- end -}}
  {{- if $addrPort -}}
    {{- $p := trimPrefix ":" $addrPort | int -}}
    {{- if or (lt $p 1) (gt $p 65535) -}}{{- fail (printf "controller.config.templatingSettings.extraContext.accessLog.targets.%s.address %q has port %d, outside 1-65535. A port above 65535 is rejected by HAProxy at config parse; port 0 is accepted there but no record can ever be delivered to it." $tname $addr $p) -}}{{- end -}}
  {{- end -}}
  {{- if hasPrefix "ring@" $addr -}}
    {{- if not (hasKey $declaredRings (trimPrefix "ring@" $addr)) -}}{{- fail (printf "controller.config.templatingSettings.extraContext.accessLog.targets.%s.address %q points at a ring no target declares. HAProxy accepts this at config check and then refuses to start, so it is rejected here. Declare the ring on the target with a ring: block." $tname $addr) -}}{{- end -}}
  {{- end -}}
  {{- if gt (len $ring) 0 -}}
    {{- $ringName := $ring.name | default "accesslog" -}}
    {{- if not (regexMatch "^[A-Za-z_][A-Za-z0-9_-]{0,63}$" $ringName) -}}{{- fail (printf "controller.config.templatingSettings.extraContext.accessLog.targets.%s.ring.name %q names an HAProxy section and must match ^[A-Za-z_][A-Za-z0-9_-]{0,63}$." $tname $ringName) -}}{{- end -}}
    {{- $ringAddr := $ring.address | default "" -}}
    {{- if not (regexMatch "^(\\[[0-9A-Fa-f:]+\\]:[0-9]{1,5}|[0-9A-Za-z._-]+:[0-9]{1,5})$" $ringAddr) -}}{{- fail (printf "controller.config.templatingSettings.extraContext.accessLog.targets.%s.ring.address %q must be <host>:<port> or [<ipv6>]:<port>. For a UNIX socket collector use a plain-path address target; HAProxy 3.4 rejects a UNIX ring server while 3.0 accepts it." $tname $ringAddr) -}}{{- end -}}
    {{- $ringPort := regexFind ":[0-9]{1,5}$" $ringAddr -}}
    {{- if $ringPort -}}
      {{- $rp := trimPrefix ":" $ringPort | int -}}
      {{- if or (lt $rp 1) (gt $rp 65535) -}}{{- fail (printf "controller.config.templatingSettings.extraContext.accessLog.targets.%s.ring.address %q has port %d, outside 1-65535. A port above 65535 is rejected by HAProxy at config parse; port 0 is accepted there but no record can ever be delivered to it." $tname $ringAddr $rp) -}}{{- end -}}
    {{- end -}}
    {{- $ringSize := dig "size" 65536 $ring | toString -}}
    {{- if not (regexMatch "^[0-9]{4,9}$" $ringSize) -}}{{- fail (printf "controller.config.templatingSettings.extraContext.accessLog.targets.%s.ring.size must be an integer between 4096 and 134217728." $tname) -}}{{- end -}}
    {{- if or (lt (int $ringSize) 4096) (gt (int $ringSize) 134217728) -}}{{- fail (printf "controller.config.templatingSettings.extraContext.accessLog.targets.%s.ring.size must be an integer between 4096 and 134217728." $tname) -}}{{- end -}}
    {{- /* The ring carries `maxlen <maxLineBytes>` and HAProxy caps that at the
           buffer minus a ~197-byte header, emitting only a [WARNING] and then
           truncating every longer record into invalid JSON. Same on 3.0 and 3.4. */ -}}
    {{- $rawMaxLine := dig "maxLineBytes" 16384 $accessLog | toString -}}
    {{- if regexMatch "^[0-9]{1,5}$" $rawMaxLine -}}
      {{- if lt (int $ringSize) (add (int $rawMaxLine) 256) -}}{{- fail (printf "controller.config.templatingSettings.extraContext.accessLog.targets.%s.ring.size is %s, too small for accessLog.maxLineBytes %s. HAProxy would cap the ring's maxlen to the buffer minus its header and truncate every longer record into invalid JSON, warning but not failing. Give the ring at least %d bytes." $tname $ringSize $rawMaxLine (add (int $rawMaxLine) 256)) -}}{{- end -}}
    {{- end -}}
    {{- range $tk := list "connectTimeout" "serverTimeout" -}}
      {{- if and (hasKey $ring $tk) (not (regexMatch "^[0-9]+(us|ms|s|m|h|d)?$" (toString (get $ring $tk)))) -}}{{- fail (printf "controller.config.templatingSettings.extraContext.accessLog.targets.%s.ring.%s must be an HAProxy duration such as 5s or 500ms." $tname $tk) -}}{{- end -}}
    {{- end -}}
    {{- $ringOpts := $ring.serverOptions | default "" -}}
    {{- if regexMatch "[[:cntrl:]#]" (toString $ringOpts) -}}{{- fail (printf "controller.config.templatingSettings.extraContext.accessLog.targets.%s.ring.serverOptions is appended verbatim to the ring's server line and must not contain control characters or '#' (config-injection guard)." $tname) -}}{{- end -}}
  {{- end -}}
  {{- /* Each target renders one `log` line and HAProxy sends every record down all
         of them, so two identical lines log each request twice — accepted by
         haproxy -c, silent at runtime. Targets differing in any field are real
         fan-out and stay allowed. */ -}}
  {{- $effAddr := $addr -}}
  {{- if gt (len $ring) 0 -}}{{- $effAddr = printf "ring@%s" ($ring.name | default "accesslog" | toString) -}}{{- end -}}
  {{- $defaultFormat := ternary "raw" "rfc5424" (or (eq $effAddr "stdout") (eq $effAddr "stderr")) -}}
  {{- $lineKey := printf "%s %s %s %s" $effAddr ($target.format | default $defaultFormat | toString) ($target.facility | default "local0" | toString) ($target.level | default "info" | toString) -}}
  {{- if hasKey $seenLogLines $lineKey -}}{{- fail (printf "controller.config.templatingSettings.extraContext.accessLog.targets.%s renders the same log line as an earlier target (%q), so every request would be logged twice. Drop the duplicate, or make the targets differ (a different format, facility, or level)." $tname $lineKey) -}}{{- end -}}
  {{- $_ := set $seenLogLines $lineKey true -}}
{{- end -}}
{{- $maxLineBytes := dig "maxLineBytes" 16384 $accessLog | toString -}}
{{- /* Cap the digit count before `int`: Sprig's cast silently returns 0 on an
       int64 overflow, so a 30-digit value would reach the range check as 0 and be
       rejected only by accident. Five digits covers the 65535 upper bound. */ -}}
{{- if not (regexMatch "^[0-9]{1,5}$" $maxLineBytes) -}}{{- fail "controller.config.templatingSettings.extraContext.accessLog.maxLineBytes must be an integer between 1024 and 65535." -}}{{- end -}}
{{- if or (lt (int $maxLineBytes) 1024) (gt (int $maxLineBytes) 65535) -}}{{- fail "controller.config.templatingSettings.extraContext.accessLog.maxLineBytes must be an integer between 1024 and 65535." -}}{{- end -}}
{{- $logFields := $accessLog.fields | default dict -}}
{{- range $fieldName, $fieldExpr := $logFields -}}
  {{- if not (regexMatch "^[A-Za-z_][A-Za-z0-9_]{0,39}$" $fieldName) -}}{{- fail (printf "controller.config.templatingSettings.extraContext.accessLog.fields contains invalid field name %q. A JSON field name must match ^[A-Za-z_][A-Za-z0-9_]{0,39}$." $fieldName) -}}{{- end -}}
  {{- if or (not (kindIs "string" $fieldExpr)) (eq $fieldExpr "") -}}{{- fail (printf "controller.config.templatingSettings.extraContext.accessLog.fields[%q] must be a non-empty string holding one HAProxy sample expression, e.g. req.hdr(X-Tenant) or str(prod-eu)." $fieldName) -}}{{- end -}}
  {{- if regexMatch "[[:space:][:cntrl:]\"\\\\#]" $fieldExpr -}}{{- fail (printf "controller.config.templatingSettings.extraContext.accessLog.fields[%q] value %q must not contain whitespace, '#', '\"' or a backslash (config-injection guard). For a constant label use str(<value>) with no spaces." $fieldName $fieldExpr) -}}{{- end -}}
{{- end -}}


{{- $compat := $extraContext.annotationCompatibility | default dict -}}
{{- $basicAuth := $compat.basicAuth | default dict -}}
{{- $hashValidation := $basicAuth.passwordHashValidation | default dict -}}
{{- if or (not (kindIs "string" $hashValidation.regex)) (eq $hashValidation.regex "") -}}{{- fail "controller.config.templatingSettings.extraContext.annotationCompatibility.basicAuth.passwordHashValidation.regex must be a non-empty string." -}}{{- end -}}
{{- if or (not (kindIs "string" $hashValidation.errorMessage)) (eq $hashValidation.errorMessage "") -}}{{- fail "controller.config.templatingSettings.extraContext.annotationCompatibility.basicAuth.passwordHashValidation.errorMessage must be a non-empty string." -}}{{- end -}}

{{- $tls := $extraContext.tls | default dict -}}
{{- if hasKey $tls "defaultCertificate" -}}{{- fail "controller.config.templatingSettings.extraContext.tls.defaultCertificate is chart-managed; use the top-level defaultSSLCertificate values." -}}{{- end -}}

{{- $portEnvOwner := dict "DEBUG_PORT" "healthz" "METRICS_PORT" "metrics" "WEBHOOK_PORT" "webhook" -}}
{{- range $entry := $controller.extraEnv | default list -}}
  {{- if and (kindIs "map" $entry) (hasKey $portEnvOwner (toString $entry.name)) -}}
    {{- fail (printf "controller.extraEnv must not override %s; use controller.ports.%s so the process listener, container port, Service, probes, and NetworkPolicy stay aligned." $entry.name (index $portEnvOwner (toString $entry.name))) -}}
  {{- end -}}
{{- end -}}
{{- end -}}

{{- define "haptic.haproxy.validateValues" -}}
{{- /* The Dataplane API sidecar became the HAPTIC agent container. Every key
       that configured the sidecar is named here with its replacement, so an
       upgrade fails loudly instead of silently ignoring the old setting. */ -}}
{{- $hapDataplane := .Values.haproxy.dataplane | default dict -}}
{{- $movedDataplaneKeys := dict
      "logLevel" "haproxy.agent.logLevel"
      "extraEnv" "haproxy.agent.extraEnv"
      "service" "haproxy.agent.service"
      "resources" "haproxy.agent.resources" -}}
{{- $removedDataplaneKeys := dict
      "validateConfig" "the controller validates every config before it sends it, and the agent re-validates through HAProxy itself"
      "debugSocketPath" "the agent reports its state at GET /v1/state and exports Prometheus metrics on haproxy.ports.agentMetrics"
      "aclFormat" "the agent logs JSON on stdout; set haproxy.agent.logLevel instead" -}}
{{- range $old, $new := $movedDataplaneKeys -}}
  {{- if hasKey $hapDataplane $old -}}
    {{- fail (printf "haproxy.dataplane.%s moved to %s: the Dataplane API sidecar is now the HAPTIC agent container." $old $new) -}}
  {{- end -}}
{{- end -}}
{{- range $old, $why := $removedDataplaneKeys -}}
  {{- if hasKey $hapDataplane $old -}}
    {{- fail (printf "haproxy.dataplane.%s was removed with the Dataplane API sidecar: %s. Delete the key." $old $why) -}}
  {{- end -}}
{{- end -}}
{{- range $leftover := keys $hapDataplane -}}
  {{- fail (printf "haproxy.dataplane.%s is unknown: the Dataplane API sidecar is now the HAPTIC agent container, configured under haproxy.agent." $leftover) -}}
{{- end -}}
{{- if hasKey .Values.haproxy "dataplaneBin" -}}
  {{- fail "haproxy.dataplaneBin was removed: the agent runs from the HAPTIC controller image (controller.image), not from a binary in the HAProxy image. Delete the key." -}}
{{- end -}}
{{- include "haptic.agentTLS.validate" . -}}
{{- if .Values.haproxy.enabled -}}
  {{- /* Only the bundled fleet turns these into agent flags, and the agent
         exits at startup above its 60s ceiling. */ -}}
  {{- $dataplaneConfig := dig "config" "dataplane" dict .Values.controller -}}
  {{- range $field := list "minDeploymentInterval" "reloadVerificationTimeout" -}}
    {{- $raw := index $dataplaneConfig $field | default "" | toString -}}
    {{- if ne $raw "" -}}
      {{- $seconds := -1.0 -}}
      {{- if eq $raw "0" -}}
        {{- $seconds = 0.0 -}}
      {{- else if regexMatch "^[0-9]+(\\.[0-9]+)?ms$" $raw -}}
        {{- $seconds = divf (trimSuffix "ms" $raw | float64) 1000.0 -}}
      {{- else if regexMatch "^[0-9]+(\\.[0-9]+)?s$" $raw -}}
        {{- $seconds = trimSuffix "s" $raw | float64 -}}
      {{- else if regexMatch "^[0-9]+(\\.[0-9]+)?m$" $raw -}}
        {{- $seconds = mulf (trimSuffix "m" $raw | float64) 60.0 -}}
      {{- end -}}
      {{- if or (lt $seconds 0.0) (gt $seconds 60.0) -}}
        {{- fail (printf "controller.config.dataplane.%s is %q; the chart passes it to the agent, which accepts a Go duration of at most 60s and exits at startup on anything else. Set a value between 0 and 60s, for example 5s." $field $raw) -}}
      {{- end -}}
    {{- end -}}
  {{- end -}}
{{- end -}}
{{- $haproxy := .Values.haproxy -}}
{{- $enterprise := $haproxy.enterprise | default dict -}}
{{- if hasKey $enterprise "version" -}}{{- fail "haproxy.enterprise.version was removed; haproxyVersion now selects the image series and derived Enterprise binary path together." -}}{{- end -}}

{{- $ports := $haproxy.ports | default dict -}}
{{- $seenPorts := dict -}}
{{- range $field := list "http" "https" "stats" "dataplane" "agentMetrics" -}}
  {{- $raw := index $ports $field | toString -}}
  {{- if not (regexMatch "^[0-9]+$" $raw) -}}{{- fail (printf "haproxy.ports.%s must be an integer between 1 and 65535." $field) -}}{{- end -}}
  {{- $port := int $raw -}}
  {{- if or (lt $port 1) (gt $port 65535) -}}{{- fail (printf "haproxy.ports.%s must be between 1 and 65535." $field) -}}{{- end -}}
  {{- $portKey := toString $port -}}
  {{- if hasKey $seenPorts $portKey -}}{{- fail (printf "haproxy.ports.%s duplicates haproxy.ports.%s (%d); HAProxy pod listeners must use distinct ports." $field (index $seenPorts $portKey) $port) -}}{{- end -}}
  {{- $_ := set $seenPorts $portKey $field -}}
{{- end -}}

{{- if and $enterprise.enabled (eq (trim (toString $haproxy.image.tag)) "") -}}
  {{- $pin := index .Values.haproxyEnterprisePatchVersions .Values.haproxyVersion | default "" -}}
  {{- if eq (trim (toString $pin)) "" -}}{{- fail (printf "haproxy.enterprise.enabled=true has no tested image pin for haproxyVersion %q; select a supported series or set haproxy.image.tag explicitly." .Values.haproxyVersion) -}}{{- end -}}
{{- end -}}
{{- end -}}

{{/*
Normalized PROXY-protocol bind settings as YAML: {enabled, httpPort, httpsPort}.

Single source for the port numbers so the HAProxy binds (rendered from
extraContext by base.yaml / ssl.yaml), the Service ports, the container ports
and the NetworkPolicy cannot drift apart. Field validation lives in
haproxytemplateconfig.yaml, which fails the install on a bad value.

Usage: {{- $pp := include "haptic.proxyProtocol" . | fromYaml }}
*/}}
{{- define "haptic.proxyProtocol" -}}
{{- $configured := dig "config" "templatingSettings" "extraContext" "proxyProtocol" dict .Values.controller -}}
{{- if not (kindIs "map" $configured) -}}{{- $configured = dict -}}{{- end -}}
{{- merge (deepCopy $configured) (dict "enabled" false "httpPort" 8081 "httpsPort" 8444) | toYaml -}}
{{- end -}}

{{/*
The port each HAProxy replica serves its site-health votes on, for the bind
rendered from extraContext and the NetworkPolicy.

Usage: {{- $siteHealthPort := include "haptic.siteHealthPort" . | int }}
*/}}
{{- define "haptic.siteHealthPort" -}}
{{- $configured := dig "config" "templatingSettings" "extraContext" "siteHealth" dict .Values.controller -}}
{{- if not (kindIs "map" $configured) -}}{{- $configured = dict -}}{{- end -}}
{{- dig "port" 8405 $configured -}}
{{- end -}}

{{/*
The headless Service that resolves to the ready HAProxy pods, for the
site-health votes, and its DNS name.
*/}}
{{- define "haptic.siteHealthServiceName" -}}
{{- printf "%s-site-health" (include "haptic.haproxyFullname" .) | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "haptic.siteHealthPeers" -}}
{{- printf "%s.%s.svc.cluster.local" (include "haptic.siteHealthServiceName" .) .Release.Namespace -}}
{{- end -}}

{{/*
Normalized HTTP/3 settings as YAML: {enabled, altSvc: {port, maxAge}}. One
source for the QUIC switch so the Service port, container port and
NetworkPolicy cannot drift apart.

Usage: {{- $http3 := include "haptic.http3" . | fromYaml }}
*/}}
{{- define "haptic.http3" -}}
{{- $configured := dig "config" "templatingSettings" "extraContext" "http3" dict .Values.controller -}}
{{- if not (kindIs "map" $configured) -}}{{- $configured = dict -}}{{- end -}}
{{- $altSvc := dig "altSvc" dict $configured -}}
{{- if not (kindIs "map" $altSvc) -}}{{- $altSvc = dict -}}{{- end -}}
{{- /* hasKey, not merge: merge treats an explicit false or 0 as unset. */ -}}
{{- dict
    "enabled" (ternary $configured.enabled true (hasKey $configured "enabled"))
    "altSvc" (dict
      "port" (ternary $altSvc.port 0 (hasKey $altSvc "port"))
      "maxAge" (ternary $altSvc.maxAge 86400 (hasKey $altSvc "maxAge")))
  | toYaml -}}
{{- end -}}
