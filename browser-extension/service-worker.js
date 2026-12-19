const DEFAULT_EXTENSIONS = "*";
const altPressedTabs = new Set();
const capturingDownloads = new Set();
const acceptedDownloads = new Set();
const duplicateActionsInFlight = new Set();
const requestHeadersByURL = new Map();
const REQUEST_HEADER_CACHE_TTL_MS = 15_000;
const MAX_CACHED_REQUEST_URLS = 512;
const PENDING_BROWSER_DUPLICATE_TTL_MS = 15 * 60 * 1000;
const MAX_PENDING_BROWSER_DUPLICATES = 16;
const FORWARDED_REQUEST_HEADERS = new Set(["cookie", "referer", "authorization", "user-agent"]);
const DNR_RULE_ID = 1;
const SESSION_ALLOW_RULE_MIN = 1000;
const SESSION_ALLOW_RULE_MAX = 1999;
let nextSessionAllowRuleID = SESSION_ALLOW_RULE_MIN;
const DNR_EXTENSIONS = [
  "zip","rar","7z","tar","gz","bz2","xz","exe","msi","msix","appx","iso",
  "dmg","pkg","torrent","mp4","m4v","mkv","mov","avi","webm","m3u8","mpd",
  "mp3","m4a","aac","flac","wav","ogg","pdf","apk","deb","rpm",
];
const tabMediaURLs = new Map();
void chrome.storage.local.remove("lastEraseError");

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

async function allowURLInSessionDNR(rawURL) {
  let parsed;
  try {
    parsed = new URL(rawURL);
  } catch {
    return;
  }
  if (!["http:", "https:"].includes(parsed.protocol)) return;
  const id = nextSessionAllowRuleID;
  nextSessionAllowRuleID = nextSessionAllowRuleID >= SESSION_ALLOW_RULE_MAX
    ? SESSION_ALLOW_RULE_MIN
    : nextSessionAllowRuleID + 1;
  try {
    await chrome.declarativeNetRequest.updateSessionRules({
      removeRuleIds: [id],
      addRules: [{
        id,
        priority: 100,
        action: { type: "allow" },
        condition: {
          urlFilter: parsed.href,
          resourceTypes: ["main_frame", "sub_frame", "other"],
        },
      }],
    });
    setTimeout(() => {
      void chrome.declarativeNetRequest.updateSessionRules({ removeRuleIds: [id] }).catch(() => {});
    }, 20_000);
  } catch {
    // Session DNR allow rules are best-effort.
  }
}

async function updateSplixoDNRRules() {
  let ready = false;
  let ethifyURL = "";
  try {
    const stored = await chrome.storage.local.get({ ethifyURL: "" });
    ethifyURL = typeof stored.ethifyURL === "string" ? stored.ethifyURL : "";
    if (ethifyURL) ready = await ethifyIsReady(ethifyURL);
  } catch {}

  const removeRuleIds = ready ? [] : [DNR_RULE_ID];
  const addRules = [];
  if (ready) {
    const settings = await chrome.storage.local.get({
      enabled: true,
      extensions: "*",
      excludedSites: "",
    });
    if (!settings.enabled) ready = false;
    if (ready) {
      const allowed = splitStoredList(settings.extensions).map((value) => value.replace(/^\./, ""));
      const excludedSites = splitStoredList(settings.excludedSites)
        .map((site) => site.replace(/^\*\./, ""));
      const catchAll = allowed.includes("*") || allowed.length === 0;
      const types = catchAll
        ? DNR_EXTENSIONS
        : allowed.filter((value) => DNR_EXTENSIONS.includes(value) && !value.startsWith("!"));
      if (types.length > 0) {
        const base = chrome.runtime.getURL("handoff.html");
        addRules.push({
          id: DNR_RULE_ID,
          priority: 1,
          action: {
            type: "redirect",
            redirect: { regexSubstitution: `${base}?url=\\0` },
          },
          condition: {
            regexFilter: `^https?://[^?#]+\\.(${types.join("|")})(?:[?#]|$)`,
            resourceTypes: ["main_frame", "sub_frame", "other"],
            excludedInitiatorDomains: excludedSites,
          },
        });
      }
    }
  }
  await chrome.declarativeNetRequest.updateDynamicRules({
    removeRuleIds: removeRuleIds.length > 0 ? removeRuleIds : [DNR_RULE_ID],
    addRules,
  });
  return ready;
}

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
  await chrome.storage.local.set({ lastResult: redactDiagnosticText(message) });
  await chrome.action.setBadgeText({ text: failed ? "!" : "" });
  if (failed) await chrome.action.setBadgeBackgroundColor({ color: "#b94c43" });
}

