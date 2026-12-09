{{- define "haptic.manifest.validatingwebhookconfiguration" -}}
{{- $webhook := .Values.controller.webhook }}
{{- $cm := $webhook.certManager }}
{{- /* A dict so the existing `$cm.enabled` reads keep working, with the value
       widened to "cert-manager is active", which includes an inherited setup. */ -}}
{{- $cm = dict "enabled" (include "haptic.webhook.certManagerActive" .) }}
{{- if $webhook.enabled }}
{{- /*
  The validating webhook fronts the same render pipeline the controller runs
  for an active reconcile, so its scope must match the resources the
  controller actually watches. We therefore source `watchedResources` from
  the same `haptic.watchedResourcesUnion` the ClusterRole uses. Library files
  declare `enableValidationWebhook: true` on each resource that should be
  validated; this template emits one webhook rule per such resource.
  Users wanting to override should add to `controller.config.watchedResources`
  using the same camelCase shape as the library files.
*/ -}}
{{- $watched := include "haptic.watchedResourcesUnion" . | fromYaml }}
{{- $webhookRules := list }}
{{- $ruleNames := dict }}
{{- range $name, $resource := $watched }}
  {{- if $resource.enableValidationWebhook }}
    {{- $ruleName := include "haptic.webhook.ruleName" $name }}
    {{- if hasKey $ruleNames $ruleName }}
      {{- fail (printf "Watched resources %s and %s produce the same admission webhook name. Rename one watch key." (index $ruleNames $ruleName) $name) }}
    {{- end }}
    {{- $_ := set $ruleNames $ruleName $name }}
    {{- $webhookRules = append $webhookRules (dict "name" $ruleName "resource" $resource) }}
  {{- end }}
{{- end }}
{{- $resourceTimeoutSeconds := include "haptic.webhook.resourceTimeoutSeconds" . | int }}
{{- $webhookSvcName := include "haptic.webhook.serviceName" . }}
{{- /* The config is cluster-scoped, so its name is namespace-qualified to avoid
       collisions across same-release-name multi-namespace installs. The webhook
       Service ($webhookSvcName) and per-rule webhook names stay as-is — the
       Service is namespaced, and the rule names only need in-config uniqueness. */ -}}
{{- $webhookConfigName := printf "%s-webhook" (include "haptic.clusterScopedFullname" .) | trunc 63 | trimSuffix "-" }}
{{- $ns := .Release.Namespace }}
{{- if $webhookRules }}
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingWebhookConfiguration
metadata:
  name: {{ $webhookConfigName }}
  labels:
    {{- include "haptic.labels" . | nindent 4 }}
  {{- if $cm.enabled }}
  annotations:
    cert-manager.io/inject-ca-from: {{ $ns }}/{{ include "haptic.webhook.secretName" . }}
  {{- end }}
webhooks:
{{- range $rule := $webhookRules }}
  - name: {{ $rule.name }}.validation.{{ $webhookSvcName }}
    clientConfig:
      {{- if not $cm.enabled }}
      caBundle: {{ include "haptic.webhook.caBundle" $ }}
      {{- end }}
      service:
        namespace: {{ $ns }}
        name: {{ $webhookSvcName }}
        path: /validate
    rules:
      {{- $groups := list }}{{- $versions := list }}
      {{- range $v := include "haptic.candidateVersionsOf" $rule.resource | fromJsonArray }}
      {{- $groups = append $groups (include "haptic.apiGroupOf" $v) }}
      {{- $versions = append $versions (include "haptic.apiVersionOf" $v) }}
      {{- end }}
      - apiGroups:
          {{- range $g := $groups | uniq }}
          - {{ $g }}
          {{- end }}
        apiVersions:
          {{- range $v := $versions | uniq }}
          - {{ $v }}
          {{- end }}
        resources:
          - {{ $rule.resource.resources }}
        operations:
          - CREATE
          - UPDATE
        scope: "*"
    failurePolicy: Fail
    matchPolicy: Equivalent
    sideEffects: None
    admissionReviewVersions:
      - v1
    timeoutSeconds: {{ $resourceTimeoutSeconds }}
{{- end }}
{{- /*
  There is no HAProxyTemplateConfig admission webhook (ADR-0016): Kubernetes
  admits objects one at a time, so a per-object webhook cannot judge the
  multi-object config change the chart now ships — it would validate the
  mid-batch state and deny coupled edits. Config validation happens where the
  complete set is visible: the pre-rollout preflight hook (before any object
  is applied), the apiserver's CEL completeness rule on standalone objects,
  the strict first render of each iteration, and the fail-closed load gate.
  The apply-crds hook removes the legacy entry from live configurations
  during the upgrade that retires it.
*/}}
{{- end }}
{{- end }}
{{ end }}
