(() => {
  const mediaExtensions = /\.(?:m3u8|mp3|mp4)(?:$|[?#])/i;
  const interceptedExtensions = new Set([
    "zip", "rar", "7z", "tar", "gz", "bz2", "xz",
    "exe", "msi", "msix", "appx", "iso", "dmg", "pkg", "torrent",
    "mp4", "m4v", "mkv", "mov", "avi", "webm", "m3u8",
    "mp3", "m4a", "aac", "flac", "wav", "ogg",
    "pdf", "apk", "deb", "rpm",
  ]);
  const detected = new Set();
  let pill;
  let captureSettings;
  let excludedSites = [];

  function extensionOf(value) {
    const name = String(value || "").split(/[?#]/, 1)[0].split(/[\\/]/).pop() || "";
    const index = name.lastIndexOf(".");
    return index < 0 ? "" : name.slice(index + 1).toLowerCase();
  }

  function captureAllowed(extension, hasDownloadAttr = false) {
    if (!captureSettings?.enabled) return false;
    if (excludedSites.includes(location.hostname.toLowerCase())) return false;
    if (!hasDownloadAttr && !interceptedExtensions.has(extension)) return false;
    const allowed = String(captureSettings.extensions || "*")
      .split(/[,\s]+/)
      .map((value) => value.replace(/^\./, "").toLowerCase())
      .filter(Boolean);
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

  document.addEventListener("keydown", (event) => {
    if (event.key === "Alt" || event.altKey) reportAltState(true);
  }, true);
  document.addEventListener("keyup", (event) => {
    if (event.key === "Alt" || !event.altKey) reportAltState(false);
  }, true);
  window.addEventListener("blur", () => reportAltState(false));
  document.addEventListener("click", (event) => {
    if (!event.isTrusted || event.altKey || !(event.target instanceof Element)) return;
    const link = event.target.closest("a[href]");
    if (!link) return;
    if (link.href.startsWith("magnet:")) {
      if (!captureSettings?.enabled) return;
      event.preventDefault();
      event.stopPropagation();
      void splixoIsReady().then(async (ready) => {
        if (!ready) {
          location.href = link.href;
          return;
        }
        try {
          const result = await chrome.runtime.sendMessage({
            type: "splixo-magnet",
            url: link.href,
            referer: location.href,
          });
          if (!result?.accepted) location.href = link.href;
        } catch {
          location.href = link.href;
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
    const downloadName = hasDownloadAttr ? link.getAttribute("download") || "" : "";
    const extension = extensionOf(downloadName) || extensionOf(url.pathname);
    if (!captureAllowed(extension, hasDownloadAttr)) return;

    event.preventDefault();
    event.stopPropagation();
    void (async () => {
      try {
        const result = await chrome.runtime.sendMessage({
          type: "splixo-link-download",
          url: url.href,
          filename: downloadName,
          referer: window.location.href,
        });
        if (!result?.accepted) location.href = url.href;
      } catch {
        location.href = url.href;
      }
    })();
  }, true);

  function addCandidate(rawURL) {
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
      void chrome.runtime.sendMessage({
        type: "splixo-media-download",
        url: host.dataset.url,
        referer: location.href,
      });
    });
    shadow.append(style, button);
    host.hidden = true;
    host.dataset.url = "";
    document.documentElement.append(host);
    pill = host;
  }

  function inspectMedia() {
    for (const media of document.querySelectorAll("video[src], audio[src], video source[src], audio source[src]")) {
      addCandidate(media.currentSrc || media.src);
    }
    for (const entry of performance.getEntriesByType("resource")) addCandidate(entry.name);
  }

  document.addEventListener("DOMContentLoaded", inspectMedia, { once: true });
  inspectMedia();
  const observer = new MutationObserver(inspectMedia);
  observer.observe(document.documentElement, {
    childList: true,
    subtree: true,
    attributes: true,
    attributeFilter: ["src"],
  });
  window.addEventListener("beforeunload", () => observer.disconnect(), { once: true });
})();
