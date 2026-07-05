GO ?= go
GOBIN ?= $(HOME)/.local/bin
BUILD_DIR ?= /tmp/symphony-go-build
BINARY ?= symphony

.PHONY: test race vet build fmt-check tidy-check diff-check verify install-local codex-schema-check all

test:
	$(GO) test ./...

race:
	$(GO) test -race ./...

vet:
	$(GO) vet ./...

build:
	mkdir -p "$(BUILD_DIR)"
	$(GO) build -o "$(BUILD_DIR)/$(BINARY)" ./cmd/symphony

fmt-check:
	@test -z "$$(gofmt -l $$(find . -name '*.go' -not -path './log/*'))"

tidy-check:
	@tmp="$$(mktemp -d)"; \
	cp go.mod go.sum "$$tmp/"; \
	$(GO) mod tidy; \
	diff -u "$$tmp/go.mod" go.mod; \
	diff -u "$$tmp/go.sum" go.sum; \
	rm -rf "$$tmp"

diff-check:
	git diff --check

verify: fmt-check tidy-check test race vet diff-check build

install-local:
	GOBIN="$(GOBIN)" $(GO) install ./cmd/symphony

codex-schema-check:
	./scripts/check-codex-schema.sh

all: verify
