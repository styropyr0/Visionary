using System;
using System.Buffers;
using System.Collections.Generic;
using System.Globalization;
using System.IO;
using System.IO.Compression;
using System.Linq;
using System.Net;
using System.Net.Http;
using System.Net.Http.Headers;
using System.Text.Encodings.Web;
using System.Text.Json;
using System.Text.RegularExpressions;
using System.Threading;
using System.Threading.Tasks;
using Microsoft.Extensions.Logging;

namespace Styropyr0.Visionary;

/// <summary>
/// A visionary:// URL: sends rows to the Visionary server over HTTP instead of a database
/// (SPEC.md "Pushing over HTTP"). Reads table, columns and rows back out of the SDK's own
/// INSERTs; the server creates the tables and deletes old rows itself.
/// </summary>
internal sealed class PushStore : IStore, IDisposable
{
    public const string ApiPath = "/api/ingest/push";

    /// <summary>Splits a batch into requests; the server takes 16 MB.</summary>
    public const int MaxJson = 4 << 20;

    private const int MaxReply = 4 << 20;
    private const string Scheme = "visionary://";
    private const string Invalid =
        "visionary: the visionary:// URL is not valid; copy it again from Settings → API keys (visionary://KEY@host?environment=production)";

    private static readonly Regex InsertHead = new(@"^INSERT INTO (\w+) \(([^)]*)\)", RegexOptions.CultureInvariant);
    private static readonly Regex SettingQuery = new(@"FROM visionary_settings WHERE name (LIKE|=) '([^'%]*)%?'\z", RegexOptions.CultureInvariant);

    private readonly HttpClient _http;
    private readonly ILogger? _logger;
    private int _rejectedLogged;

    public PushStore(string raw, ILogger? logger = null)
    {
        // Uri's own exceptions are not passed on: nothing here may repeat the URL
        if (!Uri.TryCreate(raw.Trim(), UriKind.Absolute, out var u) || u.Host.Length == 0)
        {
            throw new InvalidOperationException(Invalid);
        }
        var key = Uri.UnescapeDataString(u.UserInfo.Split(':')[0]);
        if (key.Length == 0 || key.Any(c => c is <= ' ' or > '~'))
        {
            throw new InvalidOperationException(Invalid);
        }
        var query = Query(u.Query);
        var scheme = query.GetValueOrDefault("tls", "").ToLowerInvariant() switch
        {
            "" => IsLoopback(u.Host) ? "http" : "https",
            "off" or "false" or "0" => "http",
            "on" or "true" or "1" => "https",
            _ => throw new InvalidOperationException("visionary: tls in the visionary:// URL must be on or off"),
        };
        BaseUrl = scheme + "://" + u.Authority + u.AbsolutePath.TrimEnd('/') + ApiPath;
        if (!Uri.TryCreate(BaseUrl, UriKind.Absolute, out _))
        {
            throw new InvalidOperationException(Invalid);
        }
        Key = key;
        Environment = query.GetValueOrDefault("environment") is { Length: > 0 } e ? e : null;
        Describe = $"the Visionary server at {u.Authority}";
        _logger = logger;
        // No redirects: they turn the POST into a GET or take the key elsewhere. No propagator:
        // these calls are the SDK's own, so they get no activity and no trace headers.
        var handler = new SocketsHttpHandler
        {
            AllowAutoRedirect = false,
            UseCookies = false,
            ActivityHeadersPropagator = null,
            PooledConnectionLifetime = TimeSpan.FromMinutes(5),
        };
        _http = new HttpClient(handler) { Timeout = TimeSpan.FromSeconds(30), MaxResponseContentBufferSize = MaxReply };
        _http.DefaultRequestHeaders.Authorization = new AuthenticationHeaderValue("Bearer", key);
    }

    public static bool IsUrl(string? raw) =>
        raw is not null && raw.TrimStart().StartsWith(Scheme, StringComparison.OrdinalIgnoreCase);

    internal string BaseUrl { get; }

    internal string Key { get; }

    /// <summary>The environment the URL names, as written; it wins over the option.</summary>
    public string? Environment { get; }

    /// <summary>Only for batching and the SQL text; nothing here reaches PostgreSQL.</summary>
    public VisionaryDialect Dialect => VisionaryDialect.Postgres;

    public bool StringParams => false;

    public string Describe { get; }

    public Task ExecScriptAsync(string script, CancellationToken ct) => Task.CompletedTask;

    /// <summary>Deleting old rows is the server's job.</summary>
    public Task<long> ExecChangesAsync(string sql, object?[] args, CancellationToken ct) => Task.FromResult(0L);

    public Task<List<string>> ColumnsAsync(string query, CancellationToken ct) => Task.FromResult(new List<string>());

