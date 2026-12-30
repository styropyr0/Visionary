using System;
using System.Collections.Generic;
using System.Linq;
using System.Threading;
using System.Threading.Tasks;
using Microsoft.Extensions.Hosting;
using Microsoft.Extensions.Logging;

namespace Styropyr0.Visionary;

/// <summary>
/// Writes api_logs, spans, errors and releases when a batch fills or every 3 seconds
/// </summary>
internal sealed class TelemetryWriter : BackgroundService
{
    private static readonly TimeSpan FlushInterval = TimeSpan.FromSeconds(3);
    private static readonly TimeSpan DrainTimeout = TimeSpan.FromSeconds(10);
    private static readonly TimeSpan SkipPoll = TimeSpan.FromSeconds(30);

    private readonly VisionaryAgent _agent;
    private readonly RowBuilder _rows;
    private readonly int _batchSize;
    private readonly Flushes _flushes;
    private bool _schemaReady;
    private bool _skipFailedLogged;

    public TelemetryWriter(VisionaryAgent agent)
    {
        _agent = agent;
        _rows = new RowBuilder(agent);
        _batchSize = Batches.Size(agent.Store, agent.Options.BatchSize);
        _flushes = new Flushes(Batches.Flushers(agent.Store));
    }

    private bool TelemetryTables => _agent.Options.Spans || _agent.Options.Errors || _agent.Version is not null;

    /// <summary>AddVisionaryProfiling was called and VISIONARY_PROFILE isn't false.</summary>
    private bool Profiles => _agent.Options.ProfilingAdded && _agent.Options.Profile;

    protected override async Task ExecuteAsync(CancellationToken stoppingToken)
    {
        if (!_agent.Enabled || !(_agent.Options.LogRequests || TelemetryTables || Profiles))
        {
            return;
        }
        Suppress.Enter();
        await Task.Yield();
        var o = _agent.Options;
        _agent.Logger.LogInformation(
            "visionary: writing to {Store}; requests {Requests} (path prefix \"{Prefix}\", bodies {Bodies}), spans {Spans}, errors {Errors}, service {Service}, environment {Environment}, version {Version}",
            _agent.Store!.Describe, o.LogRequests ? "on" : "off", o.PathPrefix, o.LogBodies, o.Spans, o.Errors,
            _agent.Service ?? "-", _agent.Environment, _agent.Version ?? "-");

        await EnsureSchemaAsync(stoppingToken).ConfigureAwait(false);
        if (_agent.Version is not null)
        {
            _agent.Enqueue(new ReleaseRecord(DateTime.UtcNow));
        }
        var tables = Retention.LogTables(o);
        if (Profiles && o.LogRetentionDays > 0)
        {
            tables.Add(("profiles", o.LogRetentionDays));
        }
        var retention = Retention.RunAsync(_agent, tables, stoppingToken);
        var skip = o.LogRequests ? PollSkipAsync(stoppingToken) : Task.CompletedTask;

        var reader = _agent.Queue.Reader;
        var batch = new List<WriteItem>(_batchSize);
        var deadline = DateTime.UtcNow + FlushInterval;
        var inFlight = Flushes.InFlight(_agent.Store, DrainTimeout, stoppingToken);
        while (!stoppingToken.IsCancellationRequested)
        {
            var wait = deadline - DateTime.UtcNow;
            if (wait > TimeSpan.Zero)
            {
                using var timeout = CancellationTokenSource.CreateLinkedTokenSource(stoppingToken);
                timeout.CancelAfter(wait);
                try
                {
                    await reader.WaitToReadAsync(timeout.Token).ConfigureAwait(false);
                }
                catch (OperationCanceledException)
                {
                    // flush interval reached, or shutting down
                }
            }
            while (batch.Count < _batchSize && reader.TryRead(out var item))
            {
                batch.Add(item);
            }
            if (batch.Count >= _batchSize || DateTime.UtcNow >= deadline)
            {
                // Not stoppingToken: a batch in flight at shutdown still gets written.
                var full = batch;
                await _flushes.RunAsync(() => WriteAsync(full, inFlight.Token)).ConfigureAwait(false);
                batch = new List<WriteItem>(_batchSize);
                deadline = DateTime.UtcNow + FlushInterval;
                var dropped = _agent.TakeDropped();
                if (dropped > 0)
                {
                    _agent.Logger.LogWarning("visionary: write queue full; {Dropped} entries dropped", dropped);
                }
            }
        }

        // Shutting down: drain what is queued, bounded by a timeout.
        await _flushes.DrainAsync().ConfigureAwait(false);
        using var drain = CancellationTokenSource.CreateLinkedTokenSource(inFlight.Token);
        drain.CancelAfter(DrainTimeout);
        while (reader.TryRead(out var item))
        {
            batch.Add(item);
            if (batch.Count >= _batchSize)
            {
                await WriteAsync(batch, drain.Token).ConfigureAwait(false);
                batch.Clear();
            }
        }
        await WriteAsync(batch, drain.Token).ConfigureAwait(false);
        foreach (var task in new[] { retention, skip })
        {
            try
            {
                await task.ConfigureAwait(false);
            }
            catch (OperationCanceledException)
            {
                // stopped with the host
            }
        }
    }

