{{- define "haptic.manifest.webhook-service" -}}
apiVersion: v1
kind: Service
metadata:
  name: {{ include "haptic.webhook.serviceName" . }}
  namespace: {{ .Release.Namespace }}
  labels:
    {{- include "haptic.labels" . | nindent 4 }}
    app.kubernetes.io/component: webhook
spec:
  type: ClusterIP
  ports:
    - name: https-webhook
      port: {{ .Values.controller.webhook.service.port }}
      targetPort: webhook
      protocol: TCP
  selector:
    {{- include "haptic.selectorLabels" . | nindent 4 }}
    app.kubernetes.io/component: controller
{{ end }}
