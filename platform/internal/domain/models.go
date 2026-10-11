// Package domain holds the core types shared across services.
//
// Coin amounts are always int64 minor units (1 coin = 1 unit; no floating
// point anywhere in the ledger) so balances are exactly auditable.
package domain

import "time"

// Tier identifies a user's plan. Free is the ad-supported default.
type Tier string

const (
	TierFree     Tier = "free"
	TierTemporal Tier = "temporal"
	TierPower    Tier = "power"
)

// User is an account.
type User struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	// Username is the name characters call the reader, substituted for {{user}}.
	// Distinct from DisplayName, which is the interface-facing label and was
	// historically defaulted to the email address.
	Username     *string
	DisplayName  string `json:"display_name"`
	PasswordHash string `json:"-"`
	Tier         Tier   `json:"tier"`
	Coins        int64  `json:"coins"`
	GeoTier      string `json:"geo_tier"`
	StoreCountry string `json:"store_country"`

	// Consent is recorded rather than inferred (plan WS8 §2). ConsentTraining is
	// false unless the owner actively agreed, and ConsentVersion says which
	// wording they agreed to -- consent to an unstated notice is not consent.
	// ConsentAt is cleared on withdrawal so no timestamp implies a live agreement.
	ConsentTraining bool       `json:"consent_training"`
	ConsentVersion  *string    `json:"consent_version"`
	ConsentAt       *time.Time `json:"consent_at"`
	// Region is where the owner is, which determines whether the notice is
	// opt-in (EU/UK) or notice-and-opt-out (much of the US).
	Region string `json:"region"`
	// AgeVerified gates eligibility for anything age-restricted. The plan
	// excludes unverified accounts from model training data entirely.
	AgeVerified bool `json:"age_verified"`

	// Onboarding attestation (account-farming defense). New accounts start
	// with CoinEarningBlocked set by the registration handlers until a
	// clean attestation clears it; established rows default open.
	CoinEarningBlocked bool   `json:"coin_earning_blocked"`
	RiskScore          int    `json:"risk_score"`
	AttestationFlags   string `json:"attestation_flags"`
	RegistrationIPHash string `json:"-"`
	// Suspended is the account-level kill switch (strike enforcement).
	// Suspended accounts cannot log in, earn, or chat; sessions revoked.
	Suspended bool `json:"suspended"`
	// AgeHold is the escalated underage hold (18+ enforcement): earning
	// AND bot creation freeze, but sessions, chat, and appeals stay open
	// so the heavy monitor has behavior to judge. Harsher than
	// CoinEarningBlocked, milder than Suspended.
	AgeHold      bool       `json:"age_hold"`
	AgeHoldSince *time.Time `json:"age_hold_since,omitempty"`
	// Role is the operator role. Plain accounts are 'user'; reviewers
	// decide appeals. Promoted by direct UPDATE only, never by signup.
	Role string `json:"role"`
	// TosAgreedAt records when the owner accepted the ToS/Privacy/AUP.
	// NULL for accounts predating the signup gate (accepted under prior
	// terms). PolicyVersion names the text that was shown.
	TosAgreedAt   *time.Time `json:"tos_agreed_at,omitempty"`
	PolicyVersion *string    `json:"policy_version,omitempty"`
	// EmailVerifiedAt records when the owner proved receipt at the
	// account address. NULL means self-asserted only: nothing may be
	// *sent* there (appeal outcomes especially) until this is set.
	EmailVerifiedAt *time.Time `json:"email_verified_at,omitempty"`

	CreatedAt time.Time `json:"created_at"`
}

// ConversationKind controls whether a conversation has at most one character
// or an explicit participant list.
const (
	ConversationDirect = "direct"
	ConversationGroup  = "group"
)

// Conversation groups messages with an optional character.
//
// kind is "direct" for the historical one-assistant shape and "group" for a
// room with an explicit participant set. Direct conversations keep using
// CharacterID; group conversations keep it empty and use CharacterIDs instead,
// so there is never an ambiguity between "the one character" and "one of the
// characters".
type Conversation struct {
	ID           string    `json:"id"`
	UserID       string    `json:"user_id"`
	CharacterID  *string   `json:"character_id,omitempty"`
	CharacterIDs []string  `json:"character_ids,omitempty"`
	Kind         string    `json:"kind"`
	Title        string    `json:"title"`
	Model        string    `json:"model"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`

	// Lineage. A character can carry several independent storylines: a soft
	// reset starts one at first_mes, a branch replays history up to a message
	// and then diverges. Parent is the conversation this one came from, and
	// Root is the conversation that started the whole tree, so the chat list
	// can group a storyline without walking the parents every render.
	ParentConversationID *string `json:"parent_conversation_id,omitempty"`
	BranchRootID         *string `json:"branch_root_id,omitempty"`
	BranchedAtMessageID  *string `json:"branched_at_message_id,omitempty"`
	BranchLabel          string  `json:"branch_label,omitempty"`

	// OpeningSeed varies which of a card's alternate greetings a new
	// conversation opens on. Empty means first_mes, the canonical opener, which
	// is what a first open wants. A reset sets it so repeated resets walk through
	// the alternates instead of landing on the same line every time.
	//
	// Not part of the wire shape: this is an instruction to the store about how
	// to build the room, not something a client sends or reads.
	OpeningSeed string `json:"-"`
}

