# SPDX-License-Identifier: Apache-2.0
# Code authors: Vijay and Codex

import subprocess
import unittest
from unittest.mock import patch

import release_notes as notes


class ReleaseNotesTest(unittest.TestCase):
    def test_pins(self):
        tag = "v0.18.0"
        root = notes.REPO + "/blob/" + tag + "/"
        for link, want in [
            ("../OPERATIONS.md#install-and-verify", root + "docs/OPERATIONS.md#install-and-verify"),
            ("../../examples/session-outcomes/README.md", root + "examples/session-outcomes/README.md"),
            (notes.REPO + "/blob/main/docs/INSPECT.md", root + "docs/INSPECT.md"),
            ("https://pkg.go.dev/example", "https://pkg.go.dev/example"),
        ]:
            self.assertEqual(notes.pinned(tag, link), want)

    def test_rendered_links(self):
        page = notes.Page('<a class="anchor" href="#heading"></a>'
                          '<a href="foo?a=1&amp;b=2">link</a><img src="image">')
        self.assertEqual(page.links, ["foo?a=1&b=2", "image"])

    @patch("release_notes.check")
    @patch("release_notes.links")
    def test_published_body(self, render, check):
        old = "../INSPECT.md"
        new = notes.REPO + "/blob/v0.18.0/docs/INSPECT.md"
        render.side_effect = [[old, old], [new, new]]
        source = "[a](../INSPECT.md) and [b](../INSPECT.md)\n"
        self.assertEqual(notes.prepare("v0.18.0", source), source.replace(old, new))
        check.assert_called_once_with(new)

    @patch("release_notes.links", return_value=["../INSPECT.md"])
    def test_ambiguous_example_fails_closed(self, render):
        with self.assertRaises(ValueError):
            notes.prepare("v0.18.0", "[a](../INSPECT.md) and `[a](../INSPECT.md)`")

    @patch("release_notes.subprocess.check_output")
    def test_unreachable_page_or_section(self, get):
        url = notes.REPO + "/blob/v0.18.0/docs/OPERATIONS.md#install-and-verify"
        get.return_value = b'<a id="user-content-install-and-verify"></a>'
        notes.check(url)
        get.return_value = b"<p>section removed</p>"
        with self.assertRaises(ValueError):
            notes.check(url)
        get.side_effect = subprocess.CalledProcessError(22, "curl")
        with self.assertRaises(subprocess.CalledProcessError):
            notes.check(url)
