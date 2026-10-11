// Package geoasn resolves IPs to network identity (ASN, organization,
// country, coordinates, datacenter/proxy flags) for the quarantine
// worker's Tier-2 velocity analysis, stdlib only.
//
// Data comes from an operator-supplied CSV, one row per CIDR:
//
//	cidr,asn,org,country,lat,lon,datacenter,proxy
//	1.0.0.0/24,13335,CLOUDFLARENET,US,37.75,-122.41,true,false
//
// (MaxMind GeoLite2 exports convert to this shape with a one-off script;
// the deployment never phones home per lookup.) The file is loaded once
// at startup; an empty path disables lookups and every consumer treats
// that as abstain, never as clean. Coordinates are city-grade -- good
// enough for impossible-travel math, far too coarse to locate anyone.
package geoasn

import (
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Info is one network identity.
type Info struct {
	ASN        uint32
	Org        string
	Country    string
	Lat        float64
	Lon        float64
	Datacenter bool
	Proxy      bool
}

// record is one CIDR range with its identity.
type record struct {
	start, end uint32
	info       Info
}

// DB is a sorted range table with binary-search lookup.
type DB struct {
	v4 []record
}

// parseBool accepts 1/t/true/yes (case-insensitive); anything else is false.
func parseBool(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "t", "true", "yes", "y":
		return true
	}
	return false
}

// LoadFile reads the CSV at path. Missing or malformed rows fail the load
// loudly at startup rather than silently degrading to empty lookups.
func LoadFile(path string) (*DB, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("geoasn open: %w", err)
	}
	defer f.Close()
	return Load(f)
}

// Load parses CSV data into a range table.
func Load(r io.Reader) (*DB, error) {
	cr := csv.NewReader(r)
	cr.TrimLeadingSpace = true
	rows, err := cr.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("geoasn csv: %w", err)
	}
	db := &DB{}
	for i, row := range rows {
		if len(row) == 0 {
			continue
		}
		if i == 0 && strings.EqualFold(strings.TrimSpace(row[0]), "cidr") {
			continue // header
		}
		if len(row) < 8 {
			return nil, fmt.Errorf("geoasn row %d: want 8 columns, got %d", i+1, len(row))
		}
		_, ipnet, err := net.ParseCIDR(strings.TrimSpace(row[0]))
		if err != nil {
			return nil, fmt.Errorf("geoasan row %d: bad cidr %q", i+1, row[0])
		}
		ones, bits := ipnet.Mask.Size()
		if bits != 32 {
			continue // v4 table only; v6 ranges are skipped, not misfiled
		}
		base := ipToUint32(ipnet.IP)
		size := uint32(1) << (32 - ones)
		asn, _ := strconv.ParseUint(strings.TrimSpace(row[1]), 10, 32)
		lat, _ := strconv.ParseFloat(strings.TrimSpace(row[4]), 64)
		lon, _ := strconv.ParseFloat(strings.TrimSpace(row[5]), 64)
		db.v4 = append(db.v4, record{
			start: base, end: base + size - 1,
			info: Info{
				ASN:        uint32(asn),
				Org:        strings.TrimSpace(row[2]),
				Country:    strings.ToUpper(strings.TrimSpace(row[3])),
				Lat:        lat,
				Lon:        lon,
				Datacenter: parseBool(row[6]),
				Proxy:      parseBool(row[7]),
			},
		})
	}
	sort.Slice(db.v4, func(i, j int) bool { return db.v4[i].start < db.v4[j].start })
	return db, nil
}

func ipToUint32(ip net.IP) uint32 {
	v4 := ip.To4()
	if v4 == nil {
		return 0
	}
	return uint32(v4[0])<<24 | uint32(v4[1])<<16 | uint32(v4[2])<<8 | uint32(v4[3])
}

// Lookup resolves an IP to its most specific covering range. Second return
// is false for unknown, private, or unparseable input: unknown networks
// abstain from velocity math rather than defaulting to somewhere.
func (db *DB) Lookup(ip string) (Info, bool) {
	if db == nil {
		return Info{}, false
	}
	parsed := net.ParseIP(strings.TrimSpace(ip))
	if parsed == nil || parsed.IsPrivate() || parsed.IsLoopback() || parsed.IsUnspecified() {
		return Info{}, false
	}
	n := ipToUint32(parsed)
	i := sort.Search(len(db.v4), func(i int) bool { return db.v4[i].start > n })
	// Candidates have start <= n; among covering ranges the latest
	// start is the longest prefix, so the first cover scanning down
	// wins. Login-rate lookups only: linear worst case is fine.
	for j := i - 1; j >= 0; j-- {
		if n <= db.v4[j].end {
			return db.v4[j].info, true
		}
	}
	return Info{}, false
}

// HaversineKm is great-circle distance. City-grade inputs, so sub-100km
// deltas are noise; the travel rule below only fires far above that.
func HaversineKm(lat1, lon1, lat2, lon2 float64) float64 {
	const earthKm = 6371.0
	toRad := func(d float64) float64 { return d * math.Pi / 180 }
	dLat, dLon := toRad(lat2-lat1), toRad(lon2-lon1)
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(toRad(lat1))*math.Cos(toRad(lat2))*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * earthKm * math.Asin(math.Sqrt(a))
}

const (
	// minTravelKm ignores cross-town movement: city-grade coordinates
	// cannot resolve it, and commuters must not trip the rule.
	minTravelKm = 500
	// maxTravelKmh is faster than any airliner plus margin. Above it the
	// two logins cannot share one traveler.
	maxTravelKmh = 1200
)

// ImpossibleTravel reports whether two located logins could not share one
// traveler. Zero coordinates on either side abstain (unknown location is
// not a location); non-positive elapsed time abstains (clock skew is not
// teleportation).
func ImpossibleTravel(prevLat, prevLon float64, prevAt time.Time, lat, lon float64, at time.Time) bool {
	if (prevLat == 0 && prevLon == 0) || (lat == 0 && lon == 0) {
		return false
	}
	dt := at.Sub(prevAt)
	if dt <= 0 {
		return false
	}
	dist := HaversineKm(prevLat, prevLon, lat, lon)
	if dist < minTravelKm {
		return false
	}
	return dist/dt.Hours() > maxTravelKmh
}
