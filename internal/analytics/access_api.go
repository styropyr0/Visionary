package analytics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"
)

func (s *Server) accessRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/access", s.authed(s.handleAccess))
	mux.Handle("POST /api/access/check", s.authed(s.handleAccessCheck))
	mux.Handle("POST /api/access/pause", s.authed(s.handlePauseAccess))
	mux.Handle("POST /api/access/resume", s.authed(s.handleResumeAccess))
	mux.Handle("POST /api/access/rules", s.authed(s.handleSaveAccessRule))
	mux.Handle("POST /api/access/rules/{id}/confirm", s.authed(s.handleConfirmAccessRule))
	mux.Handle("POST /api/access/rules/{id}/undo", s.authed(s.handleUndoAccessRule))
	mux.Handle("DELETE /api/access/rules/{id}", s.authed(s.handleDeleteAccessRule))
}

// accessHostView is a machine rules can be set for. State is ok, old, off,
// unsupported or silent
type accessHostView struct {
	Host       string                `json:"host"`
	State      string                `json:"state"`
	Detail     string                `json:"detail,omitempty"`
	SeenAt     string                `json:"seen_at"`
	Ranges     int                   `json:"ranges"`
	Containers []accessContainerView `json:"containers"`

	version string
	err     string
	notes   map[int64]string
}

type accessContainerView struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

// accessRuleView adds how a rule is doing: State is applied, waiting, error or
// idle, and Undone a trial that ended without a confirmation
type accessRuleView struct {
	accessRule
	OnTrial bool   `json:"on_trial"`
	LeftS   int    `json:"left_s,omitempty"`
	Undone  bool   `json:"undone"`
	State   string `json:"state"`
	Detail  string `json:"detail,omitempty"`
}

func (s *Server) handleAccess(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "admin") || !s.requireAllServices(w, r) {
		return
	}
	s.writeAccess(w, r)
}

