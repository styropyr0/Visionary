using System;
using System.Collections.Generic;
using System.IO;
using System.IO.Compression;
using System.Linq;
using System.Net.Http;
using System.Text.Json;
using System.Threading;
using System.Threading.Tasks;
using Microsoft.AspNetCore.Builder;
using Microsoft.AspNetCore.Hosting;
using Microsoft.AspNetCore.Http;
using Microsoft.Extensions.DependencyInjection;
using Microsoft.Extensions.Logging;
using Microsoft.Extensions.Logging.Abstractions;
using Microsoft.Extensions.Options;
using Xunit;

namespace Styropyr0.Visionary.Tests;

/// <summary>SPEC.md "Pushing over HTTP": the cases of sdks/go/push_test.go.</summary>
[Collection(BackgroundTests.AgentCollection)]
public sealed class PushTests
{
    [Theory]
    [InlineData("visionary://vis_k@vis.example.com", "https://vis.example.com/api/ingest/push")]
    [InlineData("visionary://vis_k@vis.example.com:8443/base/", "https://vis.example.com:8443/base/api/ingest/push")]
    [InlineData("visionary://vis_k@localhost:8090?environment=stage", "http://localhost:8090/api/ingest/push")]
    [InlineData("visionary://vis_k@localhost:443", "http://localhost:443/api/ingest/push")]
    [InlineData("visionary://vis_k@app.localhost:8090", "http://app.localhost:8090/api/ingest/push")]
    [InlineData("visionary://vis_k@127.0.0.1:8090", "http://127.0.0.1:8090/api/ingest/push")]
    [InlineData("visionary://vis_k@visionary:8090?tls=off", "http://visionary:8090/api/ingest/push")]
    [InlineData("visionary://vis_k@localhost:8090?tls=on", "https://localhost:8090/api/ingest/push")]
    [InlineData("VISIONARY://vis_k@localhost.example.com?environment=eu&unknown=yes", "https://localhost.example.com/api/ingest/push")]
    public void ReadsTheUrl(string raw, string want)
    {
        Assert.True(PushStore.IsUrl(raw));
        using var store = new PushStore(raw);
        Assert.Equal(want, store.BaseUrl);
        Assert.Equal("vis_k", store.Key);
        Assert.DoesNotContain("vis_k", store.Describe);
    }

    [Fact]
    public void Ipv6LoopbackUsesHttp()
    {
        using var store = new PushStore("visionary://vis_k@[::1]:8090");
        Assert.Equal(new Uri("http://[::1]:8090/api/ingest/push"), new Uri(store.BaseUrl));
    }

    [Theory]
    [InlineData("visionary://")]
    [InlineData("visionary://host")]
    [InlineData("visionary://vis_secret@")]
    [InlineData("visionary://vis_secret@h:port")]
    [InlineData("visionary://vis_secret%0A@h")]
    [InlineData("visionary://vis_secret@h?tls=maybe")]
    [InlineData("visionary://vis_secret@h?environment=pre%20prod")]
    public void ABadUrlTurnsCollectionOffWithoutShowingTheKey(string raw)
    {
        var log = new Captured();
        var o = new VisionaryOptions { Environment = "production", DatabaseUrl = raw };
        using var agent = new VisionaryAgent(Options.Create(o), log);
        Assert.False(agent.Enabled);
        var line = Assert.Single(log.All());
        Assert.Contains("collection is off", line);
        Assert.DoesNotContain("vis_secret", line);
    }

    [Theory]
    [InlineData("?environment=Stage", "production", "stage")]
    [InlineData("?environment=stage", null, "stage")]
    [InlineData("", "production", "production")]
    public void TheEnvironmentOfTheUrlWins(string query, string? option, string want)
    {
        var o = new VisionaryOptions { Environment = option, DatabaseUrl = "visionary://vis_k@127.0.0.1:9" + query };
        using var agent = new VisionaryAgent(Options.Create(o), NullLoggerFactory.Instance);
        Assert.Equal(want, agent.Environment);
        Assert.IsType<PushStore>(agent.Store);
        Assert.Equal(Batches.DefaultSqlSize, Batches.Size(agent.Store, o.BatchSize));
        Assert.Equal(Batches.ParallelFlushes, Batches.Flushers(agent.Store));
    }

