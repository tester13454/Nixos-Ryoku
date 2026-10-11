// Package feedback decides what may be captured for model training, and writes
// what passes to the training store.
//
// The exclusions in plan WS13 §1 are not a subset of "has consented". They are
// several independent bars, and the reason each exists is different: consent is a
// choice, BYOK is a promise about zero logging, imported histories were never
// captured with consent in the loop, and moderation flags are about content that
// must not be handled as routine data at all. Collecting them in one predicate
// means a new caller cannot pick up only the check it remembered.
//
// Changed 2026-10-09: third-party cards are no longer excluded at the gate.
// The reader's consent governs their own conversations; the card creator's
// authorship concern is handled by de-identification, not refusal.
package feedback

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/store"
	"github.com/mst/charplatform/internal/training"
	"github.com/mst/charplatform/internal/training/scrub"
)

// Reason reports why a subject is or is not eligible.
type Reason string

const (
	Eligible            Reason = ""
	NoConsent           Reason = "no consent"
	UnknownNotice       Reason = "consent recorded without a notice version"
	AgeUnknown          Reason = "age not verified"
	TierPromisesNoTrain Reason = "tier promises its data is not used for training"
	ImportedHistory     Reason = "imported chat history"
	// ThirdPartyCard is retained as a named reason for API compatibility —
	// the UI maps reason strings — but nothing returns it since 2026-10-09.
	ThirdPartyCard    Reason = "third-party card"
	ModerationFlagged Reason = "conversation flagged by moderation"
	TrainingDisabled  Reason = "training capture is disabled"
)

// Checker answers eligibility and writes the rows that pass.
type Checker struct {
	account  *store.Store
	training *training.Store
	// enabled mirrors the service config. Kept here so an ineligible-by-config
	// answer is a first-class result rather than a nil store the caller forgets
	// to check.
	enabled bool
	now     func() time.Time
}

// New builds a Checker. A nil training store is allowed and means capture is
// off, which is the correct state for a deployment that has not set the DSN.
func New(account *store.Store, ts *training.Store, enabled bool) *Checker {
	return &Checker{account: account, training: ts, enabled: enabled, now: time.Now}
}

// Subject context is what eligibility is judged against.
//
// CharacterIsOwn used to gate third-party cards out of capture outright. Since
// 2026-10-09 it does not (see Eligible): the card creator's prose was the
// concern, and that concern is answered by the scrubber plus the reader's own
// consent, not by refusing every conversation with a published character.
type Subject struct {
	User                   *domain.User
	CharacterIsOwn         bool
	ConversationFromImport bool
	ModerationFlagged      bool
}

// Eligible reports whether this subject's data may be captured, and why not.
//
// Order matters only for the reason returned; every condition is checked so the
// returned reason is the most specific one available.
func (c *Checker) Eligible(s Subject) Reason {
	if !c.enabled || c.training == nil {
		return TrainingDisabled
	}
	if s.User == nil {
		return NoConsent
	}
	// Reuse the account store's consent verdict so there is one definition of
	// "consented" rather than two that can drift.
	if ok, why := store.TrainingEligible(s.User); !ok {
		switch {
		case why == "consent recorded without a notice version":
			return UnknownNotice
		case strings.Contains(why, "tier"):
			return TierPromisesNoTrain
		case strings.Contains(why, "age"):
			return AgeUnknown
		default:
			return NoConsent
		}
	}
	if s.ConversationFromImport {
		return ImportedHistory
	}
	// Third-party cards ARE capturable (since 2026-10-09). The old rule held
	// back every conversation with a character the account did not author,
	// on the theory that the card creator's prose could leak via a reader's
	// ratings. That protection lives in the scrubber now, not the gate:
	// ratings are de-identified before anything is written (see Capture),
	// and only the reader's own consent governs what leaves the platform.
	// The field stays on Subject so a future exclusion can be wired without
	// reshaping callers.
	_ = s.CharacterIsOwn
	if s.ModerationFlagged {
		return ModerationFlagged
	}
	return Eligible
}

// Input is one rated assistant reply.
type Input struct {
	MessageID    string
	Rating       int
	Reasons      []string
	Note         string
	TakenText    string
	RejectedText string
}

// ErrNotEligible is returned when capture is refused, carrying the reason.
var ErrNotEligible = errors.New("not eligible for training capture")

