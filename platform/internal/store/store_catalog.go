package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mst/charplatform/internal/domain"
)

// Catalog visibility is explicit because `characters` rows start as private
// user data. An unset field defaults to private, and the public listing below
// additionally requires discoverable and approved. All three conditions must be
// true; overlapping filters here are a deliberate belt-and-suspenders design,
// since a single-column shortcut is exactly how a filtering bug would silently
// publish somebody's private card.
const (
	CatalogPrivate   = "private"
	CatalogUnlisted  = "unlisted"
	CatalogPublic    = "public"
	CatalogDraft     = "draft"
	CatalogApproved  = "approved"
	CatalogRejected  = "rejected"
	CatalogPageLimit = 50
)

// safeCatalogRatings are the only content ratings eligible for public listing
// without a human-review workflow the backend does not yet have. Owners can
// import any rating for private use, but publication is conservative by
// default.
func safeCatalogRatings() []string {
	return []string{"unknown", "everyone", "safe", "teen"}
}

// normalizeCatalogVisibility validates a publisher-controlled value.
func normalizeCatalogVisibility(v string) (string, error) {
	switch v {
	case CatalogPrivate, CatalogUnlisted, CatalogPublic:
		return v, nil
	default:
		return "", fmt.Errorf("unknown character visibility %q", v)
	}
}

// normalizeContentRating validates the editorial field the public catalog
// filters on. Private imports keep whatever string the importer supplied, but
// publication requires a value in the known vocabulary. "safe" is the legacy
// import label for SFW cards and normalises to "everyone".
func normalizeContentRating(v string) (string, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	switch v {
	case "unknown", "everyone", "safe", "teen", "mature", "explicit":
		if v == "safe" {
			return "everyone", nil
		}
		return v, nil
	default:
		return "", fmt.Errorf("unknown content rating %q", v)
	}
}

// normalizeSamplePrompts caps and trims publisher-supplied prompts. Empty
// strings are dropped rather than stored, because an empty suggestion is UI
// noise rather than content.
func normalizeSamplePrompts(prompts []string) ([]string, error) {
	if len(prompts) > 8 {
		return nil, errors.New("at most eight sample prompts")
	}
	out := make([]string, 0, len(prompts))
	for _, p := range prompts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if len([]rune(p)) > 300 {
			return nil, errors.New("sample prompts are limited to 300 characters")
		}
		out = append(out, p)
	}
	return out, nil
}

// PublishCharacter marks one owned card for catalog submission and records the
// prompts buyers see. Mature and explicit cards stay unlisted until a review
// workflow exists: the state distinguishes "requested" from "visible", so a
// future moderator action does not need a new schema.
func (s *Store) PublishCharacter(ctx context.Context, userID, characterID, visibility string, samplePrompts []string) (*domain.Character, error) {
	visibility, err := normalizeCatalogVisibility(visibility)
	if err != nil {
		return nil, err
	}
	prompts, err := normalizeSamplePrompts(samplePrompts)
	if err != nil {
		return nil, err
	}
	c, err := s.CharacterForUser(ctx, userID, characterID)
	if err != nil {
		return nil, err
	}
	rating, err := normalizeContentRating(c.ContentRating)
	if err != nil {
		return nil, err
	}
	discoverable := visibility == CatalogPublic
	state := CatalogDraft
	for _, safe := range safeCatalogRatings() {
		if rating == safe && visibility == CatalogPublic {
			state = CatalogApproved
			break
		}
	}
	if _, err := s.pool.Exec(ctx,
		`UPDATE characters
		    SET visibility = $3, discoverable = $4, discovery_state = $5,
		        sample_prompts = $6
		  WHERE id = $1 AND user_id = $2`,
		characterID, userID, visibility, discoverable, state, prompts); err != nil {
		return nil, fmt.Errorf("publish character: %w", err)
	}
	return s.CharacterForUser(ctx, userID, characterID)
}

