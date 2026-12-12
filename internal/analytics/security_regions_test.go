package analytics

import (
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxmind/mmdbwriter"
	"github.com/maxmind/mmdbwriter/mmdbtype"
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

func TestRegionGuard(t *testing.T) {
	s := securityTestServer(t, map[string]string{"geoip_city_db": regionsDB(t), "portal_regions": indiaBox, "portal_allow_ips": "203.0.113.50"})
	t.Cleanup(func() { closeIntel(s.intel()) })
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
		{"/v1/traces", "203.0.113.9:1", false},    // ingest stays open
	} {
		method := "GET"
		if c.path == "/v1/traces" {
			method = "POST"
		}
		r := httptest.NewRequest(method, c.path, strings.NewReader("{}"))
		r.RemoteAddr = c.ip
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if blocked := w.Code == http.StatusForbidden; blocked != c.blocked {
			t.Errorf("%s from %s: %d %s", c.path, c.ip, w.Code, w.Body)
		}
	}
	// A spoofed forwarded header is ignored unless the proxy is trusted.
	r := httptest.NewRequest("GET", "/api/session", nil)
	r.RemoteAddr, r.Header = "203.0.113.9:1", http.Header{"X-Forwarded-For": {"198.51.100.7"}}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("X-Forwarded-For must not move an address into a region: %d", w.Code)
	}
}

func TestRegionsWithoutDatabaseLetEveryoneIn(t *testing.T) {
	s := securityTestServer(t, map[string]string{"portal_regions": indiaBox})
	if v := s.regionCheck(netip.MustParseAddr("203.0.113.9"), s.regionShapes()); !v.Allowed {
		t.Fatalf("no database means no judgement: %+v", v)
	}
}

func TestRegionLockout(t *testing.T) {
	s := securityTestServer(t, map[string]string{"geoip_city_db": regionsDB(t)})
	t.Cleanup(func() { closeIntel(s.intel()) })
	shapes, _ := parseRegions(indiaBox)
	from := func(ip string) *http.Request {
		r := httptest.NewRequest("PUT", "/api/settings/config", nil)
		r.RemoteAddr = ip + ":1"
		return r
	}
	if err := s.checkRegionLockout(from("203.0.113.9"), shapes, ""); err == nil || !strings.Contains(err.Error(), "locked out") {
		t.Fatalf("saving regions that exclude the admin must be refused: %v", err)
	}
	if err := s.checkRegionLockout(from("198.51.100.7"), shapes, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.checkRegionLockout(from("203.0.113.9"), shapes, "203.0.113.0/24"); err != nil {
		t.Fatalf("an allowed address can't be locked out: %v", err)
	}
	s2 := securityTestServer(t, nil)
	if err := s2.checkRegionLockout(from("198.51.100.7"), shapes, ""); err == nil {
		t.Fatal("regions need a location database")
	}
}
