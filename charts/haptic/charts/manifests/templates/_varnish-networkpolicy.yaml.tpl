{{- define "haptic.manifest.varnish-networkpolicy" -}}
{{- $varnish := .Values.cache.varnish }}
{{- $npEnabled := dig "enabled" true ($varnish.networkPolicy | default dict) }}
{{- if and $varnish.enabled .Values.haproxy.enabled $npEnabled }}
{{- $varnishName := include "haptic.varnish.cacheName" . }}
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: {{ $varnishName }}
  namespace: {{ .Release.Namespace }}
  labels:
    {{- include "haptic.labels" . | nindent 4 }}
    app.kubernetes.io/component: cache
spec:
  podSelector:
    matchLabels:
      app.kubernetes.io/name: haptic-varnish-cache
      app.kubernetes.io/instance: {{ $varnishName }}
  policyTypes:
    - Ingress
    - Egress
  ingress:
    # Only this release's HAProxy pods may send cache lookups to Varnish.
    - from:
        - podSelector:
            matchLabels:
              {{- include "haptic.haproxy.selectorLabels" . | nindent 14 }}
      ports:
        - port: 6081
          protocol: TCP
  egress:
    # The headless cache Service and HAProxy origin Service are resolved by DNS.
    {{- include "haptic.networkPolicy.dnsEgress" . | nindent 4 }}
    # Cache-miss origin fetches may reach only this release's HAProxy pods, and
    # only on the dedicated backend-fetch port (not the public HTTP/HTTPS ports).
    - to:
        - podSelector:
            matchLabels:
              {{- include "haptic.haproxy.selectorLabels" . | nindent 14 }}
      ports:
        - port: {{ .Values.cache.varnish.loopbackPort | default 8090 }}
          protocol: TCP
{{- end }}
{{ end }}
