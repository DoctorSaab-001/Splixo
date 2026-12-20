using System.Windows;
using System.Windows.Controls;
using System.Windows.Media;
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

internal sealed class SplixoMessageWindow : Window
{
    public MessageBoxResult Result { get; private set; } = MessageBoxResult.None;

    public SplixoMessageWindow(string message, string title, MessageWindowButtonSet buttons, MessageWindowIcon icon)
    {
        Title = title;
        Width = 520;
        MinHeight = 180;
        SizeToContent = SizeToContent.Height;
        ResizeMode = ResizeMode.NoResize;
        WindowStartupLocation = WindowStartupLocation.CenterOwner;
        Background = (Brush)System.Windows.Application.Current.FindResource("CanvasBrush");
        Foreground = (Brush)System.Windows.Application.Current.FindResource("InkBrush");
        WindowThemeHelper.ApplyDarkTitleBar(this);

        var root = new Grid { Margin = new Thickness(20) };
        root.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        root.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });

        var body = new Grid();
        body.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        body.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });

        var glyph = IconGlyph(icon);
        if (glyph is not null)
        {
            var iconBlock = new TextBlock
            {
                Text = glyph.Value.Glyph,
                FontFamily = new System.Windows.Media.FontFamily("Segoe MDL2 Assets"),
                FontSize = 28,
                Foreground = (Brush)System.Windows.Application.Current.FindResource(glyph.Value.BrushKey),
                Margin = new Thickness(0, 2, 14, 0),
                VerticalAlignment = VerticalAlignment.Top
            };
            body.Children.Add(iconBlock);
        }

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

        switch (buttons)
        {
            case MessageWindowButtonSet.Ok:
                buttonPanel.Children.Add(MakeButton("OK", MessageBoxResult.OK, isDefault: true, isCancel: true, accent: true));
                break;
            case MessageWindowButtonSet.YesNo:
                buttonPanel.Children.Add(MakeButton("Yes", MessageBoxResult.Yes, isDefault: true, isCancel: false, accent: true));
                buttonPanel.Children.Add(MakeButton("No", MessageBoxResult.No, isDefault: false, isCancel: true, accent: false));
                break;
            case MessageWindowButtonSet.YesNoCancel:
                buttonPanel.Children.Add(MakeButton("Yes", MessageBoxResult.Yes, isDefault: true, isCancel: false, accent: true));
                buttonPanel.Children.Add(MakeButton("No", MessageBoxResult.No, isDefault: false, isCancel: false, accent: false));
                buttonPanel.Children.Add(MakeButton("Cancel", MessageBoxResult.Cancel, isDefault: false, isCancel: true, accent: false));
                break;
        }

        root.Children.Add(buttonPanel);
        Content = root;
    }

    private static (string Glyph, string BrushKey)? IconGlyph(MessageWindowIcon icon) => icon switch
    {
        MessageWindowIcon.Information => ("\uE946", "AccentBrightBrush"),
        MessageWindowIcon.Warning => ("\uE7BA", "DangerBrush"),
        MessageWindowIcon.Question => ("\uE9CE", "AccentBrightBrush"),
        MessageWindowIcon.Error => ("\uEA39", "DangerBrush"),
        _ => null
    };

    private Button MakeButton(string label, MessageBoxResult result, bool isDefault, bool isCancel, bool accent)
    {
        var button = new Button
        {
            Content = label,
            MinWidth = 88,
            Margin = new Thickness(8, 0, 0, 0),
            IsDefault = isDefault,
            IsCancel = isCancel
        };
        if (accent)
        {
            button.Background = (Brush)System.Windows.Application.Current.FindResource("AccentSoftBrush");
            button.BorderBrush = (Brush)System.Windows.Application.Current.FindResource("AccentBrush");
        }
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
        MessageWindowIcon icon = MessageWindowIcon.None)
    {
        var window = new SplixoMessageWindow(message, title, buttons, icon);
        if (owner is not null)
        {
            try { window.Owner = owner; }
            catch { window.WindowStartupLocation = WindowStartupLocation.CenterScreen; }
        }
        else
        {
            window.WindowStartupLocation = WindowStartupLocation.CenterScreen;
        }
        window.ShowDialog();
        return window.Result == MessageBoxResult.None && buttons == MessageWindowButtonSet.Ok
            ? MessageBoxResult.OK
            : window.Result;
    }
}
