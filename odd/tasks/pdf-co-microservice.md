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
| T1 | S2, S7 | inline: module, config loader, PDF option parsing | work unit 1 |
| T2 | S4, S6 | inline: chromedp renderer engine | work unit 2 |
| T3 | S3 | inline: in-memory PDF store with TTL | work unit 2 |
| T4 | S1, S3, S8 | inline: HTTP API, auth, limits, handlers | work unit 3 |
| T5 | S1..S8 | inline: container, compose, README, testdata | work unit 4 |
| T6 | all | inline: build, vet, unit + Chromium render check | — |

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
