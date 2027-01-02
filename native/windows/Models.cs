using System.ComponentModel;
using System.Globalization;
using System.IO;
using System.Runtime.CompilerServices;

namespace Splixo.Windows;

public abstract class ObservableModel : INotifyPropertyChanged
{
    public event PropertyChangedEventHandler? PropertyChanged;

    protected void OnPropertyChanged([CallerMemberName] string? propertyName = null) =>
        PropertyChanged?.Invoke(this, new PropertyChangedEventArgs(propertyName));
}

public sealed class AdapterSnapshot
{
    public int InterfaceIndex { get; set; }
    public string Name { get; set; } = "";
    public string Address { get; set; } = "";
    public long DownRateBps { get; set; }
    public long UpRateBps { get; set; }
}

public sealed class DownloadNetworkSnapshot
{
    public int InterfaceIndex { get; set; }
    public string Name { get; set; } = "";
    public string Address { get; set; } = "";
    public long Downloaded { get; set; }
    public long SpeedBps { get; set; }
}

public sealed class DownloadSnapshot
{
    public string Kind { get; set; } = "download";
    public string Id { get; set; } = "";
    public string Name { get; set; } = "";
    public string State { get; set; } = "";
    public string Source { get; set; } = "";
    public string Location { get; set; } = "";
    public long Size { get; set; }
    public long Downloaded { get; set; }
    public long SpeedBps { get; set; }
    public double Progress { get; set; }
    public bool CanResume { get; set; }
    public bool AddressRefreshRequired { get; set; }
    public bool SinglePath { get; set; }
    public string MatchReason { get; set; } = "";
    public string Error { get; set; } = "";
    public DateTimeOffset AddedAt { get; set; }
    public List<DownloadNetworkSnapshot> Networks { get; set; } = [];
    public string ProgressText => $"{Progress.ToString("0.0", CultureInfo.InvariantCulture)}%";
    public string DownloadedText => Size > 0 ? $"{FormatBytes(Downloaded)} / {FormatBytes(Size)}" : FormatBytes(Downloaded);
    public string SpeedText => FormatRate(SpeedBps);
    public string ConflictSummary => string.Join(" · ", new[]
    {
        string.Equals(Kind, "torrent", StringComparison.OrdinalIgnoreCase) ? "Torrent" : "Download",
        State,
        Size > 0 ? DownloadedText : "",
        Location
    }.Where(part => !string.IsNullOrWhiteSpace(part)));

    internal static string FormatBytes(long bytes) =>
        bytes >= 1024L * 1024 * 1024
            ? $"{bytes / 1024d / 1024d / 1024d:0.00} GB"
            : $"{bytes / 1024d / 1024d:0.0} MB";

    internal static string FormatRate(long bytesPerSecond) =>
        $"{bytesPerSecond / 1024d / 1024d:0.00} MB/s";
}

public sealed class YouTubeFormat
{
    public string FormatId { get; set; } = "";
    public string Format { get; set; } = "";
    public string Extension { get; set; } = "";
    public int Width { get; set; }
    public int Height { get; set; }
    public int FPS { get; set; }
    public string VCodec { get; set; } = "";
    public string ACodec { get; set; } = "";
    public bool HasVideo { get; set; }
    public bool HasAudio { get; set; }
    public long Filesize { get; set; }
    public long FilesizeApprox { get; set; }
    public long Bitrate { get; set; }
    public bool RequiresFFmpeg { get; set; }
    public string Note { get; set; } = "";
    public string Quality { get; set; } = "";
    public long Size => Filesize > 0 ? Filesize : FilesizeApprox;
    public string SizeText => Size > 0 ? DownloadSnapshot.FormatBytes(Size) : "unknown";
    public string FfmpegText => RequiresFFmpeg ? "needed" : "no";
    public string CodecText
    {
        get
        {
            var parts = new List<string>();
            if (!string.IsNullOrWhiteSpace(Extension))
                parts.Add(Extension.Trim().ToUpperInvariant());
            var codecs = new List<string>();
            if (HasVideo && !string.IsNullOrWhiteSpace(VCodec))
                codecs.Add(VCodec);
            if (HasAudio && !string.IsNullOrWhiteSpace(ACodec))
                codecs.Add(ACodec);
            if (codecs.Count > 0)
                parts.Add(string.Join("+", codecs));
            return string.Join(" · ", parts);
        }
    }
    public string DisplayText => ToString();
    public override string ToString()
    {
        var parts = new List<string>();
        var label = string.IsNullOrWhiteSpace(Format) ? FormatId : Format;
        if (!string.IsNullOrWhiteSpace(label))
            parts.Add(label.Trim());
        if (!string.IsNullOrWhiteSpace(Note))
            parts.Add(Note.Trim());
        if (!string.IsNullOrWhiteSpace(CodecText))
            parts.Add(CodecText);
        if (Bitrate > 0)
            parts.Add($"{Bitrate / 1000} kbps");
        parts.Add(SizeText);
        return string.Join("  ·  ", parts);
    }
}

