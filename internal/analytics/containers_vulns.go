package analytics

import (
	"cmp"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/styropyr0/visionary/internal/agentapi"
)

// Known vulnerabilities of the system packages in container images. The agent
// lists the packages; osv.dev, which the Security page already asks about the
// services' own packages, says what is wrong with them.

const (
	imageVulnsEvery  = 24 * time.Hour
	imageVulnsKept   = 300  // per image, the worst ones
	imageVulnFetches = 3000 // details read per image
	vulnCacheMax     = 20000
)

type imageVuln struct {
	ID       string `json:"id"`
	OSV      string `json:"osv"`
	Package  string `json:"package"`
	Version  string `json:"version"`
	Severity string `json:"severity"` // critical, high, medium, low or unknown
	Fixed    string `json:"fixed,omitempty"`
	Summary  string `json:"summary,omitempty"`
}

var vulnRank = map[string]int{"critical": 4, "high": 3, "medium": 2, "low": 1}

// imageVulnLoop checks new package lists within minutes and the rest daily
func (s *Server) imageVulnLoop(ctx context.Context) {
	cache := map[string]*osvVuln{}
	timer := time.NewTimer(time.Minute)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if s.confBool("security_osv") {
			if len(cache) > vulnCacheMax {
				cache = map[string]*osvVuln{}
			}
			if err := s.checkImageVulns(ctx, &http.Client{Timeout: 60 * time.Second}, osvURL, cache); err != nil && ctx.Err() == nil {
				s.logger.Warn("container image vulnerability check", "err", err)
			}
		}
		timer.Reset(5 * time.Minute)
	}
}

// checkImageVulns looks up every package list not checked for a day, once
// however many hosts run the image
func (s *Server) checkImageVulns(ctx context.Context, client *http.Client, base string, cache map[string]*osvVuln) error {
	due := time.Now().UTC().Add(-imageVulnsEvery).Format(tsLayout)
	res, err := s.db.Query(ctx, `SELECT packages_hash, MAX(ecosystem) FROM container_images
WHERE packages_hash IS NOT NULL AND (vulns_checked IS NULL OR vulns_checked < ? OR vulns_hash IS NULL OR vulns_hash <> packages_hash)
GROUP BY packages_hash LIMIT 50`, due)
	if err != nil {
		if missingTable(err, "container_images") {
			return nil
		}
		return dbErr(err)
	}
	for _, row := range res.Rows {
		hash, ecosystem := toString(row[0]), toString(row[1])
		one, err := s.db.Query(ctx, `SELECT packages FROM container_images WHERE packages_hash = ? LIMIT 1`, hash)
		if err != nil {
			return dbErr(err)
		}
		var pkgs []agentapi.ImagePackage
		if len(one.Rows) == 0 || json.Unmarshal([]byte(toString(one.Rows[0][0])), &pkgs) != nil {
			continue
		}
		vulns, err := lookupImageVulns(ctx, client, base, ecosystem, pkgs, cache)
		if err != nil {
			return err
		}
		counts := map[string]int{"total": len(vulns)}
		for _, v := range vulns {
			counts[v.Severity]++
			if v.Fixed != "" {
				counts["fixable"]++
			}
		}
		list, _ := json.Marshal(head(vulns, imageVulnsKept))
		sums, _ := json.Marshal(counts)
		if err := s.db.Exec(ctx, `UPDATE container_images SET vulns = ?, vuln_counts = ?, vulns_hash = ?, vulns_checked = ? WHERE packages_hash = ?`,
			string(list), string(sums), hash, nowTS(), hash); err != nil {
			return dbErr(err)
		}
	}
	return nil
}