    [Fact]
    public async Task SendsTypedRows()
    {
        await using var server = await PushServer.StartAsync();
        using var store = server.Store();
        await store.BatchAsync(new[]
        {
            new Stmt("INSERT INTO spans (a, b) VALUES (?, ?), (?, ?), (?, ?)", new object?[] { "x", 1L, null, 2.5, "é\"", double.NaN }, 3),
            new Stmt(Schema.InsertSql("errors", new[] { "a" }, false), new object?[] { "e" }),
        }, CancellationToken.None);
        Assert.Equal(
            "{\"tables\":[{\"table\":\"spans\",\"columns\":[\"a\",\"b\"],\"rows\":[[\"x\",1],[null,2.5],[\"é\\\"\",null]]},"
            + "{\"table\":\"errors\",\"columns\":[\"a\"],\"rows\":[[\"e\"]]}]}",
            Assert.Single(server.Bodies()));
        Assert.Equal("Bearer vis_k", server.Auth);
        Assert.Equal("application/json", server.ContentType);
    }

    [Fact]
    public async Task SplitsLargeBatches()
    {
        await using var server = await PushServer.StartAsync();
        using var store = server.Store();
        var big = new string('a', 1500 << 10);
        var stmt = new Stmt(Schema.InsertSql("app_logs", new[] { "m" }, false), new object?[] { big });
        await store.BatchAsync(Batches.Combine(store, Enumerable.Repeat(stmt, 5).ToList()), CancellationToken.None);
        var bodies = server.Bodies();
        Assert.Equal(3, bodies.Count);
        Assert.All(bodies, b => Assert.True(b.Length <= PushStore.MaxJson + 1000));
        Assert.Equal(5, bodies.Sum(b =>
        {
            using var doc = JsonDocument.Parse(b);
            return doc.RootElement.GetProperty("tables")[0].GetProperty("rows").GetArrayLength();
        }));
    }

    [Fact]
    public async Task ParallelBatchesStayApart()
    {
        await using var server = await PushServer.StartAsync();
        using var store = server.Store();
        var sql = Schema.InsertSql("spans", new[] { "a", "b" }, false);
        await Task.WhenAll(Enumerable.Range(0, 20).Select(i => Task.Run(() =>
            store.BatchAsync(new[] { new Stmt(sql, new object?[] { "n", (long)i }) }, CancellationToken.None))));
        var want = Enumerable.Range(0, 20).Select(i => $"{{\"tables\":[{{\"table\":\"spans\",\"columns\":[\"a\",\"b\"],\"rows\":[[\"n\",{i}]]}}]}}");
        Assert.Equal(want.OrderBy(b => b, StringComparer.Ordinal), server.Bodies().OrderBy(b => b, StringComparer.Ordinal));
    }

    [Fact]
    public async Task ReadsSettingsAndLeavesTheSchemaAlone()
    {
        await using var server = await PushServer.StartAsync();
        using var store = server.Store();
        var ct = CancellationToken.None;
        Assert.Equal(new[] { "requests.skip", "[\"/health\"]" }, Assert.Single(await store.RowsAsync(SkipList.Query, ct)));
        Assert.Equal(new[] { "[\"/health\"]" },
            Assert.Single(await store.RowsAsync("SELECT value FROM visionary_settings WHERE name = 'ratelimit.version'", ct)));
        await Assert.ThrowsAsync<InvalidOperationException>(() => store.RowsAsync("SELECT path FROM api_logs", ct));

        await store.CreateAsync("requests", "api_logs", Schema.AddedRequestColumns, ct);
        await store.AddColumnsAsync(new[] { "errors" }, ct);
        Assert.Equal(0, await store.ExecChangesAsync(Schema.PurgeSql(store.Dialect, "spans"), new object?[] { "x" }, ct));
        Assert.Equal(new[] { "GET /settings?prefix=requests.", "GET /settings?name=ratelimit.version" }, server.Paths());
    }

    [Theory]
    [InlineData(401, "{\"error\":\"missing, expired or revoked data push key\"}", "push: status 401: missing, expired or revoked data push key")]
    [InlineData(307, "", "the server redirects")]
    [InlineData(200, "<html>", "not from a Visionary server")]
    public async Task SaysWhyWithoutTheKey(int status, string body, string want)
    {
        await using var server = await PushServer.StartAsync();
        server.FailRows(status, body);
        using var store = server.Store();
        var stmt = new Stmt(Schema.InsertSql("errors", new[] { "a" }, false), new object?[] { "e" });
        var e = await Assert.ThrowsAsync<PushException>(() => store.BatchAsync(new[] { stmt }, CancellationToken.None));
        Assert.Contains(want, e.Message);
        Assert.DoesNotContain("vis_k", e.ToString());
        Assert.Null(PushStore.RetryWait(e, 1));
        Assert.Single(server.Paths());
    }

