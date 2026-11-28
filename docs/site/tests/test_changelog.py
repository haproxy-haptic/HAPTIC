"""Check that the generated changelog page keeps its placeholder's front matter."""

import subprocess
import tempfile
import unittest
from pathlib import Path


REPO = Path(__file__).resolve().parents[3]


class ChangelogTest(unittest.TestCase):
    def test_placeholder_front_matter_survives_generation(self):
        with tempfile.TemporaryDirectory(prefix="haptic-changelog-") as temp:
            root = Path(temp)
            docs = root / "docs/site/docs"
            docs.mkdir(parents=True)
            (root / "CHANGELOG.md").write_text(
                "# Changelog\n\nSee [docs](./docs/site/docs/index.md).\n", encoding="utf-8"
            )
            (docs / "changelog.md").write_text(
                '---\ndescription: "Release notes."\nhide:\n  - navigation\n---\n\n'
                "# Placeholder\n",
                encoding="utf-8",
            )
            config = docs.parent / "mkdocs.yml"
            config.write_text(
                "site_name: Changelog fixture\n"
                "theme:\n  name: material\n"
                "hooks:\n"
                f"  - {REPO / 'docs/site/hooks/changelog.py'}\n",
                encoding="utf-8",
            )
            site = root / "output"
            subprocess.run(
                ["mkdocs", "build", "--strict", "--config-file", str(config),
                 "--site-dir", str(site)],
                check=True, capture_output=True, text=True,
            )
            page = (site / "changelog/index.html").read_text()
            self.assertIn('content="Release notes."', page)
            self.assertNotIn("Placeholder", page)
            self.assertIn("blob/main/docs/site/docs/index.md", page)


if __name__ == "__main__":
    unittest.main()
