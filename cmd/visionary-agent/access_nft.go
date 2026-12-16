package main

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
)

// nftAccess keeps the table inet visionary_access. Its chain runs after
// connection tracking, so replies and open connections pass, and before
// Docker rewrites the published ports
type nftAccess struct {
	r cmdRunner
}

func (n *nftAccess) apply(ctx context.Context, allow4, allow6 []netip.Prefix, rules []accessRule) error {
	_, err := n.r.run(ctx, nftAccessScript(allow4, allow6, rules), "nft", "-f", "-")
	return err
}

func (n *nftAccess) present(ctx context.Context) bool {
	_, err := n.r.run(ctx, "", "nft", "list", "chain", "inet", "visionary_access", "prerouting")
	return err == nil
}

func (n *nftAccess) clear(ctx context.Context) error {
	_, err := n.r.run(ctx, "add table inet visionary_access\ndelete table inet visionary_access\n", "nft", "-f", "-")
	return err
}

func nftAccessScript(allow4, allow6 []netip.Prefix, rules []accessRule) string {
	var b strings.Builder
	const t = "inet visionary_access"
	b.WriteString("add table " + t + "\ndelete table " + t + "\nadd table " + t + "\n")
	set := func(name, typ string, ps []netip.Prefix) {
		fmt.Fprintf(&b, "add set %s %s { type %s; flags interval; }\n", t, name, typ)
		for i := 0; i < len(ps); i += nftChunk {
			b.WriteString("add element " + t + " " + name + " { ")
			for j, p := range ps[i:min(i+nftChunk, len(ps))] {
				if j > 0 {
					b.WriteString(", ")
				}
				b.WriteString(prefixText(p))
			}
			b.WriteString(" }\n")
		}
	}
	set("allow4", "ipv4_addr", allow4)
	set("allow6", "ipv6_addr", allow6)
	for _, r := range rules {
		set(fmt.Sprintf("r%d_4", r.id), "ipv4_addr", r.v4)
		set(fmt.Sprintf("r%d_6", r.id), "ipv6_addr", r.v6)
	}
	fmt.Fprintf(&b, "add chain %s prerouting { type filter hook prerouting priority -150; policy accept; }\n", t)
	rule := func(s string) { b.WriteString("add rule " + t + " prerouting " + s + "\n") }
	rule("ct state established,related accept")
	rule("iifname \"lo\" accept")
	rule("ip saddr { " + strings.Join(localText(false), ", ") + " } accept")
	rule("ip6 saddr { " + strings.Join(localText(true), ", ") + " } accept")
	rule("icmpv6 type { nd-router-solicit, nd-router-advert, nd-neighbor-solicit, nd-neighbor-advert } accept")
	rule("udp sport 67 udp dport 68 accept")
	rule("ip saddr @allow4 accept")
	rule("ip6 saddr @allow6 accept")
	for _, r := range rules {
		not := ""
		if r.only {
			not = "!= "
		}
		for _, f := range []struct{ match, set string }{{"ip saddr ", "_4"}, {"ip6 saddr ", "_6"}} {
			src := fmt.Sprintf("%s%s@r%d%s ", f.match, not, r.id, f.set)
			if r.all {
				rule(src + "drop")
				continue
			}
			if len(r.tcp) > 0 {
				rule(src + "tcp dport { " + portList(r.tcp) + " } drop")
			}
			if len(r.udp) > 0 {
				rule(src + "udp dport { " + portList(r.udp) + " } drop")
			}
		}
	}
	return b.String()
}
