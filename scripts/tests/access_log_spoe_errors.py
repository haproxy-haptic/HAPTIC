"""Log every SPOE error field of the rendered access log as HAProxy's error code.

HAProxy stores the `option set-on-error` code in a variable typed boolean, so an
untyped log-format item renders it as `true`. Real HAProxy runs the chart's
rendered access-log format against an SPOE agent that never answers, and every
`*_error` field the format reads from a variable must come out as an integer.
"""

import json
import os
from pathlib import Path
import re
import subprocess
import tempfile
import time

import yaml


ROOT = Path(__file__).resolve().parents[2]
TEST = "test-waf-client-penalty-deny"
LOADER = getattr(yaml, "CSafeLoader", yaml.SafeLoader)
ERROR_FIELD = re.compile(r"%\((\w+_error)(?::\w+)?\)\[var\((txn\.\w+)\)\]")


def run(*arguments, **kwargs):
    return subprocess.run(arguments, check=True, capture_output=True, text=True, **kwargs).stdout


def rendered_haproxy_cfg(dump):
    body = []
    for line in dump.split("### haproxy.cfg\n", 1)[1].splitlines():
        if line.startswith(("### ", "#### ", "=== ")):
            break
        body.append(line)
    return "\n".join(body)


def prepare(work):
    arguments = ["helm", "template", "haptic", str(ROOT / "charts/haptic"), "--namespace", "haptic"]
    if os.environ.get("HAPROXY_VERSION"):
        arguments += ["--set", f"haproxyVersion={os.environ['HAPROXY_VERSION']}"]
    documents = [d for d in yaml.load_all(run(*arguments), Loader=LOADER) if d]
    test, = [d["spec"]["validationTests"][TEST] for d in documents
             if TEST in d.get("spec", {}).get("validationTests", {})]
    test["extraContext"]["clientConnections"] = {"mode": "detect"}
    test["extraContext"]["clientErrorPenalty"] = {"mode": "detect"}
    source = work / "chart.yaml"
    source.write_text(yaml.safe_dump_all(documents, sort_keys=False))
    dump = run(os.environ.get("CONTROLLER_BIN", str(ROOT / "bin/haptic")), "validate", "--file", str(source),
               "--schema-dir", str(ROOT / "tests/schemas"), "--test", TEST, "--dump-rendered")
    log_format = next(line.strip() for line in rendered_haproxy_cfg(dump).splitlines()
                      if line.strip().startswith("log-format ") and "_error)" in line)
    (work / "empty.map").write_text("")
    log_format = re.sub(r"map\(/[^,)]*", "map(/probe/empty.map", log_format)
    fields = dict(ERROR_FIELD.findall(log_format))
    expected = {"waf_error", "rate_limit_error", "client_connections_error", "waf_client_penalty_error",
                "client_error_penalty_error"}
    if not expected <= fields.keys():
        raise AssertionError(f"rendered access log lacks {sorted(expected - fields.keys())}")
    # The sink accepts the agent's connection and never answers, so HAProxy
    # gives up on the message and sets its error variable.
    copies = "\n".join(f"    http-request set-var({var}) var(txn.probe.error)" for var in sorted(set(fields.values())))
    (work / "spoe.conf").write_text("""[probe]
spoe-agent probe-agent
    groups probe-group
    option var-prefix probe
    option set-on-error error
    timeout hello 200ms
    timeout idle 5s
    timeout processing 200ms
    use-backend never-answers
spoe-message probe
    args ip=src
spoe-group probe-group
    messages probe
""")
    (work / "haproxy.cfg").write_text(f"""global
    log stdout len 16384 format raw local0
defaults
    mode http
    log global
    timeout client 5s
    timeout server 5s
    timeout connect 1s
frontend fe
    bind 127.0.0.1:8080
    filter spoe engine probe config /probe/spoe.conf
    http-request send-spoe-group probe probe-group
{copies}
    {log_format}
    http-request return status 200
frontend sink
    mode tcp
    bind 127.0.0.1:9999
    tcp-request inspect-delay 30s
    tcp-request content accept if FALSE
backend never-answers
    mode tcp
    server sink 127.0.0.1:9999
""")
    images = {c["image"] for d in documents if d.get("kind") == "Deployment"
              for c in d["spec"]["template"]["spec"]["containers"] if c["name"] == "haproxy"}
    image, = images
    return image, sorted(fields)


def wait(what, budget, probe):
    deadline = time.monotonic() + budget
    while True:
        value = probe()
        if value:
            return value
        if time.monotonic() >= deadline:
            raise AssertionError(f"timed out waiting for {what}")
        time.sleep(0.2)


def access_log_record(container):
    logs = subprocess.run(["docker", "logs", container], capture_output=True, text=True)
    records = [line for line in (logs.stdout + logs.stderr).splitlines() if line.startswith("{")]
    return json.loads(records[-1]) if records else None


def main():
    with tempfile.TemporaryDirectory(prefix=".spoe-errors-", dir=ROOT) as directory:
        work = Path(directory)
        image, fields = prepare(work)
        haproxy = run("docker", "run", "--detach", "--network", "none", "--mount",
                      f"type=bind,src={work},dst=/probe,readonly", "--entrypoint", "haproxy", image,
                      "-W", "-db", "-f", "/probe/haproxy.cfg").strip()
        try:
            request = 'exec 3<>/dev/tcp/127.0.0.1/8080; printf "GET / HTTP/1.0\\r\\n\\r\\n" >&3; cat <&3 >/dev/null'
            wait("HAProxy to serve", 15, lambda: subprocess.run(
                ["docker", "exec", haproxy, "bash", "-c", request], capture_output=True).returncode == 0)
            record = wait("the access-log record", 15, lambda: access_log_record(haproxy))
            for field in fields:
                code = record.get(field)
                # SPOE.txt "option set-on-error": 1 timeout, 5 interrupted, 256+N SPOP error N.
                if type(code) is not int or not (code in (1, 5) or code >= 256):
                    raise AssertionError(f"{field} is {code!r}, not an SPOE error code: {record}")
            print(f"{', '.join(f'{f}={record[f]}' for f in fields)} on {image}")
        except Exception:
            print(subprocess.run(["docker", "logs", "--tail", "30", haproxy], capture_output=True, text=True).stderr)
            raise
        finally:
            subprocess.run(["docker", "rm", "--force", haproxy], capture_output=True)


if __name__ == "__main__":
    main()