public sealed class YouTubeProbe
{
    public string VideoId { get; set; } = "";
    public string Title { get; set; } = "";
    public string Uploader { get; set; } = "";
    public long Duration { get; set; }
    public List<YouTubeFormat> Formats { get; set; } = [];
    public string BestFormat { get; set; } = "";
    public string BestAudioOnly { get; set; } = "";
    public string Warning { get; set; } = "";
}

public sealed class YouTubeJob
{
    public string Id { get; set; } = "";
    public string Url { get; set; } = "";
    public string Title { get; set; } = "";
    public string FormatId { get; set; } = "";
    public string Format { get; set; } = "";
    public string OutputDirectory { get; set; } = "";
    public string State { get; set; } = "";
    public long BytesDownloaded { get; set; }
    public long Size { get; set; }
    public long SpeedBps { get; set; }
    public string ETA { get; set; } = "";
    public string Error { get; set; } = "";
    public string ErrorReason { get; set; } = "";
    public DateTimeOffset CreatedAt { get; set; }
    public DateTimeOffset UpdatedAt { get; set; }
}

public sealed class DownloadLocationSnapshot
{
    public string Directory { get; set; } = "";
}

public sealed class YouTubeHistoryEntry
{
    public string Source { get; set; } = "";
    public string Id { get; set; } = "";
    public string Url { get; set; } = "";
    public string Title { get; set; } = "";
    public string FormatId { get; set; } = "";
    public string Format { get; set; } = "";
    public string State { get; set; } = "";
    public long BytesDownloaded { get; set; }
    public long Size { get; set; }
    public string Error { get; set; } = "";
    public string ErrorReason { get; set; } = "";
    public DateTimeOffset CreatedAt { get; set; }
    public DateTimeOffset UpdatedAt { get; set; }
}

public sealed class TorrentFileSnapshot
{
    public int Index { get; set; }
    public string Path { get; set; } = "";
    public long Size { get; set; }
    public long Downloaded { get; set; }
    public bool Downloading { get; set; }
}

public sealed class TorrentSnapshot
{
    public string Id { get; set; } = "";
    public string Name { get; set; } = "";
    public string State { get; set; } = "";
    public string Source { get; set; } = "";
    public string Location { get; set; } = "";
    public long Size { get; set; }
    public long Downloaded { get; set; }
    public long SpeedBps { get; set; }
    public long UploadSpeedBps { get; set; }
    public double Progress { get; set; }
    public int Peers { get; set; }
    public bool CanResume { get; set; }
    public string Error { get; set; } = "";
    public DateTimeOffset AddedAt { get; set; }
    public int PiecesComplete { get; set; }
    public int PiecesTotal { get; set; }
    public List<TorrentFileSnapshot> Files { get; set; } = [];
    public List<string> Trackers { get; set; } = [];
    public List<string> PeerAddresses { get; set; } = [];
    public int DHTNodes { get; set; }
}

public sealed class RouterStatus
{
    public bool Active { get; set; }
    public bool Available { get; set; }
    public bool Elevated { get; set; }
    public string Platform { get; set; } = "";
    public string LastError { get; set; } = "";
    public int ActiveEgress { get; set; }
    public int EgressLimit { get; set; }
    public Dictionary<int, ulong> AdapterRateCaps { get; set; } = [];
}

public sealed class SystemTraffic
{
    public bool Supported { get; set; }
    public List<AdapterSnapshot> Adapters { get; set; } = [];
}

public sealed class DesktopStatus
{
    public long FreeBytes { get; set; }
    public int DHTNodes { get; set; }
}

public sealed class BrowserIntegration
{
    public bool Supported { get; set; }
    public bool Registered { get; set; }
    public bool Connected { get; set; }
    public string ExtensionID { get; set; } = "";
    public string ExtensionPath { get; set; } = "";
    public string Error { get; set; } = "";
}

