const params = new URLSearchParams(location.search);
const target = params.get("url");
const status = document.querySelector("#status");

function browserURL(raw) {
  try {
    const url = new URL(raw);
    return ["http:", "https:"].includes(url.protocol) ? url.href : "";
  } catch {
    return "";
  }
}

async function main() {
  const url = browserURL(target);
  if (!url) {
    status.textContent = "Invalid download URL.";
    return;
  }
  const result = await chrome.runtime.sendMessage({
    type: "splixo-handoff",
    url,
  });
  if (result?.accepted) {
    status.textContent = "Download captured by Splixo.";
    setTimeout(() => window.close(), 250);
    return;
  }
  status.textContent = "Splixo could not capture this file. Continuing in Brave.";
  setTimeout(() => { location.replace(url); }, 500);
}

void main();
