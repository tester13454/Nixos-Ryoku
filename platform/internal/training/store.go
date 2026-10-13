package training

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound is returned when a lookup matches no row.
var ErrNotFound = errors.New("not found")

// Store is the training-data store (plan WS13 §4).
//
// It is a separate pool against a separate database, and that separation is the
// point rather than tidiness. The account database holds identities; this one
// holds text destined for a training set. Keeping them in one database with a
// pseudonymous id column means any query that can read a training row can also
// reach the join that turns it back into a person, and "we don't join them" then
// depends on nobody ever writing that query.
//
// Nothing here references an account id. The only cross-database relationship is
// the pseudonymous subject, which is an HMAC under a rotating key and cannot be
// reversed without it.
type Store struct {
	pool *pgxpool.Pool
	// pepper is the key for the subject HMAC. Rotating it makes previously
	// written rows unlinkable from each other across the rotation, which is the
	// behaviour the retention story depends on.
	pepper []byte
}

// Open connects to the training database and verifies reachability.
func Open(ctx context.Context, url string, pepper []byte) (*Store, error) {
	// Checked before connecting, so a missing pepper fails as configuration
	// rather than as a connection error that hides the real problem.
	if len(pepper) == 0 {
		return nil, errors.New("training store: a subject pepper is required")
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse training db url: %w", err)
	}
	cfg.MaxConnLifetime = 30 * 60 * 1e9
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect training db: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping training db: %w", err)
	}
	// Refusing to start is better than writing rows keyed by a predictable value.
	// Without the pepper, a subject id is a hash of a user id, which is
	// reversible by anyone who can enumerate the id space.
	return &Store{pool: pool, pepper: pepper}, nil
}

func (s *Store) Close() { s.pool.Close() }

// Schema is the training store's own DDL.
//
// Applied by the same migration runner as the account database but against this
// pool, so there is one place migrations are listed. There are no foreign keys
// here and none may be added: a foreign key to the account database is the exact
// join key WS13 forbids, and a foreign key to anything else in *this* database
// would tie a training row to operational state.
const Schema = `
CREATE TABLE IF NOT EXISTS training_feedback (
    id            UUID PRIMARY KEY,
    subject       TEXT NOT NULL,
    rating        SMALLINT NOT NULL,
    reasons       TEXT[] NOT NULL DEFAULT '{}',
    note          TEXT,
    taken_text    TEXT NOT NULL,
    rejected_text TEXT,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS training_feedback_subject ON training_feedback (subject);
CREATE INDEX IF NOT EXISTS training_feedback_created ON training_feedback (created_at);

-- Eligibility is recorded per row rather than inferred at read time.
--
-- Consent can be withdrawn, and a dataset built today must reflect the state of
-- the world when it was built. Re-deriving eligibility at read time would let a
-- withdrawal silently un-include rows that a dataset already claimed, and let a
-- row written before consent existed look eligible afterwards.
CREATE TABLE IF NOT EXISTS training_consent_events (
    id          UUID PRIMARY KEY,
    subject     TEXT NOT NULL,
    consented   BOOLEAN NOT NULL,
    version     TEXT,
    region      TEXT,
    age_verified BOOLEAN NOT NULL DEFAULT false,
    tier        TEXT,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS training_consent_subject ON training_consent_events (subject, created_at DESC);

-- The rotating pseudonymous id. One row per rotation window per subject; the
-- window is what stops a long-lived dataset from re-joining across time.
CREATE TABLE IF NOT EXISTS training_subjects (
    subject     TEXT PRIMARY KEY,
    rotation    TEXT NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Dataset builds (WS13 governance): versioned, reproducible snapshots
-- over training_feedback. A run records its filter versions, per-stage
-- counts, and a lineage hash, so any row can be traced to the exact
-- rules that admitted it. Rows reference subjects only -- never
-- accounts -- like everything else in this database.
CREATE TABLE IF NOT EXISTS dataset_runs (
    id                 UUID PRIMARY KEY,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    window_start       TIMESTAMPTZ NOT NULL,
    window_end         TIMESTAMPTZ NOT NULL,
    scrub_version      TEXT NOT NULL,
    moderation_version TEXT NOT NULL,
    langid_version     TEXT NOT NULL,
    min_len            INT NOT NULL,
    max_len            INT NOT NULL,
    n_read             INT NOT NULL DEFAULT 0,
    n_eligible         INT NOT NULL DEFAULT 0,
    n_moderated        INT NOT NULL DEFAULT 0,
    n_deduped          INT NOT NULL DEFAULT 0,
    n_final            INT NOT NULL DEFAULT 0,
    lineage_hash       TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS dataset_rows (
    run_id       UUID NOT NULL REFERENCES dataset_runs(id) ON DELETE CASCADE,
    subject      TEXT NOT NULL,
    rating       SMALLINT NOT NULL,
    reasons      TEXT[] NOT NULL DEFAULT '{}',
    taken_text   TEXT NOT NULL,
    rejected_text TEXT,
    lang         TEXT NOT NULL DEFAULT 'unknown',
    lang_conf    DOUBLE PRECISION NOT NULL DEFAULT 0,
    text_hash    TEXT NOT NULL,
    near_dup_of  TEXT,
    moderation   TEXT NOT NULL DEFAULT 'pass',
    mod_reasons  TEXT[] NOT NULL DEFAULT '{}',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (run_id, text_hash)
);

CREATE INDEX IF NOT EXISTS dataset_rows_run ON dataset_rows (run_id);
`

