package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/styropyr0/visionary/internal/agentapi"
)

type fakeAccess struct {
	applies, clears int
	err             error
	on              bool
	allow4          []netip.Prefix
	rules           []accessRule
}

func (f *fakeAccess) apply(_ context.Context, allow4, _ []netip.Prefix, rules []accessRule) error {
	if f.err != nil {
		return f.err
	}
	f.applies, f.on, f.allow4, f.rules = f.applies+1, true, allow4, rules
	return nil
}
func (f *fakeAccess) present(context.Context) bool { return f.on }
func (f *fakeAccess) clear(context.Context) error  { f.clears, f.on = f.clears+1, false; return nil }

func testAccess() (*access, *fakeAccess, *time.Time) {
	f := &fakeAccess{}
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	a := &access{log: slog.New(slog.NewTextHandler(io.Discard, nil)), backend: f, heard: now,
		list:   func(context.Context) ([]listed, error) { return nil, errors.New("no engine") },
		signed: func() []netip.Addr { return nil },
		server: func(context.Context) []netip.Addr { return []netip.Addr{netip.MustParseAddr("192.0.2.1")} },
		own:    func() []netip.Prefix { return nil },
		now:    func() time.Time { return now }}
	return a, f, &now
}

func blockUK(version string, trial int) *agentapi.Access {
	return &agentapi.Access{Version: version, TrialS: trial, Allow: []string{"198.51.100.7"}, Rules: []agentapi.AccessRule{{ID: 1, Ranges: []string{"203.0.113.0/24", "2001:db8::/32"}}}}
}

func TestAccessTrialEndsByItself(t *testing.T) {
	a, f, now := testAccess()
	ctx := context.Background()
	a.sync(ctx, blockUK("v1", 300))
	if !f.on || a.state().Version != "v1" || a.state().Ranges != 2 {
		t.Fatalf("not applied: %+v", a.state())
	}
	if !containsAddr(f.allow4, netip.MustParseAddr("192.0.2.1")) || !containsAddr(f.allow4, netip.MustParseAddr("198.51.100.7")) {
		t.Fatalf("the server and the allowed address must get in: %v", f.allow4)
	}
	*now = now.Add(5 * time.Minute)
	a.lapse(ctx)
	if !f.on {
		t.Fatal("lifted before the grace period")
	}
	*now = now.Add(time.Minute)
	a.lapse(ctx)
	if f.on || a.state().Version != "" {
		t.Fatal("a trial must end even when the server can't be reached")
	}
}

func TestAccessConfirmedLastsUntilTheServerIsGone(t *testing.T) {
	a, f, now := testAccess()
	ctx := context.Background()
	a.sync(ctx, blockUK("v1", 300))
	a.sync(ctx, &agentapi.Access{Version: "v1", Same: true})
	*now = now.Add(14 * time.Minute)
	a.lapse(ctx)
	if !f.on || f.applies != 1 {
		t.Fatalf("a confirmed rule must stay: on %v, applied %d times", f.on, f.applies)
	}
	a.sync(ctx, nil)
	*now = now.Add(14 * time.Minute)
	a.lapse(ctx)
	if !f.on {
		t.Fatal("an answer without rules still counts as hearing from the server")
	}
	*now = now.Add(2 * time.Minute)
	a.lapse(ctx)
	if f.on {
		t.Fatal("rules must be lifted when the server is gone for 15 minutes")
	}
	a.sync(ctx, blockUK("v1", 0))
	if !f.on {
		t.Fatal("rules must come back with the server")
	}
	a.sync(ctx, &agentapi.Access{Version: "none"})
	if f.on {
		t.Fatal("rules must go when the server has none")
	}
}

func TestAccessKeepsSSH(t *testing.T) {
	a, f, _ := testAccess()
	ctx := context.Background()
	me := netip.MustParseAddr("203.0.113.9")
	a.signed = func() []netip.Addr { return []netip.Addr{me, netip.MustParseAddr("10.0.0.4")} }
	a.sync(ctx, blockUK("v1", 300))
	if f.on || !strings.Contains(a.state().Error, "203.0.113.9") || a.state().Version != "" {
		t.Fatalf("a trial must not shut out a live session: %+v", a.state())
	}
	a.sync(ctx, blockUK("v2", 0))
	if !f.on || !containsAddr(f.allow4, me) {
		t.Fatal("a confirmed rule keeps the live session's address open")
	}

	a, f, _ = testAccess()
	a.signed = func() []netip.Addr { return []netip.Addr{me} }
	a.sync(ctx, &agentapi.Access{Version: "v1", TrialS: 300, Rules: []agentapi.AccessRule{{ID: 1, Only: true, Ranges: []string{"198.51.100.0/24"}}}})
	if f.on || a.state().Error == "" {
		t.Fatal("allowing only other countries must not shut out a live session")
	}
}

func TestAccessRefusesUnsafeRules(t *testing.T) {
	ctx := context.Background()
	for name, rule := range map[string]agentapi.AccessRule{
		"only with no IPv4":  {ID: 1, Only: true, Ranges: []string{"2001:db8::/32"}},
		"only with nothing":  {ID: 1, Only: true},
		"the whole internet": {ID: 1, Ranges: []string{"0.0.0.0/0"}},
		"nonsense":           {ID: 1, Ranges: []string{"203.0.113.0/24", "x"}},
	} {
		a, f, _ := testAccess()
		a.sync(ctx, &agentapi.Access{Version: "v1", Rules: []agentapi.AccessRule{rule}})
		if f.on || a.state().Error == "" {
			t.Errorf("%s was applied", name)
		}
	}
	a, f, _ := testAccess()
	a.sync(ctx, blockUK("v1", 0))
	f.err = errors.New("nft: broken")
	a.sync(ctx, blockUK("v2", 300))
	if st := a.state(); st.Version != "v1" || st.Error == "" || !f.on {
		t.Fatalf("a failed change must keep the rules before it: %+v", st)
	}
}

