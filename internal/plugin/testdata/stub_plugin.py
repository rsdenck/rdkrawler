#!/usr/bin/env python3
"""Test stub for the rdkrawler out-of-process plugin protocol.

Speaks line-delimited JSON-RPC on stdin/stdout. The plugin kind is selected via
``--kind provider|extractor`` so a single script can exercise both adapters.
"""
import json
import sys


def reply(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()


def main():
    kind = "provider"
    args = sys.argv[1:]
    for i, a in enumerate(args):
        if a == "--kind" and i + 1 < len(args):
            kind = args[i + 1]
    name = "stub-" + kind

    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        try:
            req = json.loads(line)
        except json.JSONDecodeError:
            continue
        rid = req.get("id")
        method = req.get("method")
        params = req.get("params") or {}
        try:
            if method == "init":
                reply({"id": rid, "result": None})
            elif method == "name":
                reply({"id": rid, "result": name})
            elif method == "kind":
                reply({"id": rid, "result": kind})
            elif method == "search":
                terms = params.get("terms", "")
                results = [
                    {"query": terms, "rank": 1, "title": "Stub A " + terms,
                     "url": "https://example.com/a", "snippet": "snippet a",
                     "fetched_at": "2026-01-01T00:00:00Z"},
                    {"query": terms, "rank": 2, "title": "Stub B",
                     "url": "https://example.com/b", "snippet": "snippet b",
                     "fetched_at": "2026-01-01T00:00:00Z"},
                ]
                reply({"id": rid, "result": results})
            elif method == "extract":
                reply({"id": rid, "result": {
                    "title": "Stub Title",
                    "description": "Stub Desc",
                    "text": "stub extracted text",
                    "metadata": {},
                    "links": ["https://example.com/x"],
                }})
            elif method == "shutdown":
                reply({"id": rid, "result": None})
                return
            else:
                reply({"id": rid, "error": "unknown method " + str(method)})
        except Exception as exc:  # noqa: BLE001 - test stub
            reply({"id": rid, "error": str(exc)})


if __name__ == "__main__":
    main()
