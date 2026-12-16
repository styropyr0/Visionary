package analytics

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/styropyr0/visionary/internal/agentapi"
)

// storeReport stores a report the way handleAgentReport does
func storeReport(t *testing.T, s *Server, rep *agentapi.Report) {
	t.Helper()
	ctx := context.Background()
	at, _ := reportTime(rep.At, time.Now())
	rows, _ := hostRows(rep, at)
	for _, tb := range rows.order {
		for _, st := range otlpInserts(tb, rows.tables[tb], otlpSQLMaxParams, false) {
			if err := s.db.Exec(ctx, st.SQL, st.args...); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, f := range []func(context.Context, *agentapi.Report, string) error{s.upsertHost, s.saveContainerDetails, s.saveContainerImages} {
		if err := f(ctx, rep, at); err != nil {
			t.Fatal(err)
		}
	}
}

func getJSON(t *testing.T, h http.HandlerFunc, target string, out any) {
	t.Helper()
	w := httptest.NewRecorder()
	h(w, httptest.NewRequest("GET", target, nil))
	if w.Code != 200 {
		t.Fatalf("%s: %d %s", target, w.Code, w.Body)
	}
	if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
		t.Fatalf("%s: %v in %s", target, err, w.Body)
	}
}

func TestContainerDetailImageAndLogs(t *testing.T) {
	s := openTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	crashed := now.Add(-20 * time.Second)
	rep := &agentapi.Report{Host: "box", At: now.Format(time.RFC3339Nano),
		Containers: []agentapi.Container{{ID: "c1", Name: "web", Image: "shop:1", State: "running", ImageID: "img1",
			Details:   &agentapi.ContainerDetails{RestartPolicy: "always", Env: []string{"DB_PASSWORD"}, Risks: []string{"privileged"}},
			Processes: []agentapi.Process{{PID: 7, Name: "node", Username: "1000", CPUPercent: 12, RSSMB: 80}}}},
		ContainerSamples: []agentapi.ContainerSample{{At: now.Format(time.RFC3339Nano), Container: "web",
			Values: map[string]float64{"mem_used_mb": 10, "mem_anon_mb": 8, "mem_cache_mb": 4, "net_errors": 1, "net_dropped": 2}}},
		ContainerEvents: []agentapi.ContainerEvent{{Kind: "deployed", Container: "web", Detail: "shop:0 → shop:1", Count: 1},
			{Kind: "oom_killed", Container: "web", Count: 1, At: crashed.Format(time.RFC3339Nano)}},
		Images: []agentapi.ContainerImage{{ID: "img1", Name: "shop:1", Bytes: 5, Update: "newer", Ecosystem: "Debian:12",
			Packages: []agentapi.ImagePackage{{Name: "openssl", Version: "3.0.11-1"}}}},
	}
	storeReport(t, s, rep)
	for _, l := range []struct {
		ago time.Duration
		msg string
	}{{30 * time.Second, "allocating"}, {21 * time.Second, "last words"}, {5 * time.Second, "back up"}} {
		if err := s.db.Exec(ctx, `INSERT INTO app_logs (created_at, source, container, level, severity, message) VALUES (?, 'docker', 'web', 'info', 3, ?)`,
			now.Add(-l.ago).Format(tsLayout), l.msg); err != nil {
			t.Fatal(err)
		}
	}

	osv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/querybatch":
			_, _ = w.Write([]byte(`{"results":[{"vulns":[{"id":"DEBIAN-CVE-2024-1"},{"id":"DSA-9"},{"id":"DEBIAN-CVE-2024-2"}]}]}`))
		case strings.HasSuffix(r.URL.Path, "CVE-2024-1"):
			_, _ = w.Write([]byte(`{"id":"DEBIAN-CVE-2024-1","severity":[{"type":"CVSS_V3","score":"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H"}]}`))
		case strings.HasSuffix(r.URL.Path, "DSA-9"):
			_, _ = w.Write([]byte(`{"id":"DSA-9","upstream":["CVE-2024-1"],"affected":[
{"package":{"ecosystem":"Debian:11","name":"openssl"},"ranges":[{"events":[{"introduced":"0"},{"fixed":"1.1"}]}]},
{"package":{"ecosystem":"Debian:12","name":"openssl"},"ranges":[{"events":[{"introduced":"0"},{"fixed":"3.0.13-1"}]}]}]}`))
		default:
			_, _ = w.Write([]byte(`{"id":"DEBIAN-CVE-2024-2"}`))
		}
	}))
	defer osv.Close()
	if err := s.checkImageVulns(ctx, osv.Client(), osv.URL, map[string]*osvVuln{}); err != nil {
		t.Fatal(err)
	}

	var d struct {
		Details   agentapi.ContainerDetails
		Processes Result
		Image     struct {
			Update string
			Vulns  []imageVuln
		}
	}
	getJSON(t, s.handleContainerDetail, "/api/containers/detail?host=box&container=web", &d)
	if d.Details.RestartPolicy != "always" || len(d.Processes.Rows) != 1 || d.Image.Update != "newer" {
		t.Fatalf("%+v", d)
	}
	if v := d.Image.Vulns; len(v) != 2 || v[0].ID != "CVE-2024-1" || v[0].Severity != "critical" || v[0].Fixed != "3.0.13-1" || v[1].Severity != "unknown" {
		t.Fatalf("vulns %+v", v)
	}

	rng := "?from=" + now.Add(-time.Hour).Format(time.RFC3339) + "&to=" + now.Add(time.Minute).Format(time.RFC3339)
	var list Result
	getJSON(t, s.handleContainers, "/api/containers"+rng, &list)
	row := rowMaps(&list)[0]
	if risks, _ := row["risks"].([]any); len(risks) != 1 || row["image_update"] != "newer" || row["vulns"].(map[string]any)["critical"] != 1.0 {
		t.Fatalf("list %v", row)
	}
	var evs Result
	getJSON(t, s.handleContainerEvents, "/api/containers/events"+rng+"&host=box&container=web", &evs)
	when := ""
	for _, e := range rowMaps(&evs) {
		if e["kind"] == "oom_killed" {
			when = toString(e["happened_at"])
		}
	}
	if len(evs.Rows) != 2 || evs.Rows[0][4] != "deployed" || when != crashed.Format(tsLayout) {
		t.Fatalf("events %v", evs.Rows)
	}
	var lines Result
	getJSON(t, s.handleContainerEventLogs, "/api/containers/events/logs?host=box&container=web&at="+url.QueryEscape(when), &lines)
	if len(lines.Rows) != 2 || lines.Rows[1][3] != "last words" {
		t.Fatalf("lines %v", lines.Rows)
	}

	// New packages make the old answer stale
	rep.Images[0].Packages[0].Version = "3.0.13-1"
	storeReport(t, s, rep)
	d.Image.Vulns = nil
	getJSON(t, s.handleContainerDetail, "/api/containers/detail?host=box&container=web", &d)
	if d.Image.Vulns != nil {
		t.Fatalf("stale vulns %+v", d.Image.Vulns)
	}
}

