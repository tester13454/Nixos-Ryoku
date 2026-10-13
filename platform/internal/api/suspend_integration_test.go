package api

// DB-backed integration tests for the ban system: suspendAccount's full
// receipt chain, appeals grant/deny reversal, and the test-account
// immunity choke on both doors.
//
// They need a reachable Postgres and skip cleanly without one. Scratch
// database names are package-private (platform_api_test +
// platform_api_devices_test) so parallel `go test ./...` runs never
// share tables with the store/devices packages' own scratch DBs.

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mst/charplatform/internal/config"
	"github.com/mst/charplatform/internal/devices"
	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/store"
)

func rawPool(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	return pgxpool.New(ctx, dsn)
}

const (
	apiScratchDB        = "platform_api_test"
	apiDevicesScratchDB = "platform_api_devices_test"
)

func apiAdminDSN(db string) string {
	return "postgres:///" + db + "?host=/run/postgresql&user=postgres"
}

func apiAppDSN(db string) string {
	return "postgres:///" + db + "?host=/run/postgresql&user=platform"
}

func TestMain(m *testing.M) {
	ctx := context.Background()
	ctl, err := rawPool(ctx, apiAdminDSN("postgres"))
	if err != nil {
		os.Exit(m.Run())
	}
	for _, db := range []string{apiScratchDB, apiDevicesScratchDB} {
		ctl.Exec(ctx, "DROP DATABASE IF EXISTS "+db)
		if _, err := ctl.Exec(ctx, "CREATE DATABASE "+db+" OWNER platform"); err != nil {
			ctl.Close()
			os.Exit(m.Run())
		}
	}
	ctl.Close()

	admin, err := rawPool(ctx, apiAdminDSN(apiScratchDB))
	if err != nil {
		os.Exit(m.Run())
	}
	if _, err := admin.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS vector"); err != nil {
		admin.Close()
		os.Exit(m.Run())
	}
	admin.Close()

	code := m.Run()

	if cleanup, err := rawPool(ctx, apiAdminDSN("postgres")); err == nil {
		cleanup.Exec(ctx, "DROP DATABASE IF EXISTS "+apiScratchDB)
		cleanup.Exec(ctx, "DROP DATABASE IF EXISTS "+apiDevicesScratchDB)
		cleanup.Close()
	}
	os.Exit(code)
}

