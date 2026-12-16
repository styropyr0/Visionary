package analytics

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maxmind/mmdbwriter"
	"github.com/maxmind/mmdbwriter/mmdbtype"
)

func locationsDB(t *testing.T) string {
	t.Helper()
	w, err := mmdbwriter.New(mmdbwriter.Options{IPVersion: 6, IncludeReservedNetworks: true, DatabaseType: "GeoLite2-City", Languages: []string{"en"}, Description: map[string]string{"en": "test"}})
	if err != nil {
		t.Fatal(err)
	}
	put := func(cidr, code, country, city string, lat, lon float64) {
		_, n, _ := net.ParseCIDR(cidr)
		names := func(s string) mmdbtype.Map { return mmdbtype.Map{"en": mmdbtype.String(s)} }
		rec := mmdbtype.Map{"country": mmdbtype.Map{"iso_code": mmdbtype.String(code), "names": names(country)}}
		if city != "" {
			rec["city"] = mmdbtype.Map{"names": names(city)}
			rec["location"] = mmdbtype.Map{"latitude": mmdbtype.Float64(lat), "longitude": mmdbtype.Float64(lon)}
		}
		if err := w.Insert(n, rec); err != nil {
			t.Fatal(err)
		}
	}
	put("198.51.100.0/25", "IN", "India", "Mumbai", 19.07, 72.87)
	put("198.51.100.128/25", "IN", "India", "Kochi", 9.93, 76.26)
	put("203.0.113.0/24", "GB", "United Kingdom", "", 0, 0)
	put("2001:db8::/32", "DE", "Germany", "Berlin", 52.52, 13.4)
	p := filepath.Join(t.TempDir(), "city.mmdb")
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

func getLocations(t *testing.T, s *Server, path string, status int) map[string]any {
	t.Helper()
	s.signinP.Store(&signin{cfg: openConfig, roles: &roleMapping{}, open: openDisabled, key: openDisabled})
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	if w.Code != status {
		t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
	}
	out := map[string]any{}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func addLocated(t *testing.T, s *Server, at time.Time, service, ip string, status int, ms float64) {
	t.Helper()
	if err := s.db.Exec(context.Background(), `INSERT INTO api_logs (request_id, created_at, method, path, route, status, duration_ms, ip, service, trace_id)
VALUES (?, ?, 'GET', '/items/1', '/items/{id}', ?, ?, ?, ?, '4bf92f3577b34da6a3ce929d0e0e4736')`,
		fmt.Sprintf("%s-%s-%v", ip, service, ms), at.UTC().Format(tsLayout), status, ms, nullable(ip), service); err != nil {
		t.Fatal(err)
	}
}

func TestLocations(t *testing.T) {
	s := securityTestServer(t, map[string]string{"geoip_city_db": locationsDB(t)})
	t.Cleanup(func() { closeIntel(s.intel()) })
	now := time.Now().UTC().Add(-time.Hour)
	addLocated(t, s, now, "shop", "198.51.100.7", 200, 100)
	addLocated(t, s, now, "shop", "198.51.100.200", 500, 300)
	addLocated(t, s, now, "shop", "203.0.113.9", 200, 20)
	addLocated(t, s, now, "auth", "2001:db8::1", 200, 40)
	addLocated(t, s, now, "shop", "10.0.0.4", 200, 1)
	addLocated(t, s, now, "shop", "", 200, 2)
	addLocated(t, s, now, "shop", "8.8.8.8", 200, 3)
	addLocated(t, s, now, "shop", "x' OR '1'='1", 200, 4)
	addLocated(t, s, now.Add(-24*time.Hour), "shop", "198.51.100.7", 200, 50)

	d := getLocations(t, s, "/api/locations", 200)
	if d["enabled"] != true || d["located"] != 4.0 || d["covered"] != 8.0 || d["cut"] != false || d["source"] != "GeoLite2-City" {
		t.Fatalf("summary: %v", d)
	}
	if u := d["unknown"].(map[string]any); u["private"] != 1.0 || u["none"] != 2.0 || u["unlisted"] != 1.0 {
		t.Fatalf("unknown: %v", u)
	}
	if d["total"].(map[string]any)["requests"] != 8.0 || d["previous"].(map[string]any)["requests"] != 1.0 {
		t.Fatalf("totals: %v %v", d["total"], d["previous"])
	}
	countries := d["countries"].([]any)
	in := countries[0].(map[string]any)
	if len(countries) != 3 || in["code"] != "IN" || in["name"] != "India" || in["requests"] != 2.0 || in["avg_ms"] != 200.0 || in["error_rate"] != 50.0 || in["cities"] != 2.0 || in["p95_ms"] != 300.0 {
		t.Fatalf("countries: %v", countries)
	}
	// the country known without a place has no point to draw
	if cities := d["cities"].([]any); len(cities) != 3 {
		t.Fatalf("cities: %v", cities)
	}
	if d := getLocations(t, s, "/api/locations?service=auth", 200); len(d["countries"].([]any)) != 1 || len(d["services"].([]any)) != 2 {
		t.Fatalf("service filter: %v", d)
	}

	c := getLocations(t, s, "/api/locations/in", 200)
	if c["name"] != "India" || c["ips"] != 2.0 || c["ips_covered"] != 2.0 || len(c["addresses"].([]any)) != 2 || len(c["cities"].([]any)) != 2 {
		t.Fatalf("country: %v", c)
	}
	if st := c["statuses"].(map[string]any); st["2xx"] != 1.0 || st["5xx"] != 1.0 {
		t.Fatalf("statuses: %v", st)
	}
	var charted float64
	for _, p := range c["series"].(map[string]any)["rows"].([]any) {
		charted += p.([]any)[1].(float64)
	}
	if charted != 2 {
		t.Fatalf("series holds %v requests", charted)
	}
	if rows := c["routes"].(map[string]any)["rows"].([]any); len(rows) != 1 || rows[0].([]any)[2] != 2.0 {
		t.Fatalf("routes: %v", rows)
	}
	if c := getLocations(t, s, "/api/locations/FR", 200); c["ips"] != 0.0 {
		t.Fatalf("a country with no traffic: %v", c)
	}
	getLocations(t, s, "/api/locations/india", 400)
}

func TestLocationsWithoutDatabase(t *testing.T) {
	s := securityTestServer(t, nil)
	addLocated(t, s, time.Now().Add(-time.Minute), "shop", "198.51.100.7", 200, 10)
	if d := getLocations(t, s, "/api/locations", 200); d["enabled"] != false {
		t.Fatalf("%v", d)
	}
	getLocations(t, s, "/api/locations/IN", 409)
	if o := getLocations(t, s, "/api/logs/1", 200)["origin"].(map[string]any); o["enabled"] != false || o["kind"] != "public" {
		t.Fatalf("origin: %v", o)
	}
}

func TestRequestAndTraceOrigin(t *testing.T) {
	s := securityTestServer(t, map[string]string{"geoip_city_db": locationsDB(t)})
	t.Cleanup(func() { closeIntel(s.intel()) })
	at := time.Now().Add(-time.Minute)
	addLocated(t, s, at, "shop", "198.51.100.7", 200, 10)
	addLocated(t, s, at.Add(time.Millisecond), "stock", "10.0.0.4", 200, 5)
	places := getLocations(t, s, "/api/logs", 200)["places"].(map[string]any)
	if places["198.51.100.7"].(map[string]any)["place"] != "Mumbai, India" || places["10.0.0.4"].(map[string]any)["kind"] != "private" {
		t.Fatalf("places: %v", places)
	}
	if o := getLocations(t, s, "/api/logs/1", 200)["origin"].(map[string]any); o["place"] != "Mumbai, India" {
		t.Fatalf("request: %v", o)
	}
	if o := getLocations(t, s, "/api/traces/4bf92f3577b34da6a3ce929d0e0e4736", 200)["origin"].(map[string]any); o["ip"] != "198.51.100.7" || o["city"] != "Mumbai" {
		t.Fatalf("trace: %v", o)
	}
}

func TestLocationsStayInWorkspace(t *testing.T) {
	s := securityTestServer(t, map[string]string{"geoip_city_db": locationsDB(t)})
	t.Cleanup(func() { closeIntel(s.intel()) })
	at := time.Now().Add(-time.Minute)
	addLocated(t, s, at, "shop", "198.51.100.7", 200, 10)
	addLocated(t, s, at, "auth", "2001:db8::1", 200, 40)
	get := func(path string, h http.HandlerFunc, country string) string {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.SetPathValue("country", country)
		w := httptest.NewRecorder()
		h(w, r.WithContext(withScope(r.Context(), &wsScope{patterns: []string{"auth"}, d: s.q.d})))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	if body := get("/api/locations", s.handleLocations, ""); !strings.Contains(body, "Berlin") || strings.Contains(body, "India") || strings.Contains(body, "shop") {
		t.Fatalf("scoped: %s", body)
	}
	if body := get("/api/locations/IN", s.handleLocationCountry, "IN"); strings.Contains(body, "198.51.100.7") {
		t.Fatalf("scoped country: %s", body)
	}
}
