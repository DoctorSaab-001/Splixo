using System.Collections.ObjectModel;
using System.ComponentModel;
using System.Globalization;
using System.IO;
using System.Net.Http;
using System.Runtime.InteropServices;
using System.Text.Json;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Controls.Primitives;
using System.Windows.Interop;
using System.Windows.Media;
using System.Windows.Media.Imaging;
using System.Windows.Threading;
using Forms = System.Windows.Forms;
using Brush = System.Windows.Media.Brush;
using Brushes = System.Windows.Media.Brushes;
using Button = System.Windows.Controls.Button;
using Color = System.Windows.Media.Color;
using DataGrid = System.Windows.Controls.DataGrid;
using HorizontalAlignment = System.Windows.HorizontalAlignment;
using ListBox = System.Windows.Controls.ListBox;
using MessageBox = System.Windows.MessageBox;
using Orientation = System.Windows.Controls.Orientation;
using Point = System.Windows.Point;
using Polyline = System.Windows.Shapes.Polyline;
using Line = System.Windows.Shapes.Line;
using TextBox = System.Windows.Controls.TextBox;

namespace Splixo.Windows;

public partial class MainWindow : Window
{
    private readonly SplixoApi _api;
    private readonly DispatcherTimer _refreshTimer = new() { Interval = TimeSpan.FromSeconds(2) };
    private readonly Dictionary<string, TransferViewModel> _transferItems = [];
    private readonly Dictionary<int, AdapterViewModel> _adapterItems = [];
    private readonly Queue<SpeedSample> _speedHistory = [];
    private bool _refreshing;
    private bool _changingRouter;
    private bool _changingProxyControls;
    private bool _exiting;
    private bool _loaded;
    private string _activeFilter = "downloads:all";
    private Button? _selectedNavigationButton;
    private Forms.NotifyIcon? _trayIcon;

    public ObservableCollection<AdapterViewModel> Adapters { get; } = [];
    public ObservableCollection<TransferViewModel> VisibleTransfers { get; } = [];
    public ObservableCollection<ActivityViewModel> RecentActivity { get; } = [];

    public NavigationItemViewModel NavAllDownloads { get; } = new("&#xE896;", "All Downloads");
    public NavigationItemViewModel NavDownloading { get; } = new("&#xE768;", "Downloading");
    public NavigationItemViewModel NavCompleted { get; } = new("&#xE73E;", "Completed");
    public NavigationItemViewModel NavFailed { get; } = new("&#xEA39;", "Failed", isError: true);
    public NavigationItemViewModel NavPrograms { get; } = new("&#xE8A5;", "Programs");
    public NavigationItemViewModel NavVideos { get; } = new("&#xE714;", "Videos");
    public NavigationItemViewModel NavCompressed { get; } = new("&#xE8B7;", "Compressed");
    public NavigationItemViewModel NavMusic { get; } = new("&#xE8D6;", "Music");
    public NavigationItemViewModel NavDocuments { get; } = new("&#xE8A5;", "Documents");
    public NavigationItemViewModel NavAllTorrents { get; } = new("&#xE8B7;", "All Torrents");
    public NavigationItemViewModel NavTorrentDownloading { get; } = new("&#xE768;", "Downloading");
    public NavigationItemViewModel NavSeeding { get; } = new("&#xE8D6;", "Seeding");
    public NavigationItemViewModel NavTorrentCompleted { get; } = new("&#xE73E;", "Completed");
    public NavigationItemViewModel NavTorrentPaused { get; } = new("&#xE769;", "Paused");

    [DllImport("dwmapi.dll")]
    private static extern int DwmSetWindowAttribute(nint hwnd, int attribute, ref int value, int valueSize);

    public MainWindow()
    {
        var serviceUrl = Environment.GetCommandLineArgs()
            .Skip(1)
            .FirstOrDefault(argument => argument.StartsWith("--service-url=", StringComparison.Ordinal))
            ?.Split('=', 2)[1] ?? "http://127.0.0.1:18889/";
        _api = new SplixoApi(serviceUrl);
        InitializeComponent();
        DataContext = this;
        _refreshTimer.Tick += async (_, _) => await RefreshAsync();
        InitializeTrayIcon();
    }

    private async void Window_Loaded(object sender, RoutedEventArgs e)
    {
        _loaded = true;
        ApplyDarkTitleBar();
        _selectedNavigationButton = AllDownloadsNavButton;
        AllDownloadsNavButton.Background = (Brush)FindResource("AccentSoftBrush");
        await RefreshAsync();
        _refreshTimer.Start();
    }

    private void ApplyDarkTitleBar()
    {
        var handle = new WindowInteropHelper(this).Handle;
        var dark = 1;
        if (DwmSetWindowAttribute(handle, 20, ref dark, sizeof(int)) != 0)
            DwmSetWindowAttribute(handle, 19, ref dark, sizeof(int));

        var iconPath = Path.Combine(AppContext.BaseDirectory, "icon.ico");
        if (File.Exists(iconPath))
            Icon = new BitmapImage(new Uri(iconPath, UriKind.Absolute));
    }

    private void InitializeTrayIcon()
    {
        var iconPath = Path.Combine(AppContext.BaseDirectory, "icon.ico");
        var icon = File.Exists(iconPath) ? new System.Drawing.Icon(iconPath) : System.Drawing.SystemIcons.Application;
        _trayIcon = new Forms.NotifyIcon
        {
            Text = "Splixo download manager",
            Icon = icon,
            Visible = true,
            ContextMenuStrip = new Forms.ContextMenuStrip()
        };
        _trayIcon.ContextMenuStrip.Items.Add("Open Splixo", null, (_, _) => ShowWindow());
        _trayIcon.ContextMenuStrip.Items.Add("Toggle system-wide router", null, (_, _) =>
            Dispatcher.BeginInvoke(new Action(async () => await ToggleRouterFromTrayAsync())));
        _trayIcon.ContextMenuStrip.Items.Add("Exit Splixo", null, (_, _) => ExitApplication());
        _trayIcon.DoubleClick += (_, _) => ShowWindow();
    }

    private void ShowWindow()
    {
        Show();
        ShowInTaskbar = true;
        WindowState = WindowState.Normal;
        Activate();
    }