func TestContainerSizing(t *testing.T) {
	s := openTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	rep := &agentapi.Report{Host: "box", At: now.Format(time.RFC3339Nano), Inventory: agentapi.Inventory{MemTotalMB: 8192},
		Containers: []agentapi.Container{
			{ID: "1", Name: "leaky", Image: "x", State: "running", MemLimitMB: 1000, StartedAt: now.Add(-48 * time.Hour).Format(time.RFC3339)},
			{ID: "2", Name: "roomy", Image: "x", State: "running", MemLimitMB: 2048, CPULimit: 2},
			{ID: "3", Name: "free", Image: "x", State: "running"}}}
	storeReport(t, s, rep)
	for m := 0; m <= 25*60; m += 10 {
		at := now.Add(-time.Duration(m) * time.Minute).Format(tsLayout)
		for name, mb := range map[string]float64{"leaky": 800 - float64(m)/3, "roomy": 300, "free": 100} {
			if err := s.db.Exec(ctx, `INSERT INTO container_metrics (created_at, host, container, cpu_cores, mem_used_mb) VALUES (?, 'box', ?, 0.2, ?)`, at, name, mb); err != nil {
				t.Fatal(err)
			}
		}
	}
	all, err := s.containerSizing(ctx, timeRange{From: now.Add(-26 * time.Hour), To: now.Add(time.Minute), Bucket: 600})
	if err != nil || len(all) != 3 {
		t.Fatalf("%v %v", all, err)
	}
	by := map[string]containerSizing{}
	for _, z := range all {
		by[z.Name] = z
	}
	// 20 MB an hour with 200 MB left
	g := by["leaky"].Growth
	if g == nil || math.Abs(g.MBPerHour-20) > 1 || !g.OwnLimit {
		t.Fatalf("leaky %+v", g)
	}
	if full, _ := time.Parse(tsLayout, g.FullAt); math.Abs(full.Sub(now).Hours()-10) > 1 {
		t.Errorf("full at %s", g.FullAt)
	}
	if z := by["roomy"]; z.MemAdvice != "lower" || z.MemSuggestMB != 448 || z.CPUAdvice != "lower" || z.Growth != nil {
		t.Errorf("roomy %+v", z)
	}
	if z := by["free"]; z.MemAdvice != "no_limit" || z.MemSuggestMB != 192 {
		t.Errorf("free %+v", z)
	}
}

func TestForecastIgnoresSawtooth(t *testing.T) {
	var ts, vs []float64
	for i := range 36 {
		ts, vs = append(ts, float64(i*600)), append(vs, 400+float64(i%6)*50)
	}
	if _, _, ok := forecastFull(ts, vs, 1000); ok {
		t.Error("garbage collection taken for a leak")
	}
}

func TestCVSS3(t *testing.T) {
	for vector, want := range map[string]float64{
		"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H": 9.8,
		"CVSS:3.1/AV:N/AC:L/PR:N/UI:R/S:C/C:L/I:L/A:N": 6.1,
		"CVSS:3.1/AV:L/AC:L/PR:L/UI:N/S:U/C:N/I:N/A:H": 5.5,
		"CVSS:3.0/AV:N/AC:L/PR:N/UI:N/S:C/C:H/I:H/A:H": 10,
	} {
		if got, ok := cvss3(vector); !ok || got != want {
			t.Errorf("%s = %v, want %v", vector, got, want)
		}
	}
	if _, ok := cvss3("CVSS:4.0/AV:N"); ok {
		t.Error("v4 read as v3")
	}
}
