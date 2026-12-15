# pdfgen — HTML to PDF microservice

A small Go HTTP service that renders an HTML document to PDF with headless
Chromium and returns a short-lived download URL. It exposes a
`POST /v1/pdf/convert/from/html` endpoint with a response carrying `url`, so
existing HTTP clients can migrate by changing the base URL and API key.

The engine is Chromium (`chromedp`), so a document keeps the layout it has in a
browser: flexbox, `@page`, `box-shadow` and `print-color-adjust: exact` all
behave as they do when a user prints the page.

## What it does

- Accepts an already-rendered HTML document and optional page settings
  (paper size, orientation, margins, scale, background printing).
- Renders it to PDF with a single shared Chromium process and one tab per
  request.
- Publishes the PDF behind a random, expiring download URL served by the same
  service.
- Bounds concurrency, render time and request body size, and returns a
  consistent JSON error envelope.
- Needs no database and no disk volume: generated PDFs are kept in memory until
  their TTL expires.

## Requirements

- **Docker** (recommended), or **Go 1.25+ and Chromium** for local builds.
- No database or persistent storage.
- Outbound HTTPS from the container only if the HTML references remote images
  or fonts; without it the document prints without those assets and a warning
  is logged.
- About 2 GB of RAM per container is a safe starting point for Chromium.

## Quick start

### Docker Compose

```sh
export PDFGEN_API_KEY="$(openssl rand -hex 32)"
docker compose -f docker-compose.yml -f docker-compose.local.yml up --build
```

`docker-compose.local.yml` publishes port `8080` on the host; the base
`docker-compose.yml` keeps the port internal for proxy-based platforms.

### Docker

```sh
docker build -t pdfgen .
docker run --rm -p 8080:8080 --shm-size=1g \
  -e PDFGEN_API_KEY="$(openssl rand -hex 32)" pdfgen
```

### Local

Needs Chromium on the machine.

```sh
PDFGEN_API_KEY=dev PDFGEN_CHROME_PATH=/usr/bin/chromium go run ./cmd/pdfgen
```

Check that the service and its browser are up:

```sh
curl http://localhost:8080/healthz
# {"browser":"ok","status":"ok","version":"dev"}
```

## Configuration

Everything comes from the environment; nothing sensitive lives in the repository
or the image. `.env.example` lists every variable with a safe default; copy it
to `.env` and fill in `PDFGEN_API_KEY`.

| Variable | Default | Meaning |
| --- | --- | --- |
| `PDFGEN_ADDR` | `:8080` | Listen address. |
| `PDFGEN_API_KEY` | — (required) | Value callers send in `x-api-key`. |
| `PDFGEN_ALLOW_NO_AUTH` | `false` | Development only: run without a key. |
| `PDFGEN_CHROME_PATH` | chromedp lookup | Chromium binary. |
| `PDFGEN_CHROME_WS_URL` | — | Attach to a running browser; wins over `PDFGEN_CHROME_PATH`. |
| `PDFGEN_CHROME_FLAGS` | — | Extra flags, space separated, e.g. `--disable-dev-shm-usage`. |
| `PDFGEN_CHROME_NO_SANDBOX` | `true` | Adds `--no-sandbox`. |
| `PDFGEN_MAX_CONCURRENCY` | `min(NumCPU, 4)` | Renders running at once. |
| `PDFGEN_RENDER_TIMEOUT` | `30s` | Bound for one render. |
| `PDFGEN_ASSET_WAIT` | `5s` | Wait for remote images and fonts; a timeout logs and prints anyway. |
| `PDFGEN_MAX_BODY_BYTES` | `5 MiB` | Largest request body. |
| `PDFGEN_FILE_TTL` | `15m` | Download link lifetime. |
| `PDFGEN_FILE_MAX_BYTES` | `256 MiB` | Memory budget for published PDFs; the oldest are evicted. |
| `PDFGEN_PUBLIC_BASE_URL` | derived from the request | Base URL of the download links. Set it behind a proxy. |
| `PDFGEN_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error`. |

The service refuses to start when `PDFGEN_API_KEY` is empty and
`PDFGEN_ALLOW_NO_AUTH` is not `true`.

## HTTP contract

### `POST /v1/pdf/convert/from/html`

Header `x-api-key: <PDFGEN_API_KEY>`. The alias `api-key` is accepted too.

Body: `application/x-www-form-urlencoded`, `multipart/form-data`, or
`application/json` with the same field names.

| Field | Default | Meaning |
| --- | --- | --- |
| `html` | — (required) | The document to print, already rendered. |
| `name` | `document.pdf` | Download file name; `.pdf` is appended when missing. |
| `paperSize` | `Letter` | `Letter`, `Legal`, `Tabloid`/`Ledger`, `A3`, `A4`, `A5`. |
| `orientation` | `Portrait` | `Portrait` or `Landscape`. |
| `margins` | `0` | CSS margin shorthand: 1 to 4 lengths separated by spaces or commas. Units `px` (default), `mm`, `cm`, `in`, `pt`. Example: `5px`, `0`, `10mm 5mm`. |
| `printBackground` | `false` | Keep background colours and images. |
| `preferCSSPageSize` | `false` | Let the `@page` rule win over `paperSize`. |
| `scale` | browser default | `0.1` to `2`. |
| `async` | `false` | Only `false` is supported; `true` is rejected with `async_not_supported`. |

Success (`200`):

```json
{
  "url": "http://localhost:8080/files/9f2c...c1.pdf",
  "name": "Invoice.pdf",
  "error": false,
  "status": 200,
  "duration": 128,
  "expiresIn": 900
}
```

`duration` is milliseconds; `expiresIn` is seconds until the link stops working.

Error (any non 200):

