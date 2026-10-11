package store

// DB-backed tests for the secondary-device quarantine ledger.
//
// The properties pinned here are the ones the access gate depends on:
// a pending row restricts exactly one session, resolution is single-shot
// (a retried resolve is a miss, so two workers cannot double-release),
// and seen-subnet history survives release (releasing registers the
// territory rather than forgetting it).

import (
	"context"
	"testing"
	"time"

	"github.com/mst/charplatform/internal/domain"
)

func quarantineUser(t *testing.T, s *Store) string {
	t.Helper()
	u := &domain.User{
		ID: newID(), Email: "q-" + newID() + "@example.com",
		DisplayName: "Q", PasswordHash: "x", Tier: domain.TierFree,
	}
	if err := s.CreateUser(context.Background(), u); err != nil {
		t.Fatalf("create user: %v", err)
	}
	return u.ID
}

func TestQuarantineLifecycle(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	uid := quarantineUser(t, s)

	if q, err := s.SessionQuarantined(ctx, "nope"); err != nil || q {
		t.Fatalf("unknown session quarantined=%v err=%v", q, err)
	}
	if err := s.CreateQuarantine(ctx, uid, "tokhash1", "devhash1", "subnetA", "iph1", "TestAgent/1.0",
		"", "", map[string]string{"gpu": "apple", "screen": "m", "cores": "le8"}); err != nil {
		t.Fatalf("create quarantine: %v", err)
	}
	if q, err := s.SessionQuarantined(ctx, "tokhash1"); err != nil || !q {
		t.Fatalf("pending session reads clear: q=%v err=%v", q, err)
	}

	due, err := s.DueQuarantines(ctx, 10)
	if err != nil || len(due) != 1 {
		t.Fatalf("due=%d err=%v", len(due), err)
	}
	if due[0].DeviceBuckets["gpu"] != "apple" || due[0].UserAgent != "TestAgent/1.0" {
		t.Fatalf("row round-trip lost detail: %+v", due[0])
	}

	if err := s.ResolveQuarantine(ctx, due[0].ID, QuarantineReleased, map[string]any{"result": "released"}); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if q, _ := s.SessionQuarantined(ctx, "tokhash1"); q {
		t.Fatal("released session still reads quarantined")
	}
	// Double resolve is a miss: exactly-once verdicts.
	if err := s.ResolveQuarantine(ctx, due[0].ID, QuarantineHeld, map[string]any{}); err == nil {
		t.Fatal("second resolve should miss")
	}
	if st, _ := s.LatestQuarantineStatus(ctx, uid); st != QuarantineReleased {
		t.Fatalf("latest status = %q, want released", st)
	}
	// Release registers territory: the subnet reads seen afterwards.
	if seen, _ := s.SeenSubnet(ctx, uid, "subnetA", time.Now().Add(-90*24*time.Hour)); !seen {
		t.Fatal("released subnet should read seen")
	}
	if seen, _ := s.SeenSubnet(ctx, uid, "subnetZZZ", time.Now().Add(-90*24*time.Hour)); seen {
		t.Fatal("fresh subnet should read unseen")
	}
}

func TestSeenJA4ExcludesSelf(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	uid := quarantineUser(t, s)
	since := time.Now().Add(-90 * 24 * time.Hour)

	if err := s.CreateQuarantine(ctx, uid, "ja4tok", "dev", "sub", "", "ua", "j3hash", "ja4-novel", nil); err != nil {
		t.Fatalf("create: %v", err)
	}
	due, err := s.DueQuarantines(ctx, 10)
	if err != nil || len(due) != 1 {
		t.Fatalf("due=%d err=%v", len(due), err)
	}
	// The row under inspection must not match itself: a first-seen
	// stack reads novel.
	if seen, _ := s.SeenJA4(ctx, uid, "ja4-novel", due[0].ID, since); seen {
		t.Fatal("self-match reads seen; novelty is broken")
	}
	// A second row carrying the same stack makes it known.
	if err := s.CreateQuarantine(ctx, uid, "ja4tok2", "dev", "sub", "", "ua", "j3hash", "ja4-novel", nil); err != nil {
		t.Fatalf("create second: %v", err)
	}
	if seen, _ := s.SeenJA4(ctx, uid, "ja4-novel", due[0].ID, since); !seen {
		t.Fatal("repeated stack should read seen")
	}
	if seen, _ := s.SeenJA4(ctx, uid, "", due[0].ID, since); seen {
		t.Fatal("empty fingerprint must abstain")
	}
}

func TestSubnetAccountVelocity(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	a := quarantineUser(t, s)
	b := quarantineUser(t, s)
	for _, u := range []string{a, b} {
		if err := s.CreateQuarantine(ctx, u, "tok-"+u, "dev", "sharedSubnet", "", "", "", "", nil); err != nil {
			t.Fatalf("create: %v", err)
		}
	}
	if n, _ := s.SubnetAccountVelocity(ctx, "sharedSubnet", time.Now().Add(-7*24*time.Hour)); n != 2 {
		t.Fatalf("velocity = %d, want 2", n)
	}
	if n, _ := s.SubnetAccountVelocity(ctx, "emptySubnet", time.Now().Add(-7*24*time.Hour)); n != 0 {
		t.Fatalf("empty velocity = %d, want 0", n)
	}
}
