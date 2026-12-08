# RDKrawler Python sidecar

Optional, dependency-free extraction service. The Go crawler works without it;
enable it only when you want the Python extractor to provide the readable text
for HTML pages.

## Run

From the repository root:

```bash
python3 sidecar/rdk_sidecar/app.py --host 127.0.0.1 --port 8765
```

Or through the Go CLI:

```bash
rdkrawler sidecar start
rdkrawler sidecar status   # in another shell
```

## Enable in rdkrawler

```yaml
sidecar:
  enabled: true
  url: http://127.0.0.1:8765
```

When enabled, the crawler calls `POST /extract` for every HTML page and uses
the returned text (and its fingerprint) instead of the Go extractor's text.
If the sidecar is unreachable, the crawler silently falls back to Go.

## Protocol

```
GET /health
-> {"status":"ok","service":"rdk-sidecar","version":"0.1.0"}

POST /extract
{"url":"https://example.com","html":"<!doctype html>..."}
-> {"url":"...","title":"...","text":"...","metadata":{"description":"..."}}
```

The service binds to `127.0.0.1` by default. Requests are capped at 10 MiB.

## Tests

```bash
python3 -m unittest discover -s sidecar/tests -v
```

## Environment variables

| Variable | Default | Meaning |
|---|---|---|
| `RDK_SIDECAR_HOST` | `127.0.0.1` | bind address |
| `RDK_SIDECAR_PORT` | `8765` | bind port |
| `RDK_SIDECAR_LOG_LEVEL` | `info` | logging level |
