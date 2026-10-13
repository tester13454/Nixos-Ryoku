package profile

import (
	"testing"
	"time"
)

func TestExtractEmpty(t *testing.T) {
	f := Extract(nil)
	if f.Messages != 0 || AgeScore(f) != 0 {
		t.Fatal("empty sample must score zero")
	}
}

func TestExtractThinHistoryAbstains(t *testing.T) {
	now := time.Now().UTC()
	s := []Sample{
		{Body: "my teacher gave homework", At: now},
		{Body: "homeroom was boring", At: now},
	}
	f := Extract(s)
	if AgeScore(f) != 0 {
		t.Fatalf("thin history must abstain, got %d", AgeScore(f))
	}
}

func TestAgeScoreMinorPattern(t *testing.T) {
	now := time.Now().UTC()
	var s []Sample
	for i := 0; i < 12; i++ {
		// 2am UTC sessions, short messages, school markers.
		s = append(s, Sample{
			Body: "omg homeroom!! my teacher is the worst lol",
			At:   time.Date(2026, 1, 2+i/6, 2, 0, 0, 0, time.UTC),
		})
	}
	_ = now
	f := Extract(s)
	score := AgeScore(f)
	if score < AgeRestrictAt {
		t.Fatalf("minor pattern should clear restrict threshold, got %d (school=%v night=%v)",
			score, f.SchoolPer1k, f.NightRatio)
	}
}

func TestAgeScoreAdultRegisterCapped(t *testing.T) {
	now := time.Now().UTC()
	var s []Sample
	for i := 0; i < 12; i++ {
		s = append(s, Sample{
			Body: "ok!! sounds good lol see u soon",
			At:   now.Add(time.Duration(i) * time.Hour),
		})
	}
	f := Extract(s)
	if score := AgeScore(f); score >= AgeRestrictAt {
		t.Fatalf("compressed register alone must not restrict, got %d", score)
	}
}

func TestAgeScoreRoleplayProseNotCounted(t *testing.T) {
	// Long literate messages with zero markers score low even at volume.
	now := time.Now().UTC()
	var s []Sample
	for i := 0; i < 15; i++ {
		s = append(s, Sample{
			Body: "The ambassador surveyed the harbor with considerable apprehension, wondering whether the tide would turn before dawn.",
			At:   now.Add(time.Duration(i) * time.Hour),
		})
	}
	f := Extract(s)
	if score := AgeScore(f); score >= AgeReleaseBelow {
		t.Fatalf("literate adult register must score low, got %d", score)
	}
}

func TestMachineCadence(t *testing.T) {
	now := time.Now().UTC()
	var s []Sample
	for i := 0; i < 25; i++ {
		s = append(s, Sample{Body: "msg number " + string(rune('a'+i%26)), At: now.Add(time.Duration(i) * 5 * time.Second)})
	}
	f := Extract(s)
	if !MachineCadence(f) {
		t.Fatal("5s gaps over 25 turns should read as machine cadence")
	}
}

func TestCopyPaste(t *testing.T) {
	now := time.Now().UTC()
	var s []Sample
	for i := 0; i < 10; i++ {
		s = append(s, Sample{Body: "claim daily reward now", At: now.Add(time.Duration(i) * time.Minute)})
	}
	f := Extract(s)
	if !CopyPaste(f) {
		t.Fatal("identical repeats should read as copy-paste")
	}
}

func TestCosine(t *testing.T) {
	a := []float32{1, 0, 0}
	b := []float32{1, 0, 0}
	if Cosine(a, b) != 1 {
		t.Fatal("identical vectors must cosine to 1")
	}
	if Cosine(a, []float32{0, 1, 0}) != 0 {
		t.Fatal("orthogonal vectors must cosine to 0")
	}
	if Cosine(nil, b) != 0 || Cosine(a, []float32{1}) != 0 {
		t.Fatal("degenerate input must cosine to 0")
	}
}

func TestAgeScoreExplicitChatClaimHoldsImmediately(t *testing.T) {
	// Rung0 v2 hard boundary: an explicit first-person under-18
	// self-admission in chat holds alone, even on a thin history
	// (decision A). RP-as-minor is prohibited conduct.
	now := time.Now().UTC()
	s := []Sample{
		{Body: "hello im 10 years old", At: now},
		{Body: "hi", At: now},
	}
	f := Extract(s)
	if f.ExplicitClaims != 1 {
		t.Fatalf("explicit claim must count: %+v", f)
	}
	if score := AgeScore(f); score < AgeRestrictAt {
		t.Fatalf("explicit claim must hold alone, got %d", score)
	}
	if kinds := AgeKinds(f); kinds[0] != "explicit_claim" {
		t.Fatalf("explicit_claim kind missing: %v", kinds)
	}
}

func TestExtractExplicitClaimsVariants(t *testing.T) {
	now := time.Now().UTC()
	for _, body := range []string{
		"i'm 12 btw", "im a minor btw", "just turned 15!!",
		"born in 2011 here", "im a kid dont ban me lol",
		"i turn 16 in may", "im under 18",
	} {
		f := Extract([]Sample{{Body: body, At: now}})
		if f.ExplicitClaims != 1 {
			t.Fatalf("%q must count as explicit claim, got %d", body, f.ExplicitClaims)
		}
	}
	// Negative: third-person / past / adult claims must NOT match.
	for _, body := range []string{
		"my daughter is 10", "when i was 12 we had dialup",
		"i'm 25 not 15", "my nephew is 12, i'm 31",
		"she's 10 years old", "im 25 years old",
	} {
		f := Extract([]Sample{{Body: body, At: now}})
		if f.ExplicitClaims != 0 {
			t.Fatalf("%q must NOT match: %d", body, f.ExplicitClaims)
		}
	}
}
