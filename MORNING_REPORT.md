# Splixo Morning Report

## Result

The local hardening, verification, and Windows packaging milestone is complete. Changes were committed locally on `main`; nothing was pushed or published. No MinGW/GCC installation or `-race` test was run.

## Changes

- Download probing now evaluates selected adapters independently, skips unreachable or incompatible adapters, and starts immediately on usable adapters. Servers that reject byte ranges use a single-adapter stream; known-size streams checkpoint and restore after app restart, while unknown-length streams remain non-resumable.
- Added regression coverage for an unreachable adapter alongside a working one, no-range and unknown-size fallback, HTTP 416 fallback, retry behavior, ranged resume, and stream resume after restart.
- Add Download and Add Torrent dialogs now show inline errors and prevent duplicate submissions while probing/adding.
- Native Messaging registers both built-in Brave extension IDs and the user-provided ID for Brave, Chrome, Edge, and Brave Nightly. The extension accepts any registered ID, discovers the active API address, and forwards browser cookies, referrer, and user agent. Brave's original download is canceled only after Splixo accepts the handoff.
- Splixo now records its loopback service address, discovers services across the known ports and saved dynamic address, prefers an elevated service, and asks stale non-elevated services registered to the same extension to shut down.
- The Wails webview origin remains permitted for guarded local API requests. The Windows installer adds inbound/outbound Defender Firewall rules and removes them on uninstall; the in-app firewall action requests elevation.
- The status bar remains scoped to Splixo transfer throughput. Router and physical per-adapter rates remain separate measurements; the router distributes separate flows and does not bond one arbitrary connection across links.

## Verification

- `go test ./...` and `go vet ./...`: passed.
- `golangci-lint run --timeout=5m` for Windows and Linux targets: passed, zero issues.
- Frontend production build and `npx tsc --noEmit`: passed.
- Browser extension JavaScript syntax and manifest checks: passed.
- Production headless cross-builds: Windows amd64, Linux amd64, and macOS arm64 passed.
- Windows production executable, portable ZIP, and Inno Setup installer rebuilt successfully. Installer compilation confirmed both firewall rule commands and uninstall cleanup.
- Portable ZIP SHA-256: `857BFAB099ABFE3ECD3D808DD63AAB75D30B52C9ADA8055153E82625DF293CA0`.
- The taskbar shortcut already targets the rebuilt executable at `D:\Splixo\dist\Splixo-1.2.0-windows-x64\Splixo.exe`; its target and working directory were verified.
- A pre-existing Splixo process (PID 16468, listening on `127.0.0.1:18889`) was left untouched. The rebuilt app was not restarted into the live UI/router, so live elevation, router traffic, and Brave capture still need the manual check below.

## Local artifacts

- App: `D:\Splixo\dist\Splixo-1.2.0-windows-x64\Splixo.exe`
- Installer: `D:\Splixo\dist\installers\Splixo-1.2.0-windows-x64-setup.exe`
- Portable bundle: `D:\Splixo\dist\Splixo-1.2.0-windows-x64.zip`
- Checksum: `D:\Splixo\dist\Splixo-1.2.0-windows-x64.zip.sha256`

## Manual checks

1. Restart Splixo from the taskbar shortcut so the rebuilt executable is running; approve UAC only when enabling Master Router or using the firewall repair action.
2. In **Options → Network / Diagnostics**, confirm the firewall action reports success. In **Options → Browser Integration**, confirm the folder path and connection status; register the ID shown in `brave://extensions` only if it is not already connected.
3. With the extension enabled, initiate a normal download in Brave. Confirm Splixo accepts it before Brave's own item is canceled; test an authenticated download while signed in normally in Brave.
4. Add a download with multiple adapters selected while one adapter cannot reach the server; verify the working adapter proceeds. Test pause/restart/resume and a URL whose server does not support byte ranges.
5. Verify per-adapter system counters and router-flow counters separately. The bottom status bar should show Splixo-only transfer throughput; a single arbitrary connection is not expected to be split across links.
6. Confirm torrent state and queue restore after restarting Splixo.
