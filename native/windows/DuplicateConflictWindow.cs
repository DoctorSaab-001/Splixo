using System.Windows;
using System.Windows.Controls;
using System.Windows.Data;

namespace Splixo.Windows;

internal enum DuplicateChoice
{
    None,
    AddCopy,
    Overwrite,
    Resume
}

internal sealed class DuplicateConflictWindow : Window
{
    private readonly System.Windows.Controls.ListBox _matches;
    private readonly System.Windows.Controls.Button _overwrite;
    private readonly System.Windows.Controls.Button _resume;

    public DuplicateChoice Choice { get; private set; }
    public DownloadSnapshot? SelectedMatch => _matches.SelectedItem as DownloadSnapshot;

    public DuplicateConflictWindow(IReadOnlyList<DownloadSnapshot> matches)
    {
        Title = "Duplicate download";
        Width = 480;
        Height = 410;
        MinWidth = 440;
        MinHeight = 360;
        ResizeMode = ResizeMode.CanResize;
        WindowStartupLocation = WindowStartupLocation.CenterOwner;
        Background = (System.Windows.Media.Brush)System.Windows.Application.Current.FindResource("CanvasBrush");

        var root = new DockPanel { Margin = new Thickness(20) };
        Content = root;

        var explanation = new TextBlock
        {
            Text = "This URL or filename already exists. Choose what to do with the existing download.",
            TextWrapping = TextWrapping.Wrap,
            Margin = new Thickness(0, 0, 0, 12)
        };
        DockPanel.SetDock(explanation, Dock.Top);
        root.Children.Add(explanation);

        var buttons = new StackPanel { Orientation = System.Windows.Controls.Orientation.Vertical, Margin = new Thickness(0, 12, 0, 0) };
        DockPanel.SetDock(buttons, Dock.Bottom);
        root.Children.Add(buttons);

        var addCopy = new System.Windows.Controls.Button
        {
            Content = "Add duplicate with numbered file name",
            ToolTip = "Keep both files and give the new download a numbered filename.",
            Margin = new Thickness(0, 0, 0, 7)
        };
        addCopy.Click += (_, _) => Select(DuplicateChoice.AddCopy);
        buttons.Children.Add(addCopy);

        _overwrite = new System.Windows.Controls.Button
        {
            Content = "Overwrite existing file",
            ToolTip = "Replace the completed download from the beginning.",
            Margin = new Thickness(0, 0, 0, 7)
        };
        _overwrite.Click += (_, _) => Select(DuplicateChoice.Overwrite);
        buttons.Children.Add(_overwrite);

        _resume = new System.Windows.Controls.Button
        {
            Content = "Resume existing download",
            ToolTip = "Continue saved progress using the new URL.",
            Margin = new Thickness(0, 0, 0, 7)
        };
        _resume.Click += (_, _) => Select(DuplicateChoice.Resume);
        buttons.Children.Add(_resume);

        var cancel = new System.Windows.Controls.Button { Content = "Cancel" };
        cancel.Click += (_, _) => Close();
        buttons.Children.Add(cancel);

        _matches = new System.Windows.Controls.ListBox
        {
            ItemsSource = matches,
            DisplayMemberPath = nameof(DownloadSnapshot.Name),
            SelectedIndex = 0
        };
        _matches.SelectionChanged += (_, _) => UpdateActions();
        _matches.ItemTemplate = CreateItemTemplate();
        root.Children.Add(_matches);
        UpdateActions();
    }

    private static DataTemplate CreateItemTemplate()
    {
        var template = new DataTemplate(typeof(DownloadSnapshot));
        var panel = new FrameworkElementFactory(typeof(StackPanel));
        var name = new FrameworkElementFactory(typeof(TextBlock));
        name.SetBinding(TextBlock.TextProperty, new System.Windows.Data.Binding(nameof(DownloadSnapshot.Name)));
        name.SetValue(TextBlock.FontWeightProperty, FontWeights.SemiBold);
        panel.AppendChild(name);
        var state = new FrameworkElementFactory(typeof(TextBlock));
        state.SetBinding(TextBlock.TextProperty, new System.Windows.Data.Binding(nameof(DownloadSnapshot.State)));
        state.SetValue(TextBlock.OpacityProperty, 0.72);
        panel.AppendChild(state);
        template.VisualTree = panel;
        return template;
    }

    private void UpdateActions()
    {
        var match = SelectedMatch;
        _overwrite.IsEnabled = match?.State == "completed";
        _resume.IsEnabled = match is { CanResume: true, State: "paused" or "failed" };
    }

    private void Select(DuplicateChoice choice)
    {
        Choice = choice;
        DialogResult = true;
        Close();
    }
}