    [Theory]
    [InlineData(400, false)]
    [InlineData(401, false)]
    [InlineData(413, false)]
    [InlineData(301, false)]
    [InlineData(404, false)]
    [InlineData(408, true)]
    [InlineData(429, true)]
    [InlineData(502, true)]
    [InlineData(503, true)]
    public void RetriesWhatCanSucceedLater(int status, bool again)
    {
        Assert.Equal(again, PushStore.RetryWait(new PushException(status, "no", TimeSpan.Zero), 1) is not null);
    }

    [Fact]
    public void WaitsLongerEachTime()
    {
        var down = new HttpRequestException("connection refused");
        Assert.Equal(new double?[] { 1, 2, 4, 8, 10, 10 }, Enumerable.Range(1, 6).Select(n => PushStore.RetryWait(down, n)?.TotalSeconds));
        Assert.Equal(TimeSpan.FromSeconds(5), PushStore.RetryWait(new PushException(429, "no", TimeSpan.FromSeconds(5)), 1));
        Assert.Equal(TimeSpan.FromSeconds(30), PushStore.RetryWait(new PushException(503, "no", TimeSpan.FromMinutes(5)), 1));
        Assert.NotNull(PushStore.RetryWait(new TaskCanceledException(), 1));
    }

    [Fact]
    public void DatabasesKeepThreeAttempts()
    {
        var database = new Attempts(null);
        var error = new HttpRequestException("down");
        Assert.Equal(TimeSpan.FromSeconds(1), database.Next(error));
        Assert.Equal(TimeSpan.FromSeconds(2), database.Next(error));
        Assert.Null(database.Next(error));

        using var store = new PushStore("visionary://vis_k@127.0.0.1:9");
        var push = new Attempts(store);
        Assert.All(Enumerable.Range(0, 5), _ => Assert.NotNull(push.Next(error)));
        Assert.Null(push.Next(new PushException(400, "no", TimeSpan.Zero)));
    }

    [Fact]
    public async Task ARetryBringsTheRowThrough()
    {
        await using var server = await PushServer.StartAsync();
        server.FailRows(503, "{\"error\":\"No\"}");
        var o = new VisionaryOptions { Environment = "production", DatabaseUrl = server.Url + "?environment=stage", SystemMetrics = false };
        using var agent = new VisionaryAgent(Options.Create(o), NullLoggerFactory.Instance);
        var writer = new TelemetryWriter(agent);
        await writer.StartAsync(CancellationToken.None);
        agent.Enqueue(new RequestEntry
        {
            RequestId = "r1", StartedAt = DateTime.UtcNow, Method = "GET", Path = "/things", Status = 201,
            RequestHeaders = Array.Empty<KeyValuePair<string, string>>(),
        });
        var deadline = DateTime.UtcNow.AddSeconds(15);
        while (agent.Writes.Written < 1 && DateTime.UtcNow < deadline)
        {
            await Task.Delay(50);
        }
        await writer.StopAsync(CancellationToken.None);

        Assert.Equal(1, agent.Writes.Written);
        Assert.Equal(0, agent.Writes.Dropped);
        var bodies = server.Bodies();
        Assert.Equal(2, bodies.Count);
        Assert.Equal(bodies[0], bodies[1]);
        Assert.Contains("\"/things\"", bodies[1]);
        Assert.Contains("\"stage\"", bodies[1]);
        Assert.DoesNotContain("\"production\"", bodies[1]);
    }

