using System;
using System.Collections.Generic;
using System.IO;
using System.Linq;
using System.Text.RegularExpressions;
using System.Threading;
using System.Threading.Tasks;
using Microsoft.Data.Sqlite;
using Microsoft.Extensions.Configuration;
using Microsoft.Extensions.Logging;
using Microsoft.Extensions.Logging.Abstractions;
using Microsoft.Extensions.Options;
using Xunit;

namespace Styropyr0.Visionary.Tests;

/// <summary>SPEC.md "The environment": required, on every row, added to older tables.</summary>
[Collection(BackgroundTests.AgentCollection)]
public sealed class EnvironmentTests : IDisposable
{
    private readonly string _db = Path.Combine(Path.GetTempPath(), $"visionary-env-{Guid.NewGuid():N}.db");
    private readonly List<VisionaryAgent> _agents = new();

    public void Dispose()
    {
        foreach (var a in _agents)
        {
            a.Dispose();
        }
        SqliteConnection.ClearAllPools();
        foreach (var f in new[] { _db, _db + "-wal", _db + "-shm" })
        {
            try
            {
                File.Delete(f);
            }
            catch (IOException)
            {
            }
        }
    }

    private string Url => "sqlite:///" + _db.Replace('\\', '/');

    private VisionaryAgent Agent(string? environment, ILoggerFactory? loggers = null, string? release = null)
    {
        var o = new VisionaryOptions { DatabaseUrl = Url, Service = "api", Environment = environment, Release = release, LogsAdded = true };
        var agent = new VisionaryAgent(Options.Create(o), loggers ?? NullLoggerFactory.Instance);
        _agents.Add(agent);
        return agent;
    }

    [Theory]
    [InlineData("production", "production")]
    [InlineData(" Production ", "production")]
    [InlineData("STAGE", "stage")]
    [InlineData("pre-prod.eu_1", "pre-prod.eu_1")]
    [InlineData("1", "1")]
    [InlineData(null, null)]
    [InlineData("", null)]
    [InlineData("   ", null)]
    [InlineData("pre prod", null)]
    [InlineData("-x", null)]
    [InlineData(".x", null)]
    [InlineData("_x", null)]
    [InlineData("prod/eu", null)]
    [InlineData("pród", null)]
    [InlineData("stage\nx", null)]
    public void Normalizes(string? raw, string? want)
    {
        Assert.Equal(want, VisionaryOptions.NormalizeEnvironment(raw));
    }

    [Fact]
    public void AtMost63Characters()
    {
        Assert.Equal(new string('a', 63), VisionaryOptions.NormalizeEnvironment(new string('A', 63)));
        Assert.Null(VisionaryOptions.NormalizeEnvironment(new string('a', 64)));
    }

    [Fact]
    public void ReadsTheVariableAndNothingElse()
    {
        var o = new VisionaryOptions();
        Assert.Null(o.Environment);
        o.Load(new ConfigurationBuilder().AddInMemoryCollection(new Dictionary<string, string?>
        {
            ["VISIONARY_ENVIRONMENT"] = " Stage ",
            ["ASPNETCORE_ENVIRONMENT"] = "Production",
        }).Build());
        Assert.Equal("Stage", o.Environment);

        using var agent = new VisionaryAgent(Options.Create(new VisionaryOptions { DatabaseUrl = Url, Environment = o.Environment }), NullLoggerFactory.Instance);
        Assert.Equal("stage", agent.Environment);
    }

    [Theory]
    [InlineData(null)]
    [InlineData("pre prod")]
    public async Task WithoutOneCollectionIsOff(string? environment)
    {
        var log = new Captured();
        var agent = Agent(environment, log);

        Assert.False(agent.Enabled);
        Assert.Null(agent.Store);
        Assert.Null(agent.Environment);
        Assert.Null(agent.Logs);
        Assert.Null(agent.RateLimits);
        Assert.NotSame(agent, VisionaryAgent.Current);
        var line = Assert.Single(log.Lines);
        Assert.Equal(LogLevel.Warning, line.Level);
        Assert.Equal("visionary: no environment set (set VISIONARY_ENVIRONMENT or VisionaryOptions.Environment, for example production or stage: "
            + "lowercase letters, digits, dots, dashes and underscores, 63 characters at most); collection is off", line.Message);

        // Every entry point is a no-op and nothing touches the database.
        agent.CaptureError(new InvalidOperationException("boom"), handled: true, context: null);
        agent.RecordSpan("db", "SELECT 1", null, null, DateTime.UtcNow, 500, null, null);
        Assert.False(agent.Queue.Reader.TryRead(out _));
        var services = new Microsoft.Extensions.Hosting.BackgroundService[]
        {
            new TelemetryWriter(agent), new SystemSampler(agent), new PackageReporter(agent), new RateLimitPoller(agent),
        };
        foreach (var s in services)
        {
            await s.StartAsync(CancellationToken.None);
            await s.StopAsync(CancellationToken.None);
            s.Dispose();
        }
        Assert.False(File.Exists(_db));
        Assert.Single(log.Lines);
    }

