package quarantine

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/mst/charplatform/internal/devices"
	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/flags"
	"github.com/mst/charplatform/internal/store"
)

// Wiring tests for inspect(): the pure FailReasons rules are pinned
// elsewhere; these drive signal assembly through fakes — TTLs,
// fail-open abstains, release fingerprinting, and the capacity hold.

type fakeQStore struct {
	user      *domain.User
	userErr   error
	hashes    map[string][]string
	linked    map[string][]string
	fps       map[string][]devices.Fingerprint
	fpErr     error
	velocity  int
	velErr    error
	burns     int
	premature int
	fast      int
	claimErr  error
	seenJA4   bool
	ja4Err    error
	geo       store.ReleasedGeo
	geoOK     bool
	geoErr    error
	bad       map[string]bool
	badErr    error
	flags     []flags.Flag
	resolved  map[int64]string
	resolveErr error
}

func (f *fakeQStore) DueQuarantines(_ context.Context, _ int) ([]store.QuarantineRow, error) {
	return nil, nil
}
func (f *fakeQStore) ResolveQuarantine(_ context.Context, id int64, status string, _ map[string]any) error {
	if f.resolveErr != nil {
		return f.resolveErr
	}
	if f.resolved == nil {
		f.resolved = map[int64]string{}
	}
	f.resolved[id] = status
	return nil
}
func (f *fakeQStore) SubnetAccountVelocity(_ context.Context, _ string, _ time.Time) (int, error) {
	return f.velocity, f.velErr
}
func (f *fakeQStore) SeenJA4(_ context.Context, _, _ string, _ int64, _ time.Time) (bool, error) {
	return f.seenJA4, f.ja4Err
}
func (f *fakeQStore) LatestReleasedGeo(_ context.Context, _ string) (store.ReleasedGeo, bool, error) {
	return f.geo, f.geoOK, f.geoErr
}
func (f *fakeQStore) ClaimReasonCount(_ context.Context, _ string, _ time.Time, prefix string) (int, error) {
	if f.claimErr != nil {
		return 0, f.claimErr
	}
	switch prefix {
	case "burn:":
		return f.burns, nil
	case "burn:premature":
		return f.premature, nil
	case "flag:fast_landing":
		return f.fast, nil
	}
	return 0, nil
}
func (f *fakeQStore) RecordFlag(_ context.Context, fl flags.Flag) error {
	f.flags = append(f.flags, fl)
	return nil
}
func (f *fakeQStore) UserByID(_ context.Context, _ string) (*domain.User, error) {
	if f.userErr != nil {
		return nil, f.userErr
	}
	return f.user, nil
}
func (f *fakeQStore) FlaggedOrSuspendedCount(_ context.Context, ids []string, _ time.Time) (int, error) {
	if f.badErr != nil {
		return 0, f.badErr
	}
	n := 0
	for _, id := range ids {
		if f.bad[id] {
			n++
		}
	}
	return n, nil
}

type fakeQDevices struct {
	hashes map[string][]string
	linked map[string][]string
	fps    map[string][]devices.Fingerprint
	fpErr  error
	record []string
}

func (f *fakeQDevices) DeviceHashesForUser(_ context.Context, userID string) ([]string, error) {
	return f.hashes[userID], nil
}
func (f *fakeQDevices) LinkedAccounts(_ context.Context, hashes []string) ([]string, error) {
	var out []string
	for _, h := range hashes {
		out = append(out, f.linked[h]...)
	}
	return out, nil
}
func (f *fakeQDevices) FingerprintsForUser(_ context.Context, userID string) ([]devices.Fingerprint, error) {
	if f.fpErr != nil {
		return nil, f.fpErr
	}
	return f.fps[userID], nil
}
func (f *fakeQDevices) RecordFingerprint(_ context.Context, userID, h string, _ map[string]any) error {
	f.record = append(f.record, userID+"\x00"+h)
	return nil
}

func testEngine(fs *fakeQStore, dev Devices) *Engine {
	return New(fs, dev, slog.New(slog.NewTextHandler(os.Stderr, nil)))
}

func baseRow() store.QuarantineRow {
	return store.QuarantineRow{ID: 7, UserID: "u1", SessionTokenHash: "s1",
		DeviceHash: "h-new", SubnetHash: "sn1", DeviceBuckets: map[string]string{"gpu": "apple"}}
}