func (s *Server) writeAccess(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := s.loadAccess(ctx); err != nil {
		s.fail(w, err)
		return
	}
	hosts, err := s.accessHosts(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	now := time.Now()
	rules := []accessRuleView{}
	for _, ru := range s.accessRules() {
		rules = append(rules, s.viewAccessRule(ru, hosts, now))
	}
	out := map[string]any{
		"enabled": s.geoEnabled(), "off": accessOff(), "paused": s.accessPaused(), "rules": rules, "hosts": hosts,
		"allow": s.conf("access_allow_ips"), "peers": s.accessPeers(), "you": s.accessYou(r),
		"countries": []countryName{}, "preparing": false, "trial_s": int(accessTrial.Seconds()),
	}
	if s.geoEnabled() {
		idx, ready := s.countryRanges()
		out["preparing"] = !ready
		if ready {
			out["countries"] = idx.names
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) viewAccessRule(r accessRule, hosts []accessHostView, now time.Time) accessRuleView {
	v := accessRuleView{accessRule: r, OnTrial: r.onTrial(now), State: "applied"}
	v.Undone = r.Trial.set() && !v.OnTrial
	if v.OnTrial {
		v.LeftS = int(r.until.Sub(now).Seconds())
	}
	switch {
	case accessOff():
		v.State, v.Detail = "idle", "VISIONARY_ACCESS_RULES=false turns every country rule off."
		return v
	case r.Paused:
		v.State, v.Detail = "idle", "Paused"
		return v
	case !r.inForce(now).set():
		v.State = "idle"
		return v
	case !s.geoEnabled() && r.Kind == accessVisionary:
		v.State, v.Detail = "error", "The location database can't be read, so everyone is let in."
		return v
	case !s.geoEnabled():
		v.State, v.Detail = "error", "The location database can't be read. The machine keeps the ranges it has."
		return v
	case r.Kind == accessVisionary:
		return v
	}
	i := slices.IndexFunc(hosts, func(h accessHostView) bool { return h.Host == r.Host })
	if i < 0 {
		v.State, v.Detail = "error", "No agent has reported from this machine in the last day."
		return v
	}
	h := hosts[i]
	want := s.hostAccess(r.Host, h.version)
	switch {
	case h.State != "ok":
		v.State, v.Detail = "error", h.Detail
	case h.err != "":
		v.State, v.Detail = "error", h.err
	case want == nil:
		v.State, v.Detail = "waiting", "Working out which addresses are in there. This takes up to a minute."
	case !want.Same:
		v.State = "waiting"
	case h.notes[r.ID] != "":
		v.State, v.Detail = "idle", "Nothing to restrict: "+h.notes[r.ID]+"."
	}
	return v
}

func (s *Server) accessHosts(ctx context.Context) ([]accessHostView, error) {
	now := time.Now().UTC()
	day, quiet := now.Add(-24*time.Hour).Format(tsLayout), now.Add(-accessQuietAfter).Format(tsLayout)
	res, err := s.db.Query(ctx, `SELECT h.host, h.supported, h.version, h.ranges, h.error, h.notes, h.seen_at, b.backend, b.error AS why
FROM access_hosts h LEFT JOIN security_block_hosts b ON b.host = h.host WHERE h.seen_at >= ? ORDER BY h.host`, day)
	if err != nil {
		return nil, dbErr(err)
	}
	out := []accessHostView{}
	for _, row := range res.Rows {
		if len(row) != 9 {
			continue
		}
		h := accessHostView{Host: toString(row[0]), State: "ok", version: toString(row[2]), Ranges: toSmallInt(row[3]), err: toString(row[4]), SeenAt: toString(row[6]), Containers: []accessContainerView{}}
		if n := toString(row[5]); n != "" {
			_ = json.Unmarshal([]byte(n), &h.notes)
		}
		if toInt(row[1]) == 0 {
			switch toString(row[7]) {
			case "off":
				h.State, h.Detail = "off", "The agent's firewall is turned off on this machine (VISIONARY_AGENT_FIREWALL)."
			case "unsupported":
				h.State, h.Detail = "unsupported", "The agent can't change the firewall here: "+fallback(toString(row[8]), "it needs Linux")+"."
			default:
				h.State, h.Detail = "old", "The agent on this machine is too old. Update it to restrict by country."
			}
		}
		if h.State == "ok" && h.SeenAt < quiet {
			h.State, h.Detail = "silent", "The agent on this machine has stopped answering. It lifts its country rules when it stops, or after 15 minutes without Visionary."
		}
		out = append(out, h)
	}
	agents, err := s.db.Query(ctx, `SELECT host, last_seen FROM host_inventory WHERE last_seen >= ? ORDER BY host`, day)
	if err != nil {
		return nil, dbErr(err)
	}
	for _, row := range agents.Rows {
		name := toString(row[0])
		if name != "" && !slices.ContainsFunc(out, func(h accessHostView) bool { return h.Host == name }) {
			out = append(out, accessHostView{Host: name, State: "silent", Detail: "The agent on this machine hasn't asked for rules. Update it to restrict by country.", SeenAt: toString(row[1]), Containers: []accessContainerView{}})
		}
	}
	ctrs, err := s.db.Query(ctx, `SELECT host, name, state FROM access_containers WHERE seen_at >= ? ORDER BY host, name`, day)
	if err != nil {
		return nil, dbErr(err)
	}
	for _, row := range ctrs.Rows {
		for i := range out {
			if out[i].Host == toString(row[0]) {
				out[i].Containers = append(out[i].Containers, accessContainerView{toString(row[1]), toString(row[2])})
			}
		}
	}
	return out, nil
}

// accessYou is where the person asking is. Hidden means a proxy that isn't
// trusted sits in between, so their real address is unknown
type accessYou struct {
	IP      string  `json:"ip"`
	Country string  `json:"country"`
	Name    string  `json:"name"`
	Place   string  `json:"place"`
	Lat     float64 `json:"lat"`
	Lon     float64 `json:"lon"`
	Located bool    `json:"located"`
	Private bool    `json:"private"`
	Proxied bool    `json:"proxied"`
	Hidden  bool    `json:"hidden"`
}

func (s *Server) accessYou(r *http.Request) accessYou {
	y := accessYou{IP: s.auth.clientIP(r)}
	y.Proxied = r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("Forwarded") != "" || r.Header.Get("X-Real-Ip") != ""
	y.Hidden = y.Proxied && !s.auth.trustProxy()
	if a, err := netip.ParseAddr(y.IP); err == nil {
		y.Private = !publicAddr(a)
		g := s.lookupIP(y.IP)
		y.Country, y.Name, y.Place, y.Lat, y.Lon, y.Located = g.Country, g.CountryName, g.place(), g.Lat, g.Lon, g.HasLoc
	}
	return y
}

func (s *Server) checkAccessLockout(r *http.Request, spec accessSpec, allow []netip.Prefix) error {
	y := s.accessYou(r)
	if y.Hidden {
		return errors.New("Visionary is behind a proxy it isn't set to trust, so it can't see where you are and might lock you out. Turn on Behind a trusted proxy in Settings → Server → Sessions first")
	}
	for _, ip := range []string{y.IP, peerIP(r)} {
		a, err := netip.ParseAddr(ip)
		if err != nil {
			continue
		}
		a = a.Unmap()
		if !publicAddr(a) || cgnatRange.Contains(a) || ownAddr(a) || slices.ContainsFunc(allow, func(p netip.Prefix) bool { return p.Contains(a) }) {
			continue
		}
		g := s.lookupIP(a.String())
		if !s.refuses(spec, g) {
			continue
		}
		if len(spec.Areas) > 0 {
			return fmt.Errorf("this would lock you out: you are on %s in %s. Change the area, or add your address to Always allowed first", a, fallback(g.place(), "an unknown place"))
		}
		return fmt.Errorf("this would lock you out: you are on %s in %s. Leave that country in, or add your address to Always allowed first", a, fallback(g.CountryName, "an unknown country"))
	}
	return nil
}

func (s *Server) handleAccessCheck(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "admin") || !s.requireAllServices(w, r) {
		return
	}
	var body struct {
		IP string `json:"ip"`
		accessSpec
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	raw, _ := json.Marshal(body.Areas)
	if len(body.Areas) > 0 {
		if _, err := parseRegions(string(raw)); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	a, err := netip.ParseAddr(fallback(strings.TrimSpace(body.IP), s.auth.clientIP(r)))
	if err != nil {
		writeError(w, http.StatusBadRequest, "not an IP address")
		return
	}
	a = a.Unmap()
	g := s.lookupIP(a.String())
	allowed := slices.ContainsFunc(s.accessAllow(), func(p netip.Prefix) bool { return p.Contains(a) }) ||
		slices.ContainsFunc(s.accessPeers(), func(p accessPeer) bool { return p.IP == a.String() })
	refused, why := false, ""
	switch {
	case !publicAddr(a) || cgnatRange.Contains(a) || ownAddr(a):
		why = "private addresses and this server always get in"
	case allowed:
		why = "it is always allowed"
	case len(body.Areas) > 0 && g.Country == "" && g.vague():
		why = "the location database doesn't know where it is"
	case len(body.Areas) > 0 && g.vague() && body.Mode == "only":
		why = "the location database only knows its country, so it gets in if your areas cover any place there"
	case len(body.Areas) > 0 && g.vague():
		why = "the location database only knows its country, so it never counts as inside an area"
	}
	if !allowed && publicAddr(a) && !cgnatRange.Contains(a) && !ownAddr(a) {
		refused = s.refuses(body.accessSpec, g)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ip": a.String(), "place": fallback(g.place(), g.CountryName), "lat": g.Lat, "lon": g.Lon, "located": g.HasLoc, "refused": refused, "why": why})
}

func (s *Server) accessWho(r *http.Request) string {
	if sess := sessionFrom(r); sess != nil {
		return fallback(sess.Name, sess.Handle)
	}
	return ""
}

func (s *Server) handleSaveAccessRule(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "admin") || !s.requireAllServices(w, r) {
		return
	}
	var body struct {
		Kind      string `json:"kind"`
		Host      string `json:"host"`
		Container string `json:"container"`
		accessSpec
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	rule := accessRule{Kind: body.Kind, Host: strings.TrimSpace(body.Host), Container: strings.TrimSpace(body.Container), Trial: body.accessSpec}
	if err := s.loadAccess(r.Context()); err != nil {
		s.fail(w, err)
		return
	}
	if s.accessPaused() {
		writeError(w, http.StatusConflict, "the rules are paused: resume them first")
		return
	}
	if status, err := s.checkAccessRule(r, &rule); err != nil {
		writeError(w, status, err.Error())
		return
	}
	if err := s.saveAccessRule(r, rule); err != nil {
		s.fail(w, err)
		return
	}
	s.noteAccessPeer(r.Context(), "admin", s.auth.clientIP(r), s.accessWho(r))
	s.writeAccess(w, r)
}

func (s *Server) accessPaused() bool {
	return slices.ContainsFunc(s.accessRules(), func(r accessRule) bool { return r.Paused })
}

func (s *Server) handlePauseAccess(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "admin") || !s.requireAllServices(w, r) {
		return
	}
	if err := s.db.Exec(r.Context(), `UPDATE access_rules SET paused = 1, trial_until = CASE WHEN trial_until > ? THEN ? ELSE trial_until END`, nowTS(), nowTS()); err != nil {
		s.fail(w, dbErr(err))
		return
	}
	s.audit(r, "access.paused", "", nil)
	s.writeAccess(w, r)
}

func (s *Server) handleResumeAccess(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "admin") || !s.requireAllServices(w, r) {
		return
	}
	if err := s.loadAccess(r.Context()); err != nil {
		s.fail(w, err)
		return
	}
	for _, ru := range s.accessRules() {
		if !ru.Confirmed.set() {
			continue
		}
		if err := s.checkAccessLockout(r, ru.Confirmed, s.accessAllow()); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("the rules stay paused. With the rule for %s, %s", ru.target(), err))
			return
		}
	}
	s.noteAccessPeer(r.Context(), "admin", s.auth.clientIP(r), s.accessWho(r))
	if err := s.db.Exec(r.Context(), `UPDATE access_rules SET paused = 0`); err != nil {
		s.fail(w, dbErr(err))
		return
	}
	s.audit(r, "access.resumed", "", nil)
	s.writeAccess(w, r)
}

func (s *Server) checkAccessRule(r *http.Request, rule *accessRule) (int, error) {
	switch {
	case rule.Kind == accessVisionary:
		rule.Host, rule.Container = "", ""
	case rule.Kind == accessHost && instanceName.MatchString(rule.Host):
		rule.Container = ""
	case rule.Kind == accessContainer && instanceName.MatchString(rule.Host) && instanceName.MatchString(rule.Container):
	default:
		return http.StatusBadRequest, errors.New("choose Visionary, a machine or a container")
	}
	spec := &rule.Trial
	if spec.Mode != "block" && spec.Mode != "only" {
		return http.StatusBadRequest, errors.New("choose whether to block these places or allow only them")
	}
	if !s.geoEnabled() {
		return http.StatusBadRequest, errors.New("set a location database first: without one no address can be placed")
	}
	spec.Open = spec.Open && rule.Kind == accessVisionary
	idx, ready := s.countryRanges()
	if !ready {
		return http.StatusServiceUnavailable, errors.New("the location database is still being read: try again in a moment")
	}
	if len(spec.Areas) > 0 {
		if len(spec.Countries) > 0 {
			return http.StatusBadRequest, errors.New("choose countries or draw areas, not both")
		}
		raw, _ := json.Marshal(spec.Areas)
		shapes, err := parseRegions(string(raw))
		if err != nil {
			return http.StatusBadRequest, err
		}
		spec.Countries, spec.Areas = []string{}, shapes
		if err := idx.leavesAnyone(*spec); err != nil {
			return http.StatusBadRequest, err
		}
		if err := s.checkAccessLockout(r, *spec, s.accessAllow()); err != nil {
			return http.StatusBadRequest, err
		}
		if rule.Kind != accessVisionary {
			s.areaRanges(*spec)
		}
		return 0, nil
	}
	codes := []string{}
	v4 := false
	for _, c := range spec.Countries {
		c = strings.ToUpper(strings.TrimSpace(c))
		if len(idx.ranges[c]) == 0 {
			return http.StatusBadRequest, fmt.Errorf("the location database has no addresses for %q", clip(c, 8))
		}
		v4 = v4 || slices.ContainsFunc(idx.ranges[c], func(p netip.Prefix) bool { return p.Addr().Is4() })
		codes = append(codes, c)
	}
	if len(codes) == 0 {
		return http.StatusBadRequest, errors.New("choose at least one country, or draw an area")
	}
	if spec.Mode == "only" && !v4 {
		return http.StatusBadRequest, errors.New("the location database has no IPv4 addresses for these countries, so this would block almost everyone")
	}
	slices.Sort(codes)
	spec.Countries = slices.Compact(codes)
	if err := idx.leavesAnyone(*spec); err != nil {
		return http.StatusBadRequest, err
	}
	if err := s.checkAccessLockout(r, *spec, s.accessAllow()); err != nil {
		return http.StatusBadRequest, err
	}
	return 0, nil
}

func (s *Server) saveAccessRule(r *http.Request, rule accessRule) error {
	ctx := r.Context()
	if err := s.loadAccess(ctx); err != nil {
		return err
	}
	who, codes := nullable(s.accessWho(r)), strings.Join(rule.Trial.Countries, ",")
	until := time.Now().UTC().Add(accessTrial).Format(tsLayout)
	old := int64(0)
	for _, o := range s.accessRules() {
		if o.Kind == rule.Kind && o.Host == rule.Host && o.Container == rule.Container {
			old = o.ID
		}
	}
	var err error
	if old != 0 {
		err = s.db.Exec(ctx, `UPDATE access_rules SET updated_at = ?, updated_by = ?, trial_mode = ?, trial_countries = ?, trial_areas = ?, trial_stay_open = ?, trial_until = ? WHERE id = ?`,
			nowTS(), who, rule.Trial.Mode, codes, nullable(canonicalRegions(rule.Trial.Areas)), boolInt(rule.Trial.Open), until, old)
	} else {
		err = s.db.Exec(ctx, `INSERT INTO access_rules (created_at, updated_at, updated_by, kind, host, container, trial_mode, trial_countries, trial_areas, trial_stay_open, trial_until) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			nowTS(), nowTS(), who, rule.Kind, nullable(rule.Host), nullable(rule.Container), rule.Trial.Mode, codes, nullable(canonicalRegions(rule.Trial.Areas)), boolInt(rule.Trial.Open), until)
	}
	if err != nil {
		return dbErr(err)
	}
	s.audit(r, "access.rule_tried", rule.target(), rule.Trial.summary())
	return s.loadAccess(ctx)
}

func (r accessRule) target() string {
	switch r.Kind {
	case accessHost:
		return r.Host
	case accessContainer:
		return r.Host + "/" + r.Container
	}
	return "Visionary"
}

func (s *Server) accessRuleFrom(w http.ResponseWriter, r *http.Request) (accessRule, bool) {
	if !s.require(w, r, "admin") || !s.requireAllServices(w, r) {
		return accessRule{}, false
	}
	id, ok := pathID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid rule id")
		return accessRule{}, false
	}
	if err := s.loadAccess(r.Context()); err != nil {
		s.fail(w, err)
		return accessRule{}, false
	}
	for _, ru := range s.accessRules() {
		if ru.ID == id {
			return ru, true
		}
	}
	writeError(w, http.StatusNotFound, "rule not found")
	return accessRule{}, false
}

func (s *Server) handleConfirmAccessRule(w http.ResponseWriter, r *http.Request) {
	ru, ok := s.accessRuleFrom(w, r)
	if !ok {
		return
	}
	now := time.Now()
	if !ru.onTrial(now) {
		writeError(w, http.StatusConflict, "the trial is over and the rule was undone: try it again")
		return
	}
	if err := s.checkAccessLockout(r, ru.Trial, s.accessAllow()); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if ru.Kind != accessVisionary {
		hosts, err := s.accessHosts(r.Context())
		if err != nil {
			s.fail(w, err)
			return
		}
		if v := s.viewAccessRule(ru, hosts, now); v.State == "waiting" || v.State == "error" {
			writeError(w, http.StatusConflict, fallback(v.Detail, "the machine hasn't applied the rule yet: wait until it has, then check you can still get in"))
			return
		}
	}
	if err := s.db.Exec(r.Context(), `UPDATE access_rules SET mode = ?, countries = ?, areas = ?, stay_open = ?, trial_mode = NULL, trial_countries = NULL, trial_areas = NULL, trial_until = NULL, updated_at = ? WHERE id = ? AND trial_until = ?`,
		ru.Trial.Mode, strings.Join(ru.Trial.Countries, ","), nullable(canonicalRegions(ru.Trial.Areas)), boolInt(ru.Trial.Open), nowTS(), ru.ID, ru.until.Format(tsLayout)); err != nil {
		s.fail(w, dbErr(err))
		return
	}
	s.audit(r, "access.rule_confirmed", ru.target(), ru.Trial.summary())
	s.writeAccess(w, r)
}

func (s *Server) handleUndoAccessRule(w http.ResponseWriter, r *http.Request) {
	ru, ok := s.accessRuleFrom(w, r)
	if !ok {
		return
	}
	stmt := `DELETE FROM access_rules WHERE id = ?`
	if ru.Confirmed.set() {
		stmt = `UPDATE access_rules SET trial_mode = NULL, trial_countries = NULL, trial_areas = NULL, trial_until = NULL WHERE id = ?`
	}
	if err := s.db.Exec(r.Context(), stmt, ru.ID); err != nil {
		s.fail(w, dbErr(err))
		return
	}
	s.audit(r, "access.rule_undone", ru.target(), ru.Trial.summary())
	s.writeAccess(w, r)
}

func (s *Server) handleDeleteAccessRule(w http.ResponseWriter, r *http.Request) {
	ru, ok := s.accessRuleFrom(w, r)
	if !ok {
		return
	}
	if err := s.db.Exec(r.Context(), `DELETE FROM access_rules WHERE id = ?`, ru.ID); err != nil {
		s.fail(w, dbErr(err))
		return
	}
	s.audit(r, "access.rule_removed", ru.target(), ru.Confirmed.summary())
	s.writeAccess(w, r)
}

func (s *Server) checkAccessAllow(r *http.Request, conf func(string) string) error {
	var allow []netip.Prefix
	for _, k := range []string{"access_allow_ips", "portal_allow_ips", "trusted_proxy_ranges"} {
		allow = append(allow, parsePrefixes(conf(k))...)
	}
	now := time.Now()
	for _, ru := range s.accessRules() {
		spec := ru.inForce(now)
		if !spec.set() || !s.geoEnabled() {
			continue
		}
		if err := s.checkAccessLockout(r, spec, allow); err != nil {
			return fmt.Errorf("with the country rule for %s, %w", ru.target(), err)
		}
	}
	return nil
}