    private void ExitApplication()
    {
        _exiting = true;
        _trayIcon?.Dispose();
        _refreshTimer.Stop();
        _api.Dispose();
        Close();
        System.Windows.Application.Current.Shutdown();
    }

    private async Task ToggleRouterFromTrayAsync()
    {
        try
        {
            var status = await _api.GetAsync<RouterStatus>("api/local-router");
            await _api.PostAsync<RouterStatus>("api/local-router", new { enabled = !status.Active });
            await RefreshAsync();
        }
        catch (Exception exception) when (IsServiceException(exception))
        {
            RouterError.Text = exception.Message;
            RouterError.Visibility = Visibility.Visible;
            ShowWindow();
        }
    }

    private async void Elevate_Click(object sender, RoutedEventArgs e)
    {
        try
        {
            await _api.PostAsync<JsonElement>("api/relaunch-admin", new { });
            ExitApplication();
        }
        catch (Exception exception) when (IsServiceException(exception))
        {
            RouterError.Text = exception.Message;
            RouterError.Visibility = Visibility.Visible;
        }
    }

    private void Window_Closing(object? sender, CancelEventArgs e)
    {
        if (_exiting) return;
        e.Cancel = true;
        ShowInTaskbar = false;
        Hide();
    }

    private async Task RefreshAsync()
    {
        if (_refreshing) return;
        _refreshing = true;
        try
        {
            var routerTask = _api.GetAsync<RouterStatus>("api/local-router");
            var trafficTask = _api.GetAsync<SystemTraffic>("api/system-traffic");
            var downloadsTask = _api.GetAsync<List<DownloadSnapshot>>("api/downloads");
            var torrentsTask = _api.GetAsync<List<TorrentSnapshot>>("api/torrents");
            var browserTask = _api.GetAsync<BrowserIntegration>("api/browser-integration");
            var localProxyTask = _api.GetAsync<LocalProxyStatus>("api/local-proxy");
            var systemProxyTask = _api.GetAsync<SystemProxyStatus>("api/system-proxy");
            var desktopStatusTask = _api.GetAsync<DesktopStatus>("api/desktop/status");

            await Task.WhenAll(routerTask, trafficTask, downloadsTask, torrentsTask, browserTask,
                localProxyTask, systemProxyTask, desktopStatusTask);

            var router = await routerTask;
            var traffic = await trafficTask;
            var downloads = await downloadsTask;
            var torrents = await torrentsTask;
            var selectedIdentity = (TransferGrid.SelectedItem as TransferViewModel)?.Identity;
            UpdateAdapters(traffic.Adapters, router.AdapterRateCaps);
            UpdateTransfers(downloads, torrents);
            UpdateNavigationCounts();
            UpdateStatus(downloads, torrents, traffic, await desktopStatusTask);

            _changingRouter = true;
            RouterToggle.IsChecked = router.Active;
            RouterToggle.IsEnabled = router.Available;
            ElevateButton.Visibility = router.Available && !router.Elevated
                ? Visibility.Visible
                : Visibility.Collapsed;
            _changingRouter = false;
            RouterDescription.Text = !router.Available
                ? "Router unavailable on this system"
                : router.Active
                    ? $"Active · {router.ActiveEgress}/{router.EgressLimit} egress flows"
                    : router.Elevated
                        ? "Off · enables system-wide IPv4 routing"
                        : "Off · administrator approval required";
            RouterError.Text = router.LastError;
            RouterError.Visibility = string.IsNullOrWhiteSpace(router.LastError) ? Visibility.Collapsed : Visibility.Visible;
            RouterStatusPillText.Text = router.Active ? "ON" : "OFF";
            RouterStatusPill.Background = new SolidColorBrush(router.Active
                ? Color.FromRgb(22, 58, 53)
                : Color.FromRgb(34, 43, 51));
            RouterStatusPillText.Foreground = new SolidColorBrush(router.Active
                ? Color.FromRgb(100, 216, 155)
                : Color.FromRgb(147, 160, 168));

            var browser = await browserTask;
            ExtensionIdText.Text = browser.Connected && !string.IsNullOrWhiteSpace(browser.ExtensionID)
                ? $"Extension ID: {browser.ExtensionID}"
                : browser.Supported
                    ? browser.Registered ? "Browser extension: registered · disconnected" : "Browser extension: not registered"
                    : "Browser extension: unsupported";
            ConnectionText.Text = "Connected to local service";
            ConnectionDot.Fill = new SolidColorBrush(Color.FromRgb(100, 216, 155));

            var localProxy = await localProxyTask;
            var systemProxy = await systemProxyTask;
            _changingProxyControls = true;
            LocalProxyToggle.IsChecked = localProxy.Running;
            SystemProxyToggle.IsChecked = systemProxy.Enabled || systemProxy.Managed;
            SystemProxyToggle.IsEnabled = systemProxy.Supported;
            _changingProxyControls = false;
            LocalProxyDescription.Text = localProxy.Running
                ? $"SOCKS5 {localProxy.SocksAddress} · HTTP {localProxy.HttpAddress}"
                : "SOCKS5 and HTTP endpoints distribute separate connections across adapters.";
            SystemProxyDescription.Text = systemProxy.Supported
                ? systemProxy.Managed
                    ? $"Enabled at {systemProxy.Address} · Splixo restores the previous Windows setting when disabled."
                    : systemProxy.Enabled ? $"Enabled at {systemProxy.Address}" : "Off · changes Windows per-user proxy settings."
                : "Windows user proxy settings are available on Windows only.";

            ErrorText.Visibility = Visibility.Collapsed;
            LastUpdatedText.Text = DateTime.Now.ToString("HH:mm:ss", CultureInfo.CurrentCulture);
            RestoreSelection(selectedIdentity);
        }
        catch (Exception exception) when (IsServiceException(exception))
        {
            _changingRouter = false;
            _changingProxyControls = false;
            ConnectionText.Text = "Local service unavailable";
            ConnectionDot.Fill = new SolidColorBrush(Color.FromRgb(166, 61, 64));
            ErrorText.Text = exception.Message;
            ErrorText.Visibility = Visibility.Visible;
        }
        finally
        {
            _refreshing = false;
        }
    }

