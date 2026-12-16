package analytics

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/styropyr0/visionary/internal/agentapi"
	sdk "github.com/styropyr0/visionary/sdks/go"
)

// Access by place: a rule blocks countries or drawn areas, or allows only them, for
// Visionary itself, a machine or a container. Visionary enforces its own rule,
// the agent the others. Every change is on trial until someone confirms it
// still works, and falls back to the rule before it otherwise

const (
	accessVisionary = "visionary"
	accessHost      = "host"
	accessContainer = "container"

	accessTrial      = 5 * time.Minute
	accessQuietAfter = 3 * time.Minute
	accessRefresh    = 10 * time.Second
	accessAdminDays  = 7
	accessAgentDays  = 2
)

func (s *Server) accessSchema() []string {
	id, key, ts := "INTEGER PRIMARY KEY AUTOINCREMENT", "TEXT", "TEXT"
	tail := ""
	switch s.q.d {
	case sdk.Postgres:
		id = "BIGSERIAL PRIMARY KEY"
	case sdk.MySQL:
		id, key, ts = "BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY", "VARCHAR(191)", "VARCHAR(32)"
		tail = " CHARACTER SET utf8mb4"
	}
	ddl := `CREATE TABLE IF NOT EXISTS access_rules (
    id              {id},
    created_at      {ts} NOT NULL,
    updated_at      {ts} NOT NULL,
    updated_by      TEXT,
    kind            VARCHAR(16) NOT NULL,
    host            {key},
    container       {key},
    mode            VARCHAR(8),
    countries       TEXT,
    trial_mode      VARCHAR(8),
    trial_countries TEXT,
    trial_until     {ts}
){tail};
CREATE TABLE IF NOT EXISTS access_hosts (
    host      {key} NOT NULL PRIMARY KEY,
    supported INTEGER NOT NULL DEFAULT 0,
    version   TEXT,
    ranges    INTEGER NOT NULL DEFAULT 0,
    error     TEXT,
    notes     TEXT,
    seen_at   {ts} NOT NULL
){tail};
CREATE TABLE IF NOT EXISTS access_containers (
    host    {key} NOT NULL,
    name    {key} NOT NULL,
    state   VARCHAR(32) NOT NULL,
    seen_at {ts} NOT NULL,
    PRIMARY KEY (host, name)
){tail};
CREATE TABLE IF NOT EXISTS access_peers (
    peer    {key} NOT NULL PRIMARY KEY,
    kind    VARCHAR(16) NOT NULL,
    ip      VARCHAR(64) NOT NULL,
    who     TEXT,
    seen_at {ts} NOT NULL
){tail}`
	return []string{strings.NewReplacer("{id}", id, "{key}", key, "{ts}", ts, "{tail}", tail).Replace(ddl)}
}

var accessAddedColumns = map[string][]sdk.Column{"access_rules": {
	{Name: "areas", Kind: "bigtext"}, {Name: "trial_areas", Kind: "bigtext"}, {Name: "stay_open", Kind: "int"}, {Name: "trial_stay_open", Kind: "int"},
	{Name: "paused", Kind: "int"},
}}

// accessSpec is what a rule does, for countries or for drawn areas. Mode is
// block or only. With Open, Visionary's status page and ingest answer everyone
type accessSpec struct {
	Mode      string        `json:"mode"`
	Countries []string      `json:"countries"`
	Areas     []regionShape `json:"areas,omitempty"`
	Open      bool          `json:"open,omitempty"`
}

func (a accessSpec) set() bool { return a.Mode != "" && len(a.Countries)+len(a.Areas) > 0 }

func (a accessSpec) refuses(g geoInfo) bool {
	in := slices.Contains(a.Countries, g.Country)
	if len(a.Areas) > 0 {
		in = !g.vague() && inRegions(a.Areas, g.Lat, g.Lon)
	}
	return a.set() && in != (a.Mode == "only")
}

// vague means only the country of an address is known
func (g geoInfo) vague() bool { return !g.HasLoc || g.Accuracy > regionMaxAccuracyKm }

