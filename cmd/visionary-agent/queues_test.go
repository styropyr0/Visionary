package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/styropyr0/visionary/internal/agentapi"
)

func TestParseQueues(t *testing.T) {
	ts, err := parseQueues("rabbitmq://mon:pw@mq:15672?name=orders,kafka://k1:9092,k2:9092?groups=billing redis://redis:6379/2")
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != 3 || ts[0].name != "orders" || ts[1].kind != "kafka" || ts[1].u.Host != "k1:9092,k2:9092" || ts[2].name != "redis:6379" {
		t.Fatalf("%+v", ts)
	}
	if _, err := parseQueues("redis://a:6379 redis://a:6379"); err == nil {
		t.Fatal("two brokers with one name must be refused")
	}
	if _, err := parseQueues("amqp://mq"); err == nil {
		t.Fatal("unknown scheme must be refused")
	}
	if got := ts[0].scrub(fmt.Errorf("auth failed for mon:pw")); strings.Contains(got, "pw") {
		t.Fatal("password not scrubbed", got)
	}
}

func TestRabbitReader(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != "mon" || p != "pw" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/api/overview":
			fmt.Fprint(w, `{"rabbitmq_version":"3.13.2","object_totals":{"connections":9,"channels":20}}`)
		case "/api/nodes":
			fmt.Fprint(w, `[{"mem_used":1000,"mem_alarm":true,"disk_free_alarm":false}]`)
		case "/api/queues":
			head := time.Now().Add(-90 * time.Second).Unix()
			fmt.Fprintf(w, `[{"name":"mail","vhost":"/","messages_ready":12,"messages_unacknowledged":3,"consumers":2,"head_message_timestamp":%d,
"arguments":{"x-dead-letter-routing-key":"mail.failed"},"message_stats":{"publish_details":{"rate":4.5},"deliver_get_details":{"rate":4}}},
{"name":"mail.failed","vhost":"/","messages_ready":7,"consumers":0},{"name":"orders.dlq","vhost":"/","messages_ready":2,"consumers":0}]`, head)
		}
	}))
	defer srv.Close()
	u, _ := url.Parse(strings.Replace(srv.URL, "http://", "rabbitmq://mon:pw@", 1))
	r := newRabbitReader(queueTarget{name: "mq", kind: "rabbitmq", u: u, secret: "pw", opts: url.Values{}}, &noteSet{})
	s, v, err := r.read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if v != "3.13.2" || *s.Connections != 9 || *s.MemoryBytes != 1000 || len(s.Alarms) != 1 || s.Alarms[0] != "memory" || len(s.Queues) != 3 {
		t.Fatalf("%+v", s)
	}
	mail, failed, dlq := s.Queues[0], s.Queues[1], s.Queues[2]
	if *mail.Ready != 12 || *mail.PublishRate != 4.5 || mail.OldestAgeS == nil || *mail.OldestAgeS < 85 {
		t.Fatalf("mail %+v", mail)
	}
	if *failed.Dead != 7 || *failed.Ready != 0 || *dlq.Dead != 2 {
		t.Fatalf("dead letters %+v %+v", failed, dlq)
	}
}

// fakeKeys is a tiny Redis keyspace answering the reader's commands.
type fakeKeys struct {
	lists  map[string][]string
	zsets  map[string]int64
	sets   map[string][]string
	hashes map[string]map[string]string
	groups map[string][]map[string]any // stream -> groups
}

func (f *fakeKeys) do(_ context.Context, args ...any) (any, error) {
	a := make([]string, len(args))
	for i, x := range args {
		a[i] = fmt.Sprint(x)
	}
	switch strings.ToUpper(a[0]) {
	case "INFO":
		return "# Server\r\nredis_version:7.2.4\r\nconnected_clients:5\r\nused_memory:950\r\nmaxmemory:1000\r\n", nil
	case "SCAN":
		var keys []any
		if len(a) > 5 && a[5] == "stream" {
			for k := range f.groups {
				keys = append(keys, k)
			}
		} else {
			for k := range f.lists {
				keys = append(keys, k)
			}
			for k := range f.hashes {
				keys = append(keys, k)
			}
		}
		return []any{"0", keys}, nil
	case "SMEMBERS":
		var out []any
		for _, m := range f.sets[a[1]] {
			out = append(out, m)
		}
		return out, nil
	case "LLEN":
		return int64(len(f.lists[a[1]])), nil
	case "ZCARD":
		return f.zsets[a[1]], nil
	case "HLEN":
		return int64(len(f.hashes[a[1]])), nil
	case "SCARD":
		return int64(len(f.sets[a[1]])), nil
	case "TYPE":
		switch {
		case f.lists[a[1]] != nil:
			return "list", nil
		case f.groups[a[1]] != nil:
			return "stream", nil
		}
		return "none", nil
	case "LINDEX":
		l := f.lists[a[1]]
		i, _ := strconv.Atoi(a[2])
		if i < 0 {
			i += len(l)
		}
		if i < 0 || i >= len(l) {
			return nil, redis.Nil
		}
		return l[i], nil
	case "HGET":
		v, ok := f.hashes[a[1]][a[2]]
		if !ok {
			return nil, redis.Nil
		}
		return v, nil
	case "XINFO":
		if a[1] == "STREAM" {
			return []any{"length", int64(10), "entries-added", int64(100)}, nil
		}
		var out []any
		for _, g := range f.groups[a[2]] {
			var flat []any
			for k, v := range g {
				flat = append(flat, k, v)
			}
			out = append(out, flat)
		}
		return out, nil
	}
	return nil, fmt.Errorf("unexpected %v", a)
}