    private static bool IsServiceException(Exception exception) =>
        exception is HttpRequestException or TaskCanceledException or InvalidOperationException or JsonException or FormatException;

    private void UpdateAdapters(IReadOnlyCollection<AdapterSnapshot> snapshots, IReadOnlyDictionary<int, ulong> caps)
    {
        var selected = Adapters.ToDictionary(adapter => adapter.InterfaceIndex, adapter => adapter.IsSelected);
        var seen = new HashSet<int>();
        foreach (var snapshot in snapshots)
        {
            seen.Add(snapshot.InterfaceIndex);
            if (_adapterItems.TryGetValue(snapshot.InterfaceIndex, out var existing))
                existing.Update(snapshot, caps.GetValueOrDefault(snapshot.InterfaceIndex));
            else
            {
                var adapter = AdapterViewModel.FromSnapshot(
                    snapshot,
                    selected.GetValueOrDefault(snapshot.InterfaceIndex, true),
                    caps.GetValueOrDefault(snapshot.InterfaceIndex));
                _adapterItems[snapshot.InterfaceIndex] = adapter;
                Adapters.Add(adapter);
            }
        }
        foreach (var index in _adapterItems.Keys.Where(index => !seen.Contains(index)).ToArray())
        {
            Adapters.Remove(_adapterItems[index]);
            _adapterItems.Remove(index);
        }
    }

    private void UpdateTransfers(IReadOnlyCollection<DownloadSnapshot> downloads, IReadOnlyCollection<TorrentSnapshot> torrents)
    {
        var seen = new HashSet<string>();
        foreach (var item in downloads)
        {
            var key = $"download:{item.Id}";
            seen.Add(key);
            if (!_transferItems.TryGetValue(key, out var viewModel))
            {
                viewModel = new TransferViewModel();
                _transferItems.Add(key, viewModel);
                viewModel.Update(item);
                AddActivity(viewModel, "Added");
                continue;
            }
            var oldState = viewModel.DisplayState;
            viewModel.Update(item);
            if (oldState != viewModel.DisplayState)
                AddActivity(viewModel, $"State: {viewModel.DisplayState}");
        }
        foreach (var item in torrents)
        {
            var key = $"torrent:{item.Id}";
            seen.Add(key);
            if (!_transferItems.TryGetValue(key, out var viewModel))
            {
                viewModel = new TransferViewModel();
                _transferItems.Add(key, viewModel);
                viewModel.Update(item);
                AddActivity(viewModel, "Added");
                continue;
            }
            var oldState = viewModel.DisplayState;
            viewModel.Update(item);
            if (oldState != viewModel.DisplayState)
                AddActivity(viewModel, $"State: {viewModel.DisplayState}");
        }
        foreach (var key in _transferItems.Keys.Where(key => !seen.Contains(key)).ToArray())
        {
            AddActivity(_transferItems[key], "Removed");
            _transferItems.Remove(key);
        }
        UpdateVisibleTransfers();
    }

    private void UpdateVisibleTransfers()
    {
        VisibleTransfers.Clear();
        foreach (var item in _transferItems.Values
                     .Where(item => item.Matches(_activeFilter))
                     .OrderByDescending(item => item.AddedAt))
            VisibleTransfers.Add(item);
    }

    private void UpdateNavigationCounts()
    {
        var transfers = _transferItems.Values.ToArray();
        NavAllDownloads.Count = transfers.Count(item => !item.IsTorrent);
        NavDownloading.Count = transfers.Count(item => !item.IsTorrent && item.DisplayState is "Downloading" or "Connecting" or "Verifying");
        NavCompleted.Count = transfers.Count(item => !item.IsTorrent && item.DisplayState == "Completed");
        NavFailed.Count = transfers.Count(item => !item.IsTorrent && item.DisplayState == "Failed");
        NavPrograms.Count = transfers.Count(item => !item.IsTorrent && item.Category == "Programs");
        NavVideos.Count = transfers.Count(item => !item.IsTorrent && item.Category == "Videos");
        NavCompressed.Count = transfers.Count(item => !item.IsTorrent && item.Category == "Compressed");
        NavMusic.Count = transfers.Count(item => !item.IsTorrent && item.Category == "Music");
        NavDocuments.Count = transfers.Count(item => !item.IsTorrent && item.Category == "Documents");
        NavAllTorrents.Count = transfers.Count(item => item.IsTorrent);
        NavTorrentDownloading.Count = transfers.Count(item => item.IsTorrent && item.DisplayState is "Downloading" or "Connecting");
        NavSeeding.Count = transfers.Count(item => item.IsTorrent && item.DisplayState == "Seeding");
        NavTorrentCompleted.Count = transfers.Count(item => item.IsTorrent && item.DisplayState == "Completed");
        NavTorrentPaused.Count = transfers.Count(item => item.IsTorrent && item.DisplayState == "Paused");
    }

    private void AddActivity(TransferViewModel item, string eventName)
    {
        RecentActivity.Insert(0, new ActivityViewModel(item, eventName));
        while (RecentActivity.Count > 100)
            RecentActivity.RemoveAt(RecentActivity.Count - 1);
    }

    private void UpdateStatus(
        IReadOnlyCollection<DownloadSnapshot> downloads,
        IReadOnlyCollection<TorrentSnapshot> torrents,
        SystemTraffic traffic,
        DesktopStatus desktopStatus)
    {
        var activeCount = _transferItems.Values.Count(item =>
            item.DisplayState is "Downloading" or "Connecting" or "Verifying" or "Seeding");
        ActiveCountText.Text = $"{activeCount} active transfer{(activeCount == 1 ? "" : "s")}";
        DhtStatusText.Text = desktopStatus.DHTNodes > 0 ? $"DHT: {desktopStatus.DHTNodes:N0} nodes" : "DHT: waiting";

        var downloadDown = downloads.Sum(item => item.SpeedBps);
        var torrentDown = torrents.Sum(item => item.SpeedBps);
        var torrentUp = torrents.Sum(item => item.UploadSpeedBps);
        var systemDown = traffic.Adapters.Sum(item => item.DownRateBps);
        var systemUp = traffic.Adapters.Sum(item => item.UpRateBps);
        SplixoSpeedText.Text = $"Splixo: ↓ {FormatRate(downloadDown + torrentDown)}  ↑ {FormatRate(torrentUp)}";
        SystemSpeedText.Text = $"System: ↓ {FormatRate(systemDown)}  ↑ {FormatRate(systemUp)}";
        DiskSpaceText.Text = $"Free disk: {FormatBytes(desktopStatus.FreeBytes)}";

        var sample = new SpeedSample
        {
            DownloadMbps = (downloadDown + torrentDown) / 1024d / 1024d,
            UploadMbps = torrentUp / 1024d / 1024d
        };
        _speedHistory.Enqueue(sample);
        while (_speedHistory.Count > 60)
            _speedHistory.Dequeue();
        if (InspectorTabs.SelectedIndex == 5 && TransferGrid.SelectedItem is TransferViewModel)
            RenderInspector();
    }