// refuses gives a vague address the benefit of the doubt: allowing only drawn
// areas lets it in when they cover any place in its country
func (s *Server) refuses(spec accessSpec, g geoInfo) bool {
	if spec.Mode == "only" && len(spec.Areas) > 0 && g.vague() {
		idx, ready := s.countryRanges()
		return g.Country == "" || ready && !s.areaCountries(idx, spec.Areas)[g.Country]
	}
	return spec.refuses(g)
}

func (a accessSpec) summary() map[string]any {
	return map[string]any{"mode": a.Mode, "countries": a.Countries, "areas": len(a.Areas), "open": a.Open}
}

func storedSpec(mode, countries, areas, open any) accessSpec {
	shapes, _ := parseRegions(toString(areas))
	return accessSpec{Mode: toString(mode), Countries: splitCodes(toString(countries)), Areas: shapes, Open: toInt(open) != 0}
}

type accessRule struct {
	ID        int64      `json:"id"`
	UpdatedAt string     `json:"updated_at"`
	UpdatedBy string     `json:"updated_by"`
	Kind      string     `json:"kind"`
	Host      string     `json:"host,omitempty"`
	Container string     `json:"container,omitempty"`
	Confirmed accessSpec `json:"confirmed"`
	Trial     accessSpec `json:"trial"`
	Paused    bool       `json:"paused,omitempty"`

	until time.Time
}

func (r accessRule) onTrial(now time.Time) bool {
	return !r.Paused && r.Trial.set() && now.Before(r.until)
}

func (r accessRule) inForce(now time.Time) accessSpec {
	if r.onTrial(now) {
		return r.Trial
	}
	if r.Paused {
		return accessSpec{}
	}
	return r.Confirmed
}

type accessPeer struct {
	Kind   string `json:"kind"`
	IP     string `json:"ip"`
	Who    string `json:"who"`
	SeenAt string `json:"seen_at"`
}

type accessState struct {
	mu    sync.Mutex
	rules []accessRule
	peers []accessPeer
	noted map[string]time.Time

	ranges accessRanges
}

var accessStates sync.Map // *Server -> *accessState

func (s *Server) access() *accessState {
	v, _ := accessStates.LoadOrStore(s, &accessState{noted: map[string]time.Time{}})
	return v.(*accessState)
}

func accessOff() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("VISIONARY_ACCESS_RULES")))
	return v == "false" || v == "off" || v == "0"
}

func (s *Server) accessStart(ctx context.Context) {
	if accessOff() {
		s.logger.Warn("country rules are off: VISIONARY_ACCESS_RULES=false")
	}
	load := func() {
		if err := s.loadAccess(ctx); err != nil && ctx.Err() == nil {
			s.logger.Warn("load the access rules", "err", err)
		}
	}
	load()
	go func() {
		tick := time.NewTicker(accessRefresh)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				load()
			}
		}
	}()
}

func (s *Server) loadAccess(ctx context.Context) error {
	res, err := s.db.Query(ctx, `SELECT id, updated_at, updated_by, kind, host, container, mode, countries, trial_mode, trial_countries, trial_until, areas, stay_open, trial_areas, trial_stay_open, paused FROM access_rules ORDER BY id`)
	if err != nil {
		return dbErr(err)
	}
	rules := make([]accessRule, 0, len(res.Rows))
	for _, row := range res.Rows {
		if len(row) != 16 {
			continue
		}
		r := accessRule{ID: toInt(row[0]), UpdatedAt: toString(row[1]), UpdatedBy: toString(row[2]), Kind: toString(row[3]), Host: toString(row[4]), Container: toString(row[5]),
			Confirmed: storedSpec(row[6], row[7], row[11], row[12]), Trial: storedSpec(row[8], row[9], row[13], row[14]), Paused: toInt(row[15]) != 0}
		r.until, _ = time.Parse(tsLayout, toString(row[10]))
		rules = append(rules, r)
	}
	now := time.Now().UTC()
	res, err = s.db.Query(ctx, `SELECT kind, ip, who, seen_at FROM access_peers WHERE (kind = 'admin' AND seen_at >= ?) OR (kind = 'agent' AND seen_at >= ?) ORDER BY kind, ip`,
		now.AddDate(0, 0, -accessAdminDays).Format(tsLayout), now.AddDate(0, 0, -accessAgentDays).Format(tsLayout))
	if err != nil {
		return dbErr(err)
	}
	peers := make([]accessPeer, 0, len(res.Rows))
	for _, row := range res.Rows {
		if len(row) == 4 {
			peers = append(peers, accessPeer{toString(row[0]), toString(row[1]), toString(row[2]), toString(row[3])})
		}
	}
	st := s.access()
	st.mu.Lock()
	st.rules, st.peers = rules, peers
	st.mu.Unlock()
	return nil
}

