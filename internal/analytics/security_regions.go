package analytics

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"
)

// Areas drawn on a map, for the rules on the Access page. An address is placed
// with the location database on the server, never with anything the browser says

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

func inRegions(shapes []regionShape, lat, lon float64) bool {
	return slices.ContainsFunc(shapes, func(sh regionShape) bool { return sh.contains(lat, lon) })
}

// regionMoved marks that the regions once drawn in Settings are an access rule.
// The old value stays for replicas that still run an older version
const regionMoved = "portal_regions_moved"

func (s *Server) moveRegions(ctx context.Context, conf map[string]string) error {
	shapes, _ := parseRegions(conf["portal_regions"])
	if len(shapes) == 0 || conf[regionMoved] != "" {
		return nil
	}
	if first, err := s.claimOnce(ctx, "access:regions", time.Minute); err != nil || !first {
		return err
	}
	if err := s.loadAccess(ctx); err != nil {
		return err
	}
	if !slices.ContainsFunc(s.accessRules(), func(r accessRule) bool { return r.Kind == accessVisionary }) {
		if err := s.db.Exec(ctx, `INSERT INTO access_rules (created_at, updated_at, updated_by, kind, mode, areas, stay_open) VALUES (?, ?, ?, ?, 'only', ?, 1)`,
			nowTS(), nowTS(), "Settings", accessVisionary, canonicalRegions(shapes)); err != nil {
			return dbErr(err)
		}
	}
	set := map[string]string{settingConfig + regionMoved: "true"}
	if only := conf["portal_allow_ips"]; strings.TrimSpace(only) != "" {
		both := strings.Trim(conf["access_allow_ips"]+", "+only, ", ")
		conf["access_allow_ips"], conf["portal_allow_ips"] = both, ""
		set[settingConfig+"access_allow_ips"], set[settingConfig+"portal_allow_ips"] = both, ""
	}
	if err := s.writeSettings(ctx, set); err != nil {
		return err
	}
	conf[regionMoved] = "true"
	s.logger.Info("the regions drawn in Settings are now a rule on the Access page")
	return s.loadAccess(ctx)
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
