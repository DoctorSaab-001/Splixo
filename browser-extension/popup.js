const enabled = document.querySelector("#enabled");
const extensions = document.querySelector("#extensions");
const excludedSites = document.querySelector("#excluded-sites");
const save = document.querySelector("#save");
const status = document.querySelector("#status");
const duplicateChoices = document.querySelector("#duplicate-choices");
const duplicateList = document.querySelector("#duplicate-list");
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

function formatBytes(value) {
  if (!Number.isFinite(value) || value <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  const power = Math.min(Math.floor(Math.log(value) / Math.log(1024)), units.length - 1);
  const amount = value / (1024 ** power);
  return `${amount.toFixed(power === 0 || amount >= 10 ? 0 : 1)} ${units[power]}`;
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
  await renderDuplicateChoices();
});

function addDuplicateButton(container, request, match, action, label, disabled = false, secondary = false) {
  const button = document.createElement("button");
  button.type = "button";
  button.textContent = label;
  button.disabled = disabled;
  button.dataset.unavailable = String(disabled);
  if (secondary) button.className = "secondary";
  button.addEventListener("click", async () => {
    container.querySelectorAll("button").forEach((item) => { item.disabled = true; });
    status.textContent = "Applying your choice...";
    const result = await chrome.runtime.sendMessage({
      type: "ethify-duplicate-action",
      requestId: request.requestId,
      matchId: match.id,
      action,
    }).catch(() => ({ ok: false }));
    setStatusMessage(result?.ok ? result.message : result?.error || "Could not apply this choice.");
    if (!result?.ok) {
      container.querySelectorAll("button").forEach((item) => {
        item.disabled = item.dataset.unavailable === "true";
      });
    }
    await renderDuplicateChoices();
  });
  container.append(button);
}

async function renderDuplicateChoices() {
  const stored = await chrome.storage.local.get({ pendingBrowserDuplicates: [] });
  const requests = Array.isArray(stored.pendingBrowserDuplicates)
    ? stored.pendingBrowserDuplicates.filter((request) =>
      request && request.expiresAt > Date.now() && Array.isArray(request.duplicates),
    )
    : [];
  duplicateList.replaceChildren();
  duplicateChoices.hidden = requests.length === 0;
  for (const request of requests) {
    for (const match of request.duplicates) {
      if (!match || typeof match.id !== "string") continue;
      const card = document.createElement("article");
      card.className = "duplicate-item";
      const title = document.createElement("h3");
      title.textContent = match.name || request.filename || "Existing transfer";
      const detail = document.createElement("p");
      const sizeText = match.size > 0
        ? `${formatBytes(match.downloaded || 0)} of ${formatBytes(match.size)}`
        : "size unknown";
      detail.textContent = `${match.state || "unknown"} · ${sizeText}${match.location ? ` · ${match.location}` : ""}`;
      const actions = document.createElement("div");
      actions.className = "duplicate-actions";
      addDuplicateButton(actions, request, match, "add", "Add duplicate with numbered filename");
      const canOverwrite = match.kind === "download" && match.state === "completed" && Boolean(match.location);
      addDuplicateButton(
        actions,
        request,
        match,
        "overwrite",
        canOverwrite ? "Overwrite existing file" : "Overwrite existing file (completed only)",
        !canOverwrite,
        true,
      );
      const canResume = match.kind === "download" && (
        (match.canResume && ["paused", "failed"].includes(match.state)) ||
        ["downloading", "resuming", "verifying", "cancelling"].includes(match.state)
      );
      addDuplicateButton(
        actions,
        request,
        match,
        "resume",
        ["downloading", "resuming", "verifying", "cancelling"].includes(match.state)
          ? "Keep existing active download"
          : canResume ? "Resume existing with new link" : "Resume existing (incomplete only)",
        !canResume,
        true,
      );
      const expiry = document.createElement("small");
      expiry.className = "duplicate-expires";
      const minutes = Math.max(1, Math.ceil((request.expiresAt - Date.now()) / 60000));
      expiry.textContent = `Choice expires in about ${minutes} minute${minutes === 1 ? "" : "s"}; the browser copy continues.`;
      card.append(title, detail, actions, expiry);
      duplicateList.append(card);
    }
  }
}

chrome.storage.onChanged.addListener((changes, areaName) => {
  if (areaName !== "local") return;
  if (changes.pendingBrowserDuplicates) void renderDuplicateChoices();
  if (changes.lastResult?.newValue) setStatusMessage(changes.lastResult.newValue);
  if (changes.lastDiagnostic) setDiagnosticDetail(changes.lastDiagnostic.newValue);
});

enabled.addEventListener("change", async () => {
  await chrome.storage.local.set({ enabled: enabled.checked });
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
