package analytics

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestQueryCatalogueLimit(t *testing.T) {
	s := securityTestServer(t, nil)
	at := time.Now().UTC().Add(-time.Minute).Format(tsLayout)
	for i := range 105 {
		if err := s.db.Exec(context.Background(), `INSERT INTO spans (created_at, instance, kind, name, target, detail, duration_ms, status) VALUES (?, 'i', 'db', 'SELECT t', 'postgres', ?, ?, 'ok')`,
			at, fmt.Sprintf("SELECT * FROM t%d", i), i+1); err != nil {
			t.Fatal(err)
		}
	}
	d := getLocations(t, s, "/api/insights/queries", 200)
	if n := len(d["rows"].([]any)); n != 100 || d["truncated"] != true {
		t.Fatalf("first page: %d rows, truncated %v", n, d["truncated"])
	}
	d = getLocations(t, s, "/api/insights/queries?limit=200", 200)
	if n := len(d["rows"].([]any)); n != 105 || d["truncated"] != false {
		t.Fatalf("with limit=200: %d rows, truncated %v", n, d["truncated"])
	}
}
