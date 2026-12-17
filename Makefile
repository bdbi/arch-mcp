GO ?= go
BUILD_DIR ?= build

.PHONY: build helper package
build:
	mkdir -p "$(BUILD_DIR)"
	CGO_ENABLED=0 $(GO) build -trimpath -o "$(BUILD_DIR)/arch-mcp" ./cmd/arch-mcp

helper:
	mkdir -p "$(BUILD_DIR)"
	CGO_ENABLED=1 $(GO) build -trimpath -tags libalpm -o "$(BUILD_DIR)/arch-mcp-install-helper" ./cmd/arch-mcp-install-helper

# Go's ./... skips the private makepkg directory because it starts with "_".
package:
	mkdir -p "$(BUILD_DIR)"
	output=$$(cd "$(BUILD_DIR)" && pwd -P) && \
		BUILDDIR="$$output/_makepkg" PKGDEST="$$output" makepkg --force
