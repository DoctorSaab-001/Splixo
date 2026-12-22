# Splixo

Splixo is a free, open-source multi-WAN connection manager and multi-thread downloader for Windows, Linux, and macOS. It can use Wi-Fi, Ethernet, or USB-tethered adapters together for supported parallel transfers, including HTTP(S) byte-range downloads and separate torrent peer connections. Its local proxy and optional system-wide router distribute separate network flows; Splixo does not bond a single TCP connection or promise lower gaming ping.

Splixo is the visible product name. The existing GitHub repository URL and legacy executable, storage, and browser-integration identifiers remain unchanged to preserve upgrades and existing integrations.

**Download:** No GitHub release is published yet on this fork. Build from source below, or watch [Releases](https://github.com/DoctorSaab-001/Splixo/releases) for future packages. · [Roadmap](ROADMAP.md)

## Run Splixo on Windows

1. Build from source (see below), or download a package from [Releases](https://github.com/DoctorSaab-001/Splixo/releases) when one is published.
2. Launch Splixo from the Start menu or desktop shortcut and approve the Windows UAC prompt; administrator rights are needed for the system-wide Wintun router.
3. The Splixo desktop app opens in its own window. Closing the window hides Splixo to the notification area beside the clock; click its tray icon to reopen it, or right-click and choose **Exit** to shut it down. Leave **System-wide local router** off until you intentionally want to route IPv4 traffic through Splixo.

![Splixo Windows dashboard](docs/screenshots/splixo-dashboard.png)

> **Screenshot note:** `docs/screenshots/splixo-dashboard.png` currently shows older Ethify-era UI/logo branding. Replace this file with an updated Splixo screenshot when available (keep the same path).

To build the packaged app from source, install the frontend dependencies once:

```powershell
Push-Location ui_source
npm ci
Pop-Location
.\scripts\build-windows.ps1
.\dist\Splixo-1.3.0-windows-x64\Splixo.exe
```

Building the Windows native desktop interface also requires the .NET 10 SDK; the published app bundles its runtime and does not require .NET or WebView2 to be installed on the user's PC. Windows ships WPF controls, Linux builds a GTK 3 interface, and macOS builds a SwiftUI/AppKit interface.

The script produces a portable folder, a ZIP archive, an unsigned setup installer,
and SHA-256 files for both release packages. Windows may show an "Unknown publisher"
warning until the installer is signed with a trusted code-signing certificate.

The setup installer automatically adds inbound and outbound Windows Defender Firewall rules for Splixo and removes them on uninstall. Portable ZIP users can add the same rules in **Options → Network / Diagnostics → Allow in Windows Firewall** and approve the UAC prompt.

For UI development, start Splixo and then run `npm ci` and `npm run dev` from `ui_source`; Vite serves at `http://localhost:5173`.

The Windows app uses a native WPF desktop interface with the .NET runtime bundled into its executable. The native interface connects to Splixo's local Go service; it does not use WebView2 or open an Edge window. Windows may show an "Unknown publisher" warning because this build is not code-signed; the publisher identity can only be verified with a trusted signing certificate.

## Run Splixo on Linux

The Linux installer is a Debian/Ubuntu `.deb` package. No GitHub release is published yet on this fork; build from source below or check [Releases](https://github.com/DoctorSaab-001/Splixo/releases) for future packages. When a package is available, install it with:

```bash
sudo apt install ./splixo_*_amd64.deb
```

Then launch **Splixo** from your desktop's application menu. The package installs the dashboard, direct HTTP(S) range downloads, torrents, and the Linux TUN-based local router. Linux adapter meters read the kernel's per-interface byte counters. Splixo binds outgoing transfer sockets to selected physical adapters; if Linux denies interface binding, the transfer reports the socket error instead of silently using another route. Enabling the system-wide router on Linux requires root or `CAP_NET_ADMIN` and `CAP_NET_RAW`; Windows uses the packaged Wintun adapter and requires administrator approval.

```bash
make client-linux
./bin/splixo-client-linux-amd64
```

Direct downloads can use one active physical IPv4 adapter; select two or more to distribute ranges across links. The server must support HTTP byte ranges and be reachable over every selected adapter. Linux torrents distribute separate peer connections over selected adapters; one peer connection is not split. The Linux system-wide router uses a local TUN device; Wintun is the Windows backend.

## Local multi-adapter proxy

Enable **Local Multi-Adapter Proxy** in the dashboard to listen on SOCKS5 `127.0.0.1:1080` and HTTP `127.0.0.1:8080`. Select at least two active adapters in the Networks list; while the proxy is running, those selections update its pool. If an adapter disconnects, Splixo removes the stale path and keeps the proxy on any remaining selected adapter, but it no longer combines bandwidth. Configure an application to use one of the displayed proxy addresses. New TCP connections are distributed across the selected adapters, with failed paths temporarily deprioritized.

On Windows, the **Windows user proxy** toggle starts the local HTTP proxy if needed, saves the current per-user Internet Settings values, and points proxy-aware applications at `127.0.0.1:8080`. Splixo restores the saved settings on a graceful exit or next startup after a crash, and leaves later user changes untouched.

This is a local connection-balancing proxy, not a system-wide tunnel: applications must support SOCKS5 or HTTP proxy settings, UDP is not proxied, and an established connection cannot move to another adapter after it resets. It distributes separate connections; it does not combine the bandwidth of one TCP connection.

The dashboard's **Launch App via Proxy** control starts a selected executable with `HTTP_PROXY=http://127.0.0.1:8080`, `HTTPS_PROXY=http://127.0.0.1:8080`, and `ALL_PROXY=socks5h://127.0.0.1:1080` in its child environment. The local proxy must be running first. The Steam preset locates the installed Steam executable from its Windows registry entry or standard Program Files locations. Environment variables are advisory: applications must honor them, and Steam may ignore them. This does not intercept traffic or guarantee that an app uses the proxy.

Splixo deliberately does not install a packet-divert driver or hook game sockets for transparent per-app interception. Games with anti-cheat software can treat socket interception as suspicious; use the Windows user proxy only for applications that honor the operating-system proxy setting.

## System-wide adapter speed meter

**Internet speed by adapter** reads operating-system interface counters once per second on Windows and Linux. It reports download and upload rates per active physical adapter for all applications. These measurements show which active adapter is carrying traffic; they do not mean Splixo is aggregating another app's connections or combining a single transfer.

The app-usage panel under the download speed chart reports current IPv4 TCP data rates by process and adapter. Windows only exposes these per-connection counters for TCP; UDP traffic appears in the adapter totals above but cannot be attributed to an application in this panel.

## Combine a download

1. Keep both Wi-Fi and Ethernet connected.
2. Leave both adapters enabled in Splixo's Networks list.
3. Paste a direct file URL and choose **Add to queue**. One adapter works for a normal transfer; two or more selected adapters distribute byte ranges across links.

Splixo probes each selected adapter before starting. The server must support HTTP byte ranges and be reachable over both connections; otherwise Splixo reports the problem instead of silently downloading over just one link. The dashboard reports actual bytes and rates per adapter.
If an adapter fails during a ranged download, Splixo retries the affected chunk over another selected adapter instead of aborting the whole download.

Downloads can be paused and resumed from the **Downloads** tab, including after Splixo closes or Windows restarts. Temporary internet failures are retried automatically with increasing delays, and the retry continues when a usable adapter comes back online. If a link expires or the server changes the file, Splixo opens **Update URL**; it checks the replacement before reusing any saved progress. Partial files remain in the output folder; private checkpoints are stored in Splixo's per-user resume folder (the legacy Splixo app-data path) or a hidden `.splixo-resume` folder for a custom output folder. Only completed byte ranges are kept; an interrupted range is downloaded again. Resume requires the server to still provide the same file and support byte ranges.

## Catch browser downloads

The Chromium extension works with Brave and other Chromium browsers on Windows and Linux. On Linux, the `.deb` includes it at `/usr/share/splixo/browser-extension`; on Windows, Splixo shows the exact `browser-extension` folder in **Options → Browser Integration**. In Brave, open `brave://extensions`, enable **Developer mode**, choose **Load unpacked** with that folder, then copy the displayed extension ID into Splixo and click **Register Brave/Chrome Extension ID**. Registration writes the per-user Native Messaging host entries for Brave, Chrome, and Edge; no manual registry edits or Administrator privileges are required. The extension is not automatically enabled. **Catch supported downloads** is enabled by default after loading; use the extension popup to turn it off. Splixo must be running at `http://127.0.0.1:18889`.

The extension hands off supported direct HTTP(S) downloads with the browser's Cookie, Referer, and User-Agent headers sent to Splixo's loopback service. Splixo tests range support on selected adapters, falls back to a single-stream download when ranges are rejected, and the extension cancels Brave's original transfer as soon as Splixo accepts the handoff. If Splixo rejects the URL or cannot start, the browser download continues. Direct `.torrent` file downloads are handed to Splixo's torrent queue; if Splixo is unavailable, the browser download continues. Redirects use Go's standard sensitive-header forwarding rules. Magnet links and magnet-page navigation are not intercepted.

The **Torrents** tab accepts magnet links and direct HTTP(S) `.torrent` URLs. Splixo binds outgoing TCP peer connections across the selected adapters to distribute separate peer transfers; an individual peer connection is not split. DHT and UDP tracker discovery use one selected adapter, IPv6 and incoming peer connections are disabled, and Splixo does not upload or seed. Torrent data is saved in the current user's `Downloads` folder. Active torrents are paused when Splixo closes; saved metainfo and downloaded pieces are reused when resumed. Discarding resume data does not delete downloaded torrent files.

## System-wide local router

Enable **System-wide local router** only when you intend to route traffic through Splixo. Windows uses a local Wintun adapter and gVisor TCP/IP stack; Linux uses a local TUN device. The router opens separate outbound TCP and UDP flows directly over active physical adapters, selecting an adapter using recent egress throughput and active-flow counts. New adapters can join without restarting the router. The dashboard reports router egress flows and measured rates per adapter. A failed adapter is temporarily deprioritized. The router bounds concurrent egress connections and closes idle TCP flows; optional per-adapter rate caps apply only to traffic routed through it. This is local flow distribution: there is no remote relay or server, and one existing connection is never split across links.

This is per-connection load balancing, not bonding one connection. If Steam opens several independent TCP flows while the router is active, Splixo can place those flows on different adapters; a single Steam flow cannot be split and Steam may instead be limited by its CDN, account, or network policy. ForceBindIP-style process binding selects one interface for a process and does not itself merge link speeds, so Splixo keeps multi-adapter routing at the flow level rather than pinning Steam to one link. If an adapter disconnects, established flows using it can fail; new flows can use the remaining active adapter. IPv6 traffic is not included in this IPv4 router. The split-default routes are temporary (not persistent); Splixo removes stale routes from a prior crashed session before starting, and removes its routes when the switch is turned off or Splixo exits. Flow workers and outbound dials are bounded to limit resource use during connection churn.

## Ownership

Splixo is owned by A2L and made by A2L. Third-party license notices are preserved in [LICENSE](LICENSE).
