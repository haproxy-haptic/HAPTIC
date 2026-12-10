#!/usr/bin/env bash
# The config's podSelector.bootstrapAnnotations must match the HAProxy pod
# template, and change with the sidecars' bootstrap config (#852).
set -euo pipefail

cd "$(dirname "$0")/../.."

required() {
    helm template haptic charts/haptic --namespace haptic "$@" |
        yq ea 'select(.kind == "HAProxyTemplateConfig") | .spec.podSelector.bootstrapAnnotations["checksum/config"]'
}
stamped() {
    helm template haptic charts/haptic --namespace haptic "$@" |
        yq ea 'select(.kind == "Deployment" and .metadata.labels."app.kubernetes.io/component" == "loadbalancer") | .spec.template.metadata.annotations["checksum/config"]'
}

default_required="$(required)"
[[ -n "$default_required" && "$default_required" != null ]]
[[ "$default_required" == "$(stamped)" ]]
waf_required="$(required --set spoaHub.plugins.waf.enabled=true)"
[[ "$waf_required" == "$(stamped --set spoaHub.plugins.waf.enabled=true)" ]]
[[ "$waf_required" != "$default_required" ]]
[[ "$(required --set haproxy.enabled=false)" == null ]]
echo "Chart bootstrap annotation tests passed"