    public async Task BatchAsync(IReadOnlyList<Stmt> stmts, CancellationToken ct)
    {
        var row = new ArrayBufferWriter<byte>();
        using var json = new Utf8JsonWriter(row, PushBody.Json);
        var body = new PushBody();
        try
        {
            foreach (var st in stmts)
            {
                var head = InsertHead.Match(st.Sql);
                if (!head.Success)
                {
                    throw new InvalidOperationException("push: not an insert");
                }
                var table = head.Groups[1].Value;
                var columns = head.Groups[2].Value.Split(", ");
                for (var i = 0; i + columns.Length <= st.Args.Length; i += columns.Length)
                {
                    row.ResetWrittenCount();
                    json.Reset();
                    WriteRow(json, st.Args, i, columns.Length);
                    if (body.Size > 0 && body.Size + row.WrittenCount > MaxJson)
                    {
                        await SendAsync(body, ct).ConfigureAwait(false);
                        body.Dispose();
                        body = new PushBody();
                    }
                    body.Add(head.Value, table, columns, row.WrittenSpan);
                }
            }
            if (body.Size > 0)
            {
                await SendAsync(body, ct).ConfigureAwait(false);
            }
        }
        finally
        {
            body.Dispose();
        }
    }

    /// <summary>Answers the settings reads the SDK makes.</summary>
    public async Task<List<string?[]>> RowsAsync(string query, CancellationToken ct)
    {
        var m = SettingQuery.Match(query);
        if (!m.Success)
        {
            throw new InvalidOperationException("push: this read is not available");
        }
        var byName = m.Groups[1].Value == "=";
        var path = $"/settings?{(byName ? "name" : "prefix")}={Uri.EscapeDataString(m.Groups[2].Value)}";
        using var answer = await CallAsync(HttpMethod.Get, path, null, ct).ConfigureAwait(false);
        if (!answer.RootElement.TryGetProperty("settings", out var settings) || settings.ValueKind != JsonValueKind.Array)
        {
            throw NotVisionary();
        }
        var rows = new List<string?[]>();
        foreach (var s in settings.EnumerateArray())
        {
            if (s.ValueKind == JsonValueKind.Array && s.GetArrayLength() == 2)
            {
                rows.Add(byName ? new string?[] { s[1].ToString() } : new string?[] { s[0].ToString(), s[1].ToString() });
            }
        }
        return rows;
    }

    /// <summary>How long to wait before sending a failed batch again; null when that cannot help.</summary>
    internal static TimeSpan? RetryWait(Exception error, int attempt)
    {
        var wait = TimeSpan.FromSeconds(Math.Min(1 << Math.Min(attempt - 1, 4), 10));
        switch (error)
        {
            case PushException { Status: 408 or 429 or >= 500 } p:
                var asked = p.RetryAfter < TimeSpan.FromSeconds(30) ? p.RetryAfter : TimeSpan.FromSeconds(30);
                return asked > wait ? asked : wait;
            case HttpRequestException or OperationCanceledException or IOException:
                return wait;
            default:
                return null;
        }
    }

    public void Dispose() => _http.Dispose();

    private async Task SendAsync(PushBody body, CancellationToken ct)
    {
        using var answer = await CallAsync(HttpMethod.Post, "/rows", body.Finish(), ct).ConfigureAwait(false);
        if (answer.RootElement.TryGetProperty("rejected", out var r) && r.ValueKind == JsonValueKind.Number &&
            r.TryGetInt64(out var rejected) && rejected > 0 && Interlocked.Exchange(ref _rejectedLogged, 1) == 0)
        {
            _logger?.LogWarning("visionary: the server did not take {Rejected} rows; it may be older than this SDK", rejected);
        }
    }

    private async Task<JsonDocument> CallAsync(HttpMethod method, string path, byte[]? zipped, CancellationToken ct)
    {
        Suppress.Enter();
        using var req = new HttpRequestMessage(method, BaseUrl + path);
        if (zipped is not null)
        {
            req.Content = new ByteArrayContent(zipped);
            req.Content.Headers.ContentType = new MediaTypeHeaderValue("application/json");
            req.Content.Headers.ContentEncoding.Add("gzip");
        }
        using var resp = await _http.SendAsync(req, ct).ConfigureAwait(false);
        var raw = await resp.Content.ReadAsByteArrayAsync(ct).ConfigureAwait(false);
        if (resp.StatusCode != HttpStatusCode.OK)
        {
            throw Failure(resp, raw);
        }
        return ParseObject(raw) ?? throw NotVisionary();
    }

    private static PushException Failure(HttpResponseMessage resp, byte[] raw)
    {
        var status = (int)resp.StatusCode;
        string? message = null;
        if (status is >= 300 and < 400)
        {
            message = "the server redirects; use the address it redirects to in the visionary:// URL";
        }
        else
        {
            using var said = ParseObject(raw);
            if (said is not null && said.RootElement.TryGetProperty("error", out var e) && e.ValueKind == JsonValueKind.String)
            {
                message = e.GetString();
            }
        }
        if (string.IsNullOrEmpty(message))
        {
            message = string.IsNullOrEmpty(resp.ReasonPhrase) ? "request failed" : resp.ReasonPhrase;
        }
        return new PushException(status, message, resp.Headers.RetryAfter?.Delta ?? TimeSpan.Zero);
    }

