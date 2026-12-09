{{- define "haptic.manifest.clusterrolebinding" -}}
{{- if .Values.controller.rbac.create }}
{{- /* Cluster-scoped: namespace-qualified so same-release-name multi-namespace installs don't collide. */ -}}
{{- $fullname := include "haptic.clusterScopedFullname" . }}
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: {{ $fullname }}
  labels:
    {{- include "haptic.labels" . | nindent 4 }}
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: {{ $fullname }}
subjects:
  - kind: ServiceAccount
    name: {{ include "haptic.serviceAccountName" . }}
    namespace: {{ .Release.Namespace }}
{{- end }}
{{ end }}
