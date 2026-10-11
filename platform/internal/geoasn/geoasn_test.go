package geoasn

import (
	"strings"
	"testing"
	"time"
)

const fixture = `cidr,asn,org,country,lat,lon,datacenter,proxy
1.0.0.0/24,13335,CLOUDFLARENET,US,37.75,-122.41,true,false
8.8.8.0/24,15169,GOOGLE,US,37.38,-122.08,false,false
9.9.9.9/32,19281,QUAD9,CH,47.37,8.54,false,false
`

func TestLookup(t *testing.T) {
	db, err := Load(strings.NewReader(fixture))
	if err != nil {
		t.Fatal(err)
	}
	info, ok := db.Lookup("1.0.0.77")
	if !ok || info.ASN != 13335 || !info.Datacenter || info.Country != "US" {
		t.Fatalf("cloudflare lookup wrong: %+v %v", info, ok)
	}
	if _, ok := db.Lookup("2.0.0.1"); ok {
		t.Fatal("unknown range must abstain")
	}
	for _, ip := range []string{"10.0.0.5", "127.0.0.1", "not-an-ip", ""} {
		if _, ok := db.Lookup(ip); ok {
			t.Fatalf("%q must abstain (private/loopback/garbage)", ip)
		}
	}
	var nilDB *DB
	if _, ok := nilDB.Lookup("1.0.0.1"); ok {
		t.Fatal("nil DB must abstain")
	}
}

func TestLookupLongestPrefix(t *testing.T) {
	db, err := Load(strings.NewReader(fixture + "8.8.0.0/16,15169,GOOGLE-WIDE,US,0,0,false,false\n"))
	if err != nil {
		t.Fatal(err)
	}
	info, ok := db.Lookup("8.8.8.8")
	if !ok || info.Org != "GOOGLE" {
		t.Fatalf("must prefer /24 over /16: %+v", info)
	}
}

func TestImpossibleTravel(t *testing.T) {
	now := time.Now()
	sf := [2]float64{37.77, -122.41}
	berlin := [2]float64{52.52, 13.40}
	if !ImpossibleTravel(sf[0], sf[1], now, berlin[0], berlin[1], now.Add(10*time.Minute)) {
		t.Fatal("SF->Berlin in 10 minutes must be impossible")
	}
	if ImpossibleTravel(sf[0], sf[1], now, berlin[0], berlin[1], now.Add(48*time.Hour)) {
		t.Fatal("SF->Berlin in 48 hours must be possible")
	}
	if ImpossibleTravel(sf[0], sf[1], now, 37.80, -122.45, now.Add(time.Minute)) {
		t.Fatal("cross-town movement must not trip the rule")
	}
	if ImpossibleTravel(0, 0, now, berlin[0], berlin[1], now.Add(time.Minute)) {
		t.Fatal("unknown origin must abstain")
	}
	if ImpossibleTravel(sf[0], sf[1], now, berlin[0], berlin[1], now) {
		t.Fatal("zero elapsed time must abstain, not divide by zero")
	}
}

func TestHaversineSanity(t *testing.T) {
	d := HaversineKm(37.77, -122.41, 52.52, 13.40)
	if d < 8500 || d > 9500 {
		t.Fatalf("SF-Berlin = %.0fkm, want ~9000", d)
	}
}
