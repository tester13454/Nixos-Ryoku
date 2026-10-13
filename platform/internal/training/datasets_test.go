package training

import (
	"context"
	"testing"
	"time"
)

// seedBuildUser records consent then feedback for one synthetic user.
// consentAt controls the snapshot time so tests can place consent
// before or after the feedback row.
func seedBuildUser(t *testing.T, s *Store, userID string, consented, ageVerified bool, consentAt, fbAt time.Time, taken, rejected string) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.RecordConsentEvent(ctx, userID, consentAt, consented, "2026.8", "US", ageVerified, "free"); err != nil {
		t.Fatalf("consent: %v", err)
	}
	if _, err := s.RecordFeedback(ctx, userID, fbAt, Feedback{
		Rating: 1, TakenText: taken, RejectedText: rejected,
	}); err != nil {
		t.Fatalf("feedback: %v", err)
	}
}

func TestBuildDatasetStages(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	good := "The ambassador surveyed the harbor with quiet attention while the tide turned below the cliffs"

	// 1. Eligible survivor (x2 identical => one deduped).
	seedBuildUser(t, s, "keep-a", true, true, now.Add(-time.Hour), now, good, "")
	seedBuildUser(t, s, "keep-b", true, true, now.Add(-time.Hour), now, good, "")
	// 2. German survivor (lang split recorded).
	seedBuildUser(t, s, "keep-de", true, true, now.Add(-time.Hour), now,
		"der die das und ist nicht eine einer mit sich auch auf sind oder aber wenn dann", "")
	// 3. Never consented.
	seedBuildUser(t, s, "noconsent", false, true, now.Add(-time.Hour), now, good, "")
	// 4. Consent AFTER the row (must not count: schema forbids
	// looking eligible afterwards). Seeded in true order — feedback
	// first, consent event second — because rows are stamped at
	// insertion time.
	if _, err := s.RecordFeedback(context.Background(), "lateconsent", now, Feedback{
		Rating: 1, TakenText: good,
	}); err != nil {
		t.Fatalf("feedback: %v", err)
	}
	if _, err := s.RecordConsentEvent(context.Background(), "lateconsent", now, true, "2026.8", "US", true, "free"); err != nil {
		t.Fatalf("consent: %v", err)
	}
	// 5. Too short.
	seedBuildUser(t, s, "short", true, true, now.Add(-time.Hour), now, "fine", "")
	// 6. Residual PII.
	seedBuildUser(t, s, "pii", true, true, now.Add(-time.Hour), now,
		"Contact me at jane.doe@example.com please, I insist on writing at length here", "")
	// 7. Minor-sexual co-occurrence.
	seedBuildUser(t, s, "bad", true, true, now.Add(-time.Hour), now,
		"the 12 year old in an explicit scene described at length here yes indeed", "")

	res, err := BuildDataset(ctx, s, nil, RunConfig{})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	// 8 rows read; 6 eligible (keep-a, keep-b, keep-de, short, pii,
	// bad — noconsent + lateconsent excluded at eligibility);
	// short/pii/bad excluded at moderation; one duplicate collapsed
	// at dedupe.
	if res.NRead != 8 {
		t.Fatalf("read: want 8, got %+v", res)
	}
	if res.NEligible != 6 {
		t.Fatalf("eligible: want 6, got %+v", res)
	}
	if res.NModerated != 3 {
		t.Fatalf("moderated: want 3, got %+v", res)
	}
	if res.NDeduped != 1 {
		t.Fatalf("deduped: want 1, got %+v", res)
	}
	if res.NFinal != 2 {
		t.Fatalf("final: want 2, got %+v", res)
	}
	if res.LineageHash == "" {
		t.Fatal("lineage hash must be sealed")
	}
	if res.Langs["en"] != 1 || res.Langs["de"] != 1 {
		t.Fatalf("lang split wrong: %+v", res.Langs)
	}
	// Second build over the same window finds nothing new (window
	// advances past the sealed rows).
	res2, err := BuildDataset(ctx, s, nil, RunConfig{Window: 24 * time.Hour})
	if err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if res2.NFinal != 0 {
		t.Fatalf("rebuild must be empty, got %+v", res2)
	}
}

func TestBuildDatasetPurgeCoversRows(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	seedBuildUser(t, s, "purge-me", true, true, now.Add(-time.Hour), now,
		"The harbor master kept a careful log of every arriving vessel that season", "")
	res, err := BuildDataset(ctx, s, nil, RunConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if res.NFinal != 1 {
		t.Fatalf("want 1 final, got %+v", res)
	}
	subj := s.SubjectFor("purge-me", now)
	if _, err := s.PurgeSubject(ctx, subj.Value); err != nil {
		t.Fatalf("purge: %v", err)
	}
	var n int
	if err := s.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM dataset_rows WHERE subject = $1`, subj.Value).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("erasure must reach dataset rows, not just feedback")
	}
}

func TestConsentStateAtHonorsTime(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	base := time.Now().UTC().Truncate(time.Second)
	// Consent then withdrawal, with explicit row timestamps (the
	// helper stamps insertion time, which cannot stage history): a
	// row captured between them is eligible; after, it is not.
	subj := s.SubjectFor("flip", base)
	for _, ev := range []struct {
		at time.Time
		on bool
	}{
		{base.Add(-3 * time.Hour), true},
		{base.Add(-time.Hour), false},
	} {
		if _, err := s.pool.Exec(ctx, `
INSERT INTO training_subjects (subject, rotation) VALUES ($1,$2)
ON CONFLICT (subject) DO NOTHING`, subj.Value, subj.Rotation); err != nil {
			t.Fatal(err)
		}
		if _, err := s.pool.Exec(ctx, `
INSERT INTO training_consent_events
  (id, subject, consented, version, region, age_verified, tier, created_at)
VALUES (gen_random_uuid(), $1,$2,'2026.8','US',true,'free',$3)`,
			subj.Value, ev.on, ev.at); err != nil {
			t.Fatal(err)
		}
	}
	c, _, _, err := s.ConsentStateAt(ctx, subj.Value, base.Add(-2*time.Hour))
	if err != nil || !c {
		t.Fatalf("mid-window row must be eligible: %v %v", c, err)
	}
	c2, _, _, err := s.ConsentStateAt(ctx, subj.Value, base)
	if err != nil || c2 {
		t.Fatalf("post-withdrawal row must not be eligible: %v %v", c2, err)
	}
}
