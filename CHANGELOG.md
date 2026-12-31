# 📝 Changelog 📜

> 🔗 [Back to Project README.md](README.md) | [Contributor Guide](CONTRIBUTING.md)

Splixo product releases are listed first; older entries document prior development history.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

> Entries labeled `Splixo` are product releases. Unlabeled entries below the Splixo
> releases are retained historical development notes.
> Historical relay/server entries describe code and release assets that were later
> removed; they are not current Splixo features.

---

## [Unreleased]

### Downloads

- Added duplicate detection for concurrent downloads and browser handoffs.
- Added safe destination-conflict choices when moving completed downloads.
- Improved recovery for refreshed download URLs while validating completed partial data.
- Added automatic network-failure retries with increasing backoff, plus an automatic
  **Update URL** prompt when a transfer's address expires or its file changes.

### Windows reliability and release packaging

- Kept isolated TCP/UDP connection failures out of router-wide status; repeated failures
  now produce a concise warning that clears when connections recover.
- Updated the Windows release pipeline to build the Splixo desktop app and its native
  messaging host from the same source revision.

## [Splixo 1.1.1] - 2026-11-27

### Installers and publishing

- Added a Windows x64 setup installer and a Debian/Ubuntu amd64 package to the GitHub release workflow.
- Updated release publishing to upload assets directly to `DoctorSaab-001/splixo`.
- Added release checksums and portable Windows, Linux, macOS, and historical relay archives.

### Download and torrent queues

- Added queue tables with progress, rates, ETA, peers, system-wide traffic totals, and pause/resume/stop/open/folder actions.
- Added safe transfer moves with persisted destinations across restarts.
- Added Brave download-capture guidance and fixed extension cleanup for temporary handoff tasks.

### Networking and desktop

- Added live per-adapter router flow and throughput reporting, persistent per-adapter rate caps, and corrected TCP download limiter accounting.
- Added automatic ranged-download retries on another selected adapter when one adapter fails.
- Added Linux TCP/UDP adapter binding and physical Ethernet/Wi-Fi interface discovery.
- Added notification-area minimize/restore behavior and Splixo branding throughout the app.

---

## [Splixo 1.0.0] - 2026-11-21

### Windows internet manager

- Added the Splixo-branded native WebView2 desktop app, icon, and Windows release ZIP.
- Added resumable HTTP downloads and torrents, Chromium download capture, and per-adapter/process traffic visibility.
- Added a Wintun IPv4 router that distributes new flows by recent adapter throughput and active flow count.
- Raised live router egress capacity to 512, set TCP keep-alive and idle cleanup to 30 seconds, and added a four-second adapter retry cooldown.

### Known limits

- The router balances separate flows; it does not split a single arbitrary Steam or TCP connection across adapters.
- Splixo does not inject DLLs into third-party apps. Apps must honor configured proxy environment variables to use Splixo's app-launch proxy.

---

## [1.3.0] - 2026-11-16

### 🎯 Relay-measured anchor probe

- New `AnchorProbe`/`AnchorProbeReply` control messages: the client asks the
  relay to measure its own RTT to one **allowlisted** anchor, and the route
  detail view combines tunnel RTT + relay RTT into a measured via-relay
  estimate with a direct-vs-via-relay improvement value.
- The relay refuses unknown ids, applies a per-session rate limit (2s minimum
  interval, 60 per hour) and only uses the fixed target list, so it cannot be
  pointed at arbitrary hosts.

### 📈 Measured throughput view and endpoint history

- The Boost history tab charts the engine's own up/down byte rates with live
  rates and session totals, and shows a waiting state until samples exist.
- The game-connections card remembers the last three distinct remote IPs the
  selected game was observed talking to; no geolocation and no guessing.

---

## [1.2.0] - 2026-11-15

### 🧭 Honest telemetry overhaul (breaking behavior changes)

- Connect now validates the selected game region against real CIDRs and **requires a
  relay PSK**; there is no fallback key anywhere in the client, the UI or the prober.
- Diagnostics, advisor, bufferbloat and game-telemetry responses only contain measured
  values. Probes that fail return explicit errors instead of placeholder numbers.