function extensionOf(value) {
  const name = value.split(/[?#]/, 1)[0].split(/[\\/]/).pop() || "";
  const index = name.lastIndexOf(".");
  return index < 0 ? "" : name.slice(index + 1).toLowerCase();
}

async function captureEnabledFor(value, hasKnownFilename = true) {
  const settings = await chrome.storage.local.get({
    enabled: true,
    extensions: DEFAULT_EXTENSIONS,
  });
  if (!settings.enabled) return false;
  const allowed = settings.extensions
    .split(/[,\s]+/)
    .map((extension) => extension.replace(/^\./, "").toLowerCase())
    .filter(Boolean);
  if (allowed.includes("*")) return true;
  const extension = extensionOf(value);
  if (!extension) return hasKnownFilename;
  return allowed.includes(extension);
}

async function ethifyIsReady(ethifyURL) {
  const response = await fetch(`${ethifyURL}/api/browser-integration`);
  if (!response.ok) return false;
  const status = await response.json();
  const allowedExtensionIDs = Array.isArray(status.extensionIds)
    ? status.extensionIds
    : [status.extensionId];
  return status.supported === true &&
    status.registered === true &&
    allowedExtensionIDs.includes(chrome.runtime.id);
}

async function ensureEthify() {
  let hostResult;
  try {
    hostResult = await chrome.runtime.sendNativeMessage("com.ethify.native_host", {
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
  const ethifyURL = hostResult.url;
  if (typeof ethifyURL !== "string" || !/^http:\/\/127\.0\.0\.1:\d+$/.test(ethifyURL)) {
    throw new Error("Splixo Native Messaging host returned an invalid service URL");
  }
  await chrome.storage.local.set({ ethifyURL });
  for (let attempt = 0; attempt < 30; attempt++) {
    try {
      if (await ethifyIsReady(ethifyURL)) {
        await updateSplixoDNRRules();
        return ethifyURL;
      }
    } catch {
      // The service may still be starting.
    }
    await new Promise((resolve) => setTimeout(resolve, 200));
  }
  await updateSplixoDNRRules();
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

async function readPendingBrowserDuplicates() {
  const stored = await chrome.storage.local.get({ pendingBrowserDuplicates: [] });
  const pending = Array.isArray(stored.pendingBrowserDuplicates)
    ? stored.pendingBrowserDuplicates
    : [];
  const current = pending.filter((item) =>
    item && typeof item.requestId === "string" && item.expiresAt > Date.now(),
  );
  if (current.length !== pending.length) {
    await chrome.storage.local.set({ pendingBrowserDuplicates: current });
    await syncDuplicateBadge(current.length);
  }
  return current;
}

async function syncDuplicateBadge(count) {
  await chrome.action.setBadgeText({ text: count > 0 ? String(Math.min(count, 9)) : "" });
  if (count > 0) await chrome.action.setBadgeBackgroundColor({ color: "#b98432" });
}

async function openDuplicatePopupWindow() {
  const popupBase = chrome.runtime.getURL("popup.html");
  try {
    const windows = await chrome.windows.getAll({ populate: true, windowTypes: ["popup"] });
    const existing = windows.find((win) =>
      Array.isArray(win.tabs) && win.tabs.some((tab) => typeof tab.url === "string" && tab.url.startsWith(popupBase)),
    );
    if (existing?.id) {
      await chrome.windows.update(existing.id, { focused: true });
      return;
    }
    await chrome.windows.create({
      url: `${popupBase}?duplicate=1`,
      type: "popup",
      width: 420,
      height: 540,
      focused: true,
    });
  } catch {
    // Fall back to toolbar badge if popup window creation is blocked.
  }
}

async function queueBrowserDuplicateChoice(request) {
  const pending = await readPendingBrowserDuplicates();
  const existing = pending.find((item) =>
    item.browserDownloadId === request.browserDownloadId &&
    item.url === request.url &&
    item.filename === request.filename,
  );
  if (existing) {
    await openDuplicatePopupWindow();
    return existing;
  }
  if (pending.length >= MAX_PENDING_BROWSER_DUPLICATES) {
    throw new Error("Too many duplicate choices are waiting. Resolve one in the extension popup first.");
  }
  const item = {
    ...request,
    requestId: `${Date.now()}-${Math.random().toString(36).slice(2)}`,
    expiresAt: Date.now() + PENDING_BROWSER_DUPLICATE_TTL_MS,
  };
  pending.push(item);
  await chrome.storage.local.set({ pendingBrowserDuplicates: pending });
  await syncDuplicateBadge(pending.length);
  await openDuplicatePopupWindow();
  return item;
}

function parentFolder(path) {
  if (typeof path !== "string") return "";
  const separator = Math.max(path.lastIndexOf("/"), path.lastIndexOf("\\"));
  return separator > 0 ? path.slice(0, separator) : "";
}

async function captureDownload(item, allowPending = false) {
  if (!item.url || !/^https?:\/\//i.test(item.url) ||
      (!allowPending && item.state !== "in_progress") ||
      acceptedDownloads.has(item.id)) return;
  const pendingDuplicates = await readPendingBrowserDuplicates();
  if (pendingDuplicates.some((pending) => pending.browserDownloadId === item.id)) return;
  if (capturingDownloads.has(item.id)) return;
  if (altPressedTabs.has(item.tabId)) return;
  const settings = await chrome.storage.local.get({ excludedSites: "" });
  const excludedSites = splitStoredList(settings.excludedSites).map((site) => site.replace(/^\*\./, ""));
  if (isSiteExcluded(item.finalUrl || item.url, excludedSites) || isSiteExcluded(item.referrer, excludedSites)) {
    return;
  }
  const hasKnownFilename = allowPending || Boolean(item.filename);
  if (!(await captureEnabledFor(item.filename || item.url, hasKnownFilename))) return;
  capturingDownloads.add(item.id);
  try {
    const [latest] = await chrome.downloads.search({ id: item.id });
    const current = latest || item;
    const result = await forwardToEthify(
      current.finalUrl || current.url || item.url,
      current.referrer || item.referrer,
      current,
    );
    if (result.accepted) acceptedDownloads.add(item.id);
  } finally {
    capturingDownloads.delete(item.id);
  }
}

async function forwardToEthify(url, referer = "", browserItem, requestedFilename = "") {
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
    const ethifyURL = await ensureEthify();
    const networksResponse = await fetch(`${ethifyURL}/api/download-networks`);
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
    const response = await fetch(`${ethifyURL}/api/${isTorrent ? "torrents" : "downloads"}`, {
      method: "POST",
      headers: { "Content-Type": "text/plain" },
      body: JSON.stringify(isTorrent
        ? { source: url, interfaceIndices, headers }
        : { url, interfaceIndices, headers, size, ...(filename ? { filename } : {}) }),
    });
    let result = await response.json().catch(() => ({}));
    if (!response.ok && response.status === 409 && Array.isArray(result.duplicates)) {
      if (!isTorrent) {
        await queueBrowserDuplicateChoice({
          browserDownloadId: Number.isInteger(browserItem?.id) ? browserItem.id : null,
          url,
          filename: filename || browserFilename(url) || "download",
          size,
          headers,
          interfaceIndices,
          duplicates: result.duplicates.filter((match) => match && typeof match.id === "string").slice(0, 20),
        });
        await setResult(browserItem
          ? "A matching transfer exists. Choose an option in the duplicate popup; the browser copy continues until you choose."
          : "A matching transfer exists. Choose an option in the duplicate popup.");
        return { accepted: true, duplicate: true };
      }
      const pendingResponse = await fetch(`${ethifyURL}/api/browser-downloads/pending`, {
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
      if (current?.state === "in_progress") {
        try {
          await chrome.downloads.cancel(browserItem.id);
          browserWasCanceled = true;
        } catch (error) {
          if (acceptedDownloadID && !isTorrent) await cancelEthifyDownload(acceptedDownloadID, ethifyURL);
          throw error;
        }
        try {
          const erased = await chrome.downloads.erase({ id: browserItem.id });
          const eraseSucceeded = erased.includes(browserItem.id);
          await chrome.storage.local.set({ lastEraseSucceeded: eraseSucceeded });
          if (!eraseSucceeded) {
            historyWarning = "Brave's canceled history entry may still be visible.";
          }
        } catch (error) {
          await recordDiagnostic(error);
          await chrome.storage.local.set({ lastEraseSucceeded: false });
          historyWarning = "Brave may still show the canceled download in history.";
        }
      }
    }
    await reportConnection(ethifyURL);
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

async function cancelEthifyDownload(id, ethifyURL) {
  const response = await fetch(`${ethifyURL}/api/downloads/cancel`, {
    method: "POST",
    headers: { "Content-Type": "text/plain" },
    body: JSON.stringify({ id }),
  });
  if (!response.ok && response.status !== 409) {
    throw new Error("Could not stop the temporary Splixo download");
  }
  for (let attempt = 0; attempt < 20; attempt++) {
    const downloadsResponse = await fetch(`${ethifyURL}/api/downloads`);
    if (!downloadsResponse.ok) throw new Error("Could not read Splixo download status");
    const downloads = await downloadsResponse.json();
    const task = downloads.find((download) => download.id === id);
    if (!task || task.state === "completed" || task.state === "cancelled") return;
    if (task.state === "paused" || task.state === "failed") {
      const discardResponse = await fetch(`${ethifyURL}/api/downloads/discard`, {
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

async function resolveBrowserDuplicateChoice(requestId, matchId, action) {
  if (!["add", "overwrite", "resume", "dismiss"].includes(action)) {
    throw new Error("Choose Add duplicate, Overwrite, Resume, or Dismiss.");
  }
  const pending = await readPendingBrowserDuplicates();
  const request = pending.find((item) => item.requestId === requestId);
  if (!request) throw new Error("This duplicate choice expired; the browser download was left alone.");
  if (action === "dismiss") {
    const remaining = pending.filter((item) => item.requestId !== requestId);
    await chrome.storage.local.set({ pendingBrowserDuplicates: remaining });
    await syncDuplicateBadge(remaining.length);
    const dismissedMessage = Number.isInteger(request.browserDownloadId)
      ? "Skipped Splixo capture; the browser download was left running."
      : "Dismissed duplicate download prompt.";
    await setResult(dismissedMessage);
    return dismissedMessage;
  }
  const match = request.duplicates.find((item) => item.id === matchId);
  if (!match) throw new Error("The selected existing transfer is no longer available.");

  if (Number.isInteger(request.browserDownloadId)) {
    const [browserItem] = await chrome.downloads.search({ id: request.browserDownloadId });
    if (browserItem?.state === "complete") {
      throw new Error("The browser copy already finished and was left untouched; no second action was started.");
    }
  }

  const ethifyURL = await ensureEthify();
  const outputDirectory = match.kind === "download" ? parentFolder(match.location) : "";
  const post = async (path, body) => {
    const response = await fetch(`${ethifyURL}${path}`, {
      method: "POST",
      headers: { "Content-Type": "text/plain" },
      body: JSON.stringify(body),
    });
    const result = await response.json().catch(() => ({}));
    if (!response.ok) throw new Error(result.error || `Splixo rejected the ${action} choice.`);
    return result;
  };

  let createdID = "";
  let message = "";
  if (action === "add") {
    const created = await post("/api/downloads", {
      url: request.url,
      interfaceIndices: request.interfaceIndices,
      headers: request.headers,
      filename: request.filename,
      ...(outputDirectory ? { outputDirectory } : {}),
      size: request.size,
      allowDuplicate: true,
    });
    if (typeof created.id !== "string" || !created.id) {
      throw new Error("Splixo did not return the new transfer ID.");
    }
    createdID = created.id;
    message = `Added ${created.name || request.filename} as a numbered copy.`;
  } else if (action === "overwrite") {
    if (match.kind !== "download" || match.state !== "completed" || !outputDirectory) {
      throw new Error("Only a completed download with a known file location can be overwritten.");
    }
    const replacement = await post("/api/downloads", {
      url: request.url,
      interfaceIndices: request.interfaceIndices,
      headers: request.headers,
      filename: match.name,
      outputDirectory,
      size: request.size,
      replaceId: match.id,
    });
    if (typeof replacement.id !== "string" || !replacement.id) {
      throw new Error("Splixo did not return the replacement transfer ID.");
    }
    createdID = replacement.id;
    message = `Started a fresh replacement for ${match.name}; the old file stays safe until the new download completes.`;
  } else if (match.kind === "download" &&
      ["downloading", "resuming", "verifying", "cancelling"].includes(match.state)) {
    message = `${match.name} is already active in Splixo.`;
  } else {
    if (match.kind !== "download" || !match.canResume ||
        !["paused", "failed"].includes(match.state)) {
      throw new Error("Only an incomplete, resumable download can use the refreshed link.");
    }
    const resumed = await post("/api/downloads/refresh", {
      id: match.id,
      url: request.url,
      interfaceIndices: request.interfaceIndices,
      headers: request.headers,
    });
    message = `Resumed ${resumed.name || match.name} using the new link.`;
  }

  let browserWarning = "";
  if (Number.isInteger(request.browserDownloadId)) {
    const [browserItem] = await chrome.downloads.search({ id: request.browserDownloadId });
    if (browserItem?.state === "in_progress") {
      try {
        await chrome.downloads.cancel(request.browserDownloadId);
      } catch (error) {
        if (createdID) await cancelEthifyDownload(createdID, ethifyURL);
        await recordDiagnostic(error);
        const recovery = createdID
          ? "The new Splixo transfer was stopped."
          : "The existing Splixo transfer remains active.";
        throw new Error(`Could not stop the browser copy. ${recovery}`);
      }
      try {
        const erased = await chrome.downloads.erase({ id: request.browserDownloadId });
        if (!erased.includes(request.browserDownloadId)) {
          browserWarning = " The canceled browser entry may remain in history.";
        }
      } catch {
        browserWarning = " The canceled browser entry may remain in history.";
      }
    } else if (browserItem?.state === "complete") {
      browserWarning = " The browser copy finished while you were choosing and was left in place.";
    }
  }

  await chrome.storage.local.set({
    pendingBrowserDuplicates: pending.filter((item) => item.requestId !== requestId),
  });
  await syncDuplicateBadge(pending.length - 1);
  await setResult(`${message}${browserWarning}`);
  return `${message}${browserWarning}`;
}

chrome.runtime.onMessage.addListener((message, sender, sendResponse) => {
  if (sender.id !== chrome.runtime.id || message?.type !== "ethify-duplicate-action") return;
  if (duplicateActionsInFlight.has(message.requestId)) {
    sendResponse({ ok: false, error: "That duplicate choice is already being applied." });
    return;
  }
  duplicateActionsInFlight.add(message.requestId);
  resolveBrowserDuplicateChoice(message.requestId, message.matchId, message.action)
    .then((result) => sendResponse({ ok: true, message: result }))
    .catch((error) => {
      void recordDiagnostic(error);
      const message = extensionErrorMessage(error, "Could not apply this choice. The current download was left unchanged.");
      void setResult(message, true);
      sendResponse({ ok: false, error: message });
    })
    .finally(() => duplicateActionsInFlight.delete(message.requestId));
  return true;
});

async function reportConnection() {
  try {
    const baseURL = await ensureEthify();
    const response = await fetch(`${baseURL}/api/browser-integration/heartbeat`, {
      method: "POST",
      headers: { "Content-Type": "text/plain" },
      body: JSON.stringify({ extensionId: chrome.runtime.id }),
    });
    if (!response.ok) throw new Error(`Splixo rejected the extension heartbeat (${response.status})`);
    await updateSplixoDNRRules();
    await setResult(`Connected to Splixo at ${new URL(baseURL).host}`);
  } catch (error) {
    await recordDiagnostic(error);
    await setResult(extensionErrorMessage(error, "Could not connect to Splixo. Check that the desktop app is running."), true);
  }
}

chrome.runtime.onMessage.addListener((message, sender, sendResponse) => {
  if (sender.id !== chrome.runtime.id || !Number.isInteger(sender.tab?.id)) return;
  if (message?.type === "ethify-alt-state") {
    if (message.pressed) altPressedTabs.add(sender.tab.id);
    else altPressedTabs.delete(sender.tab.id);
    return;
  }
  if (message?.type === "ethify-alt-bypass" && typeof message.url === "string") {
    void allowURLInSessionDNR(message.url).then(() => sendResponse({ ok: true }));
    return true;
  }
  if (message?.type === "ethify-link-download" &&
      typeof message.url === "string" && typeof message.referer === "string") {
    forwardToEthify(message.url, message.referer, undefined, message.filename).then(async (result) => {
      if (!result.accepted) await allowURLInSessionDNR(message.url);
      sendResponse(result);
    }).catch(async () => {
      await allowURLInSessionDNR(message.url);
      sendResponse({ accepted: false, duplicate: false });
    });
    return true;
  }
  if (message?.type === "ethify-media-download" && typeof message.url === "string") {
    void forwardToEthify(message.url, message.referer || "");
  } else if (message?.type === "ethify-magnet" && typeof message.url === "string") {
    forwardToEthify(message.url, message.referer || "").then(sendResponse)
      .catch(() => sendResponse({ accepted: false, duplicate: false }));
    return true;
  }
});

chrome.runtime.onMessage.addListener((message, sender, sendResponse) => {
  if (sender.id !== chrome.runtime.id || message?.type !== "ethify-is-ready") return;
  chrome.storage.local.get({ ethifyURL: "" }).then(async (stored) => {
    const url = typeof stored.ethifyURL === "string" ? stored.ethifyURL : "";
    if (!url) {
      sendResponse({ ready: false });
      return;
    }
    const ready = await ethifyIsReady(url).catch(() => false);
    if (ready) await updateSplixoDNRRules();
    sendResponse({ ready });
  }).catch(() => sendResponse({ ready: false }));
  return true;
});

chrome.runtime.onMessage.addListener((message, sender, sendResponse) => {
  if (sender.id !== chrome.runtime.id || typeof message?.url !== "string" ||
      message.type !== "ethify-handoff") return;
  forwardToEthify(message.url, "", undefined).then(async (result) => {
    if (!result.accepted) await allowURLInSessionDNR(message.url);
    chrome.storage.local.set({
      lastHandoffAccepted: result.accepted,
      lastHandoffURL: result.accepted ? message.url : "",
    });
    sendResponse(result);
  }).catch(async () => {
    await allowURLInSessionDNR(message.url);
    sendResponse({ accepted: false, duplicate: false });
  });
  return true;
});

chrome.downloads.onCreated.addListener((item) => {
  void captureDownload(item);
});

chrome.downloads.onDeterminingFilename.addListener((item, suggest) => {
  void captureDownload(item, true).catch((error) => {
    void recordDiagnostic(error);
    void setResult("Could not inspect this browser download.", true);
  });
  suggest();
});

chrome.downloads.onChanged.addListener((delta) => {
  if (delta.state?.current !== "in_progress" && !delta.url?.current) return;
  void chrome.downloads.search({ id: delta.id })
    .then(([item]) => item && captureDownload(item))
    .catch((error) => {
      void recordDiagnostic(error);
      void setResult("Could not inspect this browser download.", true);
    });
});

chrome.runtime.onInstalled.addListener(() => {
  chrome.alarms.create("ethify-browser-status", { periodInMinutes: 0.5 });
  void reportConnection();
});

chrome.runtime.onStartup.addListener(() => {
  chrome.alarms.create("ethify-browser-status", { periodInMinutes: 0.5 });
  void reportConnection();
});

chrome.alarms.onAlarm.addListener((alarm) => {
  if (alarm.name === "ethify-browser-status") {
    void reportConnection();
    void readPendingBrowserDuplicates();
  }
});

chrome.alarms.create("ethify-browser-status", { periodInMinutes: 0.5 });
void reportConnection();

chrome.tabs.onRemoved.addListener((tabId) => {
  altPressedTabs.delete(tabId);
  tabMediaURLs.delete(tabId);
});

chrome.storage.onChanged.addListener((changes, areaName) => {
  if (areaName !== "local") return;
  if (changes.enabled || changes.extensions || changes.excludedSites) {
    void updateSplixoDNRRules();
  }
});

chrome.webRequest.onBeforeRequest.addListener(
  (details) => {
    if (!/^https?:\/\//i.test(details.url)) return;
    if (!/\.(?:m3u8|mpd|mp4)(?:$|[?#])/i.test(details.url)) return;
    tabMediaURLs.set(details.tabId, details.url);
  },
  { urls: ["http://*/*", "https://*/*"], types: ["xmlhttprequest", "media", "other"] },
);
