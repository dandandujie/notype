GO := $(shell which go 2>/dev/null || echo $$HOME/sdk/go1.27.3/bin/go)
export CGO_ENABLED=0

.PHONY: driver test vet build-web build-darwin build-windows build-linux build-all dev clean

driver:
	@mkdir -p bin
	swiftc -O native/macdriver/main.swift -o bin/notype-macdriver \
		-framework AppKit -framework ApplicationServices -framework CoreGraphics -framework AVFoundation -framework ScreenCaptureKit -framework Vision

test:
	$(GO) test -mod=readonly -count=1 -v ./internal/...

vet:
	$(GO) vet -mod=readonly ./...

build-web:
	npm run build:web

build-darwin: driver build-web
	@mkdir -p bin
	GOOS=darwin GOARCH=arm64 $(GO) build -mod=readonly -tags embed_frontend -ldflags="-s -w" -o bin/notype-darwin-arm64 .

build-windows: build-web
	@mkdir -p bin
	GOOS=windows GOARCH=amd64 $(GO) build -mod=readonly -tags embed_frontend -ldflags="-s -w" -o bin/notype-windows-amd64.exe .

build-linux: build-web
	@mkdir -p bin
	GOOS=linux GOARCH=amd64 $(GO) build -mod=readonly -tags embed_frontend -ldflags="-s -w" -o bin/notype-linux-amd64 .

build-all: build-darwin build-windows build-linux

dev: driver
	npm run dev

clean:
	rm -rf bin dist build .mygo
