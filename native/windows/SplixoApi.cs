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