// ListPublicCharacters returns the public, discoverable, approved catalog.
func (s *Store) ListPublicCharacters(ctx context.Context, query string, tags []string, includeMature bool, limit int) ([]domain.Character, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > CatalogPageLimit {
		limit = CatalogPageLimit
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, name, creator, description, personality, scenario, first_mes,
		        tags, avatar_url, content_rating, owner_source, lorebook,
			visibility, discoverable, discovery_state, sample_prompts, use_count,
			created_at,
			CASE WHEN boost_until > now() THEN 0 ELSE 1 END AS boost_rank,
			boost_until
		 FROM characters
		WHERE visibility = 'public'
		  AND discoverable
		  AND discovery_state = 'approved'
		  AND ($1 = '' OR position(lower($1) in lower(name)) > 0
		       OR position(lower($1) in lower(description)) > 0
		       OR position(lower($1) in lower(creator)) > 0)
		  AND ($2::text[] IS NULL OR tags && $2)
		  AND ($3 OR lower(content_rating) <> ALL (ARRAY['mature', 'explicit']))
		ORDER BY boost_rank ASC, boost_until DESC NULLS LAST,
		         use_count DESC, created_at DESC
		LIMIT $4`, strings.TrimSpace(query), tagsOrNil(tags), includeMature, limit)
	if err != nil {
		return nil, fmt.Errorf("public characters: %w", err)
	}
	defer rows.Close()
	var out []domain.Character
	for rows.Next() {
		var c domain.Character
		var boostRank int
		var boostUntil *time.Time
		if err := rows.Scan(&c.ID, &c.Name, &c.Creator, &c.Description, &c.Personality,
			&c.Scenario, &c.FirstMes, &c.Tags, &c.AvatarURL, &c.ContentRating,
			&c.OwnerSource, &c.Lorebook, &c.Visibility, &c.Discoverable, &c.DiscoveryState,
			&c.SamplePrompts, &c.UseCount, &c.CreatedAt, &boostRank, &boostUntil); err != nil {
			return nil, fmt.Errorf("public character scan: %w", err)
		}
		if c.Tags == nil {
			c.Tags = []string{}
		}
		if c.SamplePrompts == nil {
			c.SamplePrompts = []string{}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// PublicCharacter loads one catalog row without revealing who imported it.
func (s *Store) PublicCharacter(ctx context.Context, characterID string) (*domain.Character, error) {
	var c domain.Character
	err := s.pool.QueryRow(ctx,
		`SELECT id, name, creator, description, personality, scenario, first_mes,
		        mes_example, alternate_greetings, system_prompt,
		        post_history_instructions,
		        tags, avatar_url, content_rating, owner_source, lorebook,
			visibility, discoverable, discovery_state, sample_prompts, use_count,
			created_at
		 FROM characters
		WHERE id = $1 AND visibility = 'public' AND discoverable
		  AND discovery_state = 'approved'`,
		characterID).Scan(&c.ID, &c.Name, &c.Creator, &c.Description, &c.Personality,
		&c.Scenario, &c.FirstMes, &c.MesExample, &c.AlternateGreetings, &c.SystemPrompt,
		&c.PostHistoryInstructions,
		&c.Tags, &c.AvatarURL, &c.ContentRating,
		&c.OwnerSource, &c.Lorebook, &c.Visibility, &c.Discoverable, &c.DiscoveryState,
		&c.SamplePrompts, &c.UseCount, &c.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("public character: %w", err)
	}
	if c.Tags == nil {
		c.Tags = []string{}
	}
	if c.AlternateGreetings == nil {
		c.AlternateGreetings = []string{}
	}
	if c.SamplePrompts == nil {
		c.SamplePrompts = []string{}
	}
	return &c, nil
}

// ClonePublicCharacter copies a public card into the caller's library. The copy
// gets a fresh ID, private visibility, and no shared content hash: the two
// owners' rows must be able to evolve independently afterwards.
func (s *Store) ClonePublicCharacter(ctx context.Context, userID, characterID string) (*domain.Character, error) {
	source, err := s.PublicCharacter(ctx, characterID)
	if err != nil {
		return nil, err
	}
	copy := &domain.Character{
		ID:          newUUID(),
		UserID:      userID,
		Name:        source.Name,
		Creator:     source.Creator,
		Description: source.Description,
		Personality: source.Personality,
		Scenario:    source.Scenario,
		FirstMes:    source.FirstMes,
		// The rest of the card's prompt material. A clone that keeps only the
		// prose loses the author's example dialogue, which is the single
		// strongest signal a card has for how its voice is meant to sound.
		MesExample:              source.MesExample,
		AlternateGreetings:      append([]string{}, source.AlternateGreetings...),
		SystemPrompt:            source.SystemPrompt,
		PostHistoryInstructions: source.PostHistoryInstructions,
		Tags:                    append([]string{}, source.Tags...),
		AvatarURL:               source.AvatarURL,
		ContentRating:           source.ContentRating,
		Lorebook:                source.Lorebook,
		OwnerSource:             "catalog:" + source.ID,
		Visibility:              CatalogPrivate,
		SamplePrompts:           append([]string{}, source.SamplePrompts...),
	}
	if copy.Tags == nil {
		copy.Tags = []string{}
	}
	if copy.AlternateGreetings == nil {
		copy.AlternateGreetings = []string{}
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin catalog clone: %w", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx,
		`INSERT INTO characters
		   (id, user_id, name, creator, description, personality, scenario,
		    first_mes, mes_example, alternate_greetings, system_prompt,
		    post_history_instructions,
		    tags, avatar_url, content_rating, lorebook, owner_source,
		    visibility, discoverable, discovery_state, sample_prompts, content_hash, imported_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,false,'draft',$19,'',now())`,
		copy.ID, copy.UserID, copy.Name, copy.Creator, copy.Description,
		copy.Personality, copy.Scenario, copy.FirstMes, copy.MesExample,
		copy.AlternateGreetings, copy.SystemPrompt, copy.PostHistoryInstructions,
		copy.Tags, copy.AvatarURL, copy.ContentRating, copy.Lorebook,
		copy.OwnerSource, copy.Visibility, copy.SamplePrompts); err != nil {
		return nil, fmt.Errorf("clone catalog character: %w", err)
	}
	// A clone with no conversation has a server but no lanes: ServerHome
	// renders "No channels!" and the character can never be chatted with.
	convID := newUUID()
	if err := createDirectConversationTx(ctx, tx, convID, copy.UserID, copy.ID, copy.Name); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE characters SET use_count = use_count + 1 WHERE id = $1`, source.ID); err != nil {
		return nil, fmt.Errorf("catalog use count: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit catalog clone: %w", err)
	}
	return s.CharacterForUser(ctx, userID, copy.ID)
}

