VERSION := $(shell perl -ne 'print $$1 if /"version": "(.*)"/' mygo.json)
ARCH := $(shell go env GOARCH)
CORE := go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)"

.PHONY: core app check release

# The core alone, for this machine.
core:
	CGO_ENABLED=0 $(CORE) -o bin/midwatch ./cmd/midwatch

# The app with its core inside, for one Mac architecture: make app ARCH=amd64
app: FLAGS ?= -skip-dmg
app:
	CGO_ENABLED=0 GOOS=darwin GOARCH=$(ARCH) $(CORE) -o resources/darwin-$(ARCH)/bin/midwatch ./cmd/midwatch
	go tool mygo build -platform darwin/$(ARCH) $(FLAGS)

check:
	@test -z "$$(gofmt -l .)" || { gofmt -d .; exit 1; }
	go vet ./...
	go test -race ./...

# Both disk images and the signed updates, notarized and uploaded to a draft
# release. It needs the Developer ID, asc, and the key that signs updates.
release: export NOTARIZE = 1
release: export MYGO_UPDATER_PRIVATE_KEY = $(shell cat ~/.config/midwatch-release/mygo-update.key)
release: export GH_TOKEN = $(shell gh auth token)
release: check
	$(MAKE) app ARCH=arm64 FLAGS=-upload
	$(MAKE) app ARCH=amd64 FLAGS=-upload