    [Fact]
    public void TheDatabaseIsCheckedFirst()
    {
        var log = new Captured();
        using var agent = new VisionaryAgent(Options.Create(new VisionaryOptions()), log);
        Assert.False(agent.Enabled);
        var line = Assert.Single(log.Lines);
        Assert.Contains("no database configured", line.Message);
        Assert.DoesNotContain("VISIONARY_ENVIRONMENT", line.Message);
    }

    [Fact]
    public void EveryTableWithServiceHasTheColumn()
    {
        foreach (var columns in new[]
        {
            Schema.RequestColumns, Schema.ErrorColumns, Schema.ReleaseColumns, Schema.PackageColumns, Schema.LogColumns,
            Schema.MetricColumns, Schema.ProfileColumns, Schema.RateLimitColumns,
        })
        {
            Assert.Equal("environment", columns[Array.IndexOf(columns, "service") + 1]);
        }
        // Added to these two later, so it sits with the other added columns.
        Assert.Equal("environment", Schema.SpanColumns[Array.IndexOf(Schema.SpanColumns, "row_count") + 1]);
        Assert.Equal("environment", Schema.SystemColumns[Array.IndexOf(Schema.SystemColumns, "service") + 1]);

        foreach (var d in new[] { VisionaryDialect.Sqlite, VisionaryDialect.Postgres, VisionaryDialect.MySql })
        {
            var type = d == VisionaryDialect.MySql ? "VARCHAR(64)" : "TEXT";
            foreach (var file in new[] { "requests", "telemetry", "logs", "metrics", "system" })
            {
                var script = Schema.Script(d, file);
                Assert.Equal(Regex.Matches(script, @"^\s+service\s", RegexOptions.Multiline).Count,
                    Regex.Matches(script, @"^\s+service\s[^\n]*\n\s+environment\s+" + Regex.Escape(type) + ",", RegexOptions.Multiline).Count);
            }
            Assert.Equal(new[] { $"ALTER TABLE errors ADD COLUMN environment {type}" },
                Schema.MissingColumns(d, "errors", Schema.AddedColumns["errors"], new[] { "id", "service" }));
            Assert.Empty(Schema.MissingColumns(d, "errors", Schema.AddedColumns["errors"], new[] { "id", "Environment" }));
        }
    }

    [Fact]
    public async Task EveryRowCarriesIt()
    {
        var agent = Agent(" Stage ", release: "v1");
        Assert.True(agent.Enabled);
        var now = DateTime.UtcNow;
        var rows = new RowBuilder(agent);
        var stmts = await rows.BuildAsync(new List<WriteItem>
        {
            new RequestEntry
            {
                RequestId = "r1", StartedAt = now, Method = "GET", Path = "/p", Status = 200,
                RequestHeaders = Array.Empty<KeyValuePair<string, string>>(),
            },
            new SpanRecord { StartedAt = now, Kind = "db", Name = "q" },
            new ErrorRecord { CreatedAt = now, Type = "Boom", Fingerprint = "f" },
            new ReleaseRecord(now),
            new ProfileRecord { CreatedAt = now, Routes = "{}", Folded = "a 1\n" },
        }, CancellationToken.None);
        stmts.Add(rows.Log(new LogRecord { At = now, Sev = Severity.Info, Message = "hi" }, agent.Logs!.Secrets));
        stmts.Add(rows.Metric(new MetricRecord { At = now, Name = "m", Kind = "counter", Labels = "{}", Series = "s" }));

        var tables = new (string Table, string[] Columns)[]
        {
            ("api_logs", Schema.RequestColumns), ("spans", Schema.SpanColumns), ("errors", Schema.ErrorColumns),
            ("releases", Schema.ReleaseColumns), ("profiles", Schema.ProfileColumns), ("app_logs", Schema.LogColumns),
            ("metrics", Schema.MetricColumns),
        };
        Assert.Equal(tables.Length, stmts.Count);
        foreach (var (table, columns) in tables)
        {
            var stmt = Assert.Single(stmts, s => s.Sql.StartsWith($"INSERT INTO {table} (", StringComparison.Ordinal));
            Assert.Equal(columns.Length, stmt.Args.Length);
            Assert.Equal("stage", stmt.Args[Array.IndexOf(columns, "environment")]);
            Assert.Equal("api", stmt.Args[Array.IndexOf(columns, "service")]);
        }
    }

