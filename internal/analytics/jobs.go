package analytics

import (
	"context"
	"math"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/styropyr0/visionary/internal/agentapi"
	sdk "github.com/styropyr0/visionary/sdks/go"
)

// Background work: job_runs written by the server SDKs, and the message
// brokers the host agent reads (queue_brokers, queue_stats). Scheduled work
// is the Uptime heartbeat check, shown again on the Cron page.

const (
	jobMaxRows       = 100000
	brokerMaxPerHost = 20
	brokerMaxSamples = 240
	brokerStale      = 10 * time.Minute
)

var brokerKinds = map[string]bool{"rabbitmq": true, "redis": true, "kafka": true}

var brokerStatTable = &otlpTable{"broker_stats", []string{"created_at", "host", "broker", "kind", "up", "alarms", "connections", "channels", "memory_bytes"}}

var queueStatTable = &otlpTable{"queue_stats", []string{"created_at", "host", "broker", "kind", "queue", "vhost", "ready", "unacked", "delayed",
	"retry", "dead", "lag", "consumers", "publish_rate", "deliver_rate", "ack_rate", "oldest_age_s"}}

func init() {
	for _, t := range []string{"JOB_RUNS", "QUEUE_BROKERS", "QUEUE_STATS", "BROKER_STATS"} {
		allowedTables[t] = true
	}
}

func (s *Server) jobsSchema() []string {
	id, key, ts, real, big := "INTEGER PRIMARY KEY AUTOINCREMENT", "TEXT", "TEXT", "REAL", "INTEGER"
	tail, index := "", "CREATE INDEX IF NOT EXISTS"
	switch s.q.d {
	case sdk.Postgres:
		id, real, big = "BIGSERIAL PRIMARY KEY", "DOUBLE PRECISION", "BIGINT"
	case sdk.MySQL:
		id, key, ts, real, big = "BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY", "VARCHAR(255)", "VARCHAR(32)", "DOUBLE", "BIGINT"
		tail, index = " CHARACTER SET utf8mb4", "CREATE INDEX"
	}
	ddl := `CREATE TABLE IF NOT EXISTS queue_brokers (
    host         {key} NOT NULL,
    broker       {key} NOT NULL,
    kind         {key} NOT NULL,
    version      TEXT,
    notes        TEXT,
    up           INTEGER,
    alarms       TEXT,
    connections  {big},
    channels     {big},
    memory_bytes {big},
    sampled_at   {ts},
    first_seen   {ts} NOT NULL,
    last_seen    {ts} NOT NULL,
    PRIMARY KEY (host, broker)
){tail};
CREATE TABLE IF NOT EXISTS queue_stats (
    id           {id},
    created_at   {ts} NOT NULL,
    host         {key} NOT NULL,
    broker       {key} NOT NULL,
    kind         {key} NOT NULL,
    queue        {key} NOT NULL,
    vhost        TEXT,
    ready        {big},
    unacked      {big},
    delayed      {big},
    retry        {big},
    dead         {big},
    lag          {big},
    consumers    {big},
    publish_rate {real},
    deliver_rate {real},
    ack_rate     {real},
    oldest_age_s {real}
){tail};
CREATE TABLE IF NOT EXISTS broker_stats (
    id           {id},
    created_at   {ts} NOT NULL,
    host         {key} NOT NULL,
    broker       {key} NOT NULL,
    kind         {key} NOT NULL,
    up           INTEGER,
    alarms       TEXT,
    connections  {big},
    channels     {big},
    memory_bytes {big}
){tail};
{index} idx_broker_stats_created ON broker_stats (created_at);
{index} idx_broker_stats_broker_created ON broker_stats (broker, created_at);
{index} idx_queue_stats_created ON queue_stats (created_at);
{index} idx_queue_stats_broker_created ON queue_stats (broker, created_at);
{index} idx_queue_stats_queue_created ON queue_stats (queue, created_at)`
	return []string{s.q.d.JobsSchema(), strings.NewReplacer("{id}", id, "{key}", key, "{ts}", ts, "{real}", real, "{big}", big, "{tail}", tail, "{index}", index).Replace(ddl)}
}

func (s *Server) jobsRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/jobs", s.authed(s.handleJobs))
	mux.Handle("GET /api/jobs/runs", s.authed(s.handleJobRuns))
	mux.Handle("GET /api/queues", s.authed(s.handleQueues))
	mux.Handle("GET /api/queues/history", s.authed(s.handleQueueHistory))
	mux.Handle("GET /api/queues/broker", s.authed(s.handleBrokerHistory))
}