func TestAccessContainerPorts(t *testing.T) {
	a, f, _ := testAccess()
	ctx := context.Background()
	web := listed{Names: []string{"/web"}, State: "running"}
	port := func(p int, typ string) {
		web.Ports = append(web.Ports, struct {
			IP          string `json:"IP"`
			PrivatePort int    `json:"PrivatePort"`
			PublicPort  int    `json:"PublicPort"`
			Type        string `json:"Type"`
		}{PublicPort: p, Type: typ})
	}
	port(8080, "tcp")
	port(8080, "tcp")
	port(5353, "udp")
	port(0, "tcp")
	host := listed{Names: []string{"/host"}, State: "running"}
	host.HostConfig.NetworkMode = "host"
	a.list = func(context.Context) ([]listed, error) { return []listed{web, host}, nil }
	next := &agentapi.Access{Version: "v1"}
	for i, c := range []string{"web", "host", "gone"} {
		next.Rules = append(next.Rules, agentapi.AccessRule{ID: int64(i + 1), Container: c, Ranges: []string{"203.0.113.0/24"}})
	}
	a.signed = func() []netip.Addr { return []netip.Addr{netip.MustParseAddr("203.0.113.9")} }
	a.sync(ctx, next)
	if len(f.rules) != 1 || !slices.Equal(f.rules[0].tcp, []int{8080}) || !slices.Equal(f.rules[0].udp, []int{5353}) {
		t.Fatalf("%+v", f.rules)
	}
	if n := a.state().Notes; n[1] != "" || !strings.Contains(n[2], "host's network") || !strings.Contains(n[3], "no container") {
		t.Fatalf("%v", n)
	}
	port(9090, "tcp")
	a.sync(ctx, &agentapi.Access{Version: "v1", Same: true})
	if f.applies != 2 || !slices.Equal(f.rules[0].tcp, []int{8080, 9090}) {
		t.Fatalf("a new port must be covered: %d %+v", f.applies, f.rules)
	}
}

func TestAccessScripts(t *testing.T) {
	rules := []accessRule{
		{id: 1, all: true, v4: prefixes("203.0.113.0/24"), v6: prefixes("2001:db8::/32")},
		{id: 2, only: true, tcp: []int{80, 443}, udp: []int{53}, v4: prefixes("198.51.100.0/24")},
	}
	got := nftAccessScript(prefixes("192.0.2.1/32"), nil, rules)
	order := []string{"delete table inet visionary_access", "ct state established,related accept", "10.0.0.0/8", "ip saddr @allow4 accept",
		"ip saddr @r1_4 drop", "ip6 saddr @r1_6 drop", "ip saddr != @r2_4 tcp dport { 80, 443 } drop", "ip saddr != @r2_4 udp dport { 53 } drop"}
	at := 0
	for _, want := range order {
		i := strings.Index(got[at:], want)
		if i < 0 {
			t.Fatalf("%q is missing or out of order in\n%s", want, got)
		}
		at += i
	}
	sets, chains, names := iptablesAccessScripts(prefixes("192.0.2.1/32"), nil, rules)
	for name := range names {
		if len(name) > 31 {
			t.Errorf("ipset names hold 31 characters: %s", name)
		}
		if strings.Count(sets, "create "+name+" ") != 1 {
			t.Errorf("%s is not created once", name)
		}
	}
	if !strings.Contains(chains[0], "-p tcp --dport 443 -m set ! --match-set ") || strings.Index(chains[0], "ESTABLISHED") > strings.Index(chains[0], "DROP") {
		t.Fatalf("%s", chains[0])
	}
}

func TestPeersOf(t *testing.T) {
	table := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:0016 097100CB:C001 01 00000000:00000000 00:00000000 00000000     0        0 111 1
   1: 0100007F:0016 0A7100CB:C002 01 00000000:00000000 00:00000000 00000000     0        0 222 1
   2: 0100007F:0016 0B7100CB:C003 06 00000000:00000000 00:00000000 00000000     0        0 111 1`
	if got := peersOf(table, map[string]bool{"111": true}); len(got) != 1 || got[0].String() != "203.0.113.9" {
		t.Fatalf("%v", got)
	}
	for title, want := range map[string]bool{
		"sshd: root@pts/0": true, "sshd-session: ana@notty": true, "sshd: root [priv]": false, "sshd: [accepted]": false,
		"sshd: unknown [preauth]": false, "sshd: /usr/sbin/sshd -D [listener] 0 of 10-100 startups": false,
	} {
		if sshSession.MatchString(title) != want {
			t.Errorf("%s: signed in should be %v", title, want)
		}
	}
}

func TestAccessFailedChangeKeepsTheTrialClock(t *testing.T) {
	a, f, now := testAccess()
	ctx := context.Background()
	a.sync(ctx, blockUK("v1", 300))
	f.err = errors.New("nft: broken")
	a.sync(ctx, blockUK("v2", 300))
	f.err = nil
	a.signed = func() []netip.Addr { return []netip.Addr{netip.MustParseAddr("203.0.113.9")} }
	a.sync(ctx, blockUK("v3", 300))
	if !f.on || a.state().Version != "v1" {
		t.Fatalf("the first trial should still run: %+v", a.state())
	}
	*now = now.Add(6 * time.Minute)
	a.lapse(ctx)
	if f.on {
		t.Fatal("a rule nobody confirmed stayed because a later change failed")
	}
}
