package enforcement

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/mst/charplatform/internal/flags"
)

// --- fakes ----------------------------------------------------------------

type fakeCaseStore struct {
	flags      []flags.Flag
	cases      map[string]*fakeCase
	waves      []*fakeWave
	logs       []fakeLog
	nextID     int
	deletedMem []string
	spared     map[string]int
	streaks    map[string]int // user -> cross-wave spare streak
	suspended  map[string]bool
}

type fakeCase struct {
	id       string
	status   string
	members  map[string]int // user -> score_at_join
	families map[string][]string
}

type fakeWave struct {
	id      string
	firesAt time.Time
	status  string
}

type fakeLog struct {
	wave, user, action string
}

func newFakeStore() *fakeCaseStore {
	return &fakeCaseStore{cases: map[string]*fakeCase{}, suspended: map[string]bool{}}
}

// SuspendedAccounts mirrors the production skip list: already-dead
// accounts are reported so the wave skips them instead of re-banning.
func (f *fakeCaseStore) SuspendedAccounts(_ context.Context, userIDs []string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, u := range userIDs {
		if f.suspended[u] {
			out[u] = true
		}
	}
	return out, nil
}

func (f *fakeCaseStore) FlagsSince(_ context.Context, _ time.Time) ([]flags.Flag, error) {
	return f.flags, nil
}
func (f *fakeCaseStore) OpenCase(_ context.Context, userID string, score int, fams []string) (string, error) {
	f.nextID++
	id := "case-" + string(rune('a'+f.nextID))
	f.cases[id] = &fakeCase{id: id, status: "gathering",
		members: map[string]int{userID: score}, families: map[string][]string{userID: fams}}
	return id, nil
}
func (f *fakeCaseStore) AddCaseMember(_ context.Context, caseID, userID string, score int, fams []string) error {
	c, ok := f.cases[caseID]
	if !ok {
		c = &fakeCase{id: caseID, status: "gathering", members: map[string]int{}, families: map[string][]string{}}
		f.cases[caseID] = c
	}
	if old, seen := c.members[userID]; !seen || score > old {
		c.members[userID] = score
		c.families[userID] = fams
	}
	return nil
}
func (f *fakeCaseStore) CaseMembers(_ context.Context, caseID string) ([]string, error) {
	c, ok := f.cases[caseID]
	if !ok {
		return nil, nil
	}
	var out []string
	for m := range c.members {
		out = append(out, m)
	}
	return out, nil
}
func (f *fakeCaseStore) UpdateCaseStatus(_ context.Context, caseID, status string) error {
	if c, ok := f.cases[caseID]; ok {
		c.status = status
	}
	return nil
}
func (f *fakeCaseStore) OpenCases(_ context.Context) ([]string, error) {
	var out []string
	for id, c := range f.cases {
		if c.status == "gathering" {
			out = append(out, id)
		}
	}
	return out, nil
}
func (f *fakeCaseStore) OpenWave(_ context.Context, firesAt time.Time) (string, error) {
	f.nextID++
	id := "wave-" + string(rune('a'+f.nextID))
	f.waves = append(f.waves, &fakeWave{id: id, firesAt: firesAt, status: "open"})
	return id, nil
}
func (f *fakeCaseStore) OpenWaveID(_ context.Context) (string, bool, error) {
	for i := len(f.waves) - 1; i >= 0; i-- {
		if f.waves[i].status == "open" {
			return f.waves[i].id, true, nil
		}
	}
	return "", false, nil
}
func (f *fakeCaseStore) AttachCaseToWave(_ context.Context, caseID string) error {
	if c, ok := f.cases[caseID]; ok {
		c.status = "scheduled"
	}
	return nil
}
func (f *fakeCaseStore) DueWave(_ context.Context, now time.Time) (string, []string, error) {
	for _, w := range f.waves {
		if w.status == "open" && !w.firesAt.After(now) {
			var cases []string
			for id, c := range f.cases {
				if c.status == "scheduled" {
					cases = append(cases, id)
				}
			}
			return w.id, cases, nil
		}
	}
	return "", nil, nil
}
func (f *fakeCaseStore) CompleteWave(_ context.Context, waveID string, banned int, processed []string) error {
	for _, w := range f.waves {
		if w.id == waveID {
			w.status = "executed"
		}
	}
	done := map[string]bool{}
	for _, cid := range processed {
		done[cid] = true
	}
	for _, c := range f.cases {
		if c.status == "scheduled" && done[c.id] {
			c.status = "executed"
		}
	}
	return nil
}