const jobsPrompt = `Background work:
- job_runs: one row per job run, written by the server SDKs when the run ends: created_at (when it started), ended_at, service, instance, version, name (the job, e.g. 'SendInvoice'), queue, run_id (the framework's id), attempt (1 for the first try), status ('ok', 'failed', 'retrying' (failed, will be retried), 'dead' (failed, gave up), 'timeout'), duration_ms, wait_ms (enqueued to started, when known), error, error_type, request_id (the run's id: its spans carry it), trace_id (open it as a trace), parent_request_id (the request that enqueued it), args (redacted, usually empty).
- queue_brokers: one row per host and broker the agent reads (VISIONARY_AGENT_QUEUES): kind ('rabbitmq', 'redis', 'kafka'), version, notes, up (1/0 at the last sample), alarms (comma-separated, e.g. 'memory,disk'), connections, channels, memory_bytes, sampled_at, first_seen, last_seen.
- broker_stats: one row per broker per sample: created_at, host, broker, kind, up (1/0), alarms, connections, channels, memory_bytes.
- queue_stats: one row per queue per sample (15 s): created_at, host, broker, kind, queue (Kafka: 'topic/group'), vhost, ready (waiting), unacked (being worked on), delayed, retry, dead, lag (Kafka consumer lag), consumers, publish_rate, deliver_rate, ack_rate (per second), oldest_age_s. Current depth = the latest created_at per broker and queue.`

// brokerRows adds a report's queue samples to rows.
func brokerRows(rep *agentapi.Report, rows *otlpRows, n map[string]int) {
	now := time.Now()
	for _, b := range capped(rep.Brokers, brokerMaxPerHost) {
		if !dbServerName.MatchString(b.Name) || !brokerKinds[b.Kind] {
			continue
		}
		for _, smp := range capped(b.Samples, brokerMaxSamples) {
			ts, ok := reportTime(smp.At, now)
			if !ok {
				continue
			}
			var alarms []string
			for _, a := range capped(smp.Alarms, 10) {
				if a = clip(strings.TrimSpace(a), 64); a != "" {
					alarms = append(alarms, a)
				}
			}
			rows.add(brokerStatTable, []any{ts, rep.Host, b.Name, b.Kind, boolInt(smp.Up), otlpNullStr(strings.Join(alarms, ",")),
				queueCount(smp.Connections), queueCount(smp.Channels), queueCount(smp.MemoryBytes)})
			for _, q := range capped(smp.Queues, agentapi.MaxQueues) {
				name := clip(strings.TrimSpace(q.Name), 255)
				if name == "" {
					continue
				}
				rows.add(queueStatTable, []any{ts, rep.Host, b.Name, b.Kind, name, otlpNullStr(clip(q.VHost, 128)),
					queueCount(q.Ready), queueCount(q.Unacked), queueCount(q.Delayed), queueCount(q.Retry), queueCount(q.Dead), queueCount(q.Lag), queueCount(q.Consumers),
					queueRate(q.PublishRate), queueRate(q.DeliverRate), queueRate(q.AckRate), queueRate(q.OldestAgeS)})
				n["queue_samples"]++
			}
		}
	}
}

