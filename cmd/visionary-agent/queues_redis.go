package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/styropyr0/visionary/internal/agentapi"
)

// Redis holds no queues of its own, so the reader looks for the layouts the
// common job libraries keep there, each read with LLEN/ZCARD/HLEN only:
//
//	Sidekiq   queues set, queue:<q> lists, retry/schedule/dead sets, processes
//	BullMQ    <prefix>:<q>:wait/active/paused/prioritized/delayed/failed
//	RQ        rq:queues set, rq:queue:<q>, rq:wip/failed/scheduled:<q>, rq:workers
//	Celery    the celery list (and queues=) with the unacked hash
//	Streams   every stream's consumer groups: lag, pending and consumers
//
// plus any list, sorted set or set named in queues=. Options: namespace= (a
// Sidekiq namespace), bull_prefix= (default bull), scan=false to skip SCAN
// (then only fixed keys and queues= are read), db= or the URL's path.

const (
	redisScanEvery = 5 * time.Minute
	redisScanMax   = 100000 // keys looked at per scan
	redisMaxKeys   = 1000   // queues found by a scan
)

type redisDo func(ctx context.Context, args ...any) (any, error)

type redisReader struct {
	t      queueTarget
	client *redis.Client
	do     redisDo
	notes  *noteSet

	ns, bull string
	scan     bool
	extra    []string

	scanned time.Time
	bullQs  []string
	streams []string

	prevAt    time.Time
	prevGroup map[string]*int64 // stream/group -> entries read
	prevAdded map[string]*int64 // stream -> entries added
}

func newRedisReader(t queueTarget, notes *noteSet) *redisReader {
	opt := &redis.Options{Addr: t.u.Host, Username: t.u.User.Username(), Password: t.secret, Protocol: 2,
		DialTimeout: 5 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, PoolSize: 2,
		ClientName: "visionary-agent", DisableIdentity: true}
	if t.u.Port() == "" {
		opt.Addr += ":6379"
	}
	db := strings.TrimPrefix(t.u.Path, "/")
	if v := t.opts.Get("db"); v != "" {
		db = v
	}
	if n, err := strconv.Atoi(db); err == nil {
		opt.DB = n
	}
	if t.u.Scheme == "rediss" || t.opts.Get("tls") == "true" {
		opt.TLSConfig = &tls.Config{ServerName: t.u.Hostname(), InsecureSkipVerify: t.opts.Get("insecure") == "true"} //nolint:gosec // only when asked
	}
	c := redis.NewClient(opt)
	r := &redisReader{t: t, client: c, notes: notes, ns: t.opts.Get("namespace"), bull: t.opts.Get("bull_prefix"),
		scan: t.opts.Get("scan") != "false", extra: t.optList("queues")}
	r.do = func(ctx context.Context, args ...any) (any, error) { return c.Do(ctx, args...).Result() }
	if r.ns != "" && !strings.HasSuffix(r.ns, ":") {
		r.ns += ":"
	}
	if r.bull == "" {
		r.bull = "bull"
	}
	return r
}

func (r *redisReader) close() {
	if r.client != nil {
		r.client.Close()
	}
}

// call runs one command; a missing key reads as nil, not an error.
func (r *redisReader) call(ctx context.Context, args ...any) (any, error) {
	v, err := r.do(ctx, args...)
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	return v, err
}

func (r *redisReader) count(ctx context.Context, cmd, key string) *int64 {
	v, err := r.call(ctx, cmd, key)
	if err != nil {
		return nil
	}
	if n, ok := v.(int64); ok {
		return &n
	}
	return nil
}

func (r *redisReader) strs(ctx context.Context, args ...any) []string {
	v, err := r.call(ctx, args...)
	if err != nil {
		return nil
	}
	return toStrings(v)
}

