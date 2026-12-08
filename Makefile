# datatui developer tasks. Run `make help` for a list.

GO        ?= go
BIN       ?= bin/datatui
VERSION   ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS   := -s -w -X main.version=$(VERSION)
FUZZTIME  ?= 30s
PKGS      := ./...
PYTHON    ?= python3

.PHONY: help build test test-short fuzz lint e2e bench demo screenshots clean

help: ## Show this help
	@grep -E '^[a-zA-Z0-9_-]+:.*## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*## "}; {printf "  %-12s %s\n", $$1, $$2}'

build: ## Build the datatui binary into bin/
	$(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN) .

test: ## Run all tests with the race detector
	$(GO) test -race $(PKGS)

test-short: ## Run fast tests only (skips heavy e2e cases)
	$(GO) test -short $(PKGS)

fuzz: ## Run every fuzz target for FUZZTIME (default 30s) each
	@set -e; for pkg in $$($(GO) list $(PKGS)); do \
		for f in $$($(GO) test -list '^Fuzz' $$pkg | grep '^Fuzz' || true); do \
			echo "==> $$pkg $$f ($(FUZZTIME))"; \
			$(GO) test -run '^$$' -fuzz "^$$f$$" -fuzztime $(FUZZTIME) $$pkg; \
		done; \
	done

lint: ## gofmt check, go vet and staticcheck
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	$(GO) vet $(PKGS)
	$(GO) run honnef.co/go/tools/cmd/staticcheck@latest $(PKGS)

e2e: ## Run end-to-end tests (real binary in a pseudo-terminal)
	$(GO) test -race -count=1 -v ./e2e/

bench: ## Run benchmarks
	$(GO) test -run '^$$' -bench . -benchmem $(PKGS)

demo: build ## Stream fake logs into datatui
	$(GO) run ./cmd/loggen -rate 2000 -format mixed | ./$(BIN)

screenshots: build ## Regenerate README screenshots and demo GIF (see docs/screenshots.md)
	$(PYTHON) -I scripts/screenshot.py
	$(PYTHON) -I scripts/screenshot.py --demo

clean: ## Remove build output
	rm -rf bin/ dist/ coverage.out