// brokerMetrics writes each broker reading as gauges too, so dashboards,
// PromQL and metric alerts work on queues: queue_depth (waiting),
// queue_in_progress, queue_dead, queue_lag, queue_consumers,
// queue_oldest_seconds, queue_published_per_second,
// queue_delivered_per_second, broker_up and broker_connections.
func (s *Server) brokerMetrics(rep *agentapi.Report, rows *otlpRows) {
	mi := s.metricIngest()
	now := time.Now()
	gauge := func(at time.Time, name, unit string, labels map[string]string, v any) {
		var f float64
		switch x := v.(type) {
		case *int64:
			if x == nil || *x < 0 {
				return
			}
			f = float64(*x)
		case *float64:
			if x == nil || *x < 0 {
				return
			}
			f = *x
		case float64:
			f = x
		default:
			return
		}
		mi.add(rows, metricPoint{at: at, env: normEnvironment(rep.Environment), instance: rep.Host, name: name, kind: "gauge", unit: unit, labels: labels, value: f})
	}
	for _, b := range capped(rep.Brokers, brokerMaxPerHost) {
		if !dbServerName.MatchString(b.Name) || !brokerKinds[b.Kind] {
			continue
		}
		for _, smp := range capped(b.Samples, brokerMaxSamples) {
			ts, ok := reportTime(smp.At, now)
			if !ok {
				continue
			}
			at, err := time.Parse(tsLayout, ts)
			if err != nil {
				continue
			}
			bl := map[string]string{"broker": b.Name, "kind": b.Kind}
			gauge(at, "broker_up", "", bl, float64(boolInt(smp.Up)))
			gauge(at, "broker_connections", "connections", bl, smp.Connections)
			for _, q := range capped(smp.Queues, agentapi.MaxQueues) {
				name := clip(strings.TrimSpace(q.Name), 255)
				if name == "" {
					continue
				}
				l := map[string]string{"broker": b.Name, "kind": b.Kind, "queue": name}
				gauge(at, "queue_depth", "messages", l, q.Ready)
				gauge(at, "queue_in_progress", "messages", l, q.Unacked)
				gauge(at, "queue_dead", "messages", l, q.Dead)
				gauge(at, "queue_lag", "messages", l, q.Lag)
				gauge(at, "queue_consumers", "consumers", l, q.Consumers)
				gauge(at, "queue_oldest_seconds", "s", l, q.OldestAgeS)
				gauge(at, "queue_published_per_second", "messages/s", l, q.PublishRate)
				gauge(at, "queue_delivered_per_second", "messages/s", l, q.DeliverRate)
			}
		}
	}
}

func queueCount(v *int64) any {
	if v == nil || *v < 0 {
		return nil
	}
	return *v
}

func queueRate(v *float64) any {
	if v == nil || *v < 0 || math.IsNaN(*v) || math.IsInf(*v, 0) {
		return nil
	}
	return finite(*v, 2)
}

// upsertBrokers keeps one queue_brokers row per host and broker, with the
// health of its latest sample.
func (s *Server) upsertBrokers(ctx context.Context, rep *agentapi.Report, at string) error {
	cols := []string{"host", "broker", "kind", "version", "notes", "up", "alarms", "connections", "channels", "memory_bytes", "sampled_at", "first_seen", "last_seen"}
	ph := "?"
	if s.cfg.DatabaseURL == "" || strings.HasPrefix(strings.ToLower(s.cfg.DatabaseURL), "d1:") {
		ph = "NULLIF(?, '')"
	}
	values := strings.TrimSuffix(strings.Repeat(ph+", ", len(cols)), ", ")
	stmt := "INSERT INTO queue_brokers (" + strings.Join(cols, ", ") + ") VALUES (" + values + ")"
	set := []string{"kind", "version", "notes", "up", "alarms", "connections", "channels", "memory_bytes", "sampled_at", "last_seen"}
	parts := make([]string, len(set))
	for i, c := range set {
		if s.q.d == sdk.MySQL {
			parts[i] = c + " = VALUES(" + c + ")"
		} else {
			parts[i] = c + " = excluded." + c
		}
	}
	if s.q.d == sdk.MySQL {
		stmt += " ON DUPLICATE KEY UPDATE " + strings.Join(parts, ", ")
	} else {
		stmt += " ON CONFLICT (host, broker) DO UPDATE SET " + strings.Join(parts, ", ")
	}
	now := time.Now()
	for _, b := range capped(rep.Brokers, brokerMaxPerHost) {
		if !dbServerName.MatchString(b.Name) || !brokerKinds[b.Kind] {
			continue
		}
		var notes []string
		for _, n := range capped(b.Notes, 10) {
			if n = clip(n, 400); n != "" {
				notes = append(notes, n)
			}
		}
		var up, alarms, conns, chans, mem, sampled any
		if len(b.Samples) > 0 {
			last := b.Samples[len(b.Samples)-1]
			if ts, ok := reportTime(last.At, now); ok {
				sampled = ts
			}
			up = boolInt(last.Up)
			var al []string
			for _, a := range capped(last.Alarms, 10) {
				if a = clip(strings.TrimSpace(a), 64); a != "" {
					al = append(al, a)
				}
			}
			alarms = otlpNullStr(strings.Join(al, ","))
			conns, chans, mem = queueCount(last.Connections), queueCount(last.Channels), queueCount(last.MemoryBytes)
		}
		if err := s.db.Exec(ctx, stmt, rep.Host, b.Name, b.Kind, otlpNullStr(clip(b.Version, 64)), otlpNullStr(strings.Join(notes, "\n")),
			up, alarms, conns, chans, mem, sampled, at, at); err != nil {
			return err
		}
	}
	return nil
}

