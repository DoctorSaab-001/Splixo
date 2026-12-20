.PHONY: all client client-mac client-linux test clean

all: client

client:
	@echo "==> Building Splixo Client (Windows amd64)..."
	powershell -ExecutionPolicy Bypass -File scripts/build-windows.ps1

client-mac:
	@echo "==> Building Splixo Client and native UI (macOS arm64)..."
	mkdir -p bin
	GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/splixo-client-darwin-arm64 ./cmd/splixo-client
	swiftc -target arm64-apple-macos12.0 -framework AppKit -framework SwiftUI native/macos/SplixoNative.swift -o bin/SplixoNative

client-linux:
	@echo "==> Building Splixo Client and GTK native UI (Linux / Steam Deck amd64)..."
	mkdir -p bin
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/splixo-client-linux-amd64 ./cmd/splixo-client
	GOOS=linux GOARCH=amd64 CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o bin/SplixoNative ./native/linux

test:
	@echo "==> Running All Unit Tests..."
	go test -v ./...

clean:
	rm -f bin/splixo-client.exe bin/splixo-client-linux-amd64 bin/splixo-client-darwin-arm64
