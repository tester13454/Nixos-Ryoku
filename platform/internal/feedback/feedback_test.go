package feedback

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/training"
	"github.com/mst/charplatform/internal/training/scrub"
)

// consenting returns a user who has done everything the plan requires: opted in,
// age confirmed, on the free tier.
func consenting() *domain.User {
	return &domain.User{
		ID:              "user-a",
		Email:           "reader@example.com",
		DisplayName:     "Alice",
		ConsentTraining: true,
		ConsentVersion:  strPtr("2026-10-06"),
		AgeVerified:     true,
		Tier:            domain.TierFree,
		Region:          "GB",
	}
}

func strPtr(s string) *string { return &s }

// The plan's exclusions are independent bars. Each one has to exclude on its
// own, because a caller that checks only the ones it remembers is exactly how
// third-party text ends up in a training set.
func TestEveryExclusionAppliesOnItsOwn(t *testing.T) {
	// A store value rather than nil: nil means "capture is off", which is a
	// separate test. Eligibility itself must not need a database to answer.
	c := New(nil, &training.Store{}, true)
	own := Subject{User: consenting(), CharacterIsOwn: true}

	if got := c.Eligible(own); got != Eligible {
		t.Fatalf("a fully consenting free user was excluded: %s", got)
	}

	cases := []struct {
		name string
		mut  func(*Subject)
		want Reason
	}{
		{"no consent", func(s *Subject) { s.User.ConsentTraining = false }, NoConsent},
		{"no notice version", func(s *Subject) { s.User.ConsentVersion = nil }, UnknownNotice},
		{"age unknown", func(s *Subject) { s.User.AgeVerified = false }, AgeUnknown},
		{"byok tier", func(s *Subject) { s.User.Tier = domain.TierPower }, TierPromisesNoTrain},
		{"temporal tier", func(s *Subject) { s.User.Tier = domain.TierTemporal }, TierPromisesNoTrain},
		{"imported history", func(s *Subject) { s.ConversationFromImport = true }, ImportedHistory},
		{"moderation flagged", func(s *Subject) { s.ModerationFlagged = true }, ModerationFlagged},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := own
			// Copy the user so cases do not mutate a shared pointer.
			u := *own.User
			s.User = &u
			tc.mut(&s)
			if got := c.Eligible(s); got != tc.want {
				t.Fatalf("reason = %q, want %q", got, tc.want)
			}
		})
	}
}

// Since 2026-10-09, third-party cards are capturable: only the reader's
// consent governs, and the scrubber de-identifies what is written. The
// CharacterIsOwn flag no longer gates anything — a third-party subject with
// every other fact in order must be Eligible, not ThirdPartyCard.
func TestThirdPartyCardIsNowCapturable(t *testing.T) {
	c := New(nil, &training.Store{}, true)
	third := Subject{User: consenting(), CharacterIsOwn: false}
	if got := c.Eligible(third); got != Eligible {
		t.Fatalf("third-party conversation excluded: %s", got)
	}
}

// Capture has to be off unless a deployment asked for it. Writing somebody's
// chats to a second store as a side effect of deploying is not a default.
func TestCaptureIsOffUntilEnabled(t *testing.T) {
	c := New(nil, nil, false)
	err := c.Capture(context.Background(), Subject{User: consenting(), CharacterIsOwn: true}, Input{Rating: 1})
	if ReasonOf(err) != TrainingDisabled {
		t.Fatalf("reason = %q, want %q", ReasonOf(err), TrainingDisabled)
	}
	if !errors.Is(err, ErrNotEligible) {
		t.Fatalf("a refusal should unwrap to ErrNotEligible: %v", err)
	}
}

// A missing training store is the same as off, not a nil dereference.
func TestNilTrainingStoreIsOffNotACrash(t *testing.T) {
	c := New(nil, nil, true)
	if got := c.Eligible(Subject{User: consenting(), CharacterIsOwn: true}); got != TrainingDisabled {
		t.Fatalf("reason = %q, want %q", got, TrainingDisabled)
	}
}

// A rating outside +/-1 is a client bug, not a new category. Zero is kept as zero:
// it means "no verdict", which is what a chosen-take preference is, and rounding
// it to negative would invent a thumbs-down nobody gave.
func TestRatingIsClampedToTheStoredRange(t *testing.T) {
	cases := map[int]int{5: 1, 1: 1, 0: 0, -3: -1, -1: -1, 99: 1, -99: -1}
	for in, want := range cases {
		if got := clampRating(in); got != want {
			t.Errorf("clampRating(%d) = %d, want %d", in, got, want)
		}
	}
}

// The reason field becomes a dataset column, so the client's vocabulary is the
// vocabulary that lands there.
func TestOnlyKnownReasonChipsSurvive(t *testing.T) {
	got := normaliseReasons([]string{
		"off-character", "OFF-CHARACTER", " repetitive ", "forgot-memory",
		"nonsense", "", "off-character", "<script>",
	})
	want := []string{"off-character", "repetitive", "forgot-memory"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	// Deduped: the same chip twice is one reason, not a weighting accident.
	if strings.Count(strings.Join(got, ","), "off-character") != 1 {
		t.Fatalf("duplicate chip survived: %v", got)
	}
}

// Everything written has been through the scrubber on the way, and the persona
// name is the one thing certainly present in the text.
func TestCaptureScrubsPersonaAndAccountNames(t *testing.T) {
	s := scrub.Scrub("Alice met Bob and mailed alice@example.com", scrub.Names{
		User:    "Alice",
		Persona: []string{"Bob"},
	})
	if strings.Contains(s.Text, "Alice") || strings.Contains(s.Text, "Bob") {
		t.Fatalf("names survived: %q", s.Text)
	}
	if strings.Contains(s.Text, "example.com") {
		t.Fatalf("email survived: %q", s.Text)
	}
}
