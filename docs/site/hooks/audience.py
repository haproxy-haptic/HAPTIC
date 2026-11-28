"""Separate user documentation from Development pages.

User pages must declare a search-result description; Development pages leave
the user search index and fall back to the site description.
"""

import logging

log = logging.getLogger("mkdocs.hooks.audience")

_development_pages = set()


def _pages(items):
    for item in items:
        if isinstance(item, str):
            yield item
        elif isinstance(item, dict):
            for value in item.values():
                yield from _pages(value if isinstance(value, list) else [value])


def on_config(config):
    _development_pages.clear()
    for section in config["nav"]:
        if isinstance(section, dict) and "Development" in section:
            _development_pages.update(_pages(section["Development"]))


def on_page_markdown(markdown, page, config, files):
    if page.file.src_uri in _development_pages:
        page.meta.setdefault("search", {})["exclude"] = True
    elif not page.meta.get("description"):
        log.warning("%s has no description; Google shows the site default under "
                    "every such result. Add a description to its front matter.",
                    page.file.src_uri)
    return markdown
