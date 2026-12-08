package analytics

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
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
			{At: at(-15 * time.Second), Up: true, Queues: []agentapi.QueueSample{{Name: "mail", Ready: n(5), Consumers: n(2)}}},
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

	w := httptest.NewRecorder()
	s.handleQueues(w, httptest.NewRequest("GET", "/api/queues", nil))
	var got struct {
		Brokers []struct {
			Name        string   `json:"name"`
			Up          bool     `json:"up"`
			Alarms      []string `json:"alarms"`
			Connections float64  `json:"connections"`
		} `json:"brokers"`
		Columns []string `json:"queue_columns"`
		Queues  [][]any  `json:"queues"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err, w.Body.String())
	}
	if len(got.Brokers) != 1 || got.Brokers[0].Name != "rabbit" || !got.Brokers[0].Up || len(got.Brokers[0].Alarms) != 1 || got.Brokers[0].Connections != 9 {
		t.Fatalf("brokers %+v", got.Brokers)
	}
	// only the latest sample's queues
	if len(got.Queues) != 1 {
		t.Fatalf("queues %v", got.Queues)
	}
	row := map[string]any{}
	for i, c := range got.Columns {
		row[c] = got.Queues[0][i]
	}
	if toString(row["ready"]) != "120" || toString(row["consumers"]) != "0" || toString(row["publish_rate"]) != "3.46" || row["oldest_age_s"] != nil {
		t.Fatalf("queue %v", row)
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
