using System.Runtime.InteropServices;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Interop;
using System.Windows.Media;
using Brush = System.Windows.Media.Brush;
using Brushes = System.Windows.Media.Brushes;
using Button = System.Windows.Controls.Button;
using CheckBox = System.Windows.Controls.CheckBox;
using Color = System.Windows.Media.Color;
using Control = System.Windows.Controls.Control;
using HorizontalAlignment = System.Windows.HorizontalAlignment;
using Orientation = System.Windows.Controls.Orientation;
using RadioButton = System.Windows.Controls.RadioButton;
using TextBox = System.Windows.Controls.TextBox;

namespace Splixo.Windows;

internal enum DuplicateChoice
{
    None,
    AddCopy,
    Overwrite,
    ResumeOrShowComplete
}

internal sealed class DuplicateConflictWindow : Window
{
    private readonly System.Windows.Controls.ListBox _matches;
    private readonly RadioButton _addCopyRadio;
    private readonly RadioButton _overwriteRadio;
    private readonly RadioButton _resumeOrCompleteRadio;
    private readonly CheckBox _rememberCheck;
    private readonly Button _okButton;
    private readonly bool _incomingIsTorrent;
    private readonly string _incomingSource;

    [DllImport("dwmapi.dll")]
    private static extern int DwmSetWindowAttribute(nint hwnd, int attribute, ref int value, int valueSize);

    public DuplicateChoice Choice { get; private set; }
    public bool RememberChoice => _rememberCheck.IsChecked == true;
    public DownloadSnapshot? SelectedMatch => _matches.SelectedItem as DownloadSnapshot;

    public DuplicateConflictWindow(IReadOnlyList<DownloadSnapshot> matches, string incomingSource = "", bool incomingIsTorrent = false)
    {
        _incomingSource = incomingSource;
        _incomingIsTorrent = incomingIsTorrent;

        Title = "Duplicate download link";
        Width = 540;
        Height = 470;
        MinWidth = 480;
        MinHeight = 410;
        ResizeMode = ResizeMode.CanResize;
        WindowStartupLocation = WindowStartupLocation.CenterOwner;
        Background = (Brush)System.Windows.Application.Current.FindResource("CanvasBrush");
        Foreground = (Brush)System.Windows.Application.Current.FindResource("InkBrush");
        Loaded += (_, _) =>
        {
            var handle = new WindowInteropHelper(this).Handle;
            var dark = 1;
            if (DwmSetWindowAttribute(handle, 20, ref dark, sizeof(int)) != 0)
                DwmSetWindowAttribute(handle, 19, ref dark, sizeof(int));
        };

        var root = new DockPanel { Margin = new Thickness(20) };
        Content = root;

        var topStack = new StackPanel { Margin = new Thickness(0, 0, 0, 10) };
        if (!string.IsNullOrWhiteSpace(incomingSource))
        {
            var sourceBox = new TextBox
            {
                Text = incomingSource,
                IsReadOnly = true,
                FontSize = 11,
                Margin = new Thickness(0, 0, 0, 10)
            };
            topStack.Children.Add(sourceBox);
        }
        topStack.Children.Add(new TextBlock
        {
            Text = incomingIsTorrent
                ? "This torrent already exists in your transfer list. Choose one of the options below, or press Cancel to skip it."
                : "This file already exists in your download list. Choose one of the options below, or press Cancel to skip the download.",
            TextWrapping = TextWrapping.Wrap
        });
        DockPanel.SetDock(topStack, Dock.Top);
        root.Children.Add(topStack);

        var bottomStack = new StackPanel { Margin = new Thickness(0, 12, 0, 0) };
        DockPanel.SetDock(bottomStack, Dock.Bottom);
        root.Children.Add(bottomStack);

        _addCopyRadio = new RadioButton
        {
            GroupName = "DuplicateOption",
            Content = incomingIsTorrent
                ? "Add another copy of this torrent"
                : "Add the duplicate with a numbered file name",
            Margin = new Thickness(0, 0, 0, 7)
        };
        _overwriteRadio = new RadioButton
        {
            GroupName = "DuplicateOption",
            Content = "Add the duplicate and overwrite the existing file",
            Margin = new Thickness(0, 0, 0, 7)
        };
        _resumeOrCompleteRadio = new RadioButton
        {
            GroupName = "DuplicateOption",
            Content = "If existing file is complete, show/open it; otherwise resume it",
            IsChecked = true,
            Margin = new Thickness(0, 0, 0, 12)
        };
        bottomStack.Children.Add(_addCopyRadio);
        bottomStack.Children.Add(_overwriteRadio);
        bottomStack.Children.Add(_resumeOrCompleteRadio);

        var buttons = new StackPanel
        {
            Orientation = Orientation.Horizontal,
            HorizontalAlignment = HorizontalAlignment.Center,
            Margin = new Thickness(0, 0, 0, 12)
        };
        _okButton = new Button
        {
            Content = "OK",
            MinWidth = 96,
            IsDefault = true,
            Margin = new Thickness(0, 0, 10, 0),
            Background = (Brush)System.Windows.Application.Current.FindResource("AccentSoftBrush"),
            BorderBrush = (Brush)System.Windows.Application.Current.FindResource("AccentBrush")
        };
        _okButton.Click += (_, _) => Confirm();
        var cancelButton = new Button
        {
            Content = "Cancel",
            MinWidth = 96,
            IsCancel = true
        };
        cancelButton.Click += (_, _) => Close();
        buttons.Children.Add(_okButton);
        buttons.Children.Add(cancelButton);
        bottomStack.Children.Add(buttons);

        _rememberCheck = new CheckBox
        {
            Content = "Remember my selection and don't show this dialog again (change in Options → Reset duplicate prompt)",
            FontSize = 11
        };
        bottomStack.Children.Add(_rememberCheck);

        _matches = new System.Windows.Controls.ListBox
        {
            ItemsSource = matches,
            SelectedIndex = 0,
            Background = (Brush)System.Windows.Application.Current.FindResource("PanelBrush"),
            BorderBrush = (Brush)System.Windows.Application.Current.FindResource("LineBrush"),
            BorderThickness = new Thickness(1),
            Padding = new Thickness(4),
            ItemContainerStyle = CreateItemContainerStyle(),
            ItemTemplate = CreateItemTemplate()
        };
        _matches.SelectionChanged += (_, _) => UpdateActions();
        root.Children.Add(_matches);
        UpdateActions();
    }