- Tweak results list only the changes that actually applied.

### 📊 Measured node history

- The prober retains up to 60 probe runs per endpoint and reports measured average RTT,
  standard deviation, average loss and a trend series.
- The Nodes tab renders a sparkline, latest/avg RTT, loss and the retained sample count.

### 🧭 Route detail (`GET /api/route-detail`)

- Measures the local gateway, a direct relay probe (plus retained avg/std), the live
  tunnel echo and loss, and a public cloud anchor for the selected region.
- The relay → game-server segment is reported as unmeasured instead of guessed, and the
  tunnel overhead appears only when both same-endpoint measurements exist.

### 🔌 Game process awareness

- `GET /api/detected-processes` scans the process table once per poll and the UI marks
  running games; the boost view names the detected executable.
- `GET /api/game-connections` lists the sockets held by running game processes on
  Windows, macOS and Linux (read-only OS socket tables; no injection).
- `POST /api/peer-routing/toggle` (off by default) installs `/32` routes for the public
  peers the game actually talks to, with a 64-route cap and stale-route cleanup.

### 🧾 Diagnostics snapshot

- `GET /api/diagnostics/export` writes measured state plus non-secret settings; relay
  PSKs are never included. `POST /api/diagnostics/import` merges settings back and
  reports skipped entries as warnings.

### 🛡️ Reliability and platform fixes

- FEC parity flushes on schedule, hedging is bounded and failover races are fixed.
- Non-Linux relay hosts fail fast instead of silently dropping packets.
- macOS DNS diagnostics read the live resolver list via `scutil --dns`.
- QoS wording matches reality: the relay socket is tagged with the Windows QoS API or
  `IP_TOS` (best effort) depending on the platform.

### 🖥️ Dashboard

- The legacy `web/app.js` / `web/style.css` frontend was removed; the React/Vite app in
  `ui_source/` builds into `web/` and is embedded in the binary.
- Added the draggable Floating HUD, honest empty states (`—` plus the reason) and a
  single-copy squad room UI without invented Discord links or route sharing.
- Squad rooms now require a host/player name, reject unknown room codes with 404, clear
  stale RTT on heartbeat and use a neutral "In room" status.

### 🗂️ Catalog and relay behavior

- The bundled relay catalog is empty; tests ensure it does not advertise unconfigured relay nodes.
- Relay PSKs are redacted from every API response and never leave the machine.

---

## [1.1.0] - 2026-10-07

### ⚡ Layer-4 Smart Game Tick Filter & Split-Tunneling Inspection
- 🎮 **Layer-4 Game Loop Prioritization (`pkg/client/engine.go`)**:
  - Implemented high-throughput Layer-4 packet classification that selectively accelerates UDP game tick traffic through the tunnel while letting bulky TCP patch downloads and game updates flow directly over the local ISP connection.
  - Eliminates bandwidth saturation during background game downloads and keeps gaming loop jitter near zero.
  - Dynamically toggleable at runtime via the dashboard UI and `POST /api/tweak`.

### 🪟 In-Game Draggable Floating HUD Widget
- 📊 **Real-Time Glassmorphic Cockpit Pill (`web/`, `web/style.css`, `web/index.html`)**:
  - Introduced an optional, draggable in-game overlay widget displaying real-time RTT latency, jitter, live packet loss percentage, and Zero-RTT FEC active status.
  - Smooth drag-and-drop repositioning with automatic browser local storage coordinate persistence.
  - Expandable detailed telemetry metrics card with 1-click toggle controls.

### 🛡️ Adaptive Forward Error Correction (FEC) Standby & Optimization
- 📉 **Zero-Overhead Standby Mode (`pkg/protocol/fec.go`, `pkg/client/engine.go`)**:
  - Corrected return semantics and change tracking in `AdaptiveFECController.UpdateLoss`: returns exact `(blockSize int, changed bool)` to prevent redundant reconfiguration and log spamming.
  - Added zero-redundancy Standby mode (`k = 0`) to `FECEncoder`: when packet loss drops below $0.5\%$, the encoder immediately ceases XOR parity generation and packet emissions, saving up to $17\%$ bandwidth and conserving CPU cycles.
  - Automatically resets pending partial blocks and scales dynamically (10:1 $\to$ 6:1 $\to$ 4:1) upon network degradation.
  - Synchronized `SetFECEnabled` toggle state across controller, encoder, and engine telemetry.

