{{- define "haptic.manifest.spoa-hub-configmap" -}}
{{/*
ConfigMap projecting the SPOA hub's config.toml. Mounted read-only at
/etc/haproxy-spoa-hub/config.toml inside the sidecar container. Rendered
conditionally — empty when no plugin is enabled and the sidecar isn't
deployed.

Plugin `params:` from values.yaml is a free-form TOML string blob spliced
verbatim under `[plugins.params]`. Whitespace and quoting are preserved.
The chart never parses or validates the blob — see each upstream plugin's
README for the schema.
*/}}
{{- if or (include "haptic.spoaHub.enabled" .) (include "haptic.validators.enabled" .) }}
apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ include "haptic.spoaHub.configMapName" . }}
  labels:
    {{- include "haptic.labels" . | nindent 4 }}
    app.kubernetes.io/component: spoa-hub
data:
  config.toml: |
{{ include "haptic.spoaHub.bootstrapConfigContent" . | nindent 4 }}
{{- end }}
{{ end }}
