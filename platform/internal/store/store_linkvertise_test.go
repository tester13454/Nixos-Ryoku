package store

import (
	"context"
	"testing"
	"time"

	"github.com/mst/charplatform/internal/config"
)

func lvTestConfig() *config.LinkvertiseConfig {
	return &config.LinkvertiseConfig{
		Enabled:        true,
		MinDwellSecs:   30,
		SessionTTL:     10 * time.Minute,
		RateLimitHour:  100,
		RateLimitDay:   100,
		CoinPacks:      []config.LinkvertiseCoinPack{{ID: "pack_20", Coins: 20, LVLinkID: "x/y"}},
		PowBits:        8,
		LandDwellSecs:  20,
		PowAttemptsMax: 10,
	}
}

func TestMarkLVLandedSetOnce(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	uid := seedUser(t, s)

	sess, err := s.CreateLVSession(ctx, uid, "pack_20", "x/y", "", "ua", "", lvTestConfig())
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	first, err := s.MarkLVLanded(ctx, sess.SessionToken)
	if err != nil || first.IsZero() {
		t.Fatalf("mark: %v %v", first, err)
	}
	second, err := s.MarkLVLanded(ctx, sess.SessionToken)
	if err != nil {
		t.Fatalf("re-mark: %v", err)
	}
	if !second.Equal(first) {
		t.Fatalf("landed moved: %v -> %v", first, second)
	}
	got, err := s.GetLVSession(ctx, sess.SessionToken)
	if err != nil || got.LandedAt == nil || !got.LandedAt.Equal(first) {
		t.Fatalf("landed not persisted: %v %v", got.LandedAt, err)
	}
}

func TestBumpLVPowAttempts(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	uid := seedUser(t, s)

	sess, err := s.CreateLVSession(ctx, uid, "pack_20", "x/y", "", "ua", "", lvTestConfig())
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	for want := 1; want <= 3; want++ {
		got, err := s.BumpLVPowAttempts(ctx, sess.SessionToken)
		if err != nil || got != want {
			t.Fatalf("bump %d: got %d err %v", want, got, err)
		}
	}
}

func TestCreateLVSessionInvalidatesOld(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	uid := seedUser(t, s)
	cfg := lvTestConfig()

	a, err := s.CreateLVSession(ctx, uid, "pack_20", "x/y", "", "ua", "", cfg)
	if err != nil {
		t.Fatalf("create a: %v", err)
	}
	if _, err := s.CreateLVSession(ctx, uid, "pack_20", "x/y", "", "ua", "", cfg); err != nil {
		t.Fatalf("create b: %v", err)
	}
	// The first session must no longer be completable: only one live
	// session per user, so stacking N tokens and redeeming them all
	// after one wait is impossible.
	if _, err := s.CompleteLVSession(ctx, a.SessionToken); err == nil {
		t.Fatalf("old session still completable")
	}
}
