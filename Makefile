# Raygent. Standard library Go, Sol's SDK and one TOML parser; no Node, no UI build step.
GO ?= go
EXE := $(shell $(GO) env GOEXE)
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -X github.com/apv022/raygent/internal/version.Version=$(VERSION)

.PHONY: check build dev browser-test coder-smoke alfred-smoke terminal-smoke evals evals-box evals-fixture package package-voice apk clean

# gofmt + go vet + tests with -race. Must pass before a change is done.
check:
	@out=$$(gofmt -l $$(git ls-files -co --exclude-standard '*.go')); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	$(GO) vet ./...
	$(GO) test -race ./...

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o bin/raygent$(EXE) ./cmd/raygent

# The UI against an in-memory Sol and a scripted fake core (no model, no daemon).
dev:
	$(GO) run ./cmd/raygent-dev

# The end-to-end Coder proof on the real core with a scripted mock model (scripts/coder-smoke.sh).
coder-smoke:
	scripts/coder-smoke.sh

# The end-to-end Alfred-parity proof: grants, web, Sol Tasks/Calendar, skills (scripts/alfred-smoke.sh).
alfred-smoke:
	scripts/alfred-smoke.sh

# Acceptance scenarios on the real app with flawed mock models; prints what got done
# (docs/EVALS.md). ARGS holds flags, such as ARGS="-run shell,batch -keep".
evals:
	$(GO) run ./internal/evals/run $(ARGS)

# The scenarios that need rootless Podman.
evals-box:
	internal/evals/box.sh $(ARGS)

# Folders written by this version, for the upgrade scenarios of later ones: OUT=folder.
evals-fixture:
	$(GO) run ./internal/evals/run -fixture $(OUT)

# One packaged executable, headless terminal and Web with shared live history.
terminal-smoke:
	scripts/terminal-smoke.sh

# Every */test/index.html in headless Firefox ($$SOL_BROWSER, else ~/.local/opt/firefox).
browser-test:
	$(GO) run ./cmd/browsertest

# build/raygent-app/: a directory `sol app install build/raygent-app` accepts: app.json, the
# raygent binary its exec names, and icon.svg. Cross-build with GOOS/GOARCH.
package:
	mkdir -p build/raygent-app
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o build/raygent-app/raygent$(EXE) ./cmd/raygent
	@if [ "$$($(GO) env GOOS)" = darwin ]; then \
		echo "raygent-box: the same Raygent for Linux, which runs inside the containers"; \
		CGO_ENABLED=0 GOOS=linux $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o build/raygent-app/raygent-box ./cmd/raygent; fi
	sed 's/"exec": "raygent"/"exec": "raygent$(EXE)"/' app.json > build/raygent-app/app.json
	cp ui/icon.svg build/raygent-app/icon.svg
	@echo "Install with: sol app install build/raygent-app"

# Native release-builder target: the engines and pinned models are packaged alongside Raygent.
package-voice: package
	scripts/vendor-voice.sh build/raygent-app/voice

# android/build/raygent.apk is built later (android/).
apk:
	android/build.sh

clean:
	rm -rf bin build android/build
