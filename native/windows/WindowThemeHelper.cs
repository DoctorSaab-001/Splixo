using System.Runtime.InteropServices;
using System.Windows;
using System.Windows.Interop;

namespace Splixo.Windows;

internal static class WindowThemeHelper
{
    private const int DwmwaUseImmersiveDarkMode = 20;
    private const int DwmwaUseImmersiveDarkModeBefore20H1 = 19;
    private const int SwpNosize = 0x0001;
    private const int SwpNomove = 0x0002;
    private const int SwpNozorder = 0x0004;
    private const int SwpNoactivate = 0x0010;
    private const int SwpFramechanged = 0x0020;

    [DllImport("dwmapi.dll")]
    private static extern int DwmSetWindowAttribute(nint hwnd, int attribute, ref int value, int valueSize);

    [DllImport("user32.dll", SetLastError = true)]
    private static extern bool SetWindowPos(nint hWnd, nint hWndInsertAfter, int x, int y, int cx, int cy, uint uFlags);

    [DllImport("uxtheme.dll", EntryPoint = "#135", SetLastError = true, CharSet = CharSet.Unicode)]
    private static extern int SetPreferredAppMode(int preferredAppMode);

    public static void InitializeAppTheme()
    {
        // AllowDark = 1. Makes Win32 popups (menus, scrollbars where supported) prefer dark mode.
        try
        {
            _ = SetPreferredAppMode(1);
        }
        catch
        {
            // Not supported on older Windows builds; WPF styles still apply.
        }
    }

    public static void ApplyDarkTitleBar(Window window)
    {
        if (window.IsLoaded)
        {
            ApplyToHandle(window);
            return;
        }

        window.SourceInitialized += (_, _) => ApplyToHandle(window);
    }

    private static void ApplyToHandle(Window window)
    {
        var handle = new WindowInteropHelper(window).Handle;
        if (handle == nint.Zero)
            return;

        var dark = 1;
        if (DwmSetWindowAttribute(handle, DwmwaUseImmersiveDarkMode, ref dark, sizeof(int)) != 0)
            DwmSetWindowAttribute(handle, DwmwaUseImmersiveDarkModeBefore20H1, ref dark, sizeof(int));

        // Ensure the non-client frame repaints with the new attribute.
        SetWindowPos(handle, nint.Zero, 0, 0, 0, 0,
            SwpNomove | SwpNosize | SwpNozorder | SwpNoactivate | SwpFramechanged);
    }
}
