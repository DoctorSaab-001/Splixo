using System.Collections.ObjectModel;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Threading;

namespace Splixo.Windows;

public partial class YouTubeDownloadWindow : Window
{
    private readonly SplixoApi _api;
    private readonly ObservableCollection<YouTubeFormat> _formats = [];
    private readonly ObservableCollection<YouTubeFormat> _audioFormats = [];
    private readonly ObservableCollection<string> _jobs = [];
    private readonly DispatcherTimer _debounce;
    private readonly DispatcherTimer _refreshTimer;
    private YouTubeProbe? _probe;
    private string? _currentJobId;
    private bool _suppressAutoStart;
    private bool _downloading;
    private bool _ready;

    internal YouTubeDownloadWindow(SplixoApi api) : this(api, null)
    {
    }

    internal YouTubeDownloadWindow(SplixoApi api, string? initialUrl)
    {
        _api = api;
        InitializeComponent();
        FormatList.ItemsSource = _formats;
        AudioList.ItemsSource = _audioFormats;
        JobsList.ItemsSource = _jobs;

        _debounce = new DispatcherTimer { Interval = TimeSpan.FromMilliseconds(700) };
        _debounce.Tick += (_, _) =>
        {
            _debounce.Stop();
            _ = ProbeAsync();
        };
        _refreshTimer = new DispatcherTimer { Interval = TimeSpan.FromSeconds(3) };
        _refreshTimer.Tick += (_, _) => _ = RefreshAsync();

        _ready = false;
        if (!string.IsNullOrWhiteSpace(initialUrl))
            UrlBox.Text = initialUrl;
        _ready = true;

        _ = RefreshAsync();
        _refreshTimer.Start();
        if (!string.IsNullOrWhiteSpace(UrlBox.Text))
            _ = ProbeAsync();
    }

    private void UrlBox_TextChanged(object sender, TextChangedEventArgs e)
    {
        if (!_ready) return;
        var url = UrlBox.Text?.Trim() ?? "";
        if (!IsYouTubeUrl(url))
        {
            _probe = null;
            _formats.Clear();
            _audioFormats.Clear();
            StatusText.Text = "Paste a YouTube URL (watch, youtu.be, or shorts).";
            return;
        }
        _debounce.Stop();
        _debounce.Start();
    }

    private async Task ProbeAsync()
    {
        var url = UrlBox.Text?.Trim() ?? "";
        if (!IsYouTubeUrl(url))
        {
            StatusText.Text = "Enter a YouTube URL first.";
            return;
        }
        StatusText.Text = "Probing with yt-dlp...";
        try
        {
            var probe = await _api.ProbeYouTubeAsync(url);
            _probe = probe;
            _suppressAutoStart = true;
            _formats.Clear();
            _audioFormats.Clear();
            foreach (var format in probe.Formats)
            {
                if (format.HasVideo)
                    _formats.Add(format);
                else
                    _audioFormats.Add(format);
            }
            var best = _formats.FirstOrDefault(format => format.HasVideo && format.HasAudio)
                       ?? _formats.FirstOrDefault();
            if (best is not null)
                FormatList.SelectedItem = best;
            var suffix = string.IsNullOrWhiteSpace(probe.Warning) ? "" : " " + probe.Warning;
            StatusText.Text = $"Found {probe.Formats.Count} formats for \"{probe.Title}\". Select a quality to start.{suffix}";
        }
        catch (Exception ex)
        {
            _probe = null;
            _formats.Clear();
            _audioFormats.Clear();
            StatusText.Text = "Probe failed: " + ex.Message + " Use Download Direct to try the default.";
        }
        finally
        {
            _suppressAutoStart = false;
        }
    }

    private async Task StartDownloadAsync(YouTubeFormat format)
    {
        if (_downloading)
        {
            StatusText.Text = "A download is already starting.";
            return;
        }
        var url = UrlBox.Text?.Trim() ?? "";
        if (!IsYouTubeUrl(url))
        {
            StatusText.Text = "Enter a YouTube URL first.";
            return;
        }
        _downloading = true;
        try
        {
            var location = await _api.GetDownloadLocationAsync();
            StatusText.Text = $"Starting {format.Quality} ({format.SizeText})...";
            var job = await _api.DownloadYouTubeAsync(url, format.FormatId, location.Directory);
            _currentJobId = job.Id;
            StatusText.Text = $"Queued {job.Title} ({job.Format}).";
            await RefreshAsync();
        }
        catch (Exception ex)
        {
            StatusText.Text = "Download failed: " + ex.Message;
        }
        finally
        {
            _downloading = false;
        }
    }

