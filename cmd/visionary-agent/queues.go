package main

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/styropyr0/visionary/internal/agentapi"
)

// Message brokers: with VISIONARY_AGENT_QUEUES set, the agent reads each
// listed broker's own statistics every queue-interval with a read-only user:
// RabbitMQ's management API, the queues common job libraries keep in Redis
// (and Redis streams' consumer groups), and Kafka consumer groups' lag. Each
// broker is read on its own goroutine with short timeouts, so one that is
// slow or down never holds up the host's report.

const (
	queueReadTimeout = 10 * time.Second
	queueMaxPending  = 240 // samples kept while reports fail
)

// queueTarget is one broker from VISIONARY_AGENT_QUEUES.
type queueTarget struct {
	name   string
	kind   string // rabbitmq, redis or kafka
	u      *url.URL
	secret string // the password, scrubbed from errors
	opts   url.Values
}

// parseQueues reads rabbitmq://, redis://, rediss:// and kafka:// URLs
// separated by spaces, newlines or commas between URLs.
func parseQueues(s string) ([]queueTarget, error) {
	var out []queueTarget
	seen := map[string]bool{}
	for _, raw := range splitQueueURLs(s) {
		t, err := parseQueueURL(raw)
		if err != nil {
			return nil, err
		}
		if seen[t.name] {
			return nil, fmt.Errorf("two brokers are named %q: add name= to one of them", t.name)
		}
		seen[t.name] = true
		out = append(out, t)
	}
	return out, nil
}

var queueSchemes = []string{"rabbitmq://", "rabbitmqs://", "redis://", "rediss://", "kafka://", "kafkas://"}

// splitQueueURLs splits on whitespace, and on a comma only where the next URL
// starts, since a Kafka URL lists brokers with commas.
func splitQueueURLs(s string) []string {
	var out []string
	for _, f := range strings.Fields(s) {
		start := 0
		for i := 0; i < len(f); i++ {
			if f[i] != ',' {
				continue
			}
			for _, sc := range queueSchemes {
				if strings.HasPrefix(f[i+1:], sc) {
					if i > start {
						out = append(out, f[start:i])
					}
					start = i + 1
					break
				}
			}
		}
		if rest := strings.TrimSuffix(f[start:], ","); rest != "" {
			out = append(out, rest)
		}
	}
	return out
}

func parseQueueURL(raw string) (queueTarget, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return queueTarget{}, fmt.Errorf("broker %q must be a rabbitmq://, redis:// or kafka:// URL", redactDSN(raw))
	}
	t := queueTarget{u: u, opts: u.Query()}
	t.secret, _ = u.User.Password()
	switch u.Scheme {
	case "rabbitmq", "rabbitmqs":
		t.kind = "rabbitmq"
	case "redis", "rediss":
		t.kind = "redis"
	case "kafka", "kafkas":
		t.kind = "kafka"
	default:
		return queueTarget{}, fmt.Errorf("broker %q: unknown scheme %q, use rabbitmq, redis or kafka", redactDSN(raw), u.Scheme)
	}
	t.name = t.opts.Get("name")
	if t.name == "" {
		t.name = strings.Split(u.Host, ",")[0]
	}
	t.name = dbNameChars.ReplaceAllString(t.name, "_")
	if len(t.name) > 128 {
		t.name = t.name[:128]
	}
	return t, nil
}