// ConverseParticipant is one character in a group conversation.
type ConversationParticipant struct {
	CharacterID string    `json:"character_id"`
	Position    int       `json:"position"`
	CreatedAt   time.Time `json:"created_at"`
}

// Role is a chat message author.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
)

// Message is one persisted turn.
//
// AuthorUserID is the account that wrote a human turn. CharacterID names the
// persona that wrote an assistant turn; direct conversations can infer it from
// the conversation, but group turns cannot. Soft deletion is a tombstone rather
// than a purge: the owner can still see that a row existed, auditors keep it,
// and readers never receive it.
type Message struct {
	ID               string     `json:"id"`
	ConversationID   string     `json:"conversation_id"`
	AuthorUserID     *string    `json:"author_user_id,omitempty"`
	CharacterID      *string    `json:"character_id,omitempty"`
	Role             Role       `json:"role"`
	Content          string     `json:"content"`
	ReplyToMessageID *string    `json:"reply_to_message_id,omitempty"`
	Replies          []string   `json:"replies,omitempty"`
	ClientNonce      *string    `json:"-"`
	Model            string     `json:"model,omitempty"`
	InputTokens      int        `json:"input_tokens"`
	OutputTokens     int        `json:"output_tokens"`
	EditedAt         *time.Time `json:"edited_at,omitempty"`
	VariantGroup     *string    `json:"variant_group,omitempty"`
	SupersededAt     *time.Time `json:"-"`
	Pinned           bool       `json:"pinned"`
	PinnedAt         *time.Time `json:"pinned_at,omitempty"`
	DeletedAt        *time.Time `json:"-"`
	CreatedAt        time.Time  `json:"created_at"`
}