    private async Task DownloadDirectAsync()
    {
        if (_downloading)
        {
            StatusText.Text = "A download is already starting.";
            return;
        }
        var url = UrlBox.Text?.Trim() ?? "";
        if (!IsYouTubeUrl(url))
        {
            StatusText.Text = "Enter a YouTube URL first.";
            return;
        }
        var selector = _probe?.BestFormat;
        if (string.IsNullOrWhiteSpace(selector))
            selector = "best";
        _downloading = true;
        try
        {
            var location = await _api.GetDownloadLocationAsync();
            StatusText.Text = "Starting direct download with the best available format...";
            var job = await _api.DownloadYouTubeAsync(url, selector, location.Directory);
            _currentJobId = job.Id;
            StatusText.Text = $"Queued {job.Title} ({job.Format}).";
            await RefreshAsync();
        }
        catch (Exception ex)
        {
            StatusText.Text = "Direct download failed: " + ex.Message;
        }
        finally
        {
            _downloading = false;
        }
    }

    private async Task RefreshAsync()
    {
        try
        {
            var jobs = await _api.GetYouTubeJobsAsync();
            _jobs.Clear();
            foreach (var job in jobs)
                _jobs.Add($"{job.State}  {job.Title}  [{job.Format}]  {job.BytesDownloaded}/{job.Size}  {job.Error}");

            var history = await _api.GetYouTubeHistoryAsync();
            foreach (var entry in history.Take(30))
                _jobs.Add($"history:{entry.Source}:{entry.State}  {entry.Title}  {entry.BytesDownloaded}/{entry.Size}  {entry.ErrorReason}");

            if (!string.IsNullOrWhiteSpace(_currentJobId))
            {
                var current = jobs.FirstOrDefault(job => job.Id == _currentJobId);
                if (current is not null && current.State is "downloading" or "cancelling")
                {
                    var progress = current.Size > 0
                        ? $"{100d * current.BytesDownloaded / current.Size:0.0}%"
                        : "starting";
                    StatusText.Text = $"{current.State}  {current.Title}  {progress}  {current.BytesDownloaded}/{current.Size}  {current.ETA}";
                }
            }
        }
        catch (Exception ex)
        {
            StatusText.Text = "Refresh failed: " + ex.Message;
        }
    }

    private async Task CancelAsync()
    {
        try
        {
            string? id = _currentJobId;
            if (string.IsNullOrWhiteSpace(id))
            {
                var jobs = await _api.GetYouTubeJobsAsync();
                var active = jobs.FirstOrDefault(job =>
                    string.Equals(job.State, "downloading", StringComparison.OrdinalIgnoreCase) ||
                    string.Equals(job.State, "cancelling", StringComparison.OrdinalIgnoreCase));
                id = active?.Id;
            }
            if (string.IsNullOrWhiteSpace(id))
            {
                StatusText.Text = "No active YouTube download.";
                return;
            }
            await _api.CancelYouTubeAsync(id);
            StatusText.Text = "Cancel requested.";
            await RefreshAsync();
        }
        catch (Exception ex)
        {
            StatusText.Text = "Cancel failed: " + ex.Message;
        }
    }

    private static bool IsYouTubeUrl(string value)
    {
        if (!Uri.TryCreate(value, UriKind.Absolute, out var uri))
            return false;
        if (uri.Scheme != Uri.UriSchemeHttp && uri.Scheme != Uri.UriSchemeHttps)
            return false;
        var host = uri.Host.ToLowerInvariant();
        if (host.StartsWith("www.", StringComparison.Ordinal))
            host = host[4..];
        if (host is "m.youtube.com" or "music.youtube.com")
            host = "youtube.com";
        return host switch
        {
            "youtu.be" => uri.AbsolutePath.TrimStart('/').Length > 0,
            "youtube.com" => uri.AbsolutePath == "/watch" ||
                            uri.AbsolutePath.StartsWith("/shorts/", StringComparison.Ordinal) ||
                            uri.AbsolutePath.StartsWith("/embed/", StringComparison.Ordinal) ||
                            uri.AbsolutePath.StartsWith("/live/", StringComparison.Ordinal),
            _ => false
        };
    }

    private async void ProbeButton_Click(object sender, RoutedEventArgs e) => await ProbeAsync();

    private async void DownloadDirectButton_Click(object sender, RoutedEventArgs e) => await DownloadDirectAsync();

    private async void DownloadButton_Click(object sender, RoutedEventArgs e)
    {
        if (FormatList.SelectedItem is YouTubeFormat format)
            await StartDownloadAsync(format);
    }

    private async void FormatList_SelectionChanged(object sender, SelectionChangedEventArgs e)
    {
        if (_suppressAutoStart || _downloading || _probe is null)
            return;
        if (FormatList.SelectedItem is YouTubeFormat format)
            await StartDownloadAsync(format);
    }

    private async void AudioList_SelectionChanged(object sender, SelectionChangedEventArgs e)
    {
        if (_suppressAutoStart || _downloading || _probe is null)
            return;
        if (AudioList.SelectedItem is YouTubeFormat format)
            await StartDownloadAsync(format);
    }

    private async void CancelButton_Click(object sender, RoutedEventArgs e) => await CancelAsync();

    private async void RefreshButton_Click(object sender, RoutedEventArgs e) => await RefreshAsync();

    protected override void OnClosed(EventArgs e)
    {
        _debounce.Stop();
        _refreshTimer.Stop();
        base.OnClosed(e);
    }
}