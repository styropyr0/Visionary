package analytics

import (
	"context"
	"strconv"
	"strings"
)

// owaspTag is an OWASP API Top 10 category plus the CWE it maps to.
type owaspTag = struct{ OWASP, CWE string }

// hardcodedKindTags tags the ~20 hardcoded-detector kinds that write
// security_events rows directly, with no rule template behind them. A kind
// not listed here is not an API finding (host-agent, Visionary-audit, or
// Visionary's own sign-in portal) or isn't recognized at all.
var hardcodedKindTags = map[string]owaspTag{
	"credential_stuffing":      {"API2", "CWE-307"},
	"auth_bruteforce":          {"API2", "CWE-307"},
	"auth_bruteforce_slow":     {"API2", "CWE-307"},
	"distributed_login_attack": {"API2", "CWE-307"},
	"scanner":                  {"API9", "CWE-1059"},
	"account_targeted":         {"API2", "CWE-287"},
	"account_targeted_slow":    {"API2", "CWE-287"},
	"rate_abuse":               {"API4", "CWE-770"},
	"forbidden_spike":          {"API5", "CWE-285"},
	"login_as_other":           {"API1", "CWE-639"},
	"rate_limited":             {"API4", "CWE-770"},
	"idor_probe":               {"API1", "CWE-639"},
	"enumeration":              {"API1", "CWE-639"},
	"injection_attempt":        {"API8", "CWE-89"},
	"route_rate_limit":         {"API4", "CWE-770"},
	"otp_abuse":                {"API2", "CWE-307"},
	"new_login_location":       {"API2", "CWE-287"},
	"new_login_device":         {"API2", "CWE-287"},
	"impossible_travel":        {"API2", "CWE-287"},
	"listed_ip_login":          {"API2", "CWE-287"},
	"session_spread":           {"API2", "CWE-287"},
	"risky_account_change":     {"API5", "CWE-285"},
}

// resolveOWASP tags security_events kinds with an OWASP API Top 10 category
// and CWE, at query time, independent of whatever a finding's detail JSON
// happens to hold. A "rule:<id>" kind is resolved by joining to
// security_rules and its template; any other kind is resolved directly
// against hardcodedKindTags. The result has one entry per input kind that
// resolves to a non-empty tag; a kind that doesn't resolve (an untagged
// template, a deleted rule, hosts/visionary/containers findings, or
// anything unrecognized) is simply absent, never present with a blank tag.
func (s *Server) resolveOWASP(ctx context.Context, kinds []string) (map[string]owaspTag, error) {
	out := map[string]owaspTag{}
	ids := map[int64]bool{}
	for _, k := range kinds {
		if rest, ok := strings.CutPrefix(k, "rule:"); ok {
			if id, err := strconv.ParseInt(rest, 10, 64); err == nil {
				ids[id] = true
				continue
			}
		}
		if tag, ok := hardcodedKindTags[k]; ok {
			out[k] = tag
		}
	}
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(ids))
	for id := range ids {
		args = append(args, id)
	}
	res, err := s.db.Query(ctx, `SELECT id, template FROM security_rules WHERE id IN (`+placeholders(len(args))+`)`, args...)
	if err != nil {
		return nil, err
	}
	for _, row := range res.Rows {
		if len(row) != 2 {
			continue
		}
		t, ok := templateByID(toString(row[1]))
		if !ok || t.OWASP == "" {
			continue
		}
		out["rule:"+strconv.FormatInt(toInt(row[0]), 10)] = owaspTag{t.OWASP, t.CWE}
	}
	return out, nil
}
