# Raygent. Standard library Go, Sol's SDK and one TOML parser; no Node, no UI build step.
GO ?= go
EXE := $(shell $(GO) env GOEXE)
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -X github.com/apv022/raygent/internal/version.Version=$(VERSION)

.PHONY: check build package apk clean

# gofmt + go vet + tests with -race. Must pass before a change is done.
check:
	@out=$$(gofmt -l $$(git ls-files -co --exclude-standard '*.go')); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	$(GO) vet ./...
	$(GO) test -race ./...

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o bin/raygent$(EXE) ./cmd/raygent

clean:
	rm -rf bin build android/build
