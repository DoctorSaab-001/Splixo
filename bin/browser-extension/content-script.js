(() => {
  const mediaExtensions = /\.(?:m3u8|mp3|mp4)(?:$|[?#])/i;
  const interceptedExtensions = new Set([
    "zip", "zipx", "rar", "7z", "tar", "gz", "bz2", "xz", "zst",
    "exe", "msi", "msix", "appx", "iso", "dmg", "pkg", "torrent", "apk", "ipa",
    "mp4", "m4v", "mkv", "mov", "avi", "webm", "m3u8", "mpd",
    "mp3", "m4a", "aac", "flac", "wav", "ogg", "opus",
    "pdf", "apk", "deb", "rpm", "jar", "epub", "csv",
    "docx", "xlsx", "pptx", "bin", "img", "vhd", "vmdk",
  ]);
  const detected = new Set();
  let pill;
  let captureSettings = { enabled: true, extensions: "*", excludedSites: "" };
  let excludedSites = [];
  let observerStarted = false;

  function extensionOf(value) {
    const name = String(value || "").split(/[?#]/, 1)[0].split(/[\\/]/).pop() || "";
    const index = name.lastIndexOf(".");
    return index < 0 ? "" : name.slice(index + 1).toLowerCase();
  }

  function allowedExtensionList() {
    return String(captureSettings.extensions || "*")
      .split(/[,\s]+/)
      .map((value) => value.replace(/^\./, "").toLowerCase())
      .filter(Boolean);
  }

  function captureAllowed(extension, hasDownloadAttr) {
    // Optimistic defaults cover clicks before async settings load; the service worker
    // re-checks authoritative storage before accepting the handoff.
    if (!captureSettings.enabled) return false;
    if (excludedSites.some((site) => location.hostname.toLowerCase() === site ||
                                    location.hostname.toLowerCase().endsWith(`.${site}`))) return false;
    if (!hasDownloadAttr && !interceptedExtensions.has(extension)) return false;
    const allowed = allowedExtensionList();
    return allowed.includes("*") || (Boolean(extension) && allowed.includes(extension));
  }

  function loadCaptureSettings() {
    chrome.storage.local.get({ enabled: true, extensions: "*", excludedSites: "" }, (settings) => {
      captureSettings = settings;
      excludedSites = String(settings.excludedSites || "")
        .split(/[,\s]+/)
        .map((site) => site.trim().replace(/^\*\./, "").toLowerCase())
        .filter(Boolean);
    });
  }

  loadCaptureSettings();
  chrome.storage.onChanged.addListener((changes, area) => {
    if (area !== "local" || (!changes.enabled && !changes.extensions && !changes.excludedSites)) return;
    loadCaptureSettings();
  });

  function reportAltState(pressed) {
    void chrome.runtime.sendMessage({ type: "splixo-alt-state", pressed });
  }

  async function splixoIsReady() {
    try {
      const response = await chrome.runtime.sendMessage({ type: "splixo-is-ready" });
      return response?.ready === true;
    } catch {
      return false;
    }
  }

  function suggestedFilename(link, url) {
    const attr = link.getAttribute("download") || "";
    if (attr) return attr;
    const lastSegment = url.pathname.split("/").pop() || "";
    if (!lastSegment || !lastSegment.includes(".")) return "";
    try { return decodeURIComponent(lastSegment); } catch { return lastSegment; }
  }

  // Clean browser fallback only when Splixo explicitly refuses the handoff: start a
  // normal Brave download without navigating away from the current page.
  function fallbackToBrave(url, filename) {
    const anchor = document.createElement("a");
    anchor.href = url;
    if (filename) anchor.download = filename;
    anchor.style.display = "none";
    document.documentElement.append(anchor);
    anchor.click();
    anchor.remove();
  }

  document.addEventListener("keydown", (event) => {
    if (event.key === "Alt" || event.altKey) reportAltState(true);
  }, true);
  document.addEventListener("keyup", (event) => {
    if (event.key === "Alt" || !event.altKey) reportAltState(false);
  }, true);
  window.addEventListener("blur", () => reportAltState(false));

  // Layer 1: pre-history click interception in the capture phase, before Brave can
  // initiate a download or write to brave://downloads.
  document.addEventListener("click", (event) => {
    if (!event.isTrusted || event.button !== 0 ||
        event.ctrlKey || event.shiftKey || event.altKey || event.metaKey ||
        !(event.target instanceof Element)) return;
    const link = event.target.closest("a[href], area[href]");
    if (!link) return;
    if (link.href.startsWith("magnet:")) {
      if (!captureSettings.enabled) return;
      event.preventDefault();
      event.stopPropagation();
      console.info("[Splixo L1] Magnet click intercepted before Brave download engine");
      void splixoIsReady().then(async (ready) => {
        if (!ready) {
          fallbackToBrave(link.href, "");
          return;
        }
        try {
          const result = await chrome.runtime.sendMessage({
            type: "splixo-magnet",
            url: link.href,
            referer: document.referrer || location.href,
          });
          if (!result?.accepted) fallbackToBrave(link.href, "");
        } catch {
          fallbackToBrave(link.href, "");
        }
      });
      return;
    }

    let url;
    try {
      url = new URL(link.href);
    } catch {
      return;
    }
    if (!["http:", "https:"].includes(url.protocol)) return;
    const hasDownloadAttr = link.hasAttribute("download");
    const filename = suggestedFilename(link, url);
    const extension = extensionOf(filename) || extensionOf(url.pathname);
    if (!captureAllowed(extension, hasDownloadAttr)) return;

    // Preempt immediately: no await before preventDefault/stopPropagation.
    event.preventDefault();
    event.stopPropagation();
    console.info(`[Splixo L1] Link click intercepted for ${url.hostname}`);
    void (async () => {
      try {
        const result = await chrome.runtime.sendMessage({
          type: "splixo-link-download",
          url: url.href,
          filename,
          referer: document.referrer || location.href,
        });
        if (!result?.accepted) fallbackToBrave(url.href, filename);
      } catch {
        fallbackToBrave(url.href, filename);
      }
    })();
  }, true);

  function isYouTubePage() {
    const host = location.hostname.toLowerCase().replace(/^www\./, "");
    return host === "youtube.com" || host === "m.youtube.com" || host === "music.youtube.com";
  }

  function isYouTubeURL(rawURL) {
    try {
      const url = new URL(rawURL, location.href);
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

  function addCandidate(rawURL) {
    // Never offer the pill for YouTube playback: normal streaming must stay
    // untouched. Links and video/audio context-menu entries still hand off.
    if (isYouTubePage()) return;
    if (typeof rawURL !== "string" || !mediaExtensions.test(rawURL)) return;
    let url;
    try {
      url = new URL(rawURL, location.href);
    } catch {
      return;
    }
    if (!["http:", "https:"].includes(url.protocol) || detected.has(url.href)) return;
    detected.add(url.href);
    if (!pill) createPill();
    pill.dataset.url = url.href;
    pill.hidden = false;
  }

  function createPill() {
    const host = document.createElement("div");
    host.style.cssText = "position:fixed;right:18px;bottom:18px;z-index:2147483647";
    const shadow = host.attachShadow({ mode: "closed" });
    const style = document.createElement("style");
    style.textContent = `
      button {
        display:flex; align-items:center; gap:9px; border:1px solid #2d665c;
        border-radius:999px; padding:11px 15px; color:#e7fff5;
        background:#10251f; box-shadow:0 10px 28px #0008;
        font:600 13px "Segoe UI",sans-serif; cursor:pointer;
      }
      button:hover { background:#17352c; }
      button:focus-visible { outline:3px solid #45d6a8; outline-offset:3px; }
      span { color:#6de0b0; font-size:16px; }
    `;
    const button = document.createElement("button");
    button.type = "button";
    button.innerHTML = "<span aria-hidden='true'>↓</span> Download with Splixo";
    button.addEventListener("click", () => {
      if (!host.dataset.url) return;
      console.info("[Splixo L1] Media pill handoff started");
      void chrome.runtime.sendMessage({
        type: "splixo-media-download",
        url: host.dataset.url,
        referer: document.referrer || location.href,
      });
    });
    shadow.append(style, button);
    host.hidden = true;
    host.dataset.url = "";
    (document.documentElement || document.body).append(host);
    pill = host;
  }

  function inspectMedia() {
    for (const media of document.querySelectorAll("video[src], audio[src], video source[src], audio source[src]")) {
      addCandidate(media.currentSrc || media.src);
    }
    for (const entry of performance.getEntriesByType("resource")) addCandidate(entry.name);
  }

  function startMediaObserver() {
    if (observerStarted || !document.documentElement) return;
    observerStarted = true;
    inspectMedia();
    const observer = new MutationObserver(inspectMedia);
    observer.observe(document.documentElement, {
      childList: true,
      subtree: true,
      attributes: true,
      attributeFilter: ["src"],
    });
    window.addEventListener("beforeunload", () => observer.disconnect(), { once: true });
  }

  if (document.documentElement) startMediaObserver();
  else document.addEventListener("DOMContentLoaded", startMediaObserver, { once: true });
})();