func apiTestStore(t *testing.T) *store.Store {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(ctx, apiAppDSN(apiScratchDB))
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

// seedBanUser inserts a minimal account with a unique email (tests
// share the scratch DB, so unique emails prevent cross-test residue
// from colliding). Returns the user id.
func seedBanUser(t *testing.T, s *store.Store, email string) string {
	t.Helper()
	ctx := context.Background()
	name := "tu-" + strings.ReplaceAll(email, "@", "-at-")
	u := &domain.User{
		ID:           newID(),
		Email:        email,
		Username:     &name,
		DisplayName:  name,
		PasswordHash: "x",
		Tier:         domain.TierFree,
		AgeVerified:  true,
	}
	if err := s.CreateUser(ctx, u); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	return u.ID
}

func apiTestDevices(t *testing.T) *devices.Store {
	t.Helper()
	ctx := context.Background()
	d, err := devices.Open(ctx, apiAppDSN(apiDevicesScratchDB))
	if err != nil {
		t.Skipf("no devices database: %v", err)
	}
	if err := d.Migrate(ctx); err != nil {
		t.Skipf("devices migrations unavailable: %v", err)
	}
	t.Cleanup(func() {})
	return d
}

func apiTestServer(st *store.Store, dev *devices.Store) *Server {
	return &Server{
		cfg:     &config.Config{SuspendDryRun: false},
		store:   st,
		devices: dev,
		log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

// TestSuspendAccountFullChain executes the kill switch end to end and
// asserts every receipt: suspended flag, attestation block, revoked
// sessions, device+IP bans with F1 linkage flags, auto-filed appeal.
func TestSuspendAccountFullChain(t *testing.T) {
	st := apiTestStore(t)
	dev := apiTestDevices(t)
	srv := apiTestServer(st, dev)
	ctx := context.Background()

	uid := seedBanUser(t, st, "fullchain@example.test")
	// A live session plus a device fingerprint, so revocation and the
	// device-ban chain have something to act on.
	if err := st.PutSession(ctx, "sesshash-fullchain", uid, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if err := dev.RecordFingerprint(ctx, uid, "fp-fullchain", map[string]any{"gpu": "apple"}); err != nil {
		t.Fatalf("seed fingerprint: %v", err)
	}

	if err := srv.suspendAccount(ctx, uid, "iphash-fullchain", "underage_self_report", ""); err != nil {
		t.Fatalf("suspend: %v", err)
	}

	u, err := st.UserByID(ctx, uid)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if !u.Suspended {
		t.Fatal("account must be suspended")
	}
	if !u.CoinEarningBlocked || u.RiskScore != 100 {
		t.Fatalf("attestation must be blocked at 100: %+v", u)
	}
	if _, err := st.UserBySessionHash(ctx, "sesshash-fullchain"); err == nil {
		t.Fatal("sessions must be revoked")
	}
	if banned, err := dev.IsBannedDevice(ctx, "fp-fullchain"); err != nil || !banned {
		t.Fatalf("device must be banned: %v %v", banned, err)
	}
	if banned, err := dev.IsBannedIP(ctx, "iphash-fullchain"); err != nil || !banned {
		t.Fatalf("ip must be banned: %v %v", banned, err)
	}
	appeals, err := st.AppealsForUser(ctx, uid, 5)
	if err != nil || len(appeals) == 0 {
		t.Fatalf("appeal receipt must be auto-filed: %v %d", err, len(appeals))
	}
	if appeals[0].Status != "open" {
		t.Fatalf("appeal must start open: %+v", appeals[0])
	}
}

// TestSuspendAccountDryRun pins the kill-switch: nothing mutates.
func TestSuspendAccountDryRun(t *testing.T) {
	st := apiTestStore(t)
	srv := apiTestServer(st, nil)
	srv.cfg.SuspendDryRun = true
	ctx := context.Background()

	uid := seedBanUser(t, st, "dryrun@example.test")
	if err := srv.suspendAccount(ctx, uid, "ip", "underage_self_report", ""); err != nil {
		t.Fatalf("dry-run must not error: %v", err)
	}
	u, err := st.UserByID(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	if u.Suspended || u.CoinEarningBlocked {
		t.Fatalf("dry-run must not mutate: %+v", u)
	}
	appeals, _ := st.AppealsForUser(ctx, uid, 5)
	if len(appeals) != 0 {
		t.Fatal("dry-run must not file appeals")
	}
}

// TestSuspendAccountTestImmunity pins the single choke point: a tagged
// account keeps everything, and the refusal is logged.
func TestSuspendAccountTestImmunity(t *testing.T) {
	st := apiTestStore(t)
	srv := apiTestServer(st, nil)
	ctx := context.Background()

	uid := seedBanUser(t, st, "immune@example.test")
	pool, err := rawPool(ctx, apiAppDSN(apiScratchDB))
	if err != nil {
		t.Skipf("no db: %v", err)
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, `UPDATE users SET is_test = TRUE WHERE id = $1`, uid); err != nil {
		t.Fatal(err)
	}
	if err := st.PutSession(ctx, "sesshash-immune", uid, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	if err := srv.suspendAccount(ctx, uid, "ip", "underage_self_report", ""); err != nil {
		t.Fatalf("immunity refusal must not error: %v", err)
	}
	u, err := st.UserByID(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	if u.Suspended {
		t.Fatal("test account must not be suspended")
	}
	if _, err := st.UserBySessionHash(ctx, "sesshash-immune"); err != nil {
		t.Fatal("test account sessions must survive")
	}
	var n int
	if err := pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM enforcement_log WHERE user_id = $1 AND action = 'test_account_would_suspend'`,
		uid).Scan(&n); err != nil || n != 1 {
		t.Fatalf("refusal must be logged once: %v %d", err, n)
	}
}

// TestAppealGrantReversesEverything suspends an account with a device
// ban, then grants the appeal and asserts the full reversal: flags
// cleared, earning unblocked, device + IP unbanned, appeal granted.
func TestAppealGrantReversesEverything(t *testing.T) {
	st := apiTestStore(t)
	dev := apiTestDevices(t)
	srv := apiTestServer(st, dev)
	ctx := context.Background()

	uid := seedBanUser(t, st, "grantrev@example.test")
	if err := dev.RecordFingerprint(ctx, uid, "fp-grantrev", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if err := srv.suspendAccount(ctx, uid, "iphash-grantrev", "underage_self_report", ""); err != nil {
		t.Fatalf("suspend: %v", err)
	}
	appeals, err := st.AppealsForUser(ctx, uid, 5)
	if err != nil || len(appeals) == 0 {
		t.Fatalf("need an open appeal: %v", err)
	}
	reviewer := &domain.User{ID: seedBanUser(t, st, "reviewer-grant@example.test"), Role: "reviewer"}

	body := strings.NewReader(`{"reason":"verified adult"}`)
	req := httptest.NewRequest("POST", "/api/review/appeals/"+appeals[0].ID+"/grant", body)
	req.SetPathValue("id", appeals[0].ID)
	rec := httptest.NewRecorder()
	srv.handleGrantAppeal(rec, req, reviewer)
	if rec.Code != 200 {
		t.Fatalf("grant must succeed: %d %s", rec.Code, rec.Body.String())
	}

	u, _ := st.UserByID(ctx, uid)
	if u.Suspended || u.CoinEarningBlocked {
		t.Fatalf("grant must unsuspend + unblock: %+v", u)
	}
	if banned, _ := dev.IsBannedDevice(ctx, "fp-grantrev"); banned {
		t.Fatal("grant must unban the device")
	}
	if banned, _ := dev.IsBannedIP(ctx, "iphash-grantrev"); banned {
		t.Fatal("grant must unban the IP")
	}
	a, err := st.AppealByID(ctx, appeals[0].ID)
	if err != nil || a.Status != "granted" {
		t.Fatalf("appeal must be granted: %+v %v", a, err)
	}

	// Double-decide must conflict, not re-execute.
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest("POST", "/api/review/appeals/"+appeals[0].ID+"/grant",
		strings.NewReader(`{"reason":"again"}`))
	req2.SetPathValue("id", appeals[0].ID)
	srv.handleGrantAppeal(rec2, req2, reviewer)
	if rec2.Code != 409 {
		t.Fatalf("second verdict must 409, got %d", rec2.Code)
	}
}

// TestAppealDenyStands pins the denial path: suspension and bans
// remain, the appeal records the verdict.
func TestAppealDenyStands(t *testing.T) {
	st := apiTestStore(t)
	srv := apiTestServer(st, nil)
	ctx := context.Background()

	uid := seedBanUser(t, st, "denystand@example.test")
	if err := srv.suspendAccount(ctx, uid, "ip", "underage_self_report", ""); err != nil {
		t.Fatalf("suspend: %v", err)
	}
	appeals, err := st.AppealsForUser(ctx, uid, 5)
	if err != nil || len(appeals) == 0 {
		t.Fatalf("need an open appeal: %v", err)
	}
	reviewer := &domain.User{ID: seedBanUser(t, st, "reviewer-deny@example.test"), Role: "reviewer"}
	req := httptest.NewRequest("POST", "/api/review/appeals/"+appeals[0].ID+"/deny",
		strings.NewReader(`{"reason":"confirmed minor"}`))
	req.SetPathValue("id", appeals[0].ID)
	rec := httptest.NewRecorder()
	srv.handleDenyAppeal(rec, req, reviewer)
	if rec.Code != 200 {
		t.Fatalf("deny must succeed: %d %s", rec.Code, rec.Body.String())
	}
	u, _ := st.UserByID(ctx, uid)
	if !u.Suspended {
		t.Fatal("deny must leave the suspension standing")
	}
	a, _ := st.AppealByID(ctx, appeals[0].ID)
	if a.Status != "denied" {
		t.Fatalf("appeal must be denied: %+v", a)
	}
}

// TestAppealVerdictRequiresReason pins the validation gate: a verdict
// without a reason must 400 and leave the appeal open.
func TestAppealVerdictRequiresReason(t *testing.T) {
	st := apiTestStore(t)
	srv := apiTestServer(st, nil)
	ctx := context.Background()

	uid := seedBanUser(t, st, "noreason@example.test")
	if _, err := st.RecordAppeal(ctx, uid); err != nil {
		t.Fatalf("file: %v", err)
	}
	appeals, err := st.AppealsForUser(ctx, uid, 5)
	if err != nil || len(appeals) == 0 {
		t.Fatalf("need an open appeal: %v", err)
	}
	reviewer := &domain.User{ID: seedBanUser(t, st, "reviewer-reason@example.test"), Role: "reviewer"}
	for _, path := range []string{"grant", "deny"} {
		req := httptest.NewRequest("POST", "/api/review/appeals/"+appeals[0].ID+"/"+path,
			strings.NewReader(`{"reason":""}`))
		req.SetPathValue("id", appeals[0].ID)
		rec := httptest.NewRecorder()
		if path == "grant" {
			srv.handleGrantAppeal(rec, req, reviewer)
		} else {
			srv.handleDenyAppeal(rec, req, reviewer)
		}
		if rec.Code != 400 {
			t.Fatalf("%s without reason must 400, got %d", path, rec.Code)
		}
	}
	a, _ := st.AppealByID(ctx, appeals[0].ID)
	if a.Status != "open" {
		t.Fatalf("appeal must still be open: %+v", a)
	}
}

// TestCapGraceRecallLocksToQuota: graced accounts read newest-first
// up to quota; everyone else passes through untouched.
func TestCapGraceRecallLocksToQuota(t *testing.T) {
	st := apiTestStore(t)
	srv := &Server{cfg: &config.Config{MemoryQuotaBytes: 100}, store: st}
	ctx := context.Background()

	mkcard := func(ts time.Time, body string) store.RecalledCard {
		return store.RecalledCard{MemoryCard: domain.MemoryCard{
			Content: body, CreatedAt: ts,
		}}
	}
	oldT := time.Now().UTC().Add(-time.Hour)
	newT := time.Now().UTC()
	cards := []store.RecalledCard{
		mkcard(oldT, "old card body here"),
		mkcard(newT, "new card body here"),
	}

	// Free account (no sub row): untouched, original order kept.
	got := srv.capGraceRecall(ctx, seedBanUser(t, st, "gracefree@example.test"), cards)
	if len(got) != 2 {
		t.Fatalf("free accounts must pass through: %d", len(got))
	}

	// Graced account: newest first, cut at quota (100 bytes; each
	// card is ~20+4096, so only the newest fits).
	uid := seedBanUser(t, st, "gracelocked@example.test")
	pool, err := rawPool(ctx, apiAppDSN(apiScratchDB))
	if err != nil {
		t.Skipf("no db: %v", err)
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, `
INSERT INTO memory_overage_subs (user_id, active_until, grace_since, prompt_earn)
VALUES ($1, now() - interval '1 hour', now() - interval '1 hour', TRUE)`, uid); err != nil {
		t.Fatal(err)
	}
	got = srv.capGraceRecall(ctx, uid, cards)
	if len(got) != 1 {
		t.Fatalf("grace must cap to newest-only: %d", len(got))
	}
	if got[0].MemoryCard.Content != "new card body here" {
		t.Fatalf("grace must keep the newest: %q", got[0].MemoryCard.Content)
	}
}

// TestStylePackPurchasesAndActivate end-to-end: catalog → insufficient
// coins → funded purchase (auto-activates) → re-activation allowed →
// unowned activation refused → house default always allowed.
func TestStylePackPurchasesAndActivate(t *testing.T) {
	st := apiTestStore(t)
	srv := &Server{cfg: &config.Config{SuspendDryRun: false}, store: st,
		log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ctx := context.Background()
	uid := seedBanUser(t, st, "premium@example.test")
	caller := &domain.User{ID: uid}

	// Purchase with no coins: 402.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/me/premium/style/spicy/purchase", nil)
	req.SetPathValue("id", "spicy")
	srv.handlePurchasePack(rec, req, caller)
	if rec.Code != 402 {
		t.Fatalf("broke purchase must 402, got %d", rec.Code)
	}

	// Fund; purchase succeeds and auto-activates.
	if _, err := st.CreditCoins(ctx, uid, 25, "t", "test", "B", 1.0, nil); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/me/premium/style/spicy/purchase", nil)
	req.SetPathValue("id", "spicy")
	srv.handlePurchasePack(rec, req, caller)
	if rec.Code != 200 {
		t.Fatalf("purchase must succeed: %d %s", rec.Code, rec.Body.String())
	}

	// Activation of the owned pack: 200.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/me/style-pack",
		strings.NewReader(`{"pack":"spicy"}`))
	srv.handleSetActivePack(rec, req, caller)
	if rec.Code != 200 {
		t.Fatalf("owned activation must succeed: %d", rec.Code)
	}
	got, _ := st.StylePack(ctx, uid)
	if got != "spicy" {
		t.Fatalf("active pack: %q", got)
	}

	// Activation of an unowned pack: 402.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/me/style-pack",
		strings.NewReader(`{"pack":"worldbuilding"}`))
	srv.handleSetActivePack(rec, req, caller)
	if rec.Code != 402 {
		t.Fatalf("unowned activation must 402, got %d", rec.Code)
	}

	// House default (empty): always allowed.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/me/style-pack",
		strings.NewReader(`{"pack":""}`))
	srv.handleSetActivePack(rec, req, caller)
	if rec.Code != 200 {
		t.Fatalf("default activation must succeed: %d", rec.Code)
	}

	// Unknown pack: 404.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/me/style-pack",
		strings.NewReader(`{"pack":"nonexistent"}`))
	srv.handleSetActivePack(rec, req, caller)
	if rec.Code != 404 {
		t.Fatalf("unknown pack must 404, got %d", rec.Code)
	}
}
