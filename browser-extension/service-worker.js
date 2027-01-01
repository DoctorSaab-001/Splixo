const DEFAULT_EXTENSIONS = "*";
const altPressedTabs = new Set();
const capturingDownloads = new Set();
const acceptedDownloads = new Set();
const preemptedDownloads = new Set();
const preemptPromises = new Map();
const restartingBrowserDownloads = new Set();
const CONTEXT_MENU_ID = "splixo-download-with";
const CONTEXT_MENU_YOUTUBE_ID = "splixo-download-youtube";
// Cached read-only snapshot so chrome.downloads.onCreated/onDeterminingFilename
// can preempt synchronously before any slow async storage/cookie/fetch work.
let captureState = {
  enabled: true,
  extensions: DEFAULT_EXTENSIONS,
  excludedSites: "",
  bypassDomains: [],
  splixoURL: "",
  connected: false,
};
let lastProxySignature = "";
let lastDownloadUiHidden = null;
const requestHeadersByURL = new Map();
const REQUEST_HEADER_CACHE_TTL_MS = 15_000;
const MAX_CACHED_REQUEST_URLS = 512;
const FORWARDED_REQUEST_HEADERS = new Set(["cookie", "referer", "authorization", "user-agent"]);
const tabMediaURLs = new Map();
void chrome.storage.local.remove("lastEraseError");
void chrome.storage.local.remove("pendingBrowserDuplicates");

// Best-effort cleanup for legacy DNR rules left behind by older builds.
// This build intentionally does not use declarativeNetRequest/regexFilter rules;
// download interception is handled by chrome.downloads + content-script logic.
async function removeLegacyDeclarativeNetRequestRules() {
  const dnr = chrome.declarativeNetRequest;
  if (!dnr?.updateDynamicRules) return;
  try {
    const [dynamicRules, sessionRules] = await Promise.all([
      typeof dnr.getDynamicRules === "function" ? dnr.getDynamicRules() : [],
      typeof dnr.getSessionRules === "function" ? dnr.getSessionRules() : [],
    ]);
    const removeRuleIds = dynamicRules.map((rule) => rule?.id).filter(Number.isInteger);
    const removeSessionRuleIds = sessionRules.map((rule) => rule?.id).filter(Number.isInteger);
    if (removeRuleIds.length > 0) {
      await dnr.updateDynamicRules({ removeRuleIds, addRules: [] });
    }
    if (removeSessionRuleIds.length > 0 && typeof dnr.updateSessionRules === "function") {
      await dnr.updateSessionRules({ removeRuleIds: removeSessionRuleIds, addRules: [] });
    }
  } catch {
    // Ignore: permission/API unavailable or no legacy rules to remove.
  }
}

void removeLegacyDeclarativeNetRequestRules();
chrome.runtime.onInstalled.addListener(() => { void removeLegacyDeclarativeNetRequestRules(); });
chrome.runtime.onStartup?.addListener(() => { void removeLegacyDeclarativeNetRequestRules(); });

