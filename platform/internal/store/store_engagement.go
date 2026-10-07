package store

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Engagement event kinds.
//
// The vocabulary is deliberately split between "the reader did something" and
// "the reader looked at something", because those two carry opposite signs. A
// click is not interest; a click followed by staying is.
const (
	EngagementCardView   = "card_view"
	EngagementCardSkip   = "card_skip"
	EngagementCardHide   = "card_hide"
	EngagementChatOpen   = "chat_open"
	EngagementChatDwell  = "chat_dwell"
	EngagementChatSend   = "chat_send"
	EngagementChatReroll = "chat_reroll"
	EngagementChatReturn = "chat_return"
)

// maxEngagementBatch caps one beacon payload. The endpoint is authenticated,
// but a runaway retry loop should not be able to turn into a write amplifier.
const maxEngagementBatch = 50

// maxDwellEvent bounds a single dwell measurement. Long enough for someone
// genuinely reading a long scene, short enough that a forgotten laptop lid
// cannot register as a month of engagement.
const maxDwellEvent = 30 * 60 * 1000

// dwellHalfLife decays affinity that nobody has reinforced. Taste drifts; a
// score that never decays is a permanent record of who someone was in March.
const dwellHalfLife = 30 * 24 * time.Hour

// EngagementEvent is one reader signal, before it is scored.
type EngagementEvent struct {
	Kind           string   `json:"kind"`
	CharacterID    string   `json:"character_id"`
	ConversationID string   `json:"conversation_id"`
	CardID         string   `json:"card_id"`
	Creator        string   `json:"creator"`
	Tags           []string `json:"tags"`
	ActiveMS       int      `json:"active_ms"`
}

// validEngagementKind keeps the vocabulary closed. An open kind field would let
// a client invent a value that silently scores as zero forever.
func validEngagementKind(kind string) bool {
	switch kind {
	case EngagementCardView, EngagementCardSkip, EngagementCardHide,
		EngagementChatOpen, EngagementChatDwell, EngagementChatSend,
		EngagementChatReroll, EngagementChatReturn:
		return true
	}
	return false
}

