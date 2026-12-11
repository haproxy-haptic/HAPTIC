{{- define "haptic.manifest.NOTES" -}}
{{- $controller := .Values.controller }}
{{- $metricsPort := $controller.ports.metrics }}
{{- $debugPort := $controller.ports.healthz }}
{{- $le := $controller.config.controller.leaderElection }}
{{- $replicaCount := $controller.replicaCount | int }}
{{- $name := include "haptic.name" . }}
{{- $ns := .Release.Namespace }}
HAPTIC (HAProxy Template Ingress Controller) has been installed!

Controller Status:
  kubectl get pods -l app.kubernetes.io/name={{ $name }},app.kubernetes.io/component=controller -n {{ $ns }}

{{- if and $le.enabled (gt $replicaCount 1) }}

High Availability ({{ $replicaCount }} replicas):
  ✓ Leader election is enabled
  Only the leader replica deploys configs to HAProxy
  All replicas watch resources and remain ready for failover

  Check current leader:
    kubectl get lease {{ $le.leaseName | default (include "haptic.fullname" .) }} -n {{ $ns }} -o jsonpath='{.spec.holderIdentity}'

  View leadership metrics:
    kubectl port-forward -n {{ $ns }} deployment/{{ include "haptic.controllerFullname" . }} {{ $metricsPort }}:{{ $metricsPort }}
    curl http://localhost:{{ $metricsPort }}/metrics | grep leader_election_is_leader
{{- else if eq $replicaCount 1 }}

Single Replica Mode:
  Running with 1 replica (leader election disabled)
  For high availability, scale to 2+ replicas:
    helm upgrade {{ .Release.Name }} charts/haptic --reuse-values --set replicaCount=2
{{- end }}

View Logs:
  kubectl logs -f -l app.kubernetes.io/name={{ $name }},app.kubernetes.io/component=controller -n {{ $ns }}

Configuration:
  HAProxyTemplateConfig: {{ $controller.configName }}
  Credentials Secret: {{ include "haptic.dataplane.credentialsSecretName" . }}
{{- if not .Values.credentials.dataplane.password }}

  ⚠ Bootstrap password: auto-generated (random) and stored in the Secret above.
    It is preserved across `helm upgrade` via cluster lookup.
    GitOps users (ArgoCD/Flux render without cluster lookup) MUST pin it:
    a blank password regenerates every sync and continuously rolls the
    controller AND HAProxy pods. Set an explicit value:
      credentials.dataplane.password: <your-secret>   # e.g. via a SealedSecret
{{- end }}

{{- if .Values.haproxy.agent.tls.enabled }}
Agent mutual TLS:
  Server identity Secret: {{ include "haptic.agentTLS.serverSecretName" . }}
  Controller identity Secret: {{ include "haptic.agentTLS.clientSecretName" . }}
{{- if .Values.haproxy.agent.tls.managed }}
  Identity lifetime: {{ .Values.haproxy.agent.tls.certValidityDays }} days; automatic renewal is enabled.
{{- if .Values.haproxy.agent.tls.certManager.enabled }}
  Issuer: cert-manager. Monitor the Certificate resources for renewal failures.
{{- else }}
  Renewal CronJob: {{ include "haptic.agentTLS.renewalName" . }} (hourly).
  Back up issuer Secret {{ include "haptic.agentTLS.issuerSecretName" . }} securely.
{{- end }}
  Persistent renewal failures can expire certificates and stop agent updates.
  Check expiry and recovery procedures:
    https://haproxy-haptic.org/docs/0.14.1/operations/agent-certificates/#check-expiry
{{- else }}
  Your certificate manager must renew both identities and maintain peer trust.
{{- end }}
{{- end }}

Introspection Endpoint:
  Health checks and debugging are available on port {{ $debugPort }}
  Access via: kubectl port-forward -n {{ $ns }} pod/<controller-pod> {{ $debugPort }}:{{ $debugPort }}
  Endpoints: /healthz, /debug/vars, /debug/pprof

{{- if gt ($metricsPort | int) 0 }}
Metrics Endpoint:
  Prometheus metrics are available on port {{ $metricsPort }}
  Access via: kubectl port-forward -n {{ $ns }} pod/<controller-pod> {{ $metricsPort }}:{{ $metricsPort }}
  URL: http://localhost:{{ $metricsPort }}/metrics
{{- else }}
Metrics Endpoint: disabled (`controller.ports.metrics=0`)
{{- end }}

{{- if $controller.monitoring.serviceMonitor.enabled }}

  ✓ ServiceMonitor has been created for Prometheus Operator
  Prometheus will automatically discover and scrape metrics
{{- else }}

  ServiceMonitor: disabled (set monitoring.serviceMonitor.enabled=true to enable)
{{- end }}

{{- if and $controller.templateLibraries.gateway.enabled (not (.Capabilities.APIVersions.Has "gateway.networking.k8s.io/v1/GatewayClass")) }}

ℹ️  Gateway API CRDs are not installed on this cluster (yet). The gateway
library is loaded anyway: the controller resolves Gateway API availability at
RUNTIME and currently strips those features, running ingress-only. The moment
you install the CRDs, Gateway support activates by itself — no helm operation
needed:

  kubectl apply -f https://github.com/kubernetes-sigs/gateway-api/releases/download/v1.6.0/standard-install.yaml

If you don't intend to use Gateway API on this cluster, you can silence this
notice and slim the config by setting:

  controller:
    templateLibraries:
      gateway:
        enabled: false
{{- end }}

{{- with $controller.networkPolicy }}
{{- if .enabled }}

NetworkPolicy:
  NetworkPolicy has been created to allow:
  - DNS resolution (kube-system namespace)
  - Kubernetes API access
  - HAPTIC agent access (cross-namespace)
  {{- if .ingress.monitoring.enabled }}
  - Prometheus metrics scraping ✓
  {{- else }}
  - Prometheus metrics scraping (disabled - set networkPolicy.ingress.monitoring.enabled=true)
  {{- end }}

  If you experience connectivity issues, check the NetworkPolicy configuration.
{{- end }}
{{- end }}

{{- if .Values.haproxy.enabled }}
HAProxy Data Plane:
  HAProxy pods with a HAPTIC agent sidecar have been deployed by this chart.

  Verify HAProxy pods are running:
    kubectl get pods -l app.kubernetes.io/name={{ $name }},app.kubernetes.io/component=loadbalancer -n {{ $ns }}

  HAProxy Service:
    kubectl get svc {{ include "haptic.haproxyFullname" . }} -n {{ $ns }}

Next Steps:
  1. Create Ingress or Gateway API resources to configure routing
  2. Point your DNS or load balancer to the HAProxy service

{{- else }}
Next Steps:
  1. Deploy HAProxy pods with labels matching pod_selector:
{{- range $key, $value := $controller.config.podSelector.matchLabels }}
       {{ $key }}: {{ $value }}
{{- end }}

  2. Each HAProxy pod should include:
     - HAProxy container with a HAPTIC agent sidecar
     - Shared emptyDir volume for config
     - The agent accessible on port {{ .Values.haproxy.ports.dataplane }}
     - Same pod labels for NetworkPolicy matching

  3. Create Ingress resources to configure routing
{{- end }}

Documentation:
  https://haproxy-haptic.org/docs/0.14.1/
{{ end }}
