# pdfgen — HTML to PDF microservice

A small Go service that turns an HTML document into a PDF and publishes the
result behind a short lived download URL. It replaces the
`https://api.pdf.co/v1/pdf/convert/from/html` call in the n8n workflow
`Envio Comprobante de Pago` without changing the workflow's shape: same path,
same parameters, same `url` in the response.

The engine is headless Chromium (`chromedp`), so a document keeps the layout it
has in a browser: flexbox, `@page`, `box-shadow` and `print-color-adjust: exact`
all behave as they do when a user prints the page.

## The workflow it replaces

```
n8n before
  Webhook -> Genera comprobante en HTML -> pdf.co -> GET <url> -> base64 -> WhatsApp

n8n after
  Webhook -> Genera comprobante en HTML -> pdfgen  -> GET <url> -> base64 -> WhatsApp
```

Only the URL of the HTTP node changes. Everything else — status codes, the
`url` field, the second download, the base64 step — stays the same.

## HTTP contract

### `POST /v1/pdf/convert/from/html`

Header `x-api-key: <PDFGEN_API_KEY>`. The alias `api-key` is accepted too.

Body: `application/x-www-form-urlencoded` (what pdf.co and n8n use),
`multipart/form-data`, or `application/json` with the same field names.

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
  "name": "Comprobante de Pago.pdf",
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
is a 128 bit random value and the entry disappears after `PDFGEN_FILE_TTL`, the
same protection pdf.co gives its links. No API key is required here, because the
caller only has the URL.

### `GET /healthz`

`200` with `{"status":"ok","browser":"ok","version":"..."}` while a browser is
attached, `503` with `browser_unavailable` otherwise.

## Migrating the n8n workflow

1. Deploy the service and keep `PDFGEN_API_KEY` somewhere safe.
2. In the `generacion de pdf` HTTP Request node, change only the URL to
   `http(s)://<host>/v1/pdf/convert/from/html`.
3. Replace the `x-api-key` header value with your `PDFGEN_API_KEY`.
4. Keep the body as it is. The node already sends `html`, `name`, `margins`,
   `paperSize`, `orientation`, `printBackground` and `async`.
5. Leave the download node, the base64 conversion and the WhatsApp nodes alone.

The next request shows `duration` in the response, which is the render time the
previous provider reported as well.

## Configuration

Everything comes from the environment; nothing sensitive is in the repository or
the image.

| Variable | Default | Meaning |
| --- | --- | --- |
| `PDFGEN_ADDR` | `:8080` | Listen address. |
| `PDFGEN_API_KEY` | — (required) | Value callers send in `x-api-key`. |
| `PDFGEN_ALLOW_NO_AUTH` | `false` | Development only: run without a key. |
| `PDFGEN_CHROME_PATH` | chromedp lookup | Chromium binary. |
| `PDFGEN_CHROME_WS_URL` | — | Attach to a running browser; wins over `PDFGEN_CHROME_PATH`. |
| `PDFGEN_CHROME_FLAGS` | — | Extra flags, space separated. |
| `PDFGEN_CHROME_NO_SANDBOX` | `true` | Adds `--no-sandbox`. |
| `PDFGEN_MAX_CONCURRENCY` | `min(NumCPU, 4)` | Renders running at once. |
| `PDFGEN_RENDER_TIMEOUT` | `30s` | Bound for one render. |
| `PDFGEN_ASSET_WAIT` | `5s` | Wait for remote images and fonts; a timeout logs and prints anyway. |
| `PDFGEN_MAX_BODY_BYTES` | `5 MiB` | Largest request body. |
| `PDFGEN_FILE_TTL` | `15m` | Download link lifetime. |
| `PDFGEN_FILE_MAX_BYTES` | `256 MiB` | Memory budget for published PDFs; the oldest are evicted. |
| `PDFGEN_PUBLIC_BASE_URL` | derived from the request | Base URL of the download links. |
| `PDFGEN_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error`. |

The service refuses to start when `PDFGEN_API_KEY` is empty and
`PDFGEN_ALLOW_NO_AUTH` is not `true`. `.env.example` lists every variable with a
safe default; copy it to `.env` and fill in `PDFGEN_API_KEY`.

## Deploy on Coolify

The service is one container (Go binary plus Chromium); it needs no database
and no volume, because generated PDFs live in memory until `PDFGEN_FILE_TTL`
expires.

### Application with the Dockerfile build pack

1. In Coolify create **New resource → Application** from this Git repository,
   branch `main`.
2. Build pack: **Dockerfile** (`/Dockerfile`, base directory `/`).
3. Ports exposes: `8080`.
4. Health check: HTTP `GET /healthz` on port `8080` (the image also carries a
   Docker `HEALTHCHECK` on the same endpoint).
