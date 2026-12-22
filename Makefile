VERSION := $(shell perl -ne 'print $$1 if /"version": "(.*)"/' mygo.json)
ARCH := $(shell go env GOARCH)
CORE := go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)"

.PHONY: core app check

# The core alone, for this machine.
core:
	CGO_ENABLED=0 $(CORE) -o bin/midwatch ./cmd/midwatch

# The app with its core inside, for one Mac architecture: make app ARCH=amd64
app:
	CGO_ENABLED=0 GOOS=darwin GOARCH=$(ARCH) $(CORE) -o resources/darwin-$(ARCH)/bin/midwatch ./cmd/midwatch
	go tool mygo build -platform darwin/$(ARCH) $(FLAGS)

check:
	@test -z "$$(gofmt -l .)" || { gofmt -d .; exit 1; }
	go vet ./...
	go test -race ./...
