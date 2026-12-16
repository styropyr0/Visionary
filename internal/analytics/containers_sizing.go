package analytics

import (
	"context"
	"math"
	"net/http"
	"time"
)

// Whether a container's limits fit what it uses, and whether its memory is
// on its way to the limit.

const (
	// Limits are only judged on this much history: a quiet hour says little
	sizingMinHours = 24
	growthWindow   = 6 * time.Hour
	growthBucket   = 600 // seconds
	growthHorizon  = 7 * 24 * time.Hour
)

type containerSizing struct {
	Host   string  `json:"host"`
	Name   string  `json:"name"`
	Source string  `json:"source"`
	Hours  float64 `json:"hours"` // of samples in the range

	MemPeakMB    float64  `json:"mem_peak_mb"`
	MemLimitMB   *float64 `json:"mem_limit_mb"`
	MemAdvice    string   `json:"mem_advice"` // no_limit, lower, raise, ok, or "" when too little is known
	MemSuggestMB float64  `json:"mem_suggest_mb,omitempty"`

	CPUPeakCores    float64  `json:"cpu_peak_cores"`
	CPULimitCores   *float64 `json:"cpu_limit_cores"`
	CPUAdvice       string   `json:"cpu_advice"`
	CPUSuggestCores float64  `json:"cpu_suggest_cores,omitempty"`

	// Growth is set while memory climbs steadily towards its ceiling
	Growth *memoryGrowth `json:"growth,omitempty"`
}

type memoryGrowth struct {
	MBPerHour float64 `json:"mb_per_hour"`
	FullAt    string  `json:"full_at"`
	// Limit is the container's own limit, else the machine's memory
	OwnLimit bool `json:"own_limit"`
}

// GET /api/containers/sizing?from=&to=
func (s *Server) handleContainerSizing(w http.ResponseWriter, r *http.Request) {
	tr, ok := s.rangeOf(w, r)
	if !ok {
		return
	}
	out, err := s.containerSizing(r.Context(), tr)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"containers": out, "min_hours": sizingMinHours})
}

// sizingSource is where one kind of container's numbers come from
type sizingSource struct {
	source, table, host, name, mem, cpu, where string
	// latest limits: host, name, cpu limit, memory limit, memory ceiling, started
	limits func(ctx context.Context) (map[string]ctrCeiling, error)
}

type ctrCeiling struct {
	cpu, mem *float64
	ceiling  float64
	started  time.Time
}

func (s *Server) containerSizing(ctx context.Context, tr timeRange) ([]containerSizing, error) {
	out := []containerSizing{}
	for _, src := range []sizingSource{
		{"agent", "container_metrics", "host", "container", "mem_used_mb", "cpu_cores", "", s.agentCeilings},
		{"sdk", "system_metrics", "instance", sdkSeries, "container_mem_used_mb", "container_cpu_cores", " AND container_mem_used_mb IS NOT NULL", s.sdkCeilings},
	} {
		ceilings, err := src.limits(ctx)
		if err != nil {
			return nil, err
		}
		if len(ceilings) == 0 {
			continue
		}
		peaks, err := s.db.Query(ctx, `SELECT `+src.host+`, `+src.name+`, MAX(`+src.mem+`), MAX(`+src.cpu+`), MIN(created_at), MAX(created_at)
FROM `+src.table+` WHERE created_at >= ? AND created_at < ?`+src.where+` GROUP BY `+src.host+`, `+src.name,
			tr.From.Format(tsLayout), tr.To.Format(tsLayout))
		if err != nil {
			return nil, dbErr(err)
		}
		growth, err := s.memoryTrends(ctx, src, ceilings)
		if err != nil {
			return nil, err
		}
		for _, row := range peaks.Rows {
			key := toString(row[0]) + "\x00" + toString(row[1])
			c, ok := ceilings[key]
			if !ok {
				continue
			}
			z := containerSizing{Host: toString(row[0]), Name: toString(row[1]), Source: src.source, MemLimitMB: c.mem, CPULimitCores: c.cpu, Growth: growth[key]}
			z.MemPeakMB, z.CPUPeakCores = round2(toFloat(row[2])), round2(toFloat(row[3]))
			first, err1 := time.Parse(tsLayout, toString(row[4]))
			last, err2 := time.Parse(tsLayout, toString(row[5]))
			if err1 == nil && err2 == nil {
				z.Hours = round2(last.Sub(first).Hours())
			}
			z.advise()
			out = append(out, z)
		}
	}
	return out, nil
}

