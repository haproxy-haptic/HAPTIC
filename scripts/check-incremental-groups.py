#!/usr/bin/env python3
"""Reject template libraries that read a publication group they don't declare.

incremental_values and incremental_value_count fail on an unknown group, so a
library that only reads a group declared elsewhere fails to render whenever the
declaring libraries are disabled. Declare an empty anchor component instead.
"""

from pathlib import Path
import re
import sys

import yaml


LIBRARIES = Path("charts/haptic/charts")
READ = re.compile(r'incremental_value(?:s|_count)\("([a-z0-9-]+)"')


def library_groups(root):
    """Return {library: (groups read, groups declared)} for every library under root."""
    groups = {}
    for path in sorted(root.rglob("*.yaml")):
        relative = path.relative_to(root)
        if "tests" in relative.parts[1:]:
            continue
        text = path.read_text(encoding="utf-8")
        read, declared = groups.setdefault(relative.parts[0], (set(), set()))
        read.update(READ.findall(text))
        snippets = (yaml.safe_load(text) or {}).get("templateSnippets") or {}
        declared.update(snippet["incremental"].get("group") or name
                        for name, snippet in snippets.items() if snippet.get("incremental"))
    return groups


def violations(groups):
    # Every library depends on base, which owns haproxy.cfg, so its groups always exist.
    always = groups.get("base", (set(), set()))[1]
    return [f"{library}: reads incremental group {group!r} without declaring it"
            for library, (read, declared) in sorted(groups.items())
            for group in sorted(read - declared - always)]


def main():
    found = violations(library_groups(LIBRARIES))
    for violation in found:
        print(violation)
    if found:
        print("Add an empty publication anchor for each group to the library that reads it.")
    return 1 if found else 0


if __name__ == "__main__":
    sys.exit(main())
