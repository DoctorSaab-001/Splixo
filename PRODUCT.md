# Product

<!-- impeccable:product-schema 1 -->

## Platform

adaptive

## Users

Desktop users on Windows, Linux, and macOS who want to manage downloads and route traffic across Wi-Fi and Ethernet, with clear visibility into which adapters and processes are using bandwidth.

## Product Purpose

Splixo is a desktop internet manager. It can accelerate supported HTTP downloads by fetching separate byte ranges over multiple network adapters, manage resumable downloads and torrents, and distribute separate connections across adapters with a local proxy or system-wide router. It has no remote relay/server component and does not split a single arbitrary TCP/UDP connection.

## Positioning

Splixo focuses on practical controls and transparent network behavior: show measured traffic by adapter and process, use multiple links when the transfer or application supports it, and explain when a feature distributes separate connections rather than combining one connection's bandwidth.

## Operating Context

The Go client hosts Splixo's transfer and routing services locally. Each desktop platform uses native controls: WPF on Windows, GTK 3 on Linux, and SwiftUI/AppKit on macOS. The native interface talks to the Go service over loopback and does not use a WebView. System-wide routing requires elevation or equivalent privileges and is off unless deliberately enabled.

## Capabilities and Constraints

- Multi-adapter HTTP(S) downloads using parallel byte-range requests when the server supports ranges and is reachable over the selected adapters.
- Pause, resume, and persisted download state for supported HTTP downloads and torrents.
- A local multi-adapter proxy that distributes separate TCP connections across selected adapters.
- Per-adapter traffic measurements where native platform counters are supported; per-process measurements are currently Windows-specific.
- Optional system routing where a platform backend is available; routing distributes separate outbound flows across active physical adapters.
- Chromium browser-extension support for handing supported downloads to Splixo.
- A desktop window, system tray, notifications, and native file dialogs on supported desktop platforms; Windows uses WPF, Linux uses GTK 3, and macOS uses SwiftUI/AppKit.
- No claim that a single arbitrary connection (such as one Steam transfer) is bonded across links; local routing distributes independent flows only.

## Brand Commitments

- **Brand Name**: Splixo
- **Brand Mark**: A cyberpunk-inspired S-shaped network glyph with layered neon cyan, electric-blue, and violet light trails on a deep navy tile, used consistently in the application and Windows icon.
- **Aesthetic Direction**: Calm, readable dark interface with clear status and measured network information; the brand mark carries the neon-circuit character.

## Evidence on Hand

- Splixo application artwork and Windows icon in `assets/`.
- Native desktop shell in `cmd/splixo-client/` and application artwork in `assets/`.
- Local dashboard endpoints for status, downloads, torrents, traffic, adapters, and routing.

## Product Principles

1. **Evidence Over Marketing**: Show measured transfer and adapter rates; do not imply that separate connections are one bonded connection.
2. **User Control**: Keep system-wide routing opt-in and explain its administrator requirement.
3. **Reliable Recovery**: Preserve supported download progress across pauses, exits, and restarts.
4. **Clear Identity**: Use Splixo as the product name and logo; retain legacy repository, module, executable, and storage identifiers only where changing them would break upgrades or integrations.