// BumpSpared tracks consecutive spares per membership.
func (f *fakeCaseStore) BumpSpared(_ context.Context, caseID, userID string) (int, error) {
	key := caseID + "\x00" + userID
	if f.spared == nil {
		f.spared = map[string]int{}
	}
	f.spared[key]++
	return f.spared[key], nil
}

// The fake case store doubles as the flags store: linkage and review
// read the same rows the scorer reads, like production.
func (f *fakeCaseStore) RecordFlag(_ context.Context, fl flags.Flag) error {
	f.flags = append(f.flags, fl)
	return nil
}

func (f *fakeCaseStore) FlagsForUser(_ context.Context, userID string, since time.Time) ([]flags.Flag, error) {
	var out []flags.Flag
	for _, fl := range f.flags {
		if fl.UserID == userID && !fl.ObservedAt.Before(since) {
			out = append(out, fl)
		}
	}
	return out, nil
}
func (f *fakeCaseStore) LogEnforcement(_ context.Context, waveID, userID *string, action string, _ map[string]any) error {
	w, u := "", ""
	if waveID != nil {
		w = *waveID
	}
	if userID != nil {
		u = *userID
	}
	f.logs = append(f.logs, fakeLog{wave: w, user: u, action: action})
	return nil
}

// --- pure scoring tests ---------------------------------------------------

func TestScoreFamilyCap(t *testing.T) {
	mk := func(w int) flags.Flag {
		return flags.Flag{UserID: "u", Family: flags.FamilyDevice, Kind: "x", Weight: w}
	}
	s := ScoreAccount([]flags.Flag{mk(30), mk(30), mk(30)})
	if s.Total != FamilyCap {
		t.Fatalf("device family capped sum = %d, want %d", s.Total, FamilyCap)
	}
}

func TestSingleFamilyNeverMeetsFloor(t *testing.T) {
	// Even a huge single-family score must not pass: the distinct-family
	// rule is structural, not a weight.
	var fs []flags.Flag
	for i := 0; i < 20; i++ {
		fs = append(fs, flags.Flag{UserID: "u", Family: flags.FamilyDevice, Kind: "x", Weight: 40})
	}
	s := ScoreAccount(fs)
	if s.MeetsFloor() {
		t.Fatal("single-family score passed the floor")
	}
}

func TestTwoFamiliesMeetFloor(t *testing.T) {
	s := ScoreAccount([]flags.Flag{
		{UserID: "u", Family: flags.FamilyDevice, Kind: "shared_hash_banned", Weight: 40},
		{UserID: "u", Family: flags.FamilyAttestation, Kind: "canvas_match_banned", Weight: 25},
	})
	if !s.MeetsFloor() {
		t.Fatalf("65 across two families should pass: %d", s.Total)
	}
}

// --- engine tests (day-3 joiner, day-4 wave) ------------------------------

type fakeDevices struct {
	hashes map[string][]string // user -> hashes
	linked map[string][]string // hash -> users
	banned []string
}

func (d *fakeDevices) DeviceHashesForUser(_ context.Context, userID string) ([]string, error) {
	return d.hashes[userID], nil
}
func (d *fakeDevices) LinkedAccounts(_ context.Context, hashes []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, h := range hashes {
		for _, u := range d.linked[h] {
			if !seen[u] {
				seen[u] = true
				out = append(out, u)
			}
		}
	}
	return out, nil
}
func (d *fakeDevices) Ban(_ context.Context, userID, _, _ string) error {
	d.banned = append(d.banned, userID)
	return nil
}

