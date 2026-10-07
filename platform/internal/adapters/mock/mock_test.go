package mock

import (
	"context"
	"testing"

	"github.com/mst/charplatform/internal/adapters"
)

func TestGeoTierMultipliers(t *testing.T) {
	g := NewGeo()
	ctx := context.Background()

	cases := []struct {
		country string
		tier    string
	}{
		{"US", "A"},
		{"GB", "A"},
		{"BR", "C"},
		{"DE", "A"},
		{"", "B"},
		{"ZZ", "B"},
	}
	for _, c := range cases {
		got, err := g.Tier(ctx, c.country)
		if err != nil {
			t.Fatalf("tier(%q): %v", c.country, err)
		}
		if got.Tier != c.tier {
			t.Errorf("tier(%q) = %s, want %s", c.country, got.Tier, c.tier)
		}
	}
	// Low-eCPM regions must pay out less than high-eCPM ones.
	high, _ := g.Tier(ctx, "US")
	low, _ := g.Tier(ctx, "BR")
	if low.Multiplier >= high.Multiplier {
		t.Errorf("tier C multiplier %.2f >= tier A %.2f", low.Multiplier, high.Multiplier)
	}
}

func TestAdRewardIsSingleUse(t *testing.T) {
	a := NewAds(10)
	ctx := context.Background()
	const uid = "user-1"

	tok, err := a.IssueToken(ctx, uid)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}

	ver, coins, err := a.Verify(ctx, uid, tok)
	if err != nil || !ver.Valid || coins != 10 {
		t.Fatalf("first verify failed: valid=%v coins=%d err=%v", ver.Valid, coins, err)
	}

	// Replay must be rejected — this is the anti-farming control (WS4 §3).
	ver2, _, _ := a.Verify(ctx, uid, tok)
	if ver2.Valid {
		t.Fatal("token replay was accepted (coin farming hole)")
	}
}

func TestAdRewardRejectsForeignUser(t *testing.T) {
	a := NewAds(10)
	ctx := context.Background()
	tok, _ := a.IssueToken(ctx, "owner")

	ver, _, _ := a.Verify(ctx, "attacker", tok)
	if ver.Valid {
		t.Fatal("another user's token was accepted")
	}
}

func TestAdRewardRejectsUnknownToken(t *testing.T) {
	a := NewAds(10)
	ver, _, _ := a.Verify(context.Background(), "u", "made-up")
	if ver.Valid {
		t.Fatal("unknown token accepted")
	}
}

func TestMockModelStreamEmitsDone(t *testing.T) {
	m := NewModel()
	ctx := context.Background()
	ch, errs := m.Stream(ctx, CompletionRequestFixture())
	sawDone := false
	for c := range ch {
		if c.Done {
			sawDone = true
		}
	}
	if err := <-errs; err != nil {
		t.Fatalf("stream error: %v", err)
	}
	if !sawDone {
		t.Fatal("stream never signalled Done")
	}
}

// CompletionRequestFixture builds a minimal request for tests.
func CompletionRequestFixture() adapters.CompletionRequest {
	return adapters.CompletionRequest{
		Model:    "mock-1",
		Messages: []adapters.ChatMessage{{Role: "user", Content: "hello there"}},
	}
}
