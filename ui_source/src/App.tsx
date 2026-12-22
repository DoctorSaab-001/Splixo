import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent, type KeyboardEvent as ReactKeyboardEvent, type MouseEvent, type PointerEvent as ReactPointerEvent, type ReactNode } from "react";

type Link = {
  interfaceIndex: number;
  name: string;
  address: string;
  color: string;
  enabled: boolean;
  downloaded: number;
  speedBps: number;
};

type Network = {
  interfaceIndex: number;
  name: string;
  address: string;
};

type DownloadNetwork = Network & {
  downloaded: number;
  speedBps: number;
};

type Download = {
  kind?: "download" | "torrent";
  matchReason?: string;
  id: string;
  name: string;
  addedAt: string;
  state: string;
  source: string;
  location: string;
  size: number;
  downloaded: number;
  speedBps: number;
  progress: number;
  error?: string;
  canResume: boolean;
  autoRetry: boolean;
  addressRefreshRequired?: boolean;
  restartedFromStart?: boolean;
  verificationStatus?: string;
  verificationDone?: number;
  verificationTotal?: number;
  verificationProgress?: number;
  networks: DownloadNetwork[];
};

type DownloadLocation = {
  directory: string;
};

type DownloadDialog = {
  kind?: "download" | "torrent";
  url: string;
  name: string;
  size: number;
  supportsRange?: boolean;
  defaultDirectory: string;
  category: string;
  outputDirectory: string;
  headers?: Record<string, string>;
  allowDuplicate?: boolean;
};

type DuplicateDownloadPrompt = {
  incoming: DownloadDialog;
  matches: Download[];
};

type DuplicateTorrentPrompt = {
  source: string;
  matches: TorrentDownload[];
};

type BrowserDuplicateNotice = {
  id: string;
  name: string;
  kind: "download" | "torrent";
  state: string;
  action: "already_active" | "resumed" | "already_completed";
};

type TorrentDownload = {
  kind?: "download" | "torrent";
  matchReason?: string;
  id: string;
  name: string;
  addedAt: string;
  state: string;
  source: string;
  location: string;
  size: number;
  downloaded: number;
  speedBps: number;
  uploadSpeedBps: number;
  progress: number;
  peers: number;
  error?: string;
  canResume: boolean;
  networks: string[];
  piecesComplete: number;
  piecesTotal: number;
  files: TorrentFile[];
  trackers: string[];
  peerAddresses: string[];
  dhtNodes: number;
};

type DesktopStatus = {
  freeBytes: number;
  dhtNodes: number;
};

type BrowserIntegration = {
  supported: boolean;
  registered: boolean;
  connected: boolean;
  extensionId: string;
  extensionPath: string;
  error?: string;
};

type DesktopBridge = {
  Minimize: () => void;
  ToggleMaximize: () => void;
  Hide: () => void;
  Quit: () => void;
  RestartAsAdministrator: () => Promise<void>;
  PickDirectory: () => Promise<string>;
  PickTorrentFile: () => Promise<string>;
  Notify: (title: string, message: string) => Promise<void>;
};

declare global {
  interface Window {
    go?: { main?: { DesktopBridge?: DesktopBridge } };
    runtime?: {
      EventsOn?: (event: string, callback: (action: string) => void) => (() => void) | void;
    };
  }
}

type TorrentFile = {
  index: number;
  path: string;
  size: number;
  downloaded: number;
  downloading: boolean;
};

type ProxyAdapter = Network & {
  activeConnections: number;
  bytesUp: number;
  bytesDown: number;
  upRateBps: number;
  downRateBps: number;
  failures: number;
  healthy: boolean;
  lastError?: string;
};

type LocalProxy = {
  running: boolean;
  socksAddress: string;
  httpAddress: string;
  adapters: ProxyAdapter[];
};

type ProxyLaunchResult = {
  started: boolean;
  processId: number;
  executable: string;
  preset?: string;
};

type SystemProxy = {
  supported: boolean;
  enabled: boolean;
  managed: boolean;
  address: string;
  elevated: boolean;
  lastError?: string;
  notice?: string;
};

type SystemAdapterTraffic = Network & {
  downRateBps: number;
  upRateBps: number;
};

type SystemTraffic = {
  supported: boolean;
  networkBindingReady?: boolean;
  networkBindingNote?: string;
  adapters: SystemAdapterTraffic[];
  processTrafficSupported?: boolean;
  processTrafficNote?: string;
  processes?: ProcessTraffic[];
};

type ProcessTraffic = {
  processId: number;
  name: string;
  interfaceIndex: number;
  interfaceName: string;
  connections: number;
  downloaded: number;
  uploaded: number;
  downRateBps: number;
  upRateBps: number;
};

type TrafficSample = {
  rates: Record<number, number>;
  uploads: Record<number, number>;
};

type RouterAdapterLoad = {
  interfaceIndex: number;
  activeFlows: number;
  bytesPerSecond: number;
};

type AppStatus = {
  localRouter: {
    active: boolean;
    available: boolean;
    elevated: boolean;
    platform?: string;
    networks: Network[];
    adapterLoads?: RouterAdapterLoad[];
    adapterRateCaps?: Record<number, number>;
    activeEgress?: number;
    egressLimit?: number;
    tcpFlows?: number;
    udpFlows?: number;
    tcpDialAttempts?: number;
    udpDialAttempts?: number;
    tcpConnected?: number;
    udpConnected?: number;
    lastError?: string;
  };
};

const linkColors = ["#e9a65a", "#69aaa0", "#7d89be", "#c47c7c"];
const categoryExtensions: Record<string, string[]> = {
  programs: ["exe", "msi", "app", "deb", "rpm", "dmg", "pkg"],
  videos: ["mp4", "mkv", "mov", "avi", "webm", "m3u8"],
  compressed: ["zip", "7z", "rar", "gz", "tar", "bz2"],
  music: ["mp3", "m4a", "flac", "wav", "ogg", "aac"],
  documents: ["pdf", "doc", "docx", "txt", "xls", "xlsx", "ppt", "pptx"],
};
const downloadCategories = ["Downloads", "Programs", "Videos", "Compressed", "Music", "Documents"];

function isInFileCategory(name: string, category: string) {
  const extension = name.split(".").pop()?.toLowerCase() ?? "";
  return categoryExtensions[category.toLowerCase()]?.includes(extension) ?? false;
}

function downloadCategoryForName(name: string) {
  const extension = name.split(".").pop()?.toLowerCase() ?? "";
  return downloadCategories.find((category) => categoryExtensions[category.toLowerCase()]?.includes(extension)) ?? "Downloads";
}

function categoryDownloadDirectory(defaultDirectory: string, category: string) {
  if (category === "Downloads") return defaultDirectory;
  const root = defaultDirectory.replace(/[\\/]+$/, "");
  const separator = defaultDirectory.includes("\\") ? "\\" : "/";
  return `${root}${separator}${category}`;
}

function rememberedDownloadDirectory(category: string) {
  return window.localStorage.getItem(`splixo.download-directory.${category.toLowerCase()}`) ?? "";
}

async function api<T>(path: string, init?: RequestInit): Promise<T> {
  const headers = new Headers(init?.headers);
  if (init?.method && init.method.toUpperCase() !== "GET") {
    headers.set("X-Splixo-Request", "1");
  }
  const response = await fetch(path, { ...init, headers });
  const result = await response.json().catch(() => ({} as { error?: string; duplicates?: unknown[] }));
  if (!response.ok) {
    throw new ApiError(
      result.error ?? `Request to ${path.split("?")[0]} failed (${response.status})`,
      response.status,
      result.duplicates,
    );
  }
  return result as T;
}

class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
    readonly duplicates?: unknown[],
  ) {
    super(message);
    this.name = "ApiError";
  }
}

function isDownloadTransfer(value: unknown): value is Download {
  if (typeof value !== "object" || value === null) return false;
  const item = value as Record<string, unknown>;
  return typeof item.id === "string" &&
    typeof item.source === "string" &&
    typeof item.location === "string" &&
    typeof item.canResume === "boolean";
}

function duplicateDownloadsFrom(error: unknown): Download[] | undefined {
  if (!(error instanceof ApiError) || error.status !== 409 || !error.duplicates?.every(isDownloadTransfer)) {
    return undefined;
  }
  return error.duplicates;
}

function isTorrentTransfer(value: unknown): value is TorrentDownload {
  if (typeof value !== "object" || value === null) return false;
  const item = value as Record<string, unknown>;
  return typeof item.id === "string" &&
    typeof item.source === "string" &&
    typeof item.location === "string" &&
    typeof item.canResume === "boolean";
}

function duplicateTorrentsFrom(error: unknown): TorrentDownload[] | undefined {
  if (!(error instanceof ApiError) || error.status !== 409 || !error.duplicates?.every(isTorrentTransfer)) {
    return undefined;
  }
  return error.duplicates;
}

function Icon({
  name,
  size = 18,
}: {
  name: "archive" | "bolt" | "check" | "download" | "down" | "ethernet" | "file" | "folder" | "gauge" | "link" | "music" | "pause" | "play" | "plus" | "queue" | "remove" | "settings" | "stop" | "torrent" | "up" | "video" | "wifi";
  size?: number;
}) {
  const paths: Record<typeof name, ReactNode> = {
    archive: <><path d="M4 4h16v4H4z" /><path d="M5 8v12h14V8M10 12h4" /></>,
    bolt: <path d="M13 2 4 14h7l-1 8 10-12h-7l1-8Z" />,
    check: <path d="m5 12 4 4L19 6" />,
    download: (
      <>
        <path d="M12 3v12" />
        <path d="m7 10 5 5 5-5" />
        <path d="M5 21h14" />
      </>
    ),
    down: <><path d="M12 3v12" /><path d="m7 10 5 5 5-5" /></>,
    ethernet: (
      <>
        <rect x="3" y="5" width="18" height="13" rx="2" />
        <path d="M8 18v3M16 18v3M8 9v3M12 9v3M16 9v3M6 21h12" />
      </>
    ),
    file: <><path d="M7 3h7l5 5v13H7z" /><path d="M14 3v6h5M10 14h6M10 17h6" /></>,
    folder: <path d="M3 6h7l2 2h9v11H3z" />,
    gauge: <><path d="M4 19a8 8 0 1 1 16 0" /><path d="m12 16 5-6" /><circle cx="12" cy="16" r="1" /></>,
    link: (
      <>
        <path d="M10 13a5 5 0 0 0 7.07 0l2-2A5 5 0 0 0 12 3.93l-1.14 1.14" />
        <path d="M14 11a5 5 0 0 0-7.07 0l-2 2A5 5 0 0 0 12 20.07l1.14-1.14" />
      </>
    ),
    music: <><path d="M9 18V5l12-2v13" /><circle cx="6" cy="18" r="3" /><circle cx="18" cy="16" r="3" /></>,
    pause: <path d="M8 5h3v14H8zM15 5h3v14h-3z" />,
    play: <path d="m7 4 13 8-13 8V4Z" />,
    plus: <path d="M12 5v14M5 12h14" />,
    queue: <><path d="M4 6h16M4 12h11M4 18h8" /><path d="m18 15 3 3-3 3" /></>,
    remove: <><path d="M5 7h14M9 7V4h6v3M7 7l1 13h8l1-13" /><path d="M10 11v5M14 11v5" /></>,
    settings: (
      <>
        <circle cx="12" cy="12" r="3" />
        <path d="m19.4 15 .1.1 1.4 1.1-1.4 2.4-1.7-.7a8 8 0 0 1-1.7 1l-.3 1.8h-2.8l-.3-1.8a8 8 0 0 1-1.7-1l-1.7.7-1.4-2.4L7.3 15a8 8 0 0 1 0-2l-1.4-1.1 1.4-2.4 1.7.7a8 8 0 0 1 1.7-1l.3-1.8h2.8l.3 1.8a8 8 0 0 1 1.7 1l1.7-.7 1.4 2.4-1.4 1.1a8 8 0 0 1-.1 2Z" />
      </>
    ),
    wifi: (
      <>
        <path d="M5 9.5a11 11 0 0 1 14 0" />
        <path d="M8 12.5a6.5 6.5 0 0 1 8 0" />
        <path d="M10.5 15.5a2.5 2.5 0 0 1 3 0" />
        <circle cx="12" cy="18.5" r=".75" fill="currentColor" />
      </>
    ),
    stop: <rect x="6" y="6" width="12" height="12" rx="1" />,
    torrent: <><circle cx="12" cy="12" r="9" /><path d="m8 14 4-7 4 7M8 14h8" /></>,
    up: <><path d="M12 21V9" /><path d="m7 14 5-5 5 5" /></>,
    video: <><rect x="3" y="5" width="13" height="14" rx="2" /><path d="m16 10 5-3v10l-5-3z" /></>,
  };

  return (
    <svg
      aria-hidden="true"
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.8"
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      {paths[name]}
    </svg>
  );
}

function speed(bytesPerSecond: number) {
  if (bytesPerSecond >= 1024 * 1024) return `${(bytesPerSecond / (1024 * 1024)).toFixed(2)} MB/s`;
  return `${(bytesPerSecond / 1024).toFixed(1)} KB/s`;
}

function meterSpeed(bytesPerSecond: number) {
  if (bytesPerSecond < 1024) return `${Math.round(bytesPerSecond)} B/s`;
  return speed(bytesPerSecond);
}

function dashboardSpeed(bytesPerSecond: number) {
  return `${(bytesPerSecond / (1024 * 1024)).toFixed(1)} MB/s`;
}

function trafficPath(values: number[], max: number, closeArea = false) {
  if (values.length === 0) return "";
  const points = values.map((value, index) => {
    const x = values.length === 1 ? 0 : (index / (values.length - 1)) * 100;
    const y = 94 - (Math.min(value, max) / max) * 82;
    return `${index === 0 ? "M" : "L"}${x.toFixed(2)},${y.toFixed(2)}`;
  });
  if (closeArea) points.push("L100,100", "L0,100", "Z");
  return points.join(" ");
}

function proxyAdaptersMatch(selected: Link[], adapters: ProxyAdapter[]) {
  if (selected.length !== adapters.length) return false;
  const current = new Map(adapters.map((adapter) => [adapter.interfaceIndex, adapter]));
  return selected.every((link) => {
    const adapter = current.get(link.interfaceIndex);
    return adapter?.name === link.name && adapter.address === link.address;
  });
}

