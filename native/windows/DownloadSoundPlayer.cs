using System.Diagnostics;
using System.IO;
using System.Media;

namespace Splixo.Windows;

internal enum DownloadSoundKind
{
    Start,
    Complete,
    Failure
}

internal sealed class DownloadSoundPlayer
{
    private const long CooldownMilliseconds = 500;
    private readonly object _sync = new();
    private readonly Dictionary<DownloadSoundKind, long> _lastPlayedAt = new();

    public bool Enabled { get; set; } = true;

    public bool Play(DownloadSoundKind kind)
    {
        if (!Enabled)
            return false;

        var path = Path.Combine(AppContext.BaseDirectory, FileNameFor(kind));
        if (!File.Exists(path))
        {
            Trace.WriteLine($"[Splixo] Sound file not found: {path}");
            return false;
        }

        var now = Environment.TickCount64;
        lock (_sync)
        {
            if (_lastPlayedAt.TryGetValue(kind, out var lastPlayed) &&
                now - lastPlayed < CooldownMilliseconds)
                return false;
            _lastPlayedAt[kind] = now;
        }

        _ = Task.Run(() =>
        {
            try
            {
                Trace.WriteLine($"[Splixo] Playing download sound: {kind}");
                using var player = new SoundPlayer(path);
                player.PlaySync();
            }
            catch (Exception exception)
            {
                Trace.WriteLine($"[Splixo] Could not play {kind} sound: {exception.Message}");
            }
        });
        return true;
    }

    private static string FileNameFor(DownloadSoundKind kind) => kind switch
    {
        DownloadSoundKind.Start => "download-start.wav",
        DownloadSoundKind.Complete => "download-complete.wav",
        DownloadSoundKind.Failure => "download-failure.wav",
        _ => throw new ArgumentOutOfRangeException(nameof(kind), kind, "Unknown download sound.")
    };
}