    private static PushException NotVisionary() =>
        new(404, "the answer is not from a Visionary server with data push; check the host in the URL and the server's version", TimeSpan.Zero);

    private static JsonDocument? ParseObject(byte[] raw)
    {
        try
        {
            var doc = JsonDocument.Parse(raw);
            if (doc.RootElement.ValueKind == JsonValueKind.Object)
            {
                return doc;
            }
            doc.Dispose();
        }
        catch (JsonException)
        {
        }
        return null;
    }

    private static void WriteRow(Utf8JsonWriter json, object?[] args, int start, int count)
    {
        json.WriteStartArray();
        for (var i = start; i < start + count; i++)
        {
            switch (args[i])
            {
                case null:
                    json.WriteNullValue();
                    break;
                case string s:
                    json.WriteStringValue(s);
                    break;
                case long l:
                    json.WriteNumberValue(l);
                    break;
                case int n:
                    json.WriteNumberValue(n);
                    break;
                case double d when double.IsFinite(d):
                    json.WriteNumberValue(d);
                    break;
                case double:
                    json.WriteNullValue(); // JSON has no NaN or infinity
                    break;
                case bool b:
                    json.WriteNumberValue(b ? 1 : 0);
                    break;
                default:
                    json.WriteStringValue(Convert.ToString(args[i], CultureInfo.InvariantCulture));
                    break;
            }
        }
        json.WriteEndArray();
        json.Flush();
    }

    private static bool IsLoopback(string host) =>
        host.Equals("localhost", StringComparison.OrdinalIgnoreCase) ||
        host.EndsWith(".localhost", StringComparison.OrdinalIgnoreCase) ||
        (IPAddress.TryParse(host.Trim('[', ']'), out var ip) && IPAddress.IsLoopback(ip));

    private static Dictionary<string, string> Query(string query)
    {
        var values = new Dictionary<string, string>(StringComparer.Ordinal);
        foreach (var pair in query.TrimStart('?').Split('&', StringSplitOptions.RemoveEmptyEntries))
        {
            var kv = pair.Split('=', 2);
            values.TryAdd(Uri.UnescapeDataString(kv[0]), kv.Length > 1 ? Uri.UnescapeDataString(kv[1].Replace('+', ' ')) : "");
        }
        return values;
    }
}

/// <summary>An answer other than 200.</summary>
internal sealed class PushException : Exception
{
    public PushException(int status, string message, TimeSpan retryAfter) : base($"push: status {status}: {message}")
    {
        Status = status;
        RetryAfter = retryAfter;
    }

    public int Status { get; }

    public TimeSpan RetryAfter { get; }
}

/// <summary>One gzipped request body, filled row by row.</summary>
internal sealed class PushBody : IDisposable
{
    public static readonly JsonWriterOptions Json = new() { Encoder = JavaScriptEncoder.UnsafeRelaxedJsonEscaping };

    private readonly MemoryStream _zipped = new();
    private readonly GZipStream _gzip;
    private readonly Utf8JsonWriter _json;
    private string? _open;

    public PushBody()
    {
        _gzip = new GZipStream(_zipped, CompressionLevel.Fastest, leaveOpen: true);
        _json = new Utf8JsonWriter(_gzip, Json);
        _json.WriteStartObject();
        _json.WriteStartArray("tables");
    }

    /// <summary>Bytes of row JSON so far, uncompressed.</summary>
    public int Size { get; private set; }

    public void Add(string head, string table, string[] columns, ReadOnlySpan<byte> row)
    {
        if (_open != head)
        {
            CloseTable();
            _open = head;
            _json.WriteStartObject();
            _json.WriteString("table", table);
            _json.WriteStartArray("columns");
            foreach (var c in columns)
            {
                _json.WriteStringValue(c);
            }
            _json.WriteEndArray();
            _json.WriteStartArray("rows");
        }
        _json.WriteRawValue(row, skipInputValidation: true);
        Size += row.Length + 1;
        if (_json.BytesPending > 1 << 16)
        {
            _json.Flush();
        }
    }

    public byte[] Finish()
    {
        CloseTable();
        _json.WriteEndArray();
        _json.WriteEndObject();
        _json.Dispose(); // flushes, so before the stream it writes to
        _gzip.Dispose();
        return _zipped.ToArray();
    }

    public void Dispose()
    {
        _json.Dispose();
        _gzip.Dispose();
        _zipped.Dispose();
    }

    private void CloseTable()
    {
        if (_open is not null)
        {
            _json.WriteEndArray();
            _json.WriteEndObject();
        }
    }
}
