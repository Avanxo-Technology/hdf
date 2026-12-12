# hdf CLI. `make install` puts hdf and the Linux binaries the agent container
# mounts into $(HDF_CONFIG_DIR)/bin (default ~/.config/hdf/bin), and the
# tracker adapters into $(HDF_CONFIG_DIR)/adapters. Then it installs again the
# organization packs added with `hdf org add`, which build against this source.
HDF_CONFIG_DIR ?= $(HOME)/.config/hdf
BIN := $(HDF_CONFIG_DIR)/bin
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build install test test-docker e2e vet

build:
	go build -trimpath -ldflags '$(LDFLAGS)' -o dist/hdf .
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o dist/hdf-linux-arm64 .
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o dist/hdf-linux-amd64 .

install: build
	mkdir -p $(BIN)
	install -m 0755 dist/hdf dist/hdf-linux-arm64 dist/hdf-linux-amd64 $(BIN)/
	scripts/stage-plugins.sh $(HDF_CONFIG_DIR)/plugins
	scripts/build-adapters.sh $(HDF_CONFIG_DIR)/adapters
	pwd > $(HDF_CONFIG_DIR)/source
	HDF_CONFIG_DIR=$(HDF_CONFIG_DIR) $(BIN)/hdf org sync
	@echo "installed in $(BIN). Add it to PATH: export PATH=\"$(BIN):\$$PATH\""

vet:
	gofmt -l . | (! grep .)
	go vet ./...

test: vet
	go test ./...

# Shared infrastructure against the local Docker (hdftest-* names).
test-docker:
	HDF_DOCKER_TESTS=1 go test -count=1 -run Docker ./internal/infra/

# Whole flow on a copy of a gosite project: test/e2e.sh PROJECT_DIR
e2e: build
	./test/e2e.sh $(PROJECT)
