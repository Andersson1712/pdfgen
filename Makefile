.PHONY: build test integration vet run docker clean

BINARY := pdfgen
VERSION ?= dev

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -o $(BINARY) ./cmd/pdfgen

test:
	go test ./...

integration:
	PDFGEN_INTEGRATION=1 go test ./internal/pdfgen -run Integration -v

vet:
	go vet ./...
	gofmt -l .

run:
	go run ./cmd/pdfgen

docker:
	docker compose up --build

clean:
	rm -f $(BINARY)
