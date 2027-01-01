using System.Globalization;
using System.IO;
using System.Runtime.InteropServices;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Interop;
using System.Windows.Media;
using Forms = System.Windows.Forms;
using Brush = System.Windows.Media.Brush;
using Button = System.Windows.Controls.Button;
using CheckBox = System.Windows.Controls.CheckBox;
using ComboBox = System.Windows.Controls.ComboBox;
using HorizontalAlignment = System.Windows.HorizontalAlignment;
using Orientation = System.Windows.Controls.Orientation;
using TextBox = System.Windows.Controls.TextBox;

namespace Splixo.Windows;

internal sealed class DownloadFileInfoResult
{
    public string Source { get; init; } = "";
    public string Filename { get; init; } = "";
    public string OutputDirectory { get; init; } = "";
    public string Category { get; init; } = "Other";
    public bool RememberCategoryFolder { get; init; }
    public bool DownloadLater { get; init; }
}

internal sealed class DownloadFileInfoWindow : Window
{
    private static readonly string[] Categories =
    [
        "Programs",
        "Videos",
        "Compressed",
        "Music",
        "Documents",
        "Other"
    ];

    private readonly SplixoApi _api;
    private readonly int[] _interfaceIndices;
    private readonly WindowsUiPreferences _preferences;
    private readonly string _defaultOutputDirectory;

    private readonly TextBox _urlBox;
    private readonly ComboBox _categoryBox;
    private readonly TextBox _saveAsBox;
    private readonly CheckBox _rememberFolderCheck;
    private readonly TextBlock _rememberFolderPreview;
    private readonly TextBlock _sizePreview;
    private readonly TextBlock _probeStatus;
    private readonly Button _probeButton;
    private readonly Button _downloadLaterButton;
    private readonly Button _startButton;
    private string _customFilename = "";
    private string _lastAutoDirectory = "";
    private bool _userEditedSavePath;

    public DownloadFileInfoResult? Result { get; private set; }