type jobAgg struct {
	name, service, queue         string
	runs, failed, retrying, dead int
	durations, waits             []float64
	lastAt, lastStatus, lastOKAt string
}

func (a *jobAgg) add(status, at string, duration, wait any) {
	a.runs++
	switch status {
	case "failed", "timeout":
		a.failed++
	case "retrying":
		a.failed++
		a.retrying++
	case "dead":
		a.failed++
		a.dead++
	}
	if d, ok := cellFloat(duration); ok {
		a.durations = append(a.durations, d)
	}
	if w, ok := cellFloat(wait); ok {
		a.waits = append(a.waits, w)
	}
	if at >= a.lastAt {
		a.lastAt, a.lastStatus = at, status
	}
	if status == "ok" && at > a.lastOKAt {
		a.lastOKAt = at
	}
}

func (a *jobAgg) failureRate() any {
	if a.runs == 0 {
		return nil
	}
	return math.Round(1000*float64(a.failed)/float64(a.runs)) / 10
}

func sortedPct(vals []float64, p float64) any {
	sort.Float64s(vals)
	return ciPct(vals, p)
}

// handleJobs is the Jobs page: totals and one row per job name and service.
func (s *Server) handleJobs(w http.ResponseWriter, r *http.Request) {
	tr, ok := s.rangeOf(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	where, args := " WHERE created_at >= ? AND created_at < ?", []any{tr.From.Format(tsLayout), tr.To.Format(tsLayout)}
	for _, k := range []string{"service", "queue"} {
		if v := strings.TrimSpace(q.Get(k)); v != "" {
			where += " AND " + k + " = ?"
			args = append(args, v)
		}
	}
	res, err := s.db.Query(r.Context(), `SELECT name, service, queue, status, duration_ms, wait_ms, created_at FROM job_runs`+where+` LIMIT `+strconv.Itoa(jobMaxRows), args...)
	if err != nil && !missingTable(err, "job_runs") {
		s.fail(w, err)
		return
	}
	total := &jobAgg{}
	by := map[string]*jobAgg{}
	services := map[string]bool{}
	var rows [][]any
	if res != nil {
		rows = res.Rows
	}
	for _, row := range rows {
		name, svc, queue, status, at := toString(row[0]), toString(row[1]), toString(row[2]), toString(row[3]), toString(row[6])
		total.add(status, at, row[4], row[5])
		k := svc + "\x00" + name
		if by[k] == nil {
			by[k] = &jobAgg{name: name, service: svc, queue: queue}
		}
		by[k].add(status, at, row[4], row[5])
		if svc != "" {
			services[svc] = true
		}
	}
	jobs := make([]map[string]any, 0, len(by))
	for _, a := range by {
		jobs = append(jobs, map[string]any{"name": a.name, "service": a.service, "queue": a.queue, "runs": a.runs, "failed": a.failed,
			"retrying": a.retrying, "dead": a.dead, "failure_rate": a.failureRate(), "p50_ms": sortedPct(a.durations, 0.5),
			"p95_ms": sortedPct(a.durations, 0.95), "wait_p95_ms": sortedPct(a.waits, 0.95), "last_at": a.lastAt,
			"last_status": a.lastStatus, "last_ok_at": a.lastOKAt})
	}
	sort.Slice(jobs, func(i, j int) bool {
		if jobs[i]["failed"].(int) != jobs[j]["failed"].(int) {
			return jobs[i]["failed"].(int) > jobs[j]["failed"].(int)
		}
		return jobs[i]["runs"].(int) > jobs[j]["runs"].(int)
	})
	svcList := make([]string, 0, len(services))
	for s := range services {
		svcList = append(svcList, s)
	}
	slices.Sort(svcList)
	writeJSON(w, http.StatusOK, map[string]any{
		"totals": map[string]any{"runs": total.runs, "failed": total.failed, "dead": total.dead, "failure_rate": total.failureRate(),
			"p95_ms": sortedPct(total.durations, 0.95), "wait_p95_ms": sortedPct(total.waits, 0.95)},
		"jobs": jobs, "services": svcList, "truncated": len(rows) >= jobMaxRows,
	})
}

const jobRunsShown = 200

var jobOutcomes = map[string]string{"ok": "Succeeded", "failed": "Failed", "timeout": "Failed", "retrying": "Retried", "dead": "Gave up"}

func jobBucket(tr timeRange) int64 {
	want := int64(tr.To.Sub(tr.From).Seconds()) / 40
	for _, step := range bucketSteps {
		if step >= want {
			return step
		}
	}
	return 86400
}

// handleJobRuns is one job's drawer: outcomes and duration over time, its
// errors grouped, and its latest runs.
func (s *Server) handleJobRuns(w http.ResponseWriter, r *http.Request) {
	tr, ok := s.rangeOf(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	name := strings.TrimSpace(q.Get("name"))
	if name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	where, args := " WHERE created_at >= ? AND created_at < ? AND name = ?", []any{tr.From.Format(tsLayout), tr.To.Format(tsLayout), name}
	if v := q.Get("service"); v != "" {
		where += " AND service = ?"
		args = append(args, v)
	}
	ctx := r.Context()
	res, err := s.db.Query(ctx, `SELECT created_at, status, duration_ms, wait_ms, error_type, error, request_id FROM job_runs`+where+` ORDER BY created_at LIMIT `+strconv.Itoa(jobMaxRows), args...)
	if err != nil && !missingTable(err, "job_runs") {
		s.fail(w, err)
		return
	}
	bucket := jobBucket(tr)
	type agg struct {
		outcomes  map[string]int
		durations []float64
	}
	buckets := map[int64]*agg{}
	type errGroup struct {
		typ, msg, lastAt, lastRun string
		count                     int
	}
	groups := map[[2]string]*errGroup{}
	var rows [][]any
	if res != nil {
		rows = res.Rows
	}
	for _, row := range rows {
		at, status := toString(row[0]), toString(row[1])
		if t, err := time.Parse(tsLayout, at); err == nil {
			b := t.Unix() / bucket * bucket
			if buckets[b] == nil {
				buckets[b] = &agg{outcomes: map[string]int{}}
			}
			buckets[b].outcomes[fallback(jobOutcomes[status], status)]++
			if d, ok := cellFloat(row[2]); ok {
				buckets[b].durations = append(buckets[b].durations, d)
			}
		}
		if status != "ok" {
			typ, msg := toString(row[4]), toString(row[5])
			k := [2]string{typ, msg}
			if groups[k] == nil {
				groups[k] = &errGroup{typ: typ, msg: msg}
			}
			g := groups[k]
			g.count++
			if at >= g.lastAt {
				g.lastAt, g.lastRun = at, toString(row[6])
			}
		}
	}
	keys := make([]int64, 0, len(buckets))
	for b := range buckets {
		keys = append(keys, b)
	}
	slices.Sort(keys)
	var outcomes, durations [][]any
	for _, b := range keys {
		a := buckets[b]
		for _, o := range []string{"Succeeded", "Retried", "Failed", "Gave up"} {
			if a.outcomes[o] > 0 {
				outcomes = append(outcomes, []any{b, o, a.outcomes[o]})
			}
		}
		durations = append(durations, []any{b, sortedPct(a.durations, 0.5), sortedPct(a.durations, 0.95)})
	}
	errs := make([]map[string]any, 0, len(groups))
	for _, g := range groups {
		errs = append(errs, map[string]any{"type": g.typ, "message": g.msg, "count": g.count, "last_at": g.lastAt, "last_request_id": g.lastRun})
	}
	sort.Slice(errs, func(i, j int) bool { return errs[i]["count"].(int) > errs[j]["count"].(int) })
	if len(errs) > 20 {
		errs = errs[:20]
	}
	recent, err := s.db.Query(ctx, `SELECT created_at, status, attempt, duration_ms, wait_ms, queue, instance, error, request_id, trace_id, parent_request_id FROM job_runs`+where+` ORDER BY created_at DESC LIMIT `+strconv.Itoa(jobRunsShown), args...)
	if err != nil && !missingTable(err, "job_runs") {
		s.fail(w, err)
		return
	}
	runs := &Result{Columns: []string{}, Rows: [][]any{}}
	if recent != nil {
		runs = newResult(recent, jobRunsShown, "", tr)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"outcomes":  ciTable([]string{"t", "outcome", "runs"}, outcomes, tr, bucket),
		"durations": ciTable([]string{"t", "p50_ms", "p95_ms"}, durations, tr, bucket),
		"errors":    errs,
		"runs":      runs,
	})
}
