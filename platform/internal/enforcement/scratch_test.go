package enforcement

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"testing"
	"time"

	"github.com/mst/charplatform/internal/devices"
	"github.com/mst/charplatform/internal/flags"
	"github.com/mst/charplatform/internal/store"
)

// newID mirrors the store's canonical hyphenated UUIDv4 without pulling
// a uuid library into the module for one test helper.
func newScratchID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	s := hex.EncodeToString(b)
	return s[0:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:32]
}

// Engine against production-shaped Postgres: real main store, real
// devices store, fake Ban. This is the test that would have caught the
// linkage-alone hole -- roster growth, fire-time review, sparing, and
// receipts all executing against real SQL instead of maps.
//
// Skips cleanly without Postgres. Uses its own scratch databases (never
// the store/devices packages' names) so parallel package runs cannot
// collide on DROP DATABASE.
func TestWaveAgainstScratchDBs(t *testing.T) {
	ctx := context.Background()
	ctl, err := store.Open(ctx, "postgres:///postgres?host=/run/postgresql&user=postgres")
	if err != nil {
		t.Skipf("no postgres: %v", err)
	}
	for _, db := range []string{"platform_wave_test", "platform_wave_devices"} {
		if _, err := ctl.Pool().Exec(ctx, "DROP DATABASE IF EXISTS "+db); err != nil {
			ctl.Close()
			t.Skipf("no postgres admin: %v", err)
		}
		if _, err := ctl.Pool().Exec(ctx, "CREATE DATABASE "+db+" OWNER platform"); err != nil {
			ctl.Close()
			t.Skipf("cannot provision scratch db: %v", err)
		}
		// pgvector is not a trusted extension: only the superuser may
		// install it, before the application role migrates.
		adb, err := store.Open(ctx, "postgres:///"+db+"?host=/run/postgresql&user=postgres")
		if err != nil {
			ctl.Close()
			t.Skipf("no postgres admin: %v", err)
		}
		if _, err := adb.Pool().Exec(ctx, "CREATE EXTENSION IF NOT EXISTS vector"); err != nil {
			adb.Close()
			ctl.Close()
			t.Skipf("pgvector unavailable: %v", err)
		}
		adb.Close()
	}
	ctl.Close()
	t.Cleanup(func() {
		if c, err := store.Open(ctx, "postgres:///postgres?host=/run/postgresql&user=postgres"); err == nil {
			c.Pool().Exec(ctx, "DROP DATABASE IF EXISTS platform_wave_test")
			c.Pool().Exec(ctx, "DROP DATABASE IF EXISTS platform_wave_devices")
			c.Close()
		}
	})

	st, err := store.Open(ctx, "postgres:///platform_wave_test?host=/run/postgresql&user=platform")
	if err != nil {
		t.Skipf("no scratch db: %v", err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	dev, err := devices.Open(ctx, "postgres:///platform_wave_devices?host=/run/postgresql&user=platform")
	if err != nil {
		t.Skipf("no devices db: %v", err)
	}
	defer dev.Close()
	if err := dev.Migrate(ctx); err != nil {
		t.Fatalf("devices migrate: %v", err)
	}

	now := time.Now().UTC()
	mkuser := func(email string) string {
		id := newScratchID()
		if _, err := st.Pool().Exec(ctx,
			`INSERT INTO users (id,email,display_name,password_hash) VALUES ($1,$2,'t','x')`,
			id, email); err != nil {
			t.Fatalf("seed user: %v", err)
		}
		return id
	}
	flag := func(uid, fam, kind string, w int) {
		if err := st.RecordFlag(ctx, flags.Flag{
			UserID: uid, Family: fam, Kind: kind, Weight: w,
			Evidence: map[string]any{}, ObservedAt: now,
		}); err != nil {
			t.Fatalf("seed flag: %v", err)
		}
	}

	// Farm: boss meets floor; three members carry earn flags plus the
	// mass-registration velocity trail and share the farm hash, clearing
	// the tightened linkage bar by breadth. Campus: two clean accounts
	// share the BOSS's hash (one banned machine in a lab of innocents).
	boss := mkuser("boss@t.test")
	m1 := mkuser("m1@t.test")
	m2 := mkuser("m2@t.test")
	m3 := mkuser("m3@t.test")
	c1 := mkuser("c1@t.test")
	c2 := mkuser("c2@t.test")
	flag(boss, flags.FamilyDevice, "hash_banned:farm", 40)
	flag(boss, flags.FamilyAttestation, "risk_band", 25)
	for _, m := range []string{m1, m2, m3} {
		flag(m, flags.FamilyEconomic, "claim_cadence_outlier", 12)
		flag(m, flags.FamilyEconomic, "pow_session_burned", 8)
		flag(m, flags.FamilyVelocity, "registration_burst", 12)
	}
	for _, u := range []string{boss, m1, m2, m3} {
		if err := dev.RecordFingerprint(ctx, u, "farm-hash", map[string]any{}); err != nil {
			t.Fatalf("farm print: %v", err)
		}
	}
	for _, u := range []string{boss, c1, c2} {
		if err := dev.RecordFingerprint(ctx, u, "lab-hash", map[string]any{}); err != nil {
			t.Fatalf("lab print: %v", err)
		}
	}

	var bans []string
	ban := func(_ context.Context, uid, _, _, _ string) error {
		bans = append(bans, uid)
		return nil
	}
	e := New(Deps{Store: st, Device: dev, Flags: st, Ban: ban, Mode: ModeEnforce, Now: func() time.Time { return now }})
	if err := e.RunScorePass(ctx); err != nil {
		t.Fatalf("score: %v", err)
	}
	e.d.Now = func() time.Time { return now.Add(5 * 24 * time.Hour) }
	n, err := e.RunWavePass(ctx)
	if err != nil {
		t.Fatalf("wave: %v", err)
	}
	banned := map[string]bool{}
	for _, b := range bans {
		banned[b] = true
	}
	for _, want := range []string{boss, m1, m2, m3} {
		if !banned[want] {
			t.Fatalf("farm %s escaped", want)
		}
	}
	for _, innocent := range []string{c1, c2} {
		if banned[innocent] {
			t.Fatalf("FALSE POSITIVE against live Postgres: %s banned on linkage alone", innocent)
		}
	}
	if n != 4 {
		t.Fatalf("banned %d, want 4", n)
	}
	// Receipts exist in the real tables, not just the fake's slices.
	var spared, reports, suspended int
	rows, err := st.Pool().Query(ctx,
		`SELECT action, COUNT(*) FROM enforcement_log GROUP BY action`)
	if err != nil {
		t.Fatalf("log read: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var action string
		var c int
		if err := rows.Scan(&action, &c); err != nil {
			t.Fatal(err)
		}
		switch action {
		case "spared_floor":
			spared = c
		case "wave_report":
			reports = c
		case "suspended":
			suspended = c
		}
	}
	if spared < 2 {
		t.Fatalf("spared_floor receipts = %d, want >= 2 (campus pair)", spared)
	}
	if reports != 1 {
		t.Fatalf("wave_report receipts = %d, want 1", reports)
	}
	if suspended != 4 {
		t.Fatalf("suspended receipts = %d, want 4", suspended)
	}
}