    public DownloadFileInfoWindow(
        SplixoApi api,
        int[] interfaceIndices,
        WindowsUiPreferences preferences,
        string defaultOutputDirectory,
        string initialUrl = "")
    {
        _api = api;
        _interfaceIndices = interfaceIndices;
        _preferences = preferences;
        _defaultOutputDirectory = defaultOutputDirectory;

        Title = "Download File Info";
        Width = 620;
        Height = 365;
        MinWidth = 540;
        MinHeight = 330;
        ResizeMode = ResizeMode.CanResize;
        WindowStartupLocation = WindowStartupLocation.CenterOwner;
        Background = (Brush)System.Windows.Application.Current.FindResource("CanvasBrush");
        Foreground = (Brush)System.Windows.Application.Current.FindResource("InkBrush");

        var root = new Grid { Margin = new Thickness(18) };
        root.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        root.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(136) });
        root.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        root.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        root.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        root.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        root.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        Content = root;

        var fields = new Grid { Margin = new Thickness(0, 0, 14, 0) };
        fields.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(76) });
        fields.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        fields.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        for (var i = 0; i < 4; i++)
            fields.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });

        // Row 0: URL
        fields.Children.Add(MakeFieldLabel("URL", 0));
        _urlBox = new TextBox
        {
            Text = initialUrl,
            VerticalContentAlignment = VerticalAlignment.Center,
            Margin = new Thickness(0, 0, 6, 8)
        };
        _urlBox.TextChanged += (_, _) => UpdateFromUrlText();
        Grid.SetRow(_urlBox, 0);
        Grid.SetColumn(_urlBox, 1);
        fields.Children.Add(_urlBox);

        _probeButton = new Button
        {
            Content = "Check",
            MinWidth = 66,
            Padding = new Thickness(10, 5, 10, 5),
            MinHeight = 30,
            Margin = new Thickness(0, 0, 0, 8),
            ToolTip = "Probe filename, file size, and resume capability"
        };
        _probeButton.Click += async (_, _) => await ProbeUrlAsync();
        Grid.SetRow(_probeButton, 0);
        Grid.SetColumn(_probeButton, 2);
        fields.Children.Add(_probeButton);

        // Row 1: Category
        fields.Children.Add(MakeFieldLabel("Category", 1));
        _categoryBox = new ComboBox
        {
            ItemsSource = Categories,
            SelectedItem = "Other",
            Margin = new Thickness(0, 0, 0, 8),
            Height = 30
        };
        _categoryBox.SelectionChanged += (_, _) => UpdateCategorySelection();
        Grid.SetRow(_categoryBox, 1);
        Grid.SetColumn(_categoryBox, 1);
        Grid.SetColumnSpan(_categoryBox, 2);
        fields.Children.Add(_categoryBox);

        // Row 2: Save As
        fields.Children.Add(MakeFieldLabel("Save As", 2));
        _saveAsBox = new TextBox
        {
            VerticalContentAlignment = VerticalAlignment.Center,
            Margin = new Thickness(0, 0, 6, 8)
        };
        _saveAsBox.TextChanged += (_, _) =>
        {
            if (_saveAsBox.IsKeyboardFocusWithin)
                _userEditedSavePath = true;
        };
        Grid.SetRow(_saveAsBox, 2);
        Grid.SetColumn(_saveAsBox, 1);
        fields.Children.Add(_saveAsBox);

        var browseButton = new Button
        {
            Content = "...",
            MinWidth = 38,
            Padding = new Thickness(10, 5, 10, 5),
            MinHeight = 30,
            Margin = new Thickness(0, 0, 0, 8),
            ToolTip = "Choose save folder"
        };
        browseButton.Click += BrowseFolder_Click;
        Grid.SetRow(browseButton, 2);
        Grid.SetColumn(browseButton, 2);
        fields.Children.Add(browseButton);

        // Row 3: Remember folder box
        var rememberBox = new Border
        {
            Background = (Brush)System.Windows.Application.Current.FindResource("PanelBrush"),
            BorderBrush = (Brush)System.Windows.Application.Current.FindResource("LineBrush"),
            BorderThickness = new Thickness(1),
            CornerRadius = new CornerRadius(6),
            Padding = new Thickness(10, 8, 10, 8),
            Margin = new Thickness(0, 2, 0, 0)
        };
        var rememberStack = new StackPanel();
        _rememberFolderCheck = new CheckBox
        {
            Content = "Remember this path for \"Other\" category",
            FontSize = 12
        };
        _rememberFolderPreview = new TextBlock
        {
            Foreground = (Brush)System.Windows.Application.Current.FindResource("MutedBrush"),
            FontSize = 11,
            TextTrimming = TextTrimming.CharacterEllipsis,
            Margin = new Thickness(22, 4, 0, 0)
        };
        rememberStack.Children.Add(_rememberFolderCheck);
        rememberStack.Children.Add(_rememberFolderPreview);
        rememberBox.Child = rememberStack;
        Grid.SetRow(rememberBox, 3);
        Grid.SetColumn(rememberBox, 1);
        Grid.SetColumnSpan(rememberBox, 2);
        fields.Children.Add(rememberBox);

        Grid.SetRow(fields, 0);
        Grid.SetColumn(fields, 0);
        root.Children.Add(fields);

        // Right column: file icon / size / resume capability preview
        var previewCard = new Border
        {
            Background = (Brush)System.Windows.Application.Current.FindResource("PanelBrush"),
            BorderBrush = (Brush)System.Windows.Application.Current.FindResource("LineBrush"),
            BorderThickness = new Thickness(1),
            CornerRadius = new CornerRadius(6),
            Padding = new Thickness(12),
            VerticalAlignment = VerticalAlignment.Top
        };
        var previewStack = new StackPanel { HorizontalAlignment = HorizontalAlignment.Center };
        previewStack.Children.Add(new TextBlock
        {
            Text = "\uE896",
            FontFamily = new System.Windows.Media.FontFamily("Segoe MDL2 Assets"),
            FontSize = 30,
            Foreground = (Brush)System.Windows.Application.Current.FindResource("AccentBrightBrush"),
            HorizontalAlignment = HorizontalAlignment.Center,
            Margin = new Thickness(0, 4, 0, 8)
        });
        _sizePreview = new TextBlock
        {
            Text = "Size pending",
            FontSize = 12,
            FontWeight = FontWeights.SemiBold,
            HorizontalAlignment = HorizontalAlignment.Center,
            TextAlignment = TextAlignment.Center,
            TextWrapping = TextWrapping.Wrap
        };
        _probeStatus = new TextBlock
        {
            Text = "Paste URL and click Check or Start Download",
            Foreground = (Brush)System.Windows.Application.Current.FindResource("MutedBrush"),
            FontSize = 10,
            HorizontalAlignment = HorizontalAlignment.Center,
            TextAlignment = TextAlignment.Center,
            TextWrapping = TextWrapping.Wrap,
            Margin = new Thickness(0, 6, 0, 0)
        };
        previewStack.Children.Add(_sizePreview);
        previewStack.Children.Add(_probeStatus);
        previewCard.Child = previewStack;
        Grid.SetRow(previewCard, 0);
        Grid.SetColumn(previewCard, 1);
        root.Children.Add(previewCard);

        // Bottom buttons
        var actions = new StackPanel
        {
            Orientation = Orientation.Horizontal,
            HorizontalAlignment = HorizontalAlignment.Right,
            Margin = new Thickness(0, 14, 0, 0)
        };
        _downloadLaterButton = new Button
        {
            Content = "Download Later",
            MinWidth = 118,
            Margin = new Thickness(0, 0, 8, 0),
            ToolTip = "Add to the queue in a paused state"
        };
        _downloadLaterButton.Click += (_, _) => Confirm(downloadLater: true);

        _startButton = new Button
        {
            Content = "Start Download",
            MinWidth = 128,
            IsDefault = true,
            Margin = new Thickness(0, 0, 8, 0),
            Background = (Brush)System.Windows.Application.Current.FindResource("AccentSoftBrush"),
            BorderBrush = (Brush)System.Windows.Application.Current.FindResource("AccentBrush")
        };
        _startButton.Click += (_, _) => Confirm(downloadLater: false);

        var cancelButton = new Button
        {
            Content = "Cancel",
            MinWidth = 86,
            IsCancel = true
        };
        actions.Children.Add(_downloadLaterButton);
        actions.Children.Add(_startButton);
        actions.Children.Add(cancelButton);
        Grid.SetRow(actions, 4);
        Grid.SetColumnSpan(actions, 2);
        root.Children.Add(actions);

        WindowThemeHelper.ApplyDarkTitleBar(this);
        Loaded += async (_, _) =>
        {
            _urlBox.Focus();
            _urlBox.SelectAll();
            if (!string.IsNullOrWhiteSpace(_urlBox.Text))
                await ProbeUrlAsync();
        };

        UpdateFromUrlText();
    }

    private TextBlock MakeFieldLabel(string text, int row)
    {
        var label = new TextBlock
        {
            Text = text,
            Foreground = (Brush)System.Windows.Application.Current.FindResource("MutedBrush"),
            FontSize = 12,
            VerticalAlignment = VerticalAlignment.Center,
            Margin = new Thickness(0, 0, 8, 8)
        };
        Grid.SetRow(label, row);
        Grid.SetColumn(label, 0);
        return label;
    }

    private void UpdateFromUrlText()
    {
        var source = _urlBox.Text.Trim();
        var isTorrent = source.StartsWith("magnet:", StringComparison.OrdinalIgnoreCase) ||
                        (Uri.TryCreate(source, UriKind.Absolute, out var uri) &&
                         uri.AbsolutePath.EndsWith(".torrent", StringComparison.OrdinalIgnoreCase));
        _probeButton.IsEnabled = !isTorrent && Uri.TryCreate(source, UriKind.Absolute, out var httpUri) &&
                                 httpUri.Scheme is "http" or "https";
        _downloadLaterButton.IsEnabled = !isTorrent;

        if (!_userEditedSavePath && !isTorrent)
        {
            var filename = GuessFilenameFromUrl(source);
            if (!string.IsNullOrWhiteSpace(filename))
            {
                _customFilename = filename;
                var guessedCategory = GuessCategory(filename);
                _categoryBox.SelectedItem = guessedCategory;
                ApplyFolderForCategory(guessedCategory);
            }
            else if (string.IsNullOrWhiteSpace(_saveAsBox.Text))
            {
                ApplyFolderForCategory(_categoryBox.SelectedItem as string ?? "Other");
            }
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

    private void UpdateCategorySelection()
    {
        var category = _categoryBox.SelectedItem as string ?? "Other";
        _rememberFolderCheck.Content = $"Remember this path for \"{category}\" category";
        if (!_userEditedSavePath)
            ApplyFolderForCategory(category);
        else
            UpdateRememberPreview();
    }

    private void ApplyFolderForCategory(string category)
    {
        var folder = ResolveFolderForCategory(category);
        _lastAutoDirectory = folder;
        var file = string.IsNullOrWhiteSpace(_customFilename) ? "download" : _customFilename;
        _saveAsBox.Text = Path.Combine(folder, file);
        UpdateRememberPreview();
    }

    private string ResolveFolderForCategory(string category)
    {
        if (_preferences.CategoryFolders.TryGetValue(category, out var saved) && !string.IsNullOrWhiteSpace(saved))
            return saved;
        var baseDir = string.IsNullOrWhiteSpace(_defaultOutputDirectory)
            ? Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.UserProfile), "Downloads")
            : _defaultOutputDirectory;
        return string.Equals(category, "Other", StringComparison.OrdinalIgnoreCase)
            ? baseDir
            : Path.Combine(baseDir, category);
    }

    private void UpdateRememberPreview()
    {
        var pathText = _saveAsBox.Text.Trim();
        var folder = Directory.Exists(pathText) ? pathText : Path.GetDirectoryName(pathText) ?? _lastAutoDirectory;
        _rememberFolderPreview.Text = folder;
    }

    private void BrowseFolder_Click(object sender, RoutedEventArgs e)
    {
        using var picker = new Forms.FolderBrowserDialog
        {
            Description = "Select folder to save this download",
            UseDescriptionForTitle = true
        };
        var currentFolder = Path.GetDirectoryName(_saveAsBox.Text.Trim());
        if (!string.IsNullOrWhiteSpace(currentFolder) && Directory.Exists(currentFolder))
            picker.InitialDirectory = currentFolder;
        if (picker.ShowDialog() == Forms.DialogResult.OK && !string.IsNullOrWhiteSpace(picker.SelectedPath))
        {
            _userEditedSavePath = true;
            var file = Path.GetFileName(_saveAsBox.Text.Trim());
            if (string.IsNullOrWhiteSpace(file))
                file = string.IsNullOrWhiteSpace(_customFilename) ? "download" : _customFilename;
            _saveAsBox.Text = Path.Combine(picker.SelectedPath, file);
            UpdateRememberPreview();
        }
    }

    private async Task ProbeUrlAsync()
    {
        var source = _urlBox.Text.Trim();
        if (IsYouTubeUrl(source))
        {
            var youtubeWindow = new YouTubeDownloadWindow(_api, source) { Owner = this };
            youtubeWindow.ShowDialog();
            return;
        }
        if (!Uri.TryCreate(source, UriKind.Absolute, out var uri) || uri.Scheme is not ("http" or "https"))
            return;
        if (_interfaceIndices.Length == 0)
        {
            _probeStatus.Text = "Select an active adapter first.";
            return;
        }

        _probeButton.IsEnabled = false;
        _probeStatus.Text = "Checking link...";
        try
        {
            var probe = await _api.PostAsync<DownloadProbeResponse>("api/downloads/probe", new
            {
                url = source,
                interfaceIndices = _interfaceIndices
            });
            _sizePreview.Text = probe.Size > 0 ? FormatBytes(probe.Size) : "Size unknown";
            _probeStatus.Text = probe.SupportsRange ? "Resume supported (multi-path)" : "Single-stream link";
            if (!string.IsNullOrWhiteSpace(probe.Filename))
            {
                _customFilename = probe.Filename;
                var category = GuessCategory(probe.Filename);
                _categoryBox.SelectedItem = category;
                if (!_userEditedSavePath)
                    ApplyFolderForCategory(category);
            }
        }
        catch (Exception exception)
        {
            _sizePreview.Text = "Probe failed";
            _probeStatus.Text = exception.Message;
        }
        finally
        {
            _probeButton.IsEnabled = true;
        }
    }

    private void Confirm(bool downloadLater)
    {
        var source = _urlBox.Text.Trim();
        if (string.IsNullOrWhiteSpace(source))
        {
            _probeStatus.Text = "Enter a valid URL or magnet link.";
            _urlBox.Focus();
            return;
        }
        if (!downloadLater && IsYouTubeUrl(source))
        {
            var youtubeWindow = new YouTubeDownloadWindow(_api, source) { Owner = this };
            youtubeWindow.ShowDialog();
            Close();
            return;
        }

        var category = _categoryBox.SelectedItem as string ?? "Other";
        var rawPath = _saveAsBox.Text.Trim();
        string outputDirectory;
        string filename;
        if (Directory.Exists(rawPath))
        {
            outputDirectory = rawPath;
            filename = _customFilename;
        }
        else
        {
            outputDirectory = Path.GetDirectoryName(rawPath) ?? ResolveFolderForCategory(category);
            filename = Path.GetFileName(rawPath);
        }

        Result = new DownloadFileInfoResult
        {
            Source = source,
            Filename = filename,
            OutputDirectory = outputDirectory,
            Category = category,
            RememberCategoryFolder = _rememberFolderCheck.IsChecked == true,
            DownloadLater = downloadLater
        };
        DialogResult = true;
        Close();
    }

    private static string GuessFilenameFromUrl(string raw)
    {
        if (!Uri.TryCreate(raw, UriKind.Absolute, out var uri))
            return "";
        var name = Path.GetFileName(Uri.UnescapeDataString(uri.AbsolutePath));
        return string.IsNullOrWhiteSpace(name) || name == "/" ? "" : name;
    }

    private static string GuessCategory(string name)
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

    private static string FormatBytes(long bytes) =>
        bytes >= 1024L * 1024 * 1024
            ? $"{bytes / 1024d / 1024d / 1024d:0.00} GB"
            : bytes >= 1024L * 1024
                ? $"{bytes / 1024d / 1024d:0.00} MB"
                : $"{Math.Max(0, bytes) / 1024d:0.#} KB";
}
