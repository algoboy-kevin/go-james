# Thin wrapper. Build settings live in this file; release and snapshot stamp a
# version. There is no release script yet (D11 is open), so those targets build
# a stamped binary and stop there.
.PHONY: build test release snapshot

# The release version comes from the nearest tag, not from a guess: with no tag
# yet (D11 open) the stamp is empty and Version() falls back to build info.
VERSION ?= $(shell git describe --tags --abbrev=0 2>/dev/null || true)

build:
	GOFLAGS=-mod=readonly go build -o james ./cmd/james

test:
	GOFLAGS=-mod=readonly go test -p 1 -count=1 ./...

release:
	GOFLAGS=-mod=readonly go build -ldflags "-s -w -X github.com/algoboy-kevin/go-james/internal/version.stamped=$(VERSION)" -o james ./cmd/james

snapshot:
	GOFLAGS=-mod=readonly go build -ldflags "-s -w -X github.com/algoboy-kevin/go-james/internal/version.stamped=snapshot-$(shell git describe --always --dirty 2>/dev/null || true)" -o james ./cmd/james