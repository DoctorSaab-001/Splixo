using System.Globalization;
using System.IO;
using System.Runtime.InteropServices;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Interop;
using System.Windows.Media;
using System.Windows.Media.Imaging;
using System.Windows.Threading;
using Brush = System.Windows.Media.Brush;
using Brushes = System.Windows.Media.Brushes;
using Button = System.Windows.Controls.Button;
using Color = System.Windows.Media.Color;
using DataGrid = System.Windows.Controls.DataGrid;
using HorizontalAlignment = System.Windows.HorizontalAlignment;
using Orientation = System.Windows.Controls.Orientation;
using ProgressBar = System.Windows.Controls.ProgressBar;
using TabControl = System.Windows.Controls.TabControl;

namespace Splixo.Windows;

internal sealed class DownloadProgressWindow : Window
{
    private readonly SplixoApi _api;
    private readonly string _transferId;
    private readonly Func<int[]> _selectedAdaptersProvider;
    private readonly Func<bool> _isAppExiting;
    private readonly Action<string>? _onManualCancel;
    private readonly DispatcherTimer _timer = new() { Interval = TimeSpan.FromMilliseconds(700) };

    private readonly TextBlock _urlText;
    private readonly TextBlock _statusText;
    private readonly TextBlock _sizeText;
    private readonly TextBlock _downloadedText;
    private readonly TextBlock _rateText;
    private readonly TextBlock _timeLeftText;
    private readonly TextBlock _resumeText;
    private readonly ProgressBar _overallProgress;
    private readonly Grid _segmentBar;
    private readonly DataGrid _connectionsGrid;
    private readonly StackPanel _detailsPanel;
    private readonly Button _detailsToggleButton;
    private readonly Button _pauseResumeButton;
    private readonly Button _openFileButton;
    private readonly Button _openFolderButton;
    private readonly Button _cancelCloseButton;
    private bool _detailsVisible = true;
    private bool _polling;
    private bool _allowClose;
    private string _currentState = "";

    public DownloadProgressWindow(
        SplixoApi api,
        string transferId,
        Func<int[]> selectedAdaptersProvider,
        Func<bool> isAppExiting,
        Action<string>? onManualCancel = null)
    {
        _api = api;
        _transferId = transferId;
        _selectedAdaptersProvider = selectedAdaptersProvider;
        _isAppExiting = isAppExiting;
        _onManualCancel = onManualCancel;

        Title = "0% Download";
        Width = 580;
        Height = 470;
        MinWidth = 500;
        MinHeight = 310;
        ResizeMode = ResizeMode.CanResize;
        WindowStartupLocation = WindowStartupLocation.CenterScreen;
        ShowInTaskbar = true;
        Owner = null;
        Background = (Brush)System.Windows.Application.Current.FindResource("CanvasBrush");
        Foreground = (Brush)System.Windows.Application.Current.FindResource("InkBrush");
        ApplyWindowIcon();

        WindowThemeHelper.ApplyDarkTitleBar(this);
        Closing += (_, e) =>
        {
            if (_allowClose || _isAppExiting())
                return;
            e.Cancel = true;
            Hide();
        };
        Loaded += async (_, _) =>
        {
            if (!_timer.IsEnabled)
                _timer.Start();
            await RefreshStatusAsync();
        };
        IsVisibleChanged += async (_, _) =>
        {
            if (!IsLoaded)
                return;
            if (IsVisible)
            {
                if (!_timer.IsEnabled)
                    _timer.Start();
                await RefreshStatusAsync();
            }
            else
            {
                _timer.Stop();
            }
        };
        Closed += (_, _) => _timer.Stop();
        _timer.Tick += async (_, _) => await RefreshStatusAsync();

        var tabs = new TabControl { Margin = new Thickness(12), Background = Brushes.Transparent, BorderThickness = new Thickness(0) };
        Content = tabs;

        var statusPage = new Grid { Margin = new Thickness(6, 10, 6, 4) };
        statusPage.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        statusPage.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        statusPage.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        statusPage.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });

        // Top summary card
        var infoCard = new Border
        {
            Background = (Brush)System.Windows.Application.Current.FindResource("PanelBrush"),
            BorderBrush = (Brush)System.Windows.Application.Current.FindResource("LineBrush"),
            BorderThickness = new Thickness(1),
            CornerRadius = new CornerRadius(6),
            Padding = new Thickness(12, 10, 12, 10)
        };
        var infoGrid = new Grid();
        infoGrid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(128) });
        infoGrid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        for (var r = 0; r < 7; r++)
            infoGrid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });

        _urlText = AddInfoRow(infoGrid, 0, "URL", "", (Brush)System.Windows.Application.Current.FindResource("InkBrush"));
        _statusText = AddInfoRow(infoGrid, 1, "Status", "Connecting...", (Brush)System.Windows.Application.Current.FindResource("AccentBrightBrush"));
        _sizeText = AddInfoRow(infoGrid, 2, "File size", "—", (Brush)System.Windows.Application.Current.FindResource("InkBrush"));
        _downloadedText = AddInfoRow(infoGrid, 3, "Downloaded", "—", (Brush)System.Windows.Application.Current.FindResource("InkBrush"));
        _rateText = AddInfoRow(infoGrid, 4, "Transfer rate", "—", (Brush)System.Windows.Application.Current.FindResource("InkBrush"));
        _timeLeftText = AddInfoRow(infoGrid, 5, "Time left", "—", (Brush)System.Windows.Application.Current.FindResource("InkBrush"));
        _resumeText = AddInfoRow(infoGrid, 6, "Resume capability", "—", (Brush)System.Windows.Application.Current.FindResource("SuccessBrush"));
        infoCard.Child = infoGrid;
        Grid.SetRow(infoCard, 0);
        statusPage.Children.Add(infoCard);

        // Progress bar
        _overallProgress = new ProgressBar
        {
            Height = 14,
            Maximum = 100,
            Margin = new Thickness(0, 12, 0, 10),
            Background = (Brush)System.Windows.Application.Current.FindResource("PanelRaisedBrush"),
            BorderBrush = (Brush)System.Windows.Application.Current.FindResource("LineBrush"),
            BorderThickness = new Thickness(1),
            Foreground = (Brush)System.Windows.Application.Current.FindResource("SuccessBrush")
        };
        Grid.SetRow(_overallProgress, 1);
        statusPage.Children.Add(_overallProgress);

        // Controls row
        var controls = new DockPanel { Margin = new Thickness(0, 0, 0, 10) };
        _detailsToggleButton = new Button
        {
            Content = "<< Hide details",
            MinWidth = 112,
            Padding = new Thickness(10, 5, 10, 5),
            MinHeight = 30
        };
        _detailsToggleButton.Click += (_, _) => ToggleDetails();
        DockPanel.SetDock(_detailsToggleButton, Dock.Left);
        controls.Children.Add(_detailsToggleButton);

        var rightButtons = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right };
        _openFileButton = new Button
        {
            Content = "Open file",
            MinWidth = 88,
            Padding = new Thickness(10, 5, 10, 5),
            MinHeight = 30,
            Margin = new Thickness(0, 0, 8, 0),
            Visibility = Visibility.Collapsed
        };
        _openFileButton.Click += async (_, _) => await RunActionAsync("api/downloads/action", new { id = _transferId, action = "open" });

        _openFolderButton = new Button
        {
            Content = "Open folder",
            MinWidth = 96,
            Padding = new Thickness(10, 5, 10, 5),
            MinHeight = 30,
            Margin = new Thickness(0, 0, 8, 0),
            Visibility = Visibility.Collapsed
        };
        _openFolderButton.Click += async (_, _) => await RunActionAsync("api/downloads/action", new { id = _transferId, action = "open-folder" });

        _pauseResumeButton = new Button
        {
            Content = "Pause",
            MinWidth = 86,
            Padding = new Thickness(10, 5, 10, 5),
            MinHeight = 30,
            Margin = new Thickness(0, 0, 8, 0)
        };
        _pauseResumeButton.Click += async (_, _) => await TogglePauseResumeAsync();

        _cancelCloseButton = new Button
        {
            Content = "Cancel",
            MinWidth = 86,
            Padding = new Thickness(10, 5, 10, 5),
            MinHeight = 30
        };
        _cancelCloseButton.Click += (_, _) => Hide();

        rightButtons.Children.Add(_openFileButton);
        rightButtons.Children.Add(_openFolderButton);
        rightButtons.Children.Add(_pauseResumeButton);
        rightButtons.Children.Add(_cancelCloseButton);
        controls.Children.Add(rightButtons);
        Grid.SetRow(controls, 2);
        statusPage.Children.Add(controls);

        // Details: per-adapter progress bar + connection table
        _detailsPanel = new StackPanel();
        _detailsPanel.Children.Add(new TextBlock
        {
            Text = "Download progress by network adapter",
            Foreground = (Brush)System.Windows.Application.Current.FindResource("MutedBrush"),
            FontSize = 11,
            HorizontalAlignment = HorizontalAlignment.Center,
            Margin = new Thickness(0, 0, 0, 6)
        });
        var segmentBorder = new Border
        {
            Height = 14,
            Background = (Brush)System.Windows.Application.Current.FindResource("PanelRaisedBrush"),
            BorderBrush = (Brush)System.Windows.Application.Current.FindResource("LineBrush"),
            BorderThickness = new Thickness(1),
            Margin = new Thickness(0, 0, 0, 8)
        };
        _segmentBar = new Grid();
        segmentBorder.Child = _segmentBar;
        _detailsPanel.Children.Add(segmentBorder);

        _connectionsGrid = new DataGrid
        {
            Height = 145,
            IsReadOnly = true,
            AutoGenerateColumns = false,
            HeadersVisibility = DataGridHeadersVisibility.Column,
            CanUserAddRows = false,
            RowHeight = 27,
            ColumnHeaderHeight = 28
        };
        _connectionsGrid.Columns.Add(new DataGridTextColumn { Header = "N.", Binding = new System.Windows.Data.Binding("Index"), Width = 42 });
        _connectionsGrid.Columns.Add(new DataGridTextColumn { Header = "Adapter", Binding = new System.Windows.Data.Binding("Adapter"), Width = new DataGridLength(1.3, DataGridLengthUnitType.Star) });
        _connectionsGrid.Columns.Add(new DataGridTextColumn { Header = "Downloaded", Binding = new System.Windows.Data.Binding("Downloaded"), Width = new DataGridLength(1, DataGridLengthUnitType.Star) });
        _connectionsGrid.Columns.Add(new DataGridTextColumn { Header = "Rate / Info", Binding = new System.Windows.Data.Binding("Info"), Width = new DataGridLength(1.1, DataGridLengthUnitType.Star) });
        _detailsPanel.Children.Add(_connectionsGrid);

        Grid.SetRow(_detailsPanel, 3);
        statusPage.Children.Add(_detailsPanel);

        tabs.Items.Add(new TabItem { Header = "Download status", Content = statusPage });

        var limiterNote = new TextBlock
        {
            Text = "Per-adapter speed caps apply to traffic routed through the Multi-WAN Router.\nUse Options → Speed limits… in the main window to edit adapter caps.",
            Foreground = (Brush)System.Windows.Application.Current.FindResource("MutedBrush"),
            TextWrapping = TextWrapping.Wrap,
            Margin = new Thickness(14)
        };
        tabs.Items.Add(new TabItem { Header = "Speed limiter", Content = limiterNote });
    }

    public string TransferId => _transferId;

    public void RestoreAndFocus()
    {
        if (!IsVisible)
            Show();
        if (WindowState == WindowState.Minimized)
            WindowState = WindowState.Normal;
        Activate();
        Topmost = true;
        Topmost = false;
        Focus();
        _ = RefreshStatusAsync();
    }

    internal void ForceClose()
    {
        _allowClose = true;
        _timer.Stop();
        Close();
    }

    private void ApplyWindowIcon()
    {
        var iconPath = Path.Combine(AppContext.BaseDirectory, "icon.ico");
        if (File.Exists(iconPath))
            Icon = new BitmapImage(new Uri(iconPath, UriKind.Absolute));
    }

    private static TextBlock AddInfoRow(Grid grid, int row, string label, string value, Brush valueBrush)
    {
        grid.Children.Add(MakeRowLabel(label, row));
        var valueBlock = new TextBlock
        {
            Text = value,
            Foreground = valueBrush,
            FontSize = 12,
            TextTrimming = TextTrimming.CharacterEllipsis,
            Margin = new Thickness(0, 2, 0, 2)
        };
        Grid.SetRow(valueBlock, row);
        Grid.SetColumn(valueBlock, 1);
        grid.Children.Add(valueBlock);
        return valueBlock;
    }

    private static TextBlock MakeRowLabel(string label, int row)
    {
        var block = new TextBlock
        {
            Text = label,
            Foreground = (Brush)System.Windows.Application.Current.FindResource("MutedBrush"),
            FontSize = 12,
            Margin = new Thickness(0, 2, 8, 2)
        };
        Grid.SetRow(block, row);
        Grid.SetColumn(block, 0);
        return block;
    }

    private void ToggleDetails()
    {
        _detailsVisible = !_detailsVisible;
        _detailsPanel.Visibility = _detailsVisible ? Visibility.Visible : Visibility.Collapsed;
        _detailsToggleButton.Content = _detailsVisible ? "<< Hide details" : "Show details >>";
        Height = _detailsVisible ? 470 : 300;
    }

    private async Task RefreshStatusAsync()
    {
        if (_polling) return;
        _polling = true;
        try
        {
            var downloads = await _api.GetAsync<List<DownloadSnapshot>>("api/downloads");
            var snapshot = downloads.FirstOrDefault(item => item.Id == _transferId);
            if (snapshot is null)
            {
                _statusText.Text = "Removed from queue";
                _timer.Stop();
                return;
            }

            _currentState = snapshot.State;
            Title = $"{snapshot.Progress.ToString("0.#", CultureInfo.InvariantCulture)}% {snapshot.Name}";
            _urlText.Text = snapshot.Source;
            _urlText.ToolTip = snapshot.Source;
            _statusText.Text = snapshot.State switch
            {
                "downloading" or "resuming" => "Receiving data...",
                "verifying" => "Verifying existing parts...",
                "completed" => "Download complete",
                "paused" => "Paused",
                "failed" => string.IsNullOrWhiteSpace(snapshot.Error) ? "Failed" : $"Failed: {snapshot.Error}",
                _ => snapshot.State
            };
            _statusText.Foreground = snapshot.State switch
            {
                "completed" => (Brush)System.Windows.Application.Current.FindResource("SuccessBrush"),
                "failed" => (Brush)System.Windows.Application.Current.FindResource("DangerBrush"),
                _ => (Brush)System.Windows.Application.Current.FindResource("AccentBrightBrush")
            };

            _sizeText.Text = snapshot.Size > 0 ? FormatBytes(snapshot.Size) : "Unknown";
            _downloadedText.Text = $"{FormatBytes(snapshot.Downloaded)} ({snapshot.Progress.ToString("0.00", CultureInfo.InvariantCulture)}%)";
            _rateText.Text = snapshot.SpeedBps > 0 ? $"{snapshot.SpeedBps / 1024d / 1024d:0.00} MB/s" : "—";
            _timeLeftText.Text = snapshot.SpeedBps > 0 && snapshot.Size > snapshot.Downloaded
                ? FormatDuration(TimeSpan.FromSeconds((snapshot.Size - snapshot.Downloaded) / (double)snapshot.SpeedBps))
                : snapshot.State == "completed" ? "Finished" : "—";
            _resumeText.Text = snapshot.CanResume ? "Yes" : "No";
            _overallProgress.Value = Math.Clamp(snapshot.Progress, 0, 100);

            var isCompleted = snapshot.State == "completed";
            var isPausedOrFailed = snapshot.State is "paused" or "failed";
            _openFileButton.Visibility = isCompleted ? Visibility.Visible : Visibility.Collapsed;
            _openFolderButton.Visibility = isCompleted ? Visibility.Visible : Visibility.Collapsed;
            _pauseResumeButton.Visibility = isCompleted ? Visibility.Collapsed : Visibility.Visible;
            _pauseResumeButton.Content = isPausedOrFailed ? "Resume" : "Pause";
            _cancelCloseButton.Content = isCompleted ? "Close" : "Hide";

            UpdateAdapterSegments(snapshot);
        }
        catch
        {
            // Keep window open if a transient poll misses.
        }
        finally
        {
            _polling = false;
        }
    }

    private void UpdateAdapterSegments(DownloadSnapshot snapshot)
    {
        var networks = snapshot.Networks ?? [];
        _segmentBar.ColumnDefinitions.Clear();
        _segmentBar.Children.Clear();
        if (networks.Count > 0)
        {
            var totalDownloaded = Math.Max(1L, networks.Sum(n => n.Downloaded));
            for (var i = 0; i < networks.Count; i++)
            {
                var share = Math.Max(0.05, networks[i].Downloaded / (double)totalDownloaded);
                _segmentBar.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(share, GridUnitType.Star) });
                var fill = new Border
                {
                    Background = i % 2 == 0
                        ? (Brush)System.Windows.Application.Current.FindResource("AccentBrush")
                        : new SolidColorBrush(Color.FromRgb(54, 152, 214)),
                    BorderBrush = (Brush)System.Windows.Application.Current.FindResource("CanvasBrush"),
                    BorderThickness = new Thickness(0, 0, i < networks.Count - 1 ? 1 : 0, 0)
                };
                Grid.SetColumn(fill, i);
                _segmentBar.Children.Add(fill);
            }
        }

        _connectionsGrid.ItemsSource = networks.Select((network, index) => new
        {
            Index = index + 1,
            Adapter = network.Name,
            Downloaded = FormatBytes(network.Downloaded),
            Info = network.SpeedBps > 0
                ? $"Receiving · {network.SpeedBps / 1024d / 1024d:0.00} MB/s"
                : snapshot.State == "completed" ? "Complete" : snapshot.State
        }).ToList();
    }

    private async Task TogglePauseResumeAsync()
    {
        if (_currentState is "paused" or "failed")
        {
            await RunActionAsync("api/downloads/resume", new
            {
                id = _transferId,
                interfaceIndices = _selectedAdaptersProvider()
            });
        }
        else
        {
            _onManualCancel?.Invoke(_transferId);
            await RunActionAsync("api/downloads/cancel", new { id = _transferId });
        }
    }

    private async Task RunActionAsync(string path, object body)
    {
        try
        {
            await _api.PostAsync(path, body);
            await RefreshStatusAsync();
        }
        catch (Exception exception)
        {
            _statusText.Text = exception.Message;
            _statusText.Foreground = (Brush)System.Windows.Application.Current.FindResource("DangerBrush");
        }
    }

    private static string FormatBytes(long bytes) =>
        bytes >= 1024L * 1024 * 1024
            ? $"{bytes / 1024d / 1024d / 1024d:0.00} GB"
            : bytes >= 1024L * 1024
                ? $"{bytes / 1024d / 1024d:0.00} MB"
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
