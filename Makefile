GO ?= go

.PHONY: test race vet build all

test:
	$(GO) test ./...

race:
	$(GO) test -race ./...

vet:
	$(GO) vet ./...

build:
	$(GO) build ./cmd/symphony

all: test race vet build