public sealed class LocalProxyStatus
{
    public bool Running { get; set; }
    public string SocksAddress { get; set; } = "";
    public string HttpAddress { get; set; } = "";
}

public sealed class SystemProxyStatus
{
    public bool Supported { get; set; }
    public bool Enabled { get; set; }
    public bool Managed { get; set; }
    public string Address { get; set; } = "";
    public bool Elevated { get; set; }
    public string LastError { get; set; } = "";
    public string Notice { get; set; } = "";
}

public sealed class InterceptStatus
{
    public bool Supported { get; set; }
    public bool Enabled { get; set; }
    public bool Running { get; set; }
    public string Host { get; set; } = "";
    public int Port { get; set; }
    public string ProxyAddress { get; set; } = "";
    public string PACPath { get; set; } = "";
    public bool CAInstalled { get; set; }
    public bool CATrusted { get; set; }
    public string CACommonName { get; set; } = "";
    public string CAThumbprint { get; set; } = "";
    public List<string> BypassDomains { get; set; } = [];
    public bool RangeMedia { get; set; }
    public bool InterceptPDF { get; set; }
    public string LastError { get; set; } = "";
}

public sealed class BrowserDuplicateNotice
{
    public string Id { get; set; } = "";
    public string Name { get; set; } = "";
    public string Kind { get; set; } = "";
    public string State { get; set; } = "";
    public string Action { get; set; } = "";
}

public sealed class DuplicatePreferences
{
    public string RememberedDuplicateAction { get; set; } = "";
}

public sealed class DownloadProbeResponse
{
    public long Size { get; set; }
    public string Filename { get; set; } = "";
    public bool SupportsRange { get; set; }
    public string OutputDirectory { get; set; } = "";
}

public sealed class AdapterViewModel : ObservableModel
{
    private bool _isSelected = true;
    private string _name = "";
    private string _address = "";
    private long _downRateBps;
    private long _upRateBps;
    private double _throughputShare;

    public int InterfaceIndex { get; init; }
    public string Name
    {
        get => _name;
        private set { _name = value; OnPropertyChanged(); }
    }

    public string Address
    {
        get => _address;
        private set { _address = value; OnPropertyChanged(); }
    }

    public long DownRateBps
    {
        get => _downRateBps;
        private set { _downRateBps = value; OnPropertyChanged(); OnPropertyChanged(nameof(DownloadRate)); }
    }

    public long UpRateBps
    {
        get => _upRateBps;
        private set { _upRateBps = value; OnPropertyChanged(); OnPropertyChanged(nameof(UploadRate)); }
    }

    public string DownloadRate => DownloadSnapshot.FormatRate(DownRateBps);
    public string UploadRate => DownloadSnapshot.FormatRate(UpRateBps);
    public bool IsSelected
    {
        get => _isSelected;
        set { _isSelected = value; OnPropertyChanged(); }
    }

    public ulong RateLimitBps { get; private set; }
    public string RateLimitText => RateLimitBps == 0 ? "Unlimited" : DownloadSnapshot.FormatRate((long)RateLimitBps);
    public double ThroughputShare
    {
        get => _throughputShare;
        set
        {
            if (Math.Abs(_throughputShare - value) > 0.1)
            {
                _throughputShare = value;
                OnPropertyChanged();
            }
        }
    }

    public static AdapterViewModel FromSnapshot(AdapterSnapshot snapshot, bool selected, ulong limit) =>
        new()
        {
            InterfaceIndex = snapshot.InterfaceIndex,
            _name = snapshot.Name,
            _address = snapshot.Address,
            _downRateBps = snapshot.DownRateBps,
            _upRateBps = snapshot.UpRateBps,
            _isSelected = selected,
            RateLimitBps = limit
        };

    public void Update(AdapterSnapshot snapshot, ulong limit)
    {
        Name = snapshot.Name;
        Address = snapshot.Address;
        DownRateBps = snapshot.DownRateBps;
        UpRateBps = snapshot.UpRateBps;
        RateLimitBps = limit;
        OnPropertyChanged(nameof(RateLimitBps));
        OnPropertyChanged(nameof(RateLimitText));
    }
}