// lookupImageVulns is what osv.dev knows about pkgs, the worst first
func lookupImageVulns(ctx context.Context, client *http.Client, base, ecosystem string, pkgs []agentapi.ImagePackage, cache map[string]*osvVuln) ([]imageVuln, error) {
	type query struct {
		Package struct {
			Ecosystem string `json:"ecosystem"`
			Name      string `json:"name"`
		} `json:"package"`
		Version   string `json:"version"`
		PageToken string `json:"page_token,omitempty"`
	}
	type ask struct {
		pkg   agentapi.ImagePackage
		token string
	}
	var asks []ask
	for _, p := range pkgs {
		// Kernel headers carry every kernel CVE, but a container runs the
		// host's kernel
		if p.Name == "linux" || p.Name == "linux-headers" {
			continue
		}
		asks = append(asks, ask{pkg: p})
	}
	type hit struct {
		pkg agentapi.ImagePackage
		id  string
	}
	var hits []hit
	for pages := 0; len(asks) > 0 && pages < 50; pages++ {
		chunk := asks[:min(1000, len(asks))]
		asks = asks[len(chunk):]
		qs := make([]query, len(chunk))
		for i, a := range chunk {
			qs[i].Package.Ecosystem, qs[i].Package.Name, qs[i].Version, qs[i].PageToken = ecosystem, a.pkg.Name, a.pkg.Version, a.token
		}
		var out struct {
			Results []struct {
				Vulns []struct {
					ID string `json:"id"`
				} `json:"vulns"`
				Next string `json:"next_page_token"`
			} `json:"results"`
		}
		if err := osvCall(ctx, client, http.MethodPost, base+"/querybatch", map[string]any{"queries": qs}, &out); err != nil {
			return nil, err
		}
		for i, r := range out.Results {
			if i >= len(chunk) {
				break
			}
			for _, v := range r.Vulns {
				hits = append(hits, hit{chunk[i].pkg, v.ID})
			}
			if r.Next != "" {
				asks = append(asks, ask{chunk[i].pkg, r.Next})
			}
		}
	}

	var missing []string
	asked := map[string]bool{}
	for _, h := range hits {
		if cache[h.id] == nil && !asked[h.id] && len(missing) < imageVulnFetches {
			asked[h.id] = true
			missing = append(missing, h.id)
		}
	}
	got := make([]*osvVuln, len(missing))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(8)
	for i, id := range missing {
		g.Go(func() error {
			v := &osvVuln{}
			if osvCall(gctx, client, http.MethodGet, base+"/vulns/"+url.PathEscape(id), nil, v) == nil {
				got[i] = v
			}
			return gctx.Err()
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	for i, id := range missing {
		if got[i] != nil {
			cache[id] = got[i]
		}
	}

	// The same CVE comes as the distribution's record and in its advisories
	best := map[string]imageVuln{}
	for _, h := range hits {
		v := cache[h.id]
		if v == nil {
			v = &osvVuln{ID: h.id}
		}
		iv := imageVuln{ID: vulnName(v, h.id), OSV: h.id, Package: h.pkg.Name, Version: h.pkg.Version,
			Severity: vulnSeverity(v), Fixed: distroFix(v, ecosystem, h.pkg.Name), Summary: clip(v.Summary, 200)}
		key := iv.ID + "\x00" + iv.Package + "\x00" + iv.Version
		if was, ok := best[key]; ok {
			if vulnRank[was.Severity] > vulnRank[iv.Severity] {
				iv.Severity = was.Severity
			}
			iv.Fixed, iv.Summary = fallback(iv.Fixed, was.Fixed), fallback(iv.Summary, was.Summary)
		}
		best[key] = iv
	}
	out := make([]imageVuln, 0, len(best))
	for _, v := range best {
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b imageVuln) int {
		return cmp.Or(vulnRank[b.Severity]-vulnRank[a.Severity], boolInt(b.Fixed != "")-boolInt(a.Fixed != ""),
			strings.Compare(a.Package, b.Package), strings.Compare(b.ID, a.ID))
	})
	return out, nil
}

var cveID = regexp.MustCompile(`CVE-\d{4}-\d+`)

// vulnName is the CVE behind a record like DEBIAN-CVE-2024-1234, when it is
// about a single one
func vulnName(v *osvVuln, id string) string {
	if c := cveID.FindString(id); c != "" {
		return c
	}
	cves := map[string]bool{}
	for _, a := range append(slices.Clone(v.Aliases), v.Upstream...) {
		if c := cveID.FindString(a); c != "" {
			cves[c] = true
		}
	}
	if len(cves) == 1 {
		for c := range cves {
			return c
		}
	}
	return id
}

// distroFix is the version that fixes it in this release, "" when there is none yet
func distroFix(v *osvVuln, ecosystem, name string) string {
	for _, a := range v.Affected {
		if a.Package.Name != name || a.Package.Ecosystem != ecosystem {
			continue
		}
		for _, r := range a.Ranges {
			for _, e := range r.Events {
				if f := e["fixed"]; f != "" {
					return f
				}
			}
		}
	}
	return ""
}

func vulnSeverity(v *osvVuln) string {
	word := func(s string) string {
		switch strings.ToLower(s) {
		case "critical":
			return "critical"
		case "high":
			return "high"
		case "medium", "moderate":
			return "medium"
		case "low", "negligible", "minor":
			return "low"
		}
		return ""
	}
	if w := word(v.DatabaseSpecific.Severity); w != "" {
		return w
	}
	for _, sv := range v.Severity {
		if w := word(sv.Score); w != "" {
			return w
		}
		if score, ok := cvss3(sv.Score); ok {
			switch {
			case score >= 9:
				return "critical"
			case score >= 7:
				return "high"
			case score >= 4:
				return "medium"
			}
			return "low"
		}
	}
	return "unknown"
}

// cvss3 is the base score of a CVSS 3.x vector
func cvss3(vector string) (float64, bool) {
	if !strings.HasPrefix(vector, "CVSS:3") {
		return 0, false
	}
	m := map[string]string{}
	for _, p := range strings.Split(vector, "/") {
		if k, v, ok := strings.Cut(p, ":"); ok {
			m[k] = v
		}
	}
	changed := m["S"] == "C"
	weights := map[string]map[string]float64{
		"AV": {"N": 0.85, "A": 0.62, "L": 0.55, "P": 0.2},
		"AC": {"L": 0.77, "H": 0.44},
		"PR": {"N": 0.85, "L": 0.62, "H": 0.27},
		"UI": {"N": 0.85, "R": 0.62},
		"C":  {"H": 0.56, "L": 0.22, "N": 0}, "I": {"H": 0.56, "L": 0.22, "N": 0}, "A": {"H": 0.56, "L": 0.22, "N": 0},
	}
	if changed {
		weights["PR"] = map[string]float64{"N": 0.85, "L": 0.68, "H": 0.5}
	}
	w := map[string]float64{}
	for k, values := range weights {
		v, ok := values[m[k]]
		if !ok {
			return 0, false
		}
		w[k] = v
	}
	iss := 1 - (1-w["C"])*(1-w["I"])*(1-w["A"])
	impact := 6.42 * iss
	if changed {
		impact = 7.52*(iss-0.029) - 3.25*math.Pow(iss-0.02, 15)
	}
	if impact <= 0 {
		return 0, true
	}
	total := impact + 8.22*w["AV"]*w["AC"]*w["PR"]*w["UI"]
	if changed {
		total *= 1.08
	}
	// Rounded up to one decimal, through a string to drop float noise
	n, _ := strconv.ParseFloat(strconv.FormatFloat(math.Min(total, 10)*10, 'f', 4, 64), 64)
	return math.Ceil(n) / 10, true
}
