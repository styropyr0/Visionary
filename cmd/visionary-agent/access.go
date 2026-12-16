package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/styropyr0/visionary/internal/agentapi"
)

const (
	accessLiftAfter  = 15 * time.Minute
	accessTrialGrace = 30 * time.Second
	accessTick       = 5 * time.Second
	accessCmdTimeout = 2 * time.Minute
)

// accessRule is a country rule ready for the firewall
type accessRule struct {
	id       int64
	only     bool
	tcp, udp []int
	all      bool
	v4, v6   []netip.Prefix
}

func (r accessRule) refuses(a netip.Addr) bool {
	ps := r.v4
	if a.Is6() {
		ps = r.v6
	}
	return containsAddr(ps, a) != r.only
}

type accessBackend interface {
	apply(ctx context.Context, allow4, allow6 []netip.Prefix, rules []accessRule) error
	present(ctx context.Context) bool
	clear(ctx context.Context) error
}

// access keeps the host's country rules. Whatever goes wrong it errs on the
// side of letting people in: rules on trial, an unreachable server and a
// stopped agent all end with the rules lifted
type access struct {
	log     *slog.Logger
	backend accessBackend
	list    func(context.Context) ([]listed, error)
	signed  func() []netip.Addr
	server  func(context.Context) []netip.Addr
	own     func() []netip.Prefix
	now     func() time.Time

	mu       sync.Mutex
	cur      *agentapi.Access
	got      *agentapi.Access
	active   bool
	ports    string
	ranges   int
	err      string
	notes    map[int64]string
	trialEnd time.Time
	heard    time.Time
	verified time.Time
}

func newAccess(cfg config, logger *slog.Logger, r cmdRunner, backend fwBackend) *access {
	a := &access{log: logger, signed: signedInSSH, own: ownPrefixes, now: time.Now, heard: time.Now()}
	a.server = func(ctx context.Context) []netip.Addr { return lookupServer(ctx, cfg.url) }
	switch backend.(type) {
	case *nftBackend:
		a.backend = &nftAccess{r: r}
	case *iptablesBackend:
		a.backend = &iptablesAccess{r: r}
	}
	a.list = func(context.Context) ([]listed, error) { return nil, errors.New("no container engine") }
	if cfg.docker != "off" {
		d := newDockerCollector(&agent{cfg: cfg, log: logger}, cfg.docker)
		a.list = func(ctx context.Context) ([]listed, error) {
			if d.socket() == "" {
				return nil, errors.New("no container engine")
			}
			return d.list(ctx, true)
		}
	}
	return a
}

func (a *access) reset(ctx context.Context) {
	if a.backend != nil && a.backend.present(ctx) {
		a.lift(ctx, "left by an earlier run")
	}
}

func (a *access) watch(ctx context.Context) {
	if a.backend == nil {
		return
	}
	t := time.NewTicker(accessTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.active {
				a.lift(cctx, "the agent is stopping")
			}
			return
		case <-t.C:
			a.lapse(ctx)
		}
	}
}

func (a *access) lapse(ctx context.Context) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.active {
		return
	}
	now := a.now()
	switch {
	case !a.trialEnd.IsZero() && now.After(a.trialEnd):
		a.lift(ctx, "the trial ended without a confirmation")
	case now.Sub(a.heard) > accessLiftAfter:
		a.lift(ctx, "Visionary has not answered for "+accessLiftAfter.String())
	}
}

func (a *access) lift(ctx context.Context, why string) {
	if err := a.backend.clear(ctx); err != nil {
		a.err = fwErrorText(err)
		a.log.Error("could not lift the country rules", "reason", why, "err", a.err)
		return
	}
	a.log.Info("country rules lifted", "reason", why)
	a.active, a.cur, a.ports, a.ranges, a.err, a.notes, a.trialEnd = false, nil, "", 0, "", nil, time.Time{}
}

func (a *access) state() *agentapi.AccessState {
	if a.backend == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	st := &agentapi.AccessState{Ranges: a.ranges, Error: a.err, Notes: a.notes}
	if a.cur != nil {
		st.Version = a.cur.Version
	}
	if a.got != nil {
		st.Have = a.got.Version
	}
	return st
}

