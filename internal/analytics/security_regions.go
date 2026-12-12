package analytics

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
)

// Regions Visionary may be reached from, drawn on a map in Settings.
//
// An address is placed with the location database on the server (Settings →
// Server → Threat intelligence), never with anything the browser says, so the
// only way to look like you are somewhere else is to really connect from
// there: through a VPN or a proxy. Forwarded headers count only from the
// trusted proxies, as for every other address check.
//
// A request passes when any of these holds:
//   - it comes from the server itself (loopback, or one of its own addresses)
//     or from a private address, which no location can describe;
//   - it matches portal_allow_ips;
//   - its place lies inside a drawn area, and the database is sure enough of
//     that place (an address placed only by country sits at the country's
//     centre, so it never counts as being inside a small area).
//
// With the location database closed the check can't judge, so it lets
// requests through rather than lock everyone out; Settings says so.

const (
	regionMaxShapes = 50
	regionMaxPoints = 200
	// regionMaxAccuracyKm is the widest accuracy radius still trusted.
	regionMaxAccuracyKm = 500
)

type regionShape struct {
	Name   string       `json:"name,omitempty"`
	Type   string       `json:"type"` // circle or polygon
	Lat    float64      `json:"lat,omitempty"`
	Lon    float64      `json:"lon,omitempty"`
	Km     float64      `json:"km,omitempty"`
	Points [][2]float64 `json:"points,omitempty"` // [lat, lon]
}

func (r regionShape) contains(lat, lon float64) bool {
	if r.Type == "circle" {
		return distanceKm(r.Lat, r.Lon, lat, lon) <= r.Km
	}
	in := false
	p := r.Points
	for i, j := 0, len(p)-1; i < len(p); j, i = i, i+1 {
		if (p[i][0] > lat) != (p[j][0] > lat) && lon < (p[j][1]-p[i][1])*(lat-p[i][0])/(p[j][0]-p[i][0])+p[i][1] {
			in = !in
		}
	}
	return in
}

// parseRegions reads and checks the stored value; empty means no limit.
func parseRegions(v string) ([]regionShape, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, nil
	}
	var shapes []regionShape
	if err := json.Unmarshal([]byte(v), &shapes); err != nil {
		return nil, fmt.Errorf("regions must be a list of areas")
	}
	if len(shapes) > regionMaxShapes {
		return nil, fmt.Errorf("at most %d areas", regionMaxShapes)
	}
	okCoord := func(lat, lon float64) bool { return lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180 }
	for i := range shapes {
		sh := &shapes[i]
		if len(sh.Name) > 80 {
			sh.Name = sh.Name[:80]
		}
		switch sh.Type {
		case "circle":
			if !okCoord(sh.Lat, sh.Lon) || !(sh.Km >= 1 && sh.Km <= 20000) {
				return nil, fmt.Errorf("a circle needs a place on Earth and a radius of 1 to 20000 km")
			}
			sh.Points = nil
		case "polygon":
			if len(sh.Points) < 3 || len(sh.Points) > regionMaxPoints {
				return nil, fmt.Errorf("an area needs 3 to %d corners", regionMaxPoints)
			}
			for _, p := range sh.Points {
				if !okCoord(p[0], p[1]) {
					return nil, fmt.Errorf("a corner is not a place on Earth")
				}
			}
			sh.Lat, sh.Lon, sh.Km = 0, 0, 0
		default:
			return nil, fmt.Errorf("an area is a circle or a polygon")
		}
	}
	return shapes, nil
}

// canonical is the stored form of a valid value.
func canonicalRegions(shapes []regionShape) string {
	if len(shapes) == 0 {
		return ""
	}
	b, _ := json.Marshal(shapes)
	return string(b)
}

type regionCache struct {
	mu     sync.Mutex
	conf   string
	shapes []regionShape
}

var regionCaches sync.Map // *Server -> *regionCache

func (s *Server) regionShapes() []regionShape {
	v, _ := regionCaches.LoadOrStore(s, &regionCache{})
	c := v.(*regionCache)
	conf := s.conf("portal_regions")
	c.mu.Lock()
	defer c.mu.Unlock()
	if conf != c.conf {
		c.conf = conf
		c.shapes, _ = parseRegions(conf) // a bad stored value limits nobody
	}
	return c.shapes
}

