.PHONY: build run test lint clean preview window

VERSION ?= dev
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo "none")
DATE    ?= $(shell date -u +"%Y-%m-%dT%H:%M:%SZ")
LDFLAGS  = -s -w \
           -X github.com/Jules-Solutions/jules-installer/pkg/version.Version=$(VERSION) \
           -X github.com/Jules-Solutions/jules-installer/pkg/version.Commit=$(COMMIT) \
           -X github.com/Jules-Solutions/jules-installer/pkg/version.BuildDate=$(DATE)

build:
	go build -ldflags "$(LDFLAGS)" -o bin/jules-setup ./cmd/jules-setup

run:
	go run ./cmd/jules-setup

test:
	go test ./...

lint:
	golangci-lint run ./...

clean:
	rm -rf bin/

# The guided installer's window, without the engine (internal/guidemo replays a run).
# preview: the page in a browser at http://127.0.0.1:8471/?scene=<page>&a=du|sie
preview:
	go run ./cmd/gi-preview -serve 127.0.0.1:8471

# window: the real WebView2 window (Windows); the manifest is embedded first.
window:
	go run ./tools/winres -manifest build/windows/jules-installer.exe.manifest cmd/gi-preview
	CGO_ENABLED=0 go build -tags desktop,production,wv2runtime.error -ldflags "-H windowsgui" -o bin/gi-preview.exe ./cmd/gi-preview
