package training

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// A training store without a pepper would key subjects by a plain hash of a user
// id, which anyone who can guess the id space can reverse by brute force. It
// refuses to start instead.
func TestOpenRefusesWithoutAPepper(t *testing.T) {
	s, err := Open(context.Background(), scratchDSN(t), nil)
	if err == nil {
		s.Close()
		t.Fatal("the training store opened with no pepper")
	}
	if !strings.Contains(err.Error(), "pepper") {
		t.Fatalf("the error does not mention the pepper: %v", err)
	}
}

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), scratchDSN(t), []byte("test-pepper-not-a-secret"))
	if err != nil {
		t.Skipf("no training database: %v", err)
	}
	if err := s.Migrate(context.Background()); err != nil {
		s.Close()
		t.Skipf("training migrate unavailable: %v", err)
	}
	t.Cleanup(s.Close)
	_, _ = s.pool.Exec(context.Background(), `TRUNCATE training_feedback, training_consent_events, training_subjects`)
	return s
}

// The property the whole design exists for: the same person gets the same
// subject, a different person does not, and the subject is not a hash of the
// user id that could be reversed by enumeration.
func TestSubjectIsStableOpaqueAndDistinct(t *testing.T) {
	s := openTest(t)
	at := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)

	a := s.SubjectFor("user-a", at)
	again := s.SubjectFor("user-a", at)
	b := s.SubjectFor("user-b", at)

	if a.Value != again.Value {
		t.Fatal("the subject is not stable within a rotation window")
	}
	if a.Value == b.Value {
		t.Fatal("two different users share a subject")
	}
	// An HMAC, so the value must not contain the input or a hash of it.
	if strings.Contains(a.Value, "user-a") {
		t.Fatalf("the subject leaks the user id: %q", a.Value)
	}
	// Shaped as a prefixed 16-byte hex digest, and nothing else.
	if !strings.HasPrefix(a.Value, "t_") || len(a.Value) != 34 {
		t.Fatalf("unexpected subject shape: %q", a.Value)
	}
	if _, err := hex.DecodeString(strings.TrimPrefix(a.Value, "t_")); err != nil {
		t.Fatalf("subject is not hex: %q", a.Value)
	}
	// Rotating: a month boundary yields a different subject for the same user,
	// so a long-lived dataset cannot be re-joined across the rotation.
	next := s.SubjectFor("user-a", at.AddDate(0, 1, 0))
	if next.Value == a.Value {
		t.Fatal("the subject did not rotate")
	}
	if next.Rotation == a.Rotation {
		t.Fatal("the rotation label did not change")
	}
}

// A different pepper must yield a different subject, or the training database
// would be able to confirm a guess about an account by comparing subjects.
func TestSubjectDependsOnThePepper(t *testing.T) {
	at := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
	one, err := Open(context.Background(), scratchDSN(t), []byte("pepper-one"))
	if err != nil {
		t.Skip("no training database")
	}
	defer one.Close()
	two, err := Open(context.Background(), scratchDSN(t), []byte("pepper-two"))
	if err != nil {
		t.Skip("no training database")
	}
	defer two.Close()
	if one.SubjectFor("u", at).Value == two.SubjectFor("u", at).Value {
		t.Fatal("the subject does not depend on the pepper")
	}
}

func TestRecordsFeedbackAndReadsItBack(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	at := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)

	subject, err := s.RecordFeedback(ctx, "user-a", at, Feedback{
		Rating:       -1,
		Reasons:      []string{"off-character", "repetitive"},
		Note:         "she kept breaking character",
		TakenText:    "The second reply.",
		RejectedText: "The first reply.",
	})
	if err != nil {
		t.Fatal(err)
	}
	if subject.Value == "" {
		t.Fatal("no subject returned")
	}

	rows, err := s.FeedbackForSubject(ctx, subject.Value, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("read back %d rows, want 1", len(rows))
	}
	got := rows[0]
	if got.Rating != -1 || got.Note == "" || got.TakenText != "The second reply." {
		t.Fatalf("fields lost: %+v", got)
	}
	if len(got.Reasons) != 2 || got.Reasons[0] != "off-character" {
		t.Fatalf("reasons lost: %v", got.Reasons)
	}
	// The rejected side is what makes a preference pair possible; losing it
	// would reduce every row to a bare star rating.
	if got.RejectedText != "The first reply." {
		t.Fatalf("rejected text lost: %q", got.RejectedText)
	}
}

