package analytics

import (
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"math/bits"
	"net/netip"
	"slices"
	"strings"
	"sync"

	"github.com/oschwald/maxminddb-golang"
)

type countryName struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// countryIndex is the location database turned around: the ranges of each
// country, as few prefixes as they fit in
type countryIndex struct {
	id     string
	ranges map[string][]netip.Prefix
	names  []countryName
	spots  []addrSpot
}

// addrSpot is a place in the location database and how many IPv4 addresses it has
type addrSpot struct {
	lat, lon float64
	country  string
	addrs    uint64
}

const accessLeastLeft = 0.01

func (idx *countryIndex) leavesAnyone(spec accessSpec) error {
	var in, all uint64
	if len(spec.Areas) > 0 {
		for _, p := range idx.spots {
			all += p.addrs
			if inRegions(spec.Areas, p.lat, p.lon) {
				in += p.addrs
			}
		}
	} else {
		for code, ranges := range idx.ranges {
			n := v4Count(ranges)
			all += n
			if slices.Contains(spec.Countries, code) {
				in += n
			}
		}
	}
	switch {
	case spec.Mode == "only" && in == 0:
		return errors.New("no known address is in there, so this would block everyone. Cover the places you want to let in")
	case spec.Mode == "block" && all > 0 && float64(all-in) < accessLeastLeft*float64(all):
		return errors.New("this would block almost the whole world. To let in only a few places, use Allow only these")
	}
	return nil
}

func v4Count(ranges []netip.Prefix) uint64 {
	var n uint64
	for _, p := range ranges {
		if p.Addr().Is4() {
			n += 1 << (32 - p.Bits())
		}
	}
	return n
}

type accessRanges struct {
	mu     sync.Mutex
	idx    *countryIndex
	busy   bool
	failed string

	reach      map[string]map[string]bool
	reachID    string
	areas      map[string]areaIndex
	areaBusy   bool
	areaFailed string
}

// areaIndex is the ranges the location database places inside drawn areas
type areaIndex struct {
	id     string
	ranges []netip.Prefix
}

func (s *Server) countryRanges() (*countryIndex, bool) {
	if !s.geoEnabled() {
		return nil, false
	}
	path, id := s.cityFile()
	c := &s.access().ranges
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.idx != nil && c.idx.id == id {
		return c.idx, true
	}
	if !c.busy && path != "" && c.failed != id {
		c.busy = true
		go func() {
			idx, err := readCountryRanges(path)
			c.mu.Lock()
			defer c.mu.Unlock()
			c.busy = false
			if err != nil {
				c.failed = id
				s.logger.Warn("read the country ranges", "err", err)
				return
			}
			idx.id, c.idx, c.failed = id, idx, ""
		}()
	}
	return c.idx, c.idx != nil
}

func readCountryRanges(path string) (*countryIndex, error) {
	spans := map[string][]addrSpan{}
	names := map[string]string{}
	type spot struct {
		lat, lon float64
		country  string
	}
	spots := map[spot]uint64{}
	err := eachNetwork(path, func(rec *struct {
		Country struct {
			ISO   string `maxminddb:"iso_code"`
			Names struct {
				EN string `maxminddb:"en"`
			} `maxminddb:"names"`
		} `maxminddb:"country"`
		Location struct {
			Lat *float64 `maxminddb:"latitude"`
			Lon *float64 `maxminddb:"longitude"`
			Acc uint     `maxminddb:"accuracy_radius"`
		} `maxminddb:"location"`
	}, p netip.Prefix) {
		if l := rec.Location; l.Lat != nil && l.Lon != nil && l.Acc <= regionMaxAccuracyKm && p.Addr().Is4() {
			spots[spot{*l.Lat, *l.Lon, rec.Country.ISO}] += 1 << (32 - p.Bits())
		}
		code := rec.Country.ISO
		if code == "" {
			return
		}
		if names[code] == "" {
			names[code] = rec.Country.Names.EN
		}
		spans[code] = joinSpan(spans[code], p)
	})
	if err != nil {
		return nil, err
	}
	if len(spans) == 0 {
		return nil, errors.New("the location database lists no countries")
	}
	idx := &countryIndex{ranges: make(map[string][]netip.Prefix, len(spans))}
	for code, list := range spans {
		idx.ranges[code] = spanPrefixes(list)
		idx.names = append(idx.names, countryName{code, fallback(names[code], code)})
	}
	idx.spots = make([]addrSpot, 0, len(spots))
	for at, n := range spots {
		idx.spots = append(idx.spots, addrSpot{at.lat, at.lon, at.country, n})
	}
	slices.SortFunc(idx.names, func(a, b countryName) int { return strings.Compare(a.Name, b.Name) })
	return idx, nil
}

