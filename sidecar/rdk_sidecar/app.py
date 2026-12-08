#!/usr/bin/env python3
"""RDKrawler extraction sidecar.

A dependency-free HTTP service that extracts readable text and basic metadata
from HTML documents. It is optional: the Go crawler works without it and only
uses the sidecar when ``sidecar.enabled`` is true.

Endpoints
---------
GET  /health   -> {"status": "ok", "service": "rdk-sidecar", "version": ...}
POST /extract  -> {"url": ..., "text": ..., "title": ..., "metadata": {...}}
"""

from __future__ import annotations

import argparse
import json
import logging
import os
import re
import sys
from html.parser import HTMLParser
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Dict, List, Optional, Tuple

VERSION = "0.1.0"
MAX_REQUEST_BYTES = 10 * 1024 * 1024
SKIP_TAGS = {"script", "style", "noscript", "template", "svg", "canvas", "iframe"}

LOGGER = logging.getLogger("rdk_sidecar")


class _Extractor(HTMLParser):
    """Collects visible text, the document title and meta tag metadata."""

    def __init__(self) -> None:
        super().__init__(convert_charrefs=True)
        self.text_parts: List[str] = []
        self.title_parts: List[str] = []
        self.metadata: Dict[str, str] = {}
        self.lang: str = ""
        self.links: List[str] = []
        self._skip_stack: List[str] = []
        self._in_title = False

    def handle_starttag(self, tag: str, attrs: List[Tuple[str, Optional[str]]]) -> None:
        tag = tag.lower()
        attributes = {key.lower(): (value or "") for key, value in attrs}

        if tag in SKIP_TAGS:
            self._skip_stack.append(tag)
            return
        if tag == "title":
            self._in_title = True
        elif tag == "meta":
            key = (attributes.get("name") or attributes.get("property") or "").strip().lower()
            content = attributes.get("content", "").strip()
            if key and content:
                self.metadata[key] = content
        elif tag == "html" and not self.lang:
            self.lang = attributes.get("lang", "").strip()
        elif tag == "a":
            href = attributes.get("href", "").strip()
            if href:
                self.links.append(href)

    def handle_endtag(self, tag: str) -> None:
        tag = tag.lower()
        if self._skip_stack and self._skip_stack[-1] == tag:
            self._skip_stack.pop()
            return
        if tag == "title":
            self._in_title = False

    def handle_data(self, data: str) -> None:
        if self._skip_stack:
            return
        if self._in_title:
            self.title_parts.append(data)
            return
        self.text_parts.append(data)


def _normalize_space(value: str) -> str:
    return re.sub(r"\s+", " ", value).strip()


def extract_html(html: str) -> Dict[str, object]:
    """Extract title, metadata and visible text from an HTML document."""
    parser = _Extractor()
    parser.feed(html)
    parser.close()

    metadata = dict(parser.metadata)
    if parser.lang:
        metadata.setdefault("lang", parser.lang)

    seen = set()
    links: List[str] = []
    for href in parser.links:
        if href not in seen:
            seen.add(href)
            links.append(href)

    return {
        "title": _normalize_space(" ".join(parser.title_parts)),
        "text": _normalize_space(" ".join(parser.text_parts)),
        "metadata": metadata,
        "links": links,
    }


class Handler(BaseHTTPRequestHandler):
    server_version = "rdk-sidecar/" + VERSION

    def _send_json(self, status: int, payload: Dict[str, object]) -> None:
        body = json.dumps(payload).encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self) -> None:  # noqa: N802 - BaseHTTPRequestHandler API.
        if self.path.split("?", 1)[0] == "/health":
            self._send_json(200, {"status": "ok", "service": "rdk-sidecar", "version": VERSION})
            return
        self._send_json(404, {"error": "not found"})

    def do_POST(self) -> None:  # noqa: N802 - BaseHTTPRequestHandler API.
        if self.path.split("?", 1)[0] != "/extract":
            self._send_json(404, {"error": "not found"})
            return

        try:
            length = int(self.headers.get("Content-Length", "0"))
        except ValueError:
            self._send_json(400, {"error": "invalid content-length"})
            return
        if length <= 0:
            self._send_json(400, {"error": "empty body"})
            return
        if length > MAX_REQUEST_BYTES:
            self._send_json(413, {"error": "payload too large"})
            return

        try:
            payload = json.loads(self.rfile.read(length))
        except json.JSONDecodeError:
            self._send_json(400, {"error": "invalid json"})
            return

        html = payload.get("html")
        if not isinstance(html, str) or not html:
            self._send_json(400, {"error": "missing html"})
            return

        result = extract_html(html)
        result["url"] = str(payload.get("url", ""))
        self._send_json(200, result)

    def log_message(self, format: str, *args: object) -> None:  # noqa: A002 - base API.
        LOGGER.info("%s - %s", self.address_string(), format % args)


def build_server(host: str, port: int) -> ThreadingHTTPServer:
    """Create (but do not start) the sidecar HTTP server."""
    return ThreadingHTTPServer((host, port), Handler)


def main(argv: Optional[List[str]] = None) -> int:
    parser = argparse.ArgumentParser(description="RDKrawler Python extraction sidecar")
    parser.add_argument("--host", default=os.environ.get("RDK_SIDECAR_HOST", "127.0.0.1"))
    parser.add_argument("--port", type=int, default=int(os.environ.get("RDK_SIDECAR_PORT", "8765")))
    parser.add_argument("--log-level", default=os.environ.get("RDK_SIDECAR_LOG_LEVEL", "info"))
    parser.add_argument("--version", action="version", version="rdk-sidecar " + VERSION)
    args = parser.parse_args(argv)

    logging.basicConfig(
        level=getattr(logging, str(args.log_level).upper(), logging.INFO),
        format="%(asctime)s %(levelname)s %(name)s %(message)s",
        stream=sys.stderr,
    )

    server = build_server(args.host, args.port)
    LOGGER.info("listening on http://%s:%d", args.host, args.port)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