func (a *access) sync(ctx context.Context, next *agentapi.Access) {
	if a.backend == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.heard = a.now()
	if next == nil {
		return
	}
	trial := next.TrialS > 0
	known := a.cur != nil && a.cur.Version == next.Version
	if next.Same {
		if a.got == nil || a.got.Version != next.Version {
			a.got = nil
			return
		}
		kept := *a.got
		kept.TrialS = next.TrialS
		next = &kept
	}
	a.got = next
	if known {
		a.trialEnd = time.Time{}
		if trial && a.active {
			a.trialEnd = a.heard.Add(time.Duration(next.TrialS)*time.Second + accessTrialGrace)
		}
	}
	if len(next.Rules) == 0 {
		if a.active || a.err != "" {
			a.lift(ctx, "no rules for this host")
		}
		a.cur = next
		return
	}
	rules, notes, ports, err := a.resolve(ctx, next)
	if err != nil {
		a.err = err.Error()
		return
	}
	lost := false
	if a.active && a.now().Sub(a.verified) >= fwVerifyEvery {
		a.verified = a.now()
		lost = !a.backend.present(ctx)
	}
	if a.active && a.err == "" && !lost && known && a.ports == ports {
		a.notes = notes
		return
	}
	a.apply(ctx, next, rules, notes, ports, trial)
}

func (a *access) apply(ctx context.Context, next *agentapi.Access, rules []accessRule, notes map[int64]string, ports string, trial bool) {
	allow := a.own()
	for _, s := range next.Allow {
		if p, ok := parseBlock(strings.TrimSpace(s)); ok {
			allow = append(allow, p)
		}
	}
	for _, ip := range a.server(ctx) {
		allow = append(allow, netip.PrefixFrom(ip, ip.BitLen()))
	}
	allow4, allow6 := byFamily(allow)
	for _, ip := range a.signed() {
		if containsAddr(allow4, ip) || containsAddr(allow6, ip) || alwaysIn(ip) {
			continue
		}
		for _, r := range rules {
			if !r.all || !r.refuses(ip) {
				continue
			}
			if trial {
				a.err = fmt.Sprintf("not applied: someone is signed in over SSH from %s, which this would block. If that is you, add it to Always allowed; if not, end that session", ip)
				return
			}
			p := netip.PrefixFrom(ip, ip.BitLen())
			if ip.Is4() {
				allow4 = foldPrefixes(append(allow4, p))
			} else {
				allow6 = foldPrefixes(append(allow6, p))
			}
			break
		}
	}
	cctx, cancel := context.WithTimeout(ctx, accessCmdTimeout)
	defer cancel()
	if err := a.backend.apply(cctx, allow4, allow6, rules); err != nil {
		msg := fwErrorText(err)
		if msg != a.err {
			a.log.Warn("could not apply the country rules", "err", msg)
		}
		a.err = msg
		return
	}
	a.ranges = 0
	for _, r := range rules {
		a.ranges += len(r.v4) + len(r.v6)
	}
	a.log.Info("country rules applied", "version", next.Version, "rules", len(rules), "ranges", a.ranges, "trial", trial)
	a.active, a.cur, a.ports, a.notes, a.err, a.verified = true, next, ports, notes, "", a.now()
	a.trialEnd = time.Time{}
	if trial {
		a.trialEnd = a.now().Add(time.Duration(next.TrialS)*time.Second + accessTrialGrace)
	}
}

func (a *access) resolve(ctx context.Context, next *agentapi.Access) ([]accessRule, map[int64]string, string, error) {
	var ctrs []listed
	if slices.ContainsFunc(next.Rules, func(r agentapi.AccessRule) bool { return r.Container != "" }) {
		var err error
		if ctrs, err = a.list(ctx); err != nil {
			return nil, nil, "", fmt.Errorf("the containers' ports can't be read: %w", err)
		}
	}
	var out []accessRule
	notes := map[int64]string{}
	var ports strings.Builder
	for _, in := range next.Rules {
		r := accessRule{id: in.ID, only: in.Only, all: in.Container == ""}
		if in.Container != "" {
			var note string
			r.tcp, r.udp, note = containerPorts(ctrs, in.Container)
			if note != "" {
				notes[in.ID] = note
				continue
			}
			fmt.Fprint(&ports, in.ID, r.tcp, r.udp, ";")
		}
		var all []netip.Prefix
		for _, s := range in.Ranges {
			p, ok := parseBlock(s)
			if !ok || p.Bits() == 0 {
				return nil, nil, "", fmt.Errorf("the server sent a range that can't be used: %s", clipRunes(s, 60))
			}
			all = append(all, p)
		}
		r.v4, r.v6 = byFamily(all)
		if r.only && len(r.v4) == 0 {
			return nil, nil, "", errors.New("not applied: the places to allow have no IPv4 ranges, so this would block everyone")
		}
		out = append(out, r)
	}
	return out, notes, ports.String(), nil
}