func TestInspectGraphBadHolds(t *testing.T) {
	fs := &fakeQStore{
		user:   &domain.User{},
		hashes: map[string][]string{},
		bad:    map[string]bool{"bad1": true, "bad2": true},
	}
	dev := &fakeQDevices{
		hashes: map[string][]string{"u1": {"h-old"}},
		linked: map[string][]string{"h-new": {"u1", "bad1", "bad2"}},
		fps:    map[string][]devices.Fingerprint{},
	}
	e := testEngine(fs, dev)
	if err := e.inspect(context.Background(), baseRow()); err != nil {
		t.Fatal(err)
	}
	if fs.resolved[7] != store.QuarantineHeld {
		t.Fatalf("graph-bad must hold: %v", fs.resolved)
	}
	if len(fs.flags) != 1 || fs.flags[0].Kind != "quarantine_hold" {
		t.Fatalf("hold must record one quarantine_hold flag: %+v", fs.flags)
	}
}

func TestInspectCleanReleasesAndRegisters(t *testing.T) {
	fs := &fakeQStore{user: &domain.User{}}
	dev := &fakeQDevices{
		hashes: map[string][]string{"u1": {"h-old"}},
		linked: map[string][]string{"h-new": {"u1"}},
		fps:    map[string][]devices.Fingerprint{},
	}
	e := testEngine(fs, dev)
	if err := e.inspect(context.Background(), baseRow()); err != nil {
		t.Fatal(err)
	}
	if fs.resolved[7] != store.QuarantineReleased {
		t.Fatalf("clean inspection must release: %v", fs.resolved)
	}
	if len(fs.flags) != 0 {
		t.Fatalf("release must flag nothing: %+v", fs.flags)
	}
	found := false
	for _, r := range dev.record {
		if r == "u1\x00h-new" {
			found = true
		}
	}
	if !found {
		t.Fatalf("release must register the fingerprint: %v", dev.record)
	}
}

func TestInspectFailureFailOpen(t *testing.T) {
	// Every lookup errors: inspection must abstain (release), never
	// hold on missing telemetry.
	fs := &fakeQStore{
		user:     &domain.User{},
		velErr:   errors.New("down"),
		claimErr: errors.New("down"),
		ja4Err:   errors.New("down"),
		geoErr:   errors.New("down"),
		badErr:   errors.New("down"),
	}
	dev := &fakeQDevices{
		hashes: map[string][]string{"u1": {"h-old"}},
		linked: map[string][]string{"h-new": {"u1"}},
		fps:    map[string][]devices.Fingerprint{},
		fpErr:  errors.New("down"),
	}
	e := testEngine(fs, dev)
	if err := e.inspect(context.Background(), baseRow()); err != nil {
		t.Fatal(err)
	}
	if fs.resolved[7] != store.QuarantineReleased {
		t.Fatalf("total telemetry failure must release, not hold: %v", fs.resolved)
	}
}

func TestInspectRosterFullHolds(t *testing.T) {
	fs := &fakeQStore{user: &domain.User{}}
	dev := &fakeQDevices{
		hashes: map[string][]string{"u1": {"h1", "h2", "h3"}},
		linked: map[string][]string{"h-new": {"u1"}},
		fps:    map[string][]devices.Fingerprint{},
	}
	e := testEngine(fs, dev)
	if err := e.inspect(context.Background(), baseRow()); err != nil {
		t.Fatal(err)
	}
	if fs.resolved[7] != store.QuarantineHeld {
		t.Fatalf("full roster must hold at release: %v", fs.resolved)
	}
}

func TestInspectJA4NeedsCompany(t *testing.T) {
	newJA4 := baseRow()
	newJA4.TLSJA4 = "novel-ja4"
	// Novel JA4 alone: release.
	fs := &fakeQStore{user: &domain.User{}, seenJA4: false}
	dev := &fakeQDevices{
		hashes: map[string][]string{"u1": {"h-old"}},
		linked: map[string][]string{"h-new": {"u1"}},
		fps:    map[string][]devices.Fingerprint{},
	}
	e := testEngine(fs, dev)
	if err := e.inspect(context.Background(), newJA4); err != nil {
		t.Fatal(err)
	}
	if fs.resolved[newJA4.ID] != store.QuarantineReleased {
		t.Fatalf("novel JA4 alone must release: %v", fs.resolved)
	}
	// Novel JA4 + burn history: hold.
	fs2 := &fakeQStore{user: &domain.User{}, seenJA4: false, burns: 3}
	e2 := testEngine(fs2, dev)
	row2 := baseRow()
	row2.ID = 8
	row2.TLSJA4 = "novel-ja4"
	if err := e2.inspect(context.Background(), row2); err != nil {
		t.Fatal(err)
	}
	if fs2.resolved[8] != store.QuarantineHeld {
		t.Fatalf("novel JA4 with company must hold: %v", fs2.resolved)
	}
}
