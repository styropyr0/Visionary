package analytics

import (
	"context"
	"testing"
)

func addSecurityRule(t *testing.T, s *Server, id int64, kind, template string) {
	t.Helper()
	now := nowTS()
	if err := s.db.Exec(context.Background(),
		`INSERT INTO security_rules (id, name, kind, enabled, template, spec, created_at, updated_at) VALUES (?, 'x', ?, 1, ?, '{}', ?, ?)`,
		id, kind, template, now, now); err != nil {
		t.Fatal(err)
	}
}

func TestResolveOWASP(t *testing.T) {
	s := securityTestServer(t, nil)
	addSecurityRule(t, s, 1, "rule:1", "sql_injection")

	got, err := s.resolveOWASP(context.Background(), []string{"rule:1", "credential_stuffing", "ssh_bruteforce", "not_a_real_kind"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("want 2 entries, got %d: %+v", len(got), got)
	}
	if tag := got["rule:1"]; tag.OWASP != "API8" || tag.CWE != "CWE-89" {
		t.Errorf("rule:1 = %+v, want API8/CWE-89", tag)
	}
	if tag := got["credential_stuffing"]; tag.OWASP != "API2" || tag.CWE != "CWE-307" {
		t.Errorf("credential_stuffing = %+v, want API2/CWE-307", tag)
	}
	if _, ok := got["ssh_bruteforce"]; ok {
		t.Error("ssh_bruteforce should be absent (host-agent finding, not an API one)")
	}
	if _, ok := got["not_a_real_kind"]; ok {
		t.Error("not_a_real_kind should be absent")
	}
	if _, ok := got["portal_bruteforce"]; ok {
		t.Error("portal_bruteforce should be absent (Visionary's own portal, not the customer's API)")
	}
	if _, ok := got["portal_account_targeted"]; ok {
		t.Error("portal_account_targeted should be absent")
	}
}

func TestResolveOWASPEmptyInput(t *testing.T) {
	s := securityTestServer(t, nil)
	got, err := s.resolveOWASP(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("want empty result, got %+v", got)
	}
}

func TestResolveOWASPOnlyLiteralKinds(t *testing.T) {
	// No rule ids at all in the input: must not run a DB query with an
	// empty IN (), and must still resolve the literal kinds given.
	s := securityTestServer(t, nil)
	got, err := s.resolveOWASP(context.Background(), []string{"scanner", "ssh_bruteforce"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("want 1 entry, got %d: %+v", len(got), got)
	}
	if tag := got["scanner"]; tag.OWASP != "API9" || tag.CWE != "CWE-1059" {
		t.Errorf("scanner = %+v, want API9/CWE-1059", tag)
	}
}

func TestResolveOWASPOnlyRuleIDs(t *testing.T) {
	// No literal kinds at all in the input: still runs the rule-id query.
	s := securityTestServer(t, nil)
	addSecurityRule(t, s, 1, "rule:1", "sql_injection")
	got, err := s.resolveOWASP(context.Background(), []string{"rule:1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["rule:1"].OWASP != "API8" {
		t.Fatalf("got %+v", got)
	}
}

func TestResolveOWASPDuplicates(t *testing.T) {
	s := securityTestServer(t, nil)
	addSecurityRule(t, s, 1, "rule:1", "sql_injection")
	got, err := s.resolveOWASP(context.Background(), []string{"rule:1", "rule:1", "credential_stuffing", "credential_stuffing"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("want 2 entries (deduped), got %d: %+v", len(got), got)
	}
}

func TestResolveOWASPUnknownRuleID(t *testing.T) {
	// A rule id with no matching security_rules row must resolve to
	// nothing, not an error.
	s := securityTestServer(t, nil)
	got, err := s.resolveOWASP(context.Background(), []string{"rule:999"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("want empty result, got %+v", got)
	}
}

func TestResolveOWASPUnknownTemplate(t *testing.T) {
	// A rule whose template doesn't match any templateByID entry (e.g. a
	// custom, non-template rule) must resolve to nothing.
	s := securityTestServer(t, nil)
	addSecurityRule(t, s, 1, "rule_custom", "")
	got, err := s.resolveOWASP(context.Background(), []string{"rule:1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("want empty result, got %+v", got)
	}
}

func TestResolveOWASPUntaggedTemplate(t *testing.T) {
	// A rule whose template is real but untagged (OWASP == "", e.g. a
	// hosts/visionary/containers template) must resolve to nothing.
	s := securityTestServer(t, nil)
	tpl, ok := templateByID("admin_new_ip")
	if !ok || tpl.OWASP != "" {
		t.Fatalf("expected admin_new_ip template to exist and be untagged, got %+v ok=%v", tpl, ok)
	}
	addSecurityRule(t, s, 1, "rule:1", "admin_new_ip")
	got, err := s.resolveOWASP(context.Background(), []string{"rule:1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("want empty result, got %+v", got)
	}
}