// Migrate applies the training schema. Safe to call repeatedly.
func (s *Store) Migrate(ctx context.Context) error {
	if _, err := s.pool.Exec(ctx, Schema); err != nil {
		return fmt.Errorf("training migrate: %w", err)
	}
	return nil
}

// Subject is a rotating pseudonymous identifier for one person.
//
// It is an HMAC, not a bare hash, and that distinction is the whole design. A
// plain hash of a user id can be reversed by hashing candidate ids until one
// matches, because user ids are known ids; an HMAC under a key the training
// database does not hold cannot be attacked that way at all.
type Subject struct {
	Value    string
	Rotation string
}

// rotationWindow is how long one pseudonymous id is reused.
//
// Thirty days matches the retention ceiling for raw consented logs. Reusing an
// id for longer than the data it labels is pointless -- the data is gone -- and
// shorter than the training cycle would break the joins a dataset build needs
// within one window.
const rotationWindow = 30 * 24 * time.Hour

// SubjectFor derives the current pseudonymous id for a user id and instant.
//
// Rotation is by calendar month rather than by first-seen, so the value can be
// derived from (user, time) without reading state. That matters because the
// account database cannot be joined to this one: reading a "current subject" row
// here would require a lookup keyed by the real user id.
func (s *Store) SubjectFor(userID string, at time.Time) Subject {
	rotation := at.UTC().Format("2006-01")
	mac := hmac.New(sha256.New, s.pepper)
	mac.Write([]byte(rotation))
	mac.Write([]byte{0})
	mac.Write([]byte(userID))
	// Truncated to 16 bytes: long enough that a collision is not a practical
	// concern, short enough that the id is not a lookup handle.
	sum := mac.Sum(nil)[:16]
	return Subject{
		Value:    "t_" + hex.EncodeToString(sum),
		Rotation: rotation,
	}
}

// RecordConsentEvent appends an eligibility snapshot.
//
// Append-only on purpose: this is the record that explains why a given subject's
// rows were or were not eligible for a dataset, and an overwritten version of
// that record cannot answer the question after the fact.
func (s *Store) RecordConsentEvent(ctx context.Context, userID string, at time.Time, consented bool, version, region string, ageVerified bool, tier string) (Subject, error) {
	subject := s.SubjectFor(userID, at)
	var versionArg any
	if strings.TrimSpace(version) != "" {
		versionArg = version
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO training_subjects (subject, rotation) VALUES ($1,$2)
		 ON CONFLICT (subject) DO NOTHING`, subject.Value, subject.Rotation)
	if err != nil {
		return subject, fmt.Errorf("training subject: %w", err)
	}
	_, err = s.pool.Exec(ctx,
		`INSERT INTO training_consent_events
		   (id, subject, consented, version, region, age_verified, tier)
		 VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		newUUID(), subject.Value, consented, versionArg, region, ageVerified, tier)
	if err != nil {
		return subject, fmt.Errorf("training consent event: %w", err)
	}
	return subject, nil
}

// Feedback is one rated assistant reply, de-identified.
type Feedback struct {
	Subject      string
	Rating       int
	Reasons      []string
	Note         string
	TakenText    string
	RejectedText string
}

