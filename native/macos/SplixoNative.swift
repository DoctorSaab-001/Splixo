import AppKit
import SwiftUI

struct Adapter: Decodable, Identifiable {
    let interfaceIndex: Int
    let name: String
    let address: String
    let downRateBps: Int64
    let upRateBps: Int64
    var id: Int { interfaceIndex }
}

struct Download: Decodable, Identifiable {
    let id: String
    let name: String
    let state: String
    let source: String
    let location: String
    let size: Int64
    let downloaded: Int64
    let speedBps: Int64
    let progress: Double
    let canResume: Bool
}

struct Torrent: Decodable, Identifiable {
    let id: String
    let name: String
    let state: String
    let source: String
    let location: String
    let speedBps: Int64
    let progress: Double
    let peers: Int
    let canResume: Bool
}

struct RouterStatus: Decodable {
    let active: Bool
    let available: Bool
    let elevated: Bool
    let lastError: String?
    let activeEgress: UInt64?
    let egressLimit: UInt64?
}

struct TrafficStatus: Decodable {
    let supported: Bool
    let adapters: [Adapter]
}

struct ProxyStatus: Decodable {
    let running: Bool
    let socksAddress: String
    let httpAddress: String
}

struct BrowserStatus: Decodable {
    let supported: Bool
    let registered: Bool
    let connected: Bool
    let extensionId: String
    let extensionPath: String
}

struct APIError: Decodable, LocalizedError {
    let error: String
    let duplicates: [Download]?

    var errorDescription: String? { error }
}

enum DuplicateAction {
    case numberedCopy
    case overwrite
    case resume
}

enum SplixoSection: Hashable {
    case system
    case downloads
    case torrents
}

@MainActor
final class WindowCommand {
    static let shared = WindowCommand()
    var open: (() -> Void)?
}

@MainActor
final class SplixoModel: ObservableObject {
    @Published var adapters: [Adapter] = []
    @Published var selectedAdapters = Set<Int>()
    @Published var downloads: [Download] = []
    @Published var torrents: [Torrent] = []
    @Published var router: RouterStatus?
    @Published var proxy: ProxyStatus?
    @Published var browser: BrowserStatus?
    @Published var selectedDownloadID: String?
    @Published var selectedTorrentID: String?
    @Published var source = ""
    @Published var errorMessage = ""
    @Published var pendingDuplicateURL = ""
    @Published var duplicateMatches: [Download] = []
    @Published var showingDuplicateDialog = false
    @Published var serviceConnected = false

    private let baseURL: URL
    private let session = URLSession(configuration: .ephemeral)
    private var refreshTask: Task<Void, Never>?
    private let decoder = JSONDecoder()

    init() {
        let configuredURL = ProcessInfo.processInfo.arguments
            .first(where: { $0.hasPrefix("--service-url=") })
            .map { String($0.dropFirst("--service-url=".count)) }
            ?? "http://127.0.0.1:18889/"
        baseURL = URL(string: configuredURL.hasSuffix("/") ? configuredURL : configuredURL + "/")!
        WindowCommand.shared.open = { NSApp.activate(ignoringOtherApps: true) }
    }

    func start() {
        guard refreshTask == nil else { return }
        refreshTask = Task {
            while !Task.isCancelled {
                await refresh()
                try? await Task.sleep(nanoseconds: 2_000_000_000)
            }
        }
    }

    func stop() {
        refreshTask?.cancel()
        refreshTask = nil
    }

    func refresh() async {
        do {
            async let nextRouter: RouterStatus = get("api/local-router")
            async let nextTraffic: TrafficStatus = get("api/system-traffic")
            async let nextDownloads: [Download] = get("api/downloads")
            async let nextTorrents: [Torrent] = get("api/torrents")
            async let nextProxy: ProxyStatus = get("api/local-proxy")
            async let nextBrowser: BrowserStatus = get("api/browser-integration")

            let values = try await (nextRouter, nextTraffic, nextDownloads, nextTorrents, nextProxy, nextBrowser)
            router = values.0
            let updatedAdapters = values.1.adapters
            if adapters.isEmpty {
                selectedAdapters = Set(updatedAdapters.map(\.interfaceIndex))
            } else {
                selectedAdapters.formIntersection(Set(updatedAdapters.map(\.interfaceIndex)))
            }
            adapters = updatedAdapters
            downloads = values.2
            torrents = values.3
            proxy = values.4
            browser = values.5
            if !downloads.contains(where: { $0.id == selectedDownloadID }) {
                selectedDownloadID = downloads.first?.id
            }
            if !torrents.contains(where: { $0.id == selectedTorrentID }) {
                selectedTorrentID = torrents.first?.id
            }
            serviceConnected = true
            errorMessage = ""
        } catch {
            serviceConnected = false
            errorMessage = error.localizedDescription
        }
    }