func toStrings(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, x := range list {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func (r *redisReader) str(ctx context.Context, args ...any) string {
	v, err := r.call(ctx, args...)
	if err != nil {
		return ""
	}
	s, _ := v.(string)
	return s
}

func (r *redisReader) read(ctx context.Context) (agentapi.BrokerSample, string, error) {
	var s agentapi.BrokerSample
	v, err := r.call(ctx, "INFO")
	if err != nil {
		return s, "", err
	}
	info := parseRedisInfo(fmt.Sprint(v))
	if n, err := strconv.ParseInt(info["connected_clients"], 10, 64); err == nil {
		s.Connections = &n
	}
	used, uerr := strconv.ParseInt(info["used_memory"], 10, 64)
	if uerr == nil {
		s.MemoryBytes = &used
	}
	if maxMem, err := strconv.ParseInt(info["maxmemory"], 10, 64); err == nil && maxMem > 0 && uerr == nil && used*10 >= maxMem*9 {
		s.Alarms = append(s.Alarms, "maxmemory")
	}
	if r.scan && time.Since(r.scanned) > redisScanEvery {
		r.discover(ctx)
	}
	now := time.Now()
	s.Queues = append(s.Queues, r.sidekiq(ctx, now)...)
	s.Queues = append(s.Queues, r.bullmq(ctx, now)...)
	s.Queues = append(s.Queues, r.rq(ctx, now)...)
	s.Queues = append(s.Queues, r.celery(ctx)...)
	s.Queues = append(s.Queues, r.plain(ctx)...)
	s.Queues = append(s.Queues, r.streamGroups(ctx, now)...)
	return s, info["redis_version"], nil
}

func parseRedisInfo(s string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(s, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), ":"); ok {
			out[k] = v
		}
	}
	return out
}

// discover finds BullMQ queues and streams with SCAN, bounded.
func (r *redisReader) discover(ctx context.Context) {
	r.scanned = time.Now()
	bull := map[string]bool{}
	var streams []string
	cursor, looked := "0", 0
	for {
		v, err := r.call(ctx, "SCAN", cursor, "COUNT", 1000)
		if err != nil {
			r.notes.set("scan", "could not scan keys: "+r.t.scrub(err))
			return
		}
		parts, _ := v.([]any)
		if len(parts) != 2 {
			return
		}
		cursor = fmt.Sprint(parts[0])
		keys := toStrings(parts[1])
		looked += len(keys)
		for _, k := range keys {
			if q, ok := bullQueue(r.bull, k); ok && len(bull) < redisMaxKeys {
				bull[q] = true
			}
		}
		if cursor == "0" || looked >= redisScanMax {
			break
		}
	}
	// streams by type, where the server supports SCAN ... TYPE (6.0+)
	cursor = "0"
	for i := 0; i < redisScanMax/1000; i++ {
		v, err := r.call(ctx, "SCAN", cursor, "COUNT", 1000, "TYPE", "stream")
		if err != nil {
			break
		}
		parts, _ := v.([]any)
		if len(parts) != 2 {
			break
		}
		cursor = fmt.Sprint(parts[0])
		streams = append(streams, toStrings(parts[1])...)
		if cursor == "0" || len(streams) >= redisMaxKeys {
			break
		}
	}
	r.notes.clear("scan")
	if looked >= redisScanMax {
		r.notes.set("scan", fmt.Sprintf("only the first %d keys were scanned for queues; name others in queues=", redisScanMax))
	}
	r.bullQs = r.bullQs[:0]
	for q := range bull {
		r.bullQs = append(r.bullQs, q)
	}
	r.streams = streams
}

// bullQueue is the queue of a BullMQ meta or wait key: bull:<queue>:meta.
func bullQueue(prefix, key string) (string, bool) {
	rest, ok := strings.CutPrefix(key, prefix+":")
	if !ok {
		return "", false
	}
	for _, suffix := range []string{":meta", ":wait", ":id"} {
		if q, ok := strings.CutSuffix(rest, suffix); ok && q != "" && !strings.Contains(q, ":") {
			return q, true
		}
	}
	return "", false
}

