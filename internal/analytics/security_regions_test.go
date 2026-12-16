package analytics

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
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

// regionsDB places 198.51.100.0/24 in Mumbai, 203.0.113.0/24 in London, and
// 192.0.2.0/24 only by country (a vague point in the middle of India).
func regionsDB(t *testing.T) string {
	t.Helper()
	w, err := mmdbwriter.New(mmdbwriter.Options{IPVersion: 4, IncludeReservedNetworks: true, DatabaseType: "GeoLite2-City", Languages: []string{"en"}, Description: map[string]string{"en": "test"}})
	if err != nil {
		t.Fatal(err)
	}
	put := func(cidr string, lat, lon float64, acc uint16) {
		_, n, _ := net.ParseCIDR(cidr)
		rec := mmdbtype.Map{
			"country":  mmdbtype.Map{"iso_code": mmdbtype.String("XX"), "names": mmdbtype.Map{"en": mmdbtype.String("Testland")}},
			"location": mmdbtype.Map{"latitude": mmdbtype.Float64(lat), "longitude": mmdbtype.Float64(lon), "accuracy_radius": mmdbtype.Uint16(acc)},
		}
		if err := w.Insert(n, rec); err != nil {
			t.Fatal(err)
		}
	}
	put("198.51.100.0/24", 19.07, 72.87, 20)
	put("203.0.113.0/24", 51.5, -0.12, 20)
	put("192.0.2.0/24", 21, 78, 1000)
	p := filepath.Join(t.TempDir(), "city.mmdb")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteTo(f); err != nil {
		t.Fatal(err)
	}
	f.Close()
	return p
}

const indiaBox = `[{"type":"polygon","name":"India","points":[[6,68],[6,98],[36,98],[36,68]]}]`

func TestRegionShapes(t *testing.T) {
	c := regionShape{Type: "circle", Lat: 51.5, Lon: -0.12, Km: 100}
	if !c.contains(51.9, -0.1) || c.contains(48.85, 2.35) {
		t.Fatal("circle")
	}
	shapes, err := parseRegions(indiaBox)
	if err != nil {
		t.Fatal(err)
	}
	if !shapes[0].contains(19, 73) || shapes[0].contains(51.5, -0.12) {
		t.Fatal("polygon")
	}
	for _, bad := range []string{`[{"type":"polygon","points":[[0,0],[1,1]]}]`, `[{"type":"circle","lat":95,"lon":0,"km":10}]`, `[{"type":"circle","lat":1,"lon":1,"km":0}]`, `[{"type":"star"}]`, `{}`} {
		if _, err := parseRegions(bad); err == nil {
			t.Errorf("%s should be refused", bad)
		}
	}
}

func areaRule(kind, mode string, open bool, shapes string) map[string]any {
	return map[string]any{"kind": kind, "host": "web-1", "mode": mode, "areas": json.RawMessage(shapes), "open": open}
}

func TestMovedRegions(t *testing.T) {
	s := securityTestServer(t, nil)
	ctx := context.Background()
	if err := s.writeSettings(ctx, map[string]string{settingConfig + "geoip_city_db": regionsDB(t), settingConfig + "portal_regions": indiaBox, settingConfig + "portal_allow_ips": "203.0.113.50"}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.refreshLive(ctx); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { closeIntel(s.intel()) })
	if len(s.accessRules()) != 1 || s.conf("portal_allow_ips") != "" || s.conf("access_allow_ips") != "203.0.113.50" {
		t.Fatalf("%+v %q %q", s.accessRules(), s.conf("portal_allow_ips"), s.conf("access_allow_ips"))
	}
	stored, err := s.readSettings(ctx)
	if err != nil || stored[settingConfig+"portal_regions"][0] != indiaBox {
		t.Fatalf("older replicas still need the stored regions: %v", err)
	}
	h := s.Handler()
	for _, c := range []struct {
		path, ip string
		blocked  bool
	}{
		{"/api/session", "198.51.100.7:1", false}, // Mumbai, inside
		{"/api/session", "203.0.113.9:1", true},   // London, outside
		{"/api/session", "203.0.113.50:1", false}, // London but on the allow list
		{"/api/session", "192.0.2.5:1", true},     // country-level guess: too vague to trust
		{"/api/session", "8.8.8.8:1", true},       // not in the database
		{"/api/session", "127.0.0.1:1", false},    // the server itself
		{"/api/session", "10.1.2.3:1", false},     // private
		{"/api/healthz", "203.0.113.9:1", false},  // always open
		{"/status.json", "203.0.113.9:1", false},
		{"/v1/traces", "203.0.113.9:1", false}, // ingest stays open
	} {
		method := "GET"
		if c.path == "/v1/traces" {
			method = "POST"
		}
		r := httptest.NewRequest(method, c.path, strings.NewReader("{}"))
		r.RemoteAddr = c.ip
		if w, blocked := hungUp(h, r); blocked != c.blocked {
			t.Errorf("%s from %s: %d %s", c.path, c.ip, w.Code, w.Body)
		}
	}
	// A spoofed forwarded header is ignored unless the proxy is trusted.
	r := httptest.NewRequest("GET", "/api/session", nil)
	r.RemoteAddr, r.Header = "203.0.113.9:1", http.Header{"X-Forwarded-For": {"198.51.100.7"}}
	if w, blocked := hungUp(h, r); !blocked {
		t.Fatalf("X-Forwarded-For must not move an address into a region: %d", w.Code)
	}
	if err := s.db.Exec(ctx, `DELETE FROM access_rules`); err != nil {
		t.Fatal(err)
	}
	_ = s.refreshLive(ctx)
	_ = s.loadAccess(ctx)
	if len(s.accessRules()) != 0 {
		t.Fatal("a removed rule came back from the old setting")
	}
}