// LedgerEntry is an append-only coin movement. Rows are never updated or
// deleted; corrections are new compensating entries (WS4 auditability).
type LedgerEntry struct {
	ID         string    `json:"id"`
	UserID     string    `json:"user_id"`
	Delta      int64     `json:"delta"`
	Balance    int64     `json:"balance"`
	Reason     string    `json:"reason"`
	Source     string    `json:"source"`
	GeoTier    string    `json:"geo_tier"`
	Multiplier float64   `json:"multiplier"`
	RefID      *string   `json:"ref_id,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

// Ledger reasons.
const (
	LedgerAdReward     = "ad_reward"
	LedgerStreakBonus  = "streak_bonus"
	LedgerShareBonus   = "share_bonus"
	LedgerHeavyTurn    = "heavy_turn"
	LedgerBeyondCap    = "beyond_cap"
	LedgerGroupTurn    = "group_turn"
	LedgerSubscription = "subscription"
	LedgerAdminAdjust  = "admin_adjust"
	// LedgerCoinPurchase is the reason for coins bought with money. Coins are
	// purchased rather than earned by watching ads, because a display ad network
	// cannot verify a completed view and rewarding views of one violates the
	// network's incentivised-traffic policy.
	LedgerCoinPurchase = "coin_purchase"
	// LedgerTurn is the reason for a metered turn that carries no premium.
	// Kept in the vocabulary so every ledger row maps to a known constant.
	LedgerTurn = "turn"
)

// DailyUsage tracks per-day turn consumption for the soft cap (WS4).
type DailyUsage struct {
	UserID          string `json:"user_id"`
	Day             string `json:"day"`
	TurnsUsed       int    `json:"turns_used"`
	HeavyTurnsUsed  int    `json:"heavy_turns_used"`
	CheckpointsSeen int    `json:"checkpoints_seen"`
	SessionBudget   int    `json:"session_budget"`
}

// MemoryCard is an L2/L3 memory node surfaced in the Memory Cards UI (WS2).
//
// The bi-temporal and slot fields are not decoration. memory_cards_slot_active
// enforces at most one active value per (user, character, slot), and a writer
// that leaves SlotKey empty is silently excluded from that invariant -- which
// is how contradictory "current" facts end up side by side. Store.
// UpsertMemoryCard therefore refuses an L3 triple with no slot rather than
// letting a caller bypass it silently.
//
// Slot derivation (which phrasings collapse onto one slot) lives in
// memory-worker/relations.py. It is deliberately not reimplemented here: two
// canonicalisation implementations would drift.
type MemoryCard struct {
	ID              string     `json:"id"`
	UserID          string     `json:"user_id"`
	CharacterID     *string    `json:"character_id,omitempty"`
	ConversationID  *string    `json:"conversation_id,omitempty"`
	Layer           string     `json:"layer"` // L2 semantic | L3 temporal
	Kind            string     `json:"kind"`  // fact | summary | trait | triple
	Subject         string     `json:"subject"`
	Predicate       string     `json:"predicate,omitempty"`
	Object          string     `json:"object,omitempty"`
	Content         string     `json:"content"`
	Confidence      float64    `json:"confidence"`
	IsActive        bool       `json:"is_active"`
	Pinned          bool       `json:"pinned"`
	PinnedAt        *time.Time `json:"pinned_at,omitempty"`
	SourceMessageID *string    `json:"source_message_id,omitempty"`
	SupersedesID    *string    `json:"supersedes_id,omitempty"` // set on the newer card
	SupersededBy    *string    `json:"superseded_by,omitempty"` // set on the card it replaced
	SlotKey         string     `json:"slot_key,omitempty"`
	ObjectKey       string     `json:"object_key,omitempty"` // normalised by the caller; see UpsertMemoryCard
	MultiValued     bool       `json:"multi_valued"`
	ValidFrom       time.Time  `json:"valid_from"`
	ValidTo         *time.Time `json:"valid_to,omitempty"`
	ObservedAt      time.Time  `json:"observed_at"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// Character is a roleplay persona the user can talk to.
//
// OwnerSource records where the card came from ("third_party", "import", a
// specific importer name) and ContentHash is a digest of the source card so a
// re-import updates in place instead of duplicating.
type Character struct {
	ID                      string    `json:"id"`
	UserID                  string    `json:"user_id,omitempty"`
	Name                    string    `json:"name"`
	Creator                 string    `json:"creator"`
	Description             string    `json:"description"`
	Personality             string    `json:"personality"`
	Scenario                string    `json:"scenario"`
	FirstMes                string    `json:"first_mes"`
	MesExample              string    `json:"mes_example,omitempty"`
	AlternateGreetings      []string  `json:"alternate_greetings,omitempty"`
	SystemPrompt            string    `json:"system_prompt,omitempty"`
	PostHistoryInstructions string    `json:"post_history_instructions,omitempty"`
	Tags                    []string  `json:"tags"`
	AvatarURL               string    `json:"avatar_url"`
	ContentRating           string    `json:"content_rating"`
	Lorebook                string    `json:"lorebook,omitempty"`
	OwnerSource             string    `json:"owner_source"`
	Visibility              string    `json:"visibility"`
	Discoverable            bool      `json:"discoverable"`
	DiscoveryState          string    `json:"discovery_state"`
	SamplePrompts           []string  `json:"sample_prompts,omitempty"`
	UseCount                int64     `json:"use_count"`
	ContentHash             string    `json:"-"`
	CreatedAt               time.Time `json:"created_at"`
}

// AdCheckpoint is a payable ad break (Phase 5).
//
// One live checkpoint per user, enforced by a partial unique index; completing
// one is a state transition guarded in SQL so a replay cannot pay twice.
type AdCheckpoint struct {
	ID          string     `json:"id"`
	UserID      string     `json:"user_id"`
	DueAt       time.Time  `json:"due_at"`
	State       string     `json:"state"` // due | completed | expired | skipped
	RewardCoins int64      `json:"reward_coins"`
	RewardTurns int        `json:"reward_turns"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

// AdRewardRecord is one completed checkpoint plus its impression evidence,
// which is what a publisher reports to an ad network.
type AdRewardRecord struct {
	CheckpointID    string     `json:"checkpoint_id"`
	DueAt           time.Time  `json:"due_at"`
	CompletedAt     *time.Time `json:"completed_at,omitempty"`
	RewardCoins     int64      `json:"reward_coins"`
	RewardTurns     int        `json:"reward_turns"`
	Network         string     `json:"network"`
	ViewableRatio   float64    `json:"viewable_ratio"`
	ViewableSeconds int        `json:"viewable_seconds"`
	CreativeID      string     `json:"creative_id"`
	HasImpression   bool       `json:"has_impression"`
}

// UsageSnapshot is the client-facing view of the gate (WS4 §2).
type UsageSnapshot struct {
	Day             string `json:"day"`
	TurnsUsed       int    `json:"turns_used"`
	DailyCap        int    `json:"daily_cap"`
	HeavyTurnsUsed  int    `json:"heavy_turns_used"`
	SessionBudget   int    `json:"session_budget"`
	CheckpointsSeen int    `json:"checkpoints_seen"`
	Coins           int64  `json:"coins"`
	GeoTier         string `json:"geo_tier"`
	QuietHours      bool   `json:"quiet_hours"`
	Tier            Tier   `json:"tier"`
}

// GateDecision is the result of evaluating the gate for one turn.
type GateDecision struct {
	Allowed    bool   `json:"allowed"`
	Reason     string `json:"reason"`
	CostCoins  int64  `json:"cost_coins"`
	NeedsAd    bool   `json:"needs_ad"`
	QuietHours bool   `json:"quiet_hours"`
}
