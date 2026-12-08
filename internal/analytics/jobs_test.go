package analytics

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/styropyr0/visionary/internal/agentapi"
)

func TestAgentReportStoresBrokers(t *testing.T) {
	s := openTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	at := func(d time.Duration) string { return now.Add(d).Format(time.RFC3339Nano) }
	n := func(v int64) *int64 { return &v }
	f := func(v float64) *float64 { return &v }
	rep := &agentapi.Report{Host: "mq-box", At: at(0), Brokers: []agentapi.Broker{
		{Name: "rabbit", Kind: "rabbitmq", Version: "3.13.2", Samples: []agentapi.BrokerSample{
			{At: at(-3 * time.Minute), Up: true, Queues: []agentapi.QueueSample{{Name: "mail", Ready: n(5), Consumers: n(2)}}},
			{At: at(0), Up: true, Alarms: []string{"memory"}, Connections: n(9), Queues: []agentapi.QueueSample{
				{Name: "mail", VHost: "/", Ready: n(120), Unacked: n(4), Consumers: n(0), PublishRate: f(3.456), OldestAgeS: f(-1)},
				{Name: " "},
			}},
		}},
		{Name: "bad name!", Kind: "rabbitmq", Samples: []agentapi.BrokerSample{{At: at(0), Queues: []agentapi.QueueSample{{Name: "x"}}}}},
		{Name: "other", Kind: "activemq"},
	}}
	rows, counts := hostRows(rep, now.Format(tsLayout))
	if counts["queue_samples"] != 2 {
		t.Fatalf("counts: %v", counts)
	}
	for _, tb := range rows.order {
		for _, st := range otlpInserts(tb, rows.tables[tb], otlpSQLMaxParams, false) {
			if err := s.db.Exec(ctx, st.SQL, st.args...); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := s.upsertBrokers(ctx, rep, now.Format(tsLayout)); err != nil {
		t.Fatal(err)
	}

	rng := url.Values{"from": {now.Add(-time.Hour).Format(time.RFC3339)}, "to": {now.Add(time.Minute).Format(time.RFC3339)}}
	w := httptest.NewRecorder()
	s.handleQueues(w, httptest.NewRequest("GET", "/api/queues?"+rng.Encode(), nil))
	var got struct {
		Totals  map[string]any `json:"totals"`
		Brokers []struct {
			Name        string     `json:"name"`
			Up          bool       `json:"up"`
			Alarms      []string   `json:"alarms"`
			Connections float64    `json:"connections"`
			Queues      int        `json:"queues"`
			Spark       []*float64 `json:"spark"`
		} `json:"brokers"`
		Queues []queueRow `json:"queues"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err, w.Body.String())
	}
	if len(got.Brokers) != 1 || got.Brokers[0].Name != "rabbit" || !got.Brokers[0].Up || len(got.Brokers[0].Alarms) != 1 || got.Brokers[0].Connections != 9 || got.Brokers[0].Queues != 1 {
		t.Fatalf("brokers %+v", got.Brokers)
	}
	// only the latest sample's queues
	if len(got.Queues) != 1 {
		t.Fatalf("queues %+v", got.Queues)
	}
	q := got.Queues[0]
	if q.Waiting != 120 || val(q.Consumers) != 0 || val(q.PublishRate) != 3.46 || q.OldestAgeS != nil || len(q.Spark) != queueSparkPoints {
		t.Fatalf("queue %+v", q)
	}
	if len(q.Flags) == 0 || q.Flags[0] != flagNoConsumers || q.GrowthMin == nil || *q.GrowthMin <= 0 {
		t.Fatalf("flags %v growth %v", q.Flags, q.GrowthMin)
	}
	if got.Totals["attention"] != 1.0 || got.Totals["waiting"] != 120.0 {
		t.Fatalf("totals %v", got.Totals)
	}

	hq := url.Values{"host": {"mq-box"}, "broker": {"rabbit"}, "queue": {"mail"}}
	for k, v := range rng {
		hq[k] = v
	}
	w = httptest.NewRecorder()
	s.handleQueueHistory(w, httptest.NewRequest("GET", "/api/queues/history?"+hq.Encode(), nil))
	var hist struct {
		Depth Result `json:"depth"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &hist); err != nil || len(hist.Depth.Rows) == 0 {
		t.Fatalf("history %v %s", err, w.Body.String())
	}
	w = httptest.NewRecorder()
	s.handleBrokerHistory(w, httptest.NewRequest("GET", "/api/queues/broker?"+hq.Encode(), nil))
	if w.Code != 200 || !json.Valid(w.Body.Bytes()) {
		t.Fatalf("broker history %d %s", w.Code, w.Body.String())
	}
}

func TestQueueFlagsAndDrain(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	q := &queueRow{Waiting: 600, Consumers: f(2), PublishRate: f(5), DeliverRate: f(8), OldestAgeS: f(400), GrowthMin: f(40)}
	if drainSeconds(q) != nil {
		t.Fatal("a growing queue never drains")
	}
	q.GrowthMin = f(-60)
	if d := drainSeconds(q); d == nil || *d != 600 {
		t.Fatal("drain from the trend", d)
	}
	q.GrowthMin = nil
	if d := drainSeconds(q); d == nil || *d != 200 {
		t.Fatal("drain from the rates", d)
	}
	q.GrowthMin = f(40)
	if fl := queueFlags(q); len(fl) != 2 || fl[0] != flagGrowing || fl[1] != flagOld {
		t.Fatal("flags", fl)
	}
	q.DeliverRate = f(4)
	if drainSeconds(q) != nil {
		t.Fatal("a queue filling faster than it drains never drains")
	}
}

func TestJobsSummary(t *testing.T) {
	s := openTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	ins := func(ago time.Duration, name, status string, ms float64) {
		t.Helper()
		if err := s.db.Exec(ctx, `INSERT INTO job_runs (created_at, service, instance, name, queue, status, duration_ms, wait_ms) VALUES (?, 'api', 'i1', ?, 'mail', ?, ?, 50)`,
			now.Add(-ago).Format(tsLayout), name, status, ms); err != nil {
			t.Fatal(err)
		}
	}
	ins(3*time.Minute, "SendInvoice", "ok", 100)
	ins(2*time.Minute, "SendInvoice", "retrying", 300)
	ins(time.Minute, "SendInvoice", "dead", 200)
	ins(time.Minute, "Cleanup", "ok", 10)

	q := url.Values{"from": {now.Add(-time.Hour).Format(time.RFC3339)}, "to": {now.Add(time.Minute).Format(time.RFC3339)}}
	w := httptest.NewRecorder()
	s.handleJobs(w, httptest.NewRequest("GET", "/api/jobs?"+q.Encode(), nil))
	var got struct {
		Totals map[string]any   `json:"totals"`
		Jobs   []map[string]any `json:"jobs"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err, w.Body.String())
	}
	if got.Totals["runs"] != 4.0 || got.Totals["failed"] != 2.0 || got.Totals["dead"] != 1.0 {
		t.Fatalf("totals %v", got.Totals)
	}
	if len(got.Jobs) != 2 || got.Jobs[0]["name"] != "SendInvoice" {
		t.Fatalf("jobs %v", got.Jobs)
	}
	j := got.Jobs[0]
	if j["failure_rate"] != 66.7 || j["retrying"] != 1.0 || j["last_status"] != "dead" || j["last_ok_at"] == "" {
		t.Fatalf("job %v", j)
	}
}

func TestBrokerReadingsAreMetrics(t *testing.T) {
	s := openTestDB(t)
	n := func(v int64) *int64 { return &v }
	rep := &agentapi.Report{Host: "mq-box", Brokers: []agentapi.Broker{{Name: "events", Kind: "kafka", Samples: []agentapi.BrokerSample{
		{At: time.Now().UTC().Format(time.RFC3339Nano), Up: true, Queues: []agentapi.QueueSample{{Name: "orders/billing", Lag: n(40), Consumers: n(2)}}},
	}}}}
	rows := &otlpRows{tables: map[*otlpTable][][]any{}}
	s.brokerMetrics(rep, rows)
	got := map[string]float64{}
	for _, row := range rows.tables[metricsTable] {
		got[row[3].(string)] = row[8].(float64)
	}
	if got["queue_lag"] != 40 || got["queue_consumers"] != 2 || got["broker_up"] != 1 {
		t.Fatalf("metrics %v", got)
	}
	if _, ok := got["queue_depth"]; ok {
		t.Fatal("a reading the broker did not give is not a zero")
	}
}

func TestCronMonitorWatchesAJob(t *testing.T) {
	s := openTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	run := func(ago time.Duration, status, errMsg string) {
		t.Helper()
		if err := s.db.Exec(ctx, `INSERT INTO job_runs (created_at, service, instance, name, status, duration_ms, error) VALUES (?, 'api', 'i1', 'image purge', ?, 1200, ?)`,
			now.Add(-ago).Format(tsLayout), status, otlpNullStr(errMsg)); err != nil {
			t.Fatal(err)
		}
	}
	c := UptimeCheck{Kind: "heartbeat", CreatedAt: now.Add(-48 * time.Hour).Format(tsLayout),
		Heartbeat: &HeartbeatConfig{PeriodS: 86400, GraceS: 3600, Job: "image purge"}}
	verdict := func() heartbeatVerdict {
		t.Helper()
		p, err := s.checkPings(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		return c.Heartbeat.verdict(p, now.Add(-48*time.Hour), now)
	}
	if v := verdict(); v.ok {
		t.Fatal("no run in two days of a daily job is late", v)
	}
	run(2*time.Hour, "ok", "")
	if v := verdict(); !v.ok {
		t.Fatal("a run two hours ago is on time", v.reason)
	}
	run(time.Hour, "retrying", "S3 timeout")
	if v := verdict(); !v.ok {
		t.Fatal("a failure that will be retried is not down", v.reason)
	}
	run(30*time.Minute, "dead", "AccessDenied")
	if v := verdict(); v.ok || !strings.Contains(v.reason, "AccessDenied") {
		t.Fatal("a run that gave up is down with its error", v.reason)
	}
	c.Heartbeat.JobService = "worker"
	if v := verdict(); v.ok {
		t.Fatal("another service's runs do not count", v.reason)
	}
}