// Nothing written may carry the account id.
func TestNoWrittenRowCarriesTheAccountId(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	at := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
	const userID = "11111111-2222-3333-4444-555555555555"

	subject, err := s.RecordFeedback(ctx, userID, at, Feedback{
		Rating: 1, TakenText: "good", Note: "note",
	})
	if err != nil {
		t.Fatal(err)
	}
	var n int
	err = s.pool.QueryRow(ctx,
		`SELECT count(*) FROM training_feedback
		  WHERE subject::text LIKE '%' || $1 || '%'
		     OR note LIKE '%' || $1 || '%'
		     OR taken_text LIKE '%' || $1 || '%'`, userID).Scan(&n)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d rows mention the account id", n)
	}
	if strings.Contains(subject.Value, userID) {
		t.Fatalf("the subject contains the account id: %q", subject.Value)
	}
}

// Eligibility is a historical fact, so it is recorded per row rather than
// recomputed: a withdrawal must not retroactively change what a dataset claimed,
// and must not retroactively un-include it either.
func TestConsentEventsAreAppendOnlyAndReadable(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	day1 := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	day9 := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)

	if _, err := s.RecordConsentEvent(ctx, "user-a", day1, true, "2026-10-06", "GB", true, "free"); err != nil {
		t.Fatal(err)
	}
	subject, err := s.RecordConsentEvent(ctx, "user-a", day9, false, "", "GB", true, "free")
	if err != nil {
		t.Fatal(err)
	}

	consented, version, age, err := s.ConsentState(ctx, subject.Value)
	if err != nil {
		t.Fatal(err)
	}
	if consented {
		t.Fatal("the latest event should be a withdrawal")
	}
	if version != "" {
		t.Fatalf("a withdrawal carried a notice version: %q", version)
	}
	if !age {
		t.Fatal("age verification was lost")
	}

	// Both events remain; the earlier consent is still on the record.
	var count int
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM training_consent_events WHERE subject = $1`, subject.Value).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("kept %d consent events, want 2", count)
	}
}

func TestConsentStateForAnUnknownSubject(t *testing.T) {
	s := openTest(t)
	_, _, _, err := s.ConsentState(context.Background(), "t_nobody")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

// Deleting my data has to reach this store, and it is keyed by subject because
// the account database cannot be joined to this one.
func TestPurgeRemovesEverythingForASubject(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	at := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)

	subject, err := s.RecordFeedback(ctx, "user-a", at, Feedback{Rating: 1, TakenText: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordFeedback(ctx, "user-a", at, Feedback{Rating: -1, TakenText: "b"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordConsentEvent(ctx, "user-a", at, true, "2026-10-06", "GB", true, "free"); err != nil {
		t.Fatal(err)
	}
	// Someone else's rows must survive.
	other, err := s.RecordFeedback(ctx, "user-b", at, Feedback{Rating: 1, TakenText: "c"})
	if err != nil {
		t.Fatal(err)
	}

	removed, err := s.PurgeSubject(ctx, subject.Value)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 2 {
		t.Fatalf("purged %d feedback rows, want 2", removed)
	}
	rows, err := s.FeedbackForSubject(ctx, subject.Value, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("%d rows survived the purge", len(rows))
	}
	if _, _, _, err := s.ConsentState(ctx, subject.Value); !errors.Is(err, ErrNotFound) {
		t.Fatalf("consent events survived: %v", err)
	}
	if kept, err := s.FeedbackForSubject(ctx, other.Value, 10); err != nil || len(kept) != 1 {
		t.Fatalf("another subject's rows were destroyed: %d rows, %v", len(kept), err)
	}
}

// scratchDSN is the training database the tests run against. Separate from the
// account scratch database on purpose: a test that can reach both proves nothing
// about the isolation the production design depends on, and running against the
// same database would quietly make the "separate store" claim untestable.
func scratchDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("TRAINING_TEST_DSN")
	if dsn == "" {
		dsn = "postgres:///platform_training_test?host=/run/postgresql&user=postgres"
	}
	return dsn
}
