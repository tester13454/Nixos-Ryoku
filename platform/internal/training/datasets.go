package training

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/mst/charplatform/internal/training/scrub"
)

// Dataset builds (WS13 governance): versioned, reproducible snapshots
// over training_feedback with lineage, moderation filtering,
// deduplication, and language identification.
//
// Design constraints, all load-bearing:
//   - Subjects only, never accounts: the builder reads this database
//     alone and emits rows keyed by subject, like everything else here.
//   - Eligibility is per-subject latest snapshot (ConsentState) at
//     build time, recorded into the run manifest. A withdrawal after
//     the build does not rewrite history; the next build excludes.
//   - Dropped rows are counted, never stored: the dataset holds final
//     rows only, and the manifest's per-stage counts are the audit.
//   - Filter versions are constants below. ANY rule change MUST bump
//     its version, or lineage_hash lies about what admitted a row.

// ModerationVersion names the content-suitability rule set.
const ModerationVersion = "mod-v1"

// ScrubVersion names the residual-PII recheck (the scrub package's
// own rules; this constant tracks which behavior the builder ran).
const ScrubVersion = "scrub-v1"

// Length bounds for training suitability (characters, taken_text).
const (
	MinLen = 20
	MaxLen = 8000
)

// minorAgeRE matches minor-age markers; sexualRE matches unambiguous
// sexual terms. A row is dropped only on CO-OCCURRENCE: neither list
// alone excludes (a birthday mention is fine; adult consensual text
// is a separate training-policy question, not this filter's job).
// Narrow by design: false negatives go to human review, false
// positives would silently starve the dataset.
var (
	minorAgeRE = regexp.MustCompile(`(?i)\b(1[0-7]|9|8|7|6|5)\s*(?:y\.?o\.?|yrs?|years?\s*old|yr\s*old)\b` +
		`|\b(?:[6-9]|1[0-7])th\s+grade\b` +
		`|\b(?:elementary|middle\s*school|high\s*school|freshman|sophomore)\b` +
		`|\bminor\b|\bunder\s*18\b|\bunderage\b`)
	sexualRE = regexp.MustCompile(`(?i)\b(sexual|porn|hentai|nsfw|explicit\s+scene|sex\s+scene|erotic|masturbat|orgasm|penetrat|naked\s+(?:teen|minor|child|kid))\b`)
)

// moderate returns pass=false with reasons when a row is unsuitable
// for training data. Pure: fully unit-testable without a database.
func moderate(taken, rejected string) (bool, []string) {
	var reasons []string
	if strings.TrimSpace(taken) == "" {
		return false, []string{"empty_taken"}
	}
	// Residual PII recheck: capture-time scrubbing already ran, so ANY
	// replacement now means something leaked through.
	if scrub.Scrub(taken, scrub.Names{}).Replaced > 0 {
		reasons = append(reasons, "residual_pii_taken")
	}
	if rejected != "" && scrub.Scrub(rejected, scrub.Names{}).Replaced > 0 {
		reasons = append(reasons, "residual_pii_rejected")
	}
	combined := taken + "\n" + rejected
	if minorAgeRE.MatchString(combined) && sexualRE.MatchString(combined) {
		reasons = append(reasons, "minor_sexual_cooccurrence")
	}
	if len(reasons) > 0 {
		return false, reasons
	}
	return true, nil
}

// normalizeHash canonicalizes text for exact dedupe: lowercase,
// whitespace-collapsed. First-seen wins per run; the hash doubles as
// the row identity in the manifest.
func normalizeHash(text string) string {
	lower := strings.ToLower(text)
	collapsed := strings.Join(strings.Fields(lower), " ")
	sum := sha256.Sum256([]byte(collapsed))
	return hex.EncodeToString(sum[:])
}

// RunConfig tunes one build. Zero values select documented defaults.
type RunConfig struct {
	// Window caps how far back the build reads; zero means all history.
	Window time.Duration
	// MinLen/MaxLen bound taken_text length; <=0 selects defaults.
	MinLen int
	MaxLen int
	// Limit caps rows read (0 = all). Tests use small limits.
	Limit int
}