    private static Style CreateItemContainerStyle()
    {
        var style = new Style(typeof(ListBoxItem));
        style.Setters.Add(new Setter(Control.PaddingProperty, new Thickness(10, 8, 10, 8)));
        style.Setters.Add(new Setter(Control.MarginProperty, new Thickness(0, 0, 0, 4)));
        style.Setters.Add(new Setter(Control.BackgroundProperty, Brushes.Transparent));
        style.Setters.Add(new Setter(Control.BorderThicknessProperty, new Thickness(1)));
        style.Setters.Add(new Setter(Control.BorderBrushProperty, Brushes.Transparent));
        style.Setters.Add(new Setter(Control.HorizontalContentAlignmentProperty, HorizontalAlignment.Stretch));

        var selectedTrigger = new Trigger { Property = ListBoxItem.IsSelectedProperty, Value = true };
        selectedTrigger.Setters.Add(new Setter(Control.BackgroundProperty, new SolidColorBrush(Color.FromRgb(20, 51, 58))));
        selectedTrigger.Setters.Add(new Setter(Control.BorderBrushProperty, System.Windows.Application.Current.FindResource("AccentBrush")));
        style.Triggers.Add(selectedTrigger);

        var hoverTrigger = new Trigger { Property = UIElement.IsMouseOverProperty, Value = true };
        hoverTrigger.Setters.Add(new Setter(Control.BackgroundProperty, new SolidColorBrush(Color.FromRgb(24, 36, 45))));
        style.Triggers.Add(hoverTrigger);
        return style;
    }

    private static DataTemplate CreateItemTemplate()
    {
        var template = new DataTemplate(typeof(DownloadSnapshot));
        var panel = new FrameworkElementFactory(typeof(StackPanel));
        var name = new FrameworkElementFactory(typeof(TextBlock));
        name.SetBinding(TextBlock.TextProperty, new System.Windows.Data.Binding(nameof(DownloadSnapshot.Name)));
        name.SetValue(TextBlock.FontWeightProperty, FontWeights.SemiBold);
        name.SetValue(TextBlock.TextTrimmingProperty, TextTrimming.CharacterEllipsis);
        panel.AppendChild(name);
        var details = new FrameworkElementFactory(typeof(TextBlock));
        details.SetBinding(TextBlock.TextProperty, new System.Windows.Data.Binding(nameof(DownloadSnapshot.ConflictSummary)));
        details.SetValue(TextBlock.ForegroundProperty, System.Windows.Application.Current.FindResource("MutedBrush"));
        details.SetValue(TextBlock.FontSizeProperty, 11d);
        details.SetValue(TextBlock.TextTrimmingProperty, TextTrimming.CharacterEllipsis);
        details.SetValue(FrameworkElement.MarginProperty, new Thickness(0, 3, 0, 0));
        panel.AppendChild(details);
        template.VisualTree = panel;
        return template;
    }

    private void UpdateActions()
    {
        var match = SelectedMatch;
        var matchIsTorrent = string.Equals(match?.Kind, "torrent", StringComparison.OrdinalIgnoreCase);
        _overwriteRadio.IsEnabled = !_incomingIsTorrent && !matchIsTorrent && match?.State == "completed";
        if (!_overwriteRadio.IsEnabled && _overwriteRadio.IsChecked == true)
            _resumeOrCompleteRadio.IsChecked = true;
    }

    private void Confirm()
    {
        Choice = _addCopyRadio.IsChecked == true
            ? DuplicateChoice.AddCopy
            : _overwriteRadio.IsChecked == true
                ? DuplicateChoice.Overwrite
                : DuplicateChoice.ResumeOrShowComplete;
        DialogResult = true;
        Close();
    }
}
