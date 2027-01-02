using System.Collections.ObjectModel;
using System.ComponentModel;
using System.Globalization;
using System.IO;
using System.Net.Http;
using System.Runtime.InteropServices;
using System.Security.Cryptography;
using System.Text;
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
using ContextMenu = System.Windows.Controls.ContextMenu;
using DataGrid = System.Windows.Controls.DataGrid;
using HorizontalAlignment = System.Windows.HorizontalAlignment;
using ListBox = System.Windows.Controls.ListBox;
using MessageBox = System.Windows.MessageBox;
using Orientation = System.Windows.Controls.Orientation;
using Point = System.Windows.Point;
using Polyline = System.Windows.Shapes.Polyline;
using Polygon = System.Windows.Shapes.Polygon;
using Line = System.Windows.Shapes.Line;
using TextBox = System.Windows.Controls.TextBox;

namespace Splixo.Windows;

public partial class MainWindow : Window
{
    private readonly SplixoApi _api;
    private readonly WindowsUiPreferences _preferences;
    private readonly DispatcherTimer _refreshTimer = new() { Interval = TimeSpan.FromSeconds(2) };
    private readonly Dictionary<string, TransferViewModel> _transferItems = [];
    private readonly Dictionary<int, AdapterViewModel> _adapterItems = [];
    private readonly Queue<SpeedSample> _speedHistory = [];
    private bool _refreshing;
    private bool _changingRouter;
    private bool _changingProxyControls;
    private bool _changingInterceptControls;
    private bool _updatingInterceptBypass;
    private bool _interceptBypassDirty;
    private bool _interceptActionRunning;
    private bool _interceptActive;
    private bool _interceptSupported;
    private bool _interceptPresent;
    private bool _interceptTrusted;
    private bool _exiting;
    private bool _loaded;
    private DateTime _errorExpiresAt = DateTime.MinValue;
    private long _currentDownloadRateBps;
    private long _currentUploadRateBps;
    private string _activeFilter = "downloads:all";
    private string _searchQuery = "";
    private Button? _selectedNavigationButton;
    private bool _inspectorCollapsedByUser;
    private bool _forceExpandWhenEmpty;
    private bool _restoringSelection;
    private bool _categoriesExpanded = true;
    private Forms.NotifyIcon? _trayIcon;
    private readonly Dictionary<string, DownloadProgressWindow> _progressWindows = new(StringComparer.Ordinal);
    private readonly DownloadSoundPlayer _sounds = new();
    private readonly Dictionary<string, DateTime> _manualCancelRequests = new(StringComparer.Ordinal);
    private bool _soundBaselineReady;
    private bool _suppressAutoStartHandler;
    private static int _backendLaunchAttempted;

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
        _preferences = WindowsPreferences.Load();
        InitializeComponent();
        DataContext = this;
        WindowThemeHelper.ApplyDarkTitleBar(this);
        ShowProgressOnStartMenuItem.IsChecked = _preferences.ShowProgressWindowOnStart;
        EnableDownloadSoundsCheckBox.IsChecked = _preferences.EnableDownloadSounds;
        _sounds.Enabled = _preferences.EnableDownloadSounds;
        _preferences.StartOnWindowsLogin = AutoStartHelper.IsEnabled();
        _suppressAutoStartHandler = true;
        AutoStartCheckBox.IsChecked = _preferences.StartOnWindowsLogin;
        _suppressAutoStartHandler = false;
        _refreshTimer.Tick += async (_, _) => await RefreshAsync();
        InitializeTrayIcon();
    }

    private async void Window_Loaded(object sender, RoutedEventArgs e)
    {
        _loaded = true;
        ApplyWindowIcon();
        SetActiveNavigationButton(AllDownloadsNavButton);
        UpdateInspectorVisibility();
        UpdateActionStates();
        await EnsureBackendProcessAsync();
        await LoadRememberedDuplicateChoiceAsync();
        await LoadDownloadLocationAsync();
        await RefreshAsync();
        _refreshTimer.Start();
        _ = EnsureBackendReadyRefreshAsync();
    }

    // Start splixo-client.exe hidden when nothing listens on the local service endpoint.
    // Non-blocking: the refresh loop retries until the backend answers.
    private async Task EnsureBackendProcessAsync()
    {
        if (Interlocked.Exchange(ref _backendLaunchAttempted, 1) != 0)
            return;
        try
        {
            if (await _api.IsReachableAsync(TimeSpan.FromMilliseconds(700)))
                return;
            var clientPath = Path.Combine(AppContext.BaseDirectory, "splixo-client.exe");
            if (!File.Exists(clientPath))
                return;
            var startInfo = new System.Diagnostics.ProcessStartInfo
            {
                FileName = clientPath,
                Arguments = "-no-browser",
                WorkingDirectory = AppContext.BaseDirectory,
                UseShellExecute = false,
                CreateNoWindow = true,
                WindowStyle = System.Diagnostics.ProcessWindowStyle.Hidden
            };
            System.Diagnostics.Process.Start(startInfo);
        }
        catch
        {
            // Best effort: the UI still shows the offline status if the backend cannot start.
        }
    }

    private async Task EnsureBackendReadyRefreshAsync()
    {
        // If backend was still starting when window opened, retry until we get a successful transfer load.
        for (var i = 0; i < 10; i++)
        {
            try
            {
                await Task.Delay(TimeSpan.FromSeconds(1));
                if (!_loaded || _exiting) return;
                await RefreshAsync();
                if (_transferItems.Count > 0 || string.IsNullOrWhiteSpace(RouterError.Text))
                    return;
            }
            catch
            {
                // keep retrying briefly
            }
        }
    }

    private void ApplyWindowIcon()
    {
        var iconPath = Path.Combine(AppContext.BaseDirectory, "icon.ico");
        if (File.Exists(iconPath))
            Icon = new BitmapImage(new Uri(iconPath, UriKind.Absolute));

        var logoPath = Path.Combine(AppContext.BaseDirectory, "logo-mark.png");
        if (File.Exists(logoPath) && FindName("BrandLogoImage") is System.Windows.Controls.Image brandLogo)
            brandLogo.Source = new BitmapImage(new Uri(logoPath, UriKind.Absolute));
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

    internal void ShowFromTray() => ShowWindow();

    internal void ExitFromActivation() => ExitApplication();

    private void ShowWindow()
    {
        Show();
        ShowInTaskbar = true;
        if (WindowState == WindowState.Minimized)
            WindowState = WindowState.Normal;
        Activate();
        Topmost = true;
        Topmost = false;
        Focus();
    }

    private void ExitApplication()
    {
        _exiting = true;
        _refreshTimer.Stop();
        CloseProgressWindowsForExit();
        _trayIcon?.Dispose();
        _api.Dispose();
        Close();
        System.Windows.Application.Current.Shutdown();
    }

    internal void CloseProgressWindowsForExit()
    {
        foreach (var window in _progressWindows.Values.ToArray())
            window.ForceClose();
        _progressWindows.Clear();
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

    private async Task LoadDownloadLocationAsync()
    {
        try
        {
            var location = await _api.GetAsync<JsonElement>("api/download-location");
            if (location.TryGetProperty("directory", out var dirElement))
            {
                var dir = dirElement.GetString() ?? "";
                if (!string.IsNullOrWhiteSpace(dir))
                    DefaultDownloadFolderTextBox.Text = dir;
            }
        }
        catch (Exception ex)
        {
            if (DefaultDownloadFolderTextBox.Text == "Loading...")
                DefaultDownloadFolderTextBox.Text = "Unavailable";
            DownloadFolderStatusText.Text = "Could not load download folder: " + ex.Message;
            DownloadFolderStatusText.Visibility = Visibility.Visible;
        }
    }

    private async void BrowseDownloadFolder_Click(object sender, RoutedEventArgs e)
    {
        try
        {
            using var dialog = new Forms.FolderBrowserDialog
            {
                Description = "Select the default folder for Splixo downloads",
                UseDescriptionForTitle = true,
                ShowNewFolderButton = true,
                SelectedPath = Directory.Exists(DefaultDownloadFolderTextBox.Text) ? DefaultDownloadFolderTextBox.Text : ""
            };
            if (dialog.ShowDialog() != Forms.DialogResult.OK || string.IsNullOrWhiteSpace(dialog.SelectedPath))
                return;

            var selected = dialog.SelectedPath;
            var response = await _api.PostAsync<JsonElement>("api/download-location", new { directory = selected });
            var saved = response.TryGetProperty("directory", out var dirElement) ? (dirElement.GetString() ?? selected) : selected;
            DefaultDownloadFolderTextBox.Text = saved;
            DownloadFolderStatusText.Text = "Default download folder saved.";
            DownloadFolderStatusText.Foreground = (Brush)FindResource("MutedBrush");
            DownloadFolderStatusText.Visibility = Visibility.Visible;
        }
        catch (Exception ex)
        {
            ShowError("Could not save download folder: " + ex.Message);
        }
    }

    private void OpenDownloadFolder_Click(object sender, RoutedEventArgs e)
    {
        try
        {
            var path = DefaultDownloadFolderTextBox.Text?.Trim();
            if (string.IsNullOrWhiteSpace(path))
                return;
            Directory.CreateDirectory(path);
            System.Diagnostics.Process.Start(new System.Diagnostics.ProcessStartInfo
            {
                FileName = path,
                UseShellExecute = true
            });
        }
        catch (Exception ex)
        {
            ShowError("Could not open download folder: " + ex.Message);
        }
    }

    private void Window_Closing(object? sender, CancelEventArgs e)
    {
        if (_exiting) return;
        e.Cancel = true;
        ShowInTaskbar = false;
        Hide();
    }

    private async Task RefreshAsync(bool force = false)
    {
        if (_refreshing && !force) return;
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
            var interceptTask = _api.GetAsync<InterceptStatus>("api/intercept/status");
            var desktopStatusTask = _api.GetAsync<DesktopStatus>("api/desktop/status");

            await Task.WhenAll(routerTask, trafficTask, downloadsTask, torrentsTask, browserTask,
                localProxyTask, systemProxyTask, interceptTask, desktopStatusTask);

            var router = await routerTask;
            var traffic = await trafficTask;
            var downloads = await downloadsTask;
            var torrents = await torrentsTask;
            var selectedIdentities = SelectedTransferIdentities();
            _restoringSelection = true;
            try
            {
                UpdateAdapters(traffic.Adapters, router.AdapterRateCaps);
                UpdateTransfers(downloads, torrents);
                UpdateNavigationCounts();
                UpdateStatus(downloads, torrents, traffic, await desktopStatusTask);
            }
            finally
            {
                _restoringSelection = false;
            }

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
            UpdateRouterStatusPills(router.Active);

            var browser = await browserTask;
            UpdateBrowserExtensionUi(browser);
            ServiceStatusDot.Fill = (Brush)FindResource("SuccessBrush");
            ServiceStatusDot.ToolTip = "Local service active";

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

            UpdateInterceptUi(await interceptTask);

            if (_errorExpiresAt <= DateTime.UtcNow)
                ErrorText.Visibility = Visibility.Collapsed;
            _restoringSelection = true;
            try
            {
                RestoreSelection(selectedIdentities);
            }
            finally
            {
                _restoringSelection = false;
            }
            UpdateActionStates();
            RefreshInspectorState();
            await CheckPendingBrowserDuplicateNoticeAsync();
            await CheckPendingBrowserDuplicatePromptAsync();
        }
        catch (Exception exception) when (IsServiceException(exception))
        {
            _changingRouter = false;
            _changingProxyControls = false;
            _changingInterceptControls = false;
            ServiceStatusDot.Fill = (Brush)FindResource("DangerBrush");
            ServiceStatusDot.ToolTip = exception.Message;
            ActiveCountText.Text = "Service offline";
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

        var maxDown = Math.Max(1d, Adapters.Sum(adapter => (double)adapter.DownRateBps));
        foreach (var adapter in Adapters)
        {
            adapter.ThroughputShare = adapter.DownRateBps <= 0
                ? 0
                : Math.Clamp(adapter.DownRateBps * 100d / maxDown, 8d, 100d);
        }
        BondingNoAdaptersText.Visibility = Adapters.Count == 0 ? Visibility.Visible : Visibility.Collapsed;
    }

    private void UpdateTransfers(IReadOnlyCollection<DownloadSnapshot> downloads, IReadOnlyCollection<TorrentSnapshot> torrents)
    {
        var suppressSounds = !_soundBaselineReady;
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
                if (!suppressSounds)
                    PlaySoundForNewTransfer(item.Id, item.State);
                continue;
            }
            var previousState = viewModel.State;
            var previousDisplayState = viewModel.DisplayState;
            viewModel.Update(item);
            if (previousDisplayState != viewModel.DisplayState)
                AddActivity(viewModel, $"State: {viewModel.DisplayState}");
            if (!suppressSounds)
                PlaySoundForTransition(item.Id, previousState, item.State);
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
                if (!suppressSounds)
                    PlaySoundForNewTransfer(item.Id, item.State);
                continue;
            }
            var previousState = viewModel.State;
            var previousDisplayState = viewModel.DisplayState;
            viewModel.Update(item);
            if (previousDisplayState != viewModel.DisplayState)
                AddActivity(viewModel, $"State: {viewModel.DisplayState}");
            if (!suppressSounds)
                PlaySoundForTransition(item.Id, previousState, item.State);
        }
        foreach (var key in _transferItems.Keys.Where(key => !seen.Contains(key)).ToArray())
        {
            AddActivity(_transferItems[key], "Removed");
            _transferItems.Remove(key);
        }
        _soundBaselineReady = true;
        UpdateVisibleTransfers();
    }

    private void PlaySoundForNewTransfer(string transferId, string state)
    {
        if (IsReceivingState(state))
            _sounds.Play(DownloadSoundKind.Start);
        else if (IsState(state, "completed"))
            _sounds.Play(DownloadSoundKind.Complete);
        else if (IsState(state, "failed") && !ConsumeRecentManualCancel(transferId))
            _sounds.Play(DownloadSoundKind.Failure);
    }

    private void PlaySoundForTransition(string transferId, string previousState, string nextState)
    {
        if (IsState(previousState, nextState))
            return;

        if (IsReceivingState(nextState) && !IsReceivingState(previousState))
            _sounds.Play(DownloadSoundKind.Start);

        if (IsState(nextState, "completed") && !IsState(previousState, "completed"))
            _sounds.Play(DownloadSoundKind.Complete);

        if (IsState(nextState, "paused") || IsState(nextState, "completed") || IsState(nextState, "cancelled") || IsState(nextState, "canceled"))
            _manualCancelRequests.Remove(transferId);

        if (IsState(nextState, "failed") &&
            !IsState(previousState, "failed") &&
            !IsState(previousState, "cancelling") &&
            !IsState(previousState, "cancelled") &&
            !IsState(previousState, "canceled") &&
            !ConsumeRecentManualCancel(transferId))
            _sounds.Play(DownloadSoundKind.Failure);
    }

    private static bool IsReceivingState(string state) =>
        IsState(state, "downloading") || IsState(state, "resuming");

    private static bool IsState(string state, string expected) =>
        string.Equals(state, expected, StringComparison.OrdinalIgnoreCase);

    private void NoteManualCancel(string transferId)
    {
        if (!string.IsNullOrWhiteSpace(transferId))
            _manualCancelRequests[transferId] = DateTime.UtcNow;
    }

    private bool ConsumeRecentManualCancel(string transferId)
    {
        if (!_manualCancelRequests.Remove(transferId, out var requestedAt))
            return false;
        return DateTime.UtcNow - requestedAt <= TimeSpan.FromSeconds(10);
    }

    private void UpdateVisibleTransfers()
    {
        var previousSelection = _restoringSelection ? null : SelectedTransferIdentities();
        var gridHadFocus = !_restoringSelection && TransferGrid.IsKeyboardFocusWithin;
        var desired = _transferItems.Values
            .Where(item => item.Matches(_activeFilter) && item.MatchesQuery(_searchQuery))
            .OrderByDescending(item => item.AddedAt)
            .ToList();
        var desiredSet = desired.ToHashSet();

        // Update in place: VisibleTransfers.Clear() wipes SelectedItems and focus every 2s refresh tick.
        for (var i = VisibleTransfers.Count - 1; i >= 0; i--)
        {
            if (!desiredSet.Contains(VisibleTransfers[i]))
                VisibleTransfers.RemoveAt(i);
        }
        foreach (var item in desired)
        {
            if (!VisibleTransfers.Contains(item))
                VisibleTransfers.Add(item);
        }

        var hasTransfers = VisibleTransfers.Count > 0;
        EmptyTransfersCard.Visibility = hasTransfers ? Visibility.Collapsed : Visibility.Visible;
        if (!hasTransfers)
        {
            var hasSearch = !string.IsNullOrWhiteSpace(_searchQuery);
            EmptyStateTitle.Text = hasSearch ? "No matching transfers" : "No transfers in this view";
            EmptyStateSubtitle.Text = hasSearch
                ? $"No transfers match \"{_searchQuery.Trim()}\". Clear the search box or switch views."
                : "Add a download URL, drop a torrent or magnet link, or start a browser download with the Splixo catcher.";
        }

        if (!_restoringSelection && previousSelection is { Count: > 0 })
            RestoreSelection(previousSelection);
        if (gridHadFocus && !TransferGrid.IsKeyboardFocusWithin && VisibleTransfers.Count > 0)
            TransferGrid.Focus();
        UpdateActionStates();
        if (!_restoringSelection)
            RefreshInspectorState();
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
        _currentDownloadRateBps = downloadDown + torrentDown;
        _currentUploadRateBps = torrentUp;
        SplixoSpeedText.Text = $"Splixo: ↓ {FormatRate(_currentDownloadRateBps)}  ↑ {FormatRate(_currentUploadRateBps)}";
        SystemSpeedText.Text = $"System: ↓ {FormatRate(systemDown)}  ↑ {FormatRate(systemUp)}";
        DiskSpaceText.Text = $"Free disk: {FormatBytes(desktopStatus.FreeBytes)}";

        var sample = new SpeedSample
        {
            DownloadMbps = _currentDownloadRateBps / 1024d / 1024d,
            UploadMbps = _currentUploadRateBps / 1024d / 1024d
        };
        _speedHistory.Enqueue(sample);
        while (_speedHistory.Count > 60)
            _speedHistory.Dequeue();

        BondingCombinedSpeedText.Text = FormatRate(Math.Max(_currentDownloadRateBps, systemDown));

        if (InspectorPanel.Visibility == Visibility.Visible
            && (InspectorTabs.SelectedIndex is 0 or 1 or 5))
            RenderInspector();
    }

    private void UpdateRouterStatusPills(bool active)
    {
        RouterStatusPillText.Text = active ? $"ACTIVE • {FormatRate(_currentDownloadRateBps)}" : "OFF";
        RouterStatusPill.Background = new SolidColorBrush(active
            ? Color.FromRgb(14, 52, 64)
            : Color.FromRgb(18, 36, 52));
        RouterStatusPill.BorderBrush = new SolidColorBrush(active
            ? Color.FromRgb(0, 198, 229)
            : Color.FromRgb(34, 68, 97));
        RouterStatusPillText.Foreground = new SolidColorBrush(active
            ? Color.FromRgb(98, 238, 255)
            : Color.FromRgb(143, 167, 189));
    }

    private HashSet<string> SelectedTransferIdentities() =>
        TransferGrid.SelectedItems.OfType<TransferViewModel>()
            .Select(item => item.Identity)
            .ToHashSet(StringComparer.Ordinal);

    private IReadOnlyList<TransferViewModel> SelectedTransfers() =>
        TransferGrid.SelectedItems.OfType<TransferViewModel>().ToList();

    private static bool CanResumeTransfer(TransferViewModel transfer) =>
        !transfer.IsCompleted &&
        !transfer.IsActiveTransfer &&
        transfer.DisplayState is "Paused" or "Stopped" or "Failed" or "Queued";

    private void RestoreSelection(IReadOnlyCollection<string>? identities)
    {
        if (identities is null || identities.Count == 0) return;
        var visible = VisibleTransfers.ToDictionary(item => item.Identity, StringComparer.Ordinal);
        var restored = false;
        foreach (var identity in identities)
        {
            if (visible.TryGetValue(identity, out var item) && !TransferGrid.SelectedItems.Contains(item))
            {
                TransferGrid.SelectedItems.Add(item);
                restored = true;
            }
        }
        if (restored && TransferGrid.SelectedItem is not null)
            TransferGrid.ScrollIntoView(TransferGrid.SelectedItem);
        UpdateActionStates();
    }

    private void UpdateActionStates()
    {
        var selected = SelectedTransfers();
        var hasSelection = selected.Count > 0;
        var singleSelection = selected.Count == 1;
        var canResume = selected.Any(CanResumeTransfer);
        var canPause = selected.Any(item => item.IsActiveTransfer);
        var canOpenFile = singleSelection && selected[0].IsCompleted;

        ResumeButton.IsEnabled = canResume;
        PauseButton.IsEnabled = canPause;
        StopButton.IsEnabled = canPause;
        RemoveButton.IsEnabled = hasSelection;

        MoveToMenuItem.IsEnabled = hasSelection;
        TransferMoveToMenuItem.IsEnabled = hasSelection;
        OverflowResumeMenuItem.IsEnabled = canResume;
        OverflowPauseMenuItem.IsEnabled = canPause;
        OverflowStopMenuItem.IsEnabled = canPause;
        OverflowRemoveMenuItem.IsEnabled = hasSelection;
        OverflowOpenFileMenuItem.IsEnabled = canOpenFile;
        OverflowOpenFolderMenuItem.IsEnabled = singleSelection;
        OverflowUpdateUrlMenuItem.IsEnabled = singleSelection && !selected[0].IsTorrent;
        OverflowShowProgressMenuItem.IsEnabled = singleSelection && !selected[0].IsTorrent;

        GridResumeMenuItem.IsEnabled = canResume;
        GridPauseMenuItem.IsEnabled = canPause;
        GridStopMenuItem.IsEnabled = canPause;
        GridRemoveMenuItem.IsEnabled = hasSelection;
        GridOpenFileMenuItem.IsEnabled = canOpenFile;
        GridOpenFolderMenuItem.IsEnabled = singleSelection;
        GridCopyUrlMenuItem.IsEnabled = selected.Any(item => !string.IsNullOrWhiteSpace(item.Source));
        GridUpdateUrlMenuItem.IsEnabled = singleSelection && !selected[0].IsTorrent;
        GridShowProgressMenuItem.IsEnabled = singleSelection && !selected[0].IsTorrent;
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

    private void UpdateInterceptUi(InterceptStatus status)
    {
        var active = status.Supported && status.Enabled && status.Running && status.CATrusted && status.Port > 0;
        _interceptActive = active;
        _interceptSupported = status.Supported;
        _interceptPresent = status.CAInstalled;
        _interceptTrusted = status.CATrusted;
        _changingInterceptControls = true;
        try
        {
            if (active)
            {
                InterceptBadge.Background = (Brush)FindResource("StatusPillGreenBgBrush");
                InterceptBadge.BorderBrush = (Brush)FindResource("StatusPillGreenBorderBrush");
                InterceptBadgeDot.Fill = (Brush)FindResource("SuccessBrush");
                InterceptBadgeText.Foreground = new SolidColorBrush(Color.FromRgb(156, 232, 192));
                InterceptBadgeText.Text = "CA Trusted & Proxy Active";
                InterceptStatusText.Text = $"Intercepting Brave HTTP/HTTPS through {status.ProxyAddress}. Downloads are answered with HTTP 204 and handed straight to Splixo.";
            }
            else if (status.CAInstalled && status.CATrusted)
            {
                InterceptBadge.Background = (Brush)FindResource("StatusPillAmberBgBrush");
                InterceptBadge.BorderBrush = (Brush)FindResource("StatusPillAmberBorderBrush");
                InterceptBadgeDot.Fill = new SolidColorBrush(Color.FromRgb(245, 196, 105));
                InterceptBadgeText.Foreground = new SolidColorBrush(Color.FromRgb(245, 196, 105));
                InterceptBadgeText.Text = "Paused";
                InterceptStatusText.Text = "Splixo Root CA is trusted, but the local intercept proxy is paused. Resume to route new Brave connections through it.";
            }
            else if (status.CAInstalled)
            {
                InterceptBadge.Background = (Brush)FindResource("StatusPillAmberBgBrush");
                InterceptBadge.BorderBrush = (Brush)FindResource("StatusPillAmberBorderBrush");
                InterceptBadgeDot.Fill = new SolidColorBrush(Color.FromRgb(245, 196, 105));
                InterceptBadgeText.Foreground = new SolidColorBrush(Color.FromRgb(245, 196, 105));
                InterceptBadgeText.Text = "CA Not Trusted";
                InterceptStatusText.Text = status.Supported
                    ? "Local CA is present but not trusted in the current Windows user's Root store. Choose Install CA & Enable and accept the Windows certificate prompt."
                    : "Zero-Trace Browser Intercept is supported on Windows only.";
            }
            else
            {
                InterceptBadge.Background = new SolidColorBrush(Color.FromRgb(43, 23, 26));
                InterceptBadge.BorderBrush = new SolidColorBrush(Color.FromRgb(96, 43, 48));
                InterceptBadgeDot.Fill = (Brush)FindResource("DangerBrush");
                InterceptBadgeText.Foreground = (Brush)FindResource("DangerBrush");
                InterceptBadgeText.Text = "CA Not Installed";
                InterceptStatusText.Text = status.Supported
                    ? "Zero-Trace interception is off. Install the per-user Splixo Root CA to route Brave downloads directly into Splixo."
                    : "Zero-Trace Browser Intercept is supported on Windows only.";
            }

            InterceptToggleButton.Visibility = status.CAInstalled && status.CATrusted
                ? Visibility.Visible
                : Visibility.Collapsed;
            InterceptToggleButton.Content = active ? "Pause" : "Resume";
            InterceptErrorText.Text = status.LastError ?? "";
            InterceptErrorText.Visibility = string.IsNullOrWhiteSpace(status.LastError)
                ? Visibility.Collapsed
                : Visibility.Visible;

            if (!_interceptBypassDirty && !InterceptBypassTextBox.IsKeyboardFocused)
            {
                _updatingInterceptBypass = true;
                try
                {
                    InterceptBypassTextBox.Text = string.Join(
                        Environment.NewLine,
                        status.BypassDomains ?? new List<string>());
                }
                finally
                {
                    _updatingInterceptBypass = false;
                }
            }

            ApplyInterceptButtonStates();
        }
        finally
        {
            _changingInterceptControls = false;
        }
    }

    private void ApplyInterceptButtonStates()
    {
        InterceptInstallButton.IsEnabled = !_interceptActionRunning && _interceptSupported && !_interceptActive;
        InterceptToggleButton.IsEnabled = !_interceptActionRunning && _interceptSupported && _interceptPresent && _interceptTrusted;
        InterceptUninstallButton.IsEnabled = !_interceptActionRunning && _interceptSupported && (_interceptPresent || _interceptTrusted);
        SaveInterceptBypassButton.IsEnabled = !_interceptActionRunning && _interceptSupported;
    }

    private void InterceptBypassTextBox_TextChanged(object sender, TextChangedEventArgs e)
    {
        if (_updatingInterceptBypass || _changingInterceptControls) return;
        _interceptBypassDirty = true;
    }

    private async void InstallInterceptCA_Click(object sender, RoutedEventArgs e)
    {
        if (_interceptActionRunning) return;
        _interceptActionRunning = true;
        ApplyInterceptButtonStates();
        try
        {
            // certutil shows the native Windows Yes/No trust prompt, so use the
            // long-timeout API client.
            var status = await _api.PostLongAsync<InterceptStatus>("api/intercept/install-ca", new { });
            UpdateInterceptUi(status);
            await RefreshAsync();
        }
        catch (Exception exception) when (IsServiceException(exception))
        {
            ShowError(exception.Message);
        }
        finally
        {
            _interceptActionRunning = false;
            ApplyInterceptButtonStates();
        }
    }

    private async void UninstallInterceptCA_Click(object sender, RoutedEventArgs e)
    {
        if (_interceptActionRunning) return;
        _interceptActionRunning = true;
        ApplyInterceptButtonStates();
        try
        {
            var status = await _api.PostLongAsync<InterceptStatus>("api/intercept/uninstall-ca", new { });
            UpdateInterceptUi(status);
            await RefreshAsync();
        }
        catch (Exception exception) when (IsServiceException(exception))
        {
            ShowError(exception.Message);
        }
        finally
        {
            _interceptActionRunning = false;
            ApplyInterceptButtonStates();
        }
    }

    private async void InterceptToggle_Click(object sender, RoutedEventArgs e)
    {
        if (_interceptActionRunning) return;
        _interceptActionRunning = true;
        ApplyInterceptButtonStates();
        try
        {
            var enable = !_interceptActive;
            var status = await _api.PostLongAsync<InterceptStatus>("api/intercept/status", new { enabled = enable });
            UpdateInterceptUi(status);
            await RefreshAsync();
        }
        catch (Exception exception) when (IsServiceException(exception))
        {
            ShowError(exception.Message);
        }
        finally
        {
            _interceptActionRunning = false;
            ApplyInterceptButtonStates();
        }
    }

    private async void SaveInterceptBypass_Click(object sender, RoutedEventArgs e)
    {
        if (_interceptActionRunning) return;
        _interceptActionRunning = true;
        ApplyInterceptButtonStates();
        try
        {
            var domains = InterceptBypassTextBox.Text
                .Split([',', ';', '\r', '\n', '\t', ' '], StringSplitOptions.RemoveEmptyEntries | StringSplitOptions.TrimEntries)
                .Select(domain => domain.ToLowerInvariant())
                .Distinct(StringComparer.OrdinalIgnoreCase)
                .ToArray();
            var status = await _api.PostAsync<InterceptStatus>("api/intercept/bypass", new { bypassDomains = domains });
            _interceptBypassDirty = false;
            UpdateInterceptUi(status);
        }
        catch (Exception exception) when (IsServiceException(exception))
        {
            ShowError(exception.Message);
        }
        finally
        {
            _interceptActionRunning = false;
            ApplyInterceptButtonStates();
        }
    }

    private int[] SelectedAdapterIndices() =>
        Adapters.Where(adapter => adapter.IsSelected).Select(adapter => adapter.InterfaceIndex).ToArray();

    private async void AddUrl_Click(object sender, RoutedEventArgs e) => await OpenAddUrlDialogAsync();

    private void YouTube_Click(object sender, RoutedEventArgs e)
    {
        var window = new YouTubeDownloadWindow(_api);
        window.Show();
    }

    private async Task OpenAddUrlDialogAsync(string? initialSource = null)
    {
        try
        {
            var indices = SelectedAdapterIndices();
            if (indices.Length == 0)
            {
                ShowError("Select at least one active network adapter first.");
                return;
            }

            var defaultDir = "";
            try
            {
                var location = await _api.GetAsync<JsonElement>("api/download-location");
                if (location.TryGetProperty("directory", out var dirElement))
                    defaultDir = dirElement.GetString() ?? "";
            }
            catch
            {
                // Fall back to user Downloads directory inside DownloadFileInfoWindow.
            }

            var initialUrl = initialSource ?? "";
            if (string.IsNullOrWhiteSpace(initialUrl))
            {
                try
                {
                    if (System.Windows.Clipboard.ContainsText())
                    {
                        var clip = System.Windows.Clipboard.GetText().Trim();
                        if (clip.StartsWith("http://", StringComparison.OrdinalIgnoreCase) ||
                            clip.StartsWith("https://", StringComparison.OrdinalIgnoreCase) ||
                            clip.StartsWith("magnet:", StringComparison.OrdinalIgnoreCase))
                            initialUrl = clip;
                    }
                }
                catch
                {
                    // Clipboard may be locked by another application.
                }
            }

            var dialog = new DownloadFileInfoWindow(_api, indices, _preferences, defaultDir, initialUrl) { Owner = this };
            dialog.Closed += (_, _) => UpdateActionStates();
            if (dialog.ShowDialog() != true || dialog.Result is not { } info)
                return;

            if (info.RememberCategoryFolder && !string.IsNullOrWhiteSpace(info.OutputDirectory))
            {
                _preferences.CategoryFolders[info.Category] = info.OutputDirectory;
                WindowsPreferences.Save(_preferences);
            }

            await AddSourceAsync(
                info.Source,
                forceTorrent: false,
                filename: info.Filename,
                outputDirectory: info.OutputDirectory,
                downloadLater: info.DownloadLater);
        }
        finally
        {
            UpdateActionStates();
        }
    }

    private async void AddTorrent_Click(object sender, RoutedEventArgs e) => await OpenAddTorrentDialogAsync();

    private async Task OpenAddTorrentDialogAsync(string? initialSource = null)
    {
        try
        {
            var source = PromptForSource("Add Torrent", "Enter a magnet link or URL to a .torrent file:", initialSource ?? "");
            if (string.IsNullOrWhiteSpace(source)) return;
            if (!IsTorrentSource(source.Trim()))
            {
                ShowError("Use a magnet link or an HTTP(S) URL ending in .torrent.");
                return;
            }
            await AddSourceAsync(source.Trim(), forceTorrent: true);
        }
        finally
        {
            UpdateActionStates();
        }
    }

    private string? PromptForSource(string title, string prompt, string initialValue = "")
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
        WindowThemeHelper.ApplyDarkTitleBar(dialog);
        var root = new Grid { Margin = new Thickness(18) };
        root.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        root.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        root.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        var label = new TextBlock { Text = prompt, Foreground = (Brush)FindResource("InkBrush"), Margin = new Thickness(0, 0, 0, 8) };
        var textBox = new TextBox { Text = initialValue, VerticalContentAlignment = VerticalAlignment.Center };
        Grid.SetRow(textBox, 1);
        var buttons = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right, Margin = new Thickness(0, 12, 0, 0) };
        var cancel = new Button { Content = "Cancel", MinWidth = 82, Margin = new Thickness(0, 0, 8, 0), IsCancel = true };
        var add = new Button { Content = "Submit", MinWidth = 82, IsDefault = true };
        add.Click += (_, _) => dialog.DialogResult = true;
        buttons.Children.Add(cancel);
        buttons.Children.Add(add);
        Grid.SetRow(buttons, 2);
        root.Children.Add(label);
        root.Children.Add(textBox);
        root.Children.Add(buttons);
        dialog.Content = root;
        dialog.Closed += (_, _) => UpdateActionStates();
        dialog.Loaded += (_, _) =>
        {
            textBox.Focus();
            textBox.SelectAll();
        };
        return dialog.ShowDialog() == true ? textBox.Text : null;
    }

    private async Task AddSourceAsync(
        string source,
        bool forceTorrent,
        string filename = "",
        string outputDirectory = "",
        bool downloadLater = false)
    {
        var startAttempted = false;
        try
        {
            var indices = SelectedAdapterIndices();
            if (indices.Length == 0)
                throw new InvalidOperationException("Select at least one active network adapter first.");

            var isTorrent = forceTorrent || IsTorrentSource(source);
            DownloadSnapshot? createdDownload = null;
            startAttempted = true;
            try
            {
                if (isTorrent)
                {
                    await _api.PostAsync<TorrentSnapshot>("api/torrents", new { source, interfaceIndices = indices });
                }
                else
                {
                    createdDownload = await _api.PostAsync<DownloadSnapshot>("api/downloads", new
                    {
                        url = source,
                        interfaceIndices = indices,
                        filename,
                        outputDirectory,
                        downloadLater
                    });
                }
            }
            catch (SplixoApiException exception) when (exception.Duplicates is { Count: > 0 } matches)
            {
                createdDownload = await ResolveDuplicateConflictAsync(
                    source, isTorrent, indices, matches, filename, outputDirectory, downloadLater);
            }
            startAttempted = false;
            ClearError();
            await RefreshAsync();
            if (!downloadLater && createdDownload is not null && _preferences.ShowProgressWindowOnStart)
                OpenProgressWindow(createdDownload.Id);
        }
        catch (Exception exception) when (IsServiceException(exception))
        {
            if (startAttempted)
                _sounds.Play(DownloadSoundKind.Failure);
            ShowError(exception.Message);
        }
    }

    private async Task<DownloadSnapshot?> ResolveDuplicateConflictAsync(
        string source,
        bool isTorrent,
        int[] indices,
        IReadOnlyList<DownloadSnapshot> matches,
        string filename,
        string outputDirectory,
        bool downloadLater)
    {
        DuplicateChoice choice;
        DownloadSnapshot? match;
        if (Enum.TryParse<DuplicateChoice>(_preferences.RememberedDuplicateAction, out var remembered) &&
            remembered != DuplicateChoice.None &&
            matches.Count > 0)
        {
            match = matches[0];
            choice = remembered;
            if (choice == DuplicateChoice.Overwrite &&
                (isTorrent || string.Equals(match.Kind, "torrent", StringComparison.OrdinalIgnoreCase) || match.State != "completed"))
            {
                choice = DuplicateChoice.ResumeOrShowComplete;
            }
        }
        else
        {
            var dialog = new DuplicateConflictWindow(matches, source, isTorrent) { Owner = this };
            if (dialog.ShowDialog() != true || dialog.SelectedMatch is not { } selected)
                return null;
            match = selected;
            choice = dialog.Choice;
            if (dialog.RememberChoice)
                await SaveRememberedDuplicateChoiceAsync(choice.ToString());
        }

        switch (choice)
        {
            case DuplicateChoice.AddCopy:
                if (isTorrent)
                {
                    await _api.PostAsync<TorrentSnapshot>("api/torrents", new
                    {
                        source,
                        interfaceIndices = indices,
                        allowDuplicate = true
                    });
                    return null;
                }
                return await _api.PostAsync<DownloadSnapshot>("api/downloads", new
                {
                    url = source,
                    interfaceIndices = indices,
                    filename,
                    outputDirectory,
                    downloadLater,
                    allowDuplicate = true
                });
            case DuplicateChoice.Overwrite:
                return await _api.PostAsync<DownloadSnapshot>("api/downloads", new
                {
                    url = source,
                    interfaceIndices = indices,
                    filename,
                    outputDirectory,
                    downloadLater,
                    replaceId = match.Id
                });
            case DuplicateChoice.ResumeOrShowComplete:
                var matchIsTorrent = string.Equals(match.Kind, "torrent", StringComparison.OrdinalIgnoreCase);
                if (match.State == "completed")
                {
                    var openComplete = ShowModalMessage(
                        $"\"{match.Name}\" is already downloaded.\n\nLocation: {match.Location}\n\nOpen the containing folder now?",
                        "Download complete", MessageWindowButtonSet.YesNo, MessageWindowIcon.Information);
                    if (openComplete == MessageBoxResult.Yes)
                    {
                        var actionPath = matchIsTorrent ? "api/torrents/action" : "api/downloads/action";
                        await _api.PostAsync(actionPath, new { id = match.Id, action = "open-folder" });
                    }
                    return null;
                }
                if (match.State is "downloading" or "resuming" or "verifying" or "metadata")
                {
                    return matchIsTorrent ? null : match;
                }
                if (matchIsTorrent)
                {
                    await _api.PostAsync<TorrentSnapshot>("api/torrents/resume", new
                    {
                        id = match.Id,
                        interfaceIndices = indices
                    });
                    return null;
                }
                if (string.Equals(match.Source, source, StringComparison.OrdinalIgnoreCase))
                {
                    return await _api.PostAsync<DownloadSnapshot>("api/downloads/resume", new
                    {
                        id = match.Id,
                        interfaceIndices = indices
                    });
                }
                return await _api.PostAsync<DownloadSnapshot>("api/downloads/refresh", new
                {
                    id = match.Id,
                    url = source,
                    interfaceIndices = indices
                });
            default:
                return null;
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
        var selected = SelectedTransfers().Where(CanResumeTransfer).ToList();
        if (selected.Count == 0) return;
        await RunActionAsync(async () =>
        {
            var errors = new List<string>();
            var indices = SelectedAdapterIndices();
            foreach (var transfer in selected)
            {
                try
                {
                    if (transfer.IsTorrent)
                        await _api.PostAsync<TorrentSnapshot>("api/torrents/resume", new { id = transfer.Id, interfaceIndices = indices });
                    else
                        await _api.PostAsync<DownloadSnapshot>("api/downloads/resume", new { id = transfer.Id, interfaceIndices = indices });
                }
                catch (Exception exception) when (IsServiceException(exception))
                {
                    errors.Add($"{transfer.Name}: {exception.Message}");
                }
            }
            if (errors.Count > 0)
                throw new InvalidOperationException(errors[0] + (errors.Count > 1 ? $" (+{errors.Count - 1} more)" : ""));
        });
        UpdateActionStates();
    }

    private async void Pause_Click(object sender, RoutedEventArgs e) => await CancelSelectedAsync();
    private async void Stop_Click(object sender, RoutedEventArgs e) => await CancelSelectedAsync();

    private async Task CancelSelectedAsync()
    {
        var selected = SelectedTransfers().Where(item => item.IsActiveTransfer).ToList();
        if (selected.Count == 0) return;
        var errors = new List<string>();
        foreach (var transfer in selected)
        {
            try
            {
                NoteManualCancel(transfer.Id);
                await _api.PostAsync(transfer.IsTorrent
                    ? "api/torrents/cancel"
                    : "api/downloads/cancel", new { id = transfer.Id });
            }
            catch (Exception exception) when (IsServiceException(exception))
            {
                errors.Add($"{transfer.Name}: {exception.Message}");
            }
        }
        if (errors.Count > 0)
            ShowError(errors[0] + (errors.Count > 1 ? $" (+{errors.Count - 1} more)" : ""));
        else
            ClearError();
        await RefreshAsync();
        UpdateActionStates();
    }

    private async void Remove_Click(object sender, RoutedEventArgs e) => await RemoveSelectedAsync(deleteFilesForced: false);

    private async Task RemoveSelectedAsync(bool deleteFilesForced)
    {
        var selected = SelectedTransfers();
        if (selected.Count == 0) return;

        MessageBoxResult choice;
        if (deleteFilesForced)
        {
            choice = ShowModalMessage(
                $"Permanently delete the downloaded files for {selected.Count} selected transfer(s) and remove them from Splixo?",
                "Delete transfers and files", MessageWindowButtonSet.YesNo, MessageWindowIcon.Warning,
                new MessageWindowButtonLabels("Delete Files", "Cancel"), destructivePrimary: true);
            if (choice != MessageBoxResult.Yes) return;
        }
        else
        {
            choice = ShowModalMessage(
                selected.Count == 1
                    ? "Remove this transfer from Splixo?\n\nDelete Files: remove the transfer and delete downloaded files\nKeep Files: remove the transfer but keep downloaded files"
                    : $"Remove {selected.Count} selected transfers from Splixo?\n\nDelete Files: remove the transfers and delete downloaded files\nKeep Files: remove the transfers but keep downloaded files",
                "Remove transfer", MessageWindowButtonSet.YesNoCancel, MessageWindowIcon.Warning,
                new MessageWindowButtonLabels("Delete Files", "Keep Files", "Cancel"), destructivePrimary: true);
            if (choice is MessageBoxResult.Cancel or MessageBoxResult.None) return;
        }

        var deleteFiles = deleteFilesForced || choice == MessageBoxResult.Yes;
        var errors = new List<string>();
        try
        {
            var active = selected.Where(item => item.IsActiveTransfer).ToList();
            foreach (var transfer in active)
            {
                try
                {
                    NoteManualCancel(transfer.Id);
                    await _api.PostAsync(transfer.IsTorrent ? "api/torrents/cancel" : "api/downloads/cancel", new { id = transfer.Id });
                }
                catch (Exception exception) when (IsServiceException(exception))
                {
                    errors.Add($"{transfer.Name}: {exception.Message}");
                }
            }
            if (active.Count > 0)
            {
                for (var attempt = 0; attempt < 8; attempt++)
                {
                    await Task.Delay(350);
                    await RefreshAsync();
                    if (!active.Any(item => _transferItems.TryGetValue(item.Identity, out var current) && current.IsActiveTransfer))
                        break;
                }
            }
            foreach (var transfer in selected)
            {
                try
                {
                    await _api.PostAsync(transfer.IsTorrent ? "api/torrents/discard" : "api/downloads/discard",
                        new { id = transfer.Id, deleteFiles });
                }
                catch (Exception exception) when (IsServiceException(exception))
                {
                    errors.Add($"{transfer.Name}: {exception.Message}");
                }
            }
        }
        finally
        {
            await RefreshAsync();
            UpdateActionStates();
        }
        if (errors.Count > 0)
            ShowError(errors[0] + (errors.Count > 1 ? $" (+{errors.Count - 1} more)" : ""));
        else
            ClearError();
    }

    private async Task RunActionAsync(Func<Task> action)
    {
        try
        {
            await action();
            ClearError();
            await RefreshAsync();
        }
        catch (Exception exception) when (IsServiceException(exception))
        {
            ShowError(exception.Message);
        }
    }

    private void ClearError()
    {
        _errorExpiresAt = DateTime.MinValue;
        ErrorText.Visibility = Visibility.Collapsed;
    }

    private void ShowError(string message)
    {
        ErrorText.Text = message;
        ErrorText.ToolTip = message;
        ErrorText.Visibility = Visibility.Visible;
        _errorExpiresAt = DateTime.UtcNow.AddSeconds(12);
    }

    private void SetDialogScrimVisible(bool visible) =>
        DialogScrim.Visibility = visible ? Visibility.Visible : Visibility.Collapsed;

    private MessageBoxResult ShowModalMessage(string message, string title,
        MessageWindowButtonSet buttons = MessageWindowButtonSet.Ok,
        MessageWindowIcon icon = MessageWindowIcon.None,
        MessageWindowButtonLabels? labels = null,
        bool destructivePrimary = false)
    {
        // Scrim and dialog close together via Closing, and are guaranteed hidden before any VisibleTransfers mutation.
        SetDialogScrimVisible(true);
        try
        {
            return SplixoMessageWindow.Show(this, message, title, buttons, icon, labels, destructivePrimary,
                () => SetDialogScrimVisible(false));
        }
        finally
        {
            SetDialogScrimVisible(false);
        }
    }

    private async Task LoadRememberedDuplicateChoiceAsync()
    {
        try
        {
            var preferences = await _api.GetOptionalAsync<DuplicatePreferences>("api/preferences");
            if (preferences is null) return;
            var action = preferences.RememberedDuplicateAction.Trim();
            if (action.Length > 0 &&
                (!Enum.TryParse<DuplicateChoice>(action, out var parsed) || parsed == DuplicateChoice.None))
                return;
            _preferences.RememberedDuplicateAction = action.Length > 0 ? action : null;
            WindowsPreferences.Save(_preferences);
        }
        catch (Exception exception) when (IsServiceException(exception))
        {
            // Keep the locally remembered choice when the service is unavailable or older.
        }
    }

    private async Task SaveRememberedDuplicateChoiceAsync(string? action)
    {
        _preferences.RememberedDuplicateAction = action;
        WindowsPreferences.Save(_preferences);
        try
        {
            await _api.PostAsync("api/preferences", new { rememberedDuplicateAction = action ?? "" });
        }
        catch (Exception exception) when (IsServiceException(exception))
        {
            // The choice still applies to this Windows UI; retry sync on the next change.
        }
    }

    private async Task CheckPendingBrowserDuplicatePromptAsync()
    {
        var prompt = await _api.GetOptionalAsync<BrowserDuplicatePrompt>("api/browser-downloads/prompt?claim=1");
        if (prompt is null || string.IsNullOrWhiteSpace(prompt.Id) ||
            !string.Equals(prompt.Status, "claimed", StringComparison.OrdinalIgnoreCase))
            return;

        var matches = prompt.Duplicates ?? [];
        DuplicateChoice choice;
        DownloadSnapshot? match;
        if (matches.Count > 0 &&
            Enum.TryParse<DuplicateChoice>(_preferences.RememberedDuplicateAction, out var remembered) &&
            remembered != DuplicateChoice.None)
        {
            match = matches[0];
            choice = remembered;
            if (choice == DuplicateChoice.Overwrite &&
                match.State != "completed")
                choice = DuplicateChoice.ResumeOrShowComplete;
        }
        else
        {
            var dialog = new DuplicateConflictWindow(
                matches,
                string.IsNullOrWhiteSpace(prompt.Filename) ? prompt.Url : prompt.Filename,
                false)
            {
                Owner = this
            };
            if (dialog.ShowDialog() != true)
            {
                await _api.PostAsync("api/browser-downloads/prompt", new BrowserDuplicateResolution
                {
                    Id = prompt.Id,
                    Action = "cancel"
                });
                return;
            }
            choice = dialog.Choice;
            match = dialog.SelectedMatch ?? (matches.Count > 0 ? matches[0] : null);
            if (dialog.RememberChoice)
                await SaveRememberedDuplicateChoiceAsync(choice.ToString());
        }

        var resolution = new BrowserDuplicateResolution
        {
            Id = prompt.Id,
            MatchId = match?.Id ?? "",
            Action = choice switch
            {
                DuplicateChoice.AddCopy => "add",
                DuplicateChoice.Overwrite => "overwrite",
                DuplicateChoice.ResumeOrShowComplete => "resume",
                _ => "cancel"
            }
        };
        await _api.PostAsync("api/browser-downloads/prompt", resolution);
        await RefreshAsync();
    }

    private async Task CheckPendingBrowserDuplicateNoticeAsync()
    {
        var notice = await _api.GetOptionalAsync<BrowserDuplicateNotice>("api/browser-downloads/pending");
        if (notice is null) return;
        var name = string.IsNullOrWhiteSpace(notice.Name)
            ? (notice.Kind == "torrent" ? "Torrent" : "Download")
            : notice.Name;
        var message = notice.Action switch
        {
            "already_completed" => $"{name} is already complete in Splixo.",
            "resumed" => $"Resumed {name} in Splixo.",
            _ => $"{name} is already active in Splixo."
        };
        _trayIcon?.ShowBalloonTip(4000, "Duplicate browser download", message, Forms.ToolTipIcon.Info);
    }

    private void TransferGrid_MouseDoubleClick(object sender, System.Windows.Input.MouseButtonEventArgs e)
    {
        if (TransferGrid.SelectedItem is TransferViewModel transfer)
            _ = OpenOrResumeTransferAsync(transfer);
    }

    private void ShowProgressWindow_Click(object sender, RoutedEventArgs e)
    {
        var selected = SelectedTransfers();
        if (selected.Count != 1 || selected[0].IsTorrent)
        {
            ShowError("Select an HTTP download to view its live progress window.");
            return;
        }
        OpenProgressWindow(selected[0].Id);
    }

    private void OpenProgressWindow(string downloadId)
    {
        if (_progressWindows.TryGetValue(downloadId, out var existing))
        {
            existing.RestoreAndFocus();
            return;
        }

        var window = new DownloadProgressWindow(
            _api,
            downloadId,
            SelectedAdapterIndices,
            () => _exiting,
            NoteManualCancel);
        window.Closed += (_, _) => _progressWindows.Remove(downloadId);
        _progressWindows[downloadId] = window;
        window.Show();
    }

    private void ToggleShowProgressOnStart_Click(object sender, RoutedEventArgs e)
    {
        _preferences.ShowProgressWindowOnStart = ShowProgressOnStartMenuItem.IsChecked;
        WindowsPreferences.Save(_preferences);
    }

    private void EnableDownloadSounds_Changed(object sender, RoutedEventArgs e)
    {
        if (EnableDownloadSoundsCheckBox is null) return;
        _preferences.EnableDownloadSounds = EnableDownloadSoundsCheckBox.IsChecked == true;
        _sounds.Enabled = _preferences.EnableDownloadSounds;
        WindowsPreferences.Save(_preferences);
    }

    private void AutoStart_Changed(object sender, RoutedEventArgs e)
    {
        if (_suppressAutoStartHandler || AutoStartCheckBox is null) return;

        var enabled = AutoStartCheckBox.IsChecked == true;
        if (!AutoStartHelper.SetEnabled(enabled))
        {
            _suppressAutoStartHandler = true;
            AutoStartCheckBox.IsChecked = !enabled;
            _suppressAutoStartHandler = false;
            ShowError("Windows could not update the sign-in startup setting.");
            return;
        }

        _preferences.StartOnWindowsLogin = enabled;
        WindowsPreferences.Save(_preferences);
    }

    private void TestStartSound_Click(object sender, RoutedEventArgs e) => _sounds.Play(DownloadSoundKind.Start);
    private void TestCompleteSound_Click(object sender, RoutedEventArgs e) => _sounds.Play(DownloadSoundKind.Complete);
    private void TestFailureSound_Click(object sender, RoutedEventArgs e) => _sounds.Play(DownloadSoundKind.Failure);

    private async void ResetDuplicateChoice_Click(object sender, RoutedEventArgs e)
    {
        await SaveRememberedDuplicateChoiceAsync(null);
        _trayIcon?.ShowBalloonTip(3000, "Splixo", "Duplicate download prompt has been re-enabled.", Forms.ToolTipIcon.Info);
    }

    private async void RefreshUrl_Click(object sender, RoutedEventArgs e)
    {
        var selected = SelectedTransfers();
        if (selected.Count != 1 || selected[0].IsTorrent)
        {
            ShowError("Select a paused or failed HTTP download to update its URL.");
            return;
        }
        var transfer = selected[0];
        var updatedUrl = PromptForSource("Update download URL", "Enter the refreshed download URL:", transfer.Source);
        if (string.IsNullOrWhiteSpace(updatedUrl)) return;
        var indices = SelectedAdapterIndices();
        if (indices.Length == 0)
        {
            ShowError("Select at least one active network adapter first.");
            return;
        }
        await RunActionAsync(() => _api.PostAsync<DownloadSnapshot>("api/downloads/refresh", new
        {
            id = transfer.Id,
            url = updatedUrl.Trim(),
            interfaceIndices = indices
        }));
    }

    private async void OpenFile_Click(object sender, RoutedEventArgs e)
    {
        var selected = SelectedTransfers();
        if (selected.Count != 1)
        {
            ShowError("Select a single transfer to open its file.");
            return;
        }
        var transfer = selected[0];
        var path = transfer.IsTorrent ? "api/torrents/action" : "api/downloads/action";
        await RunActionAsync(() => _api.PostAsync(path, new { id = transfer.Id, action = "open" }));
        UpdateActionStates();
    }

    private async void OpenFolder_Click(object sender, RoutedEventArgs e)
    {
        var selected = SelectedTransfers();
        if (selected.Count != 1)
        {
            ShowError("Select a single transfer to open its containing folder.");
            return;
        }
        var transfer = selected[0];
        var path = transfer.IsTorrent ? "api/torrents/action" : "api/downloads/action";
        await RunActionAsync(() => _api.PostAsync(path, new { id = transfer.Id, action = "open-folder" }));
        UpdateActionStates();
    }

    private static bool IsTextInputElement(DependencyObject? element)
    {
        while (element is not null)
        {
            if (element is TextBox or PasswordBox or System.Windows.Controls.RichTextBox or System.Windows.Controls.ComboBox { IsEditable: true })
                return true;
            element = VisualTreeHelper.GetParent(element);
        }
        return false;
    }

    private static T? FindAncestor<T>(DependencyObject? element) where T : DependencyObject
    {
        while (element is not null)
        {
            if (element is T match) return match;
            element = VisualTreeHelper.GetParent(element);
        }
        return null;
    }

    private static bool IsFocusOnActionControl(DependencyObject? element) =>
        FindAncestor<System.Windows.Controls.Primitives.ButtonBase>(element) is not null ||
        FindAncestor<System.Windows.Controls.MenuItem>(element) is not null ||
        FindAncestor<TabItem>(element) is not null ||
        FindAncestor<Expander>(element) is not null ||
        FindAncestor<Slider>(element) is not null ||
        FindAncestor<DataGridColumnHeader>(element) is not null;

    private static bool IsInElement(DependencyObject? element, DependencyObject container)
    {
        while (element is not null)
        {
            if (ReferenceEquals(element, container)) return true;
            element = VisualTreeHelper.GetParent(element);
        }
        return false;
    }

    private bool CloseOpenPopups()
    {
        var closed = false;
        if (AppOverflowMenu.IsOpen) { AppOverflowMenu.IsOpen = false; closed = true; }
        if (TransferGrid.ContextMenu is { IsOpen: true } gridMenu) { gridMenu.IsOpen = false; closed = true; }
        WalkPopups(this);
        return closed;

        void WalkPopups(DependencyObject node)
        {
            for (var i = 0; i < VisualTreeHelper.GetChildrenCount(node); i++)
            {
                var child = VisualTreeHelper.GetChild(node, i);
                if (child is System.Windows.Controls.Primitives.Popup { IsOpen: true } popup)
                {
                    popup.IsOpen = false;
                    closed = true;
                }
                WalkPopups(child);
            }
        }
    }

    private void Window_PreviewKeyDown(object sender, System.Windows.Input.KeyEventArgs e)
    {
        var focused = System.Windows.Input.Keyboard.FocusedElement as DependencyObject;
        if (IsTextInputElement(focused))
        {
            // Text-entry safety: let all editing keys pass through untouched.
            if (e.Key == System.Windows.Input.Key.Escape)
            {
                if (CloseOpenPopups())
                {
                    e.Handled = true;
                    return;
                }
                if (IsInElement(focused, TransferSearchBox) && !string.IsNullOrEmpty(TransferSearchBox.Text))
                    TransferSearchBox.Clear();
                if (TransferWorkspace.Visibility == Visibility.Visible)
                    TransferGrid.Focus();
                e.Handled = true;
                return;
            }
            if (e.Key == System.Windows.Input.Key.Enter && IsInElement(focused, TransferSearchBox))
            {
                // Search is live; Enter applies it by moving focus back to the result grid (no-op when 0 rows match).
                if (VisibleTransfers.Count == 0)
                    TransferGrid.SelectedItems.Clear();
                else if (TransferWorkspace.Visibility == Visibility.Visible)
                {
                    TransferGrid.Focus();
                    if (TransferGrid.SelectedItem is null)
                    {
                        TransferGrid.SelectedIndex = 0;
                        TransferGrid.ScrollIntoView(TransferGrid.SelectedItem);
                    }
                }
                e.Handled = true;
            }
            return;
        }

        var ctrl = (System.Windows.Input.Keyboard.Modifiers & System.Windows.Input.ModifierKeys.Control) == System.Windows.Input.ModifierKeys.Control;
        var alt = (System.Windows.Input.Keyboard.Modifiers & System.Windows.Input.ModifierKeys.Alt) == System.Windows.Input.ModifierKeys.Alt;
        var shift = (System.Windows.Input.Keyboard.Modifiers & System.Windows.Input.ModifierKeys.Shift) == System.Windows.Input.ModifierKeys.Shift;
        var noMods = !ctrl && !alt && !shift;

        if (e.Key == System.Windows.Input.Key.Escape && !ctrl && !alt)
        {
            if (CloseOpenPopups())
            {
                e.Handled = true;
                return;
            }
            if (!string.IsNullOrEmpty(TransferSearchBox.Text))
            {
                TransferSearchBox.Clear();
                if (TransferWorkspace.Visibility == Visibility.Visible)
                    TransferGrid.Focus();
                e.Handled = true;
                return;
            }
            if (TransferGrid.SelectedItems.Count > 0)
            {
                TransferGrid.SelectedItems.Clear();
                UpdateActionStates();
                e.Handled = true;
            }
            return;
        }

        if (ctrl && !alt)
        {
            switch (e.Key)
            {
                case System.Windows.Input.Key.A:
                    if (VisibleTransfers.Count == 0) return;
                    TransferGrid.SelectAll();
                    TransferGrid.Focus();
                    UpdateActionStates();
                    e.Handled = true;
                    return;
                case System.Windows.Input.Key.C:
                    if (SelectedTransfers().Count == 0) return;
                    CopySelectedUrls();
                    e.Handled = true;
                    return;
                case System.Windows.Input.Key.V:
                    if (TryHandlePasteUrl()) e.Handled = true;
                    return;
                case System.Windows.Input.Key.F:
                    TransferSearchBox.Focus();
                    TransferSearchBox.SelectAll();
                    e.Handled = true;
                    return;
                case System.Windows.Input.Key.N:
                case System.Windows.Input.Key.U:
                    _ = OpenAddUrlDialogAsync();
                    e.Handled = true;
                    return;
                case System.Windows.Input.Key.O:
                case System.Windows.Input.Key.T:
                    _ = OpenAddTorrentDialogAsync();
                    e.Handled = true;
                    return;
                case System.Windows.Input.Key.OemComma:
                    ShowNetworkWorkspace();
                    e.Handled = true;
                    return;
                case System.Windows.Input.Key.M:
                    if (SelectedTransfers().Count == 0) return;
                    MoveTo_Click(this, new RoutedEventArgs());
                    e.Handled = true;
                    return;
            }
            return;
        }

        if (alt && e.Key == System.Windows.Input.Key.Enter)
        {
            if (SelectedTransfers().Count == 0) return;
            _inspectorCollapsedByUser = false;
            _forceExpandWhenEmpty = false;
            RefreshInspectorState();
            InspectorTabs.Focus();
            e.Handled = true;
            return;
        }

        if (!ctrl && !alt && e.Key == System.Windows.Input.Key.F5)
        {
            _ = RefreshAsync(force: true);
            e.Handled = true;
            return;
        }

        if (!ctrl && !alt && ((shift && e.Key == System.Windows.Input.Key.F10) || e.Key == System.Windows.Input.Key.Apps))
        {
            if (!OpenRowContextMenu()) return;
            e.Handled = true;
            return;
        }

        if (!ctrl && !alt && e.Key == System.Windows.Input.Key.Delete)
        {
            if (SelectedTransfers().Count == 0) return;
            _ = RemoveSelectedAsync(deleteFilesForced: shift);
            e.Handled = true;
            return;
        }

        var transfersVisible = TransferWorkspace.Visibility == Visibility.Visible;
        if (noMods && transfersVisible && e.Key == System.Windows.Input.Key.Space &&
            !IsFocusOnActionControl(focused))
        {
            var selected = SelectedTransfers();
            if (selected.Count == 0) return;
            _ = TogglePauseResumeAsync(selected);
            e.Handled = true;
            return;
        }

        if (noMods && transfersVisible && e.Key == System.Windows.Input.Key.Enter &&
            !IsFocusOnActionControl(focused))
        {
            var selected = SelectedTransfers();
            if (selected.Count != 1) return;
            _ = OpenOrResumeTransferAsync(selected[0]);
            e.Handled = true;
        }
    }

    private void CopySelectedUrls()
    {
        var links = SelectedTransfers()
            .Select(item => item.Source)
            .Where(source => !string.IsNullOrWhiteSpace(source))
            .ToArray();
        if (links.Length == 0)
        {
            ShowError("Selected transfers have no URL or magnet link to copy.");
            return;
        }
        try
        {
            System.Windows.Clipboard.SetText(string.Join(Environment.NewLine, links));
        }
        catch (Exception exception)
        {
            ShowError("Could not copy to clipboard: " + exception.Message);
        }
    }

    private bool TryHandlePasteUrl()
    {
        string text;
        try
        {
            text = System.Windows.Clipboard.ContainsText() ? System.Windows.Clipboard.GetText().Trim() : "";
        }
        catch (Exception exception)
        {
            ShowError("Could not read clipboard: " + exception.Message);
            return true;
        }
        if (text.StartsWith("magnet:", StringComparison.OrdinalIgnoreCase))
        {
            _ = OpenAddTorrentDialogAsync(text);
            return true;
        }
        if (text.StartsWith("http://", StringComparison.OrdinalIgnoreCase) ||
            text.StartsWith("https://", StringComparison.OrdinalIgnoreCase))
        {
            if (text.EndsWith(".torrent", StringComparison.OrdinalIgnoreCase))
                _ = OpenAddTorrentDialogAsync(text);
            else
                _ = OpenAddUrlDialogAsync(text);
            return true;
        }
        return false;
    }

    private async Task TogglePauseResumeAsync(IReadOnlyList<TransferViewModel> transfers)
    {
        var errors = new List<string>();
        var indices = SelectedAdapterIndices();
        foreach (var transfer in transfers)
        {
            try
            {
                if (transfer.IsActiveTransfer)
                {
                    NoteManualCancel(transfer.Id);
                    await _api.PostAsync(transfer.IsTorrent ? "api/torrents/cancel" : "api/downloads/cancel", new { id = transfer.Id });
                }
                else
                {
                    await _api.PostAsync(transfer.IsTorrent ? "api/torrents/resume" : "api/downloads/resume",
                        new { id = transfer.Id, interfaceIndices = indices });
                }
            }
            catch (Exception exception) when (IsServiceException(exception))
            {
                errors.Add($"{transfer.Name}: {exception.Message}");
            }
        }
        if (errors.Count > 0)
            ShowError(errors[0] + (errors.Count > 1 ? $" (+{errors.Count - 1} more)" : ""));
        else
            ClearError();
        await RefreshAsync();
        UpdateActionStates();
    }

    private async Task OpenOrResumeTransferAsync(TransferViewModel transfer)
    {
        if (CanResumeTransfer(transfer))
        {
            await TogglePauseResumeAsync([transfer]);
            return;
        }
        if (!transfer.IsCompleted && !transfer.IsTorrent)
        {
            OpenProgressWindow(transfer.Id);
            return;
        }
        if (!transfer.IsCompleted)
        {
            ShowError("This torrent is not ready to open yet.");
            return;
        }

        var path = transfer.IsTorrent ? "api/torrents/action" : "api/downloads/action";
        try
        {
            await _api.PostAsync(path, new { id = transfer.Id, action = "open" });
            ClearError();
        }
        catch (Exception exception) when (IsServiceException(exception))
        {
            // Missing or folder-backed download: reveal its containing folder instead.
            try
            {
                await _api.PostAsync(path, new { id = transfer.Id, action = "open-folder" });
                ClearError();
            }
            catch (Exception folderException) when (IsServiceException(folderException))
            {
                ShowError(exception.Message);
            }
        }
        await RefreshAsync();
        UpdateActionStates();
    }

    private bool OpenRowContextMenu()
    {
        var menu = TransferGrid.ContextMenu;
        if (menu is null) return false;
        UpdateActionStates();
        if (TransferGrid.SelectedItem is { } selected &&
            TransferGrid.ItemContainerGenerator.ContainerFromItem(selected) is DataGridRow row)
            menu.PlacementTarget = row;
        else
            menu.PlacementTarget = TransferGrid;
        menu.Placement = PlacementMode.Bottom;
        menu.IsOpen = true;
        return menu.IsOpen;
    }

    private void TransferGrid_PreviewMouseRightButtonDown(object sender, System.Windows.Input.MouseButtonEventArgs e)
    {
        var row = FindAncestor<DataGridRow>(e.OriginalSource as DependencyObject);
        if (row?.Item is not TransferViewModel transfer) return;
        if (!TransferGrid.SelectedItems.Contains(transfer))
        {
            TransferGrid.SelectedItems.Clear();
            TransferGrid.SelectedItems.Add(transfer);
            UpdateActionStates();
        }
    }

    private void TransferGrid_ContextMenuOpening(object sender, ContextMenuEventArgs e) => UpdateActionStates();

    private void CopyUrl_Click(object sender, RoutedEventArgs e) => CopySelectedUrls();

    private async void MoveTo_Click(object sender, RoutedEventArgs e)
    {
        var selected = SelectedTransfers();
        if (selected.Count == 0) return;
        try
        {
            var defaultFolder = "";
            try
            {
                var location = await _api.GetAsync<JsonElement>("api/download-location");
                if (location.TryGetProperty("directory", out var dirElement))
                    defaultFolder = dirElement.GetString() ?? "";
            }
            catch
            {
                // Fall back to user Downloads folder below.
            }
            if (!Directory.Exists(defaultFolder))
                defaultFolder = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.UserProfile), "Downloads");

            using var dialog = new Forms.FolderBrowserDialog
            {
                SelectedPath = defaultFolder,
                Description = "Move selected transfers to..."
            };
            UpdateActionStates();
            if (dialog.ShowDialog() != Forms.DialogResult.OK || string.IsNullOrWhiteSpace(dialog.SelectedPath))
                return;

            var target = dialog.SelectedPath;
            var moved = 0;
            var errors = new List<string>();
            foreach (var transfer in selected)
            {
                try
                {
                    if (transfer.IsActiveTransfer)
                    {
                        NoteManualCancel(transfer.Id);
                        await _api.PostAsync(transfer.IsTorrent ? "api/torrents/cancel" : "api/downloads/cancel", new { id = transfer.Id });
                        for (var attempt = 0; attempt < 8; attempt++)
                        {
                            await Task.Delay(250);
                            await RefreshAsync();
                            if (!_transferItems.TryGetValue(transfer.Identity, out var current) || !current.IsActiveTransfer)
                                break;
                        }
                    }
                    var path = transfer.IsTorrent ? "api/torrents/action" : "api/downloads/action";
                    object body = transfer.IsTorrent
                        ? new { id = transfer.Id, action = "move", destination = target }
                        : new { id = transfer.Id, action = "move", destination = target, conflictPolicy = "number" };
                    await _api.PostAsync(path, body);
                    moved++;
                }
                catch (Exception exception)
                {
                    errors.Add($"{transfer.Name}: {exception.Message}");
                }
            }
            await RefreshAsync();
            UpdateActionStates();
            if (errors.Count > 0)
                ShowError($"Moved {moved} of {selected.Count}. {errors[0]}" + (errors.Count > 1 ? $" (+{errors.Count - 1} more)" : ""));
            else
                MessageBox.Show($"Moved {moved} of {selected.Count} transfer(s).", "Move to...", MessageBoxButton.OK, MessageBoxImage.Information);
        }
        catch (Exception exception)
        {
            ShowError("Could not move transfers: " + exception.Message);
        }
        finally
        {
            UpdateActionStates();
        }
    }

    private void UpdateBrowserExtensionUi(BrowserIntegration browser)
    {
        var (resolvedFolder, resolvedId) = ResolveExtensionInfo(browser.ExtensionPath, browser.ExtensionID);

        if (browser.Connected)
        {
            BrowserExtensionBadge.Background = (Brush)FindResource("StatusPillGreenBgBrush");
            BrowserExtensionBadge.BorderBrush = (Brush)FindResource("StatusPillGreenBorderBrush");
            BrowserExtensionBadgeDot.Fill = (Brush)FindResource("SuccessBrush");
            BrowserExtensionBadgeText.Foreground = new SolidColorBrush(Color.FromRgb(156, 232, 192));
            BrowserExtensionBadgeText.Text = "Connected";
            BrowserIntegrationStatusText.Text = $"Connected · Native Messaging active for extension ID {resolvedId}.";
        }
        else if (browser.Registered)
        {
            BrowserExtensionBadge.Background = (Brush)FindResource("StatusPillAmberBgBrush");
            BrowserExtensionBadge.BorderBrush = (Brush)FindResource("StatusPillAmberBorderBrush");
            BrowserExtensionBadgeDot.Fill = new SolidColorBrush(Color.FromRgb(245, 196, 105));
            BrowserExtensionBadgeText.Foreground = new SolidColorBrush(Color.FromRgb(245, 196, 105));
            BrowserExtensionBadgeText.Text = "Registered";
            BrowserIntegrationStatusText.Text = $"Native Messaging registered for ID {resolvedId}. Waiting for browser extension heartbeat.";
        }
        else
        {
            BrowserExtensionBadge.Background = new SolidColorBrush(Color.FromRgb(43, 23, 26));
            BrowserExtensionBadge.BorderBrush = new SolidColorBrush(Color.FromRgb(96, 43, 48));
            BrowserExtensionBadgeDot.Fill = (Brush)FindResource("DangerBrush");
            BrowserExtensionBadgeText.Foreground = (Brush)FindResource("DangerBrush");
            BrowserExtensionBadgeText.Text = "Not Connected";
            BrowserIntegrationStatusText.Text = browser.Supported
                ? "Click Auto-Setup Extension to register Native Messaging for Brave, Chrome, and Edge automatically."
                : "Browser Native Messaging registration is supported on Windows only.";
        }

        BrowserExtensionResolvedText.Text = string.IsNullOrWhiteSpace(resolvedFolder)
            ? $"Extension ID: {resolvedId}"
            : $"{resolvedFolder}  •  ID: {resolvedId}";
    }

    private static (string Folder, string ExtensionId) ResolveExtensionInfo(string? apiPath, string? apiId)
    {
        const string fallbackId = "pafggbgldfgopipjlhmcfjohmdbkflpg";
        var candidates = new List<string>();
        var baseDir = AppContext.BaseDirectory;
        candidates.Add(Path.Combine(baseDir, "browser-extension"));
        var dir = new DirectoryInfo(baseDir);
        for (var i = 0; i < 6 && dir is not null; i++, dir = dir.Parent)
            candidates.Add(Path.Combine(dir.FullName, "browser-extension"));
        if (!string.IsNullOrWhiteSpace(apiPath))
            candidates.Add(apiPath);

        var folder = candidates.FirstOrDefault(path => Directory.Exists(path) && File.Exists(Path.Combine(path, "manifest.json")))
                     ?? (string.IsNullOrWhiteSpace(apiPath) ? "" : apiPath);

        var extensionId = !string.IsNullOrWhiteSpace(apiId) ? apiId.Trim().ToLowerInvariant() : "";
        if (!string.IsNullOrWhiteSpace(folder))
        {
            var manifestPath = Path.Combine(folder, "manifest.json");
            if (File.Exists(manifestPath))
            {
                try
                {
                    using var doc = JsonDocument.Parse(File.ReadAllText(manifestPath));
                    if (doc.RootElement.TryGetProperty("key", out var keyProp)
                        && keyProp.GetString() is string keyB64
                        && !string.IsNullOrWhiteSpace(keyB64))
                    {
                        var hash = SHA256.HashData(Convert.FromBase64String(keyB64));
                        var sb = new StringBuilder(32);
                        for (var i = 0; i < 16; i++)
                        {
                            sb.Append((char)('a' + (hash[i] >> 4)));
                            sb.Append((char)('a' + (hash[i] & 0x0F)));
                        }
                        extensionId = sb.ToString();
                    }
                }
                catch
                {
                    // Fall back to API ID or built-in ID if manifest cannot be parsed.
                }
            }
        }

        if (string.IsNullOrWhiteSpace(extensionId) || extensionId.Length != 32)
            extensionId = fallbackId;

        return (folder, extensionId);
    }

    private async void AutoSetupExtension_Click(object sender, RoutedEventArgs e)
    {
        AutoSetupExtensionButton.IsEnabled = false;
        try
        {
            var current = await _api.GetAsync<BrowserIntegration>("api/browser-integration");
            var (folder, extensionId) = ResolveExtensionInfo(current.ExtensionPath, current.ExtensionID);

            if (!string.IsNullOrWhiteSpace(folder) && Directory.Exists(folder))
            {
                var localTarget = Path.Combine(AppContext.BaseDirectory, "browser-extension");
                if (!string.Equals(Path.GetFullPath(folder).TrimEnd('\\'), Path.GetFullPath(localTarget).TrimEnd('\\'), StringComparison.OrdinalIgnoreCase))
                {
                    try
                    {
                        Directory.CreateDirectory(localTarget);
                        foreach (var file in Directory.GetFiles(folder))
                            File.Copy(file, Path.Combine(localTarget, Path.GetFileName(file)), overwrite: true);
                    }
                    catch
                    {
                        // Ignore copy failure if running from a read-only location.
                    }
                }
            }

            var result = await _api.PostAsync<BrowserIntegration>("api/browser-integration", new { extensionId });
            UpdateBrowserExtensionUi(result);

            if (!result.Connected)
            {
                for (var attempt = 0; attempt < 4; attempt++)
                {
                    await Task.Delay(500);
                    var updated = await _api.GetAsync<BrowserIntegration>("api/browser-integration");
                    UpdateBrowserExtensionUi(updated);
                    if (updated.Connected)
                        break;
                }
            }

            await RefreshAsync();
        }
        catch (Exception exception)
        {
            ShowError(exception.Message);
        }
        finally
        {
            AutoSetupExtensionButton.IsEnabled = true;
        }
    }

    private async void AllowFirewall_Click(object sender, RoutedEventArgs e)
    {
        await RunActionAsync(async () =>
        {
            var response = await _api.PostAsync<JsonElement>("api/firewall/setup", new { });
            var status = response.TryGetProperty("status", out var statusElement)
                ? statusElement.GetString()
                : null;
            if (!string.IsNullOrWhiteSpace(status))
                _trayIcon?.ShowBalloonTip(3500, "Windows Firewall", status, Forms.ToolTipIcon.Info);
        });
    }

    private async void LaunchProxyApp_Click(object sender, RoutedEventArgs e)
    {
        var choice = ShowModalMessage(
            "Launch Steam through Splixo's local proxy?\n\nYes: Launch Steam\nNo: Choose another executable (.exe)\nCancel: Close",
            "Launch App via Proxy", MessageWindowButtonSet.YesNoCancel, MessageWindowIcon.Question);
        if (choice == MessageBoxResult.Cancel) return;

        object body;
        if (choice == MessageBoxResult.Yes)
        {
            body = new { preset = "steam" };
        }
        else
        {
            var picker = new Microsoft.Win32.OpenFileDialog
            {
                Title = "Select application to launch via Splixo proxy",
                Filter = "Applications (*.exe)|*.exe|All files (*.*)|*.*"
            };
            if (picker.ShowDialog(this) != true || string.IsNullOrWhiteSpace(picker.FileName))
                return;
            body = new { executable = picker.FileName };
        }
        await RunActionAsync(() => _api.PostAsync("api/launch-proxy", body));
    }

    private void SetActiveNavigationButton(Button button)
    {
        if (_selectedNavigationButton is not null)
            _selectedNavigationButton.Uid = string.Empty;
        _selectedNavigationButton = button;
        button.Uid = "Active";
    }

    private void Navigation_Click(object sender, RoutedEventArgs e)
    {
        if (sender is not FrameworkElement { Tag: string filter }) return;
        if (sender is Button button)
            SetActiveNavigationButton(button);
        _activeFilter = filter;
        ShowTransferWorkspace();
        UpdateVisibleTransfers();
    }

    private void ShowTransfers_Click(object sender, RoutedEventArgs e) => ShowTransferWorkspace();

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

    private void SearchBox_TextChanged(object sender, TextChangedEventArgs e)
    {
        _searchQuery = TransferSearchBox.Text ?? "";
        var empty = string.IsNullOrEmpty(_searchQuery);
        SearchPlaceholderText.Visibility = empty ? Visibility.Visible : Visibility.Collapsed;
        ClearSearchButton.Visibility = empty ? Visibility.Collapsed : Visibility.Visible;
        if (_loaded)
            UpdateVisibleTransfers();
    }

    private void ClearSearch_Click(object sender, RoutedEventArgs e)
    {
        TransferSearchBox.Clear();
        TransferSearchBox.Focus();
    }

    private void OverflowMenu_Click(object sender, RoutedEventArgs e)
    {
        if (OverflowMenuButton.ContextMenu is not ContextMenu menu) return;
        menu.PlacementTarget = OverflowMenuButton;
        menu.Placement = PlacementMode.Bottom;
        menu.IsOpen = true;
    }

    private void ToggleCategories_Click(object sender, RoutedEventArgs e)
    {
        _categoriesExpanded = !_categoriesExpanded;
        CategoriesPanel.Visibility = _categoriesExpanded ? Visibility.Visible : Visibility.Collapsed;
        CategoriesChevron.Text = _categoriesExpanded ? "\uE70D" : "\uE76C";
    }

    private void MultiWanCardToggle_MouseLeftButtonUp(object sender, System.Windows.Input.MouseButtonEventArgs e)
    {
        if (RouterToggle.IsEnabled)
        {
            RouterToggle.IsChecked = !(RouterToggle.IsChecked ?? false);
            return;
        }
        ShowNetworkWorkspace();
    }

    private void TransferGrid_SelectionChanged(object sender, SelectionChangedEventArgs e)
    {
        UpdateActionStates();
        if (!_loaded || _restoringSelection) return;
        if (TransferGrid.SelectedItem is not null)
        {
            _inspectorCollapsedByUser = false;
            _forceExpandWhenEmpty = false;
        }
        RefreshInspectorState();
    }

    private void CollapseInspector_Click(object sender, RoutedEventArgs e)
    {
        _inspectorCollapsedByUser = true;
        _forceExpandWhenEmpty = false;
        UpdateInspectorVisibility();
    }

    private void ExpandInspector_Click(object sender, RoutedEventArgs e)
    {
        _inspectorCollapsedByUser = false;
        if (TransferGrid.SelectedItem is null)
            _forceExpandWhenEmpty = true;
        RefreshInspectorState();
    }

    private void ToggleInspector_Click(object sender, RoutedEventArgs e)
    {
        if (InspectorPanel.Visibility == Visibility.Visible)
            CollapseInspector_Click(sender, e);
        else
            ExpandInspector_Click(sender, e);
    }

    private void UpdateInspectorVisibility()
    {
        var selected = TransferGrid.SelectedItem as TransferViewModel;
        var expanded = (selected is not null && !_inspectorCollapsedByUser)
                       || (_forceExpandWhenEmpty && !_inspectorCollapsedByUser);
        InspectorPanel.Visibility = expanded ? Visibility.Visible : Visibility.Collapsed;
        InspectorCollapsedStrip.Visibility = expanded ? Visibility.Collapsed : Visibility.Visible;
        CollapsedInspectorHint.Text = selected is not null
            ? $"  —  {selected.Name}"
            : "  —  Select a transfer to inspect";
    }

    private void RefreshInspectorState()
    {
        var wasVisible = InspectorPanel.Visibility == Visibility.Visible;
        UpdateInspectorVisibility();
        if (InspectorPanel.Visibility == Visibility.Visible)
            RenderInspector();
        else if (wasVisible)
            InspectorContent.Content = CreateEmptyInspector();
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
        if (InspectorPanel.Visibility != Visibility.Visible)
            return;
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

    private UIElement CreateEmptyInspector()
    {
        var root = new Grid();
        root.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(2, GridUnitType.Star) });
        root.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        var details = new Grid { VerticalAlignment = VerticalAlignment.Center };
        for (var column = 0; column < 3; column++)
            details.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        for (var row = 0; row < 3; row++)
            details.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        AddDetail(details, 0, 0, "Status", "No transfer selected");
        AddDetail(details, 0, 1, "Size", "—");
        AddDetail(details, 0, 2, "Progress", "—");
        AddDetail(details, 1, 0, "Transfer rate", "—");
        AddDetail(details, 1, 1, "Time left", "—");
        AddDetail(details, 1, 2, "Connections", "—");
        AddDetail(details, 2, 0, "Next step", "Add a URL, magnet, or torrent file");
        Grid.SetColumnSpan(details.Children[^1], 3);
        root.Children.Add(details);
        var chart = CreateThroughputChart();
        Grid.SetColumn(chart, 1);
        root.Children.Add(chart);
        return root;
    }

    private UIElement CreateGeneralInspector(TransferViewModel item)
    {
        var root = new Grid();
        root.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(2, GridUnitType.Star) });
        root.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        var details = new Grid { VerticalAlignment = VerticalAlignment.Center };
        for (var column = 0; column < 3; column++)
            details.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        for (var row = 0; row < 3; row++)
            details.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        AddDetail(details, 0, 0, "Status", item.DisplayState);
        AddDetail(details, 0, 1, "Size / downloaded", item.DownloadedText);
        AddDetail(details, 0, 2, "Progress", item.ProgressText);
        AddDetail(details, 1, 0, "Transfer rate", item.RateText);
        AddDetail(details, 1, 1, "Time left", item.TimeLeftText);
        AddDetail(details, 1, 2, "Path", item.SinglePath ? "Single path" : item.ConnectionsText);
        if (item.IsTorrent)
        {
            AddDetail(details, 2, 0, "Upload rate", item.UploadRateText);
            AddDetail(details, 2, 1, "Peers / pieces", $"{item.Peers:N0} · {item.PiecesComplete:N0}/{item.PiecesTotal:N0}");
            AddDetail(details, 2, 2, "Saved to", item.Location);
        }
        else
        {
            AddDetail(details, 2, 0, "Source", item.Source);
            AddDetail(details, 2, 1, "Saved to", item.Location);
            AddDetail(details, 2, 2, "Added", item.AddedAt == default ? "—" : item.AddedAt.ToLocalTime().ToString("g"));
        }
        if (!string.IsNullOrWhiteSpace(item.Error))
        {
            details.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
            var error = new TextBlock { Text = item.Error, Foreground = (Brush)FindResource("DangerBrush"), TextWrapping = TextWrapping.Wrap, Margin = new Thickness(4, 4, 8, 0) };
            Grid.SetRow(error, details.RowDefinitions.Count - 1);
            Grid.SetColumnSpan(error, 3);
            details.Children.Add(error);
        }
        root.Children.Add(details);
        var chart = CreateThroughputChart();
        Grid.SetColumn(chart, 1);
        root.Children.Add(chart);
        return root;
    }

    private UIElement CreateThroughputChart()
    {
        var chart = new Border
        {
            Background = new SolidColorBrush(Color.FromRgb(9, 17, 27)),
            BorderBrush = new SolidColorBrush(Color.FromRgb(26, 43, 62)),
            BorderThickness = new Thickness(1),
            CornerRadius = new CornerRadius(10),
            Padding = new Thickness(12, 8, 10, 8),
            Margin = new Thickness(10, 0, 0, 0)
        };
        var layout = new Grid();
        layout.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        layout.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });

        var header = new StackPanel { Orientation = Orientation.Horizontal, Margin = new Thickness(0, 0, 0, 6) };
        header.Children.Add(new TextBlock
        {
            Text = "Live Splixo Throughput: ",
            Foreground = (Brush)FindResource("MutedBrush"),
            FontSize = 11,
            FontWeight = FontWeights.SemiBold
        });
        header.Children.Add(new TextBlock
        {
            Text = FormatRate(_currentDownloadRateBps),
            Foreground = new SolidColorBrush(Color.FromRgb(235, 246, 250)),
            FontSize = 11.5,
            FontWeight = FontWeights.SemiBold
        });
        layout.Children.Add(header);

        var canvas = new Canvas { ClipToBounds = true, Background = Brushes.Transparent, MinHeight = 76 };
        canvas.SizeChanged += (_, _) => DrawSpeedGraph(canvas);
        canvas.Loaded += (_, _) => DrawSpeedGraph(canvas);
        Grid.SetRow(canvas, 1);
        layout.Children.Add(canvas);
        chart.Child = layout;
        return chart;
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
        var root = new Grid();
        root.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(2.4, GridUnitType.Star) });
        root.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });

        var leftPanel = new StackPanel { VerticalAlignment = VerticalAlignment.Top };

        // Visual chunk matrix (4 rows x 24 blocks = 96 tiles)
        const int rows = 4;
        const int cols = 24;
        const int totalTiles = rows * cols;
        var ratio = item.IsTorrent && item.PiecesTotal > 0
            ? Math.Clamp(item.PiecesComplete / (double)item.PiecesTotal, 0d, 1d)
            : Math.Clamp(item.Progress / 100d, 0d, 1d);
        var filledTiles = item.IsCompleted || ratio >= 0.999
            ? totalTiles
            : (int)Math.Round(ratio * totalTiles, MidpointRounding.AwayFromZero);

        var chunkGrid = new UniformGrid { Rows = rows, Columns = cols };
        var completedTileBrush = new SolidColorBrush(Color.FromRgb(18, 174, 214));
        var leadingTileBrush = new SolidColorBrush(Color.FromRgb(54, 234, 255));
        var emptyTileBrush = new SolidColorBrush(Color.FromRgb(22, 38, 54));

        for (var i = 0; i < totalTiles; i++)
        {
            var isFilled = i < filledTiles;
            var isLeading = item.IsActiveTransfer && isFilled && i >= Math.Max(0, filledTiles - 3) && filledTiles < totalTiles;
            chunkGrid.Children.Add(new Border
            {
                Height = 11,
                Margin = new Thickness(1.5, 2.5, 1.5, 2.5),
                CornerRadius = new CornerRadius(2),
                Background = !isFilled
                    ? emptyTileBrush
                    : isLeading
                        ? leadingTileBrush
                        : completedTileBrush
            });
        }
        leftPanel.Children.Add(chunkGrid);

        if (item.IsTorrent)
        {
            var info = item.PiecesTotal > 0
                ? $"{item.PiecesComplete:N0} of {item.PiecesTotal:N0} torrent pieces complete · {item.Peers:N0} connected peers · ↓ {item.RateText} · ↑ {item.UploadRateText}"
                : $"{item.Peers:N0} connected peers · ↓ {item.RateText} · ↑ {item.UploadRateText}";
            leftPanel.Children.Add(new TextBlock
            {
                Text = info,
                Foreground = (Brush)FindResource("MutedBrush"),
                FontSize = 11,
                Margin = new Thickness(2, 8, 0, 0)
            });
        }
        else if (item.Networks.Count > 0)
        {
            var chips = new WrapPanel { Margin = new Thickness(0, 8, 0, 0) };
            foreach (var network in item.Networks)
            {
                var chip = new Border
                {
                    Background = new SolidColorBrush(Color.FromRgb(15, 25, 38)),
                    BorderBrush = new SolidColorBrush(Color.FromRgb(29, 47, 67)),
                    BorderThickness = new Thickness(1),
                    CornerRadius = new CornerRadius(6),
                    Padding = new Thickness(9, 4, 9, 4),
                    Margin = new Thickness(0, 0, 8, 4)
                };
                chip.Child = new TextBlock
                {
                    Text = $"{network.Name} ({network.Address})  •  {FormatBytes(network.Downloaded)}  @  {FormatRate(network.SpeedBps)}",
                    FontSize = 11,
                    Foreground = new SolidColorBrush(Color.FromRgb(196, 222, 238))
                };
                chips.Children.Add(chip);
            }
            leftPanel.Children.Add(chips);
        }
        else
        {
            leftPanel.Children.Add(new TextBlock
            {
                Text = "Estimated chunk progress shown · no active adapter breakdown reported for this transfer.",
                Foreground = (Brush)FindResource("MutedBrush"),
                FontSize = 11,
                Margin = new Thickness(2, 8, 0, 0)
            });
        }

        root.Children.Add(leftPanel);
        var chart = CreateThroughputChart();
        Grid.SetColumn(chart, 1);
        root.Children.Add(chart);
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
        var down = new Polyline { Stroke = new SolidColorBrush(Color.FromRgb(0, 229, 255)), StrokeThickness = 2 };
        var downFill = new Polygon
        {
            Fill = new LinearGradientBrush(
                Color.FromArgb(95, 0, 229, 255),
                Color.FromArgb(8, 0, 229, 255),
                90)
        };
        var up = new Polyline { Stroke = (Brush)FindResource("SuccessBrush"), StrokeThickness = 1.6 };
        downFill.Points.Add(new Point(0, plotHeight));
        for (var i = 0; i < samples.Length; i++)
        {
            var x = i * spacing;
            var downY = plotHeight - samples[i].DownloadMbps / max * plotHeight;
            down.Points.Add(new Point(x, downY));
            downFill.Points.Add(new Point(x, downY));
            up.Points.Add(new Point(x, plotHeight - samples[i].UploadMbps / max * plotHeight));
        }
        downFill.Points.Add(new Point((samples.Length - 1) * spacing, plotHeight));
        canvas.Children.Add(downFill);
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
        WindowThemeHelper.ApplyDarkTitleBar(dialog);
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
        ShowModalMessage(
            "Splixo\n\nA multi-adapter download manager for Windows.\n\nTraffic is distributed across separate connections; a single connection is not transparently bonded.",
            "About Splixo", MessageWindowButtonSet.Ok, MessageWindowIcon.Information);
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