// optList is a comma-separated option.
func (t queueTarget) optList(key string) []string {
	var out []string
	for _, v := range t.opts[key] {
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

func (t queueTarget) scrub(err error) string {
	msg := err.Error()
	if t.secret != "" {
		msg = strings.ReplaceAll(msg, t.secret, "xxxxx")
	}
	return clipText(msg, 300)
}

func clipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// brokerReader reads one kind of broker. read returns one sample and the
// broker's version; notes it keeps say what it could not read.
type brokerReader interface {
	read(ctx context.Context) (agentapi.BrokerSample, string, error)
	close()
}

type queueCollector struct {
	every time.Duration
	mons  []*brokerMonitor
}

func newQueueCollector(a *agent, targets []queueTarget) *queueCollector {
	c := &queueCollector{every: a.cfg.queueInterval}
	for _, t := range targets {
		m := &brokerMonitor{t: t, notes: &noteSet{}}
		switch t.kind {
		case "rabbitmq":
			m.r = newRabbitReader(t, m.notes)
		case "redis":
			m.r = newRedisReader(t, m.notes)
		case "kafka":
			m.r = newKafkaReader(t, m.notes)
		}
		c.mons = append(c.mons, m)
	}
	return c
}

func (c *queueCollector) run(ctx context.Context) {
	for _, m := range c.mons {
		go m.run(ctx, c.every)
	}
}

func (c *queueCollector) take() []agentapi.Broker {
	out := make([]agentapi.Broker, 0, len(c.mons))
	for _, m := range c.mons {
		out = append(out, m.take())
	}
	return out
}

// brokerMonitor samples one broker; its goroutine appends samples and the
// report loop takes them, under mu.
type brokerMonitor struct {
	t     queueTarget
	r     brokerReader
	notes *noteSet

	mu      sync.Mutex
	version string
	samples []agentapi.BrokerSample
}

func (m *brokerMonitor) run(ctx context.Context, every time.Duration) {
	defer m.r.close()
	t := time.NewTicker(every)
	defer t.Stop()
	m.poll(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.poll(ctx)
		}
	}
}

func (m *brokerMonitor) poll(ctx context.Context) {
	rctx, cancel := context.WithTimeout(ctx, queueReadTimeout)
	defer cancel()
	at := time.Now().UTC()
	s, version, err := m.r.read(rctx)
	if ctx.Err() != nil {
		return
	}
	s.At = at.Format(time.RFC3339Nano)
	if err != nil {
		s = agentapi.BrokerSample{At: s.At}
		m.notes.set("connect", "could not read the broker: "+m.t.scrub(err))
	} else {
		s.Up = true
		m.notes.clear("connect")
	}
	s.Queues = deepest(s.Queues, agentapi.MaxQueues)
	m.mu.Lock()
	if version != "" {
		m.version = version
	}
	m.samples = append(m.samples, s)
	if len(m.samples) > queueMaxPending {
		m.samples = m.samples[len(m.samples)-queueMaxPending:]
	}
	m.mu.Unlock()
}

func (m *brokerMonitor) take() agentapi.Broker {
	m.mu.Lock()
	defer m.mu.Unlock()
	b := agentapi.Broker{Name: m.t.name, Kind: m.t.kind, Version: m.version, Notes: m.notes.list(), Samples: m.samples}
	m.samples = nil
	return b
}

func queueDepth(q agentapi.QueueSample) int64 {
	var n int64
	for _, p := range []*int64{q.Ready, q.Lag, q.Unacked, q.Dead} {
		if p != nil {
			n += *p
		}
	}
	return n
}

// deepest keeps the n queues with the most messages, in name order.
func deepest(qs []agentapi.QueueSample, n int) []agentapi.QueueSample {
	if len(qs) > n {
		sort.SliceStable(qs, func(i, j int) bool { return queueDepth(qs[i]) > queueDepth(qs[j]) })
		qs = qs[:n]
	}
	sort.SliceStable(qs, func(i, j int) bool { return qs[i].Name < qs[j].Name })
	return qs
}

func i64(v int64) *int64     { return &v }
func f64(v float64) *float64 { return &v }

// rateOf is the change per second between two counter readings, nil when
// either is missing or the counter went back (a restart).
func rateOf(prev, cur *int64, dt time.Duration) *float64 {
	if prev == nil || cur == nil || dt <= 0 || *cur < *prev {
		return nil
	}
	r := float64(*cur-*prev) / dt.Seconds()
	r = float64(int64(r*100+0.5)) / 100
	return &r
}
