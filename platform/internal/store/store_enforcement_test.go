package store

import (
	"context"
	"testing"
	"time"

	"github.com/mst/charplatform/internal/flags"
)

func TestFlagCaseWaveLifecycle(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	now := time.Now().UTC()

	// Two users, one wave: u1 qualifies (two families), u2 is linked in.
	u1 := seedUser(t, s)
	u2 := seedUser(t, s)

	em := flags.New(s)
	if err := em.Record(ctx, u1, flags.FamilyDevice, "hash_banned:h1", 40, map[string]any{"hash": "h1"}); err != nil {
		t.Fatalf("flag: %v", err)
	}
	if err := em.Record(ctx, u1, flags.FamilyAttestation, "risk_band", 25, nil); err != nil {
		t.Fatalf("flag: %v", err)
	}

	got, err := s.FlagsSince(ctx, now.Add(-time.Hour))
	if err != nil || len(got) != 2 {
		t.Fatalf("flags since = %d, %v; want 2", len(got), err)
	}

	caseID, err := s.OpenCase(ctx, u1, 65, []string{flags.FamilyDevice, flags.FamilyAttestation})
	if err != nil {
		t.Fatalf("open case: %v", err)
	}
	if err := s.AddCaseMember(ctx, caseID, u2, 40, []string{flags.FamilyDevice}); err != nil {
		t.Fatalf("add member: %v", err)
	}
	members, err := s.CaseMembers(ctx, caseID)
	if err != nil || len(members) != 2 {
		t.Fatalf("members = %v, %v; want 2", members, err)
	}

	waveID, err := s.OpenWave(ctx, now.Add(-time.Minute)) // already due
	if err != nil {
		t.Fatalf("open wave: %v", err)
	}
	if err := s.AttachCaseToWave(ctx, caseID); err != nil {
		t.Fatalf("attach: %v", err)
	}
	dueID, cases, err := s.DueWave(ctx, now)
	if err != nil || dueID != waveID || len(cases) != 1 {
		t.Fatalf("due wave = %s, %v, %v", dueID, cases, err)
	}
	// Scoped completion: only the processed case closes. A second
	// scheduled case rides the next wave instead of being dropped.
	case2, err := s.OpenCase(ctx, u2, 40, []string{flags.FamilyDevice})
	if err != nil {
		t.Fatalf("open case2: %v", err)
	}
	if err := s.AttachCaseToWave(ctx, case2); err != nil {
		t.Fatalf("attach case2: %v", err)
	}
	if err := s.CompleteWave(ctx, waveID, len(members), []string{caseID}); err != nil {
		t.Fatalf("complete: %v", err)
	}
	var st1, st2 string
	if err := s.pool.QueryRow(ctx,
		`SELECT status FROM enforcement_cases WHERE id = $1`, caseID).Scan(&st1); err != nil || st1 != "executed" {
		t.Fatalf("processed case = %q, %v; want executed", st1, err)
	}
	if err := s.pool.QueryRow(ctx,
		`SELECT status FROM enforcement_cases WHERE id = $1`, case2).Scan(&st2); err != nil || st2 != "scheduled" {
		t.Fatalf("unprocessed case = %q, %v; want scheduled", st2, err)
	}
	if err := s.LogEnforcement(ctx, &waveID, &u1, "suspended", map[string]any{"test": true}); err != nil {
		t.Fatalf("log: %v", err)
	}

	// Spare streaks count per membership: same case accumulates, and a
	// grant path elsewhere can read the streak to decide escalation.
	if n, err := s.BumpSpared(ctx, caseID, u2); err != nil || n != 1 {
		t.Fatalf("bump = %d, %v; want 1", n, err)
	}
	if n, err := s.BumpSpared(ctx, caseID, u2); err != nil || n != 2 {
		t.Fatalf("bump = %d, %v; want 2", n, err)
	}
	// Bumping a non-member misses rather than creating a streak: counts
	// belong to a case's life, never to strangers.
	if _, err := s.BumpSpared(ctx, caseID, newID()); err == nil {
		t.Fatal("bump for non-member should miss")
	}

	// Tail carry-over at scale: 600 members, only 500 processed. The
	// processed case closes; members beyond the visit set keep their
	// case scheduled for the next wave instead of dropping silently.
	bigCase, err := s.OpenCase(ctx, u1, 65, []string{flags.FamilyDevice, flags.FamilyAttestation})
	if err != nil {
		t.Fatalf("open big case: %v", err)
	}
	for i := 0; i < 600; i++ {
		m := seedUser(t, s)
		if err := s.AddCaseMember(ctx, bigCase, m, 65,
			[]string{flags.FamilyDevice, flags.FamilyAttestation}); err != nil {
			t.Fatalf("add big member: %v", err)
		}
	}
	if err := s.AttachCaseToWave(ctx, bigCase); err != nil {
		t.Fatalf("attach big: %v", err)
	}
	if err := s.CompleteWave(ctx, waveID, 500, []string{}); err != nil {
		t.Fatalf("complete empty-processed: %v", err)
	}
	var stBig string
	if err := s.pool.QueryRow(ctx,
		`SELECT status FROM enforcement_cases WHERE id = $1`, bigCase).Scan(&stBig); err != nil || stBig != "scheduled" {
		t.Fatalf("unprocessed 600-member case = %q, %v; want scheduled", stBig, err)
	}

	// The first wave is now executed, so a new wave may open; but while
	// one is open, a second must be refused.
	w2, err := s.OpenWave(ctx, now.Add(time.Hour))
	if err != nil {
		t.Fatalf("open second wave: %v", err)
	}
	if _, err = s.OpenWave(ctx, now.Add(2*time.Hour)); err == nil {
		t.Fatal("expected concurrent open wave to be refused")
	}
	_ = w2
}
