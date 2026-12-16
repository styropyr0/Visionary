package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

const (
	accessChain     = "VISIONARY_ACCESS"
	accessSetPrefix = "vgeo-"
)

// iptablesAccess keeps the chain VISIONARY_ACCESS in the mangle table, called
// from PREROUTING, with its ranges in ipsets named after their contents
type iptablesAccess struct {
	r cmdRunner
}

func (t *iptablesAccess) apply(ctx context.Context, allow4, allow6 []netip.Prefix, rules []accessRule) error {
	sets, chains, names := iptablesAccessScripts(allow4, allow6, rules)
	if _, err := t.r.run(ctx, sets, "ipset", "-exist", "restore"); err != nil {
		return errors.Join(err, t.prune(ctx, nil))
	}
	for i, f := range ipsetFamilies {
		if !t.r.has(f.tool) {
			continue
		}
		if _, err := t.r.run(ctx, chains[i], f.tool+"-restore", "-w", "--noflush"); err != nil {
			return errors.Join(err, t.clear(ctx))
		}
		if _, err := t.r.run(ctx, "", f.tool, accessJump("-C")...); err == nil {
			continue
		}
		if _, err := t.r.run(ctx, "", f.tool, accessJump("-I")...); err != nil {
			return errors.Join(err, t.clear(ctx))
		}
	}
	return t.prune(ctx, names)
}

func (t *iptablesAccess) present(ctx context.Context) bool {
	for _, f := range ipsetFamilies {
		if !t.r.has(f.tool) {
			continue
		}
		if _, err := t.r.run(ctx, "", f.tool, accessJump("-C")...); err != nil {
			return false
		}
	}
	return true
}

func (t *iptablesAccess) clear(ctx context.Context) error {
	var errs []error
	for _, f := range ipsetFamilies {
		if !t.r.has(f.tool) {
			continue
		}
		for range 10 {
			if _, err := t.r.run(ctx, "", f.tool, accessJump("-D")...); err != nil {
				break
			}
		}
		if _, err := t.r.run(ctx, "", f.tool, "-w", "-t", "mangle", "-S", accessChain); err != nil {
			continue
		}
		for _, op := range []string{"-F", "-X"} {
			if _, err := t.r.run(ctx, "", f.tool, "-w", "-t", "mangle", op, accessChain); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(append(errs, t.prune(ctx, nil))...)
}

func (t *iptablesAccess) prune(ctx context.Context, keep map[string]bool) error {
	out, err := t.r.run(ctx, "", "ipset", "list", "-n")
	if err != nil {
		return err
	}
	for _, name := range strings.Fields(string(out)) {
		if !strings.HasPrefix(name, accessSetPrefix) || keep[name] {
			continue
		}
		if _, err := t.r.run(ctx, "", "ipset", "destroy", name); err != nil {
			return err
		}
	}
	return nil
}

func accessJump(op string) []string {
	args := []string{"-w", "-t", "mangle", op, "PREROUTING"}
	if op == "-I" {
		args = append(args, "1")
	}
	return append(args, "-j", accessChain)
}

func iptablesAccessScripts(allow4, allow6 []netip.Prefix, rules []accessRule) (sets string, chains [2]string, names map[string]bool) {
	var b strings.Builder
	names = map[string]bool{}
	set := func(family string, ps []netip.Prefix) string {
		h := sha256.New()
		fmt.Fprint(h, family, ps)
		name := accessSetPrefix + hex.EncodeToString(h.Sum(nil)[:10])
		if names[name] {
			return name
		}
		names[name] = true
		fmt.Fprintf(&b, "create %s hash:net family %s maxelem %d\n", name, family, max(65536, len(ps)))
		for _, p := range ps {
			b.WriteString("add " + name + " " + prefixText(p) + "\n")
		}
		return name
	}
	for i, f := range ipsetFamilies {
		v6 := i == 1
		allow := allow4
		if v6 {
			allow = allow6
		}
		var c strings.Builder
		c.WriteString("*mangle\n:" + accessChain + " - [0:0]\n")
		rule := func(s string) { c.WriteString("-A " + accessChain + " " + s + "\n") }
		rule("-m conntrack --ctstate ESTABLISHED,RELATED -j RETURN")
		rule("-i lo -j RETURN")
		for _, p := range localText(v6) {
			rule("-s " + p + " -j RETURN")
		}
		if v6 {
			for _, typ := range []int{133, 134, 135, 136} {
				rule(fmt.Sprintf("-p ipv6-icmp --icmpv6-type %d -j RETURN", typ))
			}
		} else {
			rule("-p udp --sport 67 --dport 68 -j RETURN")
		}
		rule("-m set --match-set " + set(f.family, allow) + " src -j RETURN")
		for _, r := range rules {
			ps, not := r.v4, ""
			if v6 {
				ps = r.v6
			}
			if r.only {
				not = "! "
			}
			src := "-m set " + not + "--match-set " + set(f.family, ps) + " src -j DROP"
			if r.all {
				rule(src)
				continue
			}
			for _, p := range r.tcp {
				rule(fmt.Sprintf("-p tcp --dport %d %s", p, src))
			}
			for _, p := range r.udp {
				rule(fmt.Sprintf("-p udp --dport %d %s", p, src))
			}
		}
		c.WriteString("COMMIT\n")
		chains[i] = c.String()
	}
	return b.String(), chains, names
}