public sealed class TransferViewModel : ObservableModel
{
    public string Id { get; private set; } = "";
    public bool IsTorrent { get; private set; }
    public string Name { get; private set; } = "";
    public string State { get; private set; } = "";
    public string Source { get; private set; } = "";
    public string Location { get; private set; } = "";
    public long Size { get; private set; }
    public long Downloaded { get; private set; }
    public long SpeedBps { get; private set; }
    public long UploadSpeedBps { get; private set; }
    public double Progress { get; private set; }
    public bool CanResume { get; private set; }
    public bool AddressRefreshRequired { get; private set; }
    public bool SinglePath { get; private set; }
    public string Error { get; private set; } = "";
    public DateTimeOffset AddedAt { get; private set; }
    public int Peers { get; private set; }
    public int DHTNodes { get; private set; }
    public int PiecesComplete { get; private set; }
    public int PiecesTotal { get; private set; }
    public IReadOnlyList<DownloadNetworkSnapshot> Networks { get; private set; } = [];
    public IReadOnlyList<TorrentFileSnapshot> Files { get; private set; } = [];
    public IReadOnlyList<string> Trackers { get; private set; } = [];
    public IReadOnlyList<string> PeerAddresses { get; private set; } = [];

    public string DisplayState => IsTorrent && State == "completed" && UploadSpeedBps > 0 ? "Seeding" : State switch
    {
        "downloading" or "resuming" => "Downloading",
        "metadata" => "Connecting",
        "paused" => "Paused",
        "queued" => "Queued",
        "completed" => "Completed",
        "failed" => "Failed",
        "verifying" => "Verifying",
        "cancelling" => "Stopping",
        "cancelled" => "Stopped",
        _ => CultureInfo.InvariantCulture.TextInfo.ToTitleCase(State)
    };

    public string SizeText => FormatBytes(Size);
    public string ProgressText => $"{Progress.ToString("0.#", CultureInfo.InvariantCulture)}%";
    public string RateText => SpeedBps > 0 ? DownloadSnapshot.FormatRate(SpeedBps) : "—";
    public string UploadRateText => UploadSpeedBps > 0 ? DownloadSnapshot.FormatRate(UploadSpeedBps) : "—";
    public string TimeLeftText => DisplayState switch
    {
        "Completed" or "Seeding" => "Finished",
        "Paused" or "Queued" or "Failed" or "Stopped" => DisplayState,
        _ when SpeedBps <= 0 || Size <= Downloaded => "—",
        _ => FormatDuration(TimeSpan.FromSeconds((Size - Downloaded) / (double)SpeedBps))
    };

    public string ConnectionsText => IsTorrent
        ? $"{Peers} peers"
        : State is "downloading" or "resuming" && Networks.Count > 0
            ? $"{Networks.Count} paths"
            : "—";
    public string AddedText => AddedAt == default ? "—" : AddedAt.ToLocalTime().ToString("dd/MM/yyyy", CultureInfo.CurrentCulture);
    public double SortEtaSeconds => DisplayState is "Completed" or "Seeding" || SpeedBps <= 0 || Size <= Downloaded
        ? double.MaxValue
        : Math.Max(0, (Size - Downloaded) / (double)SpeedBps);
    public int SortConnections => IsTorrent
        ? Peers
        : State is "downloading" or "resuming" ? Networks.Count : -1;
    public string Category => GetCategory(Name);
    public string CategoryIcon => GetCategoryIcon(Name, Category, IsTorrent);
    public bool IsCompleted => DisplayState == "Completed";
    public bool IsActiveTransfer => DisplayState is "Downloading" or "Connecting" or "Verifying" or "Seeding";
    public IReadOnlyList<bool> InlineSegmentStates => BuildInlineSegmentStates(Progress, IsActiveTransfer, IsCompleted);
    public string DownloadedText => $"{FormatBytes(Downloaded)} / {FormatBytes(Size)}";
    public string Identity => $"{(IsTorrent ? "torrent" : "download")}:{Id}";

    public void Update(DownloadSnapshot snapshot)
    {
        IsTorrent = false;
        Id = snapshot.Id;
        Name = snapshot.Name;
        State = snapshot.State;
        Source = snapshot.Source;
        Location = snapshot.Location;
        Size = snapshot.Size;
        Downloaded = snapshot.Downloaded;
        SpeedBps = snapshot.SpeedBps;
        UploadSpeedBps = 0;
        Progress = snapshot.Progress;
        CanResume = snapshot.CanResume;
        AddressRefreshRequired = snapshot.AddressRefreshRequired;
        SinglePath = snapshot.SinglePath;
        Error = snapshot.Error;
        AddedAt = snapshot.AddedAt;
        Networks = snapshot.Networks ?? [];
        Files = [];
        Trackers = [];
        PeerAddresses = [];
        Peers = 0;
        DHTNodes = 0;
        PiecesComplete = 0;
        PiecesTotal = 0;
        NotifyAll();
    }