func TestRedisReaderFindsJobLibraries(t *testing.T) {
	enq, _ := json.Marshal(map[string]any{"enqueued_at": float64(time.Now().Add(-2 * time.Minute).Unix())})
	f := &fakeKeys{
		lists: map[string][]string{
			"queue:default":    {"newer", string(enq)}, // Sidekiq pops from the right
			"bull:emails:wait": {"2", "1"}, "bull:emails:active": {"0"},
			"rq:queue:reports": {"j1"}, "celery": {"a", "b", "c"},
		},
		zsets: map[string]int64{"retry": 4, "dead": 1, "schedule": 2, "bull:emails:failed": 3, "rq:failed:reports": 5},
		sets:  map[string][]string{"queues": {"default"}, "processes": {"host:1"}, "rq:queues": {"rq:queue:reports"}, "rq:workers": {"rq:worker:w1"}},
		hashes: map[string]map[string]string{
			"host:1":           {"info": `{"queues":["default"],"concurrency":10}`},
			"bull:emails:meta": {"opts.maxLenEvents": "10000"},
			"bull:emails:1":    {"timestamp": strconv.FormatInt(time.Now().Add(-30*time.Second).UnixMilli(), 10)},
			"rq:worker:w1":     {"queues": "reports"},
			"rq:job:j1":        {"enqueued_at": time.Now().Add(-time.Hour).UTC().Format("2006-01-02T15:04:05.000000Z")},
			"unacked":          {"x": "1"},
		},
		groups: map[string][]map[string]any{"events": {{"name": "billing", "consumers": int64(2), "pending": int64(3), "lag": int64(40), "entries-read": int64(60)}}},
	}
	r := &redisReader{t: queueTarget{name: "r"}, do: f.do, notes: &noteSet{}, bull: "bull", scan: true}
	s, v, err := r.read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if v != "7.2.4" || *s.Connections != 5 || len(s.Alarms) != 1 {
		t.Fatalf("health %+v %s", s, v)
	}
	got := map[string]agentapi.QueueSample{}
	for _, q := range s.Queues {
		got[q.Name] = q
	}
	check := func(name string, ok bool) {
		t.Helper()
		if !ok {
			b, _ := json.Marshal(got[name])
			t.Errorf("%s: %s", name, b)
		}
	}
	d := got["default"]
	check("default", d.Ready != nil && *d.Ready == 2 && *d.Consumers == 10 && d.OldestAgeS != nil && *d.OldestAgeS >= 110)
	sk := got["sidekiq (retry, scheduled, dead)"]
	check("sidekiq (retry, scheduled, dead)", *sk.Retry == 4 && *sk.Dead == 1 && *sk.Delayed == 2)
	e := got["emails"]
	check("emails", e.Ready != nil && *e.Ready == 2 && *e.Unacked == 1 && *e.Dead == 3 && e.OldestAgeS != nil && *e.OldestAgeS >= 25)
	rp := got["reports"]
	check("reports", *rp.Ready == 1 && *rp.Dead == 5 && *rp.Consumers == 1 && rp.OldestAgeS != nil && *rp.OldestAgeS >= 3500)
	c := got["celery"]
	check("celery", *c.Ready == 3 && *c.Unacked == 1)
	st := got["events/billing"]
	check("events/billing", *st.Lag == 40 && *st.Unacked == 3 && *st.Consumers == 2)
}

func TestKafkaLag(t *testing.T) {
	r := &kafkaReader{}
	t0 := time.Now()
	groups := map[string]groupState{"billing": {committed: map[string]map[int]int64{"orders": {0: 90, 1: 50}}, members: map[string]int64{"orders": 2}}}
	ends := map[string]map[int]int64{"orders": {0: 100, 1: 80, 2: 5}}
	qs := r.lagSamples(groups, ends, t0)
	if len(qs) != 1 || qs[0].Name != "orders/billing" || *qs[0].Lag != 40 || *qs[0].Consumers != 2 || qs[0].PublishRate != nil {
		t.Fatalf("%+v", qs)
	}
	groups["billing"].committed["orders"][0] = 100
	groups["billing"].committed["orders"][1] = 70
	ends["orders"][0], ends["orders"][1] = 110, 90
	qs = r.lagSamples(groups, ends, t0.Add(10*time.Second))
	if *qs[0].Lag != 30 || *qs[0].DeliverRate != 3 || *qs[0].PublishRate != 2 {
		t.Fatalf("second read %+v rates %v %v", qs[0], *qs[0].DeliverRate, *qs[0].PublishRate)
	}
}

func TestDeepestKeepsTheBiggest(t *testing.T) {
	var qs []agentapi.QueueSample
	for i := range 10 {
		qs = append(qs, agentapi.QueueSample{Name: fmt.Sprintf("q%d", i), Ready: i64(int64(i))})
	}
	got := deepest(qs, 3)
	if len(got) != 3 || got[0].Name != "q7" || got[2].Name != "q9" {
		t.Fatalf("%+v", got)
	}
}