### 🔄 Relay IP Pool 2-Pass Allocation & Sticky IP Affinity
- 🔒 **Hijack-Resistant Client Reservations (`pkg/relay/pool.go`, `pkg/relay/pool_test.go`)**:
  - Implemented a 2-pass allocation algorithm with dedicated `reservedIPs` mapping to guarantee that a temporarily disconnected player's 24-hour reserved inner IP cannot be stolen by new clients during reconnect storms.
  - Pass 1 allocates unused and unreserved IPs; Pass 2 reclaims un-used reservations only when the entire subnet is completely full.

### 🎯 Route Advisor Direct Host Probing
- 🌐 **Valid Host IP Resolution (`pkg/client/ui_server.go`)**:
  - Updated Route Advisor gateway probing to use `netip.ParsePrefix` and `p.Addr().Next()` to probe the first usable host (`.1:443`) rather than the invalid subnet base network address (`.0:443`).
  - Ensures accurate real-time comparison between direct ISP peering and accelerated VPS relay paths.

### 🚀 Cross-Platform Kernel Stability & Concurrency Hardening
- 🍏 **Darwin/macOS Zero-Allocation Data Plane (`pkg/client/tun_darwin.go`)**:
  - Implemented `utunBufPool` (`sync.Pool`) for macOS `ReadPacket` and `WritePacket`, eliminating per-packet heap allocations.
  - Fixed C NUL-terminated string parsing in `getUTunName` to prevent slice underflow and runtime panic.
- 🪟 **Instant WinTun Teardown (`pkg/client/wintun_windows.go`, `pkg/client/engine.go`)**:
  - WinTun `Close()` explicitly signals `readEvent` via `SetEvent`, allowing `ReadPacket` to unblock instantly in 0ms instead of waiting for a 1000ms timeout.
  - Guarded `pumpWinTunToUDP` against high-CPU tight-loop spinning if the virtual adapter closes unexpectedly.
- 🔒 **Race & Deadlock Elimination (`pkg/profiles/manager.go`, `pkg/client/engine.go`)**:
  - Fixed Go `sync.RWMutex` recursive read-lock deadlock by extracting `findGameByIDLocked` in `profiles.Manager`.
  - Eliminated data races in `Engine.Disconnect()` by strictly using local captured variables under lock.
  - Prevented zombie UDP sockets on interrupted failover handovers and aborted connection attempts.
- 🐧 **Linux Relay BBR Congestion Control & Prefix Validation (`scripts/install_relay.sh`, `pkg/relay/config.go`)**:
  - Enabled Linux kernel TCP BBR congestion control in the automated VPS installer script.
  - Enforced strict client subnet prefix validation between `/8` and `/30` to prevent infinite loops in IP allocation.

### 🔍 Universal Case-Insensitive Process Detection
- 🎯 **Cross-Platform Matching (`pkg/client/watcher_windows.go`, `pkg/client/watcher_other.go`)**:
  - Standardized process name comparison using `strings.EqualFold` with transparent handling of with/without `.exe` suffixes across Windows, macOS, and Linux.

### 🌐 100% English Localization & Brand Consistency
- 🌍 **Complete UI & Telemetry Localization**:
  - Refined all dashboard tabs, settings modals, HUD badges, toasts, and notifications to consistent, professional English.

---

## [1.0.0] - 2026-09-22

### 🌐 Enterprise Squad Signaling Hub & Cross-Network Sync
- 📡 **Relay Squad Signaling Hub (`pkg/relay/server.go`)**:
  - Embedded REST signaling hub on relay servers (`/squad/create`, `/squad/join`, `/squad/room`, `/squad/heartbeat`, `/squad/leave`).
  - Enables squad party members in different physical locations to synchronize matchmaking, latency, and route selection over the internet.
  - Automated stale peer pruning with 30-second heartbeat sweeps.