// RecordFeedback writes one rated reply.
//
// `taken` is the reply the reader kept and `rejected` the takes they swapped
// away from. Both are stored because a preference pair needs the rejected side:
// the rating alone says "good" without saying "better than what".
func (s *Store) RecordFeedback(ctx context.Context, userID string, at time.Time, f Feedback) (Subject, error) {
	subject := s.SubjectFor(userID, at)
	_, err := s.pool.Exec(ctx,
		`INSERT INTO training_subjects (subject, rotation) VALUES ($1,$2)
		 ON CONFLICT (subject) DO NOTHING`, subject.Value, subject.Rotation)
	if err != nil {
		return subject, fmt.Errorf("training subject: %w", err)
	}
	var note, rejected any
	if strings.TrimSpace(f.Note) != "" {
		note = f.Note
	}
	if strings.TrimSpace(f.RejectedText) != "" {
		rejected = f.RejectedText
	}
	reasons := f.Reasons
	if reasons == nil {
		reasons = []string{}
	}
	_, err = s.pool.Exec(ctx,
		`INSERT INTO training_feedback
		   (id, subject, rating, reasons, note, taken_text, rejected_text)
		 VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		newUUID(), subject.Value, f.Rating, reasons, note, f.TakenText, rejected)
	if err != nil {
		return subject, fmt.Errorf("training feedback: %w", err)
	}
	return subject, nil
}

// FeedbackForSubject reads a subject's rows, oldest first. Used by dataset
// builds and by the governance tooling.
func (s *Store) FeedbackForSubject(ctx context.Context, subject string, limit int) ([]Feedback, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := s.pool.Query(ctx,
		`SELECT subject, rating, reasons, note, taken_text, rejected_text
		   FROM training_feedback WHERE subject = $1 ORDER BY created_at LIMIT $2`,
		subject, limit)
	if err != nil {
		return nil, fmt.Errorf("training feedback read: %w", err)
	}
	defer rows.Close()
	out := []Feedback{}
	for rows.Next() {
		var f Feedback
		var note, rejected *string
		if err := rows.Scan(&f.Subject, &f.Rating, &f.Reasons, &note, &f.TakenText, &rejected); err != nil {
			return nil, fmt.Errorf("training feedback scan: %w", err)
		}
		if note != nil {
			f.Note = *note
		}
		if rejected != nil {
			f.RejectedText = *rejected
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// ConsentState returns the latest eligibility snapshot for a subject.
func (s *Store) ConsentState(ctx context.Context, subject string) (consented bool, version string, ageVerified bool, err error) {
	err = s.pool.QueryRow(ctx,
		`SELECT consented, coalesce(version,''), age_verified
		   FROM training_consent_events WHERE subject = $1
		  ORDER BY created_at DESC LIMIT 1`, subject).
		Scan(&consented, &version, &ageVerified)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, "", false, ErrNotFound
	}
	if err != nil {
		return false, "", false, fmt.Errorf("training consent read: %w", err)
	}
	return consented, version, ageVerified, nil
}

// PurgeSubject removes everything held for a pseudonymous id.
//
// The delete-my-data path. It is keyed by subject rather than user because the
// account database cannot be joined to this one -- so the account side computes
// the subject from the user id and the same pepper, and hands it over.
func (s *Store) PurgeSubject(ctx context.Context, subject string) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM training_feedback WHERE subject = $1`, subject)
	if err != nil {
		return 0, fmt.Errorf("purge training feedback: %w", err)
	}
	removed := tag.RowsAffected()
	if _, err := s.pool.Exec(ctx, `DELETE FROM training_consent_events WHERE subject = $1`, subject); err != nil {
		return removed, fmt.Errorf("purge training consent: %w", err)
	}
	// Dataset rows hold the same subject's text: erasure that stops
	// here would leave training copies behind. (Runs keep their
	// counts; the manifest then describes rows that no longer exist,
	// which is the honest record of a deletion.)
	if _, err := s.pool.Exec(ctx, `DELETE FROM dataset_rows WHERE subject = $1`, subject); err != nil {
		return removed, fmt.Errorf("purge dataset rows: %w", err)
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM training_subjects WHERE subject = $1`, subject); err != nil {
		return removed, fmt.Errorf("purge training subject: %w", err)
	}
	return removed, nil
}

func newUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("training: uuid: %v", err))
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// ConsentStateAt returns the eligibility snapshot in force at instant
// `at`: the latest consent event at or before that time. Dataset
// builds use this (never the latest snapshot) so eligibility reflects
// the world when the row was captured.
func (s *Store) ConsentStateAt(ctx context.Context, subject string, at time.Time) (consented bool, version string, ageVerified bool, err error) {
	err = s.pool.QueryRow(ctx,
		`SELECT consented, coalesce(version,''), age_verified
		   FROM training_consent_events WHERE subject = $1 AND created_at <= $2
		  ORDER BY created_at DESC LIMIT 1`, subject, at).
		Scan(&consented, &version, &ageVerified)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, "", false, ErrNotFound
	}
	if err != nil {
		return false, "", false, fmt.Errorf("training consent-at read: %w", err)
	}
	return consented, version, ageVerified, nil
}
