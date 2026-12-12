using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Windows;

namespace Splixo.Windows;

public partial class App : System.Windows.Application
{
    private const string MutexName = "Local\\Splixo.Native.Windows.UI";
    private const int SwRestore = 9;
    private Mutex? _instanceMutex;
    private bool _ownsInstanceMutex;

    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    private static extern nint FindWindow(string? className, string windowName);

    [DllImport("user32.dll")]
    private static extern bool ShowWindow(nint window, int command);

    [DllImport("user32.dll")]
    private static extern bool SetForegroundWindow(nint window);

    protected override void OnStartup(StartupEventArgs e)
    {
        _instanceMutex = new Mutex(initiallyOwned: true, MutexName, out var createdNew);
        _ownsInstanceMutex = createdNew;
        if (!createdNew)
        {
            BringExistingWindowForward();
            Shutdown();
            return;
        }

        base.OnStartup(e);
        var window = new MainWindow();
        MainWindow = window;
        window.Show();
    }

    protected override void OnExit(ExitEventArgs e)
    {
        if (_ownsInstanceMutex)
            _instanceMutex?.ReleaseMutex();
        _instanceMutex?.Dispose();
        base.OnExit(e);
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
