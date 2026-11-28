"""Check how the docs build treats user pages and Development pages."""

import json
import subprocess
import tempfile
import unittest
from pathlib import Path


REPO = Path(__file__).resolve().parents[3]
DESCRIBED = '---\ndescription: "Install HAPTIC with Helm."\n---\n\n'
CONFIG = """\
site_name: Audience fixture
site_url: https://example.com/docs/dev/
site_description: Site default.
theme:
  name: material
plugins:
  - search
nav:
  - Get started: index.md
  - Development:
    - Design: development/design.md
    - Libraries:
      - Internals: libraries/internals.md
hooks:
  - {repo}/docs/site/hooks/adrs.py
  - {repo}/docs/site/hooks/audience.py
"""


class AudienceTest(unittest.TestCase):
    def build(self, index):
        """Build a fixture site whose user page is ``index``; return (result, site)."""
        temp = tempfile.TemporaryDirectory(prefix="haptic-audience-")
        self.addCleanup(temp.cleanup)
        root = Path(temp.name)
        docs = root / "docs/site/docs"
        for name, content in {
            "index.md": index,
            "development/design.md": "# Internal design\n\nDeveloper steps.\n",
            "libraries/internals.md": "# Library internals\n\nInternal steps.\n",
            "../../adr/0001-design.md": "# Design decision\n\nArchitecture steps.\n",
        }.items():
            page = docs / name
            page.parent.mkdir(parents=True, exist_ok=True)
            page.write_text(content, encoding="utf-8")
        config = docs.parent / "mkdocs.yml"
        config.write_text(CONFIG.format(repo=REPO), encoding="utf-8")
        site = root / "output"
        result = subprocess.run(
            ["mkdocs", "build", "--strict", "--config-file", str(config),
             "--site-dir", str(site)],
            capture_output=True, text=True,
        )
        return result, site

    def test_development_pages_remain_readable_but_leave_user_search(self):
        result, site = self.build(DESCRIBED + "# Install HAPTIC\n\nUser installation steps.\n")
        self.assertEqual(result.returncode, 0, result.stderr)
        index = json.loads((site / "search/search_index.json").read_text())
        self.assertTrue(index["docs"])
        self.assertEqual({entry["title"] for entry in index["docs"]}, {"Install HAPTIC"})
        for path, title in [
            ("development/design", "Internal design"),
            ("libraries/internals", "Library internals"),
            ("development/adr/0001-design", "Design decision"),
        ]:
            with self.subTest(page=path):
                self.assertIn(title, (site / path / "index.html").read_text())
                self.assertIn(f"{path}/", (site / "index.html").read_text())

    def test_user_page_description_is_published(self):
        result, site = self.build(DESCRIBED + "# Install HAPTIC\n")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn('content="Install HAPTIC with Helm."', (site / "index.html").read_text())

    def test_user_page_without_description_fails_the_build(self):
        result, _ = self.build("# Install HAPTIC\n")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("index.md has no description", result.stderr)


if __name__ == "__main__":
    unittest.main()