    [Fact]
    public async Task ItsOwnCallsAreNotSpans()
    {
        await using var server = await PushServer.StartAsync();
        var builder = WebApplication.CreateBuilder();
        builder.WebHost.UseUrls("http://127.0.0.1:0");
        builder.Services.AddVisionary(o =>
        {
            o.DatabaseUrl = server.Url + "?environment=stage";
            o.SystemMetrics = false;
            o.SpanThresholdMs = 0;
        });
        var app = builder.Build();
        app.UseVisionary();
        app.MapGet("/things", () => "ok");
        await app.StartAsync();
        try
        {
            using var client = new HttpClient();
            Assert.Equal("ok", await client.GetStringAsync(app.Urls.First() + "/things"));
            // A first push has to finish before a span of it could show up in the next one
            for (var i = 0; i < 200 && !server.Bodies().Any(b => b.Contains("/things")); i++)
            {
                await Task.Delay(50);
            }
            Assert.Equal("ok", await client.GetStringAsync(app.Urls.First() + "/things"));
        }
        finally
        {
            await app.StopAsync();
            await app.DisposeAsync();
        }
        var all = string.Join("\n", server.Bodies());
        Assert.Contains("GET http://127.0.0.1", all); // the test's own calls are spans
        Assert.DoesNotContain(PushStore.ApiPath, all);
    }

    /// <summary>Answers like the Visionary server and keeps what it was sent.</summary>
    private sealed class PushServer : IAsyncDisposable
    {
        private readonly object _lock = new();
        private readonly List<string> _paths = new();
        private readonly List<string> _bodies = new();
        private readonly Queue<(int Status, string Body)> _fail = new();
        private readonly WebApplication _app;

        private PushServer()
        {
            var builder = WebApplication.CreateBuilder();
            builder.Logging.ClearProviders();
            builder.WebHost.UseUrls("http://127.0.0.1:0");
            _app = builder.Build();
            _app.Run(AnswerAsync);
        }

        public string? Auth { get; private set; }

        public string? ContentType { get; private set; }

        public string Url => "visionary://vis_k@" + _app.Urls.First()["http://".Length..];

        public static async Task<PushServer> StartAsync()
        {
            var server = new PushServer();
            await server._app.StartAsync();
            return server;
        }

        public PushStore Store() => new(Url);

        /// <summary>Answers the next push of rows with this.</summary>
        public void FailRows(int status, string body)
        {
            lock (_lock)
            {
                _fail.Enqueue((status, body));
            }
        }

        public List<string> Paths()
        {
            lock (_lock)
            {
                return _paths.ToList();
            }
        }

        public List<string> Bodies()
        {
            lock (_lock)
            {
                return _bodies.ToList();
            }
        }

        public async ValueTask DisposeAsync()
        {
            await _app.StopAsync();
            await _app.DisposeAsync();
        }

        private async Task AnswerAsync(HttpContext ctx)
        {
            var req = ctx.Request;
            var path = req.Path.Value![PushStore.ApiPath.Length..];
            string? body = null;
            if (req.Headers.ContentEncoding == "gzip")
            {
                using var reader = new StreamReader(new GZipStream(req.Body, CompressionMode.Decompress));
                body = await reader.ReadToEndAsync();
            }
            var (status, answer) = (200, path == "/settings"
                ? "{\"settings\":[[\"requests.skip\",\"[\\\"/health\\\"]\"]]}"
                : "{\"written\":1,\"rejected\":0}");
            lock (_lock)
            {
                Auth = req.Headers.Authorization;
                ContentType = req.ContentType;
                _paths.Add($"{req.Method} {path}{req.QueryString}");
                if (body is not null)
                {
                    _bodies.Add(body);
                }
                if (path == "/rows" && _fail.TryDequeue(out var next))
                {
                    (status, answer) = next;
                }
            }
            ctx.Response.StatusCode = status;
            if (status is >= 300 and < 400)
            {
                ctx.Response.Headers.Location = "/elsewhere";
            }
            await ctx.Response.WriteAsync(answer);
        }
    }

    private sealed class Captured : ILoggerFactory, ILogger
    {
        private readonly List<string> _lines = new();

        public List<string> All()
        {
            lock (_lines)
            {
                return _lines.ToList();
            }
        }

        public ILogger CreateLogger(string categoryName) => this;

        public void AddProvider(ILoggerProvider provider)
        {
        }

        public void Dispose()
        {
        }

        public IDisposable? BeginScope<TState>(TState state) where TState : notnull => null;

        public bool IsEnabled(LogLevel logLevel) => true;

        public void Log<TState>(LogLevel logLevel, EventId eventId, TState state, Exception? exception, Func<TState, Exception?, string> formatter)
        {
            lock (_lines)
            {
                _lines.Add(formatter(state, exception));
            }
        }
    }
}
