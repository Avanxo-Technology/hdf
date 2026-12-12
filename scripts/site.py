#!/usr/bin/env python3
"""Gathers the repository's Markdown into one folder for the docs site
(mkdocs.yml): README.md as the home page, docs/*.md, and cli/README.md as
the CLI reference. Rewrites links between them; a link to any other file of
the repository goes to GitHub.

    python3 scripts/site.py OUT_DIR
"""
import os
import re
import shutil
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
REPO = "https://github.com/Avanxo-Technology/hdf/blob/main/"

# Repository path -> page in the site.
PAGES = {"README.md": "index.md", "docs/README.md": "guides.md", "cli/README.md": "cli.md"}
for name in sorted(os.listdir(os.path.join(ROOT, "docs"))):
    if name.endswith(".md") and name != "README.md":
        PAGES["docs/" + name] = name

LINK = re.compile(r"(\]\()([^)\s]+)(\))")


def rewrite(src, text):
    def fix(m):
        target = m.group(2)
        if re.match(r"^[a-z]+:|^#", target):
            return m.group(0)
        path, _, frag = target.partition("#")
        repo_path = os.path.normpath(os.path.join(os.path.dirname(src), path))
        page = PAGES.get(repo_path)
        if page is None:
            new = REPO + repo_path
        else:
            new = page
        if frag:
            new += "#" + frag
        return m.group(1) + new + m.group(3)

    return LINK.sub(fix, text)


def main():
    out = sys.argv[1]
    if os.path.exists(out):
        shutil.rmtree(out)
    os.makedirs(out)
    for src, page in PAGES.items():
        with open(os.path.join(ROOT, src), encoding="utf-8") as f:
            text = f.read()
        with open(os.path.join(out, page), "w", encoding="utf-8") as f:
            f.write(rewrite(src, text))


if __name__ == "__main__":
    main()