    func addTransfer() async {
        let value = source.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !value.isEmpty else { return }
        do {
            if isTorrentSource(value) {
                let _: Torrent = try await post("api/torrents", body: [
                    "source": value,
                    "interfaceIndices": selectedAdapters.sorted()
                ])
            } else {
                do {
                    let _: Download = try await post("api/downloads", body: [
                        "url": value,
                        "interfaceIndices": selectedAdapters.sorted()
                    ])
                } catch let conflict as APIError where !(conflict.duplicates ?? []).isEmpty {
                    pendingDuplicateURL = value
                    duplicateMatches = conflict.duplicates ?? []
                    showingDuplicateDialog = true
                    return
                }
            }
            source = ""
            await refresh()
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    func chooseDuplicate(_ action: DuplicateAction, match: Download) async {
        do {
            switch action {
            case .numberedCopy:
                let _: Download = try await post("api/downloads", body: [
                    "url": pendingDuplicateURL,
                    "interfaceIndices": selectedAdapters.sorted(),
                    "allowDuplicate": true
                ])
            case .overwrite:
                guard match.state == "completed" else {
                    throw NSError(domain: "Splixo", code: 1, userInfo: [NSLocalizedDescriptionKey: "Only a completed download can be overwritten."])
                }
                let _: Download = try await post("api/downloads", body: [
                    "url": pendingDuplicateURL,
                    "interfaceIndices": selectedAdapters.sorted(),
                    "replaceId": match.id
                ])
            case .resume:
                guard match.canResume && (match.state == "paused" || match.state == "failed") else {
                    throw NSError(domain: "Splixo", code: 2, userInfo: [NSLocalizedDescriptionKey: "This download cannot be resumed."])
                }
                let _: Download = try await post("api/downloads/refresh", body: [
                    "id": match.id,
                    "url": pendingDuplicateURL,
                    "interfaceIndices": selectedAdapters.sorted()
                ])
            }
            source = ""
            showingDuplicateDialog = false
            await refresh()
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    func toggleRouter() async {
        guard let router else { return }
        do {
            let _: RouterStatus = try await post("api/local-router", body: ["enabled": !router.active])
            await refresh()
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    func toggleProxy() async {
        guard let proxy else { return }
        do {
            let _: ProxyStatus = try await post("api/local-proxy", body: [
                "enabled": !proxy.running,
                "interfaceIndices": selectedAdapters.sorted()
            ])
            await refresh()
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    func requestElevation() async {
        do {
            let _: [String: String] = try await post("api/relaunch-admin", body: [:])
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    func changeDownload(_ action: String) async {
        guard let selected = downloads.first(where: { $0.id == selectedDownloadID }) else { return }
        do {
            if action == "pause" {
                let _: [String: Bool] = try await post("api/downloads/cancel", body: ["id": selected.id])
            } else {
                let _: Download = try await post("api/downloads/resume", body: [
                    "id": selected.id,
                    "interfaceIndices": selectedAdapters.sorted()
                ])
            }
            await refresh()
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    func changeTorrent(_ action: String) async {
        guard let selected = torrents.first(where: { $0.id == selectedTorrentID }) else { return }
        do {
            if action == "pause" {
                let _: [String: Bool] = try await post("api/torrents/cancel", body: ["id": selected.id])
            } else {
                let _: Torrent = try await post("api/torrents/resume", body: [
                    "id": selected.id,
                    "interfaceIndices": selectedAdapters.sorted()
                ])
            }
            await refresh()
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    private func get<T: Decodable>(_ path: String) async throws -> T {
        try await request(path, method: "GET", body: nil)
    }

    private func post<T: Decodable>(_ path: String, body: [String: Any]) async throws -> T {
        try await request(path, method: "POST", body: body)
    }

    private func request<T: Decodable>(_ path: String, method: String, body: [String: Any]?) async throws -> T {
        let url = baseURL.appendingPathComponent(path)
        var request = URLRequest(url: url)
        request.httpMethod = method
        if method != "GET" {
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            request.setValue("1", forHTTPHeaderField: "X-Splixo-Request")
            guard let body else {
                throw NSError(domain: "Splixo", code: 5, userInfo: [NSLocalizedDescriptionKey: "Missing request body."])
            }
            request.httpBody = try JSONSerialization.data(withJSONObject: body)
        }
        let (data, response) = try await session.data(for: request)
        guard let http = response as? HTTPURLResponse else {
            throw NSError(domain: "Splixo", code: 3, userInfo: [NSLocalizedDescriptionKey: "The local service returned an invalid response."])
        }
        guard (200..<300).contains(http.statusCode) else {
            if let apiError = try? decoder.decode(APIError.self, from: data) {
                throw apiError
            }
            throw NSError(domain: "Splixo", code: http.statusCode, userInfo: [NSLocalizedDescriptionKey: "Request failed (\(http.statusCode))."])
        }
        do {
            return try decoder.decode(T.self, from: data)
        } catch {
            throw NSError(domain: "Splixo", code: 4, userInfo: [NSLocalizedDescriptionKey: "Could not read the local service response: \(error.localizedDescription)"])
        }
    }

    private func isTorrentSource(_ value: String) -> Bool {
        if value.lowercased().hasPrefix("magnet:") { return true }
        guard let url = URL(string: value), ["http", "https"].contains(url.scheme?.lowercased() ?? "") else {
            return false
        }
        return url.path.lowercased().hasSuffix(".torrent")
    }
}

@MainActor
final class SplixoAppDelegate: NSObject, NSApplicationDelegate {
    private var statusItem: NSStatusItem?

    func applicationDidFinishLaunching(_ notification: Notification) {
        NSApp.setActivationPolicy(.regular)
        let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
        item.button?.image = NSImage(systemSymbolName: "arrow.down.circle.fill", accessibilityDescription: "Splixo")
        let menu = NSMenu()
        menu.addItem(withTitle: "Open Splixo", action: #selector(openSplixo), keyEquivalent: "")
        menu.addItem(.separator())
        menu.addItem(withTitle: "Exit Splixo", action: #selector(exitSplixo), keyEquivalent: "")
        menu.items.forEach { $0.target = self }
        item.menu = menu
        statusItem = item
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
        false
    }

    @objc private func openSplixo() {
        WindowCommand.shared.open?()
    }

    @objc private func exitSplixo() {
        NSApp.terminate(nil)
    }
}

@main
struct SplixoNativeApp: App {
    @NSApplicationDelegateAdaptor(SplixoAppDelegate.self) private var appDelegate
    @StateObject private var model = SplixoModel()

    var body: some Scene {
        WindowGroup {
            DashboardView()
                .environmentObject(model)
                .frame(minWidth: 880, minHeight: 620)
                .onAppear { model.start() }
                .onDisappear { model.stop() }
        }
        .commands {
            CommandGroup(replacing: .newItem) {}
        }
    }
}

struct DashboardView: View {
    @EnvironmentObject private var model: SplixoModel
    @State private var section: SplixoSection = .system

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 12) {
                Image(systemName: "arrow.down.circle.fill")
                    .font(.system(size: 24))
                    .foregroundStyle(.tint)
                Text("Splixo")
                    .font(.title2.weight(.semibold))
                Spacer()
                Circle()
                    .fill(model.serviceConnected ? Color.green : Color.red)
                    .frame(width: 8, height: 8)
                Text(model.serviceConnected ? "Connected" : "Service unavailable")
                    .foregroundStyle(.secondary)
            }
            .padding()
            Divider()
            HStack(spacing: 0) {
                TextField("Direct URL, magnet link, or .torrent URL", text: $model.source)
                    .textFieldStyle(.roundedBorder)
                    .onSubmit { Task { await model.addTransfer() } }
                Button("Add transfer") { Task { await model.addTransfer() } }
                    .buttonStyle(.borderedProminent)
                    .padding(.leading, 8)
            }
            .padding()
            TabView(selection: $section) {
                SystemView()
                    .tabItem { Label("System-wide", systemImage: "network") }
                    .tag(SplixoSection.system)
                DownloadsView()
                    .tabItem { Label("Downloads", systemImage: "arrow.down.circle") }
                    .tag(SplixoSection.downloads)
                TorrentsView()
                    .tabItem { Label("Torrents", systemImage: "point.3.connected.trianglepath.dotted") }
                    .tag(SplixoSection.torrents)
            }
            .padding(.horizontal)
            if !model.errorMessage.isEmpty {
                Text(model.errorMessage)
                    .font(.callout)
                    .foregroundStyle(.red)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding()
            }
        }
        .confirmationDialog("A download with this URL or filename already exists.",
                            isPresented: $model.showingDuplicateDialog,
                            titleVisibility: .visible) {
            Button("Add duplicate with numbered file name") {
                guard let match = model.duplicateMatches.first else { return }
                Task { await model.chooseDuplicate(.numberedCopy, match: match) }
            }
            if let match = model.duplicateMatches.first(where: { $0.state == "completed" }) {
                Button("Overwrite existing file") {
                    Task { await model.chooseDuplicate(.overwrite, match: match) }
                }
            }
            if let match = model.duplicateMatches.first(where: {
                $0.canResume && ($0.state == "paused" || $0.state == "failed")
            }) {
                Button("Resume existing download") {
                    Task { await model.chooseDuplicate(.resume, match: match) }
                }
            }
            Button("Cancel", role: .cancel) {}
        } message: {
            Text(model.duplicateMatches.first?.name ?? "")
        }
    }
}

struct SystemView: View {
    @EnvironmentObject private var model: SplixoModel

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 18) {
                GroupBox("System-wide router") {
                    HStack {
                        VStack(alignment: .leading, spacing: 4) {
                            Text(routerDescription)
                            if let error = model.router?.lastError, !error.isEmpty {
                                Text(error).foregroundStyle(.red)
                            }
                        }
                        Spacer()
                        Toggle("Enabled", isOn: Binding(
                            get: { model.router?.active ?? false },
                            set: { _ in Task { await model.toggleRouter() } }
                        ))
                        .disabled(model.router?.available != true || model.router?.elevated != true)
                    }
                    .padding(.vertical, 4)
                }

                GroupBox("Adapters") {
                    if model.adapters.isEmpty {
                        Text("No active IPv4 network adapters were found.")
                            .foregroundStyle(.secondary)
                            .frame(maxWidth: .infinity, alignment: .leading)
                    } else {
                        VStack(spacing: 0) {
                            ForEach(model.adapters) { adapter in
                                Toggle(isOn: Binding(
                                    get: { model.selectedAdapters.contains(adapter.interfaceIndex) },
                                    set: { selected in
                                        if selected {
                                            model.selectedAdapters.insert(adapter.interfaceIndex)
                                        } else {
                                            model.selectedAdapters.remove(adapter.interfaceIndex)
                                        }
                                    }
                                )) {
                                    HStack {
                                        VStack(alignment: .leading, spacing: 3) {
                                            Text(adapter.name).fontWeight(.medium)
                                            Text(adapter.address).font(.caption).foregroundStyle(.secondary)
                                        }
                                        Spacer()
                                        Text("↓ \(rate(adapter.downRateBps))")
                                        Text("↑ \(rate(adapter.upRateBps))")
                                    }
                                }
                                .padding(.vertical, 5)
                                if adapter.id != model.adapters.last?.id {
                                    Divider()
                                }
                            }
                        }
                    }
                }

                GroupBox("Local multi-adapter proxy") {
                    HStack {
                        Text(model.proxy?.running == true
                             ? "SOCKS5 \(model.proxy?.socksAddress ?? "")  ·  HTTP \(model.proxy?.httpAddress ?? "")"
                             : "Distribute separate proxy connections across selected adapters.")
                        Spacer()
                        Button(model.proxy?.running == true ? "Stop proxy" : "Start proxy") {
                            Task { await model.toggleProxy() }
                        }
                        .disabled(model.selectedAdapters.isEmpty)
                    }
                    .padding(.vertical, 4)
                }

                GroupBox("Browser integration") {
                    Text(browserDescription)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
            }
            .padding()
        }
    }

    private var routerDescription: String {
        guard let router = model.router else { return "Loading router status…" }
        if !router.available { return "System-wide routing is unavailable on this system." }
        if router.active {
            return "Active | \(router.activeEgress ?? 0) of \(router.egressLimit ?? 0) egress flows. Separate connections are distributed across adapters."
        }
        if !router.elevated {
            return "Off | Administrator approval is required to enable system-wide routing."
        }
        return "Off | Enable only when you want to route IPv4 traffic through Splixo."
    }

    private var browserDescription: String {
        guard let browser = model.browser else { return "Checking browser integration…" }
        if browser.connected { return "Connected | Extension \(browser.extensionId)" }
        if browser.registered { return "Registered | \(browser.extensionPath)" }
        return browser.supported ? "Not registered. Load the browser extension and register its ID." : "Browser integration is unavailable."
    }
}

struct DownloadsView: View {
    @EnvironmentObject private var model: SplixoModel

    var body: some View {
        VStack(spacing: 12) {
            if model.downloads.isEmpty {
                ContentUnavailableView("No downloads", systemImage: "arrow.down.circle",
                                       description: Text("Add a direct file URL above."))
            } else {
                List(selection: $model.selectedDownloadID) {
                    ForEach(model.downloads) { item in
                        VStack(alignment: .leading, spacing: 7) {
                            HStack {
                                Text(item.name).fontWeight(.semibold)
                                Spacer()
                                Text(item.state).foregroundStyle(.secondary)
                            }
                            ProgressView(value: item.progress, total: 100)
                            HStack {
                                Text("\(item.progress, specifier: "%.1f")% · \(bytes(item.downloaded)) / \(bytes(item.size))")
                                Spacer()
                                Text("\(rate(item.speedBps))")
                            }
                            .font(.caption)
                            .foregroundStyle(.secondary)
                            Text(item.location).font(.caption2).foregroundStyle(.tertiary)
                        }
                        .padding(.vertical, 5)
                        .tag(item.id)
                    }
                }
            }
            HStack {
                Button("Pause") { Task { await model.changeDownload("pause") } }
                Button("Resume") { Task { await model.changeDownload("resume") } }
                    .disabled(model.selectedAdapters.isEmpty)
                Spacer()
            }
        }
        .padding()
    }
}

struct TorrentsView: View {
    @EnvironmentObject private var model: SplixoModel

    var body: some View {
        VStack(spacing: 12) {
            if model.torrents.isEmpty {
                ContentUnavailableView("No torrents", systemImage: "point.3.connected.trianglepath.dotted",
                                       description: Text("Add a magnet link or .torrent URL above."))
            } else {
                List(selection: $model.selectedTorrentID) {
                    ForEach(model.torrents) { item in
                        VStack(alignment: .leading, spacing: 7) {
                            HStack {
                                Text(item.name).fontWeight(.semibold)
                                Spacer()
                                Text(item.state).foregroundStyle(.secondary)
                            }
                            ProgressView(value: item.progress, total: 100)
                            HStack {
                                Text("\(item.progress, specifier: "%.1f")% · \(item.peers) peers")
                                Spacer()
                                Text(rate(item.speedBps))
                            }
                            .font(.caption)
                            .foregroundStyle(.secondary)
                            Text(item.location).font(.caption2).foregroundStyle(.tertiary)
                        }
                        .padding(.vertical, 5)
                        .tag(item.id)
                    }
                }
            }
            HStack {
                Button("Pause") { Task { await model.changeTorrent("pause") } }
                Button("Resume") { Task { await model.changeTorrent("resume") } }
                    .disabled(model.selectedAdapters.isEmpty)
                Spacer()
            }
        }
        .padding()
    }
}

private func rate(_ bytesPerSecond: Int64) -> String {
    String(format: "%.2f MB/s", Double(bytesPerSecond) / 1024 / 1024)
}

private func bytes(_ value: Int64) -> String {
    ByteCountFormatter.string(fromByteCount: value, countStyle: .file)
}