- 🔄 **Relay Squad Client Proxying (`pkg/client/ui_server.go`)**:
  - Client automatically routes squad management requests to the active connected relay server.
  - Graceful fallback to local in-memory party manager when running standalone or disconnected.

### 💾 Persistent User Configuration & Profile Customization
- ⚙️ **User Config Store (`pkg/client/config_store.go`, `%APPDATA%\Splixo\user_config.json`)**:
  - Atomic JSON persistence for gamer nickname, custom game profiles, custom relay endpoints, and Windows network optimization toggles.
  - Automatically loads and integrates with the active profile catalog on client startup.

### 🪟 Windows TCP MSS Clamping & Network QoS
- ⚡ **TCP MSS Clamping at 1360 Bytes (`pkg/client/routes_windows.go`)**:
  - Clamps WinTun adapter MTU to 1400 bytes, enforcing an effective TCP MSS limit of 1360 bytes (`MTU - 40`).
  - Completely prevents TCP packet fragmentation and eliminates game lobby/matchmaking freeze across fiber and PPPoE networks.

### 🎯 Truthful Game Network Architecture & Zero Struck-Through Numbers
- 💎 **Authentic Peering Metadata**:
  - Completely removed hardcoded fake comparison numbers (`~~80.2ms~~ -> 38.7ms`, `52% Faster`) from game cards on Home and Library tabs.
  - Replaced with genuine server infrastructure routing protocols:
    - **Valorant**: `Riot Direct` (Direct Riot Games Peering)
    - **Counter-Strike 2**: `Valve SDR` (Valve Steam Datagram Relay)
    - **PUBG: BATTLEGROUNDS**: `Steam` (AWS Southeast Asia)
    - **Apex Legends**: `EA / Steam` (Anycast Core)
  - Display sleek `⚡ FastPath Ready` when idle, dynamically switching to `🟢 TUNNEL LIVE: [livePing] ms` with real socket telemetry when boosting.

### ✨ Fluid Micro-Interactions & Animation System
- 🎨 **Natural Spring Easing & Tab Transitions**:
  - Replaced harsh linear transitions with Apple/Linear spring easing: `cubic-bezier(0.16, 1, 0.3, 1)`.
  - Butter-smooth tab entrance transitions (`tab-enter`) across all 6 tabs (Dashboard, Booster, Library, Squad, Nodes, Tweaks).
  - Smooth card hover lift and 700ms eased cover art zoom (`card-smooth`).
  - Backdrop blur fade (`modal-backdrop-animate`) and scale pop-in (`modal-pop-animate`) for all dialogs.
  - Calm glowing state indicators replacing jarring continuous spins and harsh ping blinks.

### 🎮 Zero-Config Standalone Client & Repository Cleanliness
- 🚀 **Embedded Game Profiles & Community Relays (`pkg/profiles/embedded/`)**:
  - `profiles.json` (11 games, 189 CIDRs) and `relays.json` (15 global community relays across 5 continents) compiled directly into the binary via `//go:embed`.
  - Gamers can download a single `splixo-client.exe` file and boost immediately without configuration files.
- 🧹 **Repository Cleanliness**:
  - Pruned legacy web prototype and temporary design assets.
  - Self-contained production build.

### 🛡️ Phase P4: Adaptive Forward Error Correction (FEC) & Zero-RTT Loss Recovery
- 🛡️ **Adaptive Systematic XOR Parity Engine (`pkg/protocol/fec.go`)**:
  - **Systematic Coding**: Raw game data packets (`TypeData`) are forwarded immediately with 0ms buffer delay and zero byte overhead.
  - **Auxiliary Parity Type (`TypeFEC = 0x7`)**: Encrypted with ChaCha20-Poly1305 AEAD, carrying systematic XOR parity blocks and per-packet length tables.
  - **Zero-RTT Single-Loss Recovery**: When a packet drops in transit, the decoder reconstructs the exact original payload in 0ms without waiting for TCP/ARQ retransmission (saving 30-100ms of lag spike).
  - Handles variable game datagram lengths cleanly with dynamic padding and exact reconstruction.
