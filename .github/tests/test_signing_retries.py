import os
from pathlib import Path
import re
import subprocess
import tempfile
import unittest

import yaml


ROOT = Path(__file__).parents[2]
# Keyless signing uploads to Rekor and Fulcio, which answer HTTP 500 during incidents.
SIGNING = re.compile(r"""\bcosign\b["',\s]+(sign|sign-blob|attest)\b""")
FAKE_COSIGN = """#!/bin/sh
echo "$*" >> "$STATE/calls"
read -r failed < "$STATE/failed"
if [ "$failed" -lt "$FAILURES" ]; then
  echo $((failed + 1)) > "$STATE/failed"
  echo 'Error: signing: [POST /api/v1/log/entries][500] createLogEntryInternalServerError' >&2
  exit 1
fi
"""


class SigningRetryTests(unittest.TestCase):
    def test_signing_commands_retry_transient_failures(self):
        paths = [*ROOT.glob("scripts/*.sh"), *ROOT.glob(".github/scripts/*.sh"), *ROOT.glob(".github/scripts/*.py"),
                 *ROOT.glob(".github/workflows/*.yml"), *ROOT.glob(".github/actions/*/action.yml")]
        for path in paths:
            relative = str(path.relative_to(ROOT))
            for line in path.read_text().splitlines():
                if not SIGNING.search(line) or line.lstrip().startswith("#"):
                    continue
                with self.subTest(script=relative, line=line.strip()):
                    self.assertRegex(line, r"""retry\.sh["',\s]+cosign""")

    def test_goreleaser_signing_survives_transient_failures_only(self):
        config = yaml.safe_load((ROOT / ".goreleaser.yml").read_text())
        entries = [*config["signs"], *config["docker_signs"]]
        self.assertEqual(len(entries), 2)
        for entry in entries:
            for failures, code, calls in ((2, 0, 3), (100, 1, 4)):
                with self.subTest(args=entry["args"][0], failures=failures), tempfile.TemporaryDirectory() as state:
                    for name, content in (("cosign", FAKE_COSIGN), ("sleep", "#!/bin/sh\n")):
                        (Path(state) / name).write_text(content)
                        (Path(state) / name).chmod(0o755)
                    (Path(state) / "calls").write_text("")
                    (Path(state) / "failed").write_text("0\n")
                    variables = {"artifact": "dist/checksums.txt", "signature": "dist/checksums.txt.sigstore.json"}
                    args = [re.sub(r"\$\{(\w+)\}", lambda match: variables[match[1]], arg) for arg in entry["args"]]
                    result = subprocess.run([entry["cmd"], *args], cwd=ROOT, capture_output=True, text=True,
                                            env={"PATH": f"{state}:{os.environ['PATH']}", "STATE": state,
                                                 "FAILURES": str(failures)})
                    self.assertEqual(result.returncode, code, result.stderr)
                    attempts = (Path(state) / "calls").read_text().splitlines()
                    self.assertEqual(len(attempts), calls)
                    # Every attempt repeats the same signing command.
                    self.assertEqual(len(set(attempts)), 1)
                    self.assertIn(attempts[0].split()[0], {"sign", "sign-blob"})


if __name__ == "__main__":
    unittest.main()