func sum(ps ...*int64) *int64 {
	var n int64
	any := false
	for _, p := range ps {
		if p != nil {
			n += *p
			any = true
		}
	}
	if !any {
		return nil
	}
	return &n
}

func ageSince(now, t time.Time) *float64 {
	if t.IsZero() || t.After(now.Add(time.Minute)) {
		return nil
	}
	return f64(float64(int64(now.Sub(t).Seconds())))
}

func (r *redisReader) sidekiq(ctx context.Context, now time.Time) []agentapi.QueueSample {
	names := r.strs(ctx, "SMEMBERS", r.ns+"queues")
	if len(names) == 0 {
		return nil
	}
	consumers := map[string]int64{}
	for _, p := range r.strs(ctx, "SMEMBERS", r.ns+"processes") {
		var info struct {
			Queues      []string `json:"queues"`
			Concurrency int64    `json:"concurrency"`
		}
		if json.Unmarshal([]byte(r.str(ctx, "HGET", r.ns+p, "info")), &info) == nil {
			for _, q := range info.Queues {
				consumers[q] += max(info.Concurrency, 1)
			}
		}
	}
	var out []agentapi.QueueSample
	for _, q := range names {
		qs := agentapi.QueueSample{Name: q, Ready: r.count(ctx, "LLEN", r.ns+"queue:"+q), Consumers: i64(consumers[q])}
		var job struct {
			EnqueuedAt float64 `json:"enqueued_at"`
		}
		if json.Unmarshal([]byte(r.str(ctx, "LINDEX", r.ns+"queue:"+q, -1)), &job) == nil && job.EnqueuedAt > 0 {
			sec := job.EnqueuedAt
			if sec > 1e11 { // Sidekiq 7.2+ stores milliseconds
				sec /= 1000
			}
			qs.OldestAgeS = ageSince(now, time.Unix(int64(sec), 0))
		}
		out = append(out, qs)
	}
	out = append(out, agentapi.QueueSample{Name: "sidekiq (retry, scheduled, dead)", Retry: r.count(ctx, "ZCARD", r.ns+"retry"),
		Delayed: r.count(ctx, "ZCARD", r.ns+"schedule"), Dead: r.count(ctx, "ZCARD", r.ns+"dead")})
	return out
}

func (r *redisReader) bullmq(ctx context.Context, now time.Time) []agentapi.QueueSample {
	var out []agentapi.QueueSample
	for _, q := range r.bullQs {
		k := r.bull + ":" + q + ":"
		qs := agentapi.QueueSample{Name: q,
			Ready:   sum(r.count(ctx, "LLEN", k+"wait"), r.count(ctx, "LLEN", k+"paused"), r.count(ctx, "ZCARD", k+"prioritized")),
			Unacked: r.count(ctx, "LLEN", k+"active"), Delayed: r.count(ctx, "ZCARD", k+"delayed"), Dead: r.count(ctx, "ZCARD", k+"failed")}
		if id := r.str(ctx, "LINDEX", k+"wait", -1); id != "" {
			if ms, err := strconv.ParseInt(r.str(ctx, "HGET", k+id, "timestamp"), 10, 64); err == nil {
				qs.OldestAgeS = ageSince(now, time.UnixMilli(ms))
			}
		}
		out = append(out, qs)
	}
	return out
}

