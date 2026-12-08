# syntax=docker/dockerfile:1

# ---- build -------------------------------------------------------------------
FROM golang:1.25-bookworm AS build

WORKDIR /src

# Dependencies first, so a source change does not refetch the module cache.
COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal

ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath \
      -ldflags="-s -w -X main.version=${VERSION}" \
      -o /out/pdfgen ./cmd/pdfgen

# ---- runtime -----------------------------------------------------------------
# Debian ships Chromium with the system libraries it needs, which keeps the
# runtime image honest: the PDF engine is the same browser a user prints with.
FROM debian:bookworm-slim

RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      chromium \
      ca-certificates \
      fonts-liberation \
      fonts-dejavu-core \
 && rm -rf /var/lib/apt/lists/*

COPY --from=build /out/pdfgen /usr/local/bin/pdfgen

# A non-root user whose home holds Chromium's temporary profile.
RUN useradd --create-home --uid 10001 --shell /usr/sbin/nologin pdfgen

ENV PDFGEN_ADDR=:8080 \
    PDFGEN_CHROME_PATH=/usr/bin/chromium \
    PDFGEN_CHROME_NO_SANDBOX=true \
    PDFGEN_LOG_LEVEL=info \
    HOME=/home/pdfgen

USER pdfgen
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 \
  CMD ["/usr/local/bin/pdfgen", "-healthcheck"]

ENTRYPOINT ["/usr/local/bin/pdfgen"]