func splitCodes(v string) []string {
	out := []string{}
	for _, c := range strings.Split(v, ",") {
		if c = strings.TrimSpace(c); c != "" {
			out = append(out, c)
		}
	}
	return out
}

func (s *Server) saveAccessContainers(ctx context.Context, rep *agentapi.Report, at string) error {
	seen := map[string]bool{}
	var values []string
	var args []any
	for _, c := range capped(rep.Containers, hostMaxContainers) {
		name, state := clip(c.Name, 128), clip(c.State, 32)
		if seen[name] || state == "" || !instanceName.MatchString(name) {
			continue
		}
		seen[name] = true
		values = append(values, "?, ?, ?, ?")
		args = append(args, rep.Host, name, state, at)
	}
	if len(values) == 0 {
		return nil
	}
	if err := s.db.Exec(ctx, s.q.upsertRow("access_containers", "host, name", "host, name, state, seen_at", strings.Join(values, "), ("), []string{"state", "seen_at"}), args...); err != nil {
		return err
	}
	return s.db.Exec(ctx, `DELETE FROM access_containers WHERE (host = ? AND seen_at < ?) OR seen_at < ?`, rep.Host, at, time.Now().UTC().Add(-24*time.Hour).Format(tsLayout))
}

func (s *Server) noteAccessPeer(ctx context.Context, kind, ip, who string) {
	a, err := netip.ParseAddr(ip)
	if err != nil || !publicAddr(a) {
		return
	}
	ip = a.Unmap().String()
	key := kind + ":" + ip
	st := s.access()
	st.mu.Lock()
	fresh := time.Since(st.noted[key]) < 10*time.Minute
	if !fresh {
		if len(st.noted) > 10000 {
			clear(st.noted)
		}
		st.noted[key] = time.Now()
	}
	st.mu.Unlock()
	if fresh {
		return
	}
	if err := s.db.Exec(ctx, s.q.upsertRow("access_peers", "peer", "peer, kind, ip, who, seen_at", "?, ?, ?, ?, ?", []string{"who", "seen_at"}),
		key, kind, ip, nullable(clip(who, 200)), nowTS()); err != nil {
		s.logger.Warn("remember an address for the country rules", "err", err)
		st.mu.Lock()
		delete(st.noted, key)
		st.mu.Unlock()
		return
	}
	if err := s.loadAccess(ctx); err != nil {
		s.logger.Warn("load the country rules", "err", err)
	}
}

func parsePrefixes(conf string) []netip.Prefix {
	var out []netip.Prefix
	for _, v := range strings.Split(conf, ",") {
		if p, err := parseIPOrPrefix(v); err == nil && strings.TrimSpace(v) != "" {
			out = append(out, p)
		}
	}
	return out
}

func (s *Server) accessAllow() []netip.Prefix {
	out := parsePrefixes(s.conf("access_allow_ips"))
	out = append(out, parsePrefixes(s.conf("portal_allow_ips"))...)
	return append(out, s.trustedProxies()...)
}

func (s *Server) accessPeers() []accessPeer {
	st := s.access()
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.peers
}

func (s *Server) accessRules() []accessRule {
	st := s.access()
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.rules
}

func (s *Server) ownSpec() accessSpec {
	for _, r := range s.accessRules() {
		if r.Kind == accessVisionary {
			return r.inForce(time.Now())
		}
	}
	return accessSpec{}
}

