package gate

import (
	"context"
	"strings"

	"github.com/mst/charplatform/internal/adapters"
)

// testGeo resolves a bare country code to a tier, matching the mock adapter's
// table. Keeping it local avoids coupling the gate's tests to the mock's
// internals, which are not what is under test here.
type testGeo struct{}

func (testGeo) Tier(_ context.Context, hint string) (adapters.GeoTier, error) {
	country := strings.ToUpper(strings.TrimSpace(hint))
	switch country {
	case "US", "CA", "GB", "UK", "AU", "DE", "FR", "NL", "SE", "IE":
		return adapters.GeoTier{Tier: "A", Country: country, Multiplier: 1.0}, nil
	case "IN", "BR", "MX", "ID", "PH", "VN", "NG", "PK":
		return adapters.GeoTier{Tier: "C", Country: country, Multiplier: 0.3}, nil
	default:
		return adapters.GeoTier{Tier: "B", Country: country, Multiplier: 0.6}, nil
	}
}

func newTestGeo() adapters.GeoPort { return testGeo{} }

// failingGeo stands in for an unavailable geo provider. Turn billing must
// degrade to the neutral multiplier rather than refusing the turn.
type failingGeo struct{}

func (failingGeo) Tier(context.Context, string) (adapters.GeoTier, error) {
	return adapters.GeoTier{}, errGeoDown
}

var errGeoDown = &geoDownError{}

type geoDownError struct{}

func (*geoDownError) Error() string { return "geo provider unavailable" }
