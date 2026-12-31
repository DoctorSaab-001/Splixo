using System;
using System.IO;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Media;
using System.Windows.Media.Imaging;
using Brush = System.Windows.Media.Brush;
using Button = System.Windows.Controls.Button;
using Orientation = System.Windows.Controls.Orientation;

namespace Splixo.Windows;

internal enum MessageWindowButtonSet
{
    Ok,
    YesNo,
    YesNoCancel
}

internal enum MessageWindowIcon
{
    None,
    Information,
    Warning,
    Question,
    Error
}

internal sealed record MessageWindowButtonLabels(
    string Primary,
    string Secondary,
    string? Cancel = null);

internal sealed class SplixoMessageWindow : Window
{
    public MessageBoxResult Result { get; private set; } = MessageBoxResult.None;

    public SplixoMessageWindow(string message, string title, MessageWindowButtonSet buttons,
        MessageWindowIcon icon, MessageWindowButtonLabels? labels = null, bool destructivePrimary = false)
    {
        Title = title;
        Width = 520;
        MinHeight = 180;
        SizeToContent = SizeToContent.Height;
        ResizeMode = ResizeMode.NoResize;
        WindowStartupLocation = WindowStartupLocation.CenterOwner;
        Background = (Brush)System.Windows.Application.Current.FindResource("CanvasBrush");
        Foreground = (Brush)System.Windows.Application.Current.FindResource("InkBrush");
        ApplyAppIcon();
        WindowThemeHelper.ApplyDarkTitleBar(this);

        var root = new Grid { Margin = new Thickness(20) };
        root.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        root.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });

        var body = new Grid();
        body.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        body.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });

        var iconPanel = new StackPanel
        {
            Orientation = Orientation.Horizontal,
            Margin = new Thickness(0, 2, 14, 0),
            VerticalAlignment = VerticalAlignment.Top
        };
        var logoPath = Path.Combine(AppContext.BaseDirectory, "logo-mark.png");
        if (File.Exists(logoPath))
        {
            iconPanel.Children.Add(new System.Windows.Controls.Image
            {
                Source = new BitmapImage(new Uri(logoPath, UriKind.Absolute)),
                Width = 26,
                Height = 26,
                Margin = new Thickness(0, 0, 8, 0),
                VerticalAlignment = VerticalAlignment.Center
            });
        }

        var glyph = IconGlyph(icon);
        if (glyph is not null)
        {
            iconPanel.Children.Add(new TextBlock
            {
                Text = glyph.Value.Glyph,
                FontFamily = new System.Windows.Media.FontFamily("Segoe MDL2 Assets"),
                FontSize = 26,
                Foreground = (Brush)System.Windows.Application.Current.FindResource(glyph.Value.BrushKey),
                VerticalAlignment = VerticalAlignment.Center
            });
        }
        if (iconPanel.Children.Count > 0)
            body.Children.Add(iconPanel);

        var text = new TextBlock
        {
            Text = message,
            TextWrapping = TextWrapping.Wrap,
            FontSize = 13,
            LineHeight = 20,
            VerticalAlignment = VerticalAlignment.Center
        };
        Grid.SetColumn(text, 1);
        body.Children.Add(text);
        root.Children.Add(body);

        var buttonPanel = new StackPanel
        {
            Orientation = Orientation.Horizontal,
            HorizontalAlignment = System.Windows.HorizontalAlignment.Right,
            Margin = new Thickness(0, 18, 0, 0)
        };
        Grid.SetRow(buttonPanel, 1);

        var primaryLabel = labels?.Primary ?? "Yes";
        var secondaryLabel = labels?.Secondary ?? "No";
        var cancelLabel = labels?.Cancel ?? "Cancel";
        var destructive = destructivePrimary;

        switch (buttons)
        {
            case MessageWindowButtonSet.Ok:
                buttonPanel.Children.Add(MakeButton(primaryLabel, MessageBoxResult.OK,
                    isDefault: true, isCancel: true, tag: destructive ? "Destructive" : "Primary"));
                break;
            case MessageWindowButtonSet.YesNo:
                buttonPanel.Children.Add(MakeButton(primaryLabel, MessageBoxResult.Yes,
                    isDefault: true, isCancel: false, tag: destructive ? "Destructive" : "Primary"));
                buttonPanel.Children.Add(MakeButton(secondaryLabel, MessageBoxResult.No,
                    isDefault: false, isCancel: true, tag: "Neutral"));
                break;
            case MessageWindowButtonSet.YesNoCancel:
                buttonPanel.Children.Add(MakeButton(primaryLabel, MessageBoxResult.Yes,
                    isDefault: true, isCancel: false, tag: destructive ? "Destructive" : "Primary"));
                buttonPanel.Children.Add(MakeButton(secondaryLabel, MessageBoxResult.No,
                    isDefault: false, isCancel: false, tag: "Neutral"));
                buttonPanel.Children.Add(MakeButton(cancelLabel, MessageBoxResult.Cancel,
                    isDefault: false, isCancel: true, tag: "Neutral"));
                break;
        }

        root.Children.Add(buttonPanel);
        Content = root;
        Closing += (_, _) =>
        {
            // Escape (IsCancel) closes via the Cancel/No button; this fallback guarantees Result is never None.
            if (Result != MessageBoxResult.None) return;
            Result = buttons switch
            {
                MessageWindowButtonSet.YesNoCancel => MessageBoxResult.Cancel,
                MessageWindowButtonSet.YesNo => MessageBoxResult.No,
                _ => MessageBoxResult.OK
            };
        };
    }

    private void ApplyAppIcon()
    {
        var iconPath = Path.Combine(AppContext.BaseDirectory, "icon.ico");
        if (File.Exists(iconPath))
            Icon = new BitmapImage(new Uri(iconPath, UriKind.Absolute));
    }

    private static (string Glyph, string BrushKey)? IconGlyph(MessageWindowIcon icon) => icon switch
    {
        MessageWindowIcon.Information => ("\uE946", "AccentBrightBrush"),
        MessageWindowIcon.Warning => ("\uE7BA", "DangerBrush"),
        MessageWindowIcon.Question => ("\uE9CE", "AccentBrightBrush"),
        MessageWindowIcon.Error => ("\uEA39", "DangerBrush"),
        _ => null
    };

    private Button MakeButton(string label, MessageBoxResult result, bool isDefault, bool isCancel, string tag)
    {
        var button = new Button
        {
            Content = label,
            Style = (Style)System.Windows.Application.Current.FindResource("MessageDialogButton"),
            Tag = tag,
            IsDefault = isDefault,
            IsCancel = isCancel
        };
        button.Click += (_, _) =>
        {
            Result = result;
            DialogResult = result != MessageBoxResult.Cancel;
            Close();
        };
        return button;
    }

    public static MessageBoxResult Show(Window? owner, string message, string title,
        MessageWindowButtonSet buttons = MessageWindowButtonSet.Ok,
        MessageWindowIcon icon = MessageWindowIcon.None,
        MessageWindowButtonLabels? labels = null,
        bool destructivePrimary = false,
        Action? onClosing = null)
    {
        var window = new SplixoMessageWindow(message, title, buttons, icon, labels, destructivePrimary);
        if (owner is not null)
        {
            try { window.Owner = owner; }
            catch { window.WindowStartupLocation = WindowStartupLocation.CenterScreen; }
        }
        else
        {
            window.WindowStartupLocation = WindowStartupLocation.CenterScreen;
        }
        if (onClosing is not null)
            window.Closing += (_, _) => onClosing();
        window.ShowDialog();
        return window.Result == MessageBoxResult.None && buttons == MessageWindowButtonSet.Ok
            ? MessageBoxResult.OK
            : window.Result;
    }
}