- 🎛️ **Adaptive Loss Ratio Controller (`pkg/protocol/fec.go`)**:
  - Standby (0% overhead) when loss $< 0.5\%$.
  - Light (10:1, 10% redundancy) when loss is $0.5\% - 3.0\%$.
  - Medium (6:1, 16.7% redundancy) when loss is $3.0\% - 8.0\%$.
  - Aggressive (4:1, 25% redundancy) during severe network degradation $> 8.0\%$.
- ⚡ **Bi-Directional Loss Protection (`pkg/client/engine.go`, `pkg/relay/server.go`)**:
  - Uplink: Protects critical player actions and tick updates before relay TUN ingestion.
  - Downlink: Protects game state return packets before injection into client WinTun virtual adapter.
- 🌐 **Esports Cockpit HUD & Telemetry (`web/`, `pkg/client/ui_server.go`)**:
  - Live HUD badge showing `ZERO-RTT FEC: ACTIVE (6:1)` with real-time `X rec` recovery counter.
  - Settings modal toggle switch for instant FEC enablement/disablement.
  - REST endpoint `POST /api/fec/toggle` and extended `TunnelStats` telemetry.
- 🧪 **Unit Test Suite**:
  - 100% test coverage with exhaustive permutation tests: exact single packet recovery, multi-loss false-positive prevention, zero-loss idempotency, adaptive scaling, and engine API controls.

### 🔄 Phase P3: Hysteresis Auto-Failover & Smart Route Advisor
- 🔄 **Hysteresis Auto-Failover Engine (`pkg/client/failover.go`)**:
  - Continuous health monitoring detecting missed keepalive pongs ($\ge 3$), packet loss surges ($\ge 3\%$), and latency spikes ($\ge 40\%$ over baseline).
  - Anti-flapping mathematical hysteresis requiring replacement candidate nodes to be $\ge 15\%$ better for at least 5 seconds before switching:
    $$\text{Score}_{\text{candidate}} \le \text{Score}_{\text{current}} \cdot (1 - 0.15)$$
  - Cooldown timer suppression preventing route oscillation during unstable ISP jitter.
- ⚡ **Zero-Loss Seamless Route Handover (`pkg/client/engine.go`)**:
  - In-flight tunnel transition executing handshake and session key exchange on a secondary UDP socket *before* modifying routing tables or closing existing connections.
  - Thread-safe atomic pointer swaps for active UDP sockets, ChaCha20-Poly1305 ciphers, session IDs, and host `/32` pinned routes.
  - Zero dropped frames, zero game lobby disconnection, and graceful background disconnection of degraded relay.
- 🎯 **Smart Route Advisor (`pkg/client/prober.go`)**:
  - Measures direct domestic gateway latency ($RTT_{\text{direct}}$) and compares it with relay path ($RTT_{\text{relay}}$).
  - Emits real-time advice: `DIRECT_OPTIMAL` (when ISP domestic path is faster or booster unnecessary), `BOOST_RECOMMENDED` (when relay reduces ping or eliminates packet loss), and `COMPARABLE`.
- 🌐 **Cockpit HUD Failover & Advisor Telemetry (`web/`)**:
  - Topbar cyber pill with animated toggle switch for 1-click Auto-Failover control.
  - Glassmorphic Smart Route Advisor card displaying dynamic badges (`⚡ BOOST RECOMMENDED`, `🛡️ DIRECT ISP OPTIMAL`), explanations, and side-by-side RTT comparison.
  - Real-time toast notifications alerting users whenever a background seamless handover occurs.
- 🔌 **REST API Expansion**:
  - `GET /api/advisor`: Returns live route analysis and recommendation for current game/region.
  - `POST /api/failover/toggle`: Dynamically enables/disables auto-failover controller.
  - `GET /api/failover/history`: Returns audit log of recent failover events with score and latency deltas.
- 🧪 **Unit Test Suite**:
  - Comprehensive tests for degradation detection, hysteresis thresholds, cooldown suppression, engine controls, and route advisor calculations with 100% pass rate.

### 🎨 Phase P2: Esports Cockpit HUD & Visual Telemetry
- 🎨 **Esports Cockpit HUD (`web/`)**:
  - Complete front-end overhaul inspired by professional esports command centers.
  - High-contrast cyber dark aesthetics (`#0a0e17`) with electric cyan accents (`#00f0ff`), neon emerald indicators (`#00ff88`), and hot alerts.
  - Typography using Google Fonts *Outfit* (display) and *JetBrains Mono* (telemetry / code).
