{{- define "haptic.manifest.clusterrole" -}}
{{- if .Values.controller.rbac.create }}
{{- /* The union of every enabled library's watched resources plus the
       operator's — RBAC must cover the whole watch set. A watch that lists
       namespaces is granted by watched-resource-roles.yaml instead. */ -}}
{{- $clusterWide := dict }}
{{- range $name, $resource := (include "haptic.watchedResourcesUnion" . | fromYaml) }}
  {{- if not (hasKey $resource "namespaces") }}
    {{- $_ := set $clusterWide $name $resource }}
  {{- end }}
{{- end }}
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: {{ include "haptic.clusterScopedFullname" . }}
  labels:
    {{- include "haptic.labels" . | nindent 4 }}
rules:
  # Watched resources from configuration and libraries, then the status
  # subresource patch permissions for resources with statusPatch: true
  {{- include "haptic.watchedResourceRules" $clusterWide | trim | nindent 2 }}
  # Deliberately sparse: pods, the leader-election Lease, the
  # HAProxyTemplateConfig/Library watch, and the output CRDs all act only in the
  # controller's own namespace, so they live in role.yaml. namespaces is watched
  # only by the gateway library and flows through the watched-resources rules
  # above. What remains cluster-wide below is cluster-scoped kinds and
  # cross-namespace writes only.
  # CustomResourceDefinitions — read-only access so the controller's
  # type-bootstrap (pkg/controller/typebootstrap) can resolve OpenAPI
  # schemas for watched CRDs at iteration start. Without this, the
  # cluster fetcher falls back to the public OpenAPI v3 endpoint
  # (which covers built-ins and any registered CRD), but CRD-defined
  # x-kubernetes-preserve-unknown-fields subtrees and the canonical
  # schema-from-CRD path can't resolve, so the typed view degrades
  # to the generic envelope for those resources. Granting list/get
  # here keeps typed access at full fidelity in production. The watch
  # verb additionally powers the runtime CRD watch
  # (pkg/controller/crdwatch): late installation, in-place upgrade, or
  # removal of a watched resource's CRD re-resolves the effective config
  # without a helm operation or pod restart.
  - apiGroups: ["apiextensions.k8s.io"]
    resources: ["customresourcedefinitions"]
    verbs: ["get", "list", "watch"]
  # Warning Events emitted by templates via recordEvent — the ingress library's
  # degraded-backend events (issue #66), governance rule violations, WAF policy
  # warnings, and the vendor annotation libraries' rejections. Each Event lands
  # in the owning resource's own namespace, so the grant is cluster-scoped. SSA
  # needs patch (with create for the first apply); delete covers orphan pruning.
  #
  # Not gated on any library: recordEvent is a generic engine function and
  # governance / hapticAnnotations enable independently of ingress.
  - apiGroups: [""]
    resources: ["events"]
    verbs: ["create", "update", "patch", "delete"]
  {{- if .Values.controller.templateLibraries.gateway.enabled }}
  # Cluster-wide Service write verbs for Gateway-API templates that emit
  # owned Services in namespaces other than the controller's. The chart's
  # gateway library uses this for the per-Gateway marker Service that
  # carries `spec.infrastructure.{labels,annotations}` (the
  # SupportGatewayInfrastructurePropagation conformance feature) — that
  # Service must land in the Gateway's namespace where the upstream test
  # discovers it via the `gateway.networking.k8s.io/gateway-name` label.
  #
  # The narrower namespace-scoped grant in templates/role.yaml stays in
  # place for same-namespace emission (e.g. per-Gateway LoadBalancer
  # Services for SupportGatewayStaticAddresses, which land in the
  # controller's namespace alongside MetalLB). RBAC alone is the security
  # gate — the resourceapplier accepts cross-namespace SSA, and the API
  # server returns Forbidden when this rule isn't granted.
  - apiGroups: [""]
    resources: ["services"]
    verbs: ["get", "list", "watch", "create", "update", "patch", "delete"]
  # The GatewayClass is created and maintained at RUNTIME by the resource
  # applier (SSA from the gateway library's k8sResources), not by Helm —
  # so it exists exactly when the gatewayclasses CRD is served and
  # survives install-order races. SSA needs patch (with create for the
  # first apply); delete covers orphan cleanup when the emission is
  # disabled. Read verbs come from the watched-resources rules above.
  - apiGroups: ["gateway.networking.k8s.io"]
    resources: ["gatewayclasses"]
    verbs: ["create", "update", "patch", "delete"]
  {{- end }}
{{- end }}
{{ end }}
