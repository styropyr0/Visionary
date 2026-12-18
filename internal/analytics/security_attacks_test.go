package analytics

import (
	"context"
	"testing"
	"time"
)

// addAttackEvent is one security_events row for the attacks endpoint: ip and
// target set directly (no host/actor noise needed for these tests).
func addAttackEvent(t *testing.T, s *Server, at time.Time, kind, ip, target string) {
	t.Helper()
	if err := s.db.Exec(context.Background(), `INSERT INTO security_events (created_at, source, kind, severity, ip, target, count) VALUES (?, 'api', ?, 'warning', ?, ?, 1)`,
		at.UTC().Format(tsLayout), kind, nullable(ip), nullable(target)); err != nil {
		t.Fatal(err)
	}
}

func TestHandleAttacksNoGeoDB(t *testing.T) {
	s := securityTestServer(t, nil)
	addAttackEvent(t, s, time.Now().Add(-time.Minute), "credential_stuffing", "198.51.100.10", "198.51.100.10")
	if d := getLocations(t, s, "/api/security/attacks", 200); d["enabled"] != false {
		t.Fatalf("%v", d)
	}
}

func TestHandleAttacksSankeyAndCities(t *testing.T) {
	s := securityTestServer(t, map[string]string{"geoip_city_db": locationsDB(t)})
	t.Cleanup(func() { closeIntel(s.intel()) })
	now := time.Now().UTC().Add(-time.Hour)

	// Route recovery (target == ip) with a matching api_logs row: the
	// recovered route must come from api_logs, not the IP.
	addAttackEvent(t, s, now, "credential_stuffing", "198.51.100.10", "198.51.100.10")
	addLocated(t, s, now, "shop", "198.51.100.10", 401, 50)

	// Route recovery with no matching api_logs row at all: falls back to
	// the "Other" target node.
	addAttackEvent(t, s, now, "credential_stuffing", "198.51.100.11", "198.51.100.11")

	// A kind with no OWASP tag (host-agent finding): must contribute no
	// Sankey or city entry, not a blank/"Other" OWASP node.
	addAttackEvent(t, s, now, "ssh_bruteforce", "198.51.100.12", "198.51.100.12")

	d := getLocations(t, s, "/api/security/attacks", 200)
	if d["enabled"] != true || d["source"] != "GeoLite2-City" {
		t.Fatalf("summary: %v", d)
	}

	sankey := d["sankey"].([]any)
	if len(sankey) != 2 {
		t.Fatalf("want 2 sankey rows, got %d: %v", len(sankey), sankey)
	}
	var sawRecovered, sawOther bool
	for _, raw := range sankey {
		row := raw.(map[string]any)
		if row["source_country"] != "IN" || row["owasp"] != "API2" {
			t.Fatalf("unexpected sankey row: %v", row)
		}
		switch row["target_route"] {
		case "/items/{id}":
			sawRecovered = true
			if row["count"] != 1.0 {
				t.Fatalf("recovered row count: %v", row)
			}
		case "Other":
			sawOther = true
			if row["count"] != 1.0 {
				t.Fatalf("other row count: %v", row)
			}
		default:
			t.Fatalf("unexpected target_route: %v", row)
		}
	}
	if !sawRecovered || !sawOther {
		t.Fatalf("missing expected rows: %v", sankey)
	}

	cities := d["cities"].([]any)
	if len(cities) != 1 {
		t.Fatalf("want 1 city (ssh_bruteforce dropped), got %d: %v", len(cities), cities)
	}
	city := cities[0].(map[string]any)
	if city["city"] != "Mumbai" || city["country"] != "IN" || city["requests"] != 2.0 || city["ips"] != 2.0 {
		t.Fatalf("city: %v", city)
	}
}

func TestHandleAttacksOWASPFilter(t *testing.T) {
	s := securityTestServer(t, map[string]string{"geoip_city_db": locationsDB(t)})
	t.Cleanup(func() { closeIntel(s.intel()) })
	now := time.Now().UTC().Add(-time.Hour)

	addAttackEvent(t, s, now, "credential_stuffing", "198.51.100.20", "198.51.100.20") // API2
	addAttackEvent(t, s, now, "scanner", "198.51.100.21", "198.51.100.21")             // API9

	d := getLocations(t, s, "/api/security/attacks?owasp=API2", 200)
	sankey := d["sankey"].([]any)
	if len(sankey) != 1 {
		t.Fatalf("want 1 matching row, got %d: %v", len(sankey), sankey)
	}
	if row := sankey[0].(map[string]any); row["owasp"] != "API2" {
		t.Fatalf("filtered row: %v", row)
	}
	cities := d["cities"].([]any)
	if len(cities) != 1 {
		t.Fatalf("want cities limited to the matching owasp's ip, got %d: %v", len(cities), cities)
	}

	// A filter value matching neither fixture event must still succeed,
	// with empty lists rather than an error.
	d = getLocations(t, s, "/api/security/attacks?owasp=API10", 200)
	if sankey := d["sankey"].([]any); len(sankey) != 0 {
		t.Fatalf("want no rows for an unmatched filter, got %v", sankey)
	}
	if cities := d["cities"].([]any); len(cities) != 0 {
		t.Fatalf("want no cities for an unmatched filter, got %v", cities)
	}
}
