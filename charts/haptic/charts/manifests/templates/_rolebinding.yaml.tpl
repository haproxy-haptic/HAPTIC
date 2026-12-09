{{- define "haptic.manifest.rolebinding" -}}
{{- if .Values.controller.rbac.create }}
{{- $fullname := include "haptic.fullname" . }}
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: {{ $fullname }}
  namespace: {{ .Release.Namespace }}
  labels:
    {{- include "haptic.labels" . | nindent 4 }}
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: {{ $fullname }}
subjects:
  - kind: ServiceAccount
    name: {{ include "haptic.serviceAccountName" . }}
    namespace: {{ .Release.Namespace }}
{{- end }}
{{ end }}