func containerPorts(all []listed, name string) (tcp, udp []int, note string) {
	for _, c := range all {
		if c.name() != name {
			continue
		}
		if c.HostConfig.NetworkMode == "host" {
			return nil, nil, "it uses the host's network, so its ports can't be told apart: restrict the machine instead"
		}
		for _, p := range c.Ports {
			switch {
			case p.PublicPort == 0:
			case p.Type == "udp":
				udp = append(udp, p.PublicPort)
			case p.Type == "tcp":
				tcp = append(tcp, p.PublicPort)
			}
		}
		slices.Sort(tcp)
		slices.Sort(udp)
		tcp, udp = slices.Compact(tcp), slices.Compact(udp)
		if len(tcp)+len(udp) == 0 {
			if c.State != "running" {
				return nil, nil, "it isn't running"
			}
			return nil, nil, "it publishes no ports, so nothing outside reaches it directly"
		}
		return tcp, udp, ""
	}
	return nil, nil, "there is no container with this name"
}

func byFamily(ps []netip.Prefix) (v4, v6 []netip.Prefix) {
	for _, p := range ps {
		if p.Addr().Is4() {
			v4 = append(v4, p)
		} else {
			v6 = append(v6, p)
		}
	}
	return foldPrefixes(v4), foldPrefixes(v6)
}

func containsAddr(sorted []netip.Prefix, a netip.Addr) bool {
	i, ok := slices.BinarySearchFunc(sorted, a, func(p netip.Prefix, a netip.Addr) int { return p.Addr().Compare(a) })
	return ok || i > 0 && sorted[i-1].Contains(a)
}

func alwaysIn(a netip.Addr) bool {
	return slices.ContainsFunc(accessLocal, func(p netip.Prefix) bool { return p.Contains(a) })
}

var accessLocal = func() []netip.Prefix {
	var out []netip.Prefix
	for _, r := range reservedBlocks {
		if r.why != "mapped" {
			out = append(out, r.p)
		}
	}
	return out
}()

func localText(v6 bool) []string {
	var out []string
	for _, p := range accessLocal {
		if p.Addr().Is6() == v6 {
			out = append(out, prefixText(p))
		}
	}
	return out
}

var innerIface = regexp.MustCompile(`^(docker\d+|br-[0-9a-f]{12}|podman\d+|cni.*|virbr.*|wg.*|tailscale.*)$`)

func ownPrefixes() []netip.Prefix {
	var out []netip.Prefix
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		addrs, _ := i.Addrs()
		for _, x := range addrs {
			p, err := netip.ParsePrefix(x.String())
			if err != nil {
				continue
			}
			if !innerIface.MatchString(i.Name) {
				p = netip.PrefixFrom(p.Addr(), p.Addr().BitLen())
			}
			out = append(out, p.Masked())
		}
	}
	return out
}

var sshSession = regexp.MustCompile(`^sshd(-session)?: [^ \[\]]+@`)

func signedInSSH() []netip.Addr {
	inodes := map[string]bool{}
	dirs, _ := filepath.Glob(procPath("[0-9]*"))
	for _, dir := range dirs {
		title, err := os.ReadFile(filepath.Join(dir, "cmdline"))
		if err != nil || !sshSession.Match(title) {
			continue
		}
		fds, _ := os.ReadDir(filepath.Join(dir, "fd"))
		for _, fd := range fds {
			if link, err := os.Readlink(filepath.Join(dir, "fd", fd.Name())); err == nil && strings.HasPrefix(link, "socket:[") {
				inodes[strings.TrimSuffix(strings.TrimPrefix(link, "socket:["), "]")] = true
			}
		}
	}
	var out []netip.Addr
	for _, f := range []string{"tcp", "tcp6"} {
		b, err := os.ReadFile(procPath("1", "net", f))
		if err != nil {
			if b, err = os.ReadFile(procPath("net", f)); err != nil {
				continue
			}
		}
		out = append(out, peersOf(string(b), inodes)...)
	}
	return out
}

func peersOf(table string, inodes map[string]bool) []netip.Addr {
	var out []netip.Addr
	for _, line := range strings.Split(table, "\n") {
		fs := strings.Fields(line)
		if len(fs) < 10 || fs[3] != "01" || !inodes[fs[9]] {
			continue
		}
		if ip, _, ok := hexAddr(fs[2]); ok {
			if a, err := netip.ParseAddr(ip); err == nil {
				out = append(out, a.Unmap())
			}
		}
	}
	return out
}

func portList(ports []int) string {
	out := make([]string, len(ports))
	for i, p := range ports {
		out[i] = strconv.Itoa(p)
	}
	return strings.Join(out, ", ")
}
