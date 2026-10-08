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

// TestUserBySessionHash exercises the prefixed (joined) user lookup every
// session-authenticated request depends on. A COALESCE(...) expression once
// lived in the shared column list and broke under the u. prefix while the
// unprefixed paths kept working -- login returned 200 and everything after
// it 401'd. This test pins the joined path, including a pre-migration row
// with a NULL registration_ip_hash.
func TestUserBySessionHash(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	uid := seedUser(t, s)
	if err := s.PutSession(ctx, "deadbeef", uid, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("put session: %v", err)
	}
	u, err := s.UserBySessionHash(ctx, "deadbeef")
	if err != nil {
		t.Fatalf("session lookup: %v", err)
	}
	if u.ID != uid || u.RegistrationIPHash != "" {
		t.Fatalf("wrong user back: %+v", u)
	}
}