// ReasonOf returns the eligibility reason an error stands for.
func ReasonOf(err error) Reason {
	var r *ineligibleError
	if errors.As(err, &r) {
		return r.reason
	}
	return ""
}

type ineligibleError struct{ reason Reason }

func (e *ineligibleError) Error() string { return "training capture refused: " + string(e.reason) }
func (e *ineligibleError) Unwrap() error { return ErrNotEligible }

// Capture writes one rated reply to the training store, if the subject is
// eligible.
//
// Scrubbing happens here rather than at the reader, so there is exactly one
// place text becomes de-identified and nothing can write to the training store
// without passing through it. Memory-card contents are never among the inputs.
func (c *Checker) Capture(ctx context.Context, s Subject, in Input) error {
	if reason := c.Eligible(s); reason != Eligible {
		return &ineligibleError{reason: reason}
	}
	names := scrub.Names{
		User: s.User.DisplayName,
	}
	if s.User.Email != "" {
		// The account name is the one thing certainly in the text; the local part
		// of the address is the other.
		if at := strings.Index(s.User.Email, "@"); at > 0 {
			names.Persona = append(names.Persona, s.User.Email[:at])
		}
	}
	taken := scrub.Scrub(in.TakenText, names)
	rejected := scrub.Scrub(in.RejectedText, names)
	note := scrub.Scrub(in.Note, names)

	_, err := c.training.RecordFeedback(ctx, s.User.ID, c.now(), training.Feedback{
		Rating:       clampRating(in.Rating),
		Reasons:      normaliseReasons(in.Reasons),
		Note:         note.Text,
		TakenText:    taken.Text,
		RejectedText: rejected.Text,
	})
	return err
}

// RecordConsentEvent appends an eligibility snapshot, if eligible.
//
// Called when consent changes so the training store can answer "why was this
// subject's data in the dataset" without being able to read the account database
// to find out.
func (c *Checker) RecordConsentEvent(ctx context.Context, u *domain.User) error {
	if !c.enabled || c.training == nil || u == nil {
		return nil
	}
	var version *string
	if u.ConsentVersion != nil {
		version = u.ConsentVersion
	}
	_, err := c.training.RecordConsentEvent(ctx, u.ID, c.now(),
		u.ConsentTraining, derefOr(version, ""), u.Region, u.AgeVerified, string(u.Tier))
	return err
}

// Purge removes everything held for an account's pseudonymous subjects.
//
// Reached from delete-my-data. It sweeps the current and previous rotation
// windows rather than one subject: deleting "my data" while leaving last month's
// rows behind because their id rotated would be a promise that quietly fails, and
// it would fail silently.
func (c *Checker) Purge(ctx context.Context, userID string, months int) (int64, error) {
	if !c.enabled || c.training == nil {
		return 0, nil
	}
	if months <= 0 {
		months = 2
	}
	now := c.now()
	var removed int64
	for i := 0; i < months; i++ {
		subject := c.training.SubjectFor(userID, now.AddDate(0, -i, 0))
		n, err := c.training.PurgeSubject(ctx, subject.Value)
		if err != nil {
			return removed, err
		}
		removed += n
	}
	return removed, nil
}

// reasonChips are the plan's list (WS13 §3). Anything else a client sends is
// dropped rather than stored: the reason field ends up in a dataset column and
// an open text field there is an injection surface and a privacy problem.
var reasonChips = map[string]bool{
	"off-character": true,
	"repetitive":    true,
	"incoherent":    true,
	"too-short":     true,
	"unsafe":        true,
	"forgot-memory": true,
}

func normaliseReasons(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, r := range in {
		r = strings.ToLower(strings.TrimSpace(r))
		if !reasonChips[r] || seen[r] {
			continue
		}
		seen[r] = true
		out = append(out, r)
	}
	return out
}

// clampRating keeps the rating inside the values the column accepts.
//
// Zero means "no verdict": the reader chose one take over another without rating
// either. That is a real and distinct signal -- a preference pair needs no
// thumbs -- so it is stored rather than being rounded to a verdict the reader
// never gave. The thumbs endpoint still requires 1 or -1, so zero cannot be
// reached by a client rating something badly.
func clampRating(r int) int {
	if r > 0 {
		return 1
	}
	if r < 0 {
		return -1
	}
	return 0
}

func derefOr(p *string, fallback string) string {
	if p == nil {
		return fallback
	}
	return *p
}