5. Set the environment variables:
   - `PDFGEN_API_KEY` — required; shared secret callers send in `x-api-key`.
   - `PDFGEN_PUBLIC_BASE_URL` — public `https://` URL of the app, without a
     trailing slash. When empty the download link is built from the request
     `Host` header, which breaks behind some proxies.
   - `PDFGEN_CHROME_FLAGS=--disable-dev-shm-usage` — recommended when the
     platform keeps the default 64 MB `/dev/shm`; Chromium can crash on large
     pages without it.
   - `PDFGEN_MAX_CONCURRENCY=2` — good starting point on a 2 GB instance.
6. Deploy and check that `https://<domain>/healthz` returns
   `{"status":"ok","browser":"ok",...}`. A `503 browser_unavailable` means
   Chromium did not start; check the container logs and take a look at the
   `/dev/shm` note above.

### Docker Compose resource

`docker-compose.yml` is ready for Coolify: it builds the same Dockerfile,
exposes port `8080` only on the internal Docker network, sets `shm_size: 1gb`,
a 2 GB memory limit, a Docker healthcheck and every `PDFGEN_*` variable. Use
**New resource → Docker Compose** from the repository, set `PDFGEN_API_KEY` and
`PDFGEN_PUBLIC_BASE_URL` in the resource environment, then open **Domains →
Add domain**, choose the `pdfgen` service and enter the public URL with the
internal port as the suffix, for example `https://pdfgen.example.com:8080`.
The public URL never shows `:8080`; the suffix only tells the Coolify proxy
which container port receives the request.

Do not add a `ports:` entry: it would bind host port 8080 on the server and fail
with `port is already allocated` when something else already uses it. With
`shm_size: 1gb` the `--disable-dev-shm-usage` flag is not needed.

### After deploy

Point the n8n `generacion de pdf` node to
`https://<domain>/v1/pdf/convert/from/html`, replace its `x-api-key` header
with `PDFGEN_API_KEY`, and leave the body and the following nodes untouched.
The container needs outbound HTTPS for the remote logo in the receipt template.

## Running it

### Docker

```sh
export PDFGEN_API_KEY="$(openssl rand -hex 32)"
docker compose -f docker-compose.yml -f docker-compose.local.yml up --build
```

`docker-compose.local.yml` publishes port `8080` on the host; the base
`docker-compose.yml` keeps the port internal for Coolify's proxy.

Compose also reads a `.env` file next to `docker-compose.yml` if you prefer one;
create it yourself, it is ignored by git.

### Local

Needs Chromium on the machine.

```sh
PDFGEN_API_KEY=dev PDFGEN_CHROME_PATH=/usr/bin/chromium go run ./cmd/pdfgen
```

### A request

```sh
curl -s -X POST http://localhost:8080/v1/pdf/convert/from/html \
  -H "x-api-key: $PDFGEN_API_KEY" \
  --data-urlencode "html@testdata/comprobante-pago.html" \
  --data "name=Comprobante de Pago.pdf" \
  --data "margins=5px" \
  --data "paperSize=Letter" \
  --data "orientation=Portrait" \
  --data "printBackground=true" \
  --data "async=false"
```

## Tests

```sh
go test ./...                                  # unit tests, no browser needed
PDFGEN_INTEGRATION=1 PDFGEN_CHROME_PATH=/usr/bin/chromium \
  go test ./internal/pdfgen -run Integration   # real renders
```

The integration tests assert the PDF header and trailer, the page geometry
(Letter is 612x792 points, A4 landscape is about 841.9x595.3) and that the real
receipt template fits on one page. `testdata/comprobante-pago.html` is the
workflow's template with sample values, so the fidelity check runs against the
design that is actually sent to customers.

## Security

- **Rotate the keys in the n8n export.** `Envio Comprobante de Pago.json`
  contains a pdf.co API key and two Evolution API keys in clear text, and the
  webhook has no authentication. Treat all three as compromised. The export is
  ignored by git for the same reason.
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
- Remote assets (the receipt logo is hosted elsewhere) need egress from the
  container; without it the PDF prints without the image and the service logs a
  warning.
- The service keeps generated PDFs in memory. It is not a document archive.

## Layout

```
cmd/pdfgen          command, flags, healthcheck probe, graceful shutdown
internal/config     environment configuration and validation
internal/pdfgen     render options and the Chromium engine
internal/filestore  in-memory published PDFs with TTL and eviction
internal/httpapi    routes, API key guard, limits, error envelope
testdata            the workflow's template with sample values
```

The feature record with its specs, tasks and log lives in
`odd/tasks/pdf-co-microservice.md`.
