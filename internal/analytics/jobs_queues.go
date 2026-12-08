package analytics

import (
	"context"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The Queues page: each broker and queue at the latest sample, with a trend
// over the range, how fast it grows now, and what needs attention.

const (
	queueSparkPoints = 40
	queueGrowthSpan  = 10 * time.Minute
	queueHistoryMax  = 50000
	// over this range samples are read per hour, not raw
	queueRawRange = 48 * time.Hour
)

// Flags a queue can raise, in the order the page shows them.
const (
	flagNoConsumers = "no_consumers"
	flagGrowing     = "growing"
	flagOld         = "old"
	flagDead        = "dead"
	flagLag         = "lag"
)

type queueRow struct {
	Host        string     `json:"host"`
	Broker      string     `json:"broker"`
	Kind        string     `json:"kind"`
	Name        string     `json:"name"`
	VHost       string     `json:"vhost"`
	Ready       *float64   `json:"ready"`
	Unacked     *float64   `json:"unacked"`
	Delayed     *float64   `json:"delayed"`
	Retry       *float64   `json:"retry"`
	Dead        *float64   `json:"dead"`
	Lag         *float64   `json:"lag"`
	Consumers   *float64   `json:"consumers"`
	PublishRate *float64   `json:"publish_rate"`
	DeliverRate *float64   `json:"deliver_rate"`
	AckRate     *float64   `json:"ack_rate"`
	OldestAgeS  *float64   `json:"oldest_age_s"`
	At          string     `json:"at"`
	Waiting     float64    `json:"waiting"`
	Spark       []*float64 `json:"spark"`
	GrowthMin   *float64   `json:"growth_per_min"`
	DrainS      *float64   `json:"drain_s"`
	Flags       []string   `json:"flags"`
}

func (q *queueRow) key() string { return q.Host + "\x00" + q.Broker + "\x00" + q.Name }

func ratedOr(rated bool, v float64) any {
	if !rated {
		return nil
	}
	return finite(v, 2)
}

func val(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}

// queueFlags says what about a queue needs someone.
func queueFlags(q *queueRow) []string {
	flags := []string{}
	if q.Consumers != nil && *q.Consumers == 0 && q.Waiting > 0 {
		flags = append(flags, flagNoConsumers)
	}
	if g := val(q.GrowthMin); g >= 10 && g*10 >= 0.05*q.Waiting {
		flags = append(flags, flagGrowing)
	}
	if val(q.OldestAgeS) >= 300 {
		flags = append(flags, flagOld)
	}
	if val(q.Dead) > 0 {
		flags = append(flags, flagDead)
	}
	if val(q.Lag) >= 10000 {
		flags = append(flags, flagLag)
	}
	return flags
}

// drainSeconds is how long the waiting messages take to clear: from how fast
// the queue shrank lately, else from the rates; nil when it is not shrinking.
func drainSeconds(q *queueRow) *float64 {
	if q.Waiting <= 0 {
		return nil
	}
	perS := 0.0
	switch {
	case q.GrowthMin != nil:
		perS = -*q.GrowthMin / 60
	case q.DeliverRate != nil:
		perS = *q.DeliverRate - val(q.PublishRate)
	}
	if perS <= 0 {
		return nil
	}
	s := math.Round(q.Waiting / perS)
	return &s
}

// bucketText groups ISO timestamps by minute or hour with SUBSTR, which every
// dialect has, and returns the layout to parse the group back.
func bucketText(tr timeRange) (int, string) {
	if tr.To.Sub(tr.From) <= queueRawRange {
		return 16, "2006-01-02T15:04"
	}
	return 13, "2006-01-02T15"
}

// sparkSlot is the slot of t among n equal slots of tr, or -1.
func sparkSlot(tr timeRange, t time.Time, n int) int {
	span := tr.To.Sub(tr.From)
	if span <= 0 || t.Before(tr.From) || !t.Before(tr.To) {
		return -1
	}
	return int(int64(t.Sub(tr.From)) * int64(n) / int64(span))
}

func (s *Server) handleQueues(w http.ResponseWriter, r *http.Request) {
	tr, ok := s.rangeOf(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	brokers, err := s.db.Query(ctx, `SELECT host, broker, kind, version, notes, up, alarms, connections, channels, memory_bytes, sampled_at, last_seen
FROM queue_brokers ORDER BY broker, host`)
	if err != nil && !missingTable(err, "queue_brokers") {
		s.fail(w, err)
		return
	}
	stale := time.Now().UTC().Add(-brokerStale).Format(tsLayout)
	latest, err := s.db.Query(ctx, `SELECT q.host, q.broker, q.kind, q.queue, q.vhost, q.ready, q.unacked, q.delayed, q.retry, q.dead, q.lag,
  q.consumers, q.publish_rate, q.deliver_rate, q.ack_rate, q.oldest_age_s, q.created_at FROM queue_stats q
JOIN (SELECT host, broker, MAX(created_at) AS at FROM queue_stats WHERE created_at >= ? GROUP BY host, broker) l
  ON q.host = l.host AND q.broker = l.broker AND q.created_at = l.at
ORDER BY q.broker, q.queue`, stale)
	if err != nil && !missingTable(err, "queue_stats") {
		s.fail(w, err)
		return
	}
	queues := []*queueRow{}
	byKey := map[string]*queueRow{}
	if latest != nil {
		for _, row := range latest.Rows {
			q := &queueRow{Host: toString(row[0]), Broker: toString(row[1]), Kind: toString(row[2]), Name: toString(row[3]), VHost: toString(row[4]),
				Ready: cellPtr(row[5]), Unacked: cellPtr(row[6]), Delayed: cellPtr(row[7]), Retry: cellPtr(row[8]), Dead: cellPtr(row[9]),
				Lag: cellPtr(row[10]), Consumers: cellPtr(row[11]), PublishRate: cellPtr(row[12]), DeliverRate: cellPtr(row[13]),
				AckRate: cellPtr(row[14]), OldestAgeS: cellPtr(row[15]), At: toString(row[16]), Spark: make([]*float64, queueSparkPoints)}
			q.Waiting = val(q.Ready)
			if q.Ready == nil {
				q.Waiting = val(q.Lag)
			}
			queues = append(queues, q)
			byKey[q.key()] = q
		}
	}
	if len(queues) > 0 {
		if err := s.queueSparks(ctx, tr, byKey); err != nil {
			s.fail(w, err)
			return
		}
		if err := s.queueGrowth(ctx, byKey); err != nil {
			s.fail(w, err)
			return
		}
	}
	type brokerAgg struct {
		queues                   int
		waiting, inRate, outRate float64
		rated                    bool
		spark                    []*float64
	}
	aggs := map[string]*brokerAgg{}
	var totWaiting, totUnacked, totConsumers, totIn, totOut float64
	attention := 0
	for _, q := range queues {
		q.DrainS = drainSeconds(q)
		q.Flags = queueFlags(q)
		if len(q.Flags) > 0 {
			attention++
		}
		totWaiting += q.Waiting
		totUnacked += val(q.Unacked)
		totConsumers += val(q.Consumers)
		totIn += val(q.PublishRate)
		totOut += val(q.DeliverRate)
		k := q.Host + "\x00" + q.Broker
		a := aggs[k]
		if a == nil {
			a = &brokerAgg{spark: make([]*float64, queueSparkPoints)}
			aggs[k] = a
		}
		a.queues++
		a.waiting += q.Waiting
		a.inRate += val(q.PublishRate)
		a.outRate += val(q.DeliverRate)
		a.rated = a.rated || q.PublishRate != nil || q.DeliverRate != nil
		for i, v := range q.Spark {
			if v != nil {
				sum := val(a.spark[i]) + *v
				a.spark[i] = &sum
			}
		}
	}
	sort.SliceStable(queues, func(i, j int) bool {
		if (len(queues[i].Flags) > 0) != (len(queues[j].Flags) > 0) {
			return len(queues[i].Flags) > 0
		}
		return queues[i].Waiting > queues[j].Waiting
	})
	list := []map[string]any{}
	if brokers != nil {
		for _, row := range brokers.Rows {
			host, name, last := toString(row[0]), toString(row[1]), toString(row[11])
			var alarms, notes []string
			if a := toString(row[6]); a != "" {
				alarms = strings.Split(a, ",")
			}
			if n := toString(row[4]); n != "" {
				notes = strings.Split(n, "\n")
			}
			a := aggs[host+"\x00"+name]
			if a == nil {
				a = &brokerAgg{spark: make([]*float64, queueSparkPoints)}
			}
			list = append(list, map[string]any{"host": host, "name": name, "kind": toString(row[2]), "version": toString(row[3]),
				"notes": nonNil(notes), "up": toInt(row[5]) == 1, "alarms": nonNil(alarms), "connections": row[7], "channels": row[8],
				"memory_bytes": row[9], "sampled_at": toString(row[10]), "last_seen": last, "stale": last < stale,
				"queues": a.queues, "waiting": a.waiting, "publish_rate": ratedOr(a.rated, a.inRate), "deliver_rate": ratedOr(a.rated, a.outRate), "spark": a.spark})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"totals": map[string]any{"queues": len(queues), "waiting": totWaiting, "in_progress": totUnacked, "consumers": totConsumers,
			"publish_rate": finite(totIn, 2), "deliver_rate": finite(totOut, 2), "attention": attention},
		"brokers": list, "queues": queues,
	})
}

// queueSparks fills each queue's waiting count over the range.
func (s *Server) queueSparks(ctx context.Context, tr timeRange, byKey map[string]*queueRow) error {
	n, layout := bucketText(tr)
	sub := "SUBSTR(created_at, 1, " + strconv.Itoa(n) + ")"
	res, err := s.db.Query(ctx, `SELECT host, broker, queue, `+sub+` AS b, MAX(COALESCE(ready, lag)) FROM queue_stats
WHERE created_at >= ? AND created_at < ? GROUP BY host, broker, queue, `+sub, tr.From.Format(tsLayout), tr.To.Format(tsLayout))
	if err != nil {
		return dbErr(err)
	}
	for _, row := range res.Rows {
		q := byKey[toString(row[0])+"\x00"+toString(row[1])+"\x00"+toString(row[2])]
		v, ok := cellFloat(row[4])
		if q == nil || !ok {
			continue
		}
		t, err := time.Parse(layout, toString(row[3]))
		if err != nil {
			continue
		}
		if i := sparkSlot(tr, t, queueSparkPoints); i >= 0 && v >= val(q.Spark[i]) {
			q.Spark[i] = &v
		}
	}
	return nil
}

// queueGrowth is each queue's change in waiting messages per minute over the
// last few minutes, whatever the range.
func (s *Server) queueGrowth(ctx context.Context, byKey map[string]*queueRow) error {
	since := time.Now().UTC().Add(-queueGrowthSpan).Format(tsLayout)
	res, err := s.db.Query(ctx, `SELECT host, broker, queue, created_at, COALESCE(ready, lag) FROM queue_stats WHERE created_at >= ? ORDER BY created_at`, since)
	if err != nil {
		return dbErr(err)
	}
	type ends struct {
		first, last   float64
		firstT, lastT time.Time
	}
	seen := map[string]*ends{}
	for _, row := range res.Rows {
		k := toString(row[0]) + "\x00" + toString(row[1]) + "\x00" + toString(row[2])
		v, ok := cellFloat(row[4])
		t, err := time.Parse(tsLayout, toString(row[3]))
		if !ok || err != nil {
			continue
		}
		e := seen[k]
		if e == nil {
			seen[k] = &ends{first: v, last: v, firstT: t, lastT: t}
			continue
		}
		e.last, e.lastT = v, t
	}
	for k, e := range seen {
		q := byKey[k]
		if q == nil {
			continue
		}
		if mins := e.lastT.Sub(e.firstT).Minutes(); mins >= 2 {
			g := math.Round((e.last-e.first)/mins*10) / 10
			q.GrowthMin = &g
		}
	}
	return nil
}

// seriesBuckets averages rows of (time, values...) into the range's buckets
// and returns one row per bucket per non-nil value: t, series, value.
func seriesBuckets(rows [][]any, names []string, tr timeRange, bucket int64, layout string, maxOf map[string]bool) [][]any {
	type acc struct{ sum, n, max float64 }
	by := map[int64][]*acc{}
	for _, row := range rows {
		t, err := time.Parse(layout, toString(row[0]))
		if err != nil {
			continue
		}
		b := t.Unix() / bucket * bucket
		if by[b] == nil {
			by[b] = make([]*acc, len(names))
		}
		for i := range names {
			v, ok := cellFloat(row[i+1])
			if !ok {
				continue
			}
			a := by[b][i]
			if a == nil {
				a = &acc{max: v}
				by[b][i] = a
			}
			a.sum += v
			a.n++
			a.max = math.Max(a.max, v)
		}
	}
	keys := make([]int64, 0, len(by))
	for b := range by {
		keys = append(keys, b)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	out := [][]any{}
	for _, b := range keys {
		for i, name := range names {
			a := by[b][i]
			if a == nil {
				continue
			}
			v := a.sum / a.n
			if maxOf[name] {
				v = a.max
			}
			out = append(out, []any{b, name, finite(v, 2)})
		}
	}
	return out
}

// historyQuery reads cols of table for the range: every sample when the range
// is short, else per-hour averages (maximums for maxCols).
func (s *Server) historyQuery(ctx context.Context, table string, cols []string, maxCols map[string]bool, where string, args []any, tr timeRange) ([][]any, string, error) {
	if tr.To.Sub(tr.From) <= queueRawRange {
		res, err := s.db.Query(ctx, `SELECT created_at, `+strings.Join(cols, ", ")+` FROM `+table+` WHERE created_at >= ? AND created_at < ?`+where+
			` ORDER BY created_at LIMIT `+strconv.Itoa(queueHistoryMax), append([]any{tr.From.Format(tsLayout), tr.To.Format(tsLayout)}, args...)...)
		if err != nil {
			return nil, "", err
		}
		return res.Rows, tsLayout, nil
	}
	n, layout := bucketText(tr)
	sub := "SUBSTR(created_at, 1, " + strconv.Itoa(n) + ")"
	parts := make([]string, len(cols))
	for i, c := range cols {
		fn := "AVG"
		if maxCols[c] {
			fn = "MAX"
		}
		parts[i] = fn + "(" + c + ")"
	}
	res, err := s.db.Query(ctx, `SELECT `+sub+`, `+strings.Join(parts, ", ")+` FROM `+table+` WHERE created_at >= ? AND created_at < ?`+where+
		` GROUP BY `+sub+` ORDER BY 1`, append([]any{tr.From.Format(tsLayout), tr.To.Format(tsLayout)}, args...)...)
	if err != nil {
		return nil, "", err
	}
	return res.Rows, layout, nil
}

func pickCols(rows [][]any, idx ...int) [][]any {
	out := make([][]any, len(rows))
	for i, row := range rows {
		r := []any{row[0]}
		for _, j := range idx {
			r = append(r, row[j])
		}
		out[i] = r
	}
	return out
}

// handleQueueHistory is one queue's drawer: depth, rates, consumers and the
// oldest message over the range, and the jobs that ran from it.
func (s *Server) handleQueueHistory(w http.ResponseWriter, r *http.Request) {
	tr, ok := s.rangeOf(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	host, broker, queue := q.Get("host"), q.Get("broker"), q.Get("queue")
	if host == "" || broker == "" || queue == "" {
		writeError(w, http.StatusBadRequest, "host, broker and queue are required")
		return
	}
	ctx := r.Context()
	cols := []string{"ready", "unacked", "dead", "lag", "consumers", "publish_rate", "deliver_rate", "ack_rate", "oldest_age_s"}
	maxCols := map[string]bool{"dead": true, "oldest_age_s": true}
	rows, layout, err := s.historyQuery(ctx, "queue_stats", cols, maxCols, " AND host = ? AND broker = ? AND queue = ?", []any{host, broker, queue}, tr)
	if err != nil && !missingTable(err, "queue_stats") {
		s.fail(w, dbErr(err))
		return
	}
	bucket := jobBucket(tr)
	label := func(rows [][]any, names map[string]string) [][]any {
		for _, row := range rows {
			row[1] = names[toString(row[1])]
		}
		return rows
	}
	depth := label(seriesBuckets(pickCols(rows, 1, 2, 3, 4), []string{"ready", "unacked", "dead", "lag"}, tr, bucket, layout, maxCols),
		map[string]string{"ready": "Waiting", "unacked": "In progress", "dead": "Dead", "lag": "Lag"})
	rates := label(seriesBuckets(pickCols(rows, 6, 7, 8), []string{"publish_rate", "deliver_rate", "ack_rate"}, tr, bucket, layout, nil),
		map[string]string{"publish_rate": "In", "deliver_rate": "Out", "ack_rate": "Acknowledged"})
	consumers := seriesBuckets(pickCols(rows, 5), []string{"consumers"}, tr, bucket, layout, nil)
	oldest := seriesBuckets(pickCols(rows, 9), []string{"oldest_age_s"}, tr, bucket, layout, maxCols)
	jobs, err := s.db.Query(ctx, `SELECT name, service, status, duration_ms, wait_ms, created_at FROM job_runs WHERE created_at >= ? AND created_at < ? AND queue = ? LIMIT `+strconv.Itoa(jobMaxRows),
		tr.From.Format(tsLayout), tr.To.Format(tsLayout), queue)
	if err != nil && !missingTable(err, "job_runs") {
		s.fail(w, err)
		return
	}
	by := map[string]*jobAgg{}
	if jobs != nil {
		for _, row := range jobs.Rows {
			k := toString(row[1]) + "\x00" + toString(row[0])
			if by[k] == nil {
				by[k] = &jobAgg{name: toString(row[0]), service: toString(row[1]), queue: queue}
			}
			by[k].add(toString(row[2]), toString(row[5]), row[3], row[4])
		}
	}
	consumed := []map[string]any{}
	for _, a := range by {
		consumed = append(consumed, map[string]any{"name": a.name, "service": a.service, "queue": a.queue, "runs": a.runs, "failed": a.failed,
			"retrying": a.retrying, "dead": a.dead, "failure_rate": a.failureRate(), "p50_ms": sortedPct(a.durations, 0.5), "p95_ms": sortedPct(a.durations, 0.95),
			"wait_p95_ms": sortedPct(a.waits, 0.95), "last_at": a.lastAt, "last_status": a.lastStatus, "last_ok_at": a.lastOKAt})
	}
	sort.Slice(consumed, func(i, j int) bool { return consumed[i]["runs"].(int) > consumed[j]["runs"].(int) })
	writeJSON(w, http.StatusOK, map[string]any{
		"depth":     ciTable([]string{"t", "series", "messages"}, depth, tr, bucket),
		"rates":     ciTable([]string{"t", "series", "per_second"}, rates, tr, bucket),
		"consumers": ciTable([]string{"t", "series", "consumers"}, consumers, tr, bucket),
		"oldest":    ciTable([]string{"t", "series", "oldest_age_s"}, oldest, tr, bucket),
		"jobs":      consumed,
	})
}

// handleBrokerHistory is one broker's health over the range.
func (s *Server) handleBrokerHistory(w http.ResponseWriter, r *http.Request) {
	tr, ok := s.rangeOf(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	host, broker := q.Get("host"), q.Get("broker")
	if host == "" || broker == "" {
		writeError(w, http.StatusBadRequest, "host and broker are required")
		return
	}
	rows, layout, err := s.historyQuery(r.Context(), "broker_stats", []string{"up", "connections", "memory_bytes"}, nil, " AND host = ? AND broker = ?", []any{host, broker}, tr)
	if err != nil && !missingTable(err, "broker_stats") {
		s.fail(w, dbErr(err))
		return
	}
	bucket := jobBucket(tr)
	up := seriesBuckets(pickCols(rows, 1), []string{"up"}, tr, bucket, layout, nil)
	for _, row := range up {
		row[1], row[2] = "Up", finite(toFloat(row[2])*100, 1)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"up":          ciTable([]string{"t", "series", "up_pct"}, up, tr, bucket),
		"connections": ciTable([]string{"t", "series", "connections"}, seriesBuckets(pickCols(rows, 2), []string{"connections"}, tr, bucket, layout, nil), tr, bucket),
		"memory":      ciTable([]string{"t", "series", "memory_bytes"}, seriesBuckets(pickCols(rows, 3), []string{"memory_bytes"}, tr, bucket, layout, nil), tr, bucket),
	})
}
