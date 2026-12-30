# SPDX-License-Identifier: Apache-2.0
# Code authors: Vijay and Codex
"""Render repository links for a GitHub release. Write nothing on failure."""

from html.parser import HTMLParser
from pathlib import Path
import re
import subprocess
import sys
from urllib.parse import unquote, urljoin, urlsplit

REPO = "https://github.com/llm-measurement/fleetdiff"


class Page(HTMLParser):
    def __init__(self, html):
        super().__init__()
        self.links = []
        self.anchors = set()
        self.feed(html)
        self.close()

    def handle_starttag(self, tag, attrs):
        a = dict(attrs)
        if tag == "a" and "anchor" not in a.get("class", "").split():
            self.links.append(a.get("href", ""))
        if tag == "img":
            self.links.append(a.get("src", ""))
        self.anchors.update((a.get("id"), a.get("name")))


def links(notes):
    html = subprocess.check_output(
        ["gh", "api", "markdown", "-f", "mode=gfm", "-F", "text=@-"],
        input=notes, text=True)
    return Page(html).links


def pinned(tag, link):
    root = f"{REPO}/blob/{tag}/"
    target = urljoin("https://local.invalid/docs/releases/", link)
    if not urlsplit(link).scheme:
        if not link.startswith(("../", "./")):
            raise ValueError(f"use an inline repository path or HTTPS URL: {link}")
        return root + target.removeprefix("https://local.invalid/")
    if link.startswith((REPO + "/blob/", REPO + "/tree/")):
        return re.sub(r"/(blob|tree)/[^/]+/", rf"/\1/{tag}/", link, count=1)
    return link


def check(link):
    url = urlsplit(link)
    if url.scheme != "https" or url.netloc not in {
            "github.com", "raw.githubusercontent.com", "pkg.go.dev"}:
        raise ValueError(f"unsupported release link: {link}")
    html = subprocess.check_output([
        "curl", "--fail", "--silent", "--show-error", "--location",
        "--proto", "=https", "--retry", "2", "--max-time", "30",
        "--", link])
    if not html:
        raise ValueError(f"empty response: {link}")
    if url.fragment:
        fragment = unquote(url.fragment)
        anchors = Page(html.decode()).anchors
        if not {fragment, "user-content-" + fragment} & anchors:
            raise ValueError(f"missing section: {link}")
    print(f"OK {link}", file=sys.stderr)


def prepare(tag, notes):
    if not re.fullmatch(r"v\d+\.\d+\.\d+", tag):
        raise ValueError("expected a release tag")
    original = links(notes)
    expected = [pinned(tag, link) for link in original]
    for old, new in set(zip(original, expected)):
        if old != new:
            if notes.count("](" + old + ")") != original.count(old):
                raise ValueError(f"use unambiguous inline Markdown links: {old}")
            notes = notes.replace("](" + old + ")", "](" + new + ")")
    if links(notes) != expected:
        raise ValueError("rendered release links changed unexpectedly")
    for link in dict.fromkeys(expected):
        check(link)
    return notes


if __name__ == "__main__":
    tag = sys.argv[1]
    sys.stdout.write(prepare(tag, Path(f"docs/releases/{tag}.md").read_text()))