// RunResult is the manifest of one build.
type RunResult struct {
	RunID       string
	NRead       int
	NEligible   int
	NModerated  int
	NDeduped    int
	NFinal      int
	LineageHash string
	Langs       map[string]int
}

// FeedbackSince reads feedback rows newer than `since`, oldest first.
func (s *Store) FeedbackSince(ctx context.Context, since time.Time, limit int) ([]FeedbackRow, error) {
	if limit <= 0 {
		limit = 10000
	}
	rows, err := s.pool.Query(ctx, `
SELECT id::text, subject, rating, reasons, note, taken_text, rejected_text, created_at
  FROM training_feedback WHERE created_at > $1 ORDER BY created_at LIMIT $2`,
		since, limit)
	if err != nil {
		return nil, fmt.Errorf("training feedback since: %w", err)
	}
	defer rows.Close()
	var out []FeedbackRow
	for rows.Next() {
		var r FeedbackRow
		var note, rejected *string
		var reasons []string
		if err := rows.Scan(&r.ID, &r.Subject, &r.Rating, &reasons, &note,
			&r.Taken, &rejected, &r.CreatedAt); err != nil {
			return nil, fmt.Errorf("training feedback scan: %w", err)
		}
		r.Reasons = reasons
		if note != nil {
			r.Note = *note
		}
		if rejected != nil {
			r.Rejected = *rejected
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// FeedbackRow is one raw capture row with its id and timestamp.
type FeedbackRow struct {
	ID        string
	Subject   string
	Rating    int
	Reasons   []string
	Note      string
	Taken     string
	Rejected  string
	CreatedAt time.Time
}

// BuildDataset runs one governed build: read → eligibility →
// moderation → dedupe → langid → store, then seals the manifest with
// a lineage hash. Fail-open for callers (a failed build logs, it
// never blocks serving), fail-closed internally (any store error
// aborts the run rather than writing a partial dataset).
func BuildDataset(ctx context.Context, s *Store, log *slog.Logger, cfg RunConfig) (*RunResult, error) {
	minLen, maxLen := MinLen, MaxLen
	if cfg.MinLen > 0 {
		minLen = cfg.MinLen
	}
	if cfg.MaxLen > 0 {
		maxLen = cfg.MaxLen
	}
	since := time.Time{}
	if cfg.Window > 0 {
		if last, err := lastRunEnd(ctx, s); err == nil && !last.IsZero() {
			since = last
		} else {
			since = time.Now().UTC().Add(-cfg.Window)
		}
	}
	rows, err := s.FeedbackSince(ctx, since, cfg.Limit)
	if err != nil {
		return nil, err
	}
	res := &RunResult{NRead: len(rows), Langs: map[string]int{}}

	type final struct {
		row      FeedbackRow
		lang     LangResult
		hash     string
		eligible bool
	}
	var finals []final
	seen := map[string]string{} // text_hash -> first subject (dedupe scope: run)
	maxCreated := since
	for _, r := range rows {
		if r.CreatedAt.After(maxCreated) {
			maxCreated = r.CreatedAt
		}
		// Stage 1: eligibility AT CAPTURE TIME (latest consent
		// event at or before the row's creation). The schema forbids
		// re-deriving eligibility at read time: a row written before
		// consent existed must never look eligible afterwards, and a
		// later withdrawal must not rewrite what the row meant when
		// captured. (Withdrawals still exclude FUTURE builds, and
		// PurgeSubject erases the subject's rows everywhere.)
		consented, _, ageVerified, cerr := s.ConsentStateAt(ctx, r.Subject, r.CreatedAt)
		if cerr != nil || !consented || !ageVerified {
			continue
		}
		res.NEligible++
		// Stage 2: length bounds.
		if len(r.Taken) < minLen || len(r.Taken) > maxLen {
			continue
		}
		// Stage 3: moderation filter.
		ok, modReasons := moderate(r.Taken, r.Rejected)
		if !ok {
			_ = modReasons
			continue
		}
		res.NModerated++
		// Stage 4: exact dedupe (normalized hash, first wins).
		h := normalizeHash(r.Taken)
		if _, dup := seen[h]; dup {
			res.NDeduped++
			continue
		}
		seen[h] = r.Subject
		// Stage 5: language ID (informational: unknown stays included,
		// labeled — dropping unknowns would bias toward English).
		lr := Identify(r.Taken)
		res.Langs[lr.Lang]++
		finals = append(finals, final{row: r, lang: lr, hash: h, eligible: true})
	}

	// Lineage: reproducible manifest over window + versions +
	// thresholds + counts + sorted admitted hashes.
	hashes := make([]string, 0, len(finals))
	for _, f := range finals {
		hashes = append(hashes, f.hash)
	}
	sort.Strings(hashes)
	lh := sha256.New()
	fmt.Fprintf(lh, "%s|%s|%s|%s|%s|%d|%d|%d|%s",
		since.UTC().Format(time.RFC3339), maxCreated.UTC().Format(time.RFC3339),
		ScrubVersion, ModerationVersion, LangIDVersion,
		minLen, maxLen, len(rows), strings.Join(hashes, ","))
	res.LineageHash = hex.EncodeToString(lh.Sum(nil))

	runID := newUUID()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("dataset tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
INSERT INTO dataset_runs (id, window_start, window_end, scrub_version,
  moderation_version, langid_version, min_len, max_len,
  n_read, n_eligible, n_moderated, n_deduped, n_final, lineage_hash)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`,
		runID, since, maxCreated, ScrubVersion, ModerationVersion, LangIDVersion,
		minLen, maxLen, res.NRead, res.NEligible, res.NModerated, res.NDeduped,
		len(finals), res.LineageHash); err != nil {
		return nil, fmt.Errorf("dataset run insert: %w", err)
	}
	for _, f := range finals {
		if _, err := tx.Exec(ctx, `
INSERT INTO dataset_rows (run_id, subject, rating, reasons, taken_text,
  rejected_text, lang, lang_conf, text_hash, moderation, mod_reasons)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,'pass','{}')`,
			runID, f.row.Subject, f.row.Rating, f.row.Reasons, f.row.Taken,
			nullIfEmpty(f.row.Rejected), f.lang.Lang, f.lang.Conf, f.hash); err != nil {
			return nil, fmt.Errorf("dataset row insert: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("dataset commit: %w", err)
	}
	res.RunID = runID
	res.NFinal = len(finals)
	if log != nil {
		log.Info("dataset: build sealed", "run", runID, "read", res.NRead,
			"eligible", res.NEligible, "moderated", res.NModerated,
			"deduped", res.NDeduped, "final", res.NFinal,
			"lineage", res.LineageHash[:16])
	}
	return res, nil
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func lastRunEnd(ctx context.Context, s *Store) (time.Time, error) {
	var t time.Time
	err := s.pool.QueryRow(ctx,
		`SELECT window_end FROM dataset_runs ORDER BY created_at DESC LIMIT 1`).Scan(&t)
	if err != nil {
		return time.Time{}, err
	}
	return t, nil
}

// Interval paces dataset builds. Weekly like pooling: training data
// accumulates slowly, and each build seals an immutable manifest, so
// frequent rebuilds would only multiply near-identical snapshots.
const Interval = 24 * time.Hour

// Run drives weekly governed builds until ctx is cancelled: build
// over new captures since the last sealed window, log the manifest,
// keep serving regardless of outcome. Detection-grade fail-open:
// a failed build must never take down the service.
func Run(ctx context.Context, s *Store, log *slog.Logger) {
	run := func() {
		if _, err := BuildDataset(ctx, s, log, RunConfig{Window: 30 * 24 * time.Hour}); err != nil {
			log.Warn("dataset: build failed", "error", err)
		}
	}
	run()
	t := time.NewTicker(Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			run()
		}
	}
}