// ownAddr reports whether a is one of this machine's addresses.
func ownAddr(a netip.Addr) bool {
	a = a.Unmap()
	if a.IsLoopback() {
		return true
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, x := range addrs {
		if p, err := netip.ParsePrefix(x.String()); err == nil && p.Addr().Unmap() == a {
			return true
		}
	}
	return false
}

// regionVerdict is what the regions say about one address.
type regionVerdict struct {
	Allowed bool    `json:"allowed"`
	Reason  string  `json:"reason"`
	Place   string  `json:"place,omitempty"`
	Lat     float64 `json:"lat,omitempty"`
	Lon     float64 `json:"lon,omitempty"`
	Radius  uint    `json:"accuracy_km,omitempty"`
	Located bool    `json:"located"`
}

func (s *Server) regionCheck(a netip.Addr, shapes []regionShape) regionVerdict {
	a = a.Unmap()
	switch {
	case len(shapes) == 0:
		return regionVerdict{Allowed: true, Reason: "No regions are set."}
	case ownAddr(a):
		return regionVerdict{Allowed: true, Reason: "This server's own address is always allowed."}
	case !publicAddr(a):
		return regionVerdict{Allowed: true, Reason: "A private address has no place on a map, so it is always allowed."}
	case !s.geoEnabled():
		return regionVerdict{Allowed: true, Reason: "No location database is open, so places can't be judged and everything is let through."}
	}
	g := s.lookupIP(a.String())
	v := regionVerdict{Place: g.place(), Lat: g.Lat, Lon: g.Lon, Radius: g.Accuracy, Located: g.HasLoc}
	switch {
	case !g.HasLoc:
		v.Reason = "The location database doesn't know where this address is."
	case g.Accuracy > regionMaxAccuracyKm:
		v.Reason = fmt.Sprintf("The location database only places this address within %d km, too vague to trust.", g.Accuracy)
	default:
		for _, sh := range shapes {
			if sh.contains(g.Lat, g.Lon) {
				v.Allowed, v.Reason = true, "Inside a region."
				return v
			}
		}
		v.Reason = "Outside every region."
	}
	return v
}

// regionsAdmit is the portal guard's question: may this address in?
func (s *Server) regionsAdmit(a netip.Addr) (bool, regionVerdict) {
	v := s.regionCheck(a, s.regionShapes())
	return v.Allowed, v
}

// checkRegionLockout refuses a regions value that would shut out the admin
// saving it.
func (s *Server) checkRegionLockout(r *http.Request, shapes []regionShape, allowConf string) error {
	if len(shapes) == 0 {
		return nil
	}
	if !s.geoEnabled() {
		return fmt.Errorf("Regions need a location database: set one under Threat intelligence first, and save that before the regions.")
	}
	a, err := netip.ParseAddr(s.auth.clientIP(r))
	if err != nil {
		return nil
	}
	for _, v := range strings.Split(allowConf, ",") {
		if p, err := parseIPOrPrefix(v); err == nil && strings.TrimSpace(v) != "" && p.Contains(a.Unmap()) {
			return nil
		}
	}
	if v := s.regionCheck(a, shapes); !v.Allowed {
		who := a.String()
		if v.Place != "" {
			who += " (" + v.Place + ")"
		}
		return fmt.Errorf("Your own address %s would be locked out: %s Draw an area around where you are, or add your address to Allow Visionary only from.", who, strings.ToLower(v.Reason[:1])+v.Reason[1:])
	}
	return nil
}

// handleRegionCheck answers the map: where is this address (default: the
// caller's) and would the drawn areas let it in?
func (s *Server) handleRegionCheck(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "admin") {
		return
	}
	var body struct {
		IP     string        `json:"ip"`
		Shapes []regionShape `json:"shapes"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	raw, _ := json.Marshal(body.Shapes)
	shapes, err := parseRegions(string(raw))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ip, own := strings.TrimSpace(body.IP), false
	if ip == "" {
		ip, own = s.auth.clientIP(r), true
	}
	a, err := netip.ParseAddr(ip)
	if err != nil {
		writeError(w, http.StatusBadRequest, "not an IP address")
		return
	}
	v := s.regionCheck(a, shapes)
	if len(shapes) == 0 {
		v.Reason = "Draw an area to see the verdict."
	}
	writeJSON(w, http.StatusOK, map[string]any{"ip": a.Unmap().String(), "own": own, "enabled": s.geoEnabled(), "verdict": v})
}