    [Fact]
    public async Task OldTablesGetTheColumn()
    {
        var agent = Agent("stage", release: "v1");
        var store = agent.Store!;
        var ct = CancellationToken.None;
        var files = new[] { "requests", "telemetry", "logs", "metrics", "system" };
        var tables = new[] { "api_logs", "spans", "errors", "releases", "app_packages", "app_logs", "metrics", "system_metrics" };
        foreach (var file in files)
        {
            // the tables as they were before the column
            await store.ExecScriptAsync(Regex.Replace(Schema.Script(store.Dialect, file), @"[ \t]+environment[ \t]+TEXT,\r?\n", ""), ct);
        }
        foreach (var table in tables)
        {
            var before = await Columns(store, table);
            Assert.Contains("service", before);
            Assert.DoesNotContain("environment", before);
        }

        var writer = new TelemetryWriter(agent);
        await writer.StartAsync(ct);
        var now = DateTime.UtcNow;
        agent.Enqueue(new RequestEntry
        {
            RequestId = "r1", StartedAt = now, Method = "GET", Path = "/p", Status = 200, DurationMs = 1,
            RequestHeaders = Array.Empty<KeyValuePair<string, string>>(),
            Spans = new[] { new SpanRecord { StartedAt = now, RequestId = "r1", Kind = "db", Name = "q" } },
        });
        agent.Enqueue(new ErrorRecord { CreatedAt = now, Type = "Boom", Fingerprint = "f" });
        var deadline = DateTime.UtcNow.AddSeconds(15);
        while (agent.Writes.Written < 4 && DateTime.UtcNow < deadline)
        {
            await Task.Delay(50);
        }
        await writer.StopAsync(ct);
        Assert.Equal(0, agent.Writes.Dropped);
        foreach (var table in new[] { "api_logs", "spans", "errors", "releases" })
        {
            var row = Assert.Single(await store.RowsAsync($"SELECT service, environment FROM {table}", ct));
            Assert.Equal(new[] { "api", "stage" }, row);
        }

        // twice: the second run finds nothing to add
        for (var i = 0; i < 2; i++)
        {
            await store.AddColumnsAsync(new[] { "app_packages" }, ct);
            await store.CreateAsync("logs", "app_logs", Schema.AddedColumns["app_logs"], ct);
            await store.CreateAsync("metrics", "metrics", Schema.AddedColumns["metrics"], ct);
            await store.CreateAsync("system", "system_metrics", Schema.AddedSystemColumns, ct);
        }
        foreach (var table in tables)
        {
            Assert.Single(await Columns(store, table), c => c == "environment");
        }
    }

    [Fact]
    public async Task ServerTablesAreAddedToButNeverCreated()
    {
        var store = Agent("stage").Store!;
        var ct = CancellationToken.None;
        var tables = new[] { "profiles", "rate_limit_events" };

        await store.AddColumnsAsync(tables, ct);
        foreach (var table in tables)
        {
            Assert.Empty(await Columns(store, table));
            await store.ExecScriptAsync($"CREATE TABLE {table} (id INTEGER PRIMARY KEY, created_at TEXT, service TEXT)", ct);
        }

        await store.AddColumnsAsync(tables, ct);
        await store.AddColumnsAsync(tables, ct);
        foreach (var table in tables)
        {
            Assert.Equal(new[] { "id", "created_at", "service", "environment" }, await Columns(store, table));
        }
    }

    private static Task<List<string>> Columns(IStore store, string table) =>
        store.ColumnsAsync(Schema.ColumnsQuery(store.Dialect, table), CancellationToken.None);

    private sealed class Captured : ILoggerFactory, ILogger
    {
        public readonly List<(LogLevel Level, string Message)> Lines = new();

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
            lock (Lines)
            {
                Lines.Add((logLevel, formatter(state, exception)));
            }
        }
    }
}
