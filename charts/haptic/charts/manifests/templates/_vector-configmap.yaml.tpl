{{- define "haptic.manifest.vector-configmap" -}}
{{/*
Bootstrap config for the vector sidecar, copied into the shared general-storage
volume by an init container before the sidecar starts. HAPTIC overwrites
general/vector.yaml through the agent within seconds of startup and vector's
--watch-config reloads it.

Two deliberate properties:

  1. It ALREADY forwards the access log to stdout. Its haproxy_log source is
     identical to the rendered one, so the first push does not rebind it.

  2. It omits the metrics exporter and request pipeline. Their endpoints become
     available after HAPTIC pushes the rendered config.
*/}}
{{- if .Values.vector.enabled }}
apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ include "haptic.vector.configMapName" . }}
  labels:
    {{- include "haptic.labels" . | nindent 4 }}
    app.kubernetes.io/component: vector
data:
  vector.yaml: |
    # Bootstrap config — replaced by HAPTIC through the agent.
    # The rendered config adds metrics export and request processing.
    data_dir: /var/lib/vector

    sources:
      haproxy_log:
        type: socket
        mode: udp
        address: {{ include "haptic.vector.logAddress" . }}
        framing:
          method: newline_delimited
        decoding:
          codec: bytes

    sinks:
      stdout:
        type: console
        inputs: [haproxy_log]
        encoding:
          codec: text
{{- end }}
{{ end }}
