package analytics

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxmind/mmdbwriter"
	"github.com/maxmind/mmdbwriter/mmdbtype"

	"github.com/styropyr0/visionary/internal/agentapi"
)

const (
	inIndia   = "198.51.100.7"
	inUK      = "203.0.113.9"
	inGermany = "2001:db8::1"
	nowhere   = "192.0.2.5"
)

func accessServer(t *testing.T, config map[string]string) *Server {
	t.Helper()
	conf := map[string]string{"geoip_city_db": locationsDB(t), "ingest_keys": "right-key"}
	for k, v := range config {
		conf[k] = v
	}
	s := securityTestServer(t, conf)
	t.Cleanup(func() { closeIntel(s.intel()) })
	s.signinP.Store(&signin{cfg: openConfig, roles: &roleMapping{}, open: openDisabled, key: openDisabled})
	for range 100 {
		if _, ready := s.countryRanges(); ready {
			return s
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the country ranges were never read")
	return nil
}

func hungUp(h http.Handler, r *http.Request) (w *httptest.ResponseRecorder, hung bool) {
	w = httptest.NewRecorder()
	defer func() {
		if p := recover(); p != nil {
			if p != http.ErrAbortHandler {
				panic(p)
			}
			hung = true
		}
	}()
	h.ServeHTTP(w, r)
	return w, false
}

func accessCall(t *testing.T, s *Server, method, path, ip string, body any, status int) map[string]any {
	t.Helper()
	raw, _ := json.Marshal(body)
	r := httptest.NewRequest(method, path, bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	r.RemoteAddr = net.JoinHostPort(ip, "5000")
	w, hung := hungUp(s.Handler(), r)
	if hung || w.Code != status {
		t.Fatalf("%s %s from %s: hung up %v, %d %s", method, path, ip, hung, w.Code, w.Body)
	}
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return out
}

func visionaryRule(mode string, countries ...string) map[string]any {
	return map[string]any{"kind": "visionary", "mode": mode, "countries": countries}
}

func endTrials(t *testing.T, s *Server) {
	t.Helper()
	if err := s.db.Exec(context.Background(), `UPDATE access_rules SET trial_until = ?`, time.Now().UTC().Add(-time.Second).Format(tsLayout)); err != nil {
		t.Fatal(err)
	}
	if err := s.loadAccess(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func refusedBy(s *Server, ip string) bool { return s.accessRefuses(netip.MustParseAddr(ip)) }

func TestAccessNeverLocksOutTheAdmin(t *testing.T) {
	s := accessServer(t, nil)
	for _, c := range []struct {
		ip   string
		rule map[string]any
	}{
		{inIndia, visionaryRule("block", "IN")},
		{inIndia, visionaryRule("only", "GB")},
		{nowhere, visionaryRule("only", "GB")},
		{inIndia, map[string]any{"kind": "host", "host": "web-1", "mode": "block", "countries": []string{"IN"}}},
		{inIndia, map[string]any{"kind": "container", "host": "web-1", "container": "api", "mode": "only", "countries": []string{"GB"}}},
	} {
		out := accessCall(t, s, "POST", "/api/access/rules", c.ip, c.rule, 400)
		if !strings.Contains(out["error"].(string), "lock you out") {
			t.Errorf("%v from %s: %v", c.rule, c.ip, out)
		}
	}
	if len(s.accessRules()) != 0 {
		t.Fatal("a refused rule was saved")
	}

	raw, _ := json.Marshal(visionaryRule("block", "GB"))
	r := httptest.NewRequest("POST", "/api/access/rules", bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Forwarded-For", inUK)
	r.RemoteAddr = "10.0.0.2:5000"
	if w, _ := hungUp(s.Handler(), r); w.Code != 400 || !strings.Contains(w.Body.String(), "behind a proxy") {
		t.Fatalf("a proxy that hides the admin: %d %s", w.Code, w.Body)
	}
}

func TestAccessTrial(t *testing.T) {
	s := accessServer(t, nil)
	accessCall(t, s, "POST", "/api/access/rules", inIndia, visionaryRule("block", "gb", "GB"), 200)
	if !refusedBy(s, inUK) || refusedBy(s, inIndia) || refusedBy(s, nowhere) || refusedBy(s, inGermany) {
		t.Fatal("the trial should refuse the UK and nobody else")
	}
	endTrials(t, s)
	if refusedBy(s, inUK) {
		t.Fatal("a trial nobody confirmed must end")
	}
	accessCall(t, s, "POST", "/api/access/rules/1/confirm", inIndia, map[string]any{}, 409)

	accessCall(t, s, "POST", "/api/access/rules", inIndia, visionaryRule("block", "GB"), 200)
	accessCall(t, s, "POST", "/api/access/rules/1/confirm", inIndia, map[string]any{}, 200)
	endTrials(t, s)
	if !refusedBy(s, inUK) {
		t.Fatal("a confirmed rule must last")
	}

	accessCall(t, s, "POST", "/api/access/rules", inIndia, visionaryRule("only", "IN"), 200)
	if !refusedBy(s, inGermany) || !refusedBy(s, nowhere) || refusedBy(s, inIndia) {
		t.Fatal("only India should get in during the second trial")
	}
	endTrials(t, s)
	if refusedBy(s, inGermany) || !refusedBy(s, inUK) {
		t.Fatal("a failed change must fall back to the rule before it")
	}
	accessCall(t, s, "DELETE", "/api/access/rules/1", inIndia, map[string]any{}, 200)
	if refusedBy(s, inUK) {
		t.Fatal("a removed rule still refuses")
	}
}

func TestAccessLetsIn(t *testing.T) {
	s := accessServer(t, map[string]string{"access_allow_ips": "203.0.113.64/26"})
	accessCall(t, s, "POST", "/api/access/rules", inIndia, visionaryRule("only", "IN"), 200)
	for _, ip := range []string{"127.0.0.1", "10.1.2.3", "192.168.1.5", "100.64.3.2", "fd00::1", "203.0.113.70", "::ffff:203.0.113.70"} {
		if refusedBy(s, ip) {
			t.Errorf("%s must always get in", ip)
		}
	}
	if !refusedBy(s, inUK) {
		t.Fatal("the UK should be refused")
	}
	s.noteAccessPeer(context.Background(), "agent", inUK, "web-2")
	if refusedBy(s, inUK) {
		t.Fatal("an agent's own address must get in")
	}
	if !refusedBy(s, "203.0.113.10") {
		t.Fatal("only the agent's address should get in")
	}
	t.Setenv("VISIONARY_ACCESS_RULES", "false")
	if refusedBy(s, "203.0.113.10") {
		t.Fatal("the environment variable must turn the rules off")
	}
	t.Setenv("VISIONARY_ACCESS_RULES", "")
	s.live().Config["geoip_city_db"] = ""
	s.intel().checked = time.Time{}
	if refusedBy(s, "203.0.113.10") {
		t.Fatal("without a location database everyone must get in")
	}
}

func TestAccessAllowListKeepsTheAdmin(t *testing.T) {
	s := accessServer(t, map[string]string{"access_allow_ips": inUK})
	accessCall(t, s, "POST", "/api/access/rules", inUK, visionaryRule("only", "IN"), 200)
	out := accessCall(t, s, "PUT", "/api/settings/config", inUK, map[string]any{"access_allow_ips": ""}, 400)
	if !strings.Contains(out["error"].(string), "lock you out") {
		t.Fatalf("%v", out)
	}
	accessCall(t, s, "PUT", "/api/settings/config", inUK, map[string]any{"access_allow_ips": inUK + ", 203.0.113.10"}, 200)
}

func TestAccessSaysNothing(t *testing.T) {
	s := accessServer(t, map[string]string{"client_keys": "client-key"})
	accessCall(t, s, "POST", "/api/access/rules", inIndia, visionaryRule("block", "GB"), 200)
	h := s.Handler()
	ask := func(method, path, key string) (int, bool) {
		body := `{"host":"web-1"}`
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if key != "" {
			r.Header.Set("Authorization", "Bearer "+key)
		}
		r.RemoteAddr = inUK + ":5000"
		w, hung := hungUp(h, r)
		return w.Code, hung
	}
	for _, c := range []struct{ method, path, key string }{
		{"GET", "/", ""}, {"GET", "/api/session", ""}, {"GET", "/api/healthz", ""}, {"GET", "/status", ""}, {"GET", "/status.json", ""},
		{"GET", "/nothing-here", ""}, {"GET", "/api/healthz", "right-key"},
		{"POST", agentapi.BlocksPath, ""}, {"POST", agentapi.BlocksPath, "wrong-key"}, {"GET", agentapi.BlocksPath, "right-key"},
		{"OPTIONS", "/api/ingest/client", ""}, {"POST", "/v1/traces", ""}, {"GET", "/v1/traces", ""}, {"POST", "/v1/logs", "wrong-key"},
		{"GET", "/api/heartbeat/guess", ""}, {"GET", "/scim/v2/Users", ""}, {"POST", "/loki/api/v1/push", ""}, {"POST", "/api/v1/write", ""},
	} {
		if code, hung := ask(c.method, c.path, c.key); !hung {
			t.Errorf("%s %s with key %q answered %d", c.method, c.path, c.key, code)
		}
	}
	for _, rt := range sourceRoutes(t) {
		if path := param.ReplaceAllString(rt.path, "x"); keyedPath(path) {
			if code, hung := ask(rt.method, path, ""); !hung {
				t.Errorf("%s %s without a key answered %d", rt.method, path, code)
			}
		}
	}
	if code, hung := ask("POST", agentapi.BlocksPath, "right-key"); hung || code != 200 {
		t.Errorf("a valid key must get through: %d, hung up %v", code, hung)
	}
}

func TestQuietListener(t *testing.T) {
	s := accessServer(t, nil)
	accessCall(t, s, "POST", "/api/access/rules", inIndia, visionaryRule("block", "GB"), 200)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	from := inUK
	srv := &http.Server{Handler: s.Handler(), ConnContext: s.ConnContext}
	go func() { _ = srv.Serve(s.QuietListener(fromListener{ln, &from})) }()
	defer srv.Close()

	ask := func(raw string) (string, error) {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = io.WriteString(c, raw)
		got, err := io.ReadAll(c)
		return string(got), err
	}
	for _, raw := range []string{
		"GET / HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n",
		"GET / HTTP/9.9\r\n\r\n",
		"nonsense\r\n\r\n",
		"POST " + agentapi.BlocksPath + " HTTP/1.1\r\nHost: x\r\nContent-Length: 2\r\nExpect: 100-continue\r\n\r\n{}",
	} {
		got, err := ask(raw)
		if got != "" {
			t.Errorf("%q got %q", raw, got)
		}
		if ne, ok := err.(net.Error); err == nil || ok && ne.Timeout() {
			t.Errorf("%q should be reset, got %v", raw, err)
		}
	}
	body := `{"host":"web-1"}`
	got, _ := ask("POST " + agentapi.BlocksPath + " HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer right-key\r\nContent-Type: application/json\r\nConnection: close\r\nContent-Length: 16\r\n\r\n" + body)
	if !strings.HasPrefix(got, "HTTP/1.1 200") {
		t.Errorf("a valid key got %q", got)
	}
	from = inIndia
	if got, _ := ask("GET /api/healthz HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n"); !strings.HasPrefix(got, "HTTP/1.1 200") {
		t.Errorf("India got %q", got)
	}
}

type fromListener struct {
	net.Listener
	from *string
}

type fromConn struct {
	*net.TCPConn
	addr net.Addr
}

func (c fromConn) RemoteAddr() net.Addr { return c.addr }

func (l fromListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return fromConn{c.(*net.TCPConn), &net.TCPAddr{IP: net.ParseIP(*l.from), Port: 5000}}, nil
}

func TestAccessForAgents(t *testing.T) {
	s := accessServer(t, map[string]string{"access_allow_ips": "203.0.113.64/26"})
	poll := func(st *agentapi.AccessState) *agentapi.Access {
		t.Helper()
		raw, _ := json.Marshal(agentapi.BlocksPoll{Host: "web-1", Backend: "nftables", Access: st})
		r := httptest.NewRequest("POST", agentapi.BlocksPath, bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer right-key")
		r.RemoteAddr = "203.0.113.200:5000"
		w, _ := hungUp(s.Handler(), r)
		var out agentapi.Blocks
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return out.Access
	}
	if a := poll(nil); a != nil {
		t.Fatalf("an old agent got %+v", a)
	}
	if a := poll(&agentapi.AccessState{}); a == nil || len(a.Rules) != 0 {
		t.Fatalf("no rules yet: %+v", a)
	}
	accessCall(t, s, "POST", "/api/access/rules", inIndia, map[string]any{"kind": "host", "host": "web-1", "mode": "only", "countries": []string{"IN"}}, 200)
	out := accessCall(t, s, "POST", "/api/access/rules", inIndia, map[string]any{"kind": "container", "host": "web-1", "container": "api", "mode": "block", "countries": []string{"GB", "DE"}}, 200)
	if st := out["rules"].([]any)[0].(map[string]any)["state"]; st != "waiting" {
		t.Fatalf("state %v before the agent applied it", st)
	}
	accessCall(t, s, "POST", "/api/access/rules/1/confirm", inIndia, map[string]any{}, 409)

	a := poll(&agentapi.AccessState{})
	if a == nil || len(a.Rules) != 2 || a.TrialS < 280 || a.TrialS > 300 {
		t.Fatalf("%+v", a)
	}
	if want := []string{"198.51.100.0/24"}; !a.Rules[0].Only || !slices.Equal(a.Rules[0].Ranges, want) {
		t.Fatalf("host rule %+v, want only %v", a.Rules[0], want)
	}
	if want := []string{"2001:db8::/32", "203.0.113.0/24"}; a.Rules[1].Container != "api" || !slices.Equal(a.Rules[1].Ranges, want) {
		t.Fatalf("container rule %+v, want %v", a.Rules[1], want)
	}
	for _, ip := range []string{"203.0.113.64/26", "203.0.113.200", inIndia} {
		if !slices.Contains(a.Allow, ip) {
			t.Errorf("%s is missing from the allowed %v", ip, a.Allow)
		}
	}

	raw, _ := json.Marshal(agentapi.BlocksPoll{Host: "web-1", Backend: "nftables", Access: &agentapi.AccessState{}})
	r := httptest.NewRequest("POST", agentapi.BlocksPath, bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer right-key")
	r.Header.Set("Accept-Encoding", "gzip")
	r.RemoteAddr = "203.0.113.200:5000"
	w, _ := hungUp(s.Handler(), r)
	var zipped agentapi.Blocks
	if zr, err := gzip.NewReader(w.Body); err != nil || json.NewDecoder(zr).Decode(&zipped) != nil || len(zipped.Access.Rules) != 2 {
		t.Fatalf("compressed answer: %v %+v", err, zipped)
	}

	same := poll(&agentapi.AccessState{Version: a.Version, Have: a.Version})
	if !same.Same || len(same.Rules) != 0 || same.TrialS == 0 {
		t.Fatalf("%+v", same)
	}
	accessCall(t, s, "POST", "/api/access/rules/1/confirm", inIndia, map[string]any{}, 200)
	accessCall(t, s, "POST", "/api/access/rules/2/confirm", inIndia, map[string]any{}, 200)
	if b := poll(&agentapi.AccessState{Version: a.Version, Have: a.Version}); !b.Same || b.TrialS != 0 {
		t.Fatalf("confirming must not change the rules: %+v", b)
	}
	ruleState := func() string {
		return accessCall(t, s, "GET", "/api/access", inIndia, nil, 200)["rules"].([]any)[0].(map[string]any)["state"].(string)
	}
	if st := ruleState(); st != "applied" {
		t.Fatalf("state %s", st)
	}
	if err := s.db.Exec(context.Background(), `UPDATE access_hosts SET seen_at = ?`, time.Now().UTC().Add(-4*time.Minute).Format(tsLayout)); err != nil {
		t.Fatal(err)
	}
	if st := ruleState(); st != "error" {
		t.Fatalf("a rule of an agent gone quiet shows as %s", st)
	}
	s.live().Config["geoip_city_db"] = ""
	s.intel().checked = time.Time{}
	if b := poll(&agentapi.AccessState{Version: a.Version, Have: a.Version}); b != nil {
		t.Fatalf("a missing database must leave the agent alone: %+v", b)
	}
}

func TestAppendSpan(t *testing.T) {
	for _, c := range []struct {
		from, to string
		want     []string
	}{
		{"10.0.0.0", "10.0.0.255", []string{"10.0.0.0/24"}},
		{"10.0.0.1", "10.0.0.6", []string{"10.0.0.1/32", "10.0.0.2/31", "10.0.0.4/31", "10.0.0.6/32"}},
		{"0.0.0.0", "255.255.255.255", []string{"0.0.0.0/0"}},
		{"255.255.255.254", "255.255.255.255", []string{"255.255.255.254/31"}},
		{"2001:db8::", "2001:db9:ffff:ffff:ffff:ffff:ffff:ffff", []string{"2001:db8::/31"}},
		{"2001:db8:0:1::", "2001:db8:0:2:ffff:ffff:ffff:ffff", []string{"2001:db8:0:1::/64", "2001:db8:0:2::/64"}},
	} {
		var got []string
		for _, p := range appendSpan(nil, netip.MustParseAddr(c.from), netip.MustParseAddr(c.to)) {
			got = append(got, p.String())
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s to %s: %v, want %v", c.from, c.to, got, c.want)
		}
	}
}

func TestAccessPause(t *testing.T) {
	s := accessServer(t, nil)
	accessCall(t, s, "POST", "/api/access/rules", inIndia, visionaryRule("block", "GB"), 200)
	accessCall(t, s, "POST", "/api/access/rules/1/confirm", inIndia, map[string]any{}, 200)
	accessCall(t, s, "POST", "/api/access/rules", inIndia, map[string]any{"kind": "host", "host": "web-1", "mode": "block", "countries": []string{"GB"}}, 200)
	accessCall(t, s, "POST", "/api/access/rules", inIndia, visionaryRule("block", "DE"), 200)

	out := accessCall(t, s, "POST", "/api/access/pause", inIndia, map[string]any{}, 200)
	if out["paused"] != true || refusedBy(s, inUK) || refusedBy(s, inGermany) || s.hostAccess("web-1", "").Version != "none" {
		t.Fatalf("a paused rule still refuses: %v", out["rules"])
	}
	accessCall(t, s, "POST", "/api/access/rules", inIndia, visionaryRule("block", "DE"), 409)
	accessCall(t, s, "POST", "/api/access/rules/2/confirm", inIndia, map[string]any{}, 409)

	out = accessCall(t, s, "POST", "/api/access/resume", inUK, map[string]any{}, 400)
	if !strings.Contains(out["error"].(string), "lock you out") || refusedBy(s, inUK) {
		t.Fatalf("resuming locked the admin out: %v", out)
	}
	out = accessCall(t, s, "POST", "/api/access/resume", inIndia, map[string]any{}, 200)
	if out["paused"] != false || !refusedBy(s, inUK) || refusedBy(s, inGermany) || s.hostAccess("web-1", "").Version != "none" {
		t.Fatalf("only the kept rule should come back: %v", out["rules"])
	}
}

func TestAccessNeverBlocksTheWorld(t *testing.T) {
	const (
		sea   = `[{"type":"circle","lat":-40,"lon":-130,"km":900}]`
		world = `[{"type":"polygon","points":[[85,-179],[85,179],[-60,179],[-60,-179]]}]`
	)
	s := accessServer(t, nil)
	for _, rule := range []map[string]any{areaRule("visionary", "only", false, sea), areaRule("host", "only", false, sea), areaRule("visionary", "block", false, world), visionaryRule("block", "IN", "GB")} {
		out := accessCall(t, s, "POST", "/api/access/rules", "10.0.0.5", rule, 400)
		if e := out["error"].(string); !strings.Contains(e, "would block") {
			t.Errorf("%v: %s", rule, e)
		}
	}
	accessCall(t, s, "POST", "/api/access/rules", "10.0.0.5", areaRule("visionary", "block", false, sea), 200)
	accessCall(t, s, "POST", "/api/access/rules", "10.0.0.5", areaRule("visionary", "only", false, world), 200)
}

func TestAccessListsEachContainerOnce(t *testing.T) {
	s := accessServer(t, nil)
	ctx := context.Background()
	now := time.Now().UTC()
	if err := s.db.Exec(ctx, `INSERT INTO access_hosts (host, supported, ranges, seen_at) VALUES ('web-1', 1, 0, ?)`, nowTS()); err != nil {
		t.Fatal(err)
	}
	report := func(ago time.Duration, names ...string) {
		t.Helper()
		rep := &agentapi.Report{Host: "web-1"}
		for _, n := range names {
			rep.Containers = append(rep.Containers, agentapi.Container{ID: n, Name: n, State: "running"})
		}
		if err := s.saveAccessContainers(ctx, rep, now.Add(-ago).Format(tsLayout)); err != nil {
			t.Fatal(err)
		}
	}
	names := func() (out []string) {
		t.Helper()
		hosts, err := s.accessHosts(ctx)
		if err != nil || len(hosts) != 1 {
			t.Fatalf("%v %+v", err, hosts)
		}
		for _, c := range hosts[0].Containers {
			out = append(out, c.Name)
		}
		return out
	}
	for i := range 5 {
		report(time.Duration(10-i)*time.Minute, "api", "db", "db")
	}
	if got := names(); !slices.Equal(got, []string{"api", "db"}) {
		t.Fatalf("%v", got)
	}
	report(time.Minute, "api", "cache")
	report(0)
	if got := names(); !slices.Equal(got, []string{"api", "cache"}) {
		t.Fatalf("a removed container should go, and an empty report change nothing: %v", got)
	}
	res, err := s.db.Query(ctx, `SELECT COUNT(*) FROM access_containers`)
	if err != nil || toInt(res.Rows[0][0]) != 2 {
		t.Fatalf("%v %v", err, res)
	}
}

// vagueDB places Delhi and Lahore exactly, and the rest only by country
func vagueDB(t *testing.T) string {
	t.Helper()
	w, err := mmdbwriter.New(mmdbwriter.Options{IPVersion: 6, IncludeReservedNetworks: true, DatabaseType: "GeoLite2-City"})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []struct {
		cidr, code string
		lat, lon   float64
		km         uint16
	}{
		{"198.51.100.0/25", "IN", 28.6, 77.2, 20},
		{"198.51.100.128/25", "IN", 22, 79, 1000},
		{"2001:db8::/32", "IN", 22, 79, 1000},
		{"203.0.113.0/25", "PK", 31.5, 74.3, 20},
		{"203.0.113.128/25", "PK", 30, 70, 1000},
	} {
		_, cidr, _ := net.ParseCIDR(n.cidr)
		if err := w.Insert(cidr, mmdbtype.Map{
			"country":  mmdbtype.Map{"iso_code": mmdbtype.String(n.code)},
			"location": mmdbtype.Map{"latitude": mmdbtype.Float64(n.lat), "longitude": mmdbtype.Float64(n.lon), "accuracy_radius": mmdbtype.Uint16(n.km)},
		}); err != nil {
			t.Fatal(err)
		}
	}
	p := filepath.Join(t.TempDir(), "vague.mmdb")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := w.WriteTo(f); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAccessAreaWithVaguelyPlacedAddresses(t *testing.T) {
	const (
		delhi = `[{"type":"circle","lat":28.6,"lon":77.2,"km":100}]`

		exactIndia, vagueIndia, vagueIndia6 = "198.51.100.7", "198.51.100.200", "2001:db8::1"
		exactPakistan, vaguePakistan        = "203.0.113.9", "203.0.113.200"
	)
	s := accessServer(t, map[string]string{"geoip_city_db": vagueDB(t)})
	check := func(mode string, refused ...string) {
		t.Helper()
		for _, kind := range []string{"visionary", "host"} {
			accessCall(t, s, "POST", "/api/access/rules", "10.0.0.5", areaRule(kind, mode, false, delhi), 200)
		}
		var host *agentapi.Access
		for range 100 {
			if host = s.hostAccess("web-1", ""); host != nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if host == nil || len(host.Rules) != 1 {
			t.Fatalf("%s: the machine got %+v", mode, host)
		}
		for _, ip := range []string{exactIndia, vagueIndia, vagueIndia6, exactPakistan, vaguePakistan} {
			want := slices.Contains(refused, ip)
			if got := refusedBy(s, ip); got != want {
				t.Errorf("%s: Visionary refuses %s: %v, want %v", mode, ip, got, want)
			}
			in := slices.ContainsFunc(host.Rules[0].Ranges, func(p string) bool { return netip.MustParsePrefix(p).Contains(netip.MustParseAddr(ip)) })
			if got := in != host.Rules[0].Only; got != want {
				t.Errorf("%s: the machine refuses %s: %v, want %v", mode, ip, got, want)
			}
			body := map[string]any{"ip": ip, "mode": mode, "areas": json.RawMessage(delhi)}
			if got := accessCall(t, s, "POST", "/api/access/check", "10.0.0.5", body, 200)["refused"]; got != want {
				t.Errorf("%s: Try an address refuses %s: %v, want %v", mode, ip, got, want)
			}
		}
	}
	check("only", exactPakistan, vaguePakistan)
	check("block", exactIndia)
}