- 🛡️ **Authentic Vector SVG Game Insignias**:
  - Handcrafted resolution-independent vector emblems for 11 titles (Valorant, CS2, PUBG, Apex Legends, League of Legends, Warzone, Delta Force, Overwatch 2, R6 Siege, The Finals, Dota 2).
- 📡 **Dual-Ring Tactical Radar Scanner & Laser Stream Animation**:
  - Animated 360-degree radar sweep and real-time laser packet stream during active packet tunneling.
- 🔔 **Floating Glassmorphic Toast Notification System**:
  - Sleek pill notifications with backdrop blur, color-coded icon badges, and smooth animations.
- 🌐 **Global 5-Continent Relay Network & 105 Target Clusters**:
  - 14 Worldwide VPS Relay Endpoints (APAC, EU, NA, SA, MENA) and 105 regional server clusters.
- 🤝 **Comprehensive Contributor & Maintainer Guide (`CONTRIBUTING.md`)**:
  - Packet captures, ASN routing, subnets narrowing, profile registration, and validation guide.

### 🪟 Phase P1: Native Routing & Automation
- 🪟 **1-Click Native Windows PowerShell Relay Installer (`scripts/install-relay.ps1`)**:
  - Automated relay configuration on Windows 10/11 or Windows Server.
- ⚡ **Cross-Platform OS Support**:
  - Windows 10/11 (WireGuard WinTun Layer-3 driver), Linux (kernel `/dev/net/tun`), macOS (Darwin `utun`).
- 🔄 **Process Watcher**:
  - PID-aware game process detection and automated on-link route attachment/detachment.

### 🔐 Phase P0: Core Protocol & Security Hardening
- 🛡️ **Data-Plane Cryptographic Integrity**:
  - ChaCha20-Poly1305 AEAD symmetric session cipher derived via HMAC-SHA256 handshake.
  - 64-bit monotonic sequence counter with RFC 6479 anti-replay sliding-window filter.
  - Cryptographically authenticated dynamic roaming protecting against IP hijacking.
- 🌐 **Ultra-Lightweight Go Relay Daemon (`cmd/splixo-relay`)**:
  - Zero-allocation packet routing, IP masquerade NAT, and TCP MSS clamping.

## [1.1.1] - 2026-11-09

### Bug Fixes and Performance

- use tag name from create event context (`4dc1ded`)

## [1.1.2] - 2026-11-10

### Bug Fixes and Performance

- migrate golangci-lint config to v2 (`9214732`)
- make golangci-lint a required quality gate (`00767e8`)
- address strict Go lint findings (`2735012`)

## [1.1.3] - 2026-11-10

### Bug Fixes and Performance

- grant artifact-read permissions to shared publisher (`1bdac98`)

## [1.4.0] - 2026-11-16

### Features

- rank relays by measured per-segment RTT (client + relay to region) (`da710bf`)
- opt-in full tunnel mode (all IPv4 traffic through the relay) (`d94ddb5`)
- recent-relay shortcut and best-route badge from measured sweeps (`07db59c`)

## [1.5.0] - 2026-11-16

### Features

- stability-aware relay ranking and session failover history (`1f15aa7`)

## [1.6.0] - 2026-11-16

### Features

- optional unprivileged ICMP echo measurement for relay probes (`4d253c4`)
- pre-measured standby relay for instant failover (`7f97100`)

## [1.7.0] - 2026-11-17

### Features

- sort relay nodes by measured route, loss or recency (`c172d71`)
- block cross-site requests to the loopback dashboard API (`c5f0fb0`)
- add a bounded TCP ping tool for game servers (`6c74955`)
- show per-sample RTT details on sparkline hover (`87022d6`)
- prefill TCP ping from observed game-server endpoints (`4de2562`)

### Bug Fixes and Performance

- check listener close error in TCP ping test (`9926ccc`)

## [1.8.0] - 2026-11-17

### Features

- dual-path dedup readiness (Redundant-lite Phase 1) (`3b54e8e`)