func (s *Server) accessRefuses(a netip.Addr) bool {
	spec := s.ownSpec()
	a = a.Unmap()
	if !spec.set() || accessOff() || !publicAddr(a) || cgnatRange.Contains(a) || ownAddr(a) {
		return false
	}
	for _, p := range s.accessAllow() {
		if p.Contains(a) {
			return false
		}
	}
	for _, p := range s.accessPeers() {
		if p.IP == a.String() {
			return false
		}
	}
	return s.geoEnabled() && s.refuses(spec, s.lookupIP(a.String()))
}

func (s *Server) hostAccess(host, have string) *agentapi.Access {
	now := time.Now()
	var rules []accessRule
	trial := 0
	for _, r := range s.accessRules() {
		if r.Kind == accessVisionary || r.Host != host || accessOff() || !r.inForce(now).set() {
			continue
		}
		rules = append(rules, r)
		if r.onTrial(now) {
			left := max(1, int(r.until.Sub(now).Seconds()))
			if trial == 0 || left < trial {
				trial = left
			}
		}
	}
	if len(rules) == 0 {
		return &agentapi.Access{Version: "none", Same: have == "none"}
	}
	ids, ranges := make([]string, len(rules)), make([][]netip.Prefix, len(rules))
	for i, r := range rules {
		var ready bool
		if ranges[i], ids[i], ready = s.specRanges(r.inForce(now)); !ready {
			return nil
		}
	}
	var allow []string
	for _, p := range s.accessAllow() {
		allow = append(allow, p.String())
	}
	for _, p := range s.accessPeers() {
		allow = append(allow, p.IP)
	}
	for _, a := range ownPublicAddrs() {
		allow = append(allow, a.String())
	}
	slices.Sort(allow)
	allow = slices.Compact(allow)
	h := sha256.New()
	fmt.Fprintln(h, allow)
	for i, r := range rules {
		spec := r.inForce(now)
		fmt.Fprintln(h, r.ID, r.Container, spec.Mode, spec.Countries, canonicalRegions(spec.Areas), ids[i])
	}
	out := &agentapi.Access{TrialS: trial, Version: hex.EncodeToString(h.Sum(nil)[:8])}
	if out.Version == have {
		out.Same = true
		return out
	}
	out.Allow = allow
	for i, r := range rules {
		ar := agentapi.AccessRule{ID: r.ID, Container: r.Container, Only: r.inForce(now).Mode == "only"}
		for _, p := range ranges[i] {
			ar.Ranges = append(ar.Ranges, p.String())
		}
		out.Rules = append(out.Rules, ar)
	}
	return out
}

func ownPublicAddrs() []netip.Addr {
	var out []netip.Addr
	addrs, _ := net.InterfaceAddrs()
	for _, x := range addrs {
		if p, err := netip.ParsePrefix(x.String()); err == nil && publicAddr(p.Addr()) {
			out = append(out, p.Addr().Unmap())
		}
	}
	return out
}

func (s *Server) agentAccess(r *http.Request, poll agentapi.BlocksPoll) *agentapi.Access {
	ctx := r.Context()
	s.noteAccessPeer(ctx, "agent", s.auth.clientIP(r), poll.Host)
	st := agentapi.AccessState{}
	if poll.Access != nil {
		st = *poll.Access
	}
	notes := ""
	if len(st.Notes) > 0 {
		raw, _ := json.Marshal(st.Notes)
		notes = string(raw)
	}
	if err := s.db.Exec(ctx, s.q.upsertRow("access_hosts", "host", "host, supported, version, ranges, error, notes, seen_at", "?, ?, ?, ?, ?, ?, ?",
		[]string{"supported", "version", "ranges", "error", "notes", "seen_at"}),
		poll.Host, boolInt(poll.Access != nil), clip(st.Version, 64), st.Ranges, nullable(clip(st.Error, 500)), nullable(clip(notes, 4000)), nowTS()); err != nil {
		s.logger.Warn("record a host's country rules", "err", err)
	}
	if poll.Access == nil {
		return nil
	}
	return s.hostAccess(poll.Host, st.Have)
}
