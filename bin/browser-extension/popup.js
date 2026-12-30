const enabled = document.querySelector("#enabled");
const extensions = document.querySelector("#extensions");
const excludedSites = document.querySelector("#excluded-sites");
const save = document.querySelector("#save");
const status = document.querySelector("#status");
const diagnostics = document.querySelector("#diagnostics");
const diagnosticDetail = document.querySelector("#diagnostic-detail");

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

function setStatusMessage(value) {
  const message = redactDiagnosticText(value);
  status.textContent = /https?:\/\/|wsaeacces|10013|dial tcp|access permissions|authorization|bearer\s/i.test(message)
    ? "Splixo could not complete the action. Expand technical details for more information."
    : message;
}

function setDiagnosticDetail(value) {
  const detail = redactDiagnosticText(value);
  diagnostics.hidden = !detail;
  diagnosticDetail.textContent = detail;
}

chrome.storage.local.get({
  enabled: true,
  extensions: "*",
  excludedSites: "",
  lastResult: "",
  lastDiagnostic: "",
}).then(async (settings) => {
  enabled.checked = settings.enabled;
  extensions.value = settings.extensions;
  excludedSites.value = settings.excludedSites;
  if (settings.lastResult) setStatusMessage(settings.lastResult);
  setDiagnosticDetail(settings.lastDiagnostic);
});

chrome.storage.onChanged.addListener((changes, areaName) => {
  if (areaName !== "local") return;
  if (changes.lastResult?.newValue) setStatusMessage(changes.lastResult.newValue);
  if (changes.lastDiagnostic) setDiagnosticDetail(changes.lastDiagnostic.newValue);
});

enabled.addEventListener("change", async () => {
  await chrome.storage.local.set({ enabled: enabled.checked });
  if (!enabled.checked && typeof chrome.downloads?.setShelfEnabled === "function") {
    try { await chrome.downloads.setShelfEnabled(true); } catch {}
  }
  setStatusMessage(enabled.checked
    ? "Splixo will capture supported downloads."
    : "Browser download capture is off.");
});

save.addEventListener("click", async () => {
  const allowed = extensions.value
    .split(/[,\s]+/)
    .map((extension) => extension.replace(/^\./, "").toLowerCase())
    .filter((extension) => extension === "*" || /^[a-z0-9]{1,12}$/.test(extension));
  if (allowed.length === 0) {
    setStatusMessage("Enter * for all downloads, or extensions such as zip, pdf, or mp4.");
    return;
  }
  const value = [...new Set(allowed)].join(",");
  const sites = excludedSites.value
    .split(/[,\s]+/)
    .map((site) => site.trim().toLowerCase())
    .map((site) => site.replace(/^https?:\/\//, "").replace(/\/.*$/, "").replace(/^\*\./, ""))
    .filter((site) => /^[a-z0-9.-]+$/.test(site));
  await chrome.storage.local.set({ extensions: value, excludedSites: [...new Set(sites)].join(",") });
  extensions.value = value;
  excludedSites.value = [...new Set(sites)].join(",");
  setStatusMessage("Download filters saved.");
});