function redactDiagnosticText(value) {
  return String(value || "")
    .replace(/\bhttps?:\/\/[^\s"'<>]+/gi, (raw) => {
      try {
        const parsed = new URL(raw);
        parsed.username = "";
        parsed.password = "";
        if (parsed.search) parsed.search = "?[REDACTED]";
        if (parsed.hash) parsed.hash = "#[REDACTED]";
        return parsed.href;
      } catch {
        return "[REDACTED URL]";
      }
    })
    .replace(/\b(Bearer|Basic)\s+[^\s,;]+/gi, "$1 [REDACTED]")
    .replace(/((?:authorization|cookie|set-cookie|access[_-]?token|refresh[_-]?token|api[_-]?key|password)\s*[:=]\s*)(?:"[^"]*"|'[^']*'|[^\s,;]+)/gi, "$1[REDACTED]")
    .replace(/([?&](?:token|access_token|refresh_token|signature|sig|key|auth)=)[^&\s#]+/gi, "$1[REDACTED]")
    .slice(0, 2000);
}

async function recordDiagnostic(error) {
  const detail = redactDiagnosticText(error instanceof Error ? error.message : error);
  await chrome.storage.local.set({ lastDiagnostic: detail });
  return detail;
}

function extensionErrorMessage(error, fallback) {
  const detail = redactDiagnosticText(error instanceof Error ? error.message : error).toLowerCase();
  if (/wsaeacces|10013|access permissions/.test(detail)) {
    return "Windows blocked the selected network path. The browser download remains available.";
  }
  if (/timed out|timeout/.test(detail)) {
    return "Splixo did not respond in time. The browser download remains available.";
  }
  return fallback;
}

function splitStoredList(value) {
  return String(value || "")
    .split(/[,\s]+/)
    .map((item) => item.trim().toLowerCase())
    .filter(Boolean);
}

function isSiteExcluded(rawURL, excludedSites) {
  if (!rawURL || excludedSites.length === 0) return false;
  try {
    const hostname = new URL(rawURL).hostname.toLowerCase();
    return excludedSites.some((site) => hostname === site || hostname.endsWith(`.${site}`));
  } catch {
    return false;
  }
}

// Direct download interception via chrome.downloads and content-script (no DNR regexFilter rules).

function pruneRequestHeaderCache(now = Date.now()) {
  for (const [url, cached] of requestHeadersByURL) {
    if (cached.expiresAt <= now) requestHeadersByURL.delete(url);
  }
  while (requestHeadersByURL.size > MAX_CACHED_REQUEST_URLS) {
    requestHeadersByURL.delete(requestHeadersByURL.keys().next().value);
  }
}

function cacheOutgoingHeaders(details) {
  const headers = {};
  for (const header of details.requestHeaders || []) {
    const name = header.name.toLowerCase();
    if (!FORWARDED_REQUEST_HEADERS.has(name) || typeof header.value !== "string") continue;
    headers[name] = name === "cookie" && headers[name]
      ? `${headers[name]}; ${header.value}`
      : header.value;
  }
  const now = Date.now();
  requestHeadersByURL.set(details.url, {
    headers,
    expiresAt: now + REQUEST_HEADER_CACHE_TTL_MS,
  });
  pruneRequestHeaderCache(now);
}

function cachedRequestHeaders(url) {
  const cached = requestHeadersByURL.get(url);
  if (!cached) return {};
  if (cached.expiresAt <= Date.now()) {
    requestHeadersByURL.delete(url);
    return {};
  }
  return { ...cached.headers };
}

chrome.webRequest.onBeforeSendHeaders.addListener(
  cacheOutgoingHeaders,
  { urls: ["http://*/*", "https://*/*"] },
  ["requestHeaders", "extraHeaders"],
);

async function setResult(message, failed = false) {
  const updates = { lastResult: redactDiagnosticText(message) };
  if (!failed) updates.lastDiagnostic = "";
  await chrome.storage.local.set(updates);
  await chrome.action.setBadgeText({ text: failed ? "!" : "" });
  if (failed) await chrome.action.setBadgeBackgroundColor({ color: "#b94c43" });
}

function extensionOf(value) {
  const name = String(value || "").split(/[?#]/, 1)[0].split(/[\\/]/).pop() || "";
  const index = name.lastIndexOf(".");
  return index < 0 ? "" : name.slice(index + 1).toLowerCase();
}

async function captureEnabledFor(value) {
  const settings = await chrome.storage.local.get({
    enabled: true,
    extensions: DEFAULT_EXTENSIONS,
  });
  if (!settings.enabled) return false;
  const allowed = splitStoredList(settings.extensions)
    .map((extension) => extension.replace(/^\./, ""))
    .filter(Boolean);
  const extension = extensionOf(value);
  return !extension || allowed.includes("*") || allowed.includes(extension);
}

function normalizeSiteList(raw) {
  return splitStoredList(raw)
    .map((site) => site.replace(/^\*\./, "").replace(/^\.+/, ""))
    .filter(Boolean);
}

function buildInterceptPAC(port, bypassDomains) {
  const bypass = JSON.stringify(bypassDomains || []);
  return `function FindProxyForURL(url, host) {
  if (!host) return "DIRECT";
  host = host.toLowerCase();
  if (host === "localhost" || host === "127.0.0.1" || host === "::1" ||
      host === "[::1]" || isPlainHostName(host)) return "DIRECT";
  if (host === "local" || dnsDomainIs(host, ".localhost") || dnsDomainIs(host, ".local") ||
      dnsDomainIs(host, ".lan") || dnsDomainIs(host, ".internal") ||
      dnsDomainIs(host, ".home.arpa")) return "DIRECT";
  if (isPrivateIPv4(host)) return "DIRECT";
  var bypass = ${bypass};
  for (var i = 0; i < bypass.length; i++) {
    var d = String(bypass[i]).toLowerCase();
    if (!d) continue;
    if (d.indexOf("/") !== -1) continue;
    if (host === d || dnsDomainIs(host, "." + d)) return "DIRECT";
  }
  return "PROXY 127.0.0.1:${Number(port)}; DIRECT";
}
function isPrivateIPv4(host) {
  var parts = host.split(".");
  if (parts.length !== 4) return false;
  var a = parseInt(parts[0], 10);
  var b = parseInt(parts[1], 10);
  if (isNaN(a) || isNaN(b)) return false;
  if (a === 10 || a === 127) return true;
  if (a === 192 && b === 168) return true;
  if (a === 169 && b === 254) return true;
  if (a === 172 && b >= 16 && b <= 31) return true;
  if (a === 100 && b >= 64 && b <= 127) return true;
  return false;
}
`;
}

async function fetchInterceptStatus(splixoURL) {
  if (!splixoURL) return null;
  try {
    const response = await fetch(`${splixoURL}/api/intercept/status`, { cache: "no-store" });
    if (!response.ok) return null;
    return await response.json();
  } catch {
    return null;
  }
}

async function applyDownloadUiState(captureEnabled) {
  if (!chrome.downloads) return;
  const hideUi = Boolean(captureEnabled);
  if (lastDownloadUiHidden === hideUi) return;
  let handled = false;
  if (typeof chrome.downloads.setUiOptions === "function") {
    try {
      const result = chrome.downloads.setUiOptions({ enabled: !hideUi });
      if (result && typeof result.catch === "function") result.catch(() => {});
      handled = true;
    } catch {
      // Fall through to the legacy shelf toggle below.
    }
  }
  if (!handled && typeof chrome.downloads.setShelfEnabled === "function") {
    try {
      // Deprecated fallback only for builds without downloads.ui support.
      const result = chrome.downloads.setShelfEnabled(!hideUi);
      if (result && typeof result.catch === "function") result.catch(() => {});
    } catch {
      // Optional API unavailable or rejected; history erase still cleans up.
    }
  }
  lastDownloadUiHidden = hideUi;
  console.info(`[Splixo L2] Download UI ${hideUi ? "suppressed" : "restored"} (${handled ? "setUiOptions" : "fallback"})`);
}

async function syncProxyRouting(intercept, settings) {
  const proxyApi = chrome.proxy?.settings;
  if (!proxyApi) return;
  const active = Boolean(
    intercept &&
    settings.enabled !== false &&
    intercept.enabled === true &&
    intercept.running === true &&
    intercept.caTrusted === true &&
    Number(intercept.port) > 0
  );
  try {
    if (active) {
      const bypass = Array.from(new Set([
        ...normalizeSiteList(settings.excludedSites),
        ...(Array.isArray(intercept.bypassDomains) ? intercept.bypassDomains.map((item) => String(item).toLowerCase()) : []),
      ].filter(Boolean)));
      const port = Number(intercept.port);
      const signature = `pac:${port}:${bypass.join(",")}`;
      if (signature === lastProxySignature) return;
      await proxyApi.set({
        value: { mode: "pac_script", pacScript: { data: buildInterceptPAC(port, bypass) } },
        scope: "regular",
      });
      lastProxySignature = signature;
      console.info(`[Splixo Proxy] Zero-Trace routing via 127.0.0.1:${port} with DIRECT fallback (${bypass.length} bypass domains)`);
    } else {
      if (lastProxySignature === "direct") return;
      await proxyApi.clear({ scope: "regular" });
      lastProxySignature = "direct";
      console.info("[Splixo Proxy] Zero-Trace intercept inactive; browser proxy cleared (direct)");
    }
  } catch (error) {
    console.info(`[Splixo Proxy] Could not update browser proxy: ${redactDiagnosticText(error instanceof Error ? error.message : error)}`);
  }
}

async function syncExcludedSitesToIntercept(splixoURL, rawExcludedSites, backendBypassDomains) {
  const userSites = normalizeSiteList(rawExcludedSites);
  if (!splixoURL || userSites.length === 0) return;
  const existing = new Set((backendBypassDomains || []).map((domain) => String(domain).toLowerCase()));
  const missing = userSites.filter((site) => !existing.has(site) && !site.includes("/"));
  if (missing.length === 0) return;
  try {
    await fetch(`${splixoURL}/api/intercept/bypass`, {
      method: "POST",
      headers: { "Content-Type": "text/plain" },
      body: JSON.stringify({ bypassDomains: [...existing, ...missing] }),
    });
  } catch {
    // Best-effort sync; the extension still applies excludedSites in its own PAC.
  }
}

async function refreshCaptureState() {
  try {
    const [settings, urlRecord] = await Promise.all([
      chrome.storage.local.get({ enabled: true, extensions: DEFAULT_EXTENSIONS, excludedSites: "" }),
      chrome.storage.local.get({ splixoURL: "" }),
    ]);
    const splixoURL = typeof urlRecord.splixoURL === "string" ? urlRecord.splixoURL : "";
    const connected = splixoURL ? await splixoIsReady(splixoURL).catch(() => false) : false;
    const intercept = connected ? await fetchInterceptStatus(splixoURL) : null;
    const bypassDomains = Array.isArray(intercept?.bypassDomains)
      ? intercept.bypassDomains.map((domain) => String(domain).toLowerCase()).filter(Boolean)
      : [];
    captureState = {
      enabled: settings.enabled !== false,
      extensions: settings.extensions || DEFAULT_EXTENSIONS,
      excludedSites: settings.excludedSites || "",
      bypassDomains,
      splixoURL,
      connected,
    };
    await applyDownloadUiState(captureState.enabled);
    await syncProxyRouting(intercept, settings);
    if (connected) await syncExcludedSitesToIntercept(splixoURL, settings.excludedSites, bypassDomains);
  } catch {
    // Keep last known-good snapshot.
  }
}

function cachedExcludedSites() {
  return Array.from(new Set([
    ...normalizeSiteList(captureState.excludedSites),
    ...(captureState.bypassDomains || []),
  ]));
}

function canPreemptBrowserDownload(item) {
  if (!item || !Number.isInteger(item.id) || !item.url || !/^https?:\/\//i.test(item.url)) return false;
  if (capturingDownloads.has(item.id) || acceptedDownloads.has(item.id) ||
      preemptedDownloads.has(item.id) || restartingBrowserDownloads.has(item.id)) return false;
  if (altPressedTabs.has(item.tabId)) return false;
  if (!captureState.enabled || !captureState.connected || !captureState.splixoURL) return false;
  const excluded = cachedExcludedSites();
  if (isSiteExcluded(item.finalUrl || item.url, excluded) || isSiteExcluded(item.referrer, excluded)) return false;
  const allowed = splitStoredList(captureState.extensions || DEFAULT_EXTENSIONS)
    .map((extension) => extension.replace(/^\./, ""))
    .filter(Boolean);
  const extension = extensionOf(item.filename || browserFilename(item.finalUrl || item.url) || "");
  return Boolean(extension) && (allowed.includes("*") || allowed.includes(extension));
}

function tryDisableDownloadShelf() {
  // Primary suppression is chrome.downloads.setUiOptions({ enabled: false });
  // applyDownloadUiState falls back to the legacy shelf toggle only when needed.
  void applyDownloadUiState(captureState.enabled);
}

async function appendResultWarning(warning) {
  if (!warning) return;
  const current = await chrome.storage.local.get({ lastResult: "" });
  await setResult(`${current.lastResult || "Download handled."} ${warning}`.trim());
}

function pruneTrackingSets() {
  for (const set of [acceptedDownloads, preemptedDownloads, restartingBrowserDownloads]) {
    while (set.size > 512) set.delete(set.values().next().value);
  }
}

async function splixoIsReady(splixoURL) {
  const response = await fetch(`${splixoURL}/api/browser-integration`);
  if (!response.ok) return false;
  const status = await response.json();
  const allowedExtensionIDs = Array.isArray(status.extensionIds)
    ? status.extensionIds
    : [status.extensionId];
  return status.supported === true &&
    status.registered === true &&
    allowedExtensionIDs.includes(chrome.runtime.id);
}

async function ensureSplixo() {
  let hostResult;
  try {
    hostResult = await chrome.runtime.sendNativeMessage("com.splixo.native_host", {
      action: "ensure-running",
      extensionId: chrome.runtime.id,
    });
  } catch (error) {
    const detail = error instanceof Error ? error.message : String(error);
    throw new Error(`Splixo Native Messaging host unavailable: ${detail}`);
  }
  if (!hostResult?.ok) {
    throw new Error(hostResult?.error || "Could not start Splixo");
  }
  const splixoURL = hostResult.url;
  if (typeof splixoURL !== "string" || !/^http:\/\/127\.0\.0\.1:\d+$/.test(splixoURL)) {
    throw new Error("Splixo Native Messaging host returned an invalid service URL");
  }
  await chrome.storage.local.set({ splixoURL });
  for (let attempt = 0; attempt < 30; attempt++) {
    try {
      if (await splixoIsReady(splixoURL)) {
        captureState.splixoURL = splixoURL;
        captureState.connected = true;
        return splixoURL;
      }
    } catch {
      // The service may still be starting.
    }
    await new Promise((resolve) => setTimeout(resolve, 200));
  }
  throw new Error("Splixo did not become ready; open Network / Diagnostics and register this extension ID");
}

async function browserHeaders(url, referer = "") {
  const headers = cachedRequestHeaders(url);
  if (!Object.prototype.hasOwnProperty.call(headers, "cookie")) {
    const cookies = await chrome.cookies.getAll({ url });
    const cookie = cookies.map(({ name, value }) => `${name}=${value}`).join("; ");
    if (cookie) headers.cookie = cookie;
  }
  if (!Object.prototype.hasOwnProperty.call(headers, "user-agent")) {
    headers["user-agent"] = navigator.userAgent;
  }
  if (!Object.prototype.hasOwnProperty.call(headers, "referer") && referer) {
    headers.referer = referer;
  }
  return headers;
}

function browserFilename(path) {
  return typeof path === "string" ? path.split(/[\\/]/).pop() || "" : "";
}

async function finalizeBrowserDownloadRemoval(id) {
  if (!Number.isInteger(id)) return "";
  try {
    const [current] = await chrome.downloads.search({ id });
    if (!current) return ""; // Already erased by the duplicate-resolution path.
    if (current.state === "in_progress" || current.state === "interrupted") {
      await chrome.downloads.cancel(id).catch(() => {});
    }
    // Bounded poll: Brave needs a moment to transition the canceled item to
    // "interrupted" before erase reliably removes the history row.
    for (let attempt = 0; attempt < 5; attempt++) {
      const [latest] = await chrome.downloads.search({ id }).catch(() => []);
      if (!latest) return "";
      if (latest.state === "interrupted" || latest.state === "complete") break;
      await new Promise((resolve) => setTimeout(resolve, 100));
    }
    const erased = await chrome.downloads.erase({ id }).catch(() => []);
    const ok = Array.isArray(erased) && erased.includes(id);
    await chrome.storage.local.set({ lastEraseSucceeded: ok });
    if (!ok) {
      const warning = "Brave's canceled history entry may still be visible.";
      await appendResultWarning(warning);
      return warning;
    }
    tryDisableDownloadShelf();
    return "";
  } catch (error) {
    await recordDiagnostic(error);
    await chrome.storage.local.set({ lastEraseSucceeded: false });
    const warning = "Brave may still show the canceled download in history.";
    await appendResultWarning(warning);
    return warning;
  }
}

function preemptBrowserDownload(id) {
  if (!Number.isInteger(id)) return Promise.resolve();
  const existing = preemptPromises.get(id);
  if (existing) return existing;
  const task = (async () => {
    console.info(`[Splixo L2] Cancel + erase browser download ${id}`);
    await chrome.downloads.pause(id).catch(() => {});
    await chrome.downloads.cancel(id).catch(() => {});
    for (let attempt = 0; attempt < 5; attempt++) {
      const [current] = await chrome.downloads.search({ id }).catch(() => []);
      if (!current) {
        preemptedDownloads.delete(id);
        return;
      }
      if (current.state === "interrupted" || current.state === "complete") break;
      await new Promise((resolve) => setTimeout(resolve, 100));
    }
    const erased = await chrome.downloads.erase({ id }).catch(() => []);
    if (Array.isArray(erased) && erased.includes(id)) {
      preemptedDownloads.delete(id);
      console.info(`[Splixo L2] Removed browser download entry ${id}`);
    } else {
      console.info(`[Splixo L2] Awaiting state change to erase browser download ${id}`);
    }
  })().finally(() => preemptPromises.delete(id));
  preemptPromises.set(id, task);
  return task;
}

async function fallbackToBrowserDownload(item) {
  const url = item.finalUrl || item.url;
  preemptedDownloads.delete(item.id);
  try {
    await chrome.downloads.erase({ id: item.id }).catch(() => {});
  } catch {
    // Ignore: nothing to clean up if the canceled entry was already gone.
  }
  try {
    const newId = await chrome.downloads.download({
      url,
      filename: item.filename || undefined,
      referrer: item.referrer || undefined,
      saveAs: false,
    });
    restartingBrowserDownloads.add(newId);
    await appendResultWarning("Splixo could not accept this file; Brave is handling the download instead.");
  } catch (error) {
    await recordDiagnostic(error);
    await setResult("Splixo could not accept this download and Brave could not restart it. Retry the link.", true);
  }
}

async function captureDownload(item, { preempted = false, allowPending = false } = {}) {
  if (!item?.url || !/^https?:\/\//i.test(item.url) ||
      acceptedDownloads.has(item.id) || capturingDownloads.has(item.id) ||
      restartingBrowserDownloads.has(item.id)) return;
  if (altPressedTabs.has(item.tabId)) return;
  // Synchronous guard: no await before adding to capturingDownloads.
  capturingDownloads.add(item.id);
  let handoffAccepted = false;
  let shouldFallbackToBrave = false;
  try {
    if (!preempted) {
      // Cold start / unknown state: verify eligibility BEFORE pausing any Brave download.
      const settings = await chrome.storage.local.get({ excludedSites: "" });
      const excludedSites = splitStoredList(settings.excludedSites).map((site) => site.replace(/^\*\./, ""));
      if (isSiteExcluded(item.finalUrl || item.url, excludedSites) ||
          isSiteExcluded(item.referrer, excludedSites)) return;
      if (!(await captureEnabledFor(item.filename || item.finalUrl || item.url))) return;
      // Pause immediately once eligible, before slow handoff work.
      await chrome.downloads.pause(item.id).catch(() => {});
    }
    const [latest] = await chrome.downloads.search({ id: item.id });
    const current = latest || item;
    if (!preempted && !allowPending && current.state !== "in_progress") return;
    const result = await forwardToSplixo(
      current.finalUrl || current.url || item.url,
      current.referrer || item.referrer,
      current,
    );
    if (result.accepted) {
      acceptedDownloads.add(item.id);
      handoffAccepted = true;
      await finalizeBrowserDownloadRemoval(item.id);
    } else if (preempted) {
      // Splixo refused after we paused/canceled: erase the canceled shell and let
      // Brave perform a fresh download so nothing is lost or left in history.
      shouldFallbackToBrave = true;
    } else {
      await chrome.downloads.resume(item.id).catch(() => {});
    }
  } finally {
    if (shouldFallbackToBrave) await fallbackToBrowserDownload(item);
    capturingDownloads.delete(item.id);
    pruneTrackingSets();
  }
}

async function forwardToSplixo(url, referer = "", browserItem, requestedFilename = "") {
  let acceptedDownloadID = "";
  let browserWasCanceled = false;
  try {
    const parsedURL = new URL(url);
    const isMagnet = parsedURL.protocol === "magnet:";
    if ((!isMagnet && !["http:", "https:"].includes(parsedURL.protocol)) ||
        (!isMagnet && (parsedURL.username || parsedURL.password))) {
      throw new Error("Splixo can only capture HTTP or HTTPS download links");
    }
    url = parsedURL.href;
    const settings = await chrome.storage.local.get({ excludedSites: "" });
    const excludedSites = splitStoredList(settings.excludedSites).map((site) => site.replace(/^\*\./, ""));
    if (!isMagnet && (isSiteExcluded(url, excludedSites) || isSiteExcluded(referer, excludedSites))) {
      return { accepted: false, duplicate: false };
    }
    const splixoURL = await ensureSplixo();
    const networksResponse = await fetch(`${splixoURL}/api/download-networks`);
    if (!networksResponse.ok) throw new Error("Splixo could not read active adapters");
    const networks = await networksResponse.json();
    const interfaceIndices = networks.map((network) => network.interfaceIndex);
    if (interfaceIndices.length < 1) throw new Error("Connect at least one active adapter");

    const isTorrent = isMagnet || /\.torrent(?:$|[?#])/i.test(url) ||
      /\.torrent$/i.test(requestedFilename || browserItem?.filename || "");
    const filename = browserFilename(requestedFilename || browserItem?.filename);
    const headers = isMagnet ? {} : await browserHeaders(url, referer);
    const size = Number.isFinite(browserItem?.totalBytes) && browserItem.totalBytes > 0
      ? Math.floor(browserItem.totalBytes)
      : 0;
    const response = await fetch(`${splixoURL}/api/${isTorrent ? "torrents" : "downloads"}`, {
      method: "POST",
      headers: { "Content-Type": "text/plain" },
      body: JSON.stringify(isTorrent
        ? { source: url, interfaceIndices, headers }
        : { url, interfaceIndices, headers, size, ...(filename ? { filename } : {}) }),
    });
    let result = await response.json().catch(() => ({}));
    if (!response.ok && response.status === 409 && Array.isArray(result.duplicates)) {
      if (!isTorrent) {
        const prompt = await postBrowserDuplicatePrompt(splixoURL, {
          url,
          filename: filename || browserFilename(url) || "download",
          size,
          headers,
          interfaceIndices,
        });
        const resolved = await waitForBrowserDuplicatePrompt(splixoURL, prompt.id);
        if (resolved?.status === "cancelled" || resolved?.action === "cancel") {
          await setResult(browserDuplicateResolvedMessage(resolved, filename || browserFilename(url) || "download"));
          return { accepted: true, duplicate: true, dismissed: true };
        }
        if (!resolved || resolved.status === "expired") {
          await setResult("Duplicate prompt was not handled in Splixo; the browser download will continue.");
          return { accepted: false, duplicate: true };
        }
        const browserWarning = await maybeCancelBrowserAfterResolvedDuplicate(browserItem?.id, resolved, splixoURL);
        await setResult(browserDuplicateResolvedMessage(resolved, filename || browserFilename(url) || "download", browserWarning));
        return { accepted: true, duplicate: true };
      }
      const pendingResponse = await fetch(`${splixoURL}/api/browser-downloads/pending`, {
        method: "POST",
        headers: { "Content-Type": "text/plain" },
        body: JSON.stringify({
          kind: isTorrent ? "torrent" : "download",
          url,
          filename,
          size,
          headers,
          interfaceIndices,
        }),
      });
      const pendingResult = await pendingResponse.json().catch(() => ({}));
      if (!pendingResponse.ok) {
        throw new Error(pendingResult.error || "Splixo could not queue the duplicate decision");
      }
      result = pendingResult;
    } else if (!response.ok) {
      throw new Error(result.error || "Splixo could not capture this download");
    }
    if (!result.action && (typeof result.id !== "string" || !result.id)) {
      throw new Error("Splixo accepted the request without returning a transfer ID");
    }

    acceptedDownloadID = result.id || "";
    let downloadAccepted = true;
    let historyWarning = "";
    if (browserItem) {
      const [current] = await chrome.downloads.search({ id: browserItem.id });
      if (current) {
        const cancelError = await chrome.downloads.cancel(browserItem.id).catch((error) => error);
        if (cancelError) {
          if (acceptedDownloadID && !isTorrent) await cancelSplixoDownload(acceptedDownloadID, splixoURL);
          throw cancelError;
        }
        browserWasCanceled = true;
        historyWarning = await finalizeBrowserDownloadRemoval(browserItem.id);
      }
    }
    await reportConnection(splixoURL);
    const captured = result.action === "already_completed"
      ? `${result.name || "Download"} is already complete in Splixo.`
      : result.action === "resumed"
        ? `Resumed ${result.name || "download"} in Splixo.`
        : result.action === "already_active"
          ? `${result.name || "Download"} is already active in Splixo.`
          : `Captured ${result.name || (isTorrent ? "torrent" : "browser download")} in Splixo.`;
    await setResult(browserWasCanceled
      ? `${captured} ${historyWarning || "Removed the canceled Brave history entry."}`
      : captured);
    return { accepted: downloadAccepted, duplicate: false };
  } catch (error) {
    await recordDiagnostic(error);
    await setResult(browserWasCanceled
      ? "Splixo accepted the download but could not stop the browser copy."
      : browserItem
        ? extensionErrorMessage(error, "Could not hand this download to Splixo. The browser download continues.")
        : extensionErrorMessage(error, "Could not capture this download in Splixo."), true);
    return { accepted: false, duplicate: false };
  }
}


async function postBrowserDuplicatePrompt(splixoURL, payload) {
  const response = await fetch(`${splixoURL}/api/browser-downloads/prompt`, {
    method: "POST",
    headers: { "Content-Type": "text/plain" },
    body: JSON.stringify(payload),
  });
  const result = await response.json().catch(() => ({}));
  if (!response.ok) throw new Error(result.error || "Splixo could not create the duplicate prompt");
  if (!result.id) throw new Error("Splixo did not return a duplicate prompt ID");
  return result;
}

async function waitForBrowserDuplicatePrompt(splixoURL, id, timeoutMs = 180000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    let response;
    try {
      response = await fetch(`${splixoURL}/api/browser-downloads/prompt?id=${encodeURIComponent(id)}`);
    } catch {
      await new Promise((resolve) => setTimeout(resolve, 1000));
      continue;
    }
    const result = await response.json().catch(() => ({}));
    const status = result?.status;
    if (status === "resolved" || status === "cancelled" || status === "expired") return result;
    await new Promise((resolve) => setTimeout(resolve, 800));
  }
  return { status: "expired" };
}

function browserDuplicateResolvedMessage(resolved, fallbackName, browserWarning = "") {
  const name = resolved.name || fallbackName || "download";
  let msg;
  if (resolved.action === "open") msg = `${name} is already complete in Splixo.`;
  else if (resolved.action === "resume") msg = `Resumed ${name} in Splixo.`;
  else if (resolved.action === "overwrite") msg = `Started a fresh replacement for ${name} in Splixo.`;
  else if (resolved.action === "add") msg = `Added ${name} as a copy in Splixo.`;
  else if (resolved.action === "cancel") msg = `Duplicate prompt dismissed for ${name}.`;
  else msg = `${name} was handled in Splixo.`;
  return `${msg}${browserWarning}`;
}

async function maybeCancelBrowserAfterResolvedDuplicate(browserDownloadId, resolved, splixoURL) {
  if (!Number.isInteger(browserDownloadId)) return "";
  const [browserItem] = await chrome.downloads.search({ id: browserDownloadId });
  if (!browserItem) return "";
  if (browserItem.state !== "in_progress" && browserItem.state !== "interrupted") {
    if (browserItem.state === "complete") return " The browser copy finished while you were choosing and was left in place.";
    return "";
  }
  try {
    await chrome.downloads.cancel(browserDownloadId).catch(() => {});
  } catch (error) {
    await recordDiagnostic(error);
  }
  const warning = await finalizeBrowserDownloadRemoval(browserDownloadId);
  if (warning) return ` ${warning}`;
  // If browser cancellation failed, undo the Splixo transfer so the file is not lost.
  if (browserItem.state === "in_progress" && resolved && resolved.transferId &&
      (resolved.action === "add" || resolved.action === "overwrite")) {
    const [after] = await chrome.downloads.search({ id: browserDownloadId });
    if (after?.state === "in_progress") {
      try { await cancelSplixoDownload(resolved.transferId, splixoURL); } catch {}
      return " Could not stop the browser copy; the Splixo copy was rolled back.";
    }
  }
  return "";
}
async function cancelSplixoDownload(id, splixoURL) {
  const response = await fetch(`${splixoURL}/api/downloads/cancel`, {
    method: "POST",
    headers: { "Content-Type": "text/plain" },
    body: JSON.stringify({ id }),
  });
  if (!response.ok && response.status !== 409) {
    throw new Error("Could not stop the temporary Splixo download");
  }
  for (let attempt = 0; attempt < 20; attempt++) {
    const downloadsResponse = await fetch(`${splixoURL}/api/downloads`);
    if (!downloadsResponse.ok) throw new Error("Could not read Splixo download status");
    const downloads = await downloadsResponse.json();
    const task = downloads.find((download) => download.id === id);
    if (!task || task.state === "completed" || task.state === "cancelled") return;
    if (task.state === "paused" || task.state === "failed") {
      const discardResponse = await fetch(`${splixoURL}/api/downloads/discard`, {
        method: "POST",
        headers: { "Content-Type": "text/plain" },
        body: JSON.stringify({ id }),
      });
      if (!discardResponse.ok) throw new Error("Could not discard the temporary Splixo download");
      return;
    }
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
  throw new Error("Splixo did not stop the temporary download");
}

async function reportConnection() {
  try {
    const baseURL = await ensureSplixo();
    const response = await fetch(`${baseURL}/api/browser-integration/heartbeat`, {
      method: "POST",
      headers: { "Content-Type": "text/plain" },
      body: JSON.stringify({ extensionId: chrome.runtime.id }),
    });
    if (!response.ok) throw new Error(`Splixo rejected the extension heartbeat (${response.status})`);
    await setResult(`Connected to Splixo at ${new URL(baseURL).host}`);
  } catch (error) {
    await recordDiagnostic(error);
    await setResult(extensionErrorMessage(error, "Could not connect to Splixo. Check that the desktop app is running."), true);
  }
}

chrome.runtime.onMessage.addListener((message, sender, sendResponse) => {
  if (sender.id !== chrome.runtime.id || !Number.isInteger(sender.tab?.id)) return;
  if (message?.type === "splixo-alt-state") {
    if (message.pressed) altPressedTabs.add(sender.tab.id);
    else altPressedTabs.delete(sender.tab.id);
    return;
  }
  if (message?.type === "splixo-alt-bypass" && typeof message.url === "string") {
    sendResponse({ ok: true });
    return false;
  }
  if (message?.type === "splixo-link-download" &&
      typeof message.url === "string" && typeof message.referer === "string") {
    forwardToSplixo(message.url, message.referer, undefined, message.filename).then((result) => {
      sendResponse(result);
    }).catch(() => {
      sendResponse({ accepted: false, duplicate: false });
    });
    return true;
  }
  if (message?.type === "splixo-media-download" && typeof message.url === "string") {
    void forwardToSplixo(message.url, message.referer || "");
  } else if (message?.type === "splixo-magnet" && typeof message.url === "string") {
    forwardToSplixo(message.url, message.referer || "").then(sendResponse)
      .catch(() => sendResponse({ accepted: false, duplicate: false }));
    return true;
  }
});

chrome.runtime.onMessage.addListener((message, sender, sendResponse) => {
  if (sender.id !== chrome.runtime.id || message?.type !== "splixo-is-ready") return;
  chrome.storage.local.get({ splixoURL: "" }).then(async (stored) => {
    const url = typeof stored.splixoURL === "string" ? stored.splixoURL : "";
    if (!url) {
      sendResponse({ ready: false });
      return;
    }
    const ready = await splixoIsReady(url).catch(() => false);
    sendResponse({ ready });
  }).catch(() => sendResponse({ ready: false }));
  return true;
});

chrome.runtime.onMessage.addListener((message, sender, sendResponse) => {
  if (sender.id !== chrome.runtime.id || typeof message?.url !== "string" ||
      message.type !== "splixo-handoff") return;
  if (isYouTubeURL(message.url)) {
    downloadYouTubeToSplixo(message.url).then((result) => {
      chrome.storage.local.set({
        lastHandoffAccepted: result?.accepted === true,
        lastHandoffURL: result?.accepted ? message.url : "",
      });
      sendResponse(result ?? { accepted: false, duplicate: false });
    }).catch(() => {
      sendResponse({ accepted: false, duplicate: false });
    });
    return true;
  }
  forwardToSplixo(message.url, "", undefined).then((result) => {
    chrome.storage.local.set({
      lastHandoffAccepted: result.accepted,
      lastHandoffURL: result.accepted ? message.url : "",
    });
    sendResponse(result);
  }).catch(() => {
    sendResponse({ accepted: false, duplicate: false });
  });
  return true;
});

chrome.downloads.onCreated.addListener((item) => {
  // Layer 2: preempt synchronously BEFORE any slow async work so Brave never leaves
  // an in-progress or canceled entry in brave://downloads. Runs only for domains
  // the local intercept proxy bypassed (local/LAN, banks, excluded sites).
  const preempted = canPreemptBrowserDownload(item);
  if (preempted) {
    preemptedDownloads.add(item.id);
    console.info(`[Splixo L2] onCreated preempting browser download ${item.id}`);
    void preemptBrowserDownload(item.id);
  }
  void captureDownload(item, { preempted });
});

chrome.downloads.onDeterminingFilename.addListener((item, suggest) => {
  const wasPreempted = preemptedDownloads.has(item.id);
  const preempted = wasPreempted || canPreemptBrowserDownload(item);
  if (preempted) {
    preemptedDownloads.add(item.id);
    if (!wasPreempted) console.info(`[Splixo L2] onDeterminingFilename preempting browser download ${item.id}`);
    void preemptBrowserDownload(item.id);
  }
  void captureDownload(item, { preempted, allowPending: true }).catch((error) => {
    void recordDiagnostic(error);
    void setResult("Could not inspect this browser download.", true);
  });
  suggest();
});

chrome.downloads.onChanged.addListener((delta) => {
  if (delta.state?.current === "complete" || delta.state?.current === "interrupted") {
    restartingBrowserDownloads.delete(delta.id);
    if (preemptedDownloads.has(delta.id)) {
      // Canceled shell reached a terminal state; erase the row and make sure it
      // never lingers in brave://downloads.
      void preemptBrowserDownload(delta.id);
      return;
    }
  }
  if (preemptedDownloads.has(delta.id)) {
    void preemptBrowserDownload(delta.id);
    return;
  }
  if (delta.state?.current !== "in_progress" && !delta.url?.current) return;
  void chrome.downloads.search({ id: delta.id })
    .then(([item]) => item && captureDownload(item))
    .catch((error) => {
      void recordDiagnostic(error);
      void setResult("Could not inspect this browser download.", true);
    });
});

chrome.storage.onChanged.addListener((changes, area) => {
  if (area === "local" && (changes.enabled || changes.extensions || changes.excludedSites || changes.splixoURL)) {
    void refreshCaptureState();
  }
});

function contextMenuFilename(rawURL) {
  try {
    const parsed = new URL(rawURL);
    const base = parsed.pathname.split("/").pop() || "";
    return decodeURIComponent(base);
  } catch {
    return "";
  }
}

function isYouTubeURL(rawURL) {
  try {
    const url = new URL(rawURL);
    const host = url.hostname.toLowerCase().replace(/^www\./, "");
    if (host === "youtu.be")
      return url.pathname.length > 1;
    if (host === "youtube.com" || host === "m.youtube.com" || host === "music.youtube.com") {
      return ["/watch", "/shorts/", "/embed/", "/live/"].some((path) =>
        url.pathname === path || url.pathname.startsWith(path));
    }
  } catch {
    return false;
  }
  return false;
}

async function downloadYouTubeToSplixo(url) {
  const { splixoURL = "" } = await chrome.storage.local.get("splixoURL");
  if (!splixoURL)
    throw new Error("Splixo is not configured. Open the Splixo popup and connect it first.");
  const response = await fetch(`${splixoURL}/api/youtube/download`, {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-Splixo-Request": "1" },
    body: JSON.stringify({ url, formatId: "best" }),
  });
  const payload = await response.json().catch(() => ({}));
  if (!response.ok)
    throw new Error(payload.error || `YouTube download failed (${response.status}).`);
  return {
    accepted: true,
    duplicate: false,
    id: payload.id || "",
    name: payload.title || payload.url || url,
    state: payload.state || "downloading",
  };
}

function setupContextMenu() {
  if (!chrome.contextMenus?.create) return;
  chrome.contextMenus.removeAll(() => {
    chrome.contextMenus.create({
      id: CONTEXT_MENU_ID,
      title: "Download with Splixo",
      contexts: ["link", "video", "audio"],
    }, () => {
      // Reading lastError clears benign duplicate-ID errors after worker restarts.
      void chrome.runtime.lastError;
    });
    chrome.contextMenus.create({
      id: CONTEXT_MENU_YOUTUBE_ID,
      title: "Download YouTube with Splixo",
      contexts: ["link", "video", "audio"],
    }, () => {
      void chrome.runtime.lastError;
    });
  });
}

chrome.contextMenus.onClicked.addListener((info, tab) => {
  if (!info || info.menuItemId !== CONTEXT_MENU_ID && info.menuItemId !== CONTEXT_MENU_YOUTUBE_ID) return;
  const url = info.linkUrl || info.srcUrl || info.pageUrl || "";
  if (!/^(https?|magnet):/i.test(url)) return;
  const isMagnet = /^magnet:/i.test(url);
  console.info(`[Splixo L1] Context menu handoff (${isMagnet ? "magnet" : "http"})`);
  if (isYouTubeURL(url) && !isMagnet) {
    void downloadYouTubeToSplixo(url).then((result) => {
      if (!result?.accepted) void setResult("Could not start the YouTube download in Splixo.", true);
    }).catch((error) => {
      void setResult(error?.message || "Could not start the YouTube download in Splixo.", true);
    });
    return;
  }
  const filename = isMagnet ? "" : contextMenuFilename(url);
  void forwardToSplixo(url, info.pageUrl || tab?.url || "", undefined, filename).then((result) => {
    if (!result?.accepted) void setResult("Could not start the context-menu download in Splixo.", true);
  });
});

chrome.runtime.onInstalled.addListener(() => {
  chrome.alarms.create("splixo-browser-status", { periodInMinutes: 0.5 });
  setupContextMenu();
  void refreshCaptureState();
  void reportConnection();
});

chrome.runtime.onStartup.addListener(() => {
  chrome.alarms.create("splixo-browser-status", { periodInMinutes: 0.5 });
  setupContextMenu();
  void refreshCaptureState();
  void reportConnection();
});

chrome.alarms.onAlarm.addListener((alarm) => {
  if (alarm.name === "splixo-browser-status") {
    void refreshCaptureState();
    void reportConnection();
  }
});

chrome.alarms.create("splixo-browser-status", { periodInMinutes: 0.5 });
setupContextMenu();
void chrome.storage.local.get({ enabled: true }).then((stored) => applyDownloadUiState(stored.enabled !== false)).catch(() => {});
void refreshCaptureState();
void reportConnection();

chrome.tabs.onRemoved.addListener((tabId) => {
  altPressedTabs.delete(tabId);
  tabMediaURLs.delete(tabId);
});

chrome.webRequest.onBeforeRequest.addListener(
  (details) => {
    if (!/^https?:\/\//i.test(details.url)) return;
    if (!/\.(?:m3u8|mpd|mp4)(?:$|[?#])/i.test(details.url)) return;
    tabMediaURLs.set(details.tabId, details.url);
  },
  { urls: ["http://*/*", "https://*/*"], types: ["xmlhttprequest", "media", "other"] },
);
