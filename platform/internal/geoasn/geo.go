// Package geoasn already owns the IP->ASN/country table (quarantine
// velocity). This file adds the adapters.GeoPort implementation so
// the SAME table powers tiering (WS-D): one operator CSV, one lookup,
// two consumers. Fail-open honesty rules:
//   - unmapped/private/loopback IPs return tier B (mid), never A:
//     unpriceable traffic must not draw the highest payout, but it
//     must not be punished for the table's gaps either;
//   - table absent (no CSV configured) degrades to the old B default;
//   - store_country pinning stays upstream (gate), untouched here.
package geoasn

import (
	"context"

	"github.com/mst/charplatform/internal/adapters"
)

// TierFor maps a country to the payout tier. Same bands as the mock
// (A: high eCPM, C: low, B: mid/unknown) so flipping the adapter does
// not silently re-price anyone.
func TierFor(country string) (tier string, multiplier float64) {
	switch country {
	case "US", "CA", "GB", "UK", "AU", "DE", "FR", "NL", "SE", "IE":
		return "A", 1.0
	case "IN", "BR", "MX", "ID", "PH", "VN", "NG", "PK":
		return "C", 0.3
	default:
		return "B", 0.6
	}
}

// Geo is the real adapters.GeoPort over the ASN table.
type Geo struct {
	db *DB
}

// NewGeo builds the port. A nil DB still serves (tier B for all).
func NewGeo(db *DB) *Geo { return &Geo{db: db} }

// Tier resolves the caller's country from their IP, then bands it.
// ipHint is a country code hint (store country); when present and
// non-empty it wins over the lookup -- the pin is deliberate and the
// gate keeps its precedence, but the port itself honors the hint so
// both call sites behave identically.
func (g *Geo) Tier(_ context.Context, ipHint string) (adapters.GeoTier, error) {
	if ipHint != "" && looksLikeCountry(ipHint) {
		t, m := TierFor(ipHint)
		return adapters.GeoTier{Tier: t, Country: ipHint, Multiplier: m}, nil
	}
	if info, ok := g.db.Lookup(ipHint); ok && info.Country != "" {
		t, m := TierFor(info.Country)
		return adapters.GeoTier{Tier: t, Country: info.Country, Multiplier: m}, nil
	}
	return adapters.GeoTier{Tier: "B", Country: "", Multiplier: 0.6}, nil
}

func looksLikeCountry(s string) bool {
	if len(s) != 2 {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
			return false
		}
	}
	return true
}