```json
{ "error": true, "status": 400, "code": "invalid_papersize", "message": "paperSize: unknown paper size \"A2\": ..." }
```

| Status | Code | When |
| --- | --- | --- |
| 400 | `missing_html` | `html` is absent or blank. |
| 400 | `invalid_<field>` | A parameter could not be parsed. |
| 400 | `async_not_supported` | `async=true`. |
| 400 | `invalid_body` | The body is not parseable in its declared encoding. |
| 400 | `invalid_request` | The body could not be read at all. |
| 401 | `unauthorized` | Missing or wrong `x-api-key`. |
| 404 | `file_not_found` | The download link expired or never existed. |
| 413 | `body_too_large` | Body over `PDFGEN_MAX_BODY_BYTES`. |
| 415 | `unsupported_media_type` | Content-Type outside the three supported encodings. |
| 415 | `invalid_content_type` | The Content-Type header cannot be parsed. |
| 500 | `render_failed` | Chromium failed to print. |
| 500 | `store_failed` | The PDF could not be published for download. |
| 500 | `internal_error` | The request handler failed unexpectedly. |
| 503 | `busy` | `PDFGEN_MAX_CONCURRENCY` renders already running; `Retry-After: 5`. |
| 503 | `browser_unavailable` | `/healthz` when no browser is attached. |
| 504 | `render_timeout` | The render exceeded `PDFGEN_RENDER_TIMEOUT`. |

### `GET /files/{id}`

Serves the PDF as `application/pdf` with `Content-Disposition: inline`. The id
is a 128 bit random value and the entry disappears after `PDFGEN_FILE_TTL`. No
API key is required here, because the caller only has the URL.

### `GET /healthz`

`200` with `{"status":"ok","browser":"ok","version":"..."}` while a browser is
attached, `503` with `browser_unavailable` otherwise.

## Usage example

```sh
curl -s -X POST http://localhost:8080/v1/pdf/convert/from/html \
  -H "x-api-key: $PDFGEN_API_KEY" \
  --data-urlencode 'html=<html><body><h1>Hello</h1></body></html>' \
  --data "name=document.pdf" \
  --data "paperSize=Letter" \
  --data "orientation=Portrait" \
  --data "margins=5px" \
  --data "printBackground=true" \
  --data "async=false"
```

Or send a file:

```sh
curl -s -X POST http://localhost:8080/v1/pdf/convert/from/html \
  -H "x-api-key: $PDFGEN_API_KEY" \
  --data-urlencode "html@testdata/comprobante-pago.html" \
  --data "name=document.pdf" \
  --data "margins=5px" \
  --data "paperSize=Letter" \
  --data "orientation=Portrait" \
  --data "printBackground=true" \
  --data "async=false"
```

The response carries `url`; download it with a second `GET`:

```sh
curl -sS -o document.pdf "http://localhost:8080/files/<id>.pdf"
```

## Deployment notes

- The container listens on `8080` and exposes `/healthz`; use it for the
  platform or load balancer health check.
- Behind a reverse proxy or public domain set
  `PDFGEN_PUBLIC_BASE_URL=https://pdf.example.com` (no trailing slash) so the
  returned download links point to the public address.
- Generated PDFs live in memory and download links are tied to the instance
  that created them. Run one replica, or configure sticky routing, unless the
  store is shared separately.
- Chromium needs shared memory. Give the container `shm_size: 1gb` or set
  `PDFGEN_CHROME_FLAGS=--disable-dev-shm-usage` when the default 64 MB
  `/dev/shm` cannot be increased.
- **Coolify**: deploy the repository as an Application with the Dockerfile
  build pack (port `8080`, health check `GET /healthz`), or as a Docker Compose
  application using `docker-compose.yml`. Set `PDFGEN_API_KEY` and
  `PDFGEN_PUBLIC_BASE_URL` in the resource environment. For Compose, add the
  domain with the internal container port as suffix
  (`https://pdf.example.com:8080`); do not publish a host port because the
  platform proxy routes on the internal Docker network.

## Tests

```sh
go test ./...                                  # unit tests, no browser needed
PDFGEN_INTEGRATION=1 PDFGEN_CHROME_PATH=/usr/bin/chromium \
  go test ./internal/pdfgen -run Integration   # real Chromium renders
```

The integration tests assert the PDF header and trailer, the page geometry
(Letter is 612x792 points, A4 landscape is about 841.9x595.3) and that the
sample template in `testdata/` fits on one page.

## Security

- **The API key is the trust boundary.** Whoever holds it can make the service
  render any HTML, including HTML that reaches the network. Restrict egress if
  that matters, and never run with `PDFGEN_ALLOW_NO_AUTH` in production.
- **`--no-sandbox`** is on by default because most containers cannot set up the
  Chromium sandbox. Set `PDFGEN_CHROME_NO_SANDBOX=false` where the platform
  allows it; the process renders untrusted markup by design.
- **Download links are unauthenticated but unguessable** (128 bit ids) and
  expire. Do not put confidential documents behind a longer TTL than needed.

## Known limits

- `async=true` is rejected rather than half supported: a client that read `url`
  immediately would get a 404.
- Header/footer templates, page ranges and per-side margin asymmetries beyond
  the CSS shorthand are not exposed.
- Remote assets (images, fonts) need egress from the container; without it the
  PDF prints without them and the service logs a warning.
- The service keeps generated PDFs in memory. It is not a document archive.

## Layout

```
cmd/pdfgen          command, flags, healthcheck probe, graceful shutdown
internal/config     environment configuration and validation
internal/pdfgen     render options and the Chromium engine
internal/filestore  in-memory published PDFs with TTL and eviction
internal/httpapi    routes, API key guard, limits, error envelope
testdata            sample template used by the integration tests
```
