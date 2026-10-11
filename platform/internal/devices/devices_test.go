package devices

// DB-backed tests for the anti-abuse device store.
//
// The linkage query is the load-bearing one: every roster the wave
// engine builds comes out of LinkedAccounts, so its exact behavior --
// including the 500-row truncation -- is pinned here rather than
// assumed. Tests skip cleanly without a reachable Postgres.

import (
	"context"
	"fmt"
	"os"
	"testing"
)

const scratchDB = "platform_devices_test"

func adminDSN(db string) string {
	return "postgres:///" + db + "?host=/run/postgresql&user=postgres"
}

func appDSN(db string) string {
	return "postgres:///" + db + "?host=/run/postgresql&user=platform"
}

func TestMain(m *testing.M) {
	ctx := context.Background()
	ctl, err := Open(ctx, adminDSN("postgres"))
	if err != nil {
		os.Exit(m.Run())
	}
	if _, err := ctl.pool.Exec(ctx, "DROP DATABASE IF EXISTS "+scratchDB); err != nil {
		ctl.Close()
		os.Exit(m.Run())
	}
	if _, err := ctl.pool.Exec(ctx, "CREATE DATABASE "+scratchDB+" OWNER platform"); err != nil {
		ctl.Close()
		os.Exit(m.Run())
	}
	ctl.Close()
	code := m.Run()
	if cleanup, err := Open(ctx, adminDSN("postgres")); err == nil {
		cleanup.pool.Exec(ctx, "DROP DATABASE IF EXISTS "+scratchDB)
		cleanup.Close()
	}
	os.Exit(code)
}

func testStore(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	s, err := Open(ctx, appDSN(scratchDB))
	if err != nil {
		t.Skipf("no test database: %v", err)
	}
	if err := s.Migrate(ctx); err != nil {
		s.Close()
		t.Fatalf("migrate: %v", err)
	}
	if _, err := s.pool.Exec(ctx,
		`TRUNCATE device_fingerprints, banned_devices, banned_ips`); err != nil {
		s.Close()
		t.Fatalf("truncate: %v", err)
	}
	return s
}

// TestLinkedAccountsTruncation pins the 500-row ceiling: a hash shared
// by 600 accounts returns 500, deterministic in count but NOT in
// membership (no ORDER BY). Callers must treat a full page as
// truncated, never as complete -- the wave engine's fire-time floor
// re-check is what keeps truncation from becoming wrongful bans or
// silent escapes on either side of the cutoff.
func TestLinkedAccountsTruncation(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	for i := 0; i < 600; i++ {
		uid := fmt.Sprintf("user-%03d", i)
		if err := s.RecordFingerprint(ctx, uid, "popular-hash", map[string]any{}); err != nil {
			t.Fatalf("record %d: %v", i, err)
		}
	}
	got, err := s.LinkedAccounts(ctx, []string{"popular-hash"})
	if err != nil {
		t.Fatalf("linked: %v", err)
	}
	if len(got) != 500 {
		t.Fatalf("linked rows = %d, want exactly the 500-row ceiling", len(got))
	}
}

// TestFingerprintRoundTrip pins upsert identity: re-recording refreshes
// last_seen and payload without duplicating the row.
func TestFingerprintRoundTrip(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	if err := s.RecordFingerprint(ctx, "u1", "h1", map[string]any{"cores": 8}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordFingerprint(ctx, "u1", "h1", map[string]any{"cores": 16}); err != nil {
		t.Fatal(err)
	}
	fps, err := s.FingerprintsForUser(ctx, "u1")
	if err != nil || len(fps) != 1 {
		t.Fatalf("fingerprints = %d, %v; want 1", len(fps), err)
	}
	if fps[0].Full["cores"] != float64(16) {
		t.Fatalf("payload not refreshed: %v", fps[0].Full)
	}
	hashes, err := s.DeviceHashesForUser(ctx, "u1")
	if err != nil || len(hashes) != 1 || hashes[0] != "h1" {
		t.Fatalf("hashes = %v, %v", hashes, err)
	}
}
