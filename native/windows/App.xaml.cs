using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Windows;

namespace Splixo.Windows;

public partial class App : System.Windows.Application
{
    private const string MutexName = "Local\\Splixo.Native.Windows.UI";
    private const string ShowEventName = "Local\\Splixo.Native.Windows.UI.Show";
    private const string CloseEventName = "Local\\Splixo.Native.Windows.UI.Close";
    private const int SwRestore = 9;
    private Mutex? _instanceMutex;
    private bool _ownsInstanceMutex;
    private EventWaitHandle? _showEvent;
    private EventWaitHandle? _closeEvent;
    private RegisteredWaitHandle? _showWaitHandle;
    private RegisteredWaitHandle? _closeWaitHandle;

    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    private static extern nint FindWindow(string? className, string windowName);

    [DllImport("user32.dll")]
    private static extern bool ShowWindow(nint window, int command);

    [DllImport("user32.dll")]
    private static extern bool SetForegroundWindow(nint window);

    protected override void OnStartup(StartupEventArgs e)
    {
        WindowThemeHelper.InitializeAppTheme();

        var taskbarAction = e.Args
            .FirstOrDefault(arg => arg.StartsWith("--taskbar-action=", StringComparison.Ordinal))
            ?.Split('=', 2)[1];

        _instanceMutex = new Mutex(initiallyOwned: true, MutexName, out var createdNew);
        _ownsInstanceMutex = createdNew;
        if (!createdNew)
        {
            if (string.Equals(taskbarAction, "close", StringComparison.Ordinal))
                SignalExistingInstance(CloseEventName);
            else if (!SignalExistingInstance(ShowEventName))
                BringExistingWindowForward();
            Shutdown();
            return;
        }

        if (string.Equals(taskbarAction, "close", StringComparison.Ordinal))
        {
            Shutdown();
            return;
        }

        base.OnStartup(e);
        var window = new MainWindow();
        MainWindow = window;
        RegisterActivationEvents(window);
        window.Show();
    }

    protected override void OnExit(ExitEventArgs e)
    {
        if (MainWindow is MainWindow mainWindow)
            mainWindow.CloseProgressWindowsForExit();
        _showWaitHandle?.Unregister(null);
        _closeWaitHandle?.Unregister(null);
        _showEvent?.Dispose();
        _closeEvent?.Dispose();
        if (_ownsInstanceMutex)
            _instanceMutex?.ReleaseMutex();
        _instanceMutex?.Dispose();
        base.OnExit(e);
    }

    private void RegisterActivationEvents(MainWindow window)
    {
        _showEvent = new EventWaitHandle(false, EventResetMode.AutoReset, ShowEventName);
        _closeEvent = new EventWaitHandle(false, EventResetMode.AutoReset, CloseEventName);
        _showWaitHandle = ThreadPool.RegisterWaitForSingleObject(
            _showEvent,
            (_, timedOut) =>
            {
                if (!timedOut)
                    Dispatcher.BeginInvoke(window.ShowFromTray);
            },
            null,
            Timeout.Infinite,
            executeOnlyOnce: false);
        _closeWaitHandle = ThreadPool.RegisterWaitForSingleObject(
            _closeEvent,
            (_, timedOut) =>
            {
                if (!timedOut)
                    Dispatcher.BeginInvoke(window.ExitFromActivation);
            },
            null,
            Timeout.Infinite,
            executeOnlyOnce: false);
    }

    private static bool SignalExistingInstance(string eventName)
    {
        try
        {
            using var handle = EventWaitHandle.OpenExisting(eventName);
            return handle.Set();
        }
        catch (WaitHandleCannotBeOpenedException)
        {
            return false;
        }
    }

    private static void BringExistingWindowForward()
    {
        var deadline = Stopwatch.StartNew();
        while (deadline.Elapsed < TimeSpan.FromSeconds(2))
        {
            var window = FindWindow(null, "Splixo");
            if (window != 0)
            {
                ShowWindow(window, SwRestore);
                SetForegroundWindow(window);
                return;
            }
            Thread.Sleep(100);
        }
    }
}