func TestDrawnAreas(t *testing.T) {
	const mumbai = `[{"type":"circle","name":"Mumbai","lat":19,"lon":73,"km":200}]`
	s := accessServer(t, nil)
	out := accessCall(t, s, "POST", "/api/access/rules", inIndia, areaRule("visionary", "block", false, mumbai), 400)
	if !strings.Contains(out["error"].(string), "lock you out") {
		t.Fatalf("%v", out)
	}
	accessCall(t, s, "POST", "/api/access/rules", inUK, areaRule("visionary", "only", false, mumbai), 400)
	both := areaRule("visionary", "only", false, mumbai)
	both["countries"] = []string{"IN"}
	accessCall(t, s, "POST", "/api/access/rules", inIndia, both, 400)
	accessCall(t, s, "POST", "/api/access/rules", inIndia, areaRule("visionary", "only", false, `[{"type":"star"}]`), 400)
	if len(s.accessRules()) != 0 {
		t.Fatal("a refused rule was saved")
	}

	accessCall(t, s, "POST", "/api/access/rules", inIndia, areaRule("visionary", "only", true, mumbai), 200)
	const kochi = "198.51.100.200"
	if refusedBy(s, inIndia) || !refusedBy(s, kochi) || !refusedBy(s, inUK) || !refusedBy(s, inGermany) {
		t.Fatal("only Mumbai should get in")
	}
	accessCall(t, s, "POST", "/api/access/rules/1/confirm", inIndia, map[string]any{}, 200)
	endTrials(t, s)
	if r := s.accessRules()[0]; !r.Confirmed.Open || len(r.Confirmed.Areas) != 1 || !refusedBy(s, kochi) {
		t.Fatalf("the kept rule lost something: %+v", r)
	}
	check := accessCall(t, s, "POST", "/api/access/check", inIndia, map[string]any{"ip": kochi, "mode": "only", "areas": json.RawMessage(mumbai)}, 200)
	if check["refused"] != true || !strings.Contains(check["place"].(string), "Kochi") {
		t.Fatalf("%v", check)
	}

	accessCall(t, s, "POST", "/api/access/rules", inIndia, visionaryRule("block", "GB"), 200)
	if refusedBy(s, kochi) || !refusedBy(s, inUK) {
		t.Fatal("countries should replace the area")
	}
	accessCall(t, s, "POST", "/api/access/rules/1/undo", inIndia, map[string]any{}, 200)
	if !refusedBy(s, kochi) {
		t.Fatal("undo should bring the area back")
	}

	accessCall(t, s, "POST", "/api/access/rules", inIndia, areaRule("host", "only", true, mumbai), 200)
	var a *agentapi.Access
	for range 100 {
		if a = s.hostAccess("web-1", ""); a != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if a == nil || len(a.Rules) != 1 || !a.Rules[0].Only || !slices.Equal(a.Rules[0].Ranges, []string{"198.51.100.0/25"}) {
		t.Fatalf("%+v", a)
	}
	if b := s.hostAccess("web-1", a.Version); !b.Same {
		t.Fatal("the version should not change by itself")
	}
}

func TestVaguePlacesAreNotInAnArea(t *testing.T) {
	shapes, _ := parseRegions(indiaBox)
	vague := geoInfo{HasLoc: true, Lat: 21, Lon: 78, Accuracy: 1000}
	if (accessSpec{Mode: "block", Areas: shapes}).refuses(vague) {
		t.Error("a vague place must not be blocked")
	}
	if !(accessSpec{Mode: "only", Areas: shapes}).refuses(vague) {
		t.Error("a vague place must not be let in")
	}
}