type addrSpan struct{ from, to netip.Addr }

func joinSpan(list []addrSpan, p netip.Prefix) []addrSpan {
	if k := len(list) - 1; k >= 0 && list[k].to.Next() == p.Addr() {
		list[k].to = lastAddr(p)
		return list
	}
	return append(list, addrSpan{p.Addr(), lastAddr(p)})
}

func spanPrefixes(list []addrSpan) []netip.Prefix {
	var out []netip.Prefix
	for _, sp := range list {
		out = appendSpan(out, sp.from, sp.to)
	}
	return out
}

func eachNetwork[T any](path string, f func(*T, netip.Prefix)) error {
	r, err := maxminddb.Open(path)
	if err != nil {
		return err
	}
	defer r.Close()
	it := r.Networks(maxminddb.SkipAliasedNetworks)
	for it.Next() {
		var rec T
		n, err := it.Network(&rec)
		if err != nil {
			return err
		}
		a, ok := netip.AddrFromSlice(n.IP)
		if !ok {
			continue
		}
		ones, size := n.Mask.Size()
		if a.Is4In6() && size == 128 {
			ones -= 96
		}
		if p := netip.PrefixFrom(a.Unmap(), ones).Masked(); p.IsValid() {
			f(&rec, p)
		}
	}
	return it.Err()
}

// areaCountries are the countries with a known place inside the areas
func (s *Server) areaCountries(idx *countryIndex, shapes []regionShape) map[string]bool {
	key := canonicalRegions(shapes)
	c := &s.access().ranges
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.reachID != idx.id || len(c.reach) > 100 {
		c.reachID, c.reach = idx.id, map[string]map[string]bool{}
	}
	if got, ok := c.reach[key]; ok {
		return got
	}
	out := map[string]bool{}
	for _, p := range idx.spots {
		if p.country != "" && !out[p.country] && inRegions(shapes, p.lat, p.lon) {
			out[p.country] = true
		}
	}
	c.reach[key] = out
	return out
}

// readAreaRanges also takes the vaguely placed ranges of the given countries
func readAreaRanges(path string, shapes []regionShape, countries map[string]bool) ([]netip.Prefix, error) {
	var spans []addrSpan
	seen := map[[2]float64]bool{}
	err := eachNetwork(path, func(rec *struct {
		Country struct {
			ISO string `maxminddb:"iso_code"`
		} `maxminddb:"country"`
		Location struct {
			Lat *float64 `maxminddb:"latitude"`
			Lon *float64 `maxminddb:"longitude"`
			Acc uint     `maxminddb:"accuracy_radius"`
		} `maxminddb:"location"`
	}, p netip.Prefix) {
		l := rec.Location
		if l.Lat == nil || l.Lon == nil || l.Acc > regionMaxAccuracyKm {
			if countries[rec.Country.ISO] {
				spans = joinSpan(spans, p)
			}
			return
		}
		at := [2]float64{*l.Lat, *l.Lon}
		in, ok := seen[at]
		if !ok {
			in = inRegions(shapes, at[0], at[1])
			seen[at] = in
		}
		if in {
			spans = joinSpan(spans, p)
		}
	})
	return spanPrefixes(spans), err
}

