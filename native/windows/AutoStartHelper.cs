using System.IO;
using Microsoft.Win32;

namespace Splixo.Windows;

internal static class AutoStartHelper
{
    private const string RunKeyPath = @"Software\Microsoft\Windows\CurrentVersion\Run";
    private const string ValueName = "Splixo";

    private static string LauncherPath => Path.Combine(AppContext.BaseDirectory, "splixo-client.exe");

    public static bool IsEnabled()
    {
        try
        {
            using var key = Registry.CurrentUser.OpenSubKey(RunKeyPath, false);
            return key?.GetValue(ValueName) is string command && PointsToCurrentLauncher(command);
        }
        catch
        {
            return false;
        }
    }

    public static bool SetEnabled(bool enabled)
    {
        try
        {
            using var key = Registry.CurrentUser.OpenSubKey(RunKeyPath, true) ??
                            Registry.CurrentUser.CreateSubKey(RunKeyPath, true);
            if (key is null)
                return false;

            if (enabled)
                key.SetValue(ValueName, $"\"{LauncherPath}\"", RegistryValueKind.String);
            else
                key.DeleteValue(ValueName, false);
            return true;
        }
        catch
        {
            return false;
        }
    }

    private static bool PointsToCurrentLauncher(string command)
    {
        var path = command.Trim();
        if (path.StartsWith('"'))
        {
            var end = path.IndexOf('"', 1);
            if (end <= 1)
                return false;
            path = path[1..end];
        }
        else
        {
            var separator = path.IndexOf(' ', StringComparison.Ordinal);
            if (separator >= 0)
                path = path[..separator];
        }
        return string.Equals(path, LauncherPath, StringComparison.OrdinalIgnoreCase);
    }
}
