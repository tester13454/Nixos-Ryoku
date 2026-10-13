package profile

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/store"
)

// clockTestStore opens the profile scratch DB (own name so parallel
// `go test ./...` never shares tables with other packages), migrates,
// and seeds nothing: each test uses unique emails.
func clockTestStore(t *testing.T) *store.Store {
	t.Helper()
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, "postgres:///postgres?host=/run/postgresql&user=postgres")
	if err != nil {
		t.Skipf("no test database: %v", err)
	}
	defer admin.Close()
	if _, err := admin.Exec(ctx, `CREATE DATABASE profile_clock_test OWNER platform`); err != nil {
		// Exists from a prior run: reuse it, migrations are idempotent.
		if !isDupDB(err) {
			t.Skipf("cannot provision scratch db: %v", err)
		}
	}
	// Extensions install per-database: pgvector must land in the
	// scratch DB itself (as superuser) before the app role migrates,
	// mirroring production boot ordering.
	ext, err := pgxpool.New(ctx, "postgres:///profile_clock_test?host=/run/postgresql&user=postgres")
	if err != nil {
		t.Skipf("no scratch db: %v", err)
	}
	if _, err := ext.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS vector`); err != nil {
		ext.Close()
		t.Skipf("pgvector unavailable: %v", err)
	}
	ext.Close()
	s, err := store.Open(ctx, "postgres:///profile_clock_test?host=/run/postgresql&user=platform")
	if err != nil {
		t.Skipf("no test database: %v", err)
	}
	if err := s.Migrate(ctx); err != nil {
		s.Close()
		t.Skipf("migrations unavailable: %v", err)
	}
	t.Cleanup(s.Close)
	return s
}

func isDupDB(err error) bool {
	return err != nil && (contains(err.Error(), "already exists"))
}

func contains(hay, needle string) bool {
	return len(hay) >= len(needle) && (func() bool {
		for i := 0; i+len(needle) <= len(hay); i++ {
			if hay[i:i+len(needle)] == needle {
				return true
			}
		}
		return false
	})()
}

func TestClockPassExpiresHold(t *testing.T) {
	st := clockTestStore(t)
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	uid := seedClockUser(t, st, "clockexpire@example.test")
	var banned []string
	eng := New(st, nil, nil, log)
	eng.Ban = func(_ context.Context, userID, _, _, _ string) error {
		banned = append(banned, userID)
		return nil
	}
	eng.SLA = time.Hour

	if err := st.SetAgeHold(ctx, uid, true); err != nil {
		t.Fatal(err)
	}
	if err := st.WatchlistAdd(ctx, uid, "test", 1); err != nil {
		t.Fatal(err)
	}
	// Backdate past the 1h SLA.
	pool, _ := pgxpool.New(ctx, "postgres:///profile_clock_test?host=/run/postgresql&user=postgres")
	defer pool.Close()
	if _, err := pool.Exec(ctx,
		`UPDATE users SET age_hold_since = now() - interval '2 hours' WHERE id = $1`, uid); err != nil {
		t.Fatal(err)
	}

	eng.clockPass(ctx)

	found := false
	for _, id := range banned {
		if id == uid {
			found = true
		}
	}
	if !found {
		t.Fatalf("overdue hold must ban: %v", banned)
	}
	wl, err := st.Watchlist(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range wl {
		if e.UserID == uid {
			t.Fatal("expiry must drop the roster row")
		}
	}
}

func TestClockPassDisabled(t *testing.T) {
	st := clockTestStore(t)
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	uid := seedClockUser(t, st, "clockoff@example.test")
	called := false
	eng := New(st, nil, nil, log)
	eng.Ban = func(_ context.Context, _, _, _, _ string) error {
		called = true
		return nil
	}
	// SLA zero: clock disabled, overdue holds only logged, never banned.
	eng.SLA = 0

	if err := st.SetAgeHold(ctx, uid, true); err != nil {
		t.Fatal(err)
	}
	pool, _ := pgxpool.New(ctx, "postgres:///profile_clock_test?host=/run/postgresql&user=postgres")
	defer pool.Close()
	if _, err := pool.Exec(ctx,
		`UPDATE users SET age_hold_since = now() - interval '30 days' WHERE id = $1`, uid); err != nil {
		t.Fatal(err)
	}

	eng.clockPass(ctx)
	if called {
		t.Fatal("disabled clock must never ban")
	}
}

func newClockID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	s := hex.EncodeToString(b)
	return s[0:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:32]
}

func seedClockUser(t *testing.T, s *store.Store, email string) string {
	t.Helper()
	// Unique per run: the scratch DB persists across invocations and
	// the email column is unique. The username CHECK caps at 40 chars,
	// so the name is a short hash, not the email.
	var rb [4]byte
	_, _ = rand.Read(rb[:])
	email = strings.Replace(email, "@",
		"+"+hex.EncodeToString(rb[:])+"@", 1)
	name := "cu-" + hex.EncodeToString(rb[:])
	u := &domain.User{
		ID:           newClockID(),
		Email:        email,
		Username:     &name,
		DisplayName:  name,
		PasswordHash: "x",
		Tier:         domain.TierFree,
		AgeVerified:  true,
	}
	if err := s.CreateUser(context.Background(), u); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	return u.ID
}