    public void Update(TorrentSnapshot snapshot)
    {
        IsTorrent = true;
        Id = snapshot.Id;
        Name = snapshot.Name;
        State = snapshot.State;
        Source = snapshot.Source;
        Location = snapshot.Location;
        Size = snapshot.Size;
        Downloaded = snapshot.Downloaded;
        SpeedBps = snapshot.SpeedBps;
        UploadSpeedBps = snapshot.UploadSpeedBps;
        Progress = snapshot.Progress;
        CanResume = snapshot.CanResume;
        AddressRefreshRequired = false;
        SinglePath = false;
        Error = snapshot.Error;
        AddedAt = snapshot.AddedAt;
        Networks = [];
        Files = snapshot.Files ?? [];
        Trackers = snapshot.Trackers ?? [];
        PeerAddresses = snapshot.PeerAddresses ?? [];
        Peers = snapshot.Peers;
        DHTNodes = snapshot.DHTNodes;
        PiecesComplete = snapshot.PiecesComplete;
        PiecesTotal = snapshot.PiecesTotal;
        NotifyAll();
    }

    public bool Matches(string filter)
    {
        var state = DisplayState;
        return filter switch
        {
            "downloads:all" => !IsTorrent,
            "downloads:downloading" => !IsTorrent && state is "Downloading" or "Verifying" or "Connecting",
            "downloads:completed" => !IsTorrent && state == "Completed",
            "downloads:failed" => !IsTorrent && state == "Failed",
            "downloads:queued" => !IsTorrent && state is "Paused" or "Queued",
            "category:Programs" => !IsTorrent && Category == "Programs",
            "category:Videos" => !IsTorrent && Category == "Videos",
            "category:Compressed" => !IsTorrent && Category == "Compressed",
            "category:Music" => !IsTorrent && Category == "Music",
            "category:Documents" => !IsTorrent && Category == "Documents",
            "torrents:all" => IsTorrent,
            "torrents:downloading" => IsTorrent && state is "Downloading" or "Connecting",
            "torrents:seeding" => IsTorrent && state == "Seeding",
            "torrents:completed" => IsTorrent && state == "Completed",
            "torrents:paused" => IsTorrent && state == "Paused",
            _ => false
        };
    }

    public bool MatchesQuery(string? query)
    {
        if (string.IsNullOrWhiteSpace(query))
            return true;

        var trimmed = query.Trim();
        return Name.Contains(trimmed, StringComparison.OrdinalIgnoreCase)
            || Source.Contains(trimmed, StringComparison.OrdinalIgnoreCase)
            || DisplayState.Contains(trimmed, StringComparison.OrdinalIgnoreCase)
            || Category.Contains(trimmed, StringComparison.OrdinalIgnoreCase);
    }

    private static string GetCategory(string name)
    {
        var extension = Path.GetExtension(name).ToLowerInvariant();
        return extension switch
        {
            ".exe" or ".msi" or ".msix" or ".appx" or ".deb" or ".rpm" or ".dmg" or ".pkg" => "Programs",
            ".mp4" or ".mkv" or ".mov" or ".avi" or ".webm" or ".mpg" or ".mpeg" => "Videos",
            ".zip" or ".7z" or ".rar" or ".gz" or ".bz2" or ".xz" or ".tar" => "Compressed",
            ".mp3" or ".flac" or ".wav" or ".aac" or ".ogg" or ".m4a" => "Music",
            ".pdf" or ".doc" or ".docx" or ".txt" or ".rtf" or ".odt" or ".xls" or ".xlsx" => "Documents",
            _ => "Other"
        };
    }

    private static string GetCategoryIcon(string name, string category, bool isTorrent)
    {
        if (isTorrent)
            return "\uE774";

        var extension = Path.GetExtension(name).ToLowerInvariant();
        if (extension is ".iso" or ".img")
            return "\uE958";

        return category switch
        {
            "Programs" => "\uE74C",
            "Videos" => "\uE714",
            "Compressed" => "\uE8B7",
            "Music" => "\uE8D6",
            "Documents" => "\uE8A5",
            _ => "\uE7C3"
        };
    }

