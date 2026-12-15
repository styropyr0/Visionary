package analytics

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

// An overspent budget goes below zero, says since when it counts, and
// follows a change of the Apdex threshold at once.
func TestSLOStatus(t *testing.T) {
	s := openTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	first := now.Add(-48 * time.Hour).Format(tsLayout)
	for i := 0; i < 100; i++ {
		status, ms := 200, 20
		if i < 2 {
			status = 500
		} else if i < 4 {
			ms = 900
		}
		if _, err := s.db.Query(ctx, `INSERT INTO api_logs (request_id, created_at, method, path, route, status, duration_ms) VALUES (?, ?, 'GET', '/a', '/a', ?, ?)`, fmt.Sprint("slo-", i), first, status, ms); err != nil {
			t.Fatal(err)
		}
	}
	r := alertRule{Kind: "slo", Spec: ruleSpec{Metric: "slo", Target: 99}}
	st, err := s.sloStatus(ctx, r, now)
	if err != nil {
		t.Fatal(err)
	}
	if st.Total30d != 100 || st.Bad30d != 4 || st.Since != first || st.BudgetRemaining == nil || math.Abs(*st.BudgetRemaining+3) > 1e-9 {
		t.Fatalf("status: %+v", st)
	}
	obs, err := s.observeSLO(ctx, r, now)
	if err != nil || !strings.Contains(obs[0].Message, "used up (400% used)") {
		t.Fatalf("message: %+v %v", obs, err)
	}
	l := *s.live()
	l.Apdex.DefaultMs = 1000
	s.liveSet.p.Store(&l)
	if st, err = s.sloStatus(ctx, r, now); err != nil || st.Bad30d != 2 {
		t.Fatalf("after threshold change: %+v %v", st, err)
	}
}