func (r *redisReader) rq(ctx context.Context, now time.Time) []agentapi.QueueSample {
	keys := r.strs(ctx, "SMEMBERS", "rq:queues")
	if len(keys) == 0 {
		return nil
	}
	consumers := map[string]int64{}
	for _, w := range r.strs(ctx, "SMEMBERS", "rq:workers") {
		for _, q := range strings.Split(r.str(ctx, "HGET", w, "queues"), ",") {
			if q != "" {
				consumers[q]++
			}
		}
	}
	var out []agentapi.QueueSample
	for _, key := range keys {
		q := strings.TrimPrefix(key, "rq:queue:")
		qs := agentapi.QueueSample{Name: q, Ready: r.count(ctx, "LLEN", key), Unacked: r.count(ctx, "ZCARD", "rq:wip:"+q),
			Dead: r.count(ctx, "ZCARD", "rq:failed:"+q), Delayed: r.count(ctx, "ZCARD", "rq:scheduled:"+q), Consumers: i64(consumers[q])}
		if id := r.str(ctx, "LINDEX", key, 0); id != "" {
			if t, err := time.Parse("2006-01-02T15:04:05.999999Z", r.str(ctx, "HGET", "rq:job:"+id, "enqueued_at")); err == nil {
				qs.OldestAgeS = ageSince(now, t)
			}
		}
		out = append(out, qs)
	}
	return out
}

func (r *redisReader) celery(ctx context.Context) []agentapi.QueueSample {
	if r.str(ctx, "TYPE", "celery") != "list" {
		return nil
	}
	return []agentapi.QueueSample{{Name: "celery", Ready: r.count(ctx, "LLEN", "celery"), Unacked: r.count(ctx, "HLEN", "unacked")}}
}

// plain reads the keys named in queues= by their type.
func (r *redisReader) plain(ctx context.Context) []agentapi.QueueSample {
	var out []agentapi.QueueSample
	for _, k := range r.extra {
		var n *int64
		switch r.str(ctx, "TYPE", k) {
		case "list":
			n = r.count(ctx, "LLEN", k)
		case "zset":
			n = r.count(ctx, "ZCARD", k)
		case "set":
			n = r.count(ctx, "SCARD", k)
		case "stream":
			if !contains(r.streams, k) {
				r.streams = append(r.streams, k)
			}
			continue
		case "none":
			n = i64(0)
		default:
			continue
		}
		out = append(out, agentapi.QueueSample{Name: k, Ready: n})
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// pairs reads a RESP2 flat key/value array into a map.
func pairs(v any) map[string]any {
	list, _ := v.([]any)
	out := map[string]any{}
	for i := 0; i+1 < len(list); i += 2 {
		if k, ok := list[i].(string); ok {
			out[k] = list[i+1]
		}
	}
	return out
}

func intOf(v any) *int64 {
	switch n := v.(type) {
	case int64:
		return &n
	case string:
		if x, err := strconv.ParseInt(n, 10, 64); err == nil {
			return &x
		}
	}
	return nil
}

// streamGroups reads each consumer group of each stream: lag (Redis 7+),
// pending as in progress, and how fast entries are added and read.
func (r *redisReader) streamGroups(ctx context.Context, now time.Time) []agentapi.QueueSample {
	dt := now.Sub(r.prevAt)
	prevGroup, prevAdded := r.prevGroup, r.prevAdded
	r.prevGroup, r.prevAdded, r.prevAt = map[string]*int64{}, map[string]*int64{}, now
	var out []agentapi.QueueSample
	for _, st := range r.streams {
		info := pairs(r.mustCall(ctx, "XINFO", "STREAM", st))
		added := intOf(info["entries-added"])
		r.prevAdded[st] = added
		groups, _ := r.mustCall(ctx, "XINFO", "GROUPS", st).([]any)
		for _, g := range groups {
			gm := pairs(g)
			name, _ := gm["name"].(string)
			key := st + "/" + name
			read := intOf(gm["entries-read"])
			r.prevGroup[key] = read
			qs := agentapi.QueueSample{Name: key, Lag: intOf(gm["lag"]), Unacked: intOf(gm["pending"]), Consumers: intOf(gm["consumers"]),
				PublishRate: rateOf(prevAdded[st], added, dt), DeliverRate: rateOf(prevGroup[key], read, dt)}
			out = append(out, qs)
		}
	}
	return out
}

func (r *redisReader) mustCall(ctx context.Context, args ...any) any {
	v, _ := r.call(ctx, args...)
	return v
}