    private void RestoreSelection(string? identity)
    {
        if (identity is null) return;
        TransferGrid.SelectedItem = VisibleTransfers.FirstOrDefault(item => item.Identity == identity);
        if (TransferGrid.SelectedItem is not null)
            TransferGrid.ScrollIntoView(TransferGrid.SelectedItem);
    }

    private static string FormatRate(long bytesPerSecond) =>
        $"{bytesPerSecond / 1024d / 1024d:0.00} MB/s";

    private static string FormatBytes(long bytes) =>
        bytes >= 1024L * 1024 * 1024
            ? $"{bytes / 1024d / 1024d / 1024d:0.##} GB"
            : $"{bytes / 1024d / 1024d:0.#} MB";

    private async void Refresh_Click(object sender, RoutedEventArgs e) => await RefreshAsync();

    private async void RouterToggle_Changed(object sender, RoutedEventArgs e)
    {
        if (_changingRouter || RouterToggle.IsChecked is not bool enabled) return;
        try
        {
            await _api.PostAsync<RouterStatus>("api/local-router", new { enabled });
            RouterError.Visibility = Visibility.Collapsed;
            await RefreshAsync();
        }
        catch (Exception exception) when (IsServiceException(exception))
        {
            RouterError.Text = exception.Message;
            RouterError.Visibility = Visibility.Visible;
            _changingRouter = true;
            RouterToggle.IsChecked = !enabled;
            _changingRouter = false;
        }
    }

    private async void LocalProxyToggle_Changed(object sender, RoutedEventArgs e)
    {
        if (_changingProxyControls || LocalProxyToggle.IsChecked is not bool enabled) return;
        try
        {
            await _api.PostAsync<LocalProxyStatus>("api/local-proxy", new
            {
                enabled,
                interfaceIndices = SelectedAdapterIndices()
            });
            await RefreshAsync();
        }
        catch (Exception exception) when (IsServiceException(exception))
        {
            ShowError(exception.Message);
            _changingProxyControls = true;
            LocalProxyToggle.IsChecked = !enabled;
            _changingProxyControls = false;
        }
    }

    private async void SystemProxyToggle_Changed(object sender, RoutedEventArgs e)
    {
        if (_changingProxyControls || SystemProxyToggle.IsChecked is not bool enabled) return;
        try
        {
            await _api.PostAsync<SystemProxyStatus>("api/system-proxy", new
            {
                enabled,
                interfaceIndices = SelectedAdapterIndices()
            });
            await RefreshAsync();
        }
        catch (Exception exception) when (IsServiceException(exception))
        {
            ShowError(exception.Message);
            _changingProxyControls = true;
            SystemProxyToggle.IsChecked = !enabled;
            _changingProxyControls = false;
        }
    }

    private int[] SelectedAdapterIndices() =>
        Adapters.Where(adapter => adapter.IsSelected).Select(adapter => adapter.InterfaceIndex).ToArray();

    private async void AddUrl_Click(object sender, RoutedEventArgs e)
    {
        var source = PromptForSource("Add URL", "Enter a direct download URL or magnet link:");
        if (string.IsNullOrWhiteSpace(source)) return;
        await AddSourceAsync(source.Trim(), forceTorrent: false);
    }

    private async void AddTorrent_Click(object sender, RoutedEventArgs e)
    {
        var source = PromptForSource("Add Torrent", "Enter a magnet link or URL to a .torrent file:");
        if (string.IsNullOrWhiteSpace(source)) return;
        if (!IsTorrentSource(source.Trim()))
        {
            ShowError("Use a magnet link or an HTTP(S) URL ending in .torrent.");
            return;
        }
        await AddSourceAsync(source.Trim(), forceTorrent: true);
    }