// advise compares the peaks with the limits. The suggestions leave a third
// on top of the peak.
func (z *containerSizing) advise() {
	enough := z.Hours >= sizingMinHours-0.5
	switch {
	case z.MemLimitMB == nil:
		z.MemAdvice = "no_limit"
	case z.MemPeakMB >= 0.9**z.MemLimitMB:
		z.MemAdvice = "raise" // near the limit is worth saying at once
	case enough && z.MemPeakMB < 0.4**z.MemLimitMB && *z.MemLimitMB-z.MemPeakMB > 128:
		z.MemAdvice = "lower"
	case enough:
		z.MemAdvice = "ok"
	}
	if z.MemAdvice == "raise" || z.MemAdvice == "lower" || (z.MemAdvice == "no_limit" && enough) {
		z.MemSuggestMB = math.Max(64, math.Ceil(z.MemPeakMB*1.33/64)*64)
	}
	switch {
	case z.CPULimitCores == nil:
		z.CPUAdvice = "no_limit"
	case z.CPUPeakCores >= 0.95**z.CPULimitCores:
		z.CPUAdvice = "raise"
	case enough && z.CPUPeakCores < 0.4**z.CPULimitCores && *z.CPULimitCores-z.CPUPeakCores > 0.25:
		z.CPUAdvice = "lower"
	case enough:
		z.CPUAdvice = "ok"
	}
	if z.CPUAdvice == "raise" || z.CPUAdvice == "lower" || (z.CPUAdvice == "no_limit" && enough) {
		z.CPUSuggestCores = math.Max(0.25, math.Ceil(z.CPUPeakCores*1.33*4)/4)
	}
	// A suggestion rounded up to the limit itself is no advice
	if z.MemAdvice == "lower" && z.MemSuggestMB >= *z.MemLimitMB {
		z.MemAdvice, z.MemSuggestMB = "ok", 0
	}
	if z.CPUAdvice == "lower" && z.CPUSuggestCores >= *z.CPULimitCores {
		z.CPUAdvice, z.CPUSuggestCores = "ok", 0
	}
}

func floatPtr(v any) *float64 {
	f, ok := cellFloat(v)
	if !ok || f <= 0 {
		return nil
	}
	return &f
}

func (s *Server) agentCeilings(ctx context.Context) (map[string]ctrCeiling, error) {
	res, err := s.db.Query(ctx, `
SELECT c.host, c.name, c.cpu_limit_cores, c.mem_limit_mb, i.mem_total_mb, c.started_at
FROM host_containers AS c
JOIN (SELECT host, MAX(created_at) AS at FROM host_containers WHERE created_at >= ? GROUP BY host) AS l
  ON l.host = c.host AND l.at = c.created_at
LEFT JOIN host_inventory AS i ON i.host = c.host
WHERE c.state = 'running' LIMIT 2000`, time.Now().UTC().Add(-time.Hour).Format(tsLayout))
	if err != nil {
		if missingTable(err, "host_containers") {
			return nil, nil
		}
		return nil, dbErr(err)
	}
	return ceilingsOf(res.Rows), nil
}

func (s *Server) sdkCeilings(ctx context.Context) (map[string]ctrCeiling, error) {
	res, err := s.db.Query(ctx, `
SELECT m.instance, COALESCE(m.service, m.instance), m.container_cpu_limit, m.container_mem_limit_mb, m.host_mem_total_mb, m.created_at, m.uptime_s
FROM system_metrics AS m
JOIN (SELECT instance, MAX(created_at) AS at FROM system_metrics WHERE created_at >= ? AND container_mem_used_mb IS NOT NULL GROUP BY instance) AS l
  ON l.instance = m.instance AND l.at = m.created_at
WHERE m.container_mem_used_mb IS NOT NULL LIMIT 500`, time.Now().UTC().Add(-10*time.Minute).Format(tsLayout))
	if err != nil {
		s.quietSDK(ctx, err)
		return nil, nil
	}
	covered := s.agentCovers(ctx)
	rows := res.Rows[:0]
	for _, row := range res.Rows {
		if covered(toString(row[0])) {
			continue
		}
		if at, err := time.Parse(tsLayout, toString(row[5])); err == nil {
			row[5] = at.Add(-time.Duration(toFloat(row[6]) * float64(time.Second))).Format(tsLayout)
		}
		rows = append(rows, row)
	}
	return ceilingsOf(rows), nil
}

