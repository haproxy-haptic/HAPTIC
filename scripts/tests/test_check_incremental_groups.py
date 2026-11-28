import importlib.util
from pathlib import Path
import tempfile
import unittest


ROOT = Path(__file__).resolve().parents[2]
SPEC = importlib.util.spec_from_file_location("check_incremental_groups",
                                              ROOT / "scripts/check-incremental-groups.py")
CHECKER = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(CHECKER)

READER = 'templateSnippets:\n  root:\n    template: \'{% if incremental_value_count("records", "x") > 0 %}{% end %}\'\n'
ANCHOR = "templateSnippets:\n  records-anchor:\n    incremental:\n      group: records\n"
UNNAMED = "templateSnippets:\n  records:\n    incremental:\n      effects: [publishValue]\n"


class IncrementalGroupTests(unittest.TestCase):
    def check(self, files):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            for name, content in files.items():
                (root / name).parent.mkdir(parents=True, exist_ok=True)
                (root / name).write_text(content, encoding="utf-8")
            return CHECKER.violations(CHECKER.library_groups(root))

    def test_rejects_group_declared_only_in_another_library(self):
        self.assertEqual(self.check({"policies/10-root.yaml": READER, "annotations/10-anchor.yaml": ANCHOR}),
                         ["policies: reads incremental group 'records' without declaring it"])

    def test_accepts_group_declared_in_the_reading_library(self):
        self.assertEqual(self.check({"policies/10-root.yaml": READER, "policies/00-anchor.yaml": ANCHOR}), [])

    def test_accepts_group_declared_in_base(self):
        self.assertEqual(self.check({"policies/10-root.yaml": READER, "base/library.yaml": ANCHOR}), [])

    def test_group_defaults_to_the_snippet_name(self):
        self.assertEqual(self.check({"policies/10-root.yaml": READER, "policies/00-records.yaml": UNNAMED}), [])

    def test_ignores_validation_tests(self):
        self.assertEqual(self.check({"policies/tests/10-root.yaml": READER}), [])

    def test_bundled_libraries_declare_every_group_they_read(self):
        self.assertEqual(CHECKER.violations(CHECKER.library_groups(ROOT / CHECKER.LIBRARIES)), [])


if __name__ == "__main__":
    unittest.main()