    private string? PromptForSource(string title, string prompt)
    {
        var dialog = new Window
        {
            Title = title,
            Owner = this,
            Width = 560,
            Height = 190,
            ResizeMode = ResizeMode.NoResize,
            WindowStartupLocation = WindowStartupLocation.CenterOwner,
            Background = (Brush)FindResource("PanelBrush"),
            Foreground = (Brush)FindResource("InkBrush")
        };
        var root = new Grid { Margin = new Thickness(18) };
        root.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        root.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        root.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        var label = new TextBlock { Text = prompt, Foreground = (Brush)FindResource("InkBrush"), Margin = new Thickness(0, 0, 0, 8) };
        var textBox = new TextBox { VerticalContentAlignment = VerticalAlignment.Center };
        Grid.SetRow(textBox, 1);
        var buttons = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right, Margin = new Thickness(0, 12, 0, 0) };
        var cancel = new Button { Content = "Cancel", MinWidth = 82, Margin = new Thickness(0, 0, 8, 0), IsCancel = true };
        var add = new Button { Content = "Add", MinWidth = 82, IsDefault = true };
        add.Click += (_, _) => dialog.DialogResult = true;
        buttons.Children.Add(cancel);
        buttons.Children.Add(add);
        Grid.SetRow(buttons, 2);
        root.Children.Add(label);
        root.Children.Add(textBox);
        root.Children.Add(buttons);
        dialog.Content = root;
        dialog.Loaded += (_, _) => textBox.Focus();
        return dialog.ShowDialog() == true ? textBox.Text : null;
    }

    private async Task AddSourceAsync(string source, bool forceTorrent)
    {
        try
        {
            var indices = SelectedAdapterIndices();
            if (indices.Length == 0)
                throw new InvalidOperationException("Select at least one active network adapter first.");

            if (forceTorrent || IsTorrentSource(source))
            {
                await _api.PostAsync<TorrentSnapshot>("api/torrents", new { source, interfaceIndices = indices });
            }
            else
            {
                try
                {
                    await _api.PostAsync<DownloadSnapshot>("api/downloads", new { url = source, interfaceIndices = indices });
                }
                catch (SplixoApiException exception) when (exception.Duplicates is { Count: > 0 } matches)
                {
                    var dialog = new DuplicateConflictWindow(matches) { Owner = this };
                    if (dialog.ShowDialog() != true || dialog.SelectedMatch is not { } match)
                        return;
                    switch (dialog.Choice)
                    {
                        case DuplicateChoice.AddCopy:
                            await _api.PostAsync<DownloadSnapshot>("api/downloads", new
                            {
                                url = source,
                                interfaceIndices = indices,
                                allowDuplicate = true
                            });
                            break;
                        case DuplicateChoice.Overwrite:
                            await _api.PostAsync<DownloadSnapshot>("api/downloads", new
                            {
                                url = source,
                                interfaceIndices = indices,
                                replaceId = match.Id
                            });
                            break;
                        case DuplicateChoice.Resume:
                            await _api.PostAsync<DownloadSnapshot>("api/downloads/refresh", new
                            {
                                id = match.Id,
                                url = source,
                                interfaceIndices = indices
                            });
                            break;
                    }
                }
            }
            ErrorText.Visibility = Visibility.Collapsed;
            await RefreshAsync();
        }
        catch (Exception exception) when (IsServiceException(exception))
        {
            ShowError(exception.Message);
        }
    }

    private static bool IsTorrentSource(string source)
    {
        if (source.StartsWith("magnet:", StringComparison.OrdinalIgnoreCase))
            return true;
        return Uri.TryCreate(source, UriKind.Absolute, out var uri) &&
               uri.Scheme is "http" or "https" &&
               uri.AbsolutePath.EndsWith(".torrent", StringComparison.OrdinalIgnoreCase);
    }

    private async void Resume_Click(object sender, RoutedEventArgs e)
    {
        if (TransferGrid.SelectedItem is not TransferViewModel transfer) return;
        await RunActionAsync(async () =>
        {
            var indices = SelectedAdapterIndices();
            if (transfer.IsTorrent)
                await _api.PostAsync<TorrentSnapshot>("api/torrents/resume", new { id = transfer.Id, interfaceIndices = indices });
            else
                await _api.PostAsync<DownloadSnapshot>("api/downloads/resume", new { id = transfer.Id, interfaceIndices = indices });
        });
    }

    private async void Pause_Click(object sender, RoutedEventArgs e) => await CancelSelectedAsync();
    private async void Stop_Click(object sender, RoutedEventArgs e) => await CancelSelectedAsync();

    private async Task CancelSelectedAsync()
    {
        if (TransferGrid.SelectedItem is not TransferViewModel transfer) return;
        await RunActionAsync(() => transfer.IsTorrent
            ? _api.PostAsync("api/torrents/cancel", new { id = transfer.Id })
            : _api.PostAsync("api/downloads/cancel", new { id = transfer.Id }));
    }

    private async void Remove_Click(object sender, RoutedEventArgs e)
    {
        if (TransferGrid.SelectedItem is not TransferViewModel transfer) return;
        var choice = MessageBox.Show(this,
            "Remove this transfer from Splixo?\n\nYes: remove and delete downloaded files\nNo: remove the transfer but keep downloaded files",
            "Remove transfer", MessageBoxButton.YesNoCancel, MessageBoxImage.Warning);
        if (choice == MessageBoxResult.Cancel) return;

        try
        {
            if (transfer.DisplayState is "Downloading" or "Connecting" or "Verifying" or "Seeding")
            {
                await CancelSelectedAsync();
                for (var attempt = 0; attempt < 8; attempt++)
                {
                    await Task.Delay(350);
                    await RefreshAsync();
                    if (!_transferItems.TryGetValue(transfer.Identity, out var current) ||
                        current.DisplayState is "Paused" or "Failed" or "Stopped")
                        break;
                }
            }
            var path = transfer.IsTorrent ? "api/torrents/discard" : "api/downloads/discard";
            await _api.PostAsync(path, new { id = transfer.Id, deleteFiles = choice == MessageBoxResult.Yes });
            await RefreshAsync();
        }
        catch (Exception exception) when (IsServiceException(exception))
        {
            ShowError(exception.Message);
        }
    }

    private async Task RunActionAsync(Func<Task> action)
    {
        try
        {
            await action();
            ErrorText.Visibility = Visibility.Collapsed;
            await RefreshAsync();
        }
        catch (Exception exception) when (IsServiceException(exception))
        {
            ShowError(exception.Message);
        }
    }

    private void ShowError(string message)
    {
        ErrorText.Text = message;
        ErrorText.Visibility = Visibility.Visible;
    }

    private void Navigation_Click(object sender, RoutedEventArgs e)
    {
        if (sender is not FrameworkElement { Tag: string filter }) return;
        if (sender is Button button)
        {
            if (_selectedNavigationButton is not null)
                _selectedNavigationButton.Background = Brushes.Transparent;
            _selectedNavigationButton = button;
            button.Background = (Brush)FindResource("AccentSoftBrush");
        }
        _activeFilter = filter;
        WorkspaceTitle.Text = filter switch
        {
            "downloads:all" => "All Downloads",
            "downloads:downloading" => "Downloading",
            "downloads:completed" => "Completed Downloads",
            "downloads:failed" => "Failed Downloads",
            "torrents:all" => "All Torrents",
            "torrents:downloading" => "Downloading Torrents",
            "torrents:seeding" => "Seeding",
            "torrents:completed" => "Completed Torrents",
            "torrents:paused" => "Paused Torrents",
            _ when filter.StartsWith("category:", StringComparison.Ordinal) => filter["category:".Length..],
            _ => "Transfers"
        };
        WorkspaceSubtitle.Text = filter.StartsWith("category:", StringComparison.Ordinal)
            ? "Downloads organized by file type"
            : filter.StartsWith("torrents:", StringComparison.Ordinal)
                ? "Torrent transfers and peer connections"
                : "Transfers across your selected network adapters";
        ShowTransferWorkspace();
        UpdateVisibleTransfers();
    }

    private void ShowNetwork_Click(object sender, RoutedEventArgs e) => ShowNetworkWorkspace();

    private void ShowNetworkWorkspace()
    {
        TransferWorkspace.Visibility = Visibility.Collapsed;
        NetworkWorkspace.Visibility = Visibility.Visible;
    }

    private void ShowTransferWorkspace()
    {
        NetworkWorkspace.Visibility = Visibility.Collapsed;
        TransferWorkspace.Visibility = Visibility.Visible;
    }

    private void TransferGrid_SelectionChanged(object sender, SelectionChangedEventArgs e)
    {
        if (_loaded) RenderInspector();
    }

    private void InspectorTabs_SelectionChanged(object sender, SelectionChangedEventArgs e)
    {
        if (_loaded && ReferenceEquals(sender, InspectorTabs))
            RenderInspector();
    }

    private void RenderInspector()
    {
        var item = TransferGrid.SelectedItem as TransferViewModel;
        SelectedTransferLabel.Text = item?.Name ?? "No transfer selected";
        InspectorContent.Content = item is null ? CreateEmptyInspector() : InspectorTabs.SelectedIndex switch
        {
            1 => CreateSegmentsInspector(item),
            2 => CreateFilesInspector(item),
            3 => CreateTrackersInspector(item),
            4 => CreatePeersInspector(item),
            5 => CreateSpeedGraph(),
            _ => CreateGeneralInspector(item)
        };
    }

    private UIElement CreateEmptyInspector() =>
        new TextBlock
        {
            Text = "Select a transfer to inspect its details.",
            Foreground = (Brush)FindResource("MutedBrush"),
            VerticalAlignment = VerticalAlignment.Center,
            HorizontalAlignment = HorizontalAlignment.Center
        };

    private UIElement CreateGeneralInspector(TransferViewModel item)
    {
        var grid = new Grid();
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        grid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        grid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        AddDetail(grid, 0, 0, "Status", item.DisplayState);
        AddDetail(grid, 0, 1, "Progress", item.ProgressText);
        AddDetail(grid, 1, 0, "Transferred", item.DownloadedText);
        AddDetail(grid, 1, 1, "Transfer rate", item.RateText);
        if (item.IsTorrent)
        {
            AddDetail(grid, 2, 0, "Upload rate", item.UploadRateText);
            AddDetail(grid, 2, 1, "Peers / pieces", $"{item.Peers} peers · {item.PiecesComplete:N0}/{item.PiecesTotal:N0} pieces");
            grid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
            AddDetail(grid, 3, 0, "Location", item.Location);
            AddDetail(grid, 3, 1, "Added", item.AddedAt == default ? "—" : item.AddedAt.ToLocalTime().ToString("g"));
            grid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        }
        else
        {
            AddDetail(grid, 2, 0, "Source", item.Source);
            AddDetail(grid, 2, 1, "Location", item.Location);
            grid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
            AddDetail(grid, 3, 0, "Added", item.AddedAt == default ? "—" : item.AddedAt.ToLocalTime().ToString("g"));
            AddDetail(grid, 3, 1, "Active paths", item.ConnectionsText);
            grid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        }
        if (!string.IsNullOrWhiteSpace(item.Error))
        {
            grid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
            var error = new TextBlock { Text = item.Error, Foreground = (Brush)FindResource("DangerBrush"), TextWrapping = TextWrapping.Wrap, Margin = new Thickness(4, 6, 8, 0) };
            Grid.SetRow(error, grid.RowDefinitions.Count - 1);
            Grid.SetColumnSpan(error, 2);
            grid.Children.Add(error);
        }
        return grid;
    }

    private void AddDetail(Grid grid, int row, int column, string label, string value)
    {
        while (grid.RowDefinitions.Count <= row)
            grid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        var stack = new StackPanel { Margin = new Thickness(4, 3, 14, 5) };
        stack.Children.Add(new TextBlock { Text = label.ToUpperInvariant(), Foreground = (Brush)FindResource("MutedBrush"), FontSize = 9, FontWeight = FontWeights.SemiBold });
        stack.Children.Add(new TextBlock { Text = value, Foreground = (Brush)FindResource("InkBrush"), FontSize = 11, TextTrimming = TextTrimming.CharacterEllipsis, Margin = new Thickness(0, 2, 0, 0) });
        Grid.SetRow(stack, row);
        Grid.SetColumn(stack, column);
        grid.Children.Add(stack);
    }

    private UIElement CreateSegmentsInspector(TransferViewModel item)
    {
        if (item.IsTorrent)
        {
            var stack = new StackPanel { VerticalAlignment = VerticalAlignment.Center, Margin = new Thickness(10) };
            stack.Children.Add(new TextBlock
            {
                Text = item.PiecesTotal > 0
                    ? $"{item.PiecesComplete:N0} of {item.PiecesTotal:N0} torrent pieces complete"
                    : "Torrent piece details are not available yet.",
                FontSize = 13,
                FontWeight = FontWeights.SemiBold
            });
            stack.Children.Add(new TextBlock
            {
                Text = $"{item.Peers:N0} connected peers · {item.RateText} download · {item.UploadRateText} upload",
                Foreground = (Brush)FindResource("MutedBrush"),
                Margin = new Thickness(0, 5, 0, 0)
            });
            return stack;
        }
        var rows = item.Networks.Select(network => new
        {
            Adapter = network.Name,
            Address = network.Address,
            Received = FormatBytes(network.Downloaded),
            Rate = FormatRate(network.SpeedBps)
        }).ToList();
        if (rows.Count == 0)
            return EmptyMessage("No active adapter paths are reported for this download.");
        var root = new DockPanel();
        var note = new TextBlock
        {
            Text = "Adapter path totals are shown; the service does not expose exact HTTP segment counts.",
            Foreground = (Brush)FindResource("MutedBrush"),
            FontSize = 10,
            Margin = new Thickness(0, 0, 0, 6)
        };
        DockPanel.SetDock(note, Dock.Top);
        root.Children.Add(note);
        root.Children.Add(CreateTable(rows,
            ("Adapter", "Adapter", 1.4),
            ("Address", "Address", 1.4),
            ("Received", "Received", 1),
            ("Rate", "Rate", 1)));
        return root;
    }

    private UIElement CreateFilesInspector(TransferViewModel item)
    {
        if (!item.IsTorrent)
            return EmptyMessage("File-level chunk selection is available for torrents only.");
        if (item.Files.Count == 0)
            return EmptyMessage("The torrent has not reported its file list yet.");
        return CreateTable(item.Files.Select(file => new
            {
                file.Path,
                Size = FormatBytes(file.Size),
                Downloaded = FormatBytes(file.Downloaded),
                Status = file.Downloading ? "Selected" : "Skipped"
            }).ToList(),
            ("Path", "Path", 2),
            ("Size", "Size", 1),
            ("Downloaded", "Downloaded", 1),
            ("Status", "Status", 1));
    }

    private UIElement CreateTrackersInspector(TransferViewModel item) =>
        item.IsTorrent && item.Trackers.Count > 0
            ? CreateStringList(item.Trackers)
            : EmptyMessage(item.IsTorrent ? "No trackers are reported for this torrent." : "Trackers apply to torrent transfers.");

    private UIElement CreatePeersInspector(TransferViewModel item)
    {
        if (!item.IsTorrent)
            return EmptyMessage("Peer details apply to torrent transfers.");
        var stack = new DockPanel();
        var summary = new TextBlock
        {
            Text = $"{item.Peers:N0} connected peers",
            Foreground = (Brush)FindResource("MutedBrush"),
            Margin = new Thickness(0, 0, 0, 8)
        };
        DockPanel.SetDock(summary, Dock.Top);
        stack.Children.Add(summary);
        stack.Children.Add(item.PeerAddresses.Count > 0
            ? CreateStringList(item.PeerAddresses)
            : EmptyMessage("Peer addresses are not available."));
        return stack;
    }

    private UIElement CreateStringList(IEnumerable<string> values)
    {
        var list = new ListBox
        {
            ItemsSource = values.ToArray(),
            Background = (Brush)FindResource("PanelBrush"),
            Foreground = (Brush)FindResource("InkBrush"),
            BorderThickness = new Thickness(0),
            ItemTemplate = (DataTemplate)FindResource("DetailStringTemplate")
        };
        return list;
    }

    private UIElement EmptyMessage(string text) =>
        new TextBlock
        {
            Text = text,
            Foreground = (Brush)FindResource("MutedBrush"),
            VerticalAlignment = VerticalAlignment.Center,
            HorizontalAlignment = HorizontalAlignment.Center,
            TextWrapping = TextWrapping.Wrap,
            Margin = new Thickness(12)
        };

    private UIElement CreateTable<T>(IReadOnlyList<T> rows, params (string Property, string Header, double Width)[] columns)
    {
        var grid = new DataGrid
        {
            ItemsSource = rows,
            IsReadOnly = true,
            AutoGenerateColumns = false,
            HeadersVisibility = DataGridHeadersVisibility.Column,
            CanUserAddRows = false,
            Background = (Brush)FindResource("PanelBrush"),
            BorderThickness = new Thickness(0),
            RowHeight = 28,
            ColumnHeaderHeight = 27
        };
        foreach (var column in columns)
            grid.Columns.Add(new DataGridTextColumn
            {
                Header = column.Header,
                Binding = new System.Windows.Data.Binding(column.Property),
                Width = new DataGridLength(column.Width, DataGridLengthUnitType.Star)
            });
        return grid;
    }

    private UIElement CreateSpeedGraph()
    {
        var root = new DockPanel();
        var legend = new StackPanel
        {
            Orientation = Orientation.Horizontal,
            Margin = new Thickness(0, 0, 0, 7)
        };
        legend.Children.Add(new TextBlock
        {
            Text = "● Download",
            Foreground = (Brush)FindResource("AccentBrightBrush"),
            FontSize = 10,
            Margin = new Thickness(0, 0, 14, 0)
        });
        legend.Children.Add(new TextBlock
        {
            Text = "● Upload",
            Foreground = (Brush)FindResource("SuccessBrush"),
            FontSize = 10,
            Margin = new Thickness(0, 0, 14, 0)
        });
        legend.Children.Add(new TextBlock
        {
            Text = "Live Splixo throughput · last 2 minutes",
            Foreground = (Brush)FindResource("MutedBrush"),
            FontSize = 10
        });
        DockPanel.SetDock(legend, Dock.Top);
        root.Children.Add(legend);
        var canvas = new Canvas { ClipToBounds = true, Background = Brushes.Transparent };
        canvas.SizeChanged += (_, _) => DrawSpeedGraph(canvas);
        canvas.Loaded += (_, _) => DrawSpeedGraph(canvas);
        root.Children.Add(canvas);
        return root;
    }

    private void DrawSpeedGraph(Canvas canvas)
    {
        canvas.Children.Clear();
        if (canvas.ActualWidth < 10 || canvas.ActualHeight < 10) return;
        var width = canvas.ActualWidth;
        var height = canvas.ActualHeight;
        for (var line = 1; line <= 3; line++)
        {
            var y = height * line / 4;
            canvas.Children.Add(new Line
            {
                X1 = 0,
                X2 = width,
                Y1 = y,
                Y2 = y,
                Stroke = (Brush)FindResource("LineBrush"),
                StrokeThickness = 1
            });
        }
        if (_speedHistory.Count == 0) return;
        var samples = _speedHistory.ToArray();
        var max = Math.Max(0.1, samples.Max(sample => Math.Max(sample.DownloadMbps, sample.UploadMbps)));
        var plotHeight = height - 8;
        var spacing = samples.Length <= 1 ? width : width / (double)(samples.Length - 1);
        var down = new Polyline { Stroke = (Brush)FindResource("AccentBrightBrush"), StrokeThickness = 2 };
        var up = new Polyline { Stroke = (Brush)FindResource("SuccessBrush"), StrokeThickness = 2 };
        for (var i = 0; i < samples.Length; i++)
        {
            var x = i * spacing;
            down.Points.Add(new Point(x, plotHeight - samples[i].DownloadMbps / max * plotHeight));
            up.Points.Add(new Point(x, plotHeight - samples[i].UploadMbps / max * plotHeight));
        }
        canvas.Children.Add(down);
        canvas.Children.Add(up);
    }

    private async void SpeedLimits_Click(object sender, RoutedEventArgs e)
    {
        var rows = Adapters.Select(adapter => new RateLimitEditorRow(
            adapter.InterfaceIndex,
            adapter.Name,
            adapter.RateLimitBps == 0 ? "0" : (adapter.RateLimitBps / 125_000d).ToString("0.##", CultureInfo.InvariantCulture))).ToList();
        if (rows.Count == 0)
        {
            ShowError("No network adapters are available.");
            return;
        }
        var dialog = new Window
        {
            Title = "Adapter speed limits",
            Owner = this,
            Width = 590,
            Height = 440,
            MinWidth = 480,
            MinHeight = 320,
            WindowStartupLocation = WindowStartupLocation.CenterOwner,
            Background = (Brush)FindResource("CanvasBrush"),
            Foreground = (Brush)FindResource("InkBrush")
        };
        var root = new DockPanel { Margin = new Thickness(18) };
        var note = new TextBlock
        {
            Text = "Set a per-adapter cap in Mbps. Enter 0 for unlimited. These limits affect traffic routed through the system router.",
            TextWrapping = TextWrapping.Wrap,
            Foreground = (Brush)FindResource("MutedBrush"),
            Margin = new Thickness(0, 0, 0, 12)
        };
        DockPanel.SetDock(note, Dock.Top);
        root.Children.Add(note);
        var grid = new DataGrid
        {
            ItemsSource = rows,
            AutoGenerateColumns = false,
            CanUserAddRows = false,
            Background = (Brush)FindResource("PanelBrush"),
            BorderBrush = (Brush)FindResource("LineBrush"),
            RowHeight = 38,
            ColumnHeaderHeight = 34
        };
        grid.Columns.Add(new DataGridTextColumn
        {
            Header = "Adapter",
            Binding = new System.Windows.Data.Binding(nameof(RateLimitEditorRow.Name)),
            IsReadOnly = true,
            Width = new DataGridLength(1.5, DataGridLengthUnitType.Star)
        });
        grid.Columns.Add(new DataGridTextColumn
        {
            Header = "Limit (Mbps)",
            Binding = new System.Windows.Data.Binding(nameof(RateLimitEditorRow.LimitMbps)) { UpdateSourceTrigger = System.Windows.Data.UpdateSourceTrigger.PropertyChanged },
            Width = new DataGridLength(1, DataGridLengthUnitType.Star)
        });
        var buttons = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right, Margin = new Thickness(0, 12, 0, 0) };
        var cancel = new Button { Content = "Cancel", IsCancel = true, MinWidth = 84, Margin = new Thickness(0, 0, 8, 0) };
        var apply = new Button { Content = "Apply", IsDefault = true, MinWidth = 84 };
        apply.Click += (_, _) =>
        {
            grid.CommitEdit(DataGridEditingUnit.Cell, true);
            grid.CommitEdit(DataGridEditingUnit.Row, true);
            dialog.DialogResult = true;
        };
        buttons.Children.Add(cancel);
        buttons.Children.Add(apply);
        DockPanel.SetDock(buttons, Dock.Bottom);
        root.Children.Add(buttons);
        root.Children.Add(grid);
        dialog.Content = root;
        if (dialog.ShowDialog() != true) return;

        try
        {
            foreach (var row in rows)
            {
                if (!double.TryParse(row.LimitMbps, NumberStyles.Float, CultureInfo.InvariantCulture, out var limit) ||
                    double.IsNaN(limit) || double.IsInfinity(limit) || limit < 0 || limit > 1_000_000)
                    throw new InvalidOperationException($"Enter a valid limit between 0 and 1,000,000 Mbps for {row.Name}.");
                await _api.PostAsync<RouterStatus>("api/local-router/rate-limit", new
                {
                    interfaceIndex = row.InterfaceIndex,
                    limitMbps = limit
                });
            }
            await RefreshAsync();
            ErrorText.Visibility = Visibility.Collapsed;
        }
        catch (Exception exception) when (IsServiceException(exception))
        {
            ShowError($"Could not apply all adapter caps. Any earlier adapter updates may already be active. {exception.Message}");
        }
    }

    private void About_Click(object sender, RoutedEventArgs e)
    {
        MessageBox.Show(this,
            "Splixo\n\nA multi-adapter download manager for Windows.\n\nTraffic is distributed across separate connections; a single connection is not transparently bonded.",
            "About Splixo", MessageBoxButton.OK, MessageBoxImage.Information);
    }

    private void Exit_Click(object sender, RoutedEventArgs e) => ExitApplication();
}

public sealed class NavigationItemViewModel(string icon, string label, bool isError = false) : ObservableModel
{
    private int _count;
    public string Icon { get; } = char.ConvertFromUtf32(int.Parse(icon.Replace("&#x", "").Replace(";", ""), NumberStyles.HexNumber, CultureInfo.InvariantCulture));
    public string Label { get; } = label;
    public bool IsError { get; } = isError;
    public int Count
    {
        get => _count;
        set { _count = value; OnPropertyChanged(); }
    }
}

public sealed class ActivityViewModel(TransferViewModel item, string eventName)
{
    public string Timestamp { get; } = DateTime.Now.ToString("HH:mm:ss", CultureInfo.CurrentCulture);
    public string Name { get; } = item.Name;
    public string Type { get; } = item.IsTorrent ? "Torrent" : "Download";
    public string Event { get; } = eventName;
    public string DisplayState { get; } = item.DisplayState;
    public string ProgressText { get; } = item.ProgressText;
    public string RateText { get; } = item.RateText;
}

public sealed class RateLimitEditorRow(int interfaceIndex, string name, string limitMbps)
{
    public int InterfaceIndex { get; } = interfaceIndex;
    public string Name { get; } = name;
    public string LimitMbps { get; set; } = limitMbps;
}