    private static IReadOnlyList<bool> BuildInlineSegmentStates(double progress, bool isActive, bool isCompleted)
    {
        const int segmentCount = 10;
        var clamped = Math.Clamp(progress, 0d, 100d);
        var filled = isCompleted || clamped >= 99.95
            ? segmentCount
            : clamped <= 0
                ? 0
                : Math.Clamp((int)Math.Round(clamped / 10d, MidpointRounding.AwayFromZero), isActive ? 1 : 0, segmentCount);

        var states = new bool[segmentCount];
        for (var i = 0; i < filled; i++)
            states[i] = true;
        return states;
    }

    private void NotifyAll()
    {
        OnPropertyChanged(nameof(Id));
        OnPropertyChanged(nameof(IsTorrent));
        OnPropertyChanged(nameof(Name));
        OnPropertyChanged(nameof(State));
        OnPropertyChanged(nameof(Source));
        OnPropertyChanged(nameof(Location));
        OnPropertyChanged(nameof(Size));
        OnPropertyChanged(nameof(Downloaded));
        OnPropertyChanged(nameof(SpeedBps));
        OnPropertyChanged(nameof(UploadSpeedBps));
        OnPropertyChanged(nameof(Progress));
        OnPropertyChanged(nameof(CanResume));
        OnPropertyChanged(nameof(AddressRefreshRequired));
        OnPropertyChanged(nameof(Error));
        OnPropertyChanged(nameof(AddedAt));
        OnPropertyChanged(nameof(Peers));
        OnPropertyChanged(nameof(DHTNodes));
        OnPropertyChanged(nameof(PiecesComplete));
        OnPropertyChanged(nameof(PiecesTotal));
        OnPropertyChanged(nameof(Networks));
        OnPropertyChanged(nameof(Files));
        OnPropertyChanged(nameof(Trackers));
        OnPropertyChanged(nameof(PeerAddresses));
        OnPropertyChanged(nameof(DisplayState));
        OnPropertyChanged(nameof(SizeText));
        OnPropertyChanged(nameof(ProgressText));
        OnPropertyChanged(nameof(RateText));
        OnPropertyChanged(nameof(UploadRateText));
        OnPropertyChanged(nameof(TimeLeftText));
        OnPropertyChanged(nameof(ConnectionsText));
        OnPropertyChanged(nameof(AddedText));
        OnPropertyChanged(nameof(Category));
        OnPropertyChanged(nameof(CategoryIcon));
        OnPropertyChanged(nameof(IsCompleted));
        OnPropertyChanged(nameof(IsActiveTransfer));
        OnPropertyChanged(nameof(InlineSegmentStates));
        OnPropertyChanged(nameof(DownloadedText));
        OnPropertyChanged(nameof(SortEtaSeconds));
        OnPropertyChanged(nameof(SortConnections));
        OnPropertyChanged(nameof(Identity));
    }

    private static string FormatBytes(long bytes) =>
        bytes >= 1024L * 1024 * 1024
            ? $"{bytes / 1024d / 1024d / 1024d:0.##} GB"
            : bytes >= 1024L * 1024
                ? $"{bytes / 1024d / 1024d:0.#} MB"
                : $"{Math.Max(0, bytes) / 1024d:0.#} KB";

    private static string FormatDuration(TimeSpan value)
    {
        if (value.TotalDays >= 1)
            return $"{(int)value.TotalDays}d {value.Hours}h";
        if (value.TotalHours >= 1)
            return $"{(int)value.TotalHours}h {value.Minutes}m";
        if (value.TotalMinutes >= 1)
            return $"{Math.Max(1, (int)value.TotalMinutes)}m {value.Seconds:00}s";
        return $"{Math.Max(1, (int)value.TotalSeconds)}s";
    }
}

public sealed class SpeedSample
{
    public double DownloadMbps { get; init; }
    public double UploadMbps { get; init; }
}

public sealed class BrowserDuplicatePrompt
{
    public string Id { get; set; } = "";
    public string Url { get; set; } = "";
    public string Filename { get; set; } = "";
    public long Size { get; set; }
    public DateTime CreatedAt { get; set; }
    public DateTime ExpiresAt { get; set; }
    public DateTime? ClaimedAt { get; set; }
    public string Status { get; set; } = "";
    public string Action { get; set; } = "";
    public string ResolvedId { get; set; } = "";
    public string Error { get; set; } = "";
    public List<DownloadSnapshot> Duplicates { get; set; } = [];
}

public sealed class BrowserDuplicateResolution
{
    public string Id { get; set; } = "";
    public string Action { get; set; } = "";
    public string MatchId { get; set; } = "";
}
