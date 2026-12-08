# PDF generation microservice (pdf.co drop-in replacement)

Service: Go HTTP microservice that converts HTML to PDF and replaces the
`POST https://api.pdf.co/v1/pdf/convert/from/html` hop in the n8n workflow
`Envio Comprobante de Pago`.

## Specs

- **S1** — "lo que quiero crear es un microservicio el cual remplaze la funcion
  que realiza https://app.pdf.co/ de que recibe el template y regresa el pdf"
- **S2** — "el microservicio lo quiero crear en Go"
- **S3** — Drop-in contract, as used by the n8n node today:
  `POST /v1/pdf/convert/from/html`, `Content-Type: application/x-www-form-urlencoded`,
  header `x-api-key`, body fields `html`, `name`, `margins`, `paperSize`,
  `orientation`, `printBackground`, `async`. Success response is JSON carrying a
  `url` that the caller downloads with a second `GET` (the workflow does exactly
  this before base64-encoding the PDF for WhatsApp). The URL must be served by
  this service and expire.
- **S4** — Rendering fidelity with the existing template, which uses flexbox,
  `@page`, `print-color-adjust: exact`, gradients and `box-shadow`
  ("Genera comprobante en HTML" node). Engine: embedded headless Chromium
  (chromedp), with an option to attach to a remote DevTools endpoint.
- **S5** — The caller sends already-rendered HTML on every request; the service
  stores no templates and performs no expression evaluation.
- **S6** — `printBackground=true` must preserve background colours, matching
  pdf.co's behaviour with the current CSS.
- **S7** — Credentials never live in code or the repository: `API_KEY` arrives
  through the environment. The API keys present in the n8n export
  (`Envio Comprobante de Pago.json`) are treated as already exposed.
- **S8** — `async=true` is not supported and must fail loudly with a documented
  error, never silently return an unusable URL.

## Tasks

| ID | Specs | Route | Commit |
| --- | --- | --- | --- |
| T1 | S2, S7 | inline: module, config loader, PDF option parsing | `da82529` |
| T2 | S4, S6 | inline: chromedp renderer engine | `4eb2c89` |
| T3 | S3 | inline: in-memory PDF store with TTL | `4eb2c89` |
| T4 | S1, S3, S8 | inline: HTTP API, auth, limits, handlers | `20cb4c3` |
| T5 | S1..S8 | inline: container, compose, README, testdata | `1a43453` |
| T6 | all | inline: build, vet, unit + Chromium render check | `293eafe` |

## Log

- **L1 (user, verbatim)** — "utiliza las herramientas de REA que ya tenemos el
  cual es el conjunto de herramientas para ingenieria inversa la cuestion es que
  quiero que analices el archivo Envio Comprobante de Pago.json que esta en la
  carpeta para que comprendas el flujo que ejecutamos lo que quiero crear es un
  microservicio el cual remplaze la funcion que realiza https://app.pdf.co/ de
  que recibe el template y regresa el pdf el microservicio lo quiero crear en Go"
- **L2 (user decisions)** — Engine: embedded headless Chromium (chromedp).
  Contract: strict pdf.co drop-in only, returning `{"url": ...}` plus a TTL'd
  file endpoint. Templates: raw HTML per request, no server-side templates.
- **L3 (analysis)** — Reverse engineering of the export: Webhook →
  "Genera comprobante en HTML" → "generacion de pdf" (pdf.co) → download URL →
  base64 → WhatsApp per `empresa_unique_id`. pdf.co request uses
  `margins=5px`, `paperSize=Letter`, `orientation=Portrait`,
  `printBackground=true`, `async=false`.
- **L4 (analysis)** — Known discrepancy upstream: the template CSS declares
  `@page { size: A4 portrait; margin: 15mm }` while the pdf.co call requests
  Letter with 5px margins. pdf.co's `paperSize` wins today; the service keeps
  that behaviour (CSS page size only wins when `preferCSSPageSize` is set).
- **L5 (evidence)** — End to end run of the built binary with Chromium
  141 (`/snap/bin/chromium`), listening on 127.0.0.1:18080, with the exact
  parameters of the `generacion de pdf` node and
  `testdata/comprobante-pago.html`: `200` in 2.58 s, response
  `{"url":"http://127.0.0.1:18080/files/<id>.pdf","name":"Comprobante de
  Pago.pdf","error":false,"status":200,"duration":2581,"expiresIn":120}`.
  The download answered `200 application/pdf` with
  `Content-Disposition: inline; filename="Comprobante de Pago.pdf"`, 541 679
  bytes, header `%PDF-1.4`, trailer `%%EOF`, `/MediaBox [0 0 612 792]`
  (Letter), `/Count 1` page. Rendered to PNG at 60 dpi the receipt matches the
  template: remote logo loaded, blue accent bar, card shadows, green
  `LIQUIDADO` pill (print backgrounds preserved), `$1500.00`, the sample
  client, service and date.
- **L6 (evidence)** — Same run: `401 unauthorized` without the key,
  `400 async_not_supported` for `async=true`, `404 file_not_found` for an
  unknown file id, `-healthcheck` exit code 0, and no `ERROR` lines in the
  structured log.
- **L7 (evidence)** — `go vet ./...` clean, `gofmt -l .` clean,
  `go test ./...` green (config, pdfgen, filestore, httpapi), and the three
  Chromium integration tests green at 60 s render timeout: A4 landscape
  `/MediaBox` 841.9x595.3 and the receipt on one Letter page of at least 8 KiB.
  `-race` was not available: the machine has no `gcc` for cgo.
- **L8 (verification)** — Independent read-only verification (gentle-ai-verify)
   reported PASS on S1 to S8 with no blocker, having re-run build, vet, gofmt,
  the unit suite and three real Chromium renders, and having probed a live
  instance: refusing to start without a key, 401 for a wrong key, no CRLF
  injection through `name`, `../../etc/passwd` resolving to `passwd.pdf`, 413
  over the body limit, 503 `busy` plus `Retry-After` with one slot,
  `X-Forwarded-Proto: javascript` falling back to `http`, 404 for an unknown
  file id, `-healthcheck` exit 0 and exit 0 on SIGTERM.
  Its advisories were fixed in `293eafe` (the README error table was missing
  `invalid_content_type`, `invalid_request` and `internal_error`, and the
  `api-key` header alias was neither documented nor covered), or accepted as
  notes: `crypto/subtle.ConstantTimeCompare` still leaks the key length, which
  is standard Go practice and not exploitable here.
- **L9 (review switch)** — `gentle-ai review mode status` reads on.
  `gentle_review` assess over the committed range `da82529..HEAD` returned
  `risk: medium`, `nativeRisk: medium`, `reviewDue: false`,
  `reviewDueReason: under_budget`, 16 paths and 3350 changed lines, so no
  native review transaction was started.
- **L10 (limitation)** — `-race` could not run: the machine has no C compiler
  for cgo. The concurrency paths (semaphore, store under mutex) are covered by
  ordinary tests only.