function fileSize(bytes: number) {
  if (bytes >= 1024 ** 3) return `${(bytes / 1024 ** 3).toFixed(2)} GB`;
  if (bytes >= 1024 ** 2) return `${(bytes / 1024 ** 2).toFixed(1)} MB`;
  if (bytes >= 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${bytes} B`;
}

function boundedPercent(value: number) {
  return Math.max(0, Math.min(100, Number.isFinite(value) ? value : 0));
}

function estimatedTime(size: number, downloaded: number, bytesPerSecond: number) {
  if (size > 0 && downloaded >= size) return "Complete";
  if (bytesPerSecond <= 0 || size <= 0) return "—";
  let seconds = Math.ceil((size - downloaded) / bytesPerSecond);
  const hours = Math.floor(seconds / 3600);
  seconds %= 3600;
  const minutes = Math.floor(seconds / 60);
  seconds %= 60;
  if (hours > 0) return `${hours}h ${minutes}m`;
  if (minutes > 0) return `${minutes}m ${seconds}s`;
  return `${seconds}s`;
}

type TransferSortField = "name" | "size" | "state" | "progress" | "speed" | "upload" | "eta" | "peers" | "connections" | "added";
type TransferRecord = Download | TorrentDownload;
type TransferKind = "downloads" | "torrents";
type TransferSort = { field: TransferSortField; direction: 1 | -1 };

function transferSelectionRange(ids: string[], anchorId: string, targetId: string) {
  const anchorIndex = ids.indexOf(anchorId);
  const targetIndex = ids.indexOf(targetId);
  if (anchorIndex < 0 || targetIndex < 0) return new Set([targetId]);
  return new Set(ids.slice(Math.min(anchorIndex, targetIndex), Math.max(anchorIndex, targetIndex) + 1));
}

function transferSortValue(task: TransferRecord, field: TransferSortField): string | number {
  switch (field) {
    case "name": return task.name.toLocaleLowerCase();
    case "size": return task.size;
    case "state": return task.state;
    case "progress": return task.progress;
    case "speed": return task.speedBps;
    case "upload": return "uploadSpeedBps" in task ? task.uploadSpeedBps : 0;
    case "eta": return task.speedBps > 0 ? Math.max(0, task.size - task.downloaded) / task.speedBps : Number.POSITIVE_INFINITY;
    case "peers": return "peers" in task ? task.peers : 0;
    case "connections": return "peers" in task ? task.peers : task.networks.length;
    case "added": return Date.parse(task.addedAt) || 0;
  }
}

function addedTime(timestamp: string) {
  const date = new Date(timestamp);
  return Number.isNaN(date.getTime()) ? "—" : date.toLocaleString();
}

function compareTransfers(a: TransferRecord, b: TransferRecord, sort: TransferSort) {
  const left = transferSortValue(a, sort.field);
  const right = transferSortValue(b, sort.field);
  const comparison = typeof left === "string" && typeof right === "string"
    ? left.localeCompare(right)
    : Number(left) - Number(right);
  return comparison * sort.direction;
}

function SortHeading({
  label,
  field,
  sort,
  onSort,
}: {
  label: string;
  field: TransferSortField;
  sort: TransferSort;
  onSort: (field: TransferSortField) => void;
}) {
  const active = sort.field === field;
  return (
    <button
      aria-label={`Sort by ${label}`}
      aria-sort={active ? sort.direction === 1 ? "ascending" : "descending" : "none"}
      className="table-sort"
      onClick={() => onSort(field)}
      type="button"
    >
      {label}<span aria-hidden="true">{active ? sort.direction === 1 ? "▲" : "▼" : ""}</span>
    </button>
  );
}

function parentFolder(path: string) {
  const cleanPath = path.replace(/[\\/]+$/, "");
  const separator = Math.max(cleanPath.lastIndexOf("/"), cleanPath.lastIndexOf("\\"));
  return separator > 0 ? cleanPath.slice(0, separator) : "";
}

function App() {
  const [links, setLinks] = useState<Link[]>([]);
  const [networksLoaded, setNetworksLoaded] = useState(false);
  const [networkRefreshing, setNetworkRefreshing] = useState(false);
  const [download, setDownload] = useState<Download>();
  const [downloadTasks, setDownloadTasks] = useState<Download[]>([]);
  const [downloadLocation, setDownloadLocation] = useState("");
  const [torrentTasks, setTorrentTasks] = useState<TorrentDownload[]>([]);
  const [selectedTorrentId, setSelectedTorrentId] = useState("");
  const [selectedDownloadId, setSelectedDownloadId] = useState("");
  const [selectedTorrentIds, setSelectedTorrentIds] = useState<Set<string>>(() => new Set());
  const [selectedDownloadIds, setSelectedDownloadIds] = useState<Set<string>>(() => new Set());
  const selectionAnchor = useRef<{ kind: TransferKind; id: string } | undefined>(undefined);
  const [activeTab, setActiveTab] = useState<"system" | "downloads" | "torrents">("downloads");
  const [activeCategory, setActiveCategory] = useState("All Downloads");
  const [activeTorrentCategory, setActiveTorrentCategory] = useState("All Torrents");
  const [expandedSidebar, setExpandedSidebar] = useState({ downloads: true, categories: true, torrents: true, network: true });
  const [sidebarWidth, setSidebarWidth] = useState(204);
  const [tableSort, setTableSort] = useState<TransferSort>({ field: "name", direction: 1 });
  const [columnWidths, setColumnWidths] = useState<Record<string, number>>({});
  const [openMenu, setOpenMenu] = useState("");
  const [inspectorTab, setInspectorTab] = useState("General");
  const [inspectorHeight, setInspectorHeight] = useState(188);
  const [contextMenu, setContextMenu] = useState<{ x: number; y: number; kind: "downloads" | "torrents"; id: string; ids: string[] }>();
  const [propertiesTarget, setPropertiesTarget] = useState<{ kind: "downloads" | "torrents"; id: string }>();
  const [removeTarget, setRemoveTarget] = useState<{ kind: TransferKind; ids: string[] }>();
  const [deleteTransferFiles, setDeleteTransferFiles] = useState(false);
  const [removeDialogError, setRemoveDialogError] = useState("");
  const [removeProgress, setRemoveProgress] = useState(0);
  const [removeBusy, setRemoveBusy] = useState(false);
  const removeBusyRef = useRef(false);
  const [desktopStatus, setDesktopStatus] = useState<DesktopStatus>({ freeBytes: 0, dhtNodes: 0 });
  const [browserIntegration, setBrowserIntegration] = useState<BrowserIntegration>({
    supported: false,
    registered: false,
    connected: false,
    extensionId: "",
    extensionPath: "",
  });
  const [browserExtensionIDDraft, setBrowserExtensionIDDraft] = useState("");
  const [browserRegistrationBusy, setBrowserRegistrationBusy] = useState(false);
  const [browserRegistrationError, setBrowserRegistrationError] = useState("");
  const [firewallSetupBusy, setFirewallSetupBusy] = useState(false);
  const [firewallSetupStatus, setFirewallSetupStatus] = useState("");
  const browserExtensionDraftInitialized = useRef(false);
  const [routerSnapshot, setRouterSnapshot] = useState<AppStatus>({
    localRouter: { active: false, available: false, elevated: false, networks: [] },
  });
  const [routerBusy, setRouterBusy] = useState(false);
  const [routerError, setRouterError] = useState("");
  const [rateCapDrafts, setRateCapDrafts] = useState<Record<number, string>>({});
  const [localProxy, setLocalProxy] = useState<LocalProxy>({
    running: false,
    socksAddress: "",
    httpAddress: "",
    adapters: [],
  });
  const [proxyBusy, setProxyBusy] = useState(false);
  const [proxyLaunchTarget, setProxyLaunchTarget] = useState("");
  const [proxyLaunchBusy, setProxyLaunchBusy] = useState(false);
  const [systemProxy, setSystemProxy] = useState<SystemProxy>({
    supported: false,
    enabled: false,
    managed: false,
    address: "127.0.0.1:8080",
    elevated: false,
  });
  const [systemTraffic, setSystemTraffic] = useState<SystemTraffic>({
    supported: false,
    adapters: [],
  });
  const [trafficHistory, setTrafficHistory] = useState<TrafficSample[]>([]);
  const [addDialog, setAddDialog] = useState<"url" | "torrent">();
  const [addDialogError, setAddDialogError] = useState("");
  const [addTransferBusy, setAddTransferBusy] = useState(false);
  const [url, setUrl] = useState("");
  const [downloadDialog, setDownloadDialog] = useState<DownloadDialog>();
  const [duplicateDownloadPrompt, setDuplicateDownloadPrompt] = useState<DuplicateDownloadPrompt>();
  const [duplicateTorrentPrompt, setDuplicateTorrentPrompt] = useState<DuplicateTorrentPrompt>();
  const [downloadDialogError, setDownloadDialogError] = useState("");
  const [downloadConfirmBusy, setDownloadConfirmBusy] = useState(false);
  const [rememberDownloadDirectory, setRememberDownloadDirectory] = useState(false);
  const [refreshAddressDialog, setRefreshAddressDialog] = useState<{ id: string; name: string; url: string; headers?: Record<string, string>; autoDetected?: boolean }>();
  const [torrentSource, setTorrentSource] = useState("");
  const [movingTransfer, setMovingTransfer] = useState<{ kind: "downloads" | "torrents"; ids: string[] }>();
  const [moveDestination, setMoveDestination] = useState("");
  const [moveError, setMoveError] = useState("");
  const [moveConflictDetected, setMoveConflictDetected] = useState(false);
  const [moveBusy, setMoveBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const urlInputEdited = useRef(false);
  const clipboardPasteRequest = useRef(0);
  const networkRefreshInFlight = useRef(false);
  const networkRefreshMounted = useRef(false);
  const browserDuplicatePollInFlight = useRef(false);
  const browserDuplicatePollErrorReported = useRef(false);
  const addressRefreshPrompted = useRef(new Set<string>());
  const completionNotificationsReady = useRef(false);
  const completedItems = useRef(new Set<string>());
  const proxySyncInFlight = useRef(false);
  const proxySyncSignature = useRef("");
  const selectedNetworks = useMemo(() => links.filter((link) => link.enabled), [links]);
  const isTorrentDownloading = torrentTasks.some((task) =>
    task.state === "downloading" || task.state === "metadata" || task.state === "cancelling" || task.state === "resuming",
  );
  const adapterProxySpeed = (index: number) => {
    const adapter = localProxy.adapters.find((item) => item.interfaceIndex === index);
    return (adapter?.upRateBps ?? 0) + (adapter?.downRateBps ?? 0);
  };
  const adapterDownloadSpeed = (index: number) =>
    download?.networks.find((item) => item.interfaceIndex === index)?.speedBps ?? 0;
  const adapterSpeed = (index: number) => adapterProxySpeed(index) + adapterDownloadSpeed(index);
  const totalSpeed = useMemo(
    () => (download?.speedBps ?? 0) + torrentTasks.reduce((total, task) => total + task.speedBps, 0) + localProxy.adapters.reduce(
      (total, adapter) => total + adapter.upRateBps + adapter.downRateBps,
      0,
    ),
    [download, torrentTasks, localProxy.adapters],
  );
  const systemDownloadSpeed = systemTraffic.adapters.reduce((total, adapter) => total + adapter.downRateBps, 0);
  const systemUploadSpeed = systemTraffic.adapters.reduce((total, adapter) => total + adapter.upRateBps, 0);
  const splixoDownloadSpeed =
    downloadTasks.reduce((total, task) =>
      total + (["downloading", "cancelling", "resuming"].includes(task.state) ? task.speedBps : 0), 0,
    ) +
    torrentTasks.reduce((total, task) =>
      total + (["metadata", "downloading", "cancelling", "resuming", "seeding"].includes(task.state) ? task.speedBps : 0), 0,
    );
  const splixoUploadSpeed = torrentTasks.reduce((total, task) =>
    total + (["metadata", "downloading", "cancelling", "resuming", "seeding"].includes(task.state) ? task.uploadSpeedBps : 0), 0,
  );
  const torrentDownloadSpeed = torrentTasks.reduce((total, task) => total + task.speedBps, 0);
  const torrentUploadSpeed = torrentTasks.reduce((total, task) => total + task.uploadSpeedBps, 0);
  const activeTorrentCount = torrentTasks.filter((task) =>
    task.state === "metadata" || task.state === "downloading" || task.state === "cancelling" || task.state === "resuming",
  ).length;
  const totalTorrentDownloaded = torrentTasks.reduce((total, task) => total + task.downloaded, 0);
  const activeDownloadCount = downloadTasks.filter((task) =>
    task.state === "downloading" || task.state === "cancelling" || task.state === "resuming" || task.state === "verifying",
  ).length;
  const totalDownloadReceived = downloadTasks.reduce((total, task) => total + task.downloaded, 0);
  const selectedDownload = downloadTasks.find((task) => task.id === selectedDownloadId) ?? downloadTasks[0];
  const visibleDownloadTasks = useMemo(() => {
    const category = activeCategory.toLowerCase();
    return downloadTasks.filter((task) => {
      if (category === "downloading") return ["downloading", "cancelling", "resuming", "verifying"].includes(task.state);
      if (category === "completed") return task.state === "completed";
      if (category === "queued") return ["queued", "paused"].includes(task.state);
      if (category in categoryExtensions) return isInFileCategory(task.name, category);
      return true;
    });
  }, [activeCategory, downloadTasks]);
  const visibleTorrentTasks = useMemo(
    () => torrentTasks.filter((task) => {
      switch (activeTorrentCategory) {
        case "Downloading":
          return ["metadata", "downloading", "cancelling", "resuming"].includes(task.state);
        case "Seeding":
          return task.state === "seeding";
        case "Completed":
          return task.state === "completed";
        case "Paused":
          return task.state === "paused";
        default:
          return true;
      }
    }),
    [activeTorrentCategory, torrentTasks],
  );
  const selectedTorrent = visibleTorrentTasks.find((task) => task.id === selectedTorrentId) ?? visibleTorrentTasks[0];
  const sortedDownloadTasks = useMemo(
    () => [...visibleDownloadTasks].sort((a, b) => compareTransfers(a, b, tableSort)),
    [visibleDownloadTasks, tableSort],
  );
  const sortedTorrentTasks = useMemo(
    () => [...visibleTorrentTasks].sort((a, b) => compareTransfers(a, b, tableSort)),
    [visibleTorrentTasks, tableSort],
  );
  const tableHeading = (label: string, field: TransferSortField, key: string) => (
    <th
      aria-sort={tableSort.field === field ? tableSort.direction === 1 ? "ascending" : "descending" : "none"}
      key={key}
      style={{ width: columnWidths[key] }}
    >
      <SortHeading label={label} field={field} sort={tableSort} onSort={toggleSort} />
      <span aria-label={`Resize ${label} column`} className="column-resizer" onPointerDown={(event) => startColumnResize(event, key)} role="separator" />
    </th>
  );
  const toolbarTransferKind: TransferKind = activeTab === "torrents" ? "torrents" : "downloads";
  const toolbarSelection = getSelectedTransfers(toolbarTransferKind);
  const canResumeSelection = toolbarSelection.some((task) => task.canResume);
  const canPauseSelection = toolbarSelection.some((task) =>
    toolbarTransferKind === "torrents"
      ? ["metadata", "downloading"].includes(task.state)
      : ["downloading", "cancelling"].includes(task.state),
  );

  function focusTransfer(kind: TransferKind, id: string) {
    if (kind === "downloads") setSelectedDownloadId(id);
    else setSelectedTorrentId(id);
  }

  function selectSingleTransfer(kind: TransferKind, id: string) {
    selectionAnchor.current = { kind, id };
    focusTransfer(kind, id);
    if (kind === "downloads") setSelectedDownloadIds(new Set([id]));
    else setSelectedTorrentIds(new Set([id]));
  }

  function selectTransferRow(kind: TransferKind, id: string, event: MouseEvent<HTMLTableRowElement>) {
    const tasks = kind === "downloads" ? sortedDownloadTasks : sortedTorrentTasks;
    const ids = tasks.map((task) => task.id);
    const currentIds = kind === "downloads" ? selectedDownloadIds : selectedTorrentIds;
    const setIds = kind === "downloads" ? setSelectedDownloadIds : setSelectedTorrentIds;

    if (event.shiftKey) {
      const anchor = selectionAnchor.current?.kind === kind
        ? selectionAnchor.current.id
        : (kind === "downloads" ? selectedDownloadId : selectedTorrentId) || id;
      setIds(transferSelectionRange(ids, anchor, id));
    } else if (event.ctrlKey || event.metaKey) {
      setIds((current) => {
        const next = new Set(current);
        if (next.has(id)) next.delete(id);
        else next.add(id);
        return next;
      });
      selectionAnchor.current = { kind, id };
    } else {
      selectSingleTransfer(kind, id);
    }
    focusTransfer(kind, id);
    event.currentTarget.closest<HTMLElement>(".transfer-table-wrap")?.focus({ preventScroll: true });
  }

  function selectVisibleTransfers(kind: TransferKind, checked: boolean) {
    const tasks = kind === "downloads" ? sortedDownloadTasks : sortedTorrentTasks;
    const setIds = kind === "downloads" ? setSelectedDownloadIds : setSelectedTorrentIds;
    setIds(checked ? new Set(tasks.map((task) => task.id)) : new Set());
    if (checked && tasks.length > 0) {
      selectionAnchor.current = { kind, id: tasks[0].id };
      focusTransfer(kind, tasks[0].id);
    }
  }

  function openTransferProperties(kind: TransferKind, id: string, event: MouseEvent<HTMLTableRowElement>) {
    event.preventDefault();
    window.getSelection()?.removeAllRanges();
    selectSingleTransfer(kind, id);
    setPropertiesTarget({ kind, id });
  }

  function getSelectedTransfers(kind: TransferKind) {
    const tasks = kind === "downloads" ? sortedDownloadTasks : sortedTorrentTasks;
    const selectedIds = kind === "downloads" ? selectedDownloadIds : selectedTorrentIds;
    return tasks.filter((task) => selectedIds.has(task.id));
  }

  function requestRemoveTransfers(kind: TransferKind, ids: string[]) {
    const uniqueIds = [...new Set(ids)];
    if (uniqueIds.length === 0) return;
    setDeleteTransferFiles(false);
    setRemoveDialogError("");
    setRemoveProgress(0);
    setRemoveTarget({ kind, ids: uniqueIds });
  }

  async function confirmRemoveTransfers(tasks: Array<Download | TorrentDownload>) {
    if (!removeTarget || removeBusy || tasks.length === 0) return;
    removeBusyRef.current = true;
    setRemoveBusy(true);
    setRemoveDialogError("");
    setRemoveProgress(0);
    const failed: Array<{ name: string; error: string }> = [];
    try {
      for (const [index, task] of tasks.entries()) {
        const result = await stopTransfer(removeTarget.kind, task.id, deleteTransferFiles);
        if (!result.ok) failed.push({ name: task.name || task.id, error: result.error });
        setRemoveProgress(index + 1);
      }
      if (failed.length > 0) {
        const details = failed.slice(0, 3).map(({ name, error }) => `${name}: ${error}`).join("; ");
        const remaining = failed.length > 3 ? `; and ${failed.length - 3} more` : "";
        setRemoveDialogError(`Could not remove ${failed.length} transfer${failed.length === 1 ? "" : "s"}. ${details}${remaining}`);
        return;
      }
      setRemoveTarget(undefined);
    } finally {
      removeBusyRef.current = false;
      setRemoveBusy(false);
    }
  }

  function handleTransferListKeyDown(kind: TransferKind, event: ReactKeyboardEvent<HTMLDivElement>) {
    const target = event.target as HTMLElement | null;
    if (target?.closest("thead, input, textarea, select, [contenteditable='true']")) return;

    const tasks = kind === "downloads" ? sortedDownloadTasks : sortedTorrentTasks;
    const ids = tasks.map((task) => task.id);
    const focusedId = kind === "downloads" ? selectedDownloadId : selectedTorrentId;
    const selectedIds = kind === "downloads" ? selectedDownloadIds : selectedTorrentIds;
    const setIds = kind === "downloads" ? setSelectedDownloadIds : setSelectedTorrentIds;

    if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === "a") {
      if (ids.length === 0) return;
      event.preventDefault();
      const nextFocusedId = ids.includes(focusedId) ? focusedId : ids[0];
      setIds(new Set(ids));
      selectionAnchor.current = { kind, id: nextFocusedId };
      focusTransfer(kind, nextFocusedId);
      return;
    }

    if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      if (ids.length === 0) return;
      event.preventDefault();
      event.currentTarget.focus({ preventScroll: true });
      const currentIndex = ids.indexOf(focusedId);
      const direction = event.key === "ArrowDown" ? 1 : -1;
      const nextIndex = currentIndex < 0
        ? (direction > 0 ? 0 : ids.length - 1)
        : Math.max(0, Math.min(ids.length - 1, currentIndex + direction));
      const nextId = ids[nextIndex];
      if (nextId === focusedId) {
        if (!selectedIds.has(nextId)) selectSingleTransfer(kind, nextId);
        return;
      }

      if (event.shiftKey) {
        const anchor = selectionAnchor.current?.kind === kind
          ? selectionAnchor.current.id
          : (focusedId || nextId);
        setIds(transferSelectionRange(ids, anchor, nextId));
        if (!selectionAnchor.current || selectionAnchor.current.kind !== kind) {
          selectionAnchor.current = { kind, id: anchor };
        }
        focusTransfer(kind, nextId);
      } else {
        selectSingleTransfer(kind, nextId);
      }

      const row = Array.from(event.currentTarget.querySelectorAll<HTMLElement>("[data-transfer-id]"))
        .find((item) => item.dataset.transferId === nextId);
      row?.scrollIntoView({ block: "nearest" });
      return;
    }

    if (event.key === "Delete") {
      const selected = tasks.filter((task) => selectedIds.has(task.id)).map((task) => task.id);
      if (selected.length === 0) return;
      event.preventDefault();
      requestRemoveTransfers(kind, selected);
    }
  }

  useEffect(() => {
    let active = true;
    void api<DownloadLocation>("/api/download-location")
      .then((result) => {
        if (active) setDownloadLocation(result.directory);
      })
      .catch((error: unknown) => {
        if (active) setNotice(error instanceof Error ? error.message : "Could not read the default download location.");
      });
    return () => {
      active = false;
    };
  }, []);

  useEffect(() => {
    if (sortedDownloadTasks.length > 0 && !sortedDownloadTasks.some((task) => task.id === selectedDownloadId)) {
      selectSingleTransfer("downloads", sortedDownloadTasks[0].id);
    }
  }, [sortedDownloadTasks, selectedDownloadId]);

  useEffect(() => {
    if (sortedTorrentTasks.length > 0 && !sortedTorrentTasks.some((task) => task.id === selectedTorrentId)) {
      selectSingleTransfer("torrents", sortedTorrentTasks[0].id);
    }
  }, [sortedTorrentTasks, selectedTorrentId]);

  useEffect(() => {
    if (!systemTraffic.supported) return;
    const rates = Object.fromEntries(
      systemTraffic.adapters.map((adapter) => [adapter.interfaceIndex, adapter.downRateBps]),
    );
    const uploads = Object.fromEntries(
      systemTraffic.adapters.map((adapter) => [adapter.interfaceIndex, adapter.upRateBps]),
    );
    setTrafficHistory((current) => [...current, { rates, uploads }].slice(-60));
  }, [systemTraffic]);

  const refreshNetworks = useCallback(async (manual = false) => {
    if (networkRefreshInFlight.current) return;
    networkRefreshInFlight.current = true;
    if (manual) setNetworkRefreshing(true);
    try {
      const networks = await api<Network[]>("/api/download-networks");
      if (networkRefreshMounted.current) {
        setNetworksLoaded(true);
        setLinks((current) =>
          networks.map((network, index) => {
            const existing = current.find((link) => link.interfaceIndex === network.interfaceIndex);
            return {
              ...network,
              color: existing?.color ?? linkColors[index % linkColors.length],
              enabled: existing?.enabled ?? true,
              downloaded: existing?.downloaded ?? 0,
              speedBps: existing?.speedBps ?? 0,
            };
          }),
        );
      }
    } catch (error) {
      if (networkRefreshMounted.current) {
        setNotice(error instanceof Error ? error.message : "Could not read network adapters.");
      }
    } finally {
      networkRefreshInFlight.current = false;
      if (manual && networkRefreshMounted.current) setNetworkRefreshing(false);
    }
  }, []);

  useEffect(() => {
    let active = true;
    networkRefreshMounted.current = true;
    const refreshDownloads = async () => {
      try {
        const downloads = await api<Download[]>("/api/downloads");
        if (active) {
          setDownloadTasks(downloads);
          setNotice("");
          if (downloads.length > 0) {
            setDownload((current) => {
              const inProgress = downloads.find(
                (item) => item.state === "downloading" || item.state === "cancelling",
              );
              return inProgress ||
                (current && downloads.find((item) => item.id === current.id)) ||
                downloads[downloads.length - 1];
            });
          } else {
            setDownload(undefined);
          }
        }
      } catch (error) {
        if (active) setNotice(error instanceof Error ? error.message : "Could not read download status.");
      }
    };
    const refreshTorrents = async () => {
      try {
        const torrents = await api<TorrentDownload[]>("/api/torrents");
        if (active) {
          setTorrentTasks(torrents);
        }
      } catch (error) {
        if (active) setNotice(error instanceof Error ? error.message : "Could not read torrent status.");
      }
    };
    const refreshStatus = async () => {
      try {
        const status = await api<AppStatus>("/api/status");
        if (active) {
          setNotice("");
          setRouterSnapshot(status);
        }
      } catch {
        if (active) {
          setRouterSnapshot({
            localRouter: { active: false, available: false, elevated: false, networks: [] },
          });
        }
      }
    };
    const refreshLocalProxy = async () => {
      try {
        const status = await api<LocalProxy>("/api/local-proxy");
        if (active && !proxySyncInFlight.current) setLocalProxy(status);
      } catch (error) {
        if (active) setNotice(error instanceof Error ? error.message : "Could not read local proxy status.");
      }
    };
    const refreshSystemProxy = async () => {
      try {
        const status = await api<SystemProxy>("/api/system-proxy");
        if (active) setSystemProxy(status);
      } catch (error) {
        if (active) setNotice(error instanceof Error ? error.message : "Could not read Windows proxy status.");
      }
    };
    const refreshSystemTraffic = async () => {
      try {
        const traffic = await api<SystemTraffic>("/api/system-traffic");
        if (active) setSystemTraffic(traffic);
      } catch (error) {
        if (active) setNotice(error instanceof Error ? error.message : "Could not read system network speeds.");
      }
    };
    const refreshDesktopStatus = async () => {
      try {
        const status = await api<DesktopStatus>("/api/desktop/status");
        if (active) setDesktopStatus(status);
      } catch (error) {
        if (active) setNotice(error instanceof Error ? error.message : "Could not read desktop status.");
      }
    };
    const refreshBrowserIntegration = async () => {
      try {
        const status = await api<BrowserIntegration>("/api/browser-integration");
        if (active) {
          setBrowserIntegration(status);
          if (!browserExtensionDraftInitialized.current) {
            setBrowserExtensionIDDraft(status.extensionId);
            browserExtensionDraftInitialized.current = true;
          }
        }
      } catch (error) {
        if (active) setBrowserRegistrationError(error instanceof Error ? error.message : "Could not read browser integration status.");
      }
    };
    void refreshNetworks();
    void refreshDownloads();
    void refreshTorrents();
    void refreshStatus();
    void refreshLocalProxy();
    void refreshSystemProxy();
    void refreshSystemTraffic();
    void refreshDesktopStatus();
    void refreshBrowserIntegration();
    const timer = window.setInterval(() => {
      void refreshDownloads();
      void refreshTorrents();
      void refreshStatus();
      void refreshLocalProxy();
      void refreshSystemProxy();
      void refreshSystemTraffic();
      void refreshDesktopStatus();
    }, 1000);
    const networkTimer = window.setInterval(() => void refreshNetworks(), 3000);
    const browserIntegrationTimer = window.setInterval(() => void refreshBrowserIntegration(), 3000);
    return () => {
      active = false;
      networkRefreshMounted.current = false;
      window.clearInterval(timer);
      window.clearInterval(networkTimer);
      window.clearInterval(browserIntegrationTimer);
    };
  }, [refreshNetworks]);

  useEffect(() => {
    let active = true;
    const pollBrowserDuplicate = async () => {
      if (browserDuplicatePollInFlight.current) return;
      browserDuplicatePollInFlight.current = true;
      try {
        const notice = await api<BrowserDuplicateNotice | null>("/api/browser-downloads/pending");
        if (!active || !notice) return;
        const name = notice.name || (notice.kind === "torrent" ? "Torrent" : "Download");
        const message = notice.action === "already_completed"
          ? `${name} is already finished in Splixo.`
          : notice.action === "resumed"
            ? `Resumed ${name} in Splixo.`
            : `${name} is already active in Splixo.`;
        setNotice(message);
        const desktopBridge = window.go?.main?.DesktopBridge;
        if (desktopBridge?.Notify) {
          void desktopBridge.Notify("Duplicate browser download", message).catch((error: unknown) => {
            setNotice(error instanceof Error ? error.message : "Could not show a desktop notification.");
          });
        }
      } catch (error) {
        if (active && !browserDuplicatePollErrorReported.current) {
          browserDuplicatePollErrorReported.current = true;
          setNotice(error instanceof Error ? error.message : "Could not check for browser duplicate requests.");
        }
      } finally {
        browserDuplicatePollInFlight.current = false;
      }
    };
    void pollBrowserDuplicate();
    const timer = window.setInterval(() => void pollBrowserDuplicate(), 1000);
    return () => {
      active = false;
      window.clearInterval(timer);
    };
  }, []);

  useEffect(() => {
    const refreshRequired = downloadTasks.filter((task) =>
      task.state === "failed" && task.addressRefreshRequired,
    );
    const refreshRequiredIDs = new Set(refreshRequired.map((task) => task.id));
    for (const id of addressRefreshPrompted.current) {
      if (!refreshRequiredIDs.has(id)) addressRefreshPrompted.current.delete(id);
    }

    if (
      refreshAddressDialog ||
      addDialog ||
      downloadDialog ||
      duplicateDownloadPrompt ||
      duplicateTorrentPrompt ||
      movingTransfer ||
      propertiesTarget ||
      removeTarget
    ) return;

    const task = refreshRequired.find((item) => !addressRefreshPrompted.current.has(item.id));
    if (!task) return;
    addressRefreshPrompted.current.add(task.id);
    setActiveTab("downloads");
    setRefreshAddressDialog({
      id: task.id,
      name: task.name,
      url: task.source,
      autoDetected: true,
    });
  }, [
    addDialog,
    downloadDialog,
    downloadTasks,
    duplicateDownloadPrompt,
    duplicateTorrentPrompt,
    movingTransfer,
    propertiesTarget,
    refreshAddressDialog,
    removeTarget,
  ]);

  useEffect(() => {
    if (!networksLoaded || !localProxy.running || proxyBusy) {
      if (!localProxy.running) proxySyncSignature.current = "";
      return;
    }

    const selected = links.filter((link) => link.enabled);
    if (selected.length === 0 || proxySyncInFlight.current) return;
    if (proxyAdaptersMatch(selected, localProxy.adapters)) {
      proxySyncSignature.current = "";
      return;
    }

    const signature = JSON.stringify(selected.map(({ interfaceIndex, name, address }) => ({
      interfaceIndex,
      name,
      address,
    })));
    if (signature === proxySyncSignature.current) return;
    proxySyncSignature.current = signature;
    proxySyncInFlight.current = true;
    void api<LocalProxy>("/api/local-proxy", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        enabled: true,
        interfaceIndices: selected.map((link) => link.interfaceIndex),
      }),
    })
      .then(setLocalProxy)
      .catch((error) => {
        setNotice(error instanceof Error ? error.message : "Could not refresh proxy adapters.");
      })
      .finally(() => {
        proxySyncInFlight.current = false;
      });
  }, [links, localProxy.adapters, localProxy.running, networksLoaded, proxyBusy]);

  async function queueLink(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const trimmed = url.trim();
    if (!trimmed) {
      setAddDialogError("Paste a direct HTTP(S) download link.");
      return;
    }
    if (selectedNetworks.length < 1) {
      setAddDialogError("Select at least one active network to download.");
      return;
    }
    setAddTransferBusy(true);
    setAddDialogError("");
    try {
      const probe = await api<{ size: number; filename: string; supportsRange: boolean; outputDirectory: string }>("/api/downloads/probe", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          url: trimmed,
          interfaceIndices: selectedNetworks.map((network) => network.interfaceIndex),
        }),
      });
      if (!probe.outputDirectory) throw new Error("Splixo could not determine the default download folder.");
      const name = probe.filename || trimmed.split(/[?#]/)[0].split(/[\\/]/).pop() || "download";
      const category = downloadCategoryForName(name);
      let outputDirectory = categoryDownloadDirectory(probe.outputDirectory, category);
      let preferenceError = "";
      try {
        outputDirectory = rememberedDownloadDirectory(category) || outputDirectory;
      } catch {
        preferenceError = "Folder preferences are unavailable in this session.";
      }
      const incoming: DownloadDialog = {
        url: trimmed,
        name,
        size: probe.size,
        supportsRange: probe.supportsRange,
        defaultDirectory: probe.outputDirectory,
        category,
        outputDirectory,
      };
      setDownloadDialog(incoming);
      setRememberDownloadDirectory(true);
      setDownloadDialogError(preferenceError);
      setAddDialog(undefined);
      setNotice("");
      return;
    } catch (error) {
      setAddDialogError(error instanceof Error ? error.message : "Could not inspect the download.");
    } finally {
      setAddTransferBusy(false);
    }
  }

  async function confirmDownload(downloadLater: boolean) {
    if (!downloadDialog) return;
    setDownloadConfirmBusy(true);
    setDownloadDialogError("");
    try {
      const created = await api<Download>("/api/downloads", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          url: downloadDialog.url,
          interfaceIndices: selectedNetworks.map((network) => network.interfaceIndex),
          downloadLater,
          filename: downloadDialog.name,
          outputDirectory: downloadDialog.outputDirectory,
          size: downloadDialog.size,
          headers: downloadDialog.headers,
          allowDuplicate: downloadDialog.allowDuplicate,
        }),
      });
      let preferenceWarning = "";
      if (rememberDownloadDirectory) {
        try {
          window.localStorage.setItem(
            `splixo.download-directory.${downloadDialog.category.toLowerCase()}`,
            downloadDialog.outputDirectory,
          );
        } catch {
          preferenceWarning = " The folder preference could not be saved.";
        }
      }
      setDownload(created);
      selectSingleTransfer("downloads", created.id);
      setDownloadDialog(undefined);
      setNotice(selectedNetworks.length > 1
        ? `${downloadLater ? "Queued" : "Downloading"} ${created.name} across ${selectedNetworks.length} network adapters.`
        : `${downloadLater ? "Queued" : "Downloading"} ${created.name} over ${selectedNetworks[0].name}.`);
      if (preferenceWarning) setNotice((current) => `${current}${preferenceWarning}`);
      setUrl("");
    } catch (error) {
      const matches = duplicateDownloadsFrom(error);
      if (matches) {
        setDuplicateDownloadPrompt({ incoming: downloadDialog, matches });
        setDownloadDialog(undefined);
        return;
      }
      setDownloadDialogError(error instanceof Error ? error.message : "Could not start the download.");
    } finally {
      setDownloadConfirmBusy(false);
    }
  }

  function chooseDuplicateAction(match: Download, action: "view" | "resume" | "refresh") {
    if (!duplicateDownloadPrompt) return;
    const incoming = duplicateDownloadPrompt.incoming;
    setDuplicateDownloadPrompt(undefined);
    const transferKind = match.kind === "torrent" ? "torrents" : "downloads";
    setActiveTab(transferKind);
    selectSingleTransfer(transferKind, match.id);
    if (match.kind === "torrent") {
      if (action === "resume") void resumeTorrent(match.id);
      else setNotice(`Showing existing ${match.name} torrent.`);
      return;
    }
    if (action === "refresh") {
      setRefreshAddressDialog({ id: match.id, name: match.name, url: incoming.url, headers: incoming.headers });
      return;
    }
    if (action === "resume") {
      void resumeDownload(match.id);
      return;
    }
    setDownload(match);
    setNotice(`Showing existing ${match.name} transfer.`);
  }

  async function downloadAnyway() {
    if (!duplicateDownloadPrompt) return;
    if (selectedNetworks.length === 0) {
      setNotice(duplicateDownloadPrompt.incoming.kind === "torrent"
        ? "Select at least one active adapter to add another torrent copy."
        : "Select at least one active adapter to download another copy.");
      return;
    }

    const incoming = duplicateDownloadPrompt.incoming;
    setAddTransferBusy(true);
    try {
      if (incoming.kind === "torrent") {
        const created = await api<TorrentDownload>("/api/torrents", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({
            source: incoming.url,
            interfaceIndices: selectedNetworks.map((network) => network.interfaceIndex),
            headers: incoming.headers,
            allowDuplicate: true,
          }),
        });
        setTorrentTasks((current) => [...current.filter((task) => task.id !== created.id), created]);
        selectSingleTransfer("torrents", created.id);
        setActiveTab("torrents");
        setDuplicateDownloadPrompt(undefined);
        setNotice(`Added another copy of ${created.name || incoming.name}.`);
        return;
      }
      const created = await api<Download>("/api/downloads", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          url: incoming.url,
          interfaceIndices: selectedNetworks.map((network) => network.interfaceIndex),
          filename: incoming.name,
          outputDirectory: incoming.outputDirectory,
          size: incoming.size,
          headers: incoming.headers,
          allowDuplicate: true,
        }),
      });
      setDownloadTasks((current) => [...current.filter((task) => task.id !== created.id), created]);
      setDownload(created);
      selectSingleTransfer("downloads", created.id);
      setActiveTab("downloads");
      setDuplicateDownloadPrompt(undefined);
      setUrl("");
      setNotice(`Downloading another copy of ${created.name}.`);
    } catch (error) {
      setNotice(error instanceof Error ? error.message : "Could not start another copy.");
    } finally {
      setAddTransferBusy(false);
    }
  }

  async function overwriteDuplicate(match: Download) {
    if (!duplicateDownloadPrompt) return;
    const incoming = duplicateDownloadPrompt.incoming;
    setAddTransferBusy(true);
    setDuplicateDownloadPrompt(undefined);
    try {
      const replacement = await api<Download>("/api/downloads", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          url: incoming.url,
          interfaceIndices: selectedNetworks.map((network) => network.interfaceIndex),
          filename: match.name,
          outputDirectory: parentFolder(match.location),
          size: incoming.size,
          headers: incoming.headers,
          replaceId: match.id,
        }),
      });
      setDownloadTasks((current) => [...current.filter((task) => task.id !== match.id), replacement]);
      setDownload(replacement);
      selectSingleTransfer("downloads", replacement.id);
      setActiveTab("downloads");
      setNotice(`Downloading a replacement for ${match.name}. The existing file is kept until the new one completes.`);
    } catch (error) {
      const matches = duplicateDownloadsFrom(error);
      if (matches) {
        setDuplicateDownloadPrompt({ incoming, matches });
        setActiveTab("downloads");
        return;
      }
      setNotice(error instanceof Error ? error.message : "Could not start replacing the existing file.");
    } finally {
      setAddTransferBusy(false);
    }
  }

  function changeDownloadCategory(category: string) {
    if (!downloadDialog) return;
    let outputDirectory = categoryDownloadDirectory(downloadDialog.defaultDirectory, category);
    let preferenceError = "";
    try {
      outputDirectory = rememberedDownloadDirectory(category) || outputDirectory;
    } catch {
      preferenceError = "Folder preferences are unavailable in this session.";
    }
    setDownloadDialog({ ...downloadDialog, category, outputDirectory });
    setDownloadDialogError(preferenceError);
  }

  async function browseDownloadDirectory() {
    if (!downloadDialog) return;
    setDownloadDialogError("");
    try {
      const bridge = window.go?.main?.DesktopBridge;
      const nativePath = await bridge?.PickDirectory();
      if (nativePath) {
        setDownloadDialog((current) => current ? { ...current, outputDirectory: nativePath } : current);
      } else if (!bridge) {
        const result = await api<{ path: string }>("/api/select-transfer-folder", { method: "POST" });
        setDownloadDialog((current) => current ? { ...current, outputDirectory: result.path } : current);
      }
    } catch (error) {
      setDownloadDialogError(error instanceof Error ? error.message : "Could not choose a folder.");
    }
  }

  async function cancelDownload(id = download?.id) {
    if (!id) return;
    try {
      await api<{ success: boolean }>("/api/downloads/cancel", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ id }),
      });
      setNotice("Pausing download...");
    } catch (error) {
      setNotice(error instanceof Error ? error.message : "Could not cancel download.");
    }
  }

  async function resumeDownload(id: string) {
    if (selectedNetworks.length < 1) {
      setNotice("Select at least one active adapter to resume this download.");
      return;
    }
    try {
      const resumed = await api<Download>("/api/downloads/resume", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          id,
          interfaceIndices: selectedNetworks.map((network) => network.interfaceIndex),
        }),
      });
      setDownload(resumed);
      setNotice(selectedNetworks.length > 1
        ? `Resuming ${resumed.name} across ${selectedNetworks.length} network adapters.`
        : `Resuming ${resumed.name} over ${selectedNetworks[0].name}.`);
    } catch (error) {
      setNotice(error instanceof Error ? error.message : "Could not resume download.");
    }
  }

  async function submitRefreshedAddress(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!refreshAddressDialog) return;
    try {
      const updated = await api<Download>("/api/downloads/refresh", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          id: refreshAddressDialog.id,
          url: refreshAddressDialog.url,
          interfaceIndices: selectedNetworks.map((network) => network.interfaceIndex),
          headers: refreshAddressDialog.headers,
        }),
      });
      setDownloadTasks((current) => current.map((task) => task.id === updated.id ? updated : task));
      setDownload(updated);
      setRefreshAddressDialog(undefined);
      setNotice(updated.state === "verifying"
        ? `Checking the updated address and verifying saved data for ${updated.name}. It will resume automatically when validation finishes.`
        : updated.restartedFromStart
        ? `Updated the address. The server changed its file validator, so ${updated.name} restarted from the beginning to prevent a mixed file.`
        : `Refreshed the address and resumed ${updated.name}.`);
    } catch (error) {
      const matches = duplicateDownloadsFrom(error);
      if (matches) {
        const current = downloadTasks.find((task) => task.id === refreshAddressDialog.id);
        if (current) {
          const outputDirectory = parentFolder(current.location);
          setDuplicateDownloadPrompt({
            incoming: {
              url: refreshAddressDialog.url,
              name: current.name,
              size: current.size,
              defaultDirectory: downloadLocation || outputDirectory,
              category: downloadCategoryForName(current.name),
              outputDirectory,
              headers: refreshAddressDialog.headers,
            },
            matches,
          });
          setRefreshAddressDialog(undefined);
          return;
        }
      }
      setNotice(error instanceof Error ? error.message : "Could not refresh the download address.");
    }
  }

  async function addTorrentSource(source: string, allowDuplicate = false) {
    if (!source) {
      setAddDialogError("Choose a .torrent file or enter a magnet link or direct HTTP(S) .torrent URL.");
      return;
    }
    if (selectedNetworks.length < 1) {
      setAddDialogError("Select at least one active adapter for a torrent download.");
      return;
    }
    setAddTransferBusy(true);
    setAddDialogError("");
    try {
      const created = await api<TorrentDownload>("/api/torrents", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          source,
          interfaceIndices: selectedNetworks.map((network) => network.interfaceIndex),
          allowDuplicate,
        }),
      });
      selectSingleTransfer("torrents", created.id);
      setTorrentSource("");
      setAddDialog(undefined);
      setNotice(created.networks.length > 1
        ? `Added ${created.name || "torrent"} across ${created.networks.join(" and ")}.`
        : `Added ${created.name || "torrent"} using ${created.networks[0]}.`);
    } catch (error) {
      const matches = duplicateTorrentsFrom(error);
      if (matches) {
        setDuplicateTorrentPrompt({ source, matches });
        return;
      }
      setAddDialogError(error instanceof Error ? error.message : "Could not start the torrent download.");
    } finally {
      setAddTransferBusy(false);
    }
  }

  function showDuplicateTorrent(match: TorrentDownload) {
    setDuplicateTorrentPrompt(undefined);
    setAddDialog(undefined);
    const transferKind = match.kind === "download" ? "downloads" : "torrents";
    setActiveTab(transferKind);
    selectSingleTransfer(transferKind, match.id);
  }

  function resumeDuplicateTorrent(match: TorrentDownload) {
    setDuplicateTorrentPrompt(undefined);
    const transferKind = match.kind === "download" ? "downloads" : "torrents";
    setActiveTab(transferKind);
    selectSingleTransfer(transferKind, match.id);
    if (match.kind === "download") void resumeDownload(match.id);
    else void resumeTorrent(match.id);
  }

  function addAnotherTorrentCopy() {
    if (!duplicateTorrentPrompt) return;
    const source = duplicateTorrentPrompt.source;
    setDuplicateTorrentPrompt(undefined);
    void addTorrentSource(source, true);
  }

  async function queueTorrent(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    await addTorrentSource(torrentSource.trim());
  }

  async function autoPasteClipboardDownloadURL(request: number) {
    if (!navigator.clipboard?.readText) {
      if (request === clipboardPasteRequest.current && !urlInputEdited.current) {
        setAddDialogError("Clipboard access is unavailable. Paste the download link manually.");
      }
      return;
    }

    let clipboardText: string;
    try {
      clipboardText = await navigator.clipboard.readText();
    } catch {
      if (request === clipboardPasteRequest.current && !urlInputEdited.current) {
        setAddDialogError("Clipboard access is unavailable. Paste the download link manually.");
      }
      return;
    }

    const candidate = clipboardText.trim();
    if (request !== clipboardPasteRequest.current || urlInputEdited.current || !candidate) return;

    try {
      const parsed = new URL(candidate);
      if ((parsed.protocol === "http:" || parsed.protocol === "https:") && parsed.hostname) {
        setUrl(candidate);
      }
    } catch {
      // Other clipboard content should leave the URL field ready for manual entry.
    }
  }

  function openAddURLDialog() {
    setActiveTab("downloads");
    setActiveCategory("All Downloads");
    setUrl("");
    setAddDialogError("");
    setNotice("");
    setAddDialog("url");
    urlInputEdited.current = false;
    const request = ++clipboardPasteRequest.current;
    void autoPasteClipboardDownloadURL(request);
  }

  function openAddTorrentDialog() {
    clipboardPasteRequest.current += 1;
    setActiveTab("torrents");
    setActiveTorrentCategory("All Torrents");
    setTorrentSource("");
    setAddDialogError("");
    setNotice("");
    setAddDialog("torrent");
  }

  async function browseTorrentFile() {
    try {
      const path = await window.go?.main?.DesktopBridge?.PickTorrentFile();
      if (!path) return;
      const normalized = path.replace(/\\/g, "/");
      const fileURL = /^[A-Za-z]:\//.test(normalized)
        ? `file:///${encodeURI(normalized)}`
        : `file://${encodeURI(normalized)}`;
      await addTorrentSource(fileURL);
    } catch (error) {
      setAddDialogError(error instanceof Error ? error.message : "Could not open a torrent file.");
    }
  }

  async function cancelTorrent(id: string) {
    try {
      await api<{ success: boolean }>("/api/torrents/cancel", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ id }),
      });
      setNotice("Pausing torrent download...");
    } catch (error) {
      setNotice(error instanceof Error ? error.message : "Could not stop the torrent download.");
    }
  }

  async function resumeTorrent(id: string) {
    if (selectedNetworks.length < 1) {
      setNotice("Select at least one active adapter to resume this torrent.");
      return;
    }
    try {
      const resumed = await api<TorrentDownload>("/api/torrents/resume", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          id,
          interfaceIndices: selectedNetworks.map((network) => network.interfaceIndex),
        }),
      });
      setNotice(selectedNetworks.length > 1
        ? `Resuming ${resumed.name || "torrent"} across ${selectedNetworks.length} network adapters.`
        : `Resuming ${resumed.name || "torrent"} over ${selectedNetworks[0].name}.`);
    } catch (error) {
      setNotice(error instanceof Error ? error.message : "Could not resume torrent.");
    }
  }

  async function stopTransfer(kind: "downloads" | "torrents", id: string, deleteFiles = false): Promise<{ ok: true } | { ok: false; error: string }> {
    const isDownloadQueue = kind === "downloads";
    const listPath = `/api/${kind}`;
    const cancelPath = `/api/${kind}/cancel`;
    const discardPath = `/api/${kind}/discard`;
    try {
      const currentItems = isDownloadQueue ? downloadTasks : torrentTasks;
      const current = currentItems.find((item) => item.id === id);
      if (!current) throw new Error("Transfer is no longer in the queue.");
      if (["downloading", "metadata", "cancelling", "resuming"].includes(current.state)) {
        if (current.state !== "cancelling") {
          await api<{ success: boolean }>(cancelPath, {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ id }),
          });
        }
        let stopped = false;
        for (let attempt = 0; attempt < 100; attempt++) {
          await new Promise((resolve) => window.setTimeout(resolve, 200));
          const items = await api<(Download | TorrentDownload)[]>(listPath);
          const task = items.find((item) => item.id === id);
          if (!task || !["downloading", "metadata", "cancelling", "resuming"].includes(task.state)) {
            stopped = true;
            break;
          }
        }
        if (!stopped) throw new Error("Transfer did not stop in time.");
      }
      await api<{ success: boolean }>(discardPath, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ id, deleteFiles }),
      });
      setNotice(isDownloadQueue
        ? "Stopped download and removed its partial file; completed files are kept."
        : "Stopped torrent and removed its resume data; downloaded files are kept.");
      return { ok: true };
    } catch (error) {
      const message = error instanceof Error ? error.message : "Could not stop transfer.";
      setNotice(message);
      return { ok: false, error: message };
    }
  }

  async function openTransfer(kind: "downloads" | "torrents", id: string, action: "open" | "open-folder") {
    try {
      await api<{ success: boolean }>(`/api/${kind}/action`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ id, action }),
      });
    } catch (error) {
      setNotice(error instanceof Error ? error.message : "Could not open transfer.");
    }
  }

  async function changeDefaultDownloadLocation() {
    try {
      const bridge = window.go?.main?.DesktopBridge;
      let directory = await bridge?.PickDirectory();
      if (!directory && !bridge) {
        const result = await api<{ path: string }>("/api/select-transfer-folder", { method: "POST" });
        directory = result.path;
      }
      if (!directory) return;
      const result = await api<DownloadLocation>("/api/download-location", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ directory }),
      });
      setDownloadLocation(result.directory);
      setNotice("Default download location changed. Existing transfers stay in their current folders.");
    } catch (error) {
      setNotice(error instanceof Error ? error.message : "Could not change the default download location.");
    }
  }

  function beginMove(kind: "downloads" | "torrents", ids: string[], location: string) {
    setMoveError("");
    setMoveConflictDetected(false);
    setMovingTransfer({ kind, ids });
    setMoveDestination(ids.length === 1 ? parentFolder(location) : "");
  }

  async function browseMoveDestination() {
    setMoveError("");
    try {
      const nativePath = await window.go?.main?.DesktopBridge?.PickDirectory();
      if (nativePath) {
        setMoveDestination(nativePath);
      } else if (!window.go?.main?.DesktopBridge) {
        const result = await api<{ path: string }>("/api/select-transfer-folder", {
          method: "POST",
        });
        setMoveDestination(result.path);
      }
    } catch (error) {
      setMoveError(error instanceof Error ? error.message : "Could not choose a folder.");
    }
  }

  async function moveOneTransfer(
    kind: "downloads" | "torrents",
    id: string,
    destination: string,
    conflictPolicy?: "number" | "replace",
  ) {
    const activeTask = kind === "downloads"
      ? downloadTasks.find((task) => task.id === id)
      : torrentTasks.find((task) => task.id === id);
    if (!activeTask) throw new Error("A selected transfer is no longer available.");
    const wasActive = kind === "downloads"
      ? activeTask.state === "downloading"
      : ["downloading", "metadata"].includes(activeTask.state);
    const resumeAfterMove = wasActive &&
      (kind === "torrents" || Boolean(activeTask.canResume));
    let pausedForMove = false;
    try {
      if (kind === "downloads") {
        if (wasActive) {
          await api<{ success: boolean }>("/api/downloads/cancel", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ id }),
          });
          let settled = false;
          for (let attempt = 0; attempt < 50; attempt += 1) {
            const tasks = await api<Download[]>("/api/downloads");
            setDownloadTasks(tasks);
            const current = tasks.find((task) => task.id === id);
            if (!current) throw new Error("Download disappeared while it was being paused.");
            if (["paused", "failed", "completed"].includes(current.state)) {
              pausedForMove = current.state !== "completed";
              settled = true;
              break;
            }
            await new Promise<void>((resolve) => window.setTimeout(resolve, 200));
          }
          if (!settled) throw new Error("Download did not pause in time. Wait for it to settle and try again.");
        }
        const updated = await api<Download>("/api/downloads/action", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ id, action: "move", destination, conflictPolicy }),
        });
        setDownloadTasks((current) => current.map((task) => task.id === updated.id ? updated : task));
        setDownload((current) => current?.id === updated.id ? updated : current);
        if (resumeAfterMove && updated.state !== "completed") {
          try {
            await resumeDownload(id);
          } catch (error) {
            return `${activeTask.name || "Download"} moved but could not resume: ${error instanceof Error ? error.message : "resume failed."}`;
          }
        }
        return wasActive && !resumeAfterMove
          ? `${activeTask.name || "Download"} cannot resume automatically.`
          : undefined;
      }

      if (wasActive) {
        await api<{ success: boolean }>("/api/torrents/cancel", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ id }),
        });
        let settled = false;
        for (let attempt = 0; attempt < 50; attempt += 1) {
          const tasks = await api<TorrentDownload[]>("/api/torrents");
          setTorrentTasks(tasks);
          const current = tasks.find((task) => task.id === id);
          if (!current) throw new Error("Torrent disappeared while it was being paused.");
          if (["paused", "failed", "completed", "cancelled"].includes(current.state)) {
            pausedForMove = current.state !== "completed" && current.state !== "cancelled";
            settled = true;
            break;
          }
          await new Promise<void>((resolve) => window.setTimeout(resolve, 200));
        }
        if (!settled) throw new Error("Torrent did not pause in time. Wait for it to settle and try again.");
      }
      const updated = await api<TorrentDownload>("/api/torrents/action", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ id, action: "move", destination }),
      });
      setTorrentTasks((current) => current.map((task) => task.id === updated.id ? updated : task));
      if (resumeAfterMove && updated.state !== "completed" && updated.state !== "cancelled") {
        try {
          await resumeTorrent(id);
        } catch (error) {
          return `${activeTask.name || "Torrent"} moved but could not resume: ${error instanceof Error ? error.message : "resume failed."}`;
        }
      }
    } catch (error) {
      if (pausedForMove && resumeAfterMove) {
        if (kind === "downloads") await resumeDownload(id);
        else await resumeTorrent(id);
      }
      throw error;
    }
  }

  async function moveTransfer(conflictPolicy?: "number" | "replace") {
    if (!movingTransfer || moveBusy) return;
    const target = movingTransfer;
    setMoveBusy(true);
    setMoveError("");
    const failures: Array<{ id: string; message: string }> = [];
    const warnings: string[] = [];
    try {
      for (const id of target.ids) {
        const task = target.kind === "downloads"
          ? downloadTasks.find((item) => item.id === id)
          : torrentTasks.find((item) => item.id === id);
        try {
          const warning = await moveOneTransfer(target.kind, id, moveDestination, conflictPolicy);
          if (warning) warnings.push(warning);
        } catch (error) {
          const name = task?.name || id;
          if (
            target.kind === "downloads" &&
            error instanceof Error &&
            /destination file already exists|destination is being used by another transfer/i.test(error.message)
          ) {
            setMoveConflictDetected(true);
          }
          failures.push({
            id,
            message: `${name}: ${error instanceof Error ? error.message : "Could not move transfer."}`,
          });
        }
      }
      const movedCount = target.ids.length - failures.length;
      if (failures.length) {
        const failedIds = new Set(failures.map((failure) => failure.id));
        setMovingTransfer({ ...target, ids: target.ids.filter((id) => failedIds.has(id)) });
        setMoveError(`${movedCount} of ${target.ids.length} moved. ${failures.map((failure) => failure.message).join(" ")}`);
      } else {
        setMovingTransfer(undefined);
        setMoveConflictDetected(false);
        setNotice(warnings.length
          ? `Moved ${movedCount} ${movedCount === 1 ? "transfer" : "transfers"}. ${warnings.join(" ")}`
          : `Moved ${movedCount} ${movedCount === 1 ? "transfer" : "transfers"} to the selected folder.`);
      }
    } finally {
      setMoveBusy(false);
    }
  }

  async function toggleSystemWide() {
    if (routerBusy) return;
    const enabled = !routerSnapshot.localRouter.active;
    if (enabled && routerSnapshot.localRouter.platform === "windows" && !routerSnapshot.localRouter.elevated) {
      const reason = "Windows Administrator permission is required to open or create the Wintun adapter and install system routes.";
      setRouterError(reason);
      setNotice(reason);
      return;
    }
    setRouterBusy(true);
    try {
      const status = await api<AppStatus["localRouter"]>("/api/local-router", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ enabled }),
      });
      setRouterSnapshot((current) => ({ ...current, localRouter: { ...status, lastError: "" } }));
      setRouterError("");
      setNotice(enabled
        ? "Local system router enabled. Separate IPv4 connections are distributed across active adapters."
        : "Local system router disabled.");
    } catch (error) {
      const reason = error instanceof Error ? error.message : "Could not change system-wide router state.";
      setRouterError(reason);
      setNotice(reason);
    } finally {
      setRouterBusy(false);
    }
  }

  async function restartAsAdministrator() {
    try {
      const bridge = window.go?.main?.DesktopBridge;
      if (bridge) {
        await bridge.RestartAsAdministrator();
        return;
      }
      const result = await api<{ success: boolean; status: string }>("/api/relaunch-admin", {
        method: "POST",
      });
      if (!result.success) throw new Error(result.status);
      setNotice("Windows elevation prompt started. Approve it to restart Splixo as Administrator.");
    } catch (error) {
      const reason = error instanceof Error ? error.message : "Could not restart Splixo as Administrator.";
      setRouterError(reason);
      setNotice(reason);
    }
  }

  async function allowInWindowsFirewall() {
    if (firewallSetupBusy) return;
    setFirewallSetupBusy(true);
    setFirewallSetupStatus("");
    try {
      const result = await api<{ status: string }>("/api/firewall/setup", { method: "POST" });
      setFirewallSetupStatus(result.status);
    } catch (error) {
      setFirewallSetupStatus(error instanceof Error ? error.message : "Could not request Windows Firewall setup.");
    } finally {
      setFirewallSetupBusy(false);
    }
  }

  async function saveAdapterRateCap(interfaceIndex: number) {
    const raw = rateCapDrafts[interfaceIndex];
    const limitMbps = Number(raw ?? (routerSnapshot.localRouter.adapterRateCaps?.[interfaceIndex] ?? 0) / 125_000);
    if (!Number.isFinite(limitMbps) || limitMbps < 0 || limitMbps > 1_000_000) {
      setNotice("Enter a rate cap from 0 to 1,000,000 Mbps. Use 0 for unlimited.");
      return;
    }
    try {
      const status = await api<AppStatus["localRouter"]>("/api/local-router/rate-limit", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ interfaceIndex, limitMbps }),
      });
      setRouterSnapshot((current) => ({ ...current, localRouter: status }));
      setRateCapDrafts((current) => {
        const next = { ...current };
        delete next[interfaceIndex];
        return next;
      });
      setNotice(limitMbps === 0
        ? "Adapter rate cap removed."
        : `Adapter capped at ${limitMbps} Mbps.`);
    } catch (error) {
      setNotice(error instanceof Error ? error.message : "Could not save adapter rate cap.");
    }
  }

  async function toggleLocalProxy() {
    if (proxyBusy) return;
    setProxyBusy(true);
    try {
      const enabled = !localProxy.running;
      const status = await api<LocalProxy>("/api/local-proxy", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          enabled,
          interfaceIndices: selectedNetworks.map((network) => network.interfaceIndex),
        }),
      });
      setLocalProxy(status);
      setNotice(status.running
        ? `Local proxy listening at SOCKS5 ${status.socksAddress} and HTTP ${status.httpAddress}.`
        : "Local multi-adapter proxy stopped.");
    } catch (error) {
      setNotice(error instanceof Error ? error.message : "Could not change local proxy state.");
    } finally {
      setProxyBusy(false);
    }
  }

  async function registerBrowserExtension() {
    if (browserRegistrationBusy) return;
    setBrowserRegistrationBusy(true);
    setBrowserRegistrationError("");
    try {
      const status = await api<BrowserIntegration>("/api/browser-integration", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ extensionId: browserExtensionIDDraft }),
      });
      setBrowserIntegration(status);
      setBrowserExtensionIDDraft(status.extensionId);
      setBrowserRegistrationError("");
    } catch (error) {
      setBrowserRegistrationError(error instanceof Error ? error.message : "Could not register the browser extension.");
    } finally {
      setBrowserRegistrationBusy(false);
    }
  }

  async function toggleWindowsProxy() {
    if (proxyBusy) return;
    setProxyBusy(true);
    try {
      const enabled = !(systemProxy.enabled || systemProxy.managed);
      const status = await api<SystemProxy>("/api/system-proxy", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          enabled,
          interfaceIndices: selectedNetworks.map((network) => network.interfaceIndex),
        }),
      });
      setSystemProxy(status);
      setLocalProxy(await api<LocalProxy>("/api/local-proxy"));
      setNotice(status.enabled
        ? `Windows user proxy enabled at ${status.address}.`
        : status.notice || "Windows user proxy restored.");
    } catch (error) {
      setNotice(error instanceof Error ? error.message : "Could not change Windows proxy settings.");
    } finally {
      setProxyBusy(false);
    }
  }

  async function launchAppViaProxy(preset?: "steam") {
    if (proxyLaunchBusy) return;
    const executable = proxyLaunchTarget.trim();
    if (!preset && !executable) {
      setNotice("Enter the executable path to launch.");
      return;
    }

    setProxyLaunchBusy(true);
    try {
      const result = await api<ProxyLaunchResult>("/api/launch-proxy", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(preset ? { preset } : { executable }),
      });
      if (result.preset === "steam") setProxyLaunchTarget(result.executable);
      setNotice(result.preset === "steam"
        ? `Started Steam through the enabled local router (PID ${result.processId}).`
        : `Started ${result.executable} with Splixo proxy settings (PID ${result.processId}).`);
    } catch (error) {
      setNotice(error instanceof Error ? error.message : "Could not launch the app through the proxy.");
    } finally {
      setProxyLaunchBusy(false);
    }
  }

  async function copyProxyAddress(address: string) {
    try {
      await navigator.clipboard.writeText(address);
      setNotice(`Copied ${address}.`);
    } catch {
      setNotice("Clipboard access is unavailable in this browser.");
    }
  }

  async function updateAdapterEnabled(index: number, enabled: boolean) {
    const nextLinks = links.map((link) =>
      link.interfaceIndex === index ? { ...link, enabled } : link,
    );
    setLinks(nextLinks);
    if (!localProxy.running) return;
    setProxyBusy(true);
    try {
      const status = await api<LocalProxy>("/api/local-proxy", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          enabled: true,
          interfaceIndices: nextLinks.filter((link) => link.enabled).map((link) => link.interfaceIndex),
        }),
      });
      setLocalProxy(status);
    } catch (error) {
      setLinks(links);
      setNotice(error instanceof Error ? error.message : "Could not update proxy adapters.");
    } finally {
      setProxyBusy(false);
    }
  }

  useEffect(() => {
    const runtime = window.runtime;
    if (!runtime?.EventsOn) return;
    const unbind = runtime.EventsOn("splixo:tray-action", (action) => {
      if (action === "pause-all") {
        for (const task of downloadTasks) {
          if (["downloading", "cancelling"].includes(task.state)) void cancelDownload(task.id);
        }
        for (const task of torrentTasks) {
          if (["metadata", "downloading"].includes(task.state)) void cancelTorrent(task.id);
        }
      } else if (action === "resume-all") {
        for (const task of downloadTasks) if (task.canResume) void resumeDownload(task.id);
        for (const task of torrentTasks) if (task.canResume) void resumeTorrent(task.id);
      }
    });
    return typeof unbind === "function" ? unbind : undefined;
  }, [downloadTasks, torrentTasks, selectedNetworks]);

  useEffect(() => {
    if (!completionNotificationsReady.current) {
      downloadTasks.filter((task) => task.state === "completed").forEach((task) => completedItems.current.add(task.id));
      torrentTasks.filter((task) => task.state === "completed").forEach((task) => completedItems.current.add(task.id));
      completionNotificationsReady.current = true;
      return;
    }
    const completed = [
      ...downloadTasks.filter((task) => task.state === "completed").map((task) => ({ id: task.id, name: task.name })),
      ...torrentTasks.filter((task) => task.state === "completed").map((task) => ({ id: task.id, name: task.name })),
    ];
    for (const item of completed) {
      if (completedItems.current.has(item.id)) continue;
      completedItems.current.add(item.id);
      void window.go?.main?.DesktopBridge?.Notify("Transfer complete", item.name).catch((error: unknown) => {
        setNotice(error instanceof Error ? error.message : "Could not show a desktop notification.");
      });
    }
  }, [downloadTasks, torrentTasks]);

  useEffect(() => {
    function handleShortcuts(event: KeyboardEvent) {
      const target = event.target as HTMLElement | null;
      const isEditing = target?.matches("input, textarea, select, [contenteditable='true']");
      if ((event.ctrlKey && ["p", "s", "r"].includes(event.key.toLowerCase())) || event.key === "F5") {
        event.preventDefault();
        return;
      }
      if (event.key === "Escape") {
        setOpenMenu("");
        setContextMenu(undefined);
        setAddDialog(undefined);
        if (!removeBusyRef.current) setRemoveTarget(undefined);
        return;
      }
      if (isEditing) return;
      if (event.ctrlKey && event.key.toLowerCase() === "u") {
        event.preventDefault();
        openAddURLDialog();
      } else if (event.ctrlKey && event.key.toLowerCase() === "t") {
        event.preventDefault();
        openAddTorrentDialog();
      }
    }
    window.addEventListener("keydown", handleShortcuts);
    return () => window.removeEventListener("keydown", handleShortcuts);
  }, []);

  async function runMenuCommand(command: string) {
    setOpenMenu("");
    switch (command) {
      case "add-url":
        openAddURLDialog();
        break;
      case "add-torrent":
        openAddTorrentDialog();
        break;
      case "resume-all":
        for (const task of downloadTasks) if (task.canResume) void resumeDownload(task.id);
        for (const task of torrentTasks) if (task.canResume) void resumeTorrent(task.id);
        break;
      case "pause-all":
        for (const task of downloadTasks) {
          if (["downloading", "cancelling"].includes(task.state)) void cancelDownload(task.id);
        }
        for (const task of torrentTasks) {
          if (["metadata", "downloading"].includes(task.state)) void cancelTorrent(task.id);
        }
        break;
      case "stop-selected":
        if (selectedDownload) void stopTransfer("downloads", selectedDownload.id);
        else if (selectedTorrent) void stopTransfer("torrents", selectedTorrent.id);
        break;
      case "remove-selected":
        requestRemoveTransfers(toolbarTransferKind, toolbarSelection.map((task) => task.id));
        break;
      case "select-all-visible":
        if (activeTab === "downloads" || activeTab === "torrents") selectVisibleTransfers(activeTab, true);
        break;
      case "clear-selection":
        if (activeTab === "downloads" || activeTab === "torrents") selectVisibleTransfers(activeTab, false);
        break;
      case "system":
        setActiveTab("system");
        break;
      case "browser-integration":
        setActiveTab("system");
        window.setTimeout(() => {
          const section = document.querySelector<HTMLDetailsElement>("#browser-integration");
          if (section) {
            section.open = true;
            section.scrollIntoView({ behavior: "smooth", block: "start" });
          }
        }, 0);
        break;
      case "network-diagnostics":
        setActiveTab("system");
        window.setTimeout(() => {
          const section = document.querySelector<HTMLDetailsElement>("#network-diagnostics");
          if (section) {
            section.open = true;
            section.scrollIntoView({ behavior: "smooth", block: "start" });
          }
        }, 0);
        break;
      case "download-location":
        await changeDefaultDownloadLocation();
        break;
      case "downloads":
        setActiveTab("downloads");
        break;
      case "torrents":
        setActiveTab("torrents");
        break;
      case "about":
        setNotice("Splixo · Multi-adapter download manager");
        break;
      case "quit":
        window.go?.main?.DesktopBridge?.Quit();
        break;
      default:
        setNotice("Settings are available in the System-wide panel.");
    }
  }

  function showTransferContextMenu(event: MouseEvent, kind: "downloads" | "torrents", id: string) {
    event.preventDefault();
    event.stopPropagation();
    const selectedIds = kind === "downloads" ? selectedDownloadIds : selectedTorrentIds;
    const visibleTasks = kind === "downloads" ? sortedDownloadTasks : sortedTorrentTasks;
    const ids = selectedIds.has(id)
      ? visibleTasks.filter((task) => selectedIds.has(task.id)).map((task) => task.id)
      : [id];
    if (!selectedIds.has(id)) selectSingleTransfer(kind, id);
    setContextMenu({ x: Math.min(event.clientX, window.innerWidth - 220), y: Math.min(event.clientY, window.innerHeight - 360), kind, id, ids });
  }

  function toggleSort(field: TransferSortField) {
    setTableSort((current) => ({
      field,
      direction: current.field === field && current.direction === 1 ? -1 : 1,
    }));
  }

  function startColumnResize(event: ReactPointerEvent<HTMLSpanElement>, key: string) {
    event.preventDefault();
    event.stopPropagation();
    const header = event.currentTarget.closest("th");
    if (!header) return;
    const startX = event.clientX;
    const startWidth = header.getBoundingClientRect().width;
    const move = (pointerEvent: PointerEvent) => {
      setColumnWidths((current) => ({
        ...current,
        [key]: Math.max(56, Math.min(520, startWidth + pointerEvent.clientX - startX)),
      }));
    };
    const stop = () => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", stop);
      window.removeEventListener("pointercancel", stop);
    };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", stop, { once: true });
    window.addEventListener("pointercancel", stop, { once: true });
  }

  function startInspectorResize(event: ReactPointerEvent<HTMLDivElement>) {
    event.preventDefault();
    const startY = event.clientY;
    const startHeight = inspectorHeight;
    const move = (pointerEvent: PointerEvent) => {
      const maxHeight = Math.min(420, Math.floor(window.innerHeight * 0.55));
      setInspectorHeight(Math.max(120, Math.min(maxHeight, startHeight + startY - pointerEvent.clientY)));
    };
    const stop = () => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", stop);
    };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", stop, { once: true });
  }

  function startSidebarResize(event: ReactPointerEvent<HTMLDivElement>) {
    event.preventDefault();
    const startX = event.clientX;
    const startWidth = sidebarWidth;
    const move = (pointerEvent: PointerEvent) => {
      setSidebarWidth(Math.max(160, Math.min(320, startWidth + pointerEvent.clientX - startX)));
    };
    const stop = () => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", stop);
      window.removeEventListener("pointercancel", stop);
    };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", stop, { once: true });
    window.addEventListener("pointercancel", stop, { once: true });
  }

  async function runContextAction(action: string) {
    if (!contextMenu) return;
    const { kind, id, ids } = contextMenu;
    const task = kind === "downloads"
      ? downloadTasks.find((item) => item.id === id)
      : torrentTasks.find((item) => item.id === id);
    setContextMenu(undefined);
    if (!task) return;
    if (action === "move") {
      beginMove(kind, ids, ids.length === 1 ? task.location : "");
      return;
    }
    selectSingleTransfer(kind, id);
    switch (action) {
      case "open":
        await openTransfer(kind, id, "open");
        break;
      case "folder":
        await openTransfer(kind, id, "open-folder");
        break;
      case "resume":
        if (kind === "downloads") await resumeDownload(id);
        else await resumeTorrent(id);
        break;
      case "pause":
        if (kind === "downloads") await cancelDownload(id);
        else await cancelTorrent(id);
        break;
      case "stop":
        if (kind === "downloads") await cancelDownload(id);
        else await cancelTorrent(id);
        break;
      case "remove":
        requestRemoveTransfers(kind, [id]);
        break;
      case "copy":
        try {
          await navigator.clipboard.writeText(task.source);
          setNotice("Transfer link copied.");
        } catch (error) {
          setNotice(error instanceof Error ? error.message : "Could not copy the transfer link.");
        }
        break;
      case "properties":
        setPropertiesTarget({ kind, id });
        break;
      case "refresh":
        if (kind !== "downloads") {
          setNotice("Address refresh is available for HTTP downloads only.");
        } else {
          setRefreshAddressDialog({ id, name: task.name, url: task.source });
        }
        break;
    }
  }

  return (
    <main
      className="app-shell"
      data-active-tab={activeTab}
      onClick={(event) => {
        const target = event.target as HTMLElement;
        if (!target.closest(".desktop-menu")) setOpenMenu("");
        if (!target.closest(".desktop-context-menu")) setContextMenu(undefined);
      }}
      onContextMenu={(event) => event.preventDefault()}
    >
      <header className="topbar">
        <div className="desktop-titlebar">
          <div className="titlebar-drag">
            <a className="brand" href="#" aria-label="Splixo home">
              <span className="brand-mark" aria-hidden="true">
                <img src="/assets/logo-mark.png" alt="" />
              </span>
              <span>Splixo</span>
            </a>
            <span className={`router-badge ${routerSnapshot.localRouter.active ? "active" : ""}`}>
              ROUTER {routerSnapshot.localRouter.active ? "ON" : "OFF"}
            </span>
          </div>
          <div className="window-controls" aria-label="Window controls">
            <button aria-label="Minimize" onClick={() => window.go?.main?.DesktopBridge?.Minimize()} type="button">−</button>
            <button aria-label="Maximize or restore" onClick={() => window.go?.main?.DesktopBridge?.ToggleMaximize()} type="button">□</button>
            <button aria-label="Close to tray" className="close-window" onClick={() => window.go?.main?.DesktopBridge?.Hide()} type="button">×</button>
          </div>
        </div>
        <nav className="desktop-menubar" aria-label="Application menu">
          {[
            { label: "File", items: [["Add URL", "add-url"], ["Add Torrent", "add-torrent"], ["Quit", "quit"]] },
            { label: "Tasks", items: [["Resume All", "resume-all"], ["Pause All", "pause-all"], ["Select All Visible", "select-all-visible"], ["Clear Selection", "clear-selection"], ["Stop Selected", "stop-selected"], ["Remove Selected", "remove-selected"]] },
            { label: "Torrents", items: [["Add Torrent", "add-torrent"], ["Resume All", "resume-all"], ["Pause All", "pause-all"]] },
            { label: "View", items: [["All Transfers", "downloads"], ["System-wide Router", "system"], ["Torrents", "torrents"]] },
            { label: "Options", items: [["Default download location", "download-location"], ["Network / Diagnostics", "network-diagnostics"], ["Browser Integration", "browser-integration"], ["Speed Limiter", "settings"]] },
            { label: "Help", items: [["About Splixo", "about"]] },
          ].map((menu) => (
            <div className="desktop-menu" key={menu.label}>
              <button
                aria-expanded={openMenu === menu.label}
                className={openMenu === menu.label ? "menu-open" : ""}
                onClick={() => setOpenMenu((current) => current === menu.label ? "" : menu.label)}
                type="button"
              >{menu.label}</button>
              {openMenu === menu.label && (
                <div className="desktop-menu-popover" role="menu">
                  {menu.items.map(([label, command]) => (
                    <button key={label} onClick={() => void runMenuCommand(command)} role="menuitem" type="button">{label}</button>
                  ))}
                </div>
              )}
            </div>
          ))}
        </nav>
      </header>

      {addDialog && (
        <div className="download-confirm-backdrop" onMouseDown={(event) => {
          if (event.target === event.currentTarget) setAddDialog(undefined);
        }} role="presentation">
          {addDialog === "url" ? (
            <form
              aria-labelledby="add-url-title"
              aria-modal="true"
              className="download-confirm-modal add-transfer-modal"
              onSubmit={(event) => void queueLink(event)}
              role="dialog"
            >
              <div className="download-confirm-heading">
                <div><p className="eyebrow">DIRECT DOWNLOAD</p><h2 id="add-url-title">Add a download</h2></div>
                <button className="quiet-button" onClick={() => setAddDialog(undefined)} type="button">Close</button>
              </div>
              <label className="refresh-address-field">
                <span>Direct HTTP(S) download link</span>
                <input
                  aria-label="Download URL"
                  autoFocus
                  onChange={(event) => {
                    urlInputEdited.current = true;
                    setUrl(event.target.value);
                    setAddDialogError("");
                  }}
                  placeholder="https://example.com/file.zip"
                  required
                  type="url"
                  value={url}
                />
              </label>
              {addDialogError && <p className="transfer-form-error" role="alert">{addDialogError}</p>}
              <div className="download-confirm-actions">
                <button className="quiet-button" onClick={() => setAddDialog(undefined)} type="button">Cancel</button>
                <button className="primary-button" disabled={selectedNetworks.length < 1 || addTransferBusy} type="submit">
                  {addTransferBusy ? "Checking..." : "Continue"}
                </button>
              </div>
            </form>
          ) : (
            <form
              aria-labelledby="add-torrent-title"
              aria-modal="true"
              className="download-confirm-modal add-transfer-modal"
              onSubmit={(event) => void queueTorrent(event)}
              role="dialog"
            >
              <div className="download-confirm-heading">
                <div><p className="eyebrow">PEER-TO-PEER</p><h2 id="add-torrent-title">Add a torrent</h2></div>
                <button className="quiet-button" onClick={() => setAddDialog(undefined)} type="button">Close</button>
              </div>
              <label className="refresh-address-field">
                <span>Magnet link or HTTP(S) .torrent URL</span>
                <input
                  aria-label="Magnet link or torrent URL"
                  autoComplete="off"
                  autoFocus
                  onChange={(event) => {
                    setTorrentSource(event.target.value);
                    setAddDialogError("");
                  }}
                  placeholder="magnet:?xt=urn:btih:... or https://example.com/file.torrent"
                  value={torrentSource}
                />
              </label>
              {addDialogError && <p className="transfer-form-error" role="alert">{addDialogError}</p>}
              <div className="download-confirm-actions">
                <button className="quiet-button" disabled={selectedNetworks.length < 1 || addTransferBusy} onClick={() => void browseTorrentFile()} type="button">
                  {addTransferBusy ? "Adding..." : "Browse .torrent"}
                </button>
                <div>
                  <button className="quiet-button" onClick={() => setAddDialog(undefined)} type="button">Cancel</button>
                  <button className="primary-button" disabled={selectedNetworks.length < 1 || !torrentSource.trim() || addTransferBusy} type="submit">
                    {addTransferBusy ? "Adding..." : "Add torrent"}
                  </button>
                </div>
              </div>
            </form>
          )}
        </div>
      )}

      {downloadDialog && (
        <div className="download-confirm-backdrop" role="presentation" onMouseDown={(event) => {
          if (event.target === event.currentTarget && !downloadConfirmBusy) setDownloadDialog(undefined);
        }}>
          <section className="download-confirm-modal download-details-modal" role="dialog" aria-modal="true" aria-labelledby="download-confirm-title">
            <div className="download-confirm-heading">
              <div>
                <h2 id="download-confirm-title">Download details</h2>
                <p className="download-source" title={downloadDialog.url}>{new URL(downloadDialog.url).host}{new URL(downloadDialog.url).pathname}</p>
              </div>
              <button className="quiet-button" disabled={downloadConfirmBusy} onClick={() => setDownloadDialog(undefined)} type="button">Close</button>
            </div>
            <div className="download-details-fields">
              <label className="download-details-field">
                <span>File name</span>
                <input
                  autoFocus
                  onChange={(event) => setDownloadDialog({ ...downloadDialog, name: event.target.value })}
                  value={downloadDialog.name}
                />
              </label>
              <label className="download-details-field">
                <span>Category</span>
                <select disabled={downloadConfirmBusy} onChange={(event) => changeDownloadCategory(event.target.value)} value={downloadDialog.category}>
                  {downloadCategories.map((category) => <option key={category} value={category}>{category}</option>)}
                </select>
              </label>
              <label className="download-details-field">
                <span>Save to</span>
                <span className="download-directory-control">
                  <input
                    disabled={downloadConfirmBusy}
                    onChange={(event) => setDownloadDialog({ ...downloadDialog, outputDirectory: event.target.value })}
                    value={downloadDialog.outputDirectory}
                  />
                  <button className="quiet-button" disabled={downloadConfirmBusy} onClick={() => void browseDownloadDirectory()} type="button">Browse</button>
                </span>
              </label>
              <label className="download-remember-folder">
                <input checked={rememberDownloadDirectory} onChange={(event) => setRememberDownloadDirectory(event.target.checked)} type="checkbox" />
                <span>Remember this folder for {downloadDialog.category}</span>
              </label>
            </div>
            <dl className="download-details-meta">
              <div><dt>Size</dt><dd>{downloadDialog.size > 0 ? fileSize(downloadDialog.size) : "Unknown"}</dd></div>
              <div><dt>Resume</dt><dd>{downloadDialog.supportsRange === undefined ? "Unknown" : downloadDialog.supportsRange ? "Supported" : "Single stream"}</dd></div>
              <div><dt>Networks</dt><dd>{selectedNetworks.map((network) => network.name).join(", ")}</dd></div>
            </dl>
            {downloadDialogError && <p className="download-details-error" role="alert">{downloadDialogError}</p>}
            <div className="download-confirm-actions">
              <button className="quiet-button" disabled={downloadConfirmBusy} onClick={() => setDownloadDialog(undefined)} type="button">Cancel</button>
              <div>
                <button className="quiet-button" disabled={downloadConfirmBusy || !downloadDialog.name.trim() || !downloadDialog.outputDirectory.trim()} onClick={() => void confirmDownload(true)} type="button">
                  {downloadConfirmBusy ? "Starting..." : "Download later"}
                </button>
                <button className="primary-button" disabled={downloadConfirmBusy || !downloadDialog.name.trim() || !downloadDialog.outputDirectory.trim()} onClick={() => void confirmDownload(false)} type="button">
                  {downloadConfirmBusy ? "Starting..." : "Start now"}
                </button>
              </div>
            </div>
          </section>
        </div>
      )}

      {duplicateDownloadPrompt && (
        <div className="download-confirm-backdrop" onMouseDown={(event) => {
          if (event.target === event.currentTarget) setDuplicateDownloadPrompt(undefined);
        }} role="presentation">
          <section className="download-confirm-modal duplicate-download-modal" role="dialog" aria-modal="true" aria-labelledby="duplicate-download-title">
            <div className="download-confirm-heading">
              <div>
                <h2 id="duplicate-download-title">This download may already exist</h2>
                <p className="download-source" title={duplicateDownloadPrompt.incoming.name}>{duplicateDownloadPrompt.incoming.name}</p>
              </div>
              <button className="quiet-button" onClick={() => setDuplicateDownloadPrompt(undefined)} type="button">Close</button>
            </div>
            <p className="duplicate-download-explainer">
              Splixo found a transfer with the same URL or filename. Choose an existing transfer or save another copy.
            </p>
            <div className="duplicate-download-list">
              {duplicateDownloadPrompt.matches.map((match) => {
                const canResume = match.canResume && (match.state === "paused" || match.state === "failed");
                const isTorrent = match.kind === "torrent";
                const canRefresh = duplicateDownloadPrompt.incoming.kind !== "torrent" &&
                  !isTorrent && canResume && match.source !== duplicateDownloadPrompt.incoming.url;
                return (
                  <article className="duplicate-download-match" key={match.id}>
                    <div className="duplicate-download-match-info">
                      <strong>{match.name}</strong>
                      <span>{match.state} · {fileSize(match.downloaded)} of {fileSize(match.size)}</span>
                      {match.matchReason === "signed_url_candidate" && <span>Possible match: only recognized URL signing parameters differ.</span>}
                      {isTorrent && <span>Cross-protocol match; torrent pieces cannot resume into an HTTP partial file.</span>}
                      <span title={match.location}>{match.location}</span>
                    </div>
                    <div className="duplicate-download-match-actions">
                      <button className="quiet-button" disabled={!canResume || addTransferBusy} onClick={() => chooseDuplicateAction(match, "resume")} type="button">
                        Resume existing download
                      </button>
                      <button className="quiet-button" disabled={!canRefresh || addTransferBusy} onClick={() => chooseDuplicateAction(match, "refresh")} type="button">
                        Resume with new link
                      </button>
                      {duplicateDownloadPrompt.incoming.kind !== "torrent" &&
                        !isTorrent && match.state === "completed" && match.name === duplicateDownloadPrompt.incoming.name && (
                        <button className="quiet-button danger" disabled={addTransferBusy} onClick={() => void overwriteDuplicate(match)} type="button">
                          Overwrite existing file
                        </button>
                      )}
                    </div>
                  </article>
                );
              })}
            </div>
            <p className="refresh-address-note">
              A separate copy gets the next available numbered filename. Replacements download from the beginning and keep the old file safe until complete.
            </p>
            <div className="download-confirm-actions">
              <button className="quiet-button" onClick={() => setDuplicateDownloadPrompt(undefined)} type="button">Cancel</button>
              <button className="primary-button" disabled={addTransferBusy} onClick={() => void downloadAnyway()} type="button">
                {addTransferBusy ? "Starting..." : duplicateDownloadPrompt.incoming.kind === "torrent" ? "Add Another Torrent" : "Add duplicate with numbered name"}
              </button>
            </div>
          </section>
        </div>
      )}

      {duplicateTorrentPrompt && (
        <div className="download-confirm-backdrop" onMouseDown={(event) => {
          if (event.target === event.currentTarget) setDuplicateTorrentPrompt(undefined);
        }} role="presentation">
          <section className="download-confirm-modal duplicate-download-modal" role="dialog" aria-modal="true" aria-labelledby="duplicate-torrent-title">
            <div className="download-confirm-heading">
              <div>
                <h2 id="duplicate-torrent-title">This torrent may already exist</h2>
                <p className="download-source" title={duplicateTorrentPrompt.source}>{duplicateTorrentPrompt.source}</p>
              </div>
              <button className="quiet-button" onClick={() => setDuplicateTorrentPrompt(undefined)} type="button">Close</button>
            </div>
            <p className="duplicate-download-explainer">
              Splixo found a torrent with the same URL or filename. Choose an existing transfer or add another copy.
            </p>
            <div className="duplicate-download-list">
              {duplicateTorrentPrompt.matches.map((match) => {
                const isDownload = match.kind === "download";
                const canResume = match.canResume && (match.state === "paused" || match.state === "failed");
                return (
                <article className="duplicate-download-match" key={match.id}>
                  <div className="duplicate-download-match-info">
                    <strong>{match.name || (isDownload ? "Unnamed download" : "Torrent metadata is loading")}</strong>
                    <span>{match.state} · {fileSize(match.downloaded)} of {fileSize(match.size)}</span>
                    {isDownload && <span>Cross-protocol match; HTTP chunks cannot resume into torrent pieces.</span>}
                    <span title={match.location}>{match.location}</span>
                  </div>
                  <div className="duplicate-download-match-actions">
                    <button className="quiet-button" onClick={() => showDuplicateTorrent(match)} type="button">View existing</button>
                    {canResume && <button className="quiet-button" onClick={() => resumeDuplicateTorrent(match)} type="button">Resume Existing</button>}
                  </div>
                </article>
                );
              })}
            </div>
            <div className="download-confirm-actions">
              <button className="quiet-button" onClick={() => setDuplicateTorrentPrompt(undefined)} type="button">Cancel</button>
              <button className="primary-button" disabled={addTransferBusy} onClick={addAnotherTorrentCopy} type="button">
                {addTransferBusy ? "Adding..." : "Add another copy"}
              </button>
            </div>
          </section>
        </div>
      )}

      {refreshAddressDialog && (
        <div className="download-confirm-backdrop" role="presentation">
          <form className="download-confirm-modal refresh-address-modal" onSubmit={(event) => void submitRefreshedAddress(event)}>
            <div className="download-confirm-heading">
              <div><p className="eyebrow">REFRESH ADDRESS</p><h2>{refreshAddressDialog.name}</h2></div>
              <button className="quiet-button" onClick={() => setRefreshAddressDialog(undefined)} type="button">Cancel</button>
            </div>
            <label className="refresh-address-field">
              <span>Replacement HTTP(S) URL</span>
              <input autoFocus onChange={(event) => setRefreshAddressDialog({ ...refreshAddressDialog, url: event.target.value })} required type="url" value={refreshAddressDialog.url} />
            </label>
            <p className="refresh-address-note">
              {refreshAddressDialog.autoDetected
                ? "The server rejected this address or its file changed. Enter a fresh URL; Splixo verifies it before reusing safe partial progress."
                : "Splixo verifies the file size and server validator before resuming the existing partial download."}
            </p>
            <div className="download-confirm-actions">
              <button className="primary-button" disabled={selectedNetworks.length === 0} type="submit">Verify &amp; Resume</button>
            </div>
          </form>
        </div>
      )}
      {movingTransfer && (() => {
        const tasks = movingTransfer.kind === "downloads" ? downloadTasks : torrentTasks;
        const movingTasks = movingTransfer.ids
          .map((id) => tasks.find((item) => item.id === id))
          .filter((task): task is Download | TorrentDownload => task !== undefined);
        if (movingTasks.length === 0) return null;
        const task = movingTasks[0];
        const count = movingTasks.length;
        const transferName = movingTransfer.kind === "downloads" ? "download" : "torrent";
        const activeTasks = movingTasks.filter((item) => ["downloading", "metadata"].includes(item.state));
        return (
          <div className="download-confirm-backdrop" onMouseDown={(event) => {
            if (!moveBusy && event.target === event.currentTarget) setMovingTransfer(undefined);
          }} role="presentation">
            <section aria-labelledby="move-transfer-title" aria-modal="true" className="download-confirm-modal move-transfer-modal" role="dialog">
              <div className="download-confirm-heading">
                <div>
                  <p className="eyebrow">{count === 1 ? "MOVE TRANSFER" : `MOVE ${count} TRANSFERS`}</p>
                  <h2 id="move-transfer-title">{count === 1 ? task.name : `Move ${count} ${transferName}s`}</h2>
                </div>
                <button className="quiet-button" disabled={moveBusy} onClick={() => setMovingTransfer(undefined)} type="button">Close</button>
              </div>
              {activeTasks.length > 0 && (
                <p className="refresh-address-note">Active transfers will pause while moving and resume afterward when supported.</p>
              )}
              <label className="refresh-address-field">
                <span>Destination folder</span>
                <span className="download-directory-control">
                  <input disabled={moveBusy} onChange={(event) => setMoveDestination(event.target.value)} value={moveDestination} />
                  <button className="quiet-button" disabled={moveBusy} onClick={() => void browseMoveDestination()} type="button">Browse</button>
                </span>
              </label>
              {moveError && <p className="transfer-form-error" role="alert">{moveError}</p>}
              {moveConflictDetected && movingTransfer.kind === "downloads" && (
                <div className="move-conflict-actions" role="group" aria-label="Choose what to do with the existing file">
                  <p>A file with this name already exists in the destination.</p>
                  <button
                    className="quiet-button"
                    disabled={moveBusy}
                    onClick={() => void moveTransfer("number")}
                    type="button"
                  >
                    Keep both — add (2)
                  </button>
                  <button
                    className="quiet-button"
                    disabled={moveBusy}
                    onClick={() => void moveTransfer("replace")}
                    type="button"
                  >
                    Replace existing file
                  </button>
                </div>
              )}
              <div className="download-confirm-actions">
                <button className="quiet-button" disabled={moveBusy} onClick={() => setMovingTransfer(undefined)} type="button">Cancel</button>
                <button className="primary-button" disabled={moveBusy || !moveDestination.trim()} onClick={() => void moveTransfer()} type="button">
                  {moveBusy ? "Moving..." : count === 1 ? "Move" : `Move ${count} items`}
                </button>
              </div>
            </section>
          </div>
        );
      })()}
      {propertiesTarget && (() => {
        const task = propertiesTarget.kind === "downloads"
          ? downloadTasks.find((item) => item.id === propertiesTarget.id)
          : torrentTasks.find((item) => item.id === propertiesTarget.id);
        if (!task) return null;
        return (
          <div className="download-confirm-backdrop" onMouseDown={(event) => {
            if (event.target === event.currentTarget) setPropertiesTarget(undefined);
          }} role="presentation">
            <section aria-labelledby="transfer-properties-title" aria-modal="true" className="download-confirm-modal" role="dialog">
              <div className="download-confirm-heading">
                <div><p className="eyebrow">TRANSFER PROPERTIES</p><h2 id="transfer-properties-title">{task.name}</h2></div>
                <button className="quiet-button" onClick={() => setPropertiesTarget(undefined)} type="button">Close</button>
              </div>
              <dl className="download-confirm-grid">
                <div><dt>Status</dt><dd>{task.state}</dd></div>
                <div><dt>Size</dt><dd>{fileSize(task.size)}</dd></div>
                <div><dt>Progress</dt><dd>{task.progress.toFixed(1)}%</dd></div>
                <div><dt>Added</dt><dd>{addedTime(task.addedAt)}</dd></div>
                <div><dt>Source</dt><dd title={task.source}>{task.source}</dd></div>
                <div><dt>Location</dt><dd title={task.location}>{task.location}</dd></div>
              </dl>
            </section>
          </div>
        );
      })()}
      {removeTarget && (() => {
        const tasks = removeTarget.ids
          .map((id) => removeTarget.kind === "downloads"
            ? downloadTasks.find((item) => item.id === id)
            : torrentTasks.find((item) => item.id === id))
          .filter((task): task is NonNullable<typeof task> => Boolean(task));
        if (tasks.length === 0) return null;
        return (
          <div className="download-confirm-backdrop" onMouseDown={(event) => {
            if (!removeBusy && event.target === event.currentTarget) setRemoveTarget(undefined);
          }} role="presentation">
            <section aria-labelledby="remove-transfer-title" aria-modal="true" className="download-confirm-modal remove-confirm-modal" role="dialog">
              <div className="download-confirm-heading">
                <div><p className="eyebrow">REMOVE {tasks.length === 1 ? "TRANSFER" : `${tasks.length} TRANSFERS`}</p><h2 id="remove-transfer-title">{tasks.length === 1 ? tasks[0].name : `${tasks.length} selected transfers`}</h2></div>
                <button className="quiet-button" disabled={removeBusy} onClick={() => setRemoveTarget(undefined)} type="button">Close</button>
              </div>
              <label className="remove-delete-files"><input checked={deleteTransferFiles} disabled={removeBusy} onChange={(event) => setDeleteTransferFiles(event.target.checked)} type="checkbox" /><span>Also delete downloaded files from disk</span></label>
              <p className="refresh-address-note">Partial data and resume information will be removed. Completed files are kept unless deletion is selected.</p>
              {removeBusy && <p className="transfer-removal-progress" role="status">Removing transfers… {removeProgress} of {removeTarget.ids.length}</p>}
              {removeDialogError && <p className="transfer-form-error" role="alert">{removeDialogError}</p>}
              <div className="download-confirm-actions">
                <button className="quiet-button" disabled={removeBusy} onClick={() => setRemoveTarget(undefined)} type="button">Cancel</button>
                <button className="primary-button danger" disabled={removeBusy} onClick={() => void confirmRemoveTransfers(tasks)} type="button">
                  {removeBusy ? `Removing ${removeProgress}/${removeTarget.ids.length}…` : `Remove ${tasks.length === 1 ? "" : `${tasks.length} transfers`}`}
                </button>
              </div>
            </section>
          </div>
        );
      })()}

      <div className="dashboard-layout" style={{ gridTemplateColumns: `${sidebarWidth}px 5px minmax(0, 1fr)` }}>
        <nav className="sidebar-nav" aria-label="Dashboard sections">
          <div className="sidebar-scroll">
            <section className="sidebar-section">
              <button
                aria-controls="sidebar-downloads"
                aria-expanded={expandedSidebar.downloads}
                className="sidebar-group-heading"
                onClick={() => setExpandedSidebar((current) => ({ ...current, downloads: !current.downloads }))}
                type="button"
              ><span>DIRECT DOWNLOADS</span><span className="sidebar-caret">{expandedSidebar.downloads ? "▾" : "▸"}</span></button>
              {expandedSidebar.downloads && <>
              <div className="sidebar-section-items" id="sidebar-downloads">
                {[
                  { label: "All Downloads", icon: "download" as const, count: downloadTasks.length },
                  { label: "Downloading", icon: "play" as const, count: activeDownloadCount },
                  { label: "Completed", icon: "check" as const, count: downloadTasks.filter((task) => task.state === "completed").length },
                  { label: "Queued", icon: "queue" as const, count: downloadTasks.filter((task) => ["queued", "paused"].includes(task.state)).length },
                ].map((item) => (
                  <button
                    aria-current={activeTab === "downloads" && activeCategory === item.label ? "page" : undefined}
                    className={`sidebar-tab ${activeTab === "downloads" && activeCategory === item.label ? "active" : ""}`}
                    key={item.label}
                    onClick={() => { setActiveTab("downloads"); setActiveCategory(item.label); }}
                    type="button"
                  ><Icon name={item.icon} size={14} /><span>{item.label}</span><small>{item.count}</small></button>
                ))}
              </div>
              <section className="sidebar-section sidebar-nested-section">
                <button
                  aria-controls="sidebar-categories"
                  aria-expanded={expandedSidebar.categories}
                  className="sidebar-group-heading"
                  onClick={() => setExpandedSidebar((current) => ({ ...current, categories: !current.categories }))}
                  type="button"
                ><span>CATEGORIES</span><span className="sidebar-caret">{expandedSidebar.categories ? "▾" : "▸"}</span></button>
                {expandedSidebar.categories && <div className="sidebar-section-items" id="sidebar-categories">
                  {[
                    { label: "Programs", icon: "bolt" as const },
                    { label: "Videos", icon: "video" as const },
                    { label: "Compressed", icon: "archive" as const },
                    { label: "Music", icon: "music" as const },
                    { label: "Documents", icon: "file" as const },
                  ].map((item) => (
                    <button
                      aria-current={activeTab === "downloads" && activeCategory === item.label ? "page" : undefined}
                      className={`sidebar-tab ${activeTab === "downloads" && activeCategory === item.label ? "active" : ""}`}
                      key={item.label}
                      onClick={() => { setActiveTab("downloads"); setActiveCategory(item.label); }}
                      type="button"
                    ><Icon name={item.icon} size={14} /><span>{item.label}</span><small>{downloadTasks.filter((task) => isInFileCategory(task.name, item.label)).length}</small></button>
                  ))}
                </div>}
              </section>
              </>}
            </section>
            <section className="sidebar-section">
              <button
                aria-controls="sidebar-torrents"
                aria-expanded={expandedSidebar.torrents}
                className="sidebar-group-heading"
                onClick={() => setExpandedSidebar((current) => ({ ...current, torrents: !current.torrents }))}
                type="button"
              ><span>TORRENTS</span><span className="sidebar-caret">{expandedSidebar.torrents ? "▾" : "▸"}</span></button>
              {expandedSidebar.torrents && <div className="sidebar-section-items" id="sidebar-torrents">
                {[
                  { label: "All Torrents", icon: "torrent" as const, count: torrentTasks.length },
                  { label: "Downloading", icon: "play" as const, count: activeTorrentCount },
                  { label: "Seeding", icon: "up" as const, count: torrentTasks.filter((task) => task.state === "seeding").length },
                  { label: "Completed", icon: "check" as const, count: torrentTasks.filter((task) => task.state === "completed").length },
                  { label: "Paused", icon: "pause" as const, count: torrentTasks.filter((task) => task.state === "paused").length },
                ].map((item) => (
                  <button
                    aria-current={activeTab === "torrents" && activeTorrentCategory === item.label ? "page" : undefined}
                    className={`sidebar-tab ${activeTab === "torrents" && activeTorrentCategory === item.label ? "active" : ""}`}
                    key={item.label}
                    onClick={() => { setActiveTab("torrents"); setActiveTorrentCategory(item.label); }}
                    type="button"
                  ><Icon name={item.icon} size={14} /><span>{item.label}</span><small>{item.count}</small></button>
                ))}
              </div>}
            </section>
          </div>
          <section className="sidebar-section sidebar-network">
            <button
              aria-controls="sidebar-network"
              aria-expanded={expandedSidebar.network}
              className="sidebar-group-heading"
              onClick={() => setExpandedSidebar((current) => ({ ...current, network: !current.network }))}
              type="button"
            ><span>NETWORK</span><span className="sidebar-caret">{expandedSidebar.network ? "▾" : "▸"}</span></button>
            {expandedSidebar.network && <div className="sidebar-section-items" id="sidebar-network">
              <button
                aria-current={activeTab === "system" ? "page" : undefined}
                className={`sidebar-tab ${activeTab === "system" ? "active" : ""}`}
                onClick={() => setActiveTab("system")}
                type="button"
              ><Icon name="ethernet" size={14} /><span>Multi-WAN Router</span><small className={`sidebar-state ${routerSnapshot.localRouter.active ? "on" : ""}`}>{routerSnapshot.localRouter.active ? "ON" : "OFF"}</small></button>
            </div>}
          </section>
        </nav>
        <div
          aria-label="Resize sidebar"
          aria-orientation="vertical"
          aria-valuemax={320}
          aria-valuemin={160}
          aria-valuenow={sidebarWidth}
          className="sidebar-splitter"
          onKeyDown={(event) => {
            if (event.key === "ArrowLeft") setSidebarWidth((width) => Math.max(160, width - 12));
            if (event.key === "ArrowRight") setSidebarWidth((width) => Math.min(320, width + 12));
          }}
          onPointerDown={startSidebarResize}
          role="separator"
          tabIndex={0}
        />
        <div className="dashboard-content">
          {activeTab !== "system" && (
            <div
              className="transfer-toolbar"
              role="toolbar"
              aria-label={activeTab === "torrents" ? "Torrent quick actions" : "Download quick actions"}
            >
              {activeTab === "torrents" ? (
                <button className="toolbar-button" onClick={openAddTorrentDialog} type="button"><Icon name="torrent" size={18} /><span>Add Torrent</span></button>
              ) : (
                <button className="toolbar-button" onClick={openAddURLDialog} type="button"><Icon name="plus" size={18} /><span>Add URL</span></button>
              )}
              <button className="toolbar-button" disabled={!canResumeSelection} onClick={() => {
                for (const task of toolbarSelection) {
                  if (!task.canResume) continue;
                  if (toolbarTransferKind === "torrents") void resumeTorrent(task.id);
                  else void resumeDownload(task.id);
                }
              }} type="button"><Icon name="play" size={18} /><span>Resume</span></button>
              <button className="toolbar-button" disabled={!canPauseSelection} onClick={() => {
                for (const task of toolbarSelection) {
                  if (toolbarTransferKind === "torrents") {
                    if (["metadata", "downloading"].includes(task.state)) void cancelTorrent(task.id);
                  } else if (["downloading", "cancelling"].includes(task.state)) {
                    void cancelDownload(task.id);
                  }
                }
              }} type="button"><Icon name="pause" size={18} /><span>Pause</span></button>
              <button className="toolbar-button danger" disabled={!canPauseSelection} onClick={() => {
                for (const task of toolbarSelection) {
                  if (toolbarTransferKind === "torrents") {
                    if (["metadata", "downloading"].includes(task.state)) void cancelTorrent(task.id);
                  } else if (["downloading", "cancelling"].includes(task.state)) {
                    void cancelDownload(task.id);
                  }
                }
              }} type="button"><Icon name="stop" size={18} /><span>Stop</span></button>
              <button className="toolbar-button" disabled={toolbarSelection.length === 0} onClick={() => {
                requestRemoveTransfers(toolbarTransferKind, toolbarSelection.map((task) => task.id));
              }} type="button"><Icon name="remove" size={18} /><span>Remove</span></button>
              <button className="toolbar-button" disabled title="Transfers start immediately; queue ordering is unavailable." onClick={() => setNotice("Queue ordering is unavailable while transfers start immediately.")} type="button"><Icon name="up" size={18} /><span>Up</span></button>
              <button className="toolbar-button" disabled title="Transfers start immediately; queue ordering is unavailable." onClick={() => setNotice("Queue ordering is unavailable while transfers start immediately.")} type="button"><Icon name="down" size={18} /><span>Down</span></button>
              <button className="toolbar-button" onClick={() => setNotice("Speed caps are configured per adapter in System-wide Router.")} type="button"><Icon name="gauge" size={18} /><span>Speed Limiter</span></button>
            </div>
          )}
      <div className="system-panel">
      <section className="page-heading" id="system-wide-heading">
        <div>
          <p className="eyebrow">SPLIXO · LOCAL MULTI-WAN</p>
          <h1>System-wide router</h1>
          <p className="subheading">Routes independent IPv4 connections over your active internet adapters.</p>
        </div>
        <div className="network-heading-actions">
          <div className="heading-status"><span className="status-dot" />{links.length} adapters detected</div>
          <button
            className="quiet-button"
            disabled={networkRefreshing}
            onClick={() => void refreshNetworks(true)}
            type="button"
          >
            {networkRefreshing ? "Refreshing..." : "Refresh"}
          </button>
        </div>
      </section>

      <section className="router-dashboard" aria-label="System-wide router dashboard">
        <div className="router-overview">
          <article className={`router-master-card ${routerSnapshot.localRouter.active ? "is-enabled" : ""}`}>
            <div className="router-card-heading">
              <h2>
                {!routerSnapshot.localRouter.available
                  ? "Master Router (Windows only)"
                  : routerSnapshot.localRouter.platform === "linux" && !routerSnapshot.localRouter.elevated
                    ? "Master Router (permissions needed)"
                    : "Master Router"}
              </h2>
              <span className={`router-mini-state ${routerSnapshot.localRouter.active ? "on" : ""}`}>
                {routerSnapshot.localRouter.active ? "ON" : "OFF"}
              </span>
            </div>
            <button
              aria-checked={routerSnapshot.localRouter.active}
              aria-label="System-wide local router"
              className={`router-power-switch ${routerSnapshot.localRouter.active ? "checked" : ""}`}
              disabled={routerBusy || !routerSnapshot.localRouter.available}
              onClick={() => void toggleSystemWide()}
              role="switch"
              type="button"
            >
              <span>{routerBusy ? "..." : routerSnapshot.localRouter.active ? "ON" : "OFF"}</span>
              <i />
            </button>
            <p className="router-master-description">
              {!routerSnapshot.localRouter.available
                ? "System-Wide Local Router (Wintun)"
                : routerSnapshot.localRouter.platform === "linux"
                  ? "System-wide local router (TUN + policy routing, IPv4)"
                  : "System-Wide Local Router (Wintun)"}
            </p>
            <div className="router-flow-count">
              <strong>{(routerSnapshot.localRouter.tcpFlows ?? 0) + (routerSnapshot.localRouter.udpFlows ?? 0)}</strong>
              <span>Flows captured</span>
            </div>
            <p className="router-egress-count">
              Direct egress: {routerSnapshot.localRouter.activeEgress ?? 0} / {routerSnapshot.localRouter.egressLimit ?? 512} active
            </p>
            {!routerSnapshot.localRouter.active && !routerSnapshot.localRouter.elevated && routerSnapshot.localRouter.available && routerSnapshot.localRouter.platform === "windows" && (
              <div className="router-elevation-banner" role="alert">
                <span>{routerError || routerSnapshot.localRouter.lastError || "Windows Administrator permission is required to open or create the Wintun adapter and install system routes."}</span>
                <button className="quiet-button" onClick={() => void restartAsAdministrator()} type="button">Restart as Administrator</button>
              </div>
            )}
            {(routerError || routerSnapshot.localRouter.lastError) && (routerSnapshot.localRouter.platform !== "windows" || routerSnapshot.localRouter.elevated) && (
              <p className="router-warning" role="alert">{routerError || routerSnapshot.localRouter.lastError}</p>
            )}
            {!routerSnapshot.localRouter.available && (
              <p className="router-warning">The Wintun system-wide router is Windows-only. Linux supports per-adapter meters, downloads, torrents, and the local proxy.</p>
            )}
            {routerSnapshot.localRouter.available && routerSnapshot.localRouter.platform === "linux" && !routerSnapshot.localRouter.elevated && (
              <p className="router-warning">Linux router needs root or CAP_NET_ADMIN and CAP_NET_RAW. Bound transfers need root or CAP_NET_RAW.</p>
            )}
          </article>

          <article className="router-chart-card">
            <div className="router-chart-heading">
              <div>
                <h2>Total Internet Traffic</h2>
                <span>All apps · system-wide rates across connected adapters</span>
              </div>
              <div aria-label="System-wide total network speed" className="router-speed-total">
                <strong>System Total</strong>
                <span>↓ {meterSpeed(systemDownloadSpeed)} | ↑ {meterSpeed(systemUploadSpeed)}</span>
              </div>
            </div>
            <div className="router-chart">
              <svg viewBox="0 0 100 100" preserveAspectRatio="none" role="img" aria-label="Recent download speed by adapter">
                <defs>
                  <linearGradient id="router-fill-0" x1="0" x2="0" y1="0" y2="1">
                    <stop offset="0%" stopColor="#16b7d0" stopOpacity=".42" />
                    <stop offset="100%" stopColor="#16b7d0" stopOpacity=".03" />
                  </linearGradient>
                  <linearGradient id="router-fill-1" x1="0" x2="0" y1="0" y2="1">
                    <stop offset="0%" stopColor="#20d68e" stopOpacity=".42" />
                    <stop offset="100%" stopColor="#20d68e" stopOpacity=".03" />
                  </linearGradient>
                </defs>
                <path className="router-chart-grid" d="M0 20H100M0 45H100M0 70H100M0 95H100" />
                {links.map((link) => {
                  const values = trafficHistory.map((sample) => sample.rates[link.interfaceIndex] ?? 0);
                  const maximum = Math.max(1, ...trafficHistory.flatMap((sample) => Object.values(sample.rates)));
                  const isWiFi = /wi-?fi/i.test(link.name);
                  const color = isWiFi ? "#20d68e" : "#16b7d0";
                  return (
                    <g key={link.interfaceIndex} className="router-chart-series">
                      <path d={trafficPath(values, maximum, true)} fill={`url(#router-fill-${isWiFi ? 1 : 0})`} />
                      <path d={trafficPath(values, maximum)} stroke={color} />
                    </g>
                  );
                })}
              </svg>
            </div>
            <div className="router-chart-legend">
              {links.map((link) => (
                <span key={link.interfaceIndex}>
                  <i className={/wi-?fi/i.test(link.name) ? "wifi-dot" : "ethernet-dot"} />{link.name} download
                </span>
              ))}
              <span>↑ {dashboardSpeed(systemUploadSpeed)} upload total</span>
              <span>Last 60 seconds</span>
            </div>
          </article>
        </div>

        <div className="router-adapter-grid" id="networks">
          {links.map((link, index) => {
            const traffic = systemTraffic.adapters.find((adapter) => adapter.interfaceIndex === link.interfaceIndex);
            const down = traffic?.downRateBps ?? 0;
            const up = traffic?.upRateBps ?? 0;
            const max = Math.max(1, ...systemTraffic.adapters.map((adapter) => adapter.downRateBps));
            const connected = (routerSnapshot.localRouter.networks ?? []).some((network) => network.interfaceIndex === link.interfaceIndex);
            const routerLoad = routerSnapshot.localRouter.adapterLoads?.find((load) => load.interfaceIndex === link.interfaceIndex);
            const color = /wi-?fi/i.test(link.name) ? "wifi" : "ethernet";
            return (
              <article className={`router-adapter-card ${color}`} key={link.interfaceIndex}>
                <div className="router-adapter-heading">
                  <span className="router-adapter-icon"><Icon name={/wi-?fi/i.test(link.name) ? "wifi" : "ethernet"} size={22} /></span>
                  <strong>{link.name}</strong>
                  <span className={`router-address-badge ${color}`}><b>IPv4</b>{link.address}</span>
                </div>
                <div className="router-adapter-details">
                  <div>
                    <span>Live download</span>
                    <strong>{dashboardSpeed(down)}</strong>
                    <small>↑ {dashboardSpeed(up)} upload</small>
                  </div>
                  <span className={`router-link-state ${connected ? "connected" : ""}`}>
                    <i />{connected ? "Router ready" : "Connected"}
                  </span>
                </div>
                {routerSnapshot.localRouter.active && routerLoad && (
                  <p className="router-flow-load">
                    Router egress: {routerLoad.activeFlows} flows · {dashboardSpeed(routerLoad.bytesPerSecond)}
                  </p>
                )}
                <div className="router-adapter-track">
                  <span style={{ width: `${Math.min(100, (100 * down) / max)}%` }} />
                </div>
                {routerSnapshot.localRouter.platform !== "linux" && <div className="router-rate-cap">
                  <label htmlFor={`rate-cap-${link.interfaceIndex}`}>Router cap (Mbps, upload + download)</label>
                  <input
                    id={`rate-cap-${link.interfaceIndex}`}
                    min="0"
                    max="1000000"
                    onChange={(event) => setRateCapDrafts((current) => ({
                      ...current,
                      [link.interfaceIndex]: event.target.value,
                    }))}
                    placeholder="0 = unlimited"
                    step="0.1"
                    type="number"
                    value={rateCapDrafts[link.interfaceIndex] ?? (
                      (routerSnapshot.localRouter.adapterRateCaps?.[link.interfaceIndex] ?? 0) / 125_000 || ""
                    )}
                  />
                  <button
                    className="quiet-button"
                    disabled={!routerSnapshot.localRouter.available}
                    onClick={() => void saveAdapterRateCap(link.interfaceIndex)}
                    type="button"
                  >
                    Apply
                  </button>
                </div>}
              </article>
            );
          })}
          {links.length === 0 && <p className="router-empty">No active IPv4 adapters detected.</p>}
        </div>
        <p className="router-limitation">
          {systemTraffic.supported && routerSnapshot.localRouter.platform === "linux"
            ? "Speeds include all apps and show actual traffic per adapter. The Linux router routes IPv4 flows over physical adapters; system-wide routing requires root or CAP_NET_ADMIN plus CAP_NET_RAW."
            : systemTraffic.supported && routerSnapshot.localRouter.available
              ? "Speeds include all apps and show actual traffic per adapter. Splixo routes separate connections across links; one connection is never split. Each router cap is shared by upload and download on that adapter and only limits traffic routed through Wintun."
            : systemTraffic.supported
              ? "Speeds include all apps and show actual traffic per adapter. Multi-adapter downloads and torrents can use separate connections across selected links; the system-wide Wintun router is Windows-only."
              : "System-wide adapter meters are unavailable on this platform."}
        </p>
        {systemTraffic.networkBindingNote && (
          <p className="router-warning" role="status">{systemTraffic.networkBindingNote}</p>
        )}
        {links.length < 2 && (
          <p className="notice" role="status">
            {routerSnapshot.localRouter.platform === "windows"
              ? links.length === 0
                ? "Connect one active IPv4 adapter to start the Master Router. Additional adapters are added automatically for new connections."
                : "The Master Router can run on this adapter now; additional adapters are added automatically for new connections when they connect."
              : "Splixo needs at least one active IPv4 adapter to start routing. Connect a second adapter to distribute new connections across links."}
          </p>
        )}
      </section>

      <details className="advanced-tools" id="network-diagnostics">
        <summary>Network / Diagnostics <span>Connectivity and firewall assistance</span></summary>
        <div className="advanced-tools-body">
          <section aria-label="Windows Firewall assistance" className="browser-integration-card">
            <div className="browser-integration-heading">
              <div>
                <h2>Windows Firewall</h2>
                <p>Adds inbound and outbound allow rules scoped to this Splixo app. Administrator approval may be requested.</p>
              </div>
            </div>
            <div className="firewall-setup-controls">
              <button
                className="primary-button"
                disabled={routerSnapshot.localRouter.platform !== "windows" || firewallSetupBusy}
                onClick={() => void allowInWindowsFirewall()}
                type="button"
              >
                {firewallSetupBusy ? "Requesting..." : "Allow in Windows Firewall"}
              </button>
              {firewallSetupStatus && <span aria-live="polite" role="status">{firewallSetupStatus}</span>}
            </div>
          </section>
        </div>
      </details>

      <details className="advanced-tools" id="browser-integration">
        <summary>Browser Integration <span>Brave, Chrome, and Edge download capture</span></summary>
        <div className="advanced-tools-body">
          <section aria-label="Browser integration setup" className="browser-integration-card">
            <div className="browser-integration-heading">
              <div>
                <h2>Automatic browser downloads</h2>
                <p>Load Splixo's unpacked extension, then register its ID for the current Windows user.</p>
              </div>
              <span
                aria-live="polite"
                className={`browser-integration-status ${browserIntegration.connected ? "connected" : browserIntegration.registered ? "waiting" : ""}`}
              >
                {browserIntegration.connected ? "CONNECTED" : browserIntegration.registered ? "WAITING FOR EXTENSION" : browserIntegration.supported ? "NOT REGISTERED" : "WINDOWS ONLY"}
              </span>
            </div>
            <label className="browser-extension-path">
              <span>Extension folder — load this folder unpacked</span>
              <code>{browserIntegration.extensionPath || "Extension folder path unavailable"}</code>
            </label>
            <div className="browser-registration-controls">
              <label>
                <span>Brave / Chrome / Edge Extension ID</span>
                <input
                  aria-label="Browser extension ID"
                  autoComplete="off"
                  disabled={!browserIntegration.supported || browserRegistrationBusy}
                  maxLength={32}
                  onChange={(event) => setBrowserExtensionIDDraft(event.target.value.trim().toLowerCase())}
                  pattern="[a-p]{32}"
                  placeholder="32-character ID from brave://extensions"
                  spellCheck={false}
                  value={browserExtensionIDDraft}
                />
              </label>
              <button
                className="primary-button"
                disabled={!browserIntegration.supported || browserRegistrationBusy || !/^[a-p]{32}$/.test(browserExtensionIDDraft)}
                onClick={() => void registerBrowserExtension()}
                type="button"
              >
                {browserRegistrationBusy ? "Registering..." : "Register Brave/Chrome Extension ID"}
              </button>
            </div>
            {browserRegistrationError && <p className="browser-integration-error" role="alert">{browserRegistrationError}</p>}
            {!browserIntegration.connected && browserIntegration.registered && (
              <p className="browser-integration-note">The host is registered. Brave must have the unpacked extension enabled; status updates when it checks in.</p>
            )}
            {browserIntegration.supported && (
              <p className="browser-integration-note">Registration is per-user and does not require Administrator privileges. Splixo registers the native host with Brave, Chrome, and Edge.</p>
            )}
          </section>
        </div>
      </details>

      <details className="advanced-tools">
        <summary>Advanced tools <span>Proxy setup and app launch</span></summary>
        <div className="advanced-tools-body">
      <section className={`local-proxy-card ${localProxy.running ? "is-enabled" : ""}`}>
        <div className="system-mode-icon"><Icon name="link" size={18} /></div>
        <div className="local-proxy-copy">
          <div className="system-mode-title">
            <h2>Local Multi-Adapter Proxy</h2>
            <span className="optional-tag">{localProxy.running ? "RUNNING" : "LOCAL TCP"}</span>
          </div>
          <p>Balances new TCP connections across selected adapters. Configure an app to use either proxy; this is not a full tunnel and does not proxy UDP.</p>
          <div className="proxy-addresses">
            <div className="proxy-address">
              <span>SOCKS5</span><code>{localProxy.socksAddress || "127.0.0.1:1080"}</code>
              <button className="quiet-button" onClick={() => void copyProxyAddress(localProxy.socksAddress || "127.0.0.1:1080")} type="button">Copy</button>
            </div>
            <div className="proxy-address">
              <span>HTTP</span><code>{localProxy.httpAddress || "127.0.0.1:8080"}</code>
              <button className="quiet-button" onClick={() => void copyProxyAddress(localProxy.httpAddress || "127.0.0.1:8080")} type="button">Copy</button>
            </div>
          </div>
          <div className="windows-proxy-control">
            <div>
              <strong>Windows user proxy</strong>
              <span>
                {systemProxy.supported
                  ? `Admin ${systemProxy.elevated ? "elevated" : "not elevated"} · admin rights are not required for this toggle`
                  : "Available on Windows only"}
              </span>
            </div>
            <button
              aria-checked={systemProxy.enabled || systemProxy.managed}
              aria-label="Windows user proxy"
              className={`switch-button ${systemProxy.enabled || systemProxy.managed ? "checked" : ""}`}
              disabled={proxyBusy || !systemProxy.supported || (!(systemProxy.enabled || systemProxy.managed) && selectedNetworks.length < 2)}
              onClick={() => void toggleWindowsProxy()}
              role="switch"
              type="button"
            >
              <span />
            </button>
          </div>
          <p className="proxy-scope-note">
            Applies to apps that honor Windows proxy settings. Splixo does not install a packet-divert driver or transparently hook game sockets; direct per-app interception is not supported.
          </p>
          {systemProxy.lastError && <p className="proxy-error">{systemProxy.lastError}</p>}
          {localProxy.running && localProxy.adapters.length > 0 && (
            <div className="proxy-adapter-health">
              {localProxy.adapters.map((adapter) => (
                <span key={adapter.interfaceIndex} className={adapter.healthy ? "healthy" : "degraded"}>
                  {adapter.name}: {adapter.healthy ? "ready" : "retrying"} · {adapter.activeConnections} connections · {adapter.failures} errors
                </span>
              ))}
            </div>
          )}
          {localProxy.running && localProxy.adapters.length < 2 && (
            <p className="proxy-scope-note">
              Only one active adapter is available; the proxy can continue over it, but bandwidth is not being combined.
            </p>
          )}
        </div>
        <span className={`system-mode-state ${localProxy.running ? "on" : ""}`}>{localProxy.running ? "ON" : "OFF"}</span>
        <button
          aria-checked={localProxy.running}
          aria-label="Local multi-adapter proxy"
          className={`switch-button ${localProxy.running ? "checked" : ""}`}
          disabled={proxyBusy || (!localProxy.running && selectedNetworks.length < 2)}
          onClick={() => void toggleLocalProxy()}
          role="switch"
          type="button"
        >
          <span />
        </button>
      </section>

      <section className="proxy-launch-card">
        <div className="system-mode-icon"><Icon name="play" size={17} /></div>
        <div className="proxy-launch-content">
          <div className="system-mode-title">
            <h2>Launch App via Proxy</h2>
            <span className="optional-tag">{localProxy.running ? "READY" : "START PROXY FIRST"}</span>
          </div>
          <p>
          Launches a custom app with HTTP_PROXY, HTTPS_PROXY, and ALL_PROXY pointed at Splixo.
          Steam launches through the system-wide local router without proxy environment variables.
          </p>
          <div className="proxy-launch-controls">
            <input
              aria-label="Target executable path"
              disabled={!routerSnapshot.localRouter.active || proxyBusy || proxyLaunchBusy}
              onChange={(event) => setProxyLaunchTarget(event.target.value)}
              placeholder="C:\\Path\\to\\app.exe"
              value={proxyLaunchTarget}
            />
            <button
              className="quiet-button"
              disabled={!localProxy.running || proxyBusy || proxyLaunchBusy || !proxyLaunchTarget.trim()}
              onClick={() => void launchAppViaProxy()}
              type="button"
            >
              {proxyLaunchBusy ? "Launching..." : "Launch App via Proxy"}
            </button>
            <button
              className="primary-button"
              disabled={!localProxy.running || proxyBusy || proxyLaunchBusy}
              onClick={() => void launchAppViaProxy("steam")}
              type="button"
            >
              Launch Steam
            </button>
          </div>
        </div>
      </section>
        </div>
      </details>
      </div>

      <section className="page-heading tab-downloads-heading">
        <div>
          <p className="eyebrow">SPLIXO · MULTI-ADAPTER TRANSFERS</p>
          <h1>Downloads</h1>
          <p className="subheading">Queue direct HTTP(S) downloads on one adapter, or select two or more to combine links.</p>
        </div>
      </section>
      {(systemTraffic.networkBindingNote || (notice && !addDialog)) && (
        <div className="downloads-panel downloads-entry-panel">
          {systemTraffic.networkBindingNote && <p className="notice" role="status">{systemTraffic.networkBindingNote}</p>}
          {notice && !addDialog && <p className="notice" role="status">{notice}</p>}
        </div>
      )}

      <section className="page-heading tab-torrents-heading">
        <div>
          <p className="eyebrow">SPLIXO · PEER-TO-PEER</p>
          <h1>Torrents</h1>
          <p className="subheading">Use one or more selected adapters; multiple adapters distribute separate peer connections.</p>
        </div>
      </section>
      <div className="torrents-panel">
      <section className="torrent-download-card" aria-label="Torrent downloads">
        <div className="system-mode-title">
          <h2>Torrent queue</h2>
          <span className="optional-tag">{activeTorrentCount} ACTIVE</span>
        </div>
        <p>Manage peer downloads across selected adapters. Splixo does not seed or upload torrent content.</p>
        <div className="transfer-summary-grid">
          <div><small>QUEUE DOWNLOAD</small><strong>{speed(torrentDownloadSpeed)}</strong></div>
          <div><small>QUEUE UPLOAD</small><strong>{speed(torrentUploadSpeed)}</strong></div>
          <div><small>DOWNLOADED</small><strong>{fileSize(totalTorrentDownloaded)}</strong></div>
          <div><small>TOTAL SYSTEM ↓</small><strong>{speed(systemDownloadSpeed)}</strong></div>
          <div><small>TOTAL SYSTEM ↑</small><strong>{speed(systemUploadSpeed)}</strong></div>
        </div>
        {notice && !addDialog && <p className="notice" role="status">{notice}</p>}
        <div
          aria-label="Torrent transfers. Click a row to select it; use Ctrl or Cmd+click or Shift+click to select multiple. Use Up and Down to navigate, Shift+Up or Down to extend selection, Ctrl or Cmd+A to select all visible rows, and Delete to open remove options."
          className="transfer-table-wrap"
          onKeyDown={(event) => handleTransferListKeyDown("torrents", event)}
          role="group"
          tabIndex={0}
        >
          <table className="transfer-table torrent-table">
            <thead><tr>
              {tableHeading("Name", "name", "torrent-name")}
              {tableHeading("Size", "size", "torrent-size")}
              {tableHeading("Status", "state", "torrent-state")}
              {tableHeading("Progress", "progress", "torrent-progress")}
              {tableHeading("Down speed", "speed", "torrent-download-speed")}
              {tableHeading("Up speed", "upload", "torrent-upload-speed")}
              {tableHeading("ETA", "eta", "torrent-eta")}
              {tableHeading("Connections", "connections", "torrent-peers")}
              {tableHeading("Added", "added", "torrent-added")}
            </tr></thead>
            <tbody>
              {sortedTorrentTasks.map((task) => {
                return (
                  <tr
                    aria-selected={selectedTorrentIds.has(task.id)}
                    className={selectedTorrentIds.has(task.id) ? "selected" : ""}
                    data-transfer-id={task.id}
                    key={task.id}
                    onClick={(event) => selectTransferRow("torrents", task.id, event)}
                    onContextMenu={(event) => showTransferContextMenu(event, "torrents", task.id)}
                    onDoubleClick={(event) => openTransferProperties("torrents", task.id, event)}
                  >
                    <td>
                      <button className="transfer-name" type="button">{task.name || "Fetching metadata"}</button>
                      {task.error && <small className="download-error">{task.error}</small>}
                    </td>
                    <td>{fileSize(task.size)}</td>
                    <td><span className={`transfer-state ${task.state}`}>{task.state}</span></td>
                    <td>
                      <div className="transfer-progress">
                        <div className="progress-track"><span style={{ width: `${boundedPercent(task.progress)}%` }} /></div>
                        <small>{boundedPercent(task.progress).toFixed(1)}% · {fileSize(task.downloaded)}</small>
                      </div>
                    </td>
                    <td>{speed(task.speedBps)}</td>
                    <td>{speed(task.uploadSpeedBps)}</td>
                    <td>{estimatedTime(task.size, task.downloaded, task.speedBps)}</td>
                    <td>{task.peers}</td>
                    <td>{addedTime(task.addedAt)}</td>
                  </tr>
                );
              })}
              {sortedTorrentTasks.length === 0 && <tr><td className="transfer-empty" colSpan={9}>No torrents match this view.</td></tr>}
            </tbody>
          </table>
        </div>
        {selectedTorrent && (
          <div className="transfer-details">
            <div><span>DOWNLOADED</span><strong>{fileSize(selectedTorrent.downloaded)} / {fileSize(selectedTorrent.size)}</strong></div>
            <div><span>NETWORKS</span><strong>{selectedTorrent.networks.join(", ") || "Not connected"}</strong></div>
            <div className="transfer-location"><span>SAVE LOCATION</span><strong title={selectedTorrent.location}>{selectedTorrent.location}</strong></div>
            <div className="torrent-piece-section">
              <span>PIECE AVAILABILITY</span>
              <div className="progress-track"><span style={{ width: `${selectedTorrent.piecesTotal ? 100 * selectedTorrent.piecesComplete / selectedTorrent.piecesTotal : 0}%` }} /></div>
              <small>{selectedTorrent.piecesComplete} / {selectedTorrent.piecesTotal} pieces complete</small>
            </div>
            <details className="torrent-inspector">
              <summary>Files, peers &amp; trackers</summary>
              <div className="torrent-inspector-grid">
                <section>
                  <h3>Files</h3>
                  {selectedTorrent.files.length === 0 ? <p>Waiting for torrent metadata.</p> : selectedTorrent.files.map((file) => (
                    <label className="torrent-file-row" key={file.index}>
                      <input
                        type="checkbox"
                        checked={file.downloading}
                        onChange={(event) => void api<{ success: boolean }>("/api/torrents/selection", {
                          method: "POST",
                          headers: { "Content-Type": "application/json" },
                          body: JSON.stringify({ id: selectedTorrent.id, indices: [file.index], downloading: event.target.checked }),
                        }).catch((error) => setNotice(error instanceof Error ? error.message : "Could not change torrent file selection."))}
                      />
                      <span title={file.path}>{file.path}</span>
                      <small>{fileSize(file.size)}</small>
                    </label>
                  ))}
                  <button className="quiet-button" onClick={() => void api<{ success: boolean }>("/api/torrents/selection", {
                    method: "POST",
                    headers: { "Content-Type": "application/json" },
                    body: JSON.stringify({ id: selectedTorrent.id, sequential: true }),
                  }).catch((error) => setNotice(error instanceof Error ? error.message : "Could not enable sequential download."))} type="button">Sequential mode</button>
                </section>
                <section>
                  <h3>Peers</h3>
                  {selectedTorrent.peerAddresses.length === 0 ? <p>No known peers yet.</p> : selectedTorrent.peerAddresses.slice(0, 30).map((peer) => <small className="torrent-stat-line" key={peer}>{peer}</small>)}
                </section>
                <section>
                  <h3>Trackers</h3>
                  {selectedTorrent.trackers.length === 0 ? <p>No trackers listed.</p> : selectedTorrent.trackers.map((tracker) => <small className="torrent-stat-line" key={tracker}>{tracker}</small>)}
                </section>
              </div>
            </details>
          </div>
        )}
      </section>
      </div>

      <div className="downloads-panel downloads-queue-panel">
      <section className="speed-card" aria-label="Splixo managed transfer speed">
        <div className="speed-summary">
          <div className="link-speeds">
            {links.map((link) => (
              <div className={`link-speed ${!link.enabled ? "muted" : ""}`} key={link.interfaceIndex}>
                <span className="link-indicator" style={{ backgroundColor: link.color }} />
                <div>
                  <span className="link-label">{link.name.toUpperCase()}</span>
                  <strong>
                    {link.enabled
                      ? speed(adapterSpeed(link.interfaceIndex))
                      : "Disabled"}
                  </strong>
                </div>
              </div>
            ))}
          </div>
          <div className="total-speed">
            <span className="eyebrow">SPLIXO-MANAGED TRANSFER SPEED</span>
            <strong>{speed(totalSpeed)}</strong>
            <span className="speedup-pill">Ranged downloads and proxy traffic only</span>
          </div>
        </div>
        <div className="chart-wrap">
          <div className="chart-heading"><span>SPLIXO-MANAGED ADAPTER TRAFFIC</span><span>{localProxy.running ? "PROXY + DOWNLOAD" : download?.state.toUpperCase() ?? "IDLE"}</span></div>
          <div className="chart live-chart">
            {links.map((link) => {
              const networkSpeed = adapterSpeed(link.interfaceIndex);
              const width = totalSpeed > 0 ? (100 * networkSpeed) / totalSpeed : 0;
              return (
                <div className="live-bar-row" key={link.interfaceIndex}>
                  <span>{link.name}</span>
                  <div className="live-bar-track">
                    <span style={{ width: `${width}%`, backgroundColor: link.color }} />
                  </div>
                  <strong>{speed(networkSpeed)}</strong>
                </div>
              );
            })}
          </div>
          <div className="chart-time"><span>Does not include unrelated system traffic</span><span>live</span></div>
        </div>
      </section>

      <section className="adapter-usage-card" aria-label="Applications using network adapters">
        <div className="adapter-usage-heading">
          <div>
            <p className="eyebrow">LIVE NETWORK USAGE</p>
            <h2>Apps using Ethernet &amp; Wi-Fi</h2>
          </div>
          <div className="adapter-usage-total">
            <span>Current TCP traffic</span>
            <strong>
              {speed((systemTraffic.processes ?? []).reduce(
                (total, process) => total + process.downRateBps + process.upRateBps,
                0,
              ))}
            </strong>
            <small>Per app and adapter</small>
          </div>
        </div>
        {!systemTraffic.processTrafficSupported ? (
          <p className="adapter-usage-note">
            {systemTraffic.processTrafficNote || "Per-app traffic details are unavailable on this system."}
          </p>
        ) : (systemTraffic.processes ?? []).length === 0 ? (
          <p className="adapter-usage-note">Waiting for active TCP traffic on Ethernet or Wi-Fi.</p>
        ) : (
          <div className="adapter-usage-list">
            {(systemTraffic.processes ?? []).map((process) => {
              const isWiFi = /wi-?fi/i.test(process.interfaceName);
              return (
                <article className="adapter-usage-row" key={`${process.processId}-${process.interfaceIndex}`}>
                  <i className={`adapter-usage-indicator ${isWiFi ? "wifi" : "ethernet"}`} />
                  <div className="adapter-usage-name">
                    <strong>{process.name}</strong>
                    <small>{process.interfaceName} · PID {process.processId} · {process.connections} TCP connections</small>
                  </div>
                  <span className="adapter-usage-speed">
                    ↓ {speed(process.downRateBps)} · ↑ {speed(process.upRateBps)}
                  </span>
                </article>
              );
            })}
          </div>
        )}
        {systemTraffic.processTrafficSupported && (
          <p className="adapter-usage-note">
            {systemTraffic.processTrafficNote || "Rates are sampled once per second; UDP traffic is included in adapter totals but cannot be attributed per app."}
          </p>
        )}
      </section>

      <section className="download-card" aria-label="Current download">
        <div className="download-top">
          <div className="file-icon"><span>FILE</span></div>
          <div className="file-info">
            <div className="file-title-row">
              <h2>{download?.name ?? "No download running"}</h2>
              {download && <span className="sample-tag">{download.state.toUpperCase()}</span>}
            </div>
            <p>
              <strong>{fileSize(download?.downloaded ?? 0)}</strong> of {fileSize(download?.size ?? 0)}
              <span className="separator"> · </span>
              {download ? `${boundedPercent(download.progress).toFixed(1)}%` : "Paste a link to start"}
              {download?.error && <span className="download-error"> · {download.error}</span>}
            </p>
          </div>
          <div className="download-actions">
            {download?.state === "downloading" && (
              <button className="quiet-button danger" onClick={() => void cancelDownload()}>Pause</button>
            )}
            <span className="save-location" title={download?.location || downloadLocation}>
              Saves to {download?.location || downloadLocation || "default location"}
            </span>
          </div>
        </div>

        <div className="chunk-section">
          <div className="chunk-caption">
            <span>RANGE DOWNLOAD</span>
            <span>{download ? `${fileSize(download.size)} total` : "Ready"}</span>
            <small>Parallel byte ranges are pinned to each selected adapter</small>
          </div>
          <div
            className="progress-track overall-progress"
            role="progressbar"
            aria-valuenow={boundedPercent(download?.progress ?? 0)}
            aria-valuemin={0}
            aria-valuemax={100}
            aria-label="Download progress"
          >
              <span style={{ width: `${boundedPercent(download?.progress ?? 0)}%` }} />
          </div>
        </div>

        <div className="network-table" id="download-networks">
          <div className="network-table-head">
            <span>NETWORK</span><span>SHARE</span><span>PROGRESS</span><span>SPEED</span><span>DOWNLOADED</span>
          </div>
          {links.map((link) => {
            const network = download?.networks.find((item) => item.interfaceIndex === link.interfaceIndex);
            const progress = download?.size ? ((network?.downloaded ?? 0) / download.size) * 100 : 0;
            return (
              <div className={`network-row ${!link.enabled ? "disabled" : ""}`} key={link.interfaceIndex}>
                <div className="network-name">
                  <i className="legend-dot" style={{ backgroundColor: link.color }} />
                  <label className="toggle">
                    <input
                      type="checkbox"
                      checked={link.enabled}
                      disabled={activeDownloadCount > 0 || isTorrentDownloading || proxyBusy}
                      onChange={(event) => void updateAdapterEnabled(link.interfaceIndex, event.target.checked)}
                      aria-label={`Use ${link.name}`}
                    />
                    <span />
                  </label>
                  <strong>{link.name}</strong>
                  <small>{link.address}</small>
                </div>
                <div className="share-cell">{link.enabled ? "4 workers" : "Off"}</div>
                <div className="progress-cell"><div className="progress-track"><span style={{ width: `${progress}%`, backgroundColor: link.color }} /></div></div>
                <div className="rate-cell">{link.enabled ? speed(adapterDownloadSpeed(link.interfaceIndex)) : "—"}</div>
                <div className="downloaded-cell">{fileSize(network?.downloaded ?? 0)}</div>
              </div>
            );
          })}
        </div>
      </section>

        <section className="transfer-queue" aria-label="Download queue">
          <div className="transfer-queue-heading">
            <div><p className="eyebrow">DOWNLOAD MANAGER</p><h2>All downloads</h2></div>
            <span>{activeDownloadCount} active · {downloadTasks.length} total</span>
          </div>
          <div className="transfer-summary-grid">
            <div><small>QUEUE SPEED</small><strong>{speed(downloadTasks.reduce((total, task) => total + task.speedBps, 0))}</strong></div>
            <div><small>DOWNLOADED</small><strong>{fileSize(totalDownloadReceived)}</strong></div>
            <div><small>TOTAL SYSTEM ↓</small><strong>{speed(systemDownloadSpeed)}</strong></div>
            <div><small>TOTAL SYSTEM ↑</small><strong>{speed(systemUploadSpeed)}</strong></div>
          </div>
          <div
            aria-label="Download transfers. Click a row to select it; use Ctrl or Cmd+click or Shift+click to select multiple. Use Up and Down to navigate, Shift+Up or Down to extend selection, Ctrl or Cmd+A to select all visible rows, and Delete to open remove options."
            className="transfer-table-wrap"
            onKeyDown={(event) => handleTransferListKeyDown("downloads", event)}
            role="group"
            tabIndex={0}
          >
            <table className="transfer-table download-table">
              <thead><tr>
                {tableHeading("File name", "name", "download-name")}
                {tableHeading("Size", "size", "download-size")}
                {tableHeading("Status", "state", "download-state")}
                {tableHeading("Progress", "progress", "download-progress")}
                {tableHeading("Transfer rate", "speed", "download-speed")}
                {tableHeading("Time left", "eta", "download-eta")}
                {tableHeading("Connections", "connections", "download-connections")}
                {tableHeading("Added", "added", "download-added")}
              </tr></thead>
              <tbody>
                {sortedDownloadTasks.map((task) => {
                  return (
                    <tr
                      aria-selected={selectedDownloadIds.has(task.id)}
                      className={selectedDownloadIds.has(task.id) ? "selected" : ""}
                      data-transfer-id={task.id}
                      key={task.id}
                      onClick={(event) => selectTransferRow("downloads", task.id, event)}
                      onContextMenu={(event) => showTransferContextMenu(event, "downloads", task.id)}
                      onDoubleClick={(event) => openTransferProperties("downloads", task.id, event)}
                    >
                      <td>
                        <button className="transfer-name" title={task.name || "Unnamed download"} type="button">
                          {task.name || "Unnamed download"}
                        </button>
                        {task.error && <small className="download-error">{task.error}</small>}
                        <div className="transfer-row-actions">
                          {["paused", "failed"].includes(task.state) && (
                            <button className="quiet-button" onClick={(event) => { event.stopPropagation(); setRefreshAddressDialog({ id: task.id, name: task.name, url: task.source }); }} type="button">Update URL</button>
                          )}
                          {task.autoRetry && <small className="auto-retry-indicator">Auto-retrying when online</small>}
                        </div>
                      </td>
                      <td>{fileSize(task.size)}</td>
                      <td><span className={`transfer-state ${task.state}`}>{task.state === "verifying" ? "Verifying" : task.state}</span></td>
                      <td>
                        <div className="transfer-progress">
                          {task.state === "verifying" ? (
                            <>
                              <div className="progress-track"><span style={{ width: `${boundedPercent(task.verificationProgress ?? 0)}%` }} /></div>
                              <small>{task.verificationStatus ?? "Verifying existing data"}… {boundedPercent(task.verificationProgress ?? 0).toFixed(0)}% · {fileSize(task.verificationDone ?? 0)} / {fileSize(task.verificationTotal ?? 0)}</small>
                            </>
                          ) : (
                            <>
                              <div className="progress-track"><span style={{ width: `${boundedPercent(task.progress)}%` }} /></div>
                              <small>{boundedPercent(task.progress).toFixed(1)}% · {fileSize(task.downloaded)}</small>
                            </>
                          )}
                        </div>
                      </td>
                      <td>{speed(task.speedBps)}</td>
                      <td>{estimatedTime(task.size, task.downloaded, task.speedBps)}</td>
                      <td>{task.networks.length}</td>
                      <td>{addedTime(task.addedAt)}</td>
                    </tr>
                  );
                })}
                {sortedDownloadTasks.length === 0 && <tr><td className="transfer-empty" colSpan={8}>No transfers match this category.</td></tr>}
              </tbody>
            </table>
          </div>
          {selectedDownload && (
            <div className="transfer-details">
              <div><span>DOWNLOADED</span><strong>{fileSize(selectedDownload.downloaded)} / {fileSize(selectedDownload.size)}</strong></div>
              <div><span>NETWORKS</span><strong>{selectedDownload.networks.map((network) => network.name).join(", ") || "Not connected"}</strong></div>
              <div className="transfer-location"><span>SAVE LOCATION</span><strong title={selectedDownload.location}>{selectedDownload.location}</strong></div>
            </div>
          )}
        </section>
      </div>

      <footer className="app-footer">
        <span>Downloads combine active adapters only when the server supports HTTP byte ranges.</span>
        <span>The local router distributes separate IPv4 flows, not a single Steam connection; IPv6 traffic is not routed through it.</span>
        <span>Splixo · Owned by A2L · Made by A2L</span>
      </footer>
      {contextMenu && (
        <div
          className="desktop-context-menu"
          onClick={(event) => event.stopPropagation()}
          role="menu"
          style={{ left: contextMenu.x, top: contextMenu.y }}
        >
          {(() => {
            const task = contextMenu.kind === "downloads"
              ? downloadTasks.find((item) => item.id === contextMenu.id)
              : torrentTasks.find((item) => item.id === contextMenu.id);
            if (!task) return null;
            const active = ["downloading", "metadata", "cancelling", "resuming"].includes(task.state);
            const contextTasks = contextMenu.kind === "downloads" ? downloadTasks : torrentTasks;
            const moveDisabled = contextMenu.ids.some((id) => {
              const selectedTask = contextTasks.find((item) => item.id === id);
              return selectedTask !== undefined && ["cancelling", "moving", "resuming"].includes(selectedTask.state);
            });
            return [
              ["Open File", "open", contextMenu.kind === "downloads" ? task.state !== "completed" : task.downloaded === 0],
              ["Open Containing Folder", "folder", false],
              ["Resume", "resume", !task.canResume],
              ["Pause", "pause", !active],
              ["Stop", "stop", !active],
              [contextMenu.ids.length > 1 ? `Move ${contextMenu.ids.length} items...` : "Move...", "move", moveDisabled],
              ["Move Up in Queue", "move-up", true],
              ["Move Down in Queue", "move-down", true],
              ["Refresh URL", "refresh", contextMenu.kind !== "downloads" || !["paused", "failed"].includes(task.state)],
              ["Copy Link / Magnet", "copy", false],
              ["Properties", "properties", false],
              ["Remove", "remove", false],
            ].map(([label, action, disabled]) => (
              <button
                disabled={Boolean(disabled)}
                key={String(action)}
                onClick={() => void runContextAction(String(action))}
                role="menuitem"
                title={disabled && action === "open" && contextMenu.kind === "downloads" ? "Available after the download completes" : undefined}
                type="button"
              >{label}</button>
            ));
          })()}
        </div>
      )}
      <div
        aria-label="Resize transfer inspector"
        className="inspector-splitter"
        onPointerDown={startInspectorResize}
        role="separator"
      />
      <section className="desktop-inspector" style={{ height: inspectorHeight }} aria-label="Transfer inspector">
        <div className="inspector-heading">
          <strong>{activeTab === "torrents" ? selectedTorrent?.name || "Torrent inspector" : selectedDownload?.name || "Transfer inspector"}</strong>
          <div className="inspector-tabs" role="tablist" aria-label="Transfer details">
            {["General", "Segments / Chunks", "Files", "Trackers", "Peers", "Speed graph"].map((tab) => (
              <button
                aria-selected={inspectorTab === tab}
                className={inspectorTab === tab ? "active" : ""}
                key={tab}
                onClick={() => setInspectorTab(tab)}
                role="tab"
                type="button"
              >{tab}</button>
            ))}
          </div>
        </div>
        <div className="inspector-body">
          {inspectorTab === "General" && (
            <div className="inspector-general">
              <div><small>STATUS</small><strong>{activeTab === "torrents" ? selectedTorrent?.state ?? "—" : selectedDownload?.state ?? "—"}</strong></div>
              <div><small>SIZE / PROGRESS</small><strong>{activeTab === "torrents" ? `${fileSize(selectedTorrent?.downloaded ?? 0)} / ${fileSize(selectedTorrent?.size ?? 0)}` : `${fileSize(selectedDownload?.downloaded ?? 0)} / ${fileSize(selectedDownload?.size ?? 0)}`}</strong></div>
              <div><small>TRANSFER RATE</small><strong>{speed(activeTab === "torrents" ? selectedTorrent?.speedBps ?? 0 : selectedDownload?.speedBps ?? 0)}</strong></div>
              <div><small>LOCATION</small><strong title={activeTab === "torrents" ? selectedTorrent?.location : selectedDownload?.location}>{activeTab === "torrents" ? selectedTorrent?.location ?? "—" : selectedDownload?.location ?? "—"}</strong></div>
            </div>
          )}
          {inspectorTab === "Segments / Chunks" && (
            <div className="inspector-segments">
              {activeTab === "torrents" && selectedTorrent ? (
                <div className="inspector-piece-bar"><span style={{ width: `${selectedTorrent.piecesTotal ? 100 * selectedTorrent.piecesComplete / selectedTorrent.piecesTotal : 0}%` }} /><small>{selectedTorrent.piecesComplete} / {selectedTorrent.piecesTotal} pieces</small></div>
              ) : selectedDownload?.networks.length ? selectedDownload.networks.map((network) => (
                <div className="inspector-segment" key={network.interfaceIndex}>
                  <strong>{network.name}</strong><div><span style={{ width: `${selectedDownload.size ? 100 * network.downloaded / selectedDownload.size : 0}%` }} /></div>
                  <small>{fileSize(network.downloaded)} · {speed(network.speedBps)}</small>
                </div>
              )) : <p>No segment activity for this transfer.</p>}
            </div>
          )}
          {inspectorTab === "Files" && (
            <div className="inspector-list">
              {selectedTorrent?.files.length ? selectedTorrent.files.map((file) => (
                <label key={file.index}><input checked={file.downloading} onChange={(event) => void api<{ success: boolean }>("/api/torrents/selection", {
                  method: "POST",
                  headers: { "Content-Type": "application/json" },
                  body: JSON.stringify({ id: selectedTorrent.id, indices: [file.index], downloading: event.target.checked }),
                }).catch((error) => setNotice(error instanceof Error ? error.message : "Could not change torrent file selection."))} type="checkbox" /><span>{file.path}</span><small>{fileSize(file.downloaded)} / {fileSize(file.size)}</small></label>
              )) : <p>File selection is available for torrents with resolved metadata.</p>}
            </div>
          )}
          {inspectorTab === "Trackers" && (
            <div className="inspector-list">
              {selectedTorrent?.trackers.length ? selectedTorrent.trackers.map((tracker) => <div key={tracker}>{tracker}</div>) : <p>No tracker information available for the selected torrent.</p>}
            </div>
          )}
          {inspectorTab === "Peers" && (
            <div className="inspector-list">
              {selectedTorrent?.peerAddresses.length ? selectedTorrent.peerAddresses.map((peer) => <div key={peer}>{peer}</div>) : <p>No peers are currently reported for the selected torrent.</p>}
            </div>
          )}
          {inspectorTab === "Speed graph" && (
            <div className="inspector-speed-graph">
              <svg viewBox="0 0 100 100" preserveAspectRatio="none" role="img" aria-label="Download and upload speeds over the last minute">
                <path d="M0 25H100M0 50H100M0 75H100" />
                <path className="download-line" d={trafficPath(trafficHistory.map((sample) => Object.values(sample.rates).reduce((total, rate) => total + rate, 0)), Math.max(1, ...trafficHistory.flatMap((sample) => Object.values(sample.rates))))} />
                <path className="upload-line" d={trafficPath(trafficHistory.map((sample) => Object.values(sample.uploads).reduce((total, rate) => total + rate, 0)), Math.max(1, ...trafficHistory.flatMap((sample) => Object.values(sample.uploads))))} />
              </svg>
              <span><i className="download-legend" />Download {speed(systemDownloadSpeed)}</span>
              <span><i className="upload-legend" />Upload {speed(systemUploadSpeed)}</span>
            </div>
          )}
        </div>
      </section>
        </div>
      </div>
      <footer className="desktop-statusbar">
        <span>{activeDownloadCount + activeTorrentCount} active transfers</span>
        <span>DHT {desktopStatus.dhtNodes > 0 ? `${desktopStatus.dhtNodes} nodes` : "waiting"}</span>
        <span>Limits per adapter</span>
        <span>Splixo: ↓ {meterSpeed(splixoDownloadSpeed)} | ↑ {meterSpeed(splixoUploadSpeed)}</span>
        <span className="status-disk">Free {fileSize(desktopStatus.freeBytes)}</span>
      </footer>
    </main>
  );
}

export default App;