    private async Task PollSkipAsync(CancellationToken ct)
    {
        while (!ct.IsCancellationRequested)
        {
            await ReadSkipAsync(ct).ConfigureAwait(false);
            await Task.Delay(SkipPoll, ct).ConfigureAwait(false);
        }
    }

    internal async Task ReadSkipAsync(CancellationToken ct)
    {
        try
        {
            using var timeout = CancellationTokenSource.CreateLinkedTokenSource(ct);
            timeout.CancelAfter(TimeSpan.FromSeconds(15));
            var rows = await _agent.Store!.RowsAsync(SkipList.Query, timeout.Token).ConfigureAwait(false);
            _agent.Skip = SkipList.Parse(rows);
            _skipFailedLogged = false;
        }
        catch (Exception e) when (!ct.IsCancellationRequested)
        {
            // No server yet or the table is missing; keep the last list.
            if (!_skipFailedLogged)
            {
                _skipFailedLogged = true;
                _agent.Logger.LogDebug("visionary: skip list unavailable; keeping the current one: {Error}", e.Message);
            }
        }
    }

    private async Task EnsureSchemaAsync(CancellationToken ct)
    {
        if (_schemaReady)
        {
            return;
        }
        var store = _agent.Store!;
        using var timeout = CancellationTokenSource.CreateLinkedTokenSource(ct);
        timeout.CancelAfter(TimeSpan.FromSeconds(20));
        try
        {
            if (_agent.Options.LogRequests)
            {
                await store.CreateAsync("requests", "api_logs", Schema.AddedRequestColumns, timeout.Token).ConfigureAwait(false);
            }
            if (TelemetryTables)
            {
                await store.CreateAsync("telemetry", "spans", Schema.AddedSpanColumns, timeout.Token).ConfigureAwait(false);
                await store.AddColumnsAsync(new[] { "errors", "releases", "app_packages" }, timeout.Token).ConfigureAwait(false);
            }
            _schemaReady = true;
        }
        catch (Exception e) when (!ct.IsCancellationRequested)
        {
            _agent.Logger.LogError("visionary: create tables failed (retrying on the next write): {Error}", e.Message);
            return;
        }
        if (!Profiles)
        {
            return;
        }
        // The server's table: tried once, and nothing else waits on it.
        try
        {
            await store.AddColumnsAsync(new[] { "profiles" }, timeout.Token).ConfigureAwait(false);
        }
        catch (Exception e) when (!ct.IsCancellationRequested)
        {
            _agent.Logger.LogError("visionary: add profiles columns failed: {Error}", e.Message);
        }
    }

    private async Task WriteAsync(List<WriteItem> batch, CancellationToken ct)
    {
        // Profiles go in their own transaction: the server creates their table, and a failure
        // there must not cost the request logs written alongside.
        var profiles = batch.Where(i => i is ProfileRecord).ToList();
        if (profiles.Count > 0)
        {
            await WriteOnceAsync(batch.Where(i => i is not ProfileRecord).ToList(), ct).ConfigureAwait(false);
            await WriteOnceAsync(profiles, ct).ConfigureAwait(false);
            return;
        }
        await WriteOnceAsync(batch, ct).ConfigureAwait(false);
    }

    private async Task WriteOnceAsync(List<WriteItem> batch, CancellationToken ct)
    {
        if (batch.Count == 0)
        {
            return;
        }
        try
        {
            await EnsureSchemaAsync(ct).ConfigureAwait(false);
            var stmts = await _rows.BuildAsync(batch, ct).ConfigureAwait(false);
            Exception last;
            var attempts = new Attempts(_agent.Store);
            while (true)
            {
                using var timeout = CancellationTokenSource.CreateLinkedTokenSource(ct);
                timeout.CancelAfter(attempts.Timeout);
                try
                {
                    await _agent.Store!.BatchAsync(stmts, timeout.Token).ConfigureAwait(false);
                    _agent.Writes.Wrote(Batches.RowCount(stmts));
                    return;
                }
                catch (Exception e) when (!ct.IsCancellationRequested)
                {
                    last = e;
                }
                if (attempts.Next(last) is not { } wait)
                {
                    break;
                }
                await Task.Delay(wait, ct).ConfigureAwait(false);
            }
            _agent.Logger.LogError("visionary: batch write failed; {Count} entries dropped: {Error}", batch.Count, last.Message);
            _agent.Writes.Lost(Batches.RowCount(stmts));
        }
        catch (Exception e)
        {
            // Shutdown timeout or a bug in row building: never take the writer down with it.
            _agent.Logger.LogError("visionary: batch write failed; {Count} entries dropped: {Error}", batch.Count, e.Message);
            _agent.Writes.Lost(batch.Count);
        }
    }
}
