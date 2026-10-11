package quarantine

import (
	"testing"

	"github.com/mst/charplatform/internal/devices"
)

func TestFailReasonsNeedsCorroboration(t *testing.T) {
	// A lone device delta, a lone funnel count below hard, a lone burn
	// history: none holds alone.
	for _, s := range []Signals{
		{DeviceDelta: true},
		{SubnetVelocity: 5},
		{Burns: 9},
		{GraphTotal: 40},
		{RiskScore: 100},
	} {
		if r := FailReasons(s); len(r) != 0 {
			t.Fatalf("single weak signal held: %+v -> %v", s, r)
		}
	}
}

func TestFailReasonsGraphBadHolds(t *testing.T) {
	if r := FailReasons(Signals{GraphBad: 2, GraphTotal: 3}); len(r) == 0 {
		t.Fatal("two bad accounts on one device must hold")
	}
}

func TestJA4NoveltyNeedsCompany(t *testing.T) {
	// A new TLS stack alone (browser upgrade day) holds nothing.
	if r := FailReasons(Signals{JA4Novel: true}); len(r) != 0 {
		t.Fatal("novel JA4 alone must not hold")
	}
	if r := FailReasons(Signals{JA4Novel: true, Burns: 3}); len(r) == 0 {
		t.Fatal("novel JA4 plus burn history must hold")
	}
}

func TestFailReasonsDeltaNeedsCompany(t *testing.T) {
	if r := FailReasons(Signals{DeviceDelta: true, SubnetVelocity: 5}); len(r) == 0 {
		t.Fatal("delta + funnel must hold")
	}
	if r := FailReasons(Signals{DeviceDelta: true, Burns: 3}); len(r) == 0 {
		t.Fatal("delta + burns must hold")
	}
}

func TestGeoImpossibleNeedsCompany(t *testing.T) {
	// Teleportation alone (clock skew, datacenter egress weirdness)
	// holds nothing without a second signal.
	if r := FailReasons(Signals{GeoImpossible: true}); len(r) != 0 {
		t.Fatal("impossible travel alone must not hold")
	}
	if r := FailReasons(Signals{GeoImpossible: true, JA4Novel: true}); len(r) == 0 {
		t.Fatal("impossible travel plus novel stack must hold")
	}
	if r := FailReasons(Signals{GeoImpossible: true, SubnetVelocity: 3}); len(r) == 0 {
		t.Fatal("impossible travel plus funnel must hold")
	}
	// Datacenter ASN is evidence only, never a verdict input.
	if r := FailReasons(Signals{GeoDatacenter: true, Burns: 9}); len(r) != 0 {
		t.Fatal("datacenter egress must not hold anything by itself")
	}
}

func TestFailReasonsSubnetHardFloor(t *testing.T) {
	if r := FailReasons(Signals{SubnetVelocity: 8}); len(r) == 0 {
		t.Fatal("egress density must hold")
	}
}

func TestDeviceDeltaSpotsHandoff(t *testing.T) {
	og := []devices.Fingerprint{
		{StableHash: "h1", Full: map[string]any{"gpu": "apple"}},
		{StableHash: "h2", Full: map[string]any{"gpu": "arm"}},
	}
	incoming := map[string]string{"gpu": "swiftshader", "screen": "l", "cores": "le8"}
	if !deviceDelta(og, incoming) {
		t.Fatal("phone history arriving on SwiftShader must read as a handoff")
	}
	if deviceDelta(og, map[string]string{"gpu": "apple"}) {
		t.Fatal("matching family must not read as a handoff")
	}
	if deviceDelta(og, map[string]string{"gpu": "unknown"}) {
		t.Fatal("unknown bucket must abstain, not accuse")
	}
	if deviceDelta(nil, incoming) {
		t.Fatal("no known profile must abstain, not accuse")
	}
}
