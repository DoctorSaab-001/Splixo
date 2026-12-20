# Client deployment and local operation

Splixo is a local desktop application. There is no relay daemon or remote
server to deploy.

## Requirements

- **Windows:** WebView2 Runtime. Administrator approval is required when
  enabling the system-wide Wintun router.
- **Linux:** GTK and WebKitGTK development/runtime libraries for the desktop
  client. Enabling the system-wide TUN router requires root or the necessary
  `CAP_NET_ADMIN` and `CAP_NET_RAW` capabilities.
- **macOS:** The desktop client uses the native WebKit web view. System-wide
  router support depends on the platform backend available in the build.

Downloads and local proxy features do not require enabling the system-wide
router. To make a download use several adapters, select the adapters in the
download dialog; the origin must support HTTP ranges for splitting.

## Build from source

From the repository root:

```sh
go build ./...
go test ./... -timeout 120s
```

To run the client in a desktop environment:

```sh
go run ./cmd/splixo-client
```

The dashboard is served locally at `http://127.0.0.1:18889` by default.

## Router diagnostics

Enable the local router only when needed. If elevation is missing, restart
with the platform's administrator/root mechanism and retry. Check the
dashboard's router status and diagnostics for adapter, route, and forwarding
errors. Disabling the router should remove routes and close the virtual
adapter; if cleanup fails, retain the diagnostic output for troubleshooting.

The router distributes independent flows. It does not tunnel traffic to a
VPS, provide a new internet route beyond the user's existing providers, or
bond one TCP/UDP connection across Wi-Fi and Ethernet.