func areaKey(spec accessSpec) string { return spec.Mode + canonicalRegions(spec.Areas) }

func (s *Server) areaRanges(spec accessSpec) (areaIndex, bool) {
	if !s.geoEnabled() {
		return areaIndex{}, false
	}
	path, id := s.cityFile()
	key := areaKey(spec)
	var countries map[string]bool
	if spec.Mode == "only" {
		idx, ready := s.countryRanges()
		if !ready {
			return areaIndex{}, false
		}
		countries = s.areaCountries(idx, spec.Areas)
		id += " by country" // agents on ranges from before this must fetch them again
	}
	c := &s.access().ranges
	c.mu.Lock()
	defer c.mu.Unlock()
	got, have := c.areas[key]
	if have && got.id == id {
		return got, true
	}
	if !c.areaBusy && path != "" && c.areaFailed != id+key {
		c.areaBusy = true
		go func() {
			ranges, err := readAreaRanges(path, spec.Areas, countries)
			used := map[string]bool{key: true}
			for _, r := range s.accessRules() {
				used[areaKey(r.Confirmed)], used[areaKey(r.Trial)] = true, true
			}
			c.mu.Lock()
			defer c.mu.Unlock()
			c.areaBusy = false
			if err != nil {
				c.areaFailed = id + key
				s.logger.Warn("read the ranges of a drawn area", "err", err)
				return
			}
			if c.areas == nil {
				c.areas = map[string]areaIndex{}
			}
			maps.DeleteFunc(c.areas, func(k string, _ areaIndex) bool { return !used[k] })
			c.areas[key], c.areaFailed = areaIndex{id, ranges}, ""
		}()
	}
	return got, have
}

func (s *Server) specRanges(spec accessSpec) (ranges []netip.Prefix, id string, ready bool) {
	if len(spec.Areas) > 0 {
		a, ok := s.areaRanges(spec)
		return a.ranges, a.id, ok
	}
	idx, ok := s.countryRanges()
	if !ok {
		return nil, "", false
	}
	for _, c := range spec.Countries {
		ranges = append(ranges, idx.ranges[c]...)
	}
	return ranges, idx.id, true
}

func (s *Server) cityFile() (path, id string) {
	in := s.intel()
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.city.path, fmt.Sprint(in.city.path, "@", in.city.modTime.UnixNano())
}

func lastAddr(p netip.Prefix) netip.Addr {
	hi, lo := halves(p.Addr())
	host := p.Addr().BitLen() - p.Bits()
	if host >= 64 {
		lo = ^uint64(0)
		hi |= 1<<(host-64) - 1
	} else {
		lo |= 1<<host - 1
	}
	return joined(hi, lo, p.Addr().Is4())
}

func halves(a netip.Addr) (hi, lo uint64) {
	if a.Is4() {
		b := a.As4()
		return 0, uint64(binary.BigEndian.Uint32(b[:]))
	}
	b := a.As16()
	return binary.BigEndian.Uint64(b[:8]), binary.BigEndian.Uint64(b[8:])
}

func joined(hi, lo uint64, v4 bool) netip.Addr {
	if v4 {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(lo))
		return netip.AddrFrom4(b)
	}
	var b [16]byte
	binary.BigEndian.PutUint64(b[:8], hi)
	binary.BigEndian.PutUint64(b[8:], lo)
	return netip.AddrFrom16(b)
}

func appendSpan(out []netip.Prefix, from, to netip.Addr) []netip.Prefix {
	size := from.BitLen()
	for from.IsValid() && from.Compare(to) <= 0 {
		hi, lo := halves(from)
		host := bits.TrailingZeros64(lo)
		if lo == 0 {
			host = 64 + bits.TrailingZeros64(hi)
		}
		p := netip.PrefixFrom(from, size-min(host, size))
		for lastAddr(p).Compare(to) > 0 {
			p = netip.PrefixFrom(from, p.Bits()+1)
		}
		out = append(out, p)
		from = lastAddr(p).Next()
	}
	return out
}
