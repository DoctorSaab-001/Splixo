using System.Net.Http;
using System.Net.Http.Json;
using System.Text.Json;

namespace Splixo.Windows;

internal sealed class SplixoApi : IDisposable
{
    private static readonly JsonSerializerOptions JsonOptions = new(JsonSerializerDefaults.Web)
    {
        PropertyNameCaseInsensitive = true
    };

    private readonly HttpClient _http;
    private readonly HttpClient _httpLong;

    public SplixoApi(string address)
    {
        var baseAddress = new Uri(address, UriKind.Absolute);
        _http = new HttpClient
        {
            BaseAddress = baseAddress,
            Timeout = TimeSpan.FromSeconds(8)
        };
        _httpLong = new HttpClient
        {
            BaseAddress = baseAddress,
            Timeout = TimeSpan.FromMinutes(5)
        };
    }

    public async Task<bool> IsReachableAsync(TimeSpan timeout, CancellationToken cancellationToken = default)
    {
        try
        {
            using var cts = CancellationTokenSource.CreateLinkedTokenSource(cancellationToken);
            cts.CancelAfter(timeout);
            using var response = await _http.GetAsync("/api/status", cts.Token);
            return response.IsSuccessStatusCode;
        }
        catch
        {
            return false;
        }
    }

    public Task<T> GetAsync<T>(string path, CancellationToken cancellationToken = default) =>
        SendAsync<T>(HttpMethod.Get, path, null, cancellationToken);

    public async Task<T?> GetOptionalAsync<T>(string path, CancellationToken cancellationToken = default) where T : class
    {
        using var request = new HttpRequestMessage(HttpMethod.Get, path);
        using var response = await _http.SendAsync(request, cancellationToken);
        var content = await response.Content.ReadAsStringAsync(cancellationToken);
        if (!response.IsSuccessStatusCode)
            throw new SplixoApiException($"Request to {path} failed ({(int)response.StatusCode}).", null);
        if (string.IsNullOrWhiteSpace(content) || string.Equals(content.Trim(), "null", StringComparison.Ordinal))
            return null;
        return JsonSerializer.Deserialize<T>(content, JsonOptions);
    }

    public Task<T> PostAsync<T>(string path, object body, CancellationToken cancellationToken = default) =>
        SendAsync<T>(HttpMethod.Post, path, body, cancellationToken);

    // Certificate trust prompts (certutil) can wait on the user's Yes/No choice,
    // so these endpoints need a longer timeout than ordinary dashboard calls.
    public Task<T> PostLongAsync<T>(string path, object body, CancellationToken cancellationToken = default) =>
        SendAsync<T>(HttpMethod.Post, path, body, cancellationToken, _httpLong);

    public Task PostAsync(string path, object body, CancellationToken cancellationToken = default) =>
        SendAsync<JsonElement>(HttpMethod.Post, path, body, cancellationToken);

    public Task<YouTubeProbe> ProbeYouTubeAsync(string url, CancellationToken cancellationToken = default) =>
        SendAsync<YouTubeProbe>(HttpMethod.Post, "/api/youtube/formats", new { url }, cancellationToken);

    public Task<YouTubeJob> DownloadYouTubeAsync(string url, string formatId, string outputDirectory, CancellationToken cancellationToken = default) =>
        SendAsync<YouTubeJob>(HttpMethod.Post, "/api/youtube/download",
            new { url, formatId, outputDirectory }, cancellationToken);

    public Task<YouTubeJob[]> GetYouTubeJobsAsync(CancellationToken cancellationToken = default) =>
        SendAsync<YouTubeJob[]>(HttpMethod.Get, "/api/youtube/jobs", null, cancellationToken);

    public Task<YouTubeHistoryEntry[]> GetYouTubeHistoryAsync(CancellationToken cancellationToken = default) =>
        SendAsync<YouTubeHistoryEntry[]>(HttpMethod.Get, "/api/youtube/history", null, cancellationToken);

    public Task<DownloadLocationSnapshot> GetDownloadLocationAsync(CancellationToken cancellationToken = default) =>
        SendAsync<DownloadLocationSnapshot>(HttpMethod.Get, "/api/download-location", null, cancellationToken);

    public Task<object> CancelYouTubeAsync(string id, CancellationToken cancellationToken = default) =>
        SendAsync<object>(HttpMethod.Post, "/api/youtube/cancel", new { id }, cancellationToken);

    public Task<YouTubeJob> ResumeYouTubeAsync(string id, CancellationToken cancellationToken = default) =>
        SendAsync<YouTubeJob>(HttpMethod.Post, "/api/youtube/resume", new { id }, cancellationToken);

    private async Task<T> SendAsync<T>(
        HttpMethod method,
        string path,
        object? body,
        CancellationToken cancellationToken,
        HttpClient? client = null)
    {
        var http = client ?? _http;
        using var request = new HttpRequestMessage(method, path);
        if (method != HttpMethod.Get)
        {
            request.Headers.Add("X-Splixo-Request", "1");
            request.Content = JsonContent.Create(body, options: JsonOptions);
        }

        using var response = await http.SendAsync(request, cancellationToken);
        var content = await response.Content.ReadAsStringAsync(cancellationToken);
        if (!response.IsSuccessStatusCode)
        {
            var message = $"Request to {path} failed ({(int)response.StatusCode}).";
            List<DownloadSnapshot>? duplicates = null;
            try
            {
                using var document = JsonDocument.Parse(content);
                if (document.RootElement.TryGetProperty("error", out var error))
                    message = error.GetString() ?? message;
                if (document.RootElement.TryGetProperty("duplicates", out var duplicateItems))
                    duplicates = duplicateItems.Deserialize<List<DownloadSnapshot>>(JsonOptions);
            }
            catch (JsonException)
            {
                if (!string.IsNullOrWhiteSpace(content))
                    message = content;
            }

            throw new SplixoApiException(message, duplicates);
        }

        if (typeof(T) == typeof(bool) && string.IsNullOrWhiteSpace(content))
            return (T)(object)true;

        var result = JsonSerializer.Deserialize<T>(content, JsonOptions);
        return result ?? throw new InvalidOperationException($"The Splixo service returned an empty response for {path}.");
    }

    public void Dispose()
    {
        _http.Dispose();
        _httpLong.Dispose();
    }
}

internal sealed class SplixoApiException(string message, IReadOnlyList<DownloadSnapshot>? duplicates)
    : InvalidOperationException(message)
{
    public IReadOnlyList<DownloadSnapshot>? Duplicates { get; } = duplicates;
}