func tagsOrNil(tags []string) []string {
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		if s := strings.TrimSpace(t); s != "" {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// createDirectConversationTx opens the 1:1 room every new character needs.
// Cloned, imported, and backfilled characters all funnel through here so no
// code path can produce a server with no lanes again.
func createDirectConversationTx(ctx context.Context, tx pgx.Tx, convID, userID, characterID, title string) error {
	if _, err := tx.Exec(ctx,
		`INSERT INTO conversations (id, user_id, character_id, title, model, kind)
		 VALUES ($1,$2,$3,$4,'', 'direct')`,
		convID, userID, characterID, title); err != nil {
		return fmt.Errorf("create direct conversation: %w", err)
	}
	return seedOpeningSceneTx(ctx, tx, convID, userID, characterID, "")
}

// RemoteCard is a normalized upstream character card, translated from
// whichever provider schema it came from before it touches storage.
type RemoteCard struct {
	Name        string
	Creator     string
	Description string
	Personality string
	Scenario    string
	FirstMes    string
	// MesExample is the author's demonstration of the character's voice. It is
	// the strongest style signal a card carries, and models imitate a shown
	// register far more reliably than an instructed one.
	MesExample string
	// AlternateGreetings are alternative openers, so a new chat can start a
	// different way without a second card.
	AlternateGreetings []string
	// SystemPrompt and PostHistoryInstructions are the card author's own
	// instructions. The spec gives them precedence over the host's, which is why
	// they are stored rather than merged on import.
	SystemPrompt            string
	PostHistoryInstructions string
	Tags                    []string
	AvatarURL               string
	ContentRating           string
	OwnerSource             string
}

// maxCardProseRunes is a runaway guard on a single card field, not a length
// limit. It sits two orders of magnitude above a real card and exists only so a
// malformed or hostile upstream document cannot be stored without bound. The
// per-turn budget that actually shapes a prompt lives in the api package.
const maxCardProseRunes = 200000

// ImportRemoteCard stores one upstream card as a private library copy with
// its own conversation, exactly like a catalog clone. Content arrives
// untrusted: overlong fields are trimmed, tags are capped, and the rating
// always starts at "unknown" so nothing remote can self-approve into the
// public catalog.
func (s *Store) ImportRemoteCard(ctx context.Context, userID string, card RemoteCard) (*domain.Character, error) {
	// Every provider-fetched card arrives here, so this is the one place that has
	// to be right about untrusted text. A card's system_prompt takes precedence
	// over the host's when the prompt is assembled, which makes the fetched card
	// an instruction channel unless its role markers are taken away first.
	SanitizeRemoteCard(&card)

	name := strings.TrimSpace(card.Name)
	if name == "" {
		return nil, errors.New("remote card requires a name")
	}
	if len([]rune(name)) > 200 {
		name = string([]rune(name)[:200])
	}
	tags := make([]string, 0, len(card.Tags))
	for _, t := range card.Tags {
		if t = strings.TrimSpace(t); t != "" && len(tags) < 20 {
			tags = append(tags, t)
		}
	}
	greetings := make([]string, 0, len(card.AlternateGreetings))
	for _, g := range card.AlternateGreetings {
		if g = strings.TrimSpace(g); g != "" && len(greetings) < 8 {
			greetings = append(greetings, g)
		}
	}
	trim := func(v string, n int) string {
		v = strings.TrimSpace(v)
		if len([]rune(v)) > n {
			v = string([]rune(v)[:n])
		}
		return v
	}
	copy := &domain.Character{
		ID:      newUUID(),
		UserID:  userID,
		Name:    name,
		Creator: trim(card.Creator, 200),
		// Card prose is stored whole.
		//
		// These fields were clipped at 4000 characters, which quietly cut scenes
		// off mid-sentence: a reader would open a chat to an opening line that
		// stopped halfway through a thought with nothing to indicate it had. A
		// card is a document, and clipping one loses the author's words
		// permanently, because nothing keeps a copy of the original.
		//
		// The budget for one turn's prompt belongs in the prompt builder, which
		// assembles a fresh working document every turn and can afford to be
		// selective. See cardBudgetTokens.
		//
		// maxCardProseRunes is a runaway guard rather than a length limit: no real
		// card comes near it, and it exists so a malformed upstream document
		// cannot be stored without bound.
		Description:             trim(card.Description, maxCardProseRunes),
		Personality:             trim(card.Personality, maxCardProseRunes),
		Scenario:                trim(card.Scenario, maxCardProseRunes),
		FirstMes:                trim(card.FirstMes, maxCardProseRunes),
		MesExample:              trim(card.MesExample, maxCardProseRunes),
		AlternateGreetings:      greetings,
		SystemPrompt:            trim(card.SystemPrompt, maxCardProseRunes),
		PostHistoryInstructions: trim(card.PostHistoryInstructions, maxCardProseRunes),
		Tags:                    tags,
		AvatarURL:               trim(card.AvatarURL, 2000),
		ContentRating:           "unknown",
		OwnerSource:             trim(card.OwnerSource, 500),
		Visibility:              CatalogPrivate,
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin remote import: %w", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx,
		`INSERT INTO characters
		   (id, user_id, name, creator, description, personality, scenario,
		    first_mes, mes_example, alternate_greetings, system_prompt,
		    post_history_instructions,
		    tags, avatar_url, content_rating, lorebook, owner_source,
		    visibility, discoverable, discovery_state, sample_prompts, content_hash, imported_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,'unknown','', $15,'private',false,'draft','{}','',now())`,
		copy.ID, copy.UserID, copy.Name, copy.Creator, copy.Description,
		copy.Personality, copy.Scenario, copy.FirstMes, copy.MesExample,
		copy.AlternateGreetings, copy.SystemPrompt, copy.PostHistoryInstructions,
		copy.Tags, copy.AvatarURL, copy.OwnerSource); err != nil {
		return nil, fmt.Errorf("import remote character: %w", err)
	}
	if err := createDirectConversationTx(ctx, tx, newUUID(), userID, copy.ID, copy.Name); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit remote import: %w", err)
	}
	return s.CharacterForUser(ctx, userID, copy.ID)
}

// PublicAvatarURLs maps a character-user compat id to the portrait that came
// with a public card, for the characters this deployment has imported from a
// catalog provider.
//
// Only provider-sourced portraits are included. A character the user made
// themselves has no public origin, and the assets endpoint is unauthenticated
// (browsers cannot attach a session to an <img>), so this deliberately does
// not become a general "look up anyone's avatar by id" table.
func (s *Store) PublicAvatarURLs(ctx context.Context) (map[string]string, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT ci.compat_id, c.avatar_url
		   FROM characters c
		   JOIN compat_ids ci
		     ON ci.kind = 'character-user' AND ci.platform_id = c.id::text
		  WHERE c.avatar_url <> ''
		    AND c.owner_source <> ''
		    AND c.owner_source LIKE ANY (ARRAY['chub:%','wyvern:%','charavault:%','janitor:%','tavern:%','import:%'])`)
	if err != nil {
		return nil, fmt.Errorf("public avatar urls: %w", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var compatID, avatar string
		if err := rows.Scan(&compatID, &avatar); err != nil {
			return nil, fmt.Errorf("public avatar scan: %w", err)
		}
		out[compatID] = avatar
	}
	return out, rows.Err()
}

// TruncatedCardCandidate is one stored character whose prose still sits at a
// ceiling it should not be at.
type TruncatedCardCandidate struct {
	ID          string
	Name        string
	OwnerSource string
	Description string
	Personality string
	Scenario    string
	FirstMes    string
	MesExample  string
	// AlternateGreetings is only ever counted, not compared: the upstream field
	// is a list and there is no meaningful "longer" for it.
	AlternateGreetings int
}

// TruncatedCardCandidates lists characters carrying damage from the old clip.
//
// Damage has two places. The card row may still hold text that was cut on the way
// in, and a conversation created while it was cut holds that cut text as its
// opening message -- so fixing the card alone leaves the chats a reader actually
// sees still broken. Both are matched here, so one pass repairs both.
//
// The match is exactly at the ceiling, never over: the old clip truncated to the
// ceiling and added nothing, so a longer field cannot have come from it, and
// anything shorter was never touched. That makes the ceiling an exact fingerprint
// of the damage rather than a guess, which is the difference between repairing a
// few rows and rewriting all of them.
func (s *Store) TruncatedCardCandidates(ctx context.Context, ceiling int) ([]TruncatedCardCandidate, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT c.id::text, c.name, c.owner_source,
		        c.description, c.personality, c.scenario, c.first_mes, c.mes_example,
		        coalesce(array_length(c.alternate_greetings, 1), 0)
		 FROM characters c
		 WHERE c.user_id IS NOT NULL
		   AND ( length(c.description) = $1
		      OR length(c.personality) = $1
		      OR length(c.scenario)    = $1
		      OR length(c.first_mes)   = $1
		      OR length(c.mes_example) = $1
		      OR EXISTS (
		           SELECT 1 FROM conversations v
		           JOIN messages m ON m.conversation_id = v.id
		           WHERE v.character_id = c.id
		             AND v.kind = 'direct'
		             AND v.archived_at IS NULL
		             AND m.role = 'assistant'
		             AND length(m.content) = $1
		             AND (SELECT count(*) FROM messages x
		                   WHERE x.conversation_id = v.id) = 1 ) )
		 ORDER BY c.name`,
		ceiling)
	if err != nil {
		return nil, fmt.Errorf("truncated card candidates: %w", err)
	}
	defer rows.Close()
	out := []TruncatedCardCandidate{}
	for rows.Next() {
		var c TruncatedCardCandidate
		if err := rows.Scan(&c.ID, &c.Name, &c.OwnerSource, &c.Description,
			&c.Personality, &c.Scenario, &c.FirstMes, &c.MesExample,
			&c.AlternateGreetings); err != nil {
			return nil, fmt.Errorf("truncated candidate scan: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ApplyCardTextRefresh writes re-read card prose onto one character.
//
// Lengthens only, field by field, for the same reason the tool does: a shorter
// upstream copy means the source changed or answered partially, and replacing a
// good stored row with either would destroy work there is no way to recover.
func (s *Store) ApplyCardTextRefresh(ctx context.Context, characterID string, card RemoteCard) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE characters SET
		   description  = CASE WHEN length($2) > length(description)  THEN $2 ELSE description END,
		   personality  = CASE WHEN length($3) > length(personality)  THEN $3 ELSE personality END,
		   scenario     = CASE WHEN length($4) > length(scenario)     THEN $4 ELSE scenario END,
		   first_mes    = CASE WHEN length($5) > length(first_mes)    THEN $5 ELSE first_mes END,
		   mes_example  = CASE WHEN length($6) > length(mes_example)  THEN $6 ELSE mes_example END,
		   alternate_greetings = CASE
		     WHEN coalesce(array_length(alternate_greetings, 1), 0) = 0
		          AND coalesce(array_length($7::text[], 1), 0) > 0
		     THEN $7::text[] ELSE alternate_greetings END
		 WHERE id = $1`,
		characterID,
		strings.TrimSpace(card.Description),
		strings.TrimSpace(card.Personality),
		strings.TrimSpace(card.Scenario),
		strings.TrimSpace(card.FirstMes),
		strings.TrimSpace(card.MesExample),
		card.AlternateGreetings)
	if err != nil {
		return fmt.Errorf("apply card text refresh: %w", err)
	}
	return nil
}

// RepairSeededGreetings rewrites opening scenes that were seeded from text which
// has since been repaired.
//
// A chat created while the card was clipped holds the clipped scene as its first
// message, so fixing the card alone leaves every conversation that already exists
// still showing an opening that stops mid-sentence.
//
// The match is deliberately narrow. The message must be the only message in its
// conversation, be an assistant turn, and its content must be exactly the first
// `ceiling` characters of the repaired greeting. That is the precise signature of
// "seeded from a truncated card", so a conversation anyone has actually spoken in
// is never rewritten.
func (s *Store) RepairSeededGreetings(ctx context.Context, characterID, greeting string, ceiling int) (int64, error) {
	greeting = strings.TrimSpace(greeting)
	if greeting == "" {
		return 0, nil
	}
	if len([]rune(greeting)) <= ceiling {
		// Nothing was ever clipped from this greeting.
		return 0, nil
	}
	prefix := string([]rune(greeting)[:ceiling])

	tag, err := s.pool.Exec(ctx,
		`UPDATE messages m SET content = $3
		 FROM conversations v
		 WHERE m.conversation_id = v.id
		   AND v.character_id = $1
		   AND v.kind = 'direct'
		   AND m.role = 'assistant'
		   AND m.content = $2
		   AND (SELECT count(*) FROM messages x WHERE x.conversation_id = v.id) = 1`,
		characterID, prefix, greeting)
	if err != nil {
		return 0, fmt.Errorf("repair seeded greeting: %w", err)
	}
	return tag.RowsAffected(), nil
}
