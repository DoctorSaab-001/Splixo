using System.IO;
using System.Text.Json;

namespace Splixo.Windows;

internal sealed class WindowsUiPreferences
{
    public Dictionary<string, string> CategoryFolders { get; set; } = new(StringComparer.OrdinalIgnoreCase);
    public string? RememberedDuplicateAction { get; set; }
    public bool ShowProgressWindowOnStart { get; set; } = true;
    public bool EnableDownloadSounds { get; set; } = true;
    public bool StartOnWindowsLogin { get; set; }
}

internal static class WindowsPreferences
{
    private static readonly JsonSerializerOptions JsonOptions = new(JsonSerializerDefaults.Web)
    {
        WriteIndented = true
    };

    private static string PreferencesPath => Path.Combine(
        Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
        "Splixo",
        "windows-ui-preferences.json");

    public static WindowsUiPreferences Load()
    {
        try
        {
            if (!File.Exists(PreferencesPath))
                return new WindowsUiPreferences();
            var json = File.ReadAllText(PreferencesPath);
            var loaded = JsonSerializer.Deserialize<WindowsUiPreferences>(json, JsonOptions);
            if (loaded is null)
                return new WindowsUiPreferences();
            loaded.CategoryFolders = new Dictionary<string, string>(
                loaded.CategoryFolders ?? [],
                StringComparer.OrdinalIgnoreCase);
            return loaded;
        }
        catch
        {
            return new WindowsUiPreferences();
        }
    }

    public static void Save(WindowsUiPreferences preferences)
    {
        try
        {
            var directory = Path.GetDirectoryName(PreferencesPath);
            if (!string.IsNullOrWhiteSpace(directory))
                Directory.CreateDirectory(directory);
            File.WriteAllText(PreferencesPath, JsonSerializer.Serialize(preferences, JsonOptions));
        }
        catch
        {
            // Ignore preference persistence failures so downloads can proceed.
        }
    }
}
