import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from rdk_sidecar.app import extract_html  # noqa: E402


FIXTURE = """<!doctype html>
<html lang="pt-BR">
  <head>
    <title>  Sidecar   Test </title>
    <meta name="description" content="Extracted by the sidecar">
    <script>var secret = "do-not-leak";</script>
    <style>.x { color: red; }</style>
  </head>
  <body>
    <h1>Hello</h1>
    <p>Visible text.</p>
    <noscript>Enable JS</noscript>
  </body>
</html>
"""


class ExtractHtmlTests(unittest.TestCase):
    def test_extracts_text_title_and_metadata(self):
        result = extract_html(FIXTURE)
        self.assertEqual(result["title"], "Sidecar Test")
        self.assertIn("Visible text.", result["text"])
        self.assertEqual(result["metadata"]["description"], "Extracted by the sidecar")
        self.assertEqual(result["metadata"]["lang"], "pt-BR")

    def test_skips_scripts_styles_and_noscript(self):
        text = extract_html(FIXTURE)["text"]
        self.assertNotIn("secret", text)
        self.assertNotIn("color: red", text)
        self.assertNotIn("Enable JS", text)

    def test_handles_empty_document(self):
        result = extract_html("")
        self.assertEqual(result["text"], "")
        self.assertEqual(result["title"], "")

    def test_extracts_deduped_links(self):
        html = (
            "<html><body>"
            '<a href="/one">one</a>'
            '<a href="/two">two</a>'
            '<a href="/one">one again</a>'
            '<a href="">empty</a>'
            "</body></html>"
        )
        result = extract_html(html)
        self.assertEqual(result["links"], ["/one", "/two"])


if __name__ == "__main__":
    unittest.main()
