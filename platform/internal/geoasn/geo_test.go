package geoasn

import (
	"context"
	"testing"
)

func TestTierForBands(t *testing.T) {
	// Same bands as the mock, pinned: flipping the adapter must not
	// silently re-price anyone.
	if tier, m := TierFor("US"); tier != "A" || m != 1.0 {
		t.Fatalf("US: %s %v", tier, m)
	}
	if tier, m := TierFor("IN"); tier != "C" || m != 0.3 {
		t.Fatalf("IN: %s %v", tier, m)
	}
	if tier, m := TierFor(""); tier != "B" || m != 0.6 {
		t.Fatalf("unknown: %s %v", tier, m)
	}
	if tier, m := TierFor("XX"); tier != "B" || m != 0.6 {
		t.Fatalf("unmapped XX: %s %v", tier, m)
	}
}

func TestGeoNilDBFailsOpen(t *testing.T) {
	g := NewGeo(nil)
	gt, err := g.Tier(context.Background(), "1.2.3.4")
	if err != nil {
		t.Fatal(err)
	}
	// Fail-open B: unpriceable traffic must not draw tier A.
	if gt.Tier != "B" || gt.Multiplier != 0.6 || gt.Country != "" {
		t.Fatalf("nil table must degrade to B: %+v", gt)
	}
}

func TestGeoCountryHintWins(t *testing.T) {
	g := NewGeo(nil) // no table: only the hint can resolve
	gt, err := g.Tier(context.Background(), "DE")
	if err != nil {
		t.Fatal(err)
	}
	if gt.Tier != "A" || gt.Country != "DE" {
		t.Fatalf("hint must win: %+v", gt)
	}
	// Non-country hints fall through to the (nil) lookup -> B.
	gt2, _ := g.Tier(context.Background(), "192.168.1.1")
	if gt2.Tier != "B" {
		t.Fatalf("IP with no table must fail open B: %+v", gt2)
	}
}
