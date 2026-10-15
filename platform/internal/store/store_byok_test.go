package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestProviderKeyRoundTrip(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	if err := s.EnsureAEAD([]byte("test-secret-for-byok-roundtrip")); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	u := seedUser(t, s)

	// Absent key reports ok=false.
	_, _, ok, err := s.ProviderKey(ctx, u, "openai-compatible")
	if err != nil || ok {
		t.Fatalf("fresh account must have no key: %v %v", ok, err)
	}

	// Set then read back.
	if err := s.SetProviderKey(ctx, u, "", "https://api.example.com/v1", "byok-fixture-token-v1"); err != nil {
		t.Fatalf("set: %v", err)
	}
	ep, pt, ok, err := s.ProviderKey(ctx, u, "openai-compatible")
	if err != nil || !ok {
		t.Fatalf("read back: %v %v", ok, err)
	}
	if ep != "https://api.example.com/v1" || pt != "byok-fixture-token-v1" {
		t.Fatalf("round trip mismatch: %q %q", ep, pt)
	}

	// Replace.
	if err := s.SetProviderKey(ctx, u, "openai-compatible", "https://api2.example.com", "tok-v2"); err != nil {
		t.Fatalf("replace: %v", err)
	}
	_, pt, _, _ = s.ProviderKey(ctx, u, "openai-compatible")
	if pt != "tok-v2" {
		t.Fatalf("replace failed: %q", pt)
	}

	// Ciphertext at rest must not contain the plaintext.
	var blob []byte
	if err := s.pool.QueryRow(ctx,
		`SELECT enc_key FROM user_provider_keys WHERE user_id=$1`, u).Scan(&blob); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(blob), "tok-v2") {
		t.Fatal("plaintext leaked into the stored blob")
	}

	// Delete wipes.
	if err := s.DeleteProviderKey(ctx, u, ""); err != nil {
		t.Fatalf("delete: %v", err)
	}
	_, _, ok, _ = s.ProviderKey(ctx, u, "openai-compatible")
	if ok {
		t.Fatal("key must be gone after delete")
	}
}

func TestGrantByokMonthCycle(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	u := seedUser(t, s)

	// No entitlement initially.
	active, _, err := s.ByokActive(ctx, u)
	if err != nil || active {
		t.Fatalf("fresh account must be inactive: %v %v", active, err)
	}

	// Cannot afford the unlock.
	if _, err := s.GrantByokMonth(ctx, u); err != ErrInsufficientCoins {
		t.Fatalf("broke account must be refused: %v", err)
	}

	// Fund exactly 50 coins.
	if _, err := s.CreditCoins(ctx, u, 50, "test grant", "test", "B", 1.0, nil); err != nil {
		t.Fatalf("fund: %v", err)
	}
	until, err := s.GrantByokMonth(ctx, u)
	if err != nil {
		t.Fatalf("grant: %v", err)
	}
	if until.IsZero() {
		t.Fatal("grant must stamp a window")
	}
	active, _, _ = s.ByokActive(ctx, u)
	if !active {
		t.Fatal("grant must activate")
	}

	// Balance debited by exactly 50; ledger carries the byok row.
	var coins int64
	if err := s.pool.QueryRow(ctx, `SELECT coins FROM users WHERE id=$1`, u).Scan(&coins); err != nil {
		t.Fatal(err)
	}
	if coins != 0 {
		t.Fatalf("balance must be 0 after a 50-coin unlock: %d", coins)
	}
	var n int
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM coin_ledger WHERE user_id=$1 AND source='byok_month' AND delta=-50`,
		u).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("ledger must carry the unlock row: %d", n)
	}

	// Repay extends the window.
	if _, err := s.CreditCoins(ctx, u, 50, "test refund", "test", "B", 1.0, nil); err != nil {
		t.Fatalf("refund: %v", err)
	}
	until2, err := s.GrantByokMonth(ctx, u)
	if err != nil {
		t.Fatalf("re-grant: %v", err)
	}
	if !until2.After(until.Add(24*time.Hour)) {
		t.Fatalf("re-grant must extend ~30d: %v -> %v", until, until2)
	}
}