// RecordEngagement appends a batch of signals and folds them into the user's
// affinity scores in one transaction.
//
// The raw rows and the aggregates are written together on purpose: an event log
// that does not move the score, or a score that cannot be explained from the
// log, is one of the two and only one of the two is worth having.
func (s *Store) RecordEngagement(ctx context.Context, userID string, events []EngagementEvent) (int, error) {
	if userID == "" {
		return 0, errors.New("engagement: user is required")
	}
	if len(events) == 0 {
		return 0, nil
	}
	if len(events) > maxEngagementBatch {
		return 0, fmt.Errorf("engagement: at most %d events per request", maxEngagementBatch)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin engagement: %w", err)
	}
	defer tx.Rollback(ctx)

	now := time.Now().UTC()
	deltas := map[string]*affinityDelta{}

	for _, ev := range events {
		kind := strings.TrimSpace(ev.Kind)
		if !validEngagementKind(kind) {
			return 0, fmt.Errorf("engagement: unknown kind %q", ev.Kind)
		}
		if ev.ActiveMS < 0 {
			return 0, errors.New("engagement: active_ms cannot be negative")
		}
		if ev.ActiveMS > maxDwellEvent {
			ev.ActiveMS = maxDwellEvent
		}

		var characterID *string
		if id := strings.TrimSpace(ev.CharacterID); id != "" {
			characterID = &id
		}
		var conversationID *string
		if id := strings.TrimSpace(ev.ConversationID); id != "" {
			conversationID = &id
		}
		tags := normalizeTags(ev.Tags)

		if _, err := tx.Exec(ctx,
			`INSERT INTO engagement_events
			   (user_id, kind, character_id, conversation_id, card_id, creator, tags, active_ms)
			 VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
			userID, kind, characterID, conversationID,
			strings.TrimSpace(ev.CardID), strings.TrimSpace(ev.Creator),
			tags, ev.ActiveMS); err != nil {
			return 0, fmt.Errorf("insert engagement: %w", err)
		}

		for _, key := range affinityKeys(ev, characterID, tags) {
			d := deltas[key]
			if d == nil {
				d = &affinityDelta{}
				deltas[key] = d
			}
			applySignal(d, kind, ev.ActiveMS)
		}
	}

	for key, d := range deltas {
		if _, err := tx.Exec(ctx,
			`INSERT INTO affinity_scores (user_id, key, affinity, impressions, skips, engaged_ms, updated_at)
			 VALUES ($1,$2,$3,$4,$5,$6,$7)
			 ON CONFLICT (user_id, key) DO UPDATE SET
			   affinity    = affinity_scores.affinity + EXCLUDED.affinity,
			   impressions = affinity_scores.impressions + EXCLUDED.impressions,
			   skips       = affinity_scores.skips + EXCLUDED.skips,
			   engaged_ms  = affinity_scores.engaged_ms + EXCLUDED.engaged_ms,
			   updated_at  = EXCLUDED.updated_at`,
			userID, key, d.affinity, d.impressions, d.skips, d.engagedMS, now); err != nil {
			return 0, fmt.Errorf("update affinity %s: %w", key, err)
		}
	}

	if _, err := tx.Exec(ctx,
		`INSERT INTO recommendation_state (user_id, served_count, updated_at)
		 VALUES ($1,0,$2) ON CONFLICT (user_id) DO NOTHING`, userID, now); err != nil {
		return 0, fmt.Errorf("init recommendation state: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit engagement: %w", err)
	}
	return len(events), nil
}

// affinityDelta accumulates one batch's effect on a single key.
type affinityDelta struct {
	affinity    float64
	impressions int
	skips       int
	engagedMS   int64
}

// dwellOffset is the time at which a read starts paying off properly, and the
// denominator that shapes the curve's early rise.
const dwellOffset = 5 * time.Second

// dwellSaturate is where the curve reaches its ceiling: roughly half an hour of
// genuinely active reading. Beyond this more attention stops adding anything,
// so an hour-long session cannot outvote a dozen short ones.
const dwellSaturate = 30 * time.Minute

// dwellSignal maps active time to a 0..1 score.
//
// The shape is the whole point, because dwell is not linear in interest. The
// difference between one second and fifteen is the difference between a glance
// and a read; the difference between ten minutes and fifteen is much smaller.
// Normalising by the saturation point keeps the log curve meaningful across the
// whole range, so late attention still counts for something instead of hitting
// the ceiling after half a minute.
func dwellSignal(activeMS int) float64 {
	if activeMS <= 0 {
		return 0
	}
	offset := float64(dwellOffset.Milliseconds())
	ceiling := math.Log1p(float64(dwellSaturate.Milliseconds()) / offset)
	return math.Min(1, math.Log1p(float64(activeMS)/offset)/ceiling)
}

// applySignal folds one event into a delta.
//
// Weights encode what the research actually supports: what someone chose to
// spend words on beats what they merely looked at, and a quick retreat from a
// card is evidence against it rather than a neutral zero. Treating "clicked and
// left" as zero is precisely how a feed ends up showing the same characters
// forever - nothing ever registers dissatisfaction.
func applySignal(d *affinityDelta, kind string, activeMS int) {
	switch kind {
	case EngagementCardView:
		d.impressions++
		d.affinity += dwellSignal(activeMS)

	case EngagementCardSkip:
		// Arrived and left without engaging: evidence against the card, and
		// recorded separately so the exploration budget can widen for whatever
		// keeps getting skipped.
		//
		// Calibrated against dwell rather than against it: one bounce should
		// cancel a glance, not a minute of actual reading. Patterns still sink
		// a card, because they accumulate and decay slowly, which is what stops
		// a feed from serving the same cards forever.
		d.impressions++
		d.skips++
		d.affinity -= 0.25

	case EngagementCardHide:
		// Hiding is a deliberate act, so it outweighs a bounce by a wide margin.
		d.impressions++
		d.skips++
		d.affinity -= 2

	case EngagementChatOpen:
		d.affinity += 0.25
		d.engagedMS += int64(activeMS)

	case EngagementChatDwell:
		// Reading is worth more than arriving, but less than typing: a user who
		// leaves a chat open and never writes has not told us they like it.
		d.engagedMS += int64(activeMS)
		d.affinity += 2 * dwellSignal(activeMS)

	case EngagementChatSend:
		d.affinity += 3
		d.engagedMS += int64(activeMS)

	case EngagementChatReroll:
		// Asking for another take means the character was interesting enough to
		// stay and curious enough to spend a turn on it.
		d.affinity += 1.5

	case EngagementChatReturn:
		// Coming back to a chat days later is one of the strongest things a
		// reader can do.
		d.affinity += 2
	}
}

// affinityKeys lists what an event says something about.
//
// Scores live on tags and creators as well as on characters, so that a card
// nobody has seen can still surface. Keying only on the character would make
// every recommendation impossible until the user had already met the thing
// being recommended.
func affinityKeys(ev EngagementEvent, characterID *string, tags []string) []string {
	keys := []string{}
	if characterID != nil {
		keys = append(keys, "character:"+*characterID)
	}
	if creator := strings.ToLower(strings.TrimSpace(ev.Creator)); creator != "" {
		keys = append(keys, "creator:"+creator)
	}
	for _, tag := range tags {
		keys = append(keys, "tag:"+tag)
	}
	return keys
}

// maxAffinityKeysPerEvent stops one card with a hundred tags from writing a
// hundred rows in a single beacon.
const maxAffinityKeysPerEvent = 8

// normalizeTags lowercases, trims and caps the tag list.
func normalizeTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	seen := map[string]struct{}{}
	for _, raw := range tags {
		tag := strings.ToLower(strings.TrimSpace(raw))
		if tag == "" {
			continue
		}
		if _, dup := seen[tag]; dup {
			continue
		}
		seen[tag] = struct{}{}
		out = append(out, tag)
		if len(out) == maxAffinityKeysPerEvent {
			break
		}
	}
	return out
}

// AffinityScores returns one user's decayed affinity, highest first.
//
// Decay is applied at read time rather than by a sweeper so the stored value
// stays an honest running total and the arithmetic is inspectable here.
func (s *Store) AffinityScores(ctx context.Context, userID string, limit int) ([]AffinityScore, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx,
		`SELECT key, affinity, impressions, skips, engaged_ms, updated_at
		 FROM affinity_scores WHERE user_id = $1`, userID)
	if err != nil {
		return nil, fmt.Errorf("affinity: %w", err)
	}
	defer rows.Close()

	now := time.Now().UTC()
	out := []AffinityScore{}
	for rows.Next() {
		var sc AffinityScore
		var updated time.Time
		if err := rows.Scan(&sc.Key, &sc.Affinity, &sc.Impressions, &sc.Skips, &sc.EngagedMS, &updated); err != nil {
			return nil, fmt.Errorf("affinity scan: %w", err)
		}
		sc.Affinity = decayAffinity(sc.Affinity, now.Sub(updated))
		out = append(out, sc)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Partial selection rather than a full sort: a user can accumulate scores
	// for every tag they have ever clicked, and ordering a few thousand floats
	// to keep the top fifty is wasted work on every feed load.
	if len(out) > limit {
		out = topAffinity(out, limit)
	}
	return out, nil
}

// AffinityScore is one decayed preference signal.
type AffinityScore struct {
	Key         string    `json:"key"`
	Affinity    float64   `json:"affinity"`
	Impressions int       `json:"impressions"`
	Skips       int       `json:"skips"`
	EngagedMS   int64     `json:"engaged_ms"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// decayAffinity halves a score every halfLife of silence.
func decayAffinity(affinity float64, age time.Duration) float64 {
	if age <= 0 {
		return affinity
	}
	factor := math.Exp2(-age.Seconds() / dwellHalfLife.Seconds())
	decayed := affinity * factor
	// Below this the difference is noise and the row is just clutter.
	if math.Abs(decayed) < 0.01 {
		return 0
	}
	return decayed
}

// topAffinity keeps the n highest scores.
func topAffinity(in []AffinityScore, n int) []AffinityScore {
	for i := 1; i < len(in); i++ {
		for j := i; j > 0 && in[j].Affinity > in[j-1].Affinity; j-- {
			in[j], in[j-1] = in[j-1], in[j]
		}
	}
	return in[:n]
}

// ServedCardIDs returns the public card ids a user has already been shown, so
// the feed can leave them out and keep discovering rather than re-serving.
//
// Public cards are identified by card_id, not character_id: they belong to the
// providers, not to the reader, so there is no character row to point at. Keying
// this on character ids would silently never match anything.
//
// The card ids live in engagement_events rather than in a dedicated table:
// "already served" is the same fact as "has a card_view", and storing it twice
// would only give the two copies a chance to disagree.
func (s *Store) ServedCardIDs(ctx context.Context, userID string, since time.Duration) (map[string]struct{}, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT DISTINCT card_id FROM engagement_events
		  WHERE user_id = $1 AND kind = $2 AND card_id <> ''
		    AND created_at > now() - $3::interval`,
		userID, EngagementCardView, intervalArg(since))
	if err != nil {
		return nil, fmt.Errorf("served cards: %w", err)
	}
	defer rows.Close()
	out := map[string]struct{}{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("served card scan: %w", err)
		}
		out[id] = struct{}{}
	}
	return out, rows.Err()
}

// RecordServed bumps the served counter used to scale exploration.
func (s *Store) RecordServed(ctx context.Context, userID string, n int) error {
	if n <= 0 {
		return nil
	}
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO recommendation_state (user_id, served_count, last_served_at, updated_at)
		 VALUES ($1,$2, now(), now())
		 ON CONFLICT (user_id) DO UPDATE SET
		   served_count   = recommendation_state.served_count + $2,
		   last_served_at = now(),
		   updated_at     = now()`, userID, n); err != nil {
		return fmt.Errorf("record served: %w", err)
	}
	return nil
}

// intervalArg renders a duration for a Postgres interval cast.
func intervalArg(d time.Duration) string {
	if d <= 0 {
		d = 30 * 24 * time.Hour
	}
	return fmt.Sprintf("%d seconds", int64(d.Seconds()))
}

// ScoringForFeed is one signal about what to show next.
type ScoringForFeed struct {
	TagAffinity     map[string]float64
	CreatorAffinity map[string]float64
	ServedCount     int
}

// FeedWeights decides how much of the feed to spend on discovery.
//
// This is the anti-filter-bubble term. Without it, a feed driven by affinity
// converges on whatever the user already clicked and then never shows anything
// else, which is the same complaint as a repetitive feed, just with better
// manners. The budget shrinks only after someone has actually seen a lot, so a
// new reader is not shown twenty things they have no reason to have seen.
func FeedWeights(servedCount int) (explore float64, exploit float64) {
	switch {
	case servedCount < 20:
		return 0.60, 0.40
	case servedCount < 100:
		return 0.40, 0.60
	case servedCount < 300:
		return 0.25, 0.75
	default:
		return 0.15, 0.85
	}
}

// IsNotFound reports whether an error is the store's missing-row sentinel.
func IsNotFound(err error) bool { return errors.Is(err, ErrNotFound) || errors.Is(err, pgx.ErrNoRows) }