func ceilingsOf(rows [][]any) map[string]ctrCeiling {
	out := map[string]ctrCeiling{}
	for _, row := range rows {
		c := ctrCeiling{cpu: floatPtr(row[2]), mem: floatPtr(row[3])}
		if c.mem != nil {
			c.ceiling = *c.mem
		} else if total := floatPtr(row[4]); total != nil {
			c.ceiling = *total
		}
		c.started, _ = time.Parse(tsLayout, toString(row[5]))
		out[toString(row[0])+"\x00"+toString(row[1])] = c
	}
	return out
}

// memoryTrends fits a line through each container's recent memory
func (s *Server) memoryTrends(ctx context.Context, src sizingSource, ceilings map[string]ctrCeiling) (map[string]*memoryGrowth, error) {
	now := time.Now().UTC()
	tr := timeRange{From: now.Add(-growthWindow), To: now, Bucket: growthBucket}
	sql := tr.render(`SELECT `+src.host+`, `+src.name+`, {{t}} AS t, AVG(`+src.mem+`) FROM `+src.table+`
WHERE created_at >= {{from}} AND created_at < {{to}}`+src.where+` GROUP BY `+src.host+`, `+src.name+`, {{t}} ORDER BY t`, s.q)
	res, err := s.db.Query(ctx, sql)
	if err != nil {
		return nil, dbErr(err)
	}
	type series struct{ t, v []float64 }
	by := map[string]*series{}
	for _, row := range res.Rows {
		key := toString(row[0]) + "\x00" + toString(row[1])
		c, ok := ceilings[key]
		v, has := cellFloat(row[3])
		if !ok || !has {
			continue
		}
		t := toFloat(row[2])
		// Memory always climbs while a process warms up
		if !c.started.IsZero() && t < float64(c.started.Add(growthBucket*time.Second).Unix()) {
			continue
		}
		if by[key] == nil {
			by[key] = &series{}
		}
		by[key].t, by[key].v = append(by[key].t, t), append(by[key].v, v)
	}
	out := map[string]*memoryGrowth{}
	for key, p := range by {
		c := ceilings[key]
		if perHour, full, ok := forecastFull(p.t, p.v, c.ceiling); ok {
			out[key] = &memoryGrowth{MBPerHour: round2(perHour), FullAt: full.UTC().Format(tsLayout), OwnLimit: c.mem != nil}
		}
	}
	return out, nil
}

// forecastFull is when values (MB at epoch seconds) reach ceiling if they keep
// growing as they have. Not ok unless the growth is steady, at least an hour
// long, a real share of the ceiling, and gets there within growthHorizon.
func forecastFull(t, v []float64, ceiling float64) (perHour float64, full time.Time, ok bool) {
	n := len(t)
	if n < 6 || ceiling <= 0 || t[n-1]-t[0] < 3600 {
		return 0, full, false
	}
	var mt, mv float64
	for i := range t {
		mt += (t[i] - t[0]) / float64(n)
		mv += v[i] / float64(n)
	}
	var stt, stv, svv float64
	for i := range t {
		dt, dv := t[i]-t[0]-mt, v[i]-mv
		stt, stv, svv = stt+dt*dt, stv+dt*dv, svv+dv*dv
	}
	if stt == 0 || svv == 0 || stv <= 0 {
		return 0, full, false
	}
	slope := stv / stt // MB per second
	if fit := stv * stv / (stt * svv); fit < 0.8 || slope*(t[n-1]-t[0]) < 0.02*ceiling {
		return 0, full, false
	}
	left := (ceiling - v[n-1]) / slope
	if left > growthHorizon.Seconds() {
		return 0, full, false
	}
	return slope * 3600, time.Unix(int64(t[n-1]+math.Max(left, 0)), 0), true
}
