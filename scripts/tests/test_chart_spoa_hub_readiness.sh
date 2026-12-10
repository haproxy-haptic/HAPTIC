#!/usr/bin/env bash
# The SPOA hub sidecar turns ready once the hub runs a config pushed after the
# bootstrap one, and stays ready from then on (#852).
set -euo pipefail

cd "$(dirname "$0")/../.."
work="$(mktemp -d)"
server_pid=""
trap '[[ -n "$server_pid" ]] && kill "$server_pid" 2>/dev/null; rm -rf "$work"' EXIT

render() {
    helm template haptic charts/haptic --namespace haptic --set spoaHub.plugins.waf.enabled=true "$@" |
        yq ea 'select(.kind == "Deployment" and .metadata.labels."app.kubernetes.io/component" == "loadbalancer") | .spec.template.spec.initContainers[] | select(.name == "spoa-hub") | .readinessProbe'
}

probe="$(render)"
[[ "$(yq '.exec.command[0]' <<<"$probe")" == perl ]]
[[ "$(render --set spoaHub.hub.metricsAddr=)" == null ]]
dialed() { render --set "spoaHub.hub.metricsAddr=$1" | yq '.exec.command[-4]'; }
[[ "$(dialed 10.0.0.5:9095)" == 10.0.0.5 ]]
[[ "$(dialed 0.0.0.0:9095)" == 127.0.0.1 ]]
[[ "$(dialed '[::]:9095')" == 127.0.0.1 ]]

yq -o=json '.exec.command' <<<"$probe" >"$work/command.json"
printf 'bootstrap config\n' >"$work/bootstrap.toml"
bootstrap_digest="$(sha256sum "$work/bootstrap.toml" | cut -d' ' -f1)"

serve() {
    [[ -n "$server_pid" ]] && kill "$server_pid" 2>/dev/null && wait "$server_pid" 2>/dev/null || true
    printf '%s' "$2" >"$work/body"
    python3 - "$1" "$work/body" "$work/port" <<'PY' &
import http.server, sys
status, body_file, port_file = int(sys.argv[1]), sys.argv[2], sys.argv[3]
class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = open(body_file, "rb").read()
        self.send_response(status if self.path == "/ready" else 404)
        self.end_headers()
        self.wfile.write(body)
    def log_message(self, *args):
        pass
server = http.server.HTTPServer(("127.0.0.1", 0), Handler)
open(port_file, "w").write(str(server.server_port))
server.serve_forever()
PY
    server_pid=$!
    until [[ -s "$work/port" ]]; do sleep 0.05; done
}

# Runs the rendered probe with its port, marker and bootstrap file rebound to the stub's.
run_probe() {
    python3 - "$work/command.json" "$(cat "$work/port")" "$work/marker" "$work/bootstrap.toml" <<'PY'
import json, subprocess, sys
command = json.load(open(sys.argv[1]))[:-3] + sys.argv[2:]
sys.exit(subprocess.run(command).returncode)
PY
}

expect() {
    local want="$1" description="$2" got=0
    run_probe || got=$?
    if [[ "$got" != "$want" ]]; then
        echo "probe exited $got, want $want: $description" >&2
        exit 1
    fi
    rm -f "$work/port"
}

serve 200 "ready: sha256:$bootstrap_digest"
expect 1 "the hub still runs the bootstrap config"
serve 503 "config on disk differs from the running config"
expect 1 "the hub rejected the pushed config"
[[ ! -e "$work/marker" ]]
serve 200 "ready: sha256:$(printf 'pushed' | sha256sum | cut -d' ' -f1)"
expect 0 "the hub runs a pushed config"
serve 503 "plugin waf failed to load"
expect 0 "a later failure keeps the pod ready"
echo "Chart SPOA hub readiness tests passed"
