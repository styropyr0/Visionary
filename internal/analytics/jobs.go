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

var queueStatTable = &otlpTable{"queue_stats", []string{"created_at", "host", "broker", "kind", "queue", "vhost", "ready", "unacked", "delayed",
	"retry", "dead", "lag", "consumers", "publish_rate", "deliver_rate", "ack_rate", "oldest_age_s"}}

func init() {
	for _, t := range []string{"JOB_RUNS", "QUEUE_BROKERS", "QUEUE_STATS"} {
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
{index} idx_queue_stats_created ON queue_stats (created_at);
{index} idx_queue_stats_broker_created ON queue_stats (broker, created_at);
{index} idx_queue_stats_queue_created ON queue_stats (queue, created_at)`
	return []string{s.q.d.JobsSchema(), strings.NewReplacer("{id}", id, "{key}", key, "{ts}", ts, "{real}", real, "{big}", big, "{tail}", tail, "{index}", index).Replace(ddl)}
}

func (s *Server) jobsRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/jobs", s.authed(s.handleJobs))
	mux.Handle("GET /api/queues", s.authed(s.handleQueues))
}

const jobsPrompt = `Background work:
- job_runs: one row per job run, written by the server SDKs when the run ends: created_at (when it started), ended_at, service, instance, version, name (the job, e.g. 'SendInvoice'), queue, run_id (the framework's id), attempt (1 for the first try), status ('ok', 'failed', 'retrying' (failed, will be retried), 'dead' (failed, gave up), 'timeout'), duration_ms, wait_ms (enqueued to started, when known), error, error_type, request_id (the run's own trace: its spans carry it), parent_request_id (the request that enqueued it), args (redacted, usually empty).
- queue_brokers: one row per host and broker the agent reads (VISIONARY_AGENT_QUEUES): kind ('rabbitmq', 'redis', 'kafka'), version, notes, up (1/0 at the last sample), alarms (comma-separated, e.g. 'memory,disk'), connections, channels, memory_bytes, sampled_at, first_seen, last_seen.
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

var queueCols = []string{"host", "broker", "kind", "queue", "vhost", "ready", "unacked", "delayed", "retry", "dead", "lag", "consumers",
	"publish_rate", "deliver_rate", "ack_rate", "oldest_age_s", "created_at"}

// handleQueues is the Queues page: each broker's health and its queues at
// the latest sample.
func (s *Server) handleQueues(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	brokers, err := s.db.Query(ctx, `SELECT host, broker, kind, version, notes, up, alarms, connections, channels, memory_bytes, sampled_at, last_seen
FROM queue_brokers ORDER BY broker, host`)
	if err != nil && !missingTable(err, "queue_brokers") {
		s.fail(w, err)
		return
	}
	stale := time.Now().UTC().Add(-brokerStale).Format(tsLayout)
	queues, err := s.db.Query(ctx, `SELECT q.`+strings.Join(queueCols, ", q.")+` FROM queue_stats q
JOIN (SELECT host, broker, MAX(created_at) AS at FROM queue_stats WHERE created_at >= ? GROUP BY host, broker) l
  ON q.host = l.host AND q.broker = l.broker AND q.created_at = l.at
ORDER BY q.broker, q.queue`, stale)
	if err != nil && !missingTable(err, "queue_stats") {
		s.fail(w, err)
		return
	}
	out := map[string]any{"brokers": []map[string]any{}, "queues": [][]any{}, "queue_columns": queueCols}
	if brokers != nil {
		list := make([]map[string]any, 0, len(brokers.Rows))
		for _, row := range brokers.Rows {
			var alarms []string
			if a := toString(row[6]); a != "" {
				alarms = strings.Split(a, ",")
			}
			var notes []string
			if n := toString(row[4]); n != "" {
				notes = strings.Split(n, "\n")
			}
			last := toString(row[11])
			list = append(list, map[string]any{"host": toString(row[0]), "name": toString(row[1]), "kind": toString(row[2]), "version": toString(row[3]),
				"notes": nonNil(notes), "up": toInt(row[5]) == 1, "alarms": nonNil(alarms), "connections": row[7], "channels": row[8],
				"memory_bytes": row[9], "sampled_at": toString(row[10]), "last_seen": last, "stale": last < stale})
		}
		out["brokers"] = list
	}
	if queues != nil && queues.Rows != nil {
		out["queues"] = queues.Rows
	}
	writeJSON(w, http.StatusOK, out)
}