func TestWaveCatchesDayThreeJoinerOnDayFour(t *testing.T) {
	store := newFakeStore()
	devs := &fakeDevices{
		hashes: map[string][]string{"A": {"h1"}, "B": {"h1"}, "D": {"h9"}},
		linked: map[string][]string{"h1": {"A", "B"}},
	}
	var bans []string
	ban := func(_ context.Context, uid, _, _, _ string) error {
		bans = append(bans, uid)
		store.suspended[uid] = true
		return nil
	}
	day0 := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	e := New(Deps{Store: store, Device: devs, Flags: store, Ban: ban, Mode: ModeEnforce, Now: func() time.Time { return day0 }})

	// Day 0: A flagged (device 40 + attestation 25 → floor met).
	store.flags = []flags.Flag{
		{UserID: "A", Family: flags.FamilyDevice, Kind: "shared_hash", Weight: 40, ObservedAt: day0},
		{UserID: "A", Family: flags.FamilyAttestation, Kind: "canvas", Weight: 25, ObservedAt: day0},
	}
	if err := e.RunScorePass(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Day 1: B flagged for the same technique — joins the open case.
	day1 := day0.Add(24 * time.Hour)
	e.d.Now = func() time.Time { return day1 }
	store.flags = append(store.flags,
		flags.Flag{UserID: "B", Family: flags.FamilyDevice, Kind: "shared_hash", Weight: 40, ObservedAt: day1},
		flags.Flag{UserID: "B", Family: flags.FamilyAttestation, Kind: "canvas", Weight: 25, ObservedAt: day1},
	)
	if err := e.RunScorePass(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Day 3: D flagged for a DIFFERENT technique — must still join.
	day3 := day0.Add(72 * time.Hour)
	e.d.Now = func() time.Time { return day3 }
	store.flags = append(store.flags,
		flags.Flag{UserID: "D", Family: flags.FamilyEconomic, Kind: "pow_burns", Weight: 35, ObservedAt: day3},
		flags.Flag{UserID: "D", Family: flags.FamilyVelocity, Kind: "disposable_email", Weight: 30, ObservedAt: day3},
	)
	if err := e.RunScorePass(context.Background()); err != nil {
		t.Fatal(err)
	}

	// The open wave must exist and include A, B, D.
	waveID, ok, _ := store.OpenWaveID(context.Background())
	if !ok {
		t.Fatal("no open wave")
	}
	_ = waveID
	roster := map[string]bool{}
	for _, c := range store.cases {
		for m := range c.members {
			roster[m] = true
		}
	}
	for _, want := range []string{"A", "B", "D"} {
		if !roster[want] {
			t.Fatalf("%s not in the wave roster", want)
		}
	}

	// Day 4: wave fires. A, B, D all banned.
	day4 := day0.Add(4 * 24 * time.Hour)
	e.d.Now = func() time.Time { return day4 }
	n, err := e.RunWavePass(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("banned %d, want 3 (A, B, D)", n)
	}
	if len(bans) != 3 {
		t.Fatalf("ban calls = %d, want 3", len(bans))
	}
}

func TestObserveModeLogsInsteadOfBanning(t *testing.T) {
	store := newFakeStore()
	devs := &fakeDevices{hashes: map[string][]string{"A": {"h1"}}, linked: map[string][]string{"h1": {"A"}}}
	day0 := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	e := New(Deps{Store: store, Device: devs, Flags: store, Mode: ModeObserve, Now: func() time.Time { return day0 }})
	store.flags = []flags.Flag{
		{UserID: "A", Family: flags.FamilyDevice, Kind: "x", Weight: 40, ObservedAt: day0},
		{UserID: "A", Family: flags.FamilyAttestation, Kind: "y", Weight: 30, ObservedAt: day0},
	}
	if err := e.RunScorePass(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.d.Now = func() time.Time { return day0.Add(5 * 24 * time.Hour) }
	n, err := e.RunWavePass(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("observe mode banned %d accounts", n)
	}
	saw := false
	for _, l := range store.logs {
		if l.action == "would_suspend" && l.user == "A" {
			saw = true
		}
	}
	if !saw {
		t.Fatal("observe mode did not record would_suspend")
	}
}

func TestExecutionSweepSparesZeroFlagLateAlt(t *testing.T) {
	// E creates a new account on A's hash the day before the wave fires.
	// The execution-time sweep must pull E into the roster with an
	// honest linkage flag -- but E's own flags (40, single family) miss
	// the floor, so the fire-time review spares E while banning A.
	// Linkage alone never bans; this test pins that guarantee.
	store := newFakeStore()
	devs := &fakeDevices{
		hashes: map[string][]string{"A": {"h1"}, "E": {"h1"}},
		linked: map[string][]string{"h1": {"A", "E"}},
	}
	var bans []string
	ban := func(_ context.Context, uid, _, _, _ string) error {
		bans = append(bans, uid)
		store.suspended[uid] = true
		return nil
	}
	day0 := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	e := New(Deps{Store: store, Device: devs, Flags: store, Ban: ban, Mode: ModeEnforce, Now: func() time.Time { return day0 }})
	store.flags = []flags.Flag{
		{UserID: "A", Family: flags.FamilyDevice, Kind: "x", Weight: 40, ObservedAt: day0},
		{UserID: "A", Family: flags.FamilyAttestation, Kind: "y", Weight: 30, ObservedAt: day0},
	}
	if err := e.RunScorePass(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.d.Now = func() time.Time { return day0.Add(4 * 24 * time.Hour) }
	n, err := e.RunWavePass(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || len(bans) != 1 || bans[0] != "A" {
		t.Fatalf("banned=%v n=%d, want exactly [A]", bans, n)
	}
	// E joined honestly: one linkage flag, single family, spared on record.
	var linkage int
	for _, fl := range store.flags {
		if fl.UserID == "E" && fl.Family == flags.FamilyDevice {
			linkage++
		}
	}
	if linkage != 1 {
		t.Fatalf("E has %d device flags, want exactly 1 linkage flag", linkage)
	}
	sawSpared := false
	for _, l := range store.logs {
		if l.action == "spared_floor" && l.user == "E" {
			sawSpared = true
		}
		if l.action == "suspended" && l.user == "E" {
			t.Fatal("E was suspended on linkage alone")
		}
	}
	if !sawSpared {
		t.Fatal("no spared_floor receipt for E")
	}
}

// Cap-hit: 510 qualifying members in one wave. The executor must ban
// exactly MaxPerRun, leave the tail unvisited, and keep the case
// scheduled (not closed) so the tail rides the next wave.
func TestMaxPerRunCapHitLeavesTailScheduled(t *testing.T) {
	store := newFakeStore()
	devs := &fakeDevices{hashes: map[string][]string{}, linked: map[string][]string{}}
	var bans []string
	ban := func(_ context.Context, uid, _, _, _ string) error {
		bans = append(bans, uid)
		return nil
	}
	day0 := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	e := New(Deps{Store: store, Device: devs, Flags: store, Ban: ban, Mode: ModeEnforce, Now: func() time.Time { return day0 }})

	const n = MaxPerRun + 10
	for i := 0; i < n; i++ {
		uid := "cap-" + string(rune('a'+i%26)) + "-" + string(rune('a'+(i/26)%26)) + string(rune('0'+(i/676)%10))
		store.flags = append(store.flags,
			flags.Flag{UserID: uid, Family: flags.FamilyDevice, Kind: "h", Weight: 40, ObservedAt: day0},
			flags.Flag{UserID: uid, Family: flags.FamilyAttestation, Kind: "c", Weight: 25, ObservedAt: day0},
		)
	}
	if err := e.RunScorePass(context.Background()); err != nil {
		t.Fatal(err)
	}
	day4 := day0.Add(4 * 24 * time.Hour)
	e.d.Now = func() time.Time { return day4 }
	banned, err := e.RunWavePass(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if banned != MaxPerRun {
		t.Fatalf("cap must stop at %d, banned %d", MaxPerRun, banned)
	}
	if len(bans) != MaxPerRun {
		t.Fatalf("ban func must fire %d times, got %d", MaxPerRun, len(bans))
	}
	// The tail was never visited: its case must still be scheduled.
	for _, c := range store.cases {
		if c.status == "executed" {
			t.Fatalf("case %s must not close with an unvisited tail", c.id)
		}
	}
	var executed int
	for _, w := range store.waves {
		if w.status == "executed" {
			executed++
		}
	}
	if executed != 1 {
		t.Fatalf("wave must still complete with a partial roster: %+v", store.waves)
	}
}

// Persistent linkage: the same linkage-only member spared across three
// waves must earn the corroborating persistent_linkage flag (which
// still needs a second family to schedule anything).
func TestPersistentLinkageAfterThreeSpares(t *testing.T) {
	store := newFakeStore()
	devs := &fakeDevices{
		hashes: map[string][]string{"A": {"h1"}, "E": {"h1"}},
		linked: map[string][]string{"h1": {"A", "E"}},
	}
	ban := func(_ context.Context, uid, _, _, _ string) error {
		store.suspended[uid] = true
		return nil
	}
	day0 := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	e := New(Deps{Store: store, Device: devs, Flags: store, Ban: ban, Mode: ModeEnforce, Now: func() time.Time { return day0 }})

	// A qualifies (device 40 + attestation 25); E has no flags of its
	// own and joins purely through the h1 linkage sweep.
	store.flags = []flags.Flag{
		{UserID: "A", Family: flags.FamilyDevice, Kind: "h", Weight: 40, ObservedAt: day0},
		{UserID: "A", Family: flags.FamilyAttestation, Kind: "c", Weight: 25, ObservedAt: day0},
	}
	// Each cycle scores at T and fires at T+4d (WaveDelay), so every
	// wave is due when its pass runs. E joins each cycle through the
	// h1 sweep with no flags of its own and is spared each time.
	for wave := 0; wave < 3; wave++ {
		base := day0.Add(time.Duration(wave*5) * 24 * time.Hour)
		e.d.Now = func() time.Time { return base }
		if err := e.RunScorePass(context.Background()); err != nil {
			t.Fatal(err)
		}
		fire := base.Add(4 * 24 * time.Hour)
		e.d.Now = func() time.Time { return fire }
		if _, err := e.RunWavePass(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	found := false
	for _, f := range store.flags {
		if f.UserID == "E" && f.Kind == "persistent_linkage" && f.Weight == PersistentLinkageWeight {
			found = true
		}
	}
	if !found {
		t.Fatal("three spares must escalate to a persistent_linkage flag")
	}
	if store.suspended["E"] {
		t.Fatal("escalation is attention, never a ban: E must stay unsuspended")
	}
}

// Zero-member wave: a due wave with no roster must complete cleanly
// with zero bans and a wave_report, not error or hang.
func TestZeroMemberWaveCompletes(t *testing.T) {
	store := newFakeStore()
	devs := &fakeDevices{hashes: map[string][]string{}, linked: map[string][]string{}}
	calls := 0
	ban := func(_ context.Context, _, _, _, _ string) error {
		calls++
		return nil
	}
	day0 := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	e := New(Deps{Store: store, Device: devs, Flags: store, Ban: ban, Mode: ModeEnforce, Now: func() time.Time { return day0 }})
	store.waves = append(store.waves, &fakeWave{id: "wave-empty", firesAt: day0, status: "open"})

	banned, err := e.RunWavePass(context.Background())
	if err != nil {
		t.Fatalf("empty wave must not error: %v", err)
	}
	if banned != 0 || calls != 0 {
		t.Fatalf("empty wave must ban nothing: %d %d", banned, calls)
	}
	if store.waves[0].status != "executed" {
		t.Fatal("empty wave must still complete")
	}
	found := false
	for _, l := range store.logs {
		if l.action == "wave_report" {
			found = true
		}
	}
	if !found {
		t.Fatal("empty wave must still write its wave_report receipt")
	}
}

// Ban-error continue: one failing suspension must not abort the wave;
// the rest ban and the wave completes.
func TestBanErrorContinuesWave(t *testing.T) {
	store := newFakeStore()
	devs := &fakeDevices{hashes: map[string][]string{}, linked: map[string][]string{}}
	var bans []string
	ban := func(_ context.Context, uid, _, _, _ string) error {
		if uid == "bad" {
			return fmt.Errorf("backend down")
		}
		bans = append(bans, uid)
		return nil
	}
	day0 := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	e := New(Deps{Store: store, Device: devs, Flags: store, Ban: ban, Mode: ModeEnforce, Now: func() time.Time { return day0 }})
	for _, uid := range []string{"good1", "bad", "good2"} {
		store.flags = append(store.flags,
			flags.Flag{UserID: uid, Family: flags.FamilyDevice, Kind: "h", Weight: 40, ObservedAt: day0},
			flags.Flag{UserID: uid, Family: flags.FamilyAttestation, Kind: "c", Weight: 25, ObservedAt: day0},
		)
	}
	if err := e.RunScorePass(context.Background()); err != nil {
		t.Fatal(err)
	}
	day4 := day0.Add(4 * 24 * time.Hour)
	e.d.Now = func() time.Time { return day4 }
	banned, err := e.RunWavePass(context.Background())
	if err != nil {
		t.Fatalf("ban error must not abort the wave: %v", err)
	}
	if banned != 2 || len(bans) != 2 {
		t.Fatalf("wave must ban the healthy two: %d %v", banned, bans)
	}
}

func (f *fakeCaseStore) BumpSparedStreak(_ context.Context, userID string) (int, error) {
	if f.streaks == nil {
		f.streaks = map[string]int{}
	}
	f.streaks[userID]++
	return f.streaks[userID], nil
}

func (f *fakeCaseStore) ResetSparedStreak(_ context.Context, userID string) error {
	delete(f.streaks, userID)
	return nil
}
