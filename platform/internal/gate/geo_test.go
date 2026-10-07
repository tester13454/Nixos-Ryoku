package gate

import (
	"context"
	"testing"

	"github.com/mst/charplatform/internal/config"
	"github.com/mst/charplatform/internal/domain"
)

// The store country must win over the observed peer address. The plan (§3.3)
// pins the tier to the store country to blunt VPN arbitrage; when the IP was
// allowed to override it, roaming could only ever move a user up a tier, so the
// "protection" was a one-way ratchet in the wrong direction.
func TestMultiplierPinsToStoreCountry(t *testing.T) {
	geo := newTestGeo()
	g := New(&config.Config{}, nil, geo, nil)
	ctx := context.Background()

	cases := []struct {
		name         string
		storeCountry string
		ipHint       string
		want         float64
	}{
		// Registered in a low-value market, roaming to a high-value IP. The
		// store country pins them low; before the fix this returned 1.0.
		{"vpn cannot upgrade a tier C account", "IN", "US", 0.3},
		// Registered in a high-value market, roaming to a low-value IP: the
		// store country still wins, so travel cannot cost someone value.
		{"roaming cannot downgrade a tier A account", "US", "IN", 1.0},
		// No store country: the IP is the only signal available.
		{"ip is the fallback when store country is empty", "", "IN", 0.3},
		// Neither signal: neutral, never zero.
		{"no signal falls back to neutral", "", "", 1.0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := &domain.User{StoreCountry: tc.storeCountry}
			got, err := g.multiplierFor(ctx, u, tc.ipHint)
			if err != nil {
				t.Fatalf("multiplierFor: %v", err)
			}
			if got != tc.want {
				t.Fatalf("multiplier = %v, want %v (store=%q ip=%q)", got, tc.want, tc.storeCountry, tc.ipHint)
			}
		})
	}
}

// A blank-ish store country must be treated as absent, not as a real country
// that happens to fall into the default tier.
func TestMultiplierTreatsWhitespaceCountryAsAbsent(t *testing.T) {
	geo := newTestGeo()
	g := New(&config.Config{}, nil, geo, nil)
	got, err := g.multiplierFor(context.Background(), &domain.User{StoreCountry: "  "}, "IN")
	if err != nil {
		t.Fatalf("multiplierFor: %v", err)
	}
	if got != 0.3 {
		t.Fatalf("multiplier = %v, want 0.3 (whitespace store country should defer to the ip)", got)
	}
}

// A geo lookup that errors must never block or zero a turn's value.
func TestMultiplierSurvivesGeoFailure(t *testing.T) {
	g := New(&config.Config{}, nil, &failingGeo{}, nil)
	got, err := g.multiplierFor(context.Background(), &domain.User{StoreCountry: "US"}, "")
	if err != nil {
		t.Fatalf("multiplierFor returned an error: %v", err)
	}
	if got != 1.0 {
		t.Fatalf("multiplier = %v, want 1.0 on lookup failure", got)
	}
}
