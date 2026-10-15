// Package config loads runtime configuration from the environment.
//
// Every external dependency is selected here, so the mock/real split is a
// configuration concern rather than a code change (see internal/adapters).
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// devSecret is the fallback token secret used only for local development.
const devSecret = "dev-insecure-secret-change-me"

// Config is the fully-resolved service configuration.
type Config struct {
	Addr  string
	DBURL string
	// TLSCertFile/TLSKeyFile let the service terminate TLS itself so it
	// can fingerprint ClientHellos (JA3/JA4) for the quarantine worker.
	// Empty (the default) serves plaintext loopback like before: the
	// edge proxy terminates TLS out there and handshake bytes never
	// reach this process, so no fingerprints exist to capture. Only set
	// these when clients negotiate TLS directly with this listener;
	// fingerprints behind a terminating proxy describe the proxy.
	TLSCertFile string
	TLSKeyFile  string
	// TrainingDSN is the WS13 training store: a *separate database* from DBURL.
	//
	// Separate rather than a second schema on purpose. A schema in the same
	// database shares its connections and its backup, and any role that can read
	// a training row can reach the join that identifies it. The plan asks for "no
	// join keys to the account database", and that is only enforceable if the
	// two are not reachable from each other at all.
	TrainingDSN string
	// TrainingPepper keys the rotating pseudonymous subject HMAC.
	//
	// Required whenever TrainingDSN is set. Without it a subject is a plain hash
	// of a user id, which is reversible by enumerating the id space -- so the
	// service refuses to open the store rather than writing rows that look
	// de-identified and are not.
	TrainingPepper string
	// TrainingEnabled gates capture. Off by default: writing somebody's chats to
	// a second store has to be a decision someone made, not a consequence of
	// deploying.
	TrainingEnabled bool
	BaseURL         string

	// Adapters: "mock" or a real implementation name.
	AdNetwork string
	Payments  string
	Geo       string
	ModelBack string

	// Model routing.
	ModelBackendURL string
	// ModelKeepAlive holds a model resident after each request. Evicting the
	// weights evicts the cached prefix with them, so the static card and system
	// prompt are re-prefilled on every turn.
	ModelKeepAlive string
	ModelDefault   string
	ModelHeavy     []string

	// Remote model backend settings. Only used when ModelBack is an
	// OpenAI-compatible provider (a GPU box or a hosted endpoint).
	ModelAPIKey string
	// ModelProviderName replaces the requested model id upstream, so an internal
	// alias can be backed by a provider's own model id.
	ModelProviderName string
	// ModelExtendedSampler allows the llama.cpp/vLLM sampling fields on the wire.
	ModelExtendedSampler bool
	ModelTimeout         time.Duration

	// ModelContextTokens is the context window the transcript budget assumes.
	//
	// It is deliberately a deployment setting rather than something read from
	// the backend: the window the backend actually serves is the one the model
	// was created with, and assuming the larger of "advertised" and "served"
	// would overflow on the local models this ships with. Undershooting costs a
	// little context; overshooting costs the opening message.
	ModelContextTokens int

	// ModelAllow is the authoritative list of models this service will serve.
	//
	// It must come from configuration, NOT from whatever the inference backend
	// happens to advertise: the aliases are created over base Ollama tags, so
	// the backend's list contains the base tags too, and the coin gate
	// classifies "heavy" by exact alias match. Deriving the allowlist from the
	// backend therefore let a caller name the base tag behind a paid alias and
	// get identical heavy inference for free.
	//
	// Defaults to the default plus the heavy list.
	ModelAllow []string

	// Usage gate defaults (WS4). All are server-side tunables.
	DailyTurnCap     int
	CheckpointEvery  int
	HeavyTurnCost    int64
	GroupTurnCost    int64
	CoinPerAdBase    int64
	QuietHoursEnable bool
	QuietHoursUTC    string
	// QuietHoursFile points at the detector's published verdict. Empty
	// disables load-based detection and falls back to the flag alone.
	QuietHoursFile string
	// QuietHoursMaxAge is how stale that verdict may be before the window
	// closes. Past it the window shuts, because a detector that stopped
	// running must not leave unlimited turns switched on.
	QuietHoursMaxAge time.Duration

	// Coin earn limits. Streak is once per day; share is capped per day.
	// Without these, `POST /api/me/coins/earn` was an unlimited mint button.
	StreakBonus    int64
	ShareBonus     int64
	ShareEarnLimit int
	// ImportDailyLimit caps card imports per user per day. Imports are
	// authenticated but were otherwise unthrottled, which is a cost, a way to
	// fill the catalog with copies, and a way to hammer provider APIs hard
	// enough to get the deployment blocked.
	ImportDailyLimit int

	// AdEarnLimit caps verified rewarded views per day. Token single-use alone
	// is not a cap: tokens are cheap to mint (POST /api/me/ads/issue) and each
	// one redeems once, so an uncapped ad path is a coin faucet. Coins buy the
	// heavy-model bypass, so the faucet defeats the whole economy.
	AdEarnLimit int
	// MemoryQuotaBytes is the free stored-memory allowance per account
	// (WS-C meter). Past it, MemoryOverageBlock-sized blocks cost
	// MemoryOveragePrice coins each; unaffordable writes defer.
	MemoryQuotaBytes    int64
	MemoryOverageBlock  int64
	MemoryOveragePrice  int
	// AdEarnEnabled gates the watch-an-ad-to-earn path.
	//
	// Off by default. A display network (AdSense) has no rewarded format, so
	// there is no completion event to verify and no server callback to credit
	// against -- keeping the path live would mean trusting a client assertion
	// that an ad was watched, which is exactly the faucet this cap was added to
	// close. It stays available for a future rewarded-video network.
	AdEarnEnabled bool
	// AdCheckpointsEnabled gates the mid-session ad checkpoint (WS11).
	//
	// Off by default for the same reason: the checkpoint exists to trade a
	// completed ad for a block of turns, and without a completable rewarded
	// format it can only ever lock a user's input for nothing.
	AdCheckpointsEnabled bool
	// CoinPacks is the price list for buying coins, keyed by pack id.
	CoinPacks    map[string]CoinPack
	CoinCurrency string
	// RP sampling overrides.
	//
	// The per-model presets in internal/api/sampling.go were hardcoded, so tuning
	// the roleplay models meant editing Go and rebuilding the service. These let the
	// values be set per deployment.
	RP samplingConfig

	// SubscriptionsEnabled gates paid tier upgrades.
	//
	// Off by default, and the mirror of CoinsEnabled, which already had this
	// gate. Its absence was a live paywall bypass: with the mock payment adapter
	// configured, POST /api/me/subscription returned a subscription id and the
	// handler wrote the tier unconditionally, so anybody could self-upgrade to
	// Temporal Memory -- which the gate treats as unlimited, heavy models at zero
	// coin cost. No money changed hands at any point.
	SubscriptionsEnabled bool

	// CoinsEnabled gates coin purchases. Off by default because the payment
	// adapter is a mock until a real processor is configured.
	CoinsEnabled bool

	// Checkpoint reward (Phase 5). Separately tunable from the ad payout so the
	// reward for watching stays under our control rather than tracking whatever
	// an ad network happens to pay this week.
	CheckpointRewardCoins int64
	CheckpointRewardTurns int

	// Rate limiting, requests per window per client identity.
	AuthRateLimit  int
	AuthRateWindow time.Duration
	APIRateLimit   int
	APIRateWindow  time.Duration

	// ModelAllowEnforce rejects models the backend does not advertise, rather
	// than passing them through to inference.
	ModelAllowEnforce bool
	ModelAllowTTL     time.Duration

	// Memory recall (vector search + cross-encoder rerank).
	//
	// EmbedURL/RerankURL point at the llama.cpp sidecars. They are separate
	// settings rather than one "backend" because they are separate services on
	// separate ports, and because Ollama can serve embeddings but has no rerank
	// endpoint at all -- so the two really can fail independently.
	//
	// RecallCandidates is the vector-search depth; RecallFinal is how many cards
	// reach the prompt. Candidates must exceed Final, or the reranker has
	// nothing to reorder. Defaults (20 -> 5) are the measured operating point.
	EmbedURL string
	// EmbedBackend selects which embedder produced the vectors already in
	// memory_embeddings: "ollama" (nomic, 768 dims) or "sidecar"
	// (Qwen3-Embedding, 1024 dims). This must match the stored column width or
	// every recall errors on the cast, so it is explicit rather than inferred.
	EmbedBackend     string
	EmbedModel       string
	RerankURL        string
	RetrievalTimeout time.Duration
	RecallCandidates int
	RecallFinal      int
	// DecisionURL points at the Laya /v1/systemone sidecar (shadow mode:
	// log-only, never load-bearing). Empty disables shadow queries.
	DecisionURL string
	// ClassifyURL points at the general encoder sidecar feeding the
	// in-process profiling heads. Empty disables model-backed heads,
	// leaving the heuristic profiler running.
	ClassifyURL string
	// AgeClassURL points at the shadow laya-age service (:8095).
	// Log-only: verdicts land in age_shadow_verdicts; no route reads
	// them for enforcement. Empty disables shadow scoring.
	AgeClassURL string
	// AgeVisionURL points at the age-assurance sidecar (:8096) used by
	// the minor express-appeal flow. Empty (or unreachable) routes
	// minor appeals to the human lane instead of failing them.
	AgeVisionURL string
	// AdminEmails names bootstrap admin accounts for the reviewer
	// portal. When no admin exists yet, one of these addresses may
	// perform the first promotion; afterwards promotion is admin-only.
	AdminEmails []string

	// WebAppEnable serves the embedded single-page app on the same origin as
	// the API, so the browser client needs no CORS allowlist entry.
	WebAppEnable bool

	// CORSOrigins is an explicit browser-origin allowlist, comma separated.
	// Empty (the default) means no browser origin is accepted, which is the
	// right posture for a loopback-only deployment where the only clients are
	// curl and SillyTavern's own server-side fetch.
	CORSOrigins string

	// Token signing for session tokens.
	TokenSecret []byte
	TokenTTL    time.Duration

	RequestTimeout time.Duration
	LogLevel       string

	Linkvertise LinkvertiseConfig

	// DevicesDSN is the anti-abuse device store: a *separate database*
	// like the training one. Device fingerprints must not live alongside
	// the accounts they describe, or any read of a fingerprint row can
	// reach the join that identifies it. Empty disables device
	// correlation (registration and attestation carry on without it).
	DevicesDSN string
	// ReviewDSN is the human-review copy store: snapshots of automated
	// bans, labeled by pipeline, for reviewer verdicts. Separate
	// database like devices and training. Empty disables review copies
	// (suspensions still execute; the receipt is lost, so deployments
	// should provision it).
	ReviewDSN string
	// GeoASNCSV is the path to the operator-supplied ASN range CSV
	// (cidr,asn,org,country,lat,lon,datacenter,proxy) backing Tier-2
	// velocity analysis. Empty disables lookups: every consumer
	// abstains, and quarantine rows keep zero coordinates.
	GeoASNCSV string
	// RedisURL carries inspection jobs (Redis Streams): login pushes
	// one wake-up per quarantined session. Empty disables the stream;
	// the hourly database sweep remains the backstop.
	RedisURL string
	// RabbitMQURL carries enforcement events (topic exchange): holds,
	// releases, waves, verdicts. Empty disables notifications; the
	// database receipts are unaffected.
	RabbitMQURL string
	// SMTP carries account-address mail (verification links, appeal
	// outcomes) through an operator relay. Host empty disables sending
	// entirely: the outbox queues but never drains, and verdicts stay
	// in-app only. Password arrives via file, never the Nix store.
	SMTPHost string
	SMTPPort int
	SMTPUser string
	SMTPPass string
	SMTPFrom string
	// EnforcementMode drives the v2 wave pipeline: "observe" records
	// cases and would-be bans without executing; "enforce" executes.
	// Default enforce: waves are auto-approved by design, and review
	// copies plus the appeal lifecycle are the safety net, not a
	// pre-fire gate.
	EnforcementMode string
	// WaveDelayHours tunes wave cadence. The scoring safety invariants
	// (case floor, family floor) are code constants, not knobs: no
	// deployment should be able to configure a single-signal ban.
	WaveDelayHours int
	// SuspendDryRun is the emergency kill-switch for the legacy
	// immediate-lane suspension. Default off: enforcement is live, and
	// the appeal lifecycle (not a pre-fire gate) is the remedy for a
	// wrong call. Set back to true to stop immediate suspensions while
	// keeping strike recording.
	SuspendDryRun bool
	// AgeHoldSLAHours is the reviewer clock for escalated underage
	// holds: a hold no reviewer touches within this long suspends with
	// reason age_hold_expired (appealable through the normal lifecycle).
	// Default 168 (7 days).
	AgeHoldSLAHours int
	// AgeModelEnforce releases the fine-tuned minor-likelihood
	// classifier from shadow mode: high-confidence verdicts place the
	// (reversible) age hold, mid-band verdicts emit age-family flags,
	// everything else stays log-only. Published as Privacy Policy
	// v2026.8 §44 before enabling.
	AgeModelEnforce bool
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// secretFrom reads a secret from the file named by fileKey, falling back to the
// literal variable in key.
//
// A missing or unreadable file is an empty secret rather than a fatal error: the
// caller decides whether a missing secret matters, and for the training pepper it
// does -- the store refuses to open without one -- so the failure surfaces where
// the consequence is.
func secretFrom(fileKey, key string) string {
	if path := os.Getenv(fileKey); path != "" {
		if b, err := os.ReadFile(path); err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	return env(key, "")
}

// samplingConfig holds the roleplay sampling overrides.
//
// A zero field means "leave the built-in preset alone" rather than "use zero",
// because temperature 0 is a meaningful sampling setting rather than an absence --
// so a deployment that wants deterministic output sets it by editing the preset,
// and this file stays a knob for the values that are genuinely optional.
type samplingConfig struct {
	Temperature      float64
	TopP             float64
	TopK             int
	MinP             float64
	TypicalP         float64
	RepeatPenalty    float64
	RepeatLastN      int
	PresencePenalty  float64
	FrequencyPenalty float64
	MaxTokens        int
}

// HasAny reports whether any override was supplied, so a deployment that set none
// is left entirely on the built-in presets.
func (c samplingConfig) HasAny() bool {
	return c.Temperature != 0 || c.TopP != 0 || c.TopK != 0 || c.MinP != 0 ||
		c.TypicalP != 0 || c.RepeatPenalty != 0 || c.RepeatLastN != 0 ||
		c.PresencePenalty != 0 || c.FrequencyPenalty != 0 || c.MaxTokens != 0
}

// envFloat reads a float, treating an unparseable value as absent rather than
// as zero -- a typo in a sampling override should not silently become "temperature
// 0", which is a real and very different sampling setting.
func envFloat(key string, def float64) float64 {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return def
	}
	return f
}

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

// envDuration parses a Go duration string, e.g. "5s". Unparseable values fall
// back to the default rather than failing startup, matching envInt.
func envDuration(key string, def time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}

func envInt64(key string, def int64) int64 {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n
		}
	}
	return def
}

func envBool(key string, def bool) bool {
	if v := os.Getenv(key); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return def
}

func envList(key string, def []string) []string {
	if v := os.Getenv(key); v != "" {
		parts := strings.Split(v, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if s := strings.TrimSpace(p); s != "" {
				out = append(out, s)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return def
}

// Load builds a Config from the environment, applying defaults suitable for
// local development (mock adapters, loopback Postgres).
func Load() (*Config, error) {
	secret := env("PLATFORM_TOKEN_SECRET", "")
	if secret == "" {
		// A stable dev-only fallback keeps local iteration painless. In any
		// real deployment this MUST be set or tokens are forgeable.
		secret = "dev-insecure-secret-change-me"
	}

	// A stable dev-only fallback keeps local iteration painless. Any real
	// deployment must set PLATFORM_DEV_INSECURE_SECRET=false, which turns a
	// missing secret into a hard startup failure instead of forgeable tokens.
	if secret == devSecret && !envBool("PLATFORM_DEV_INSECURE_SECRET", true) {
		return nil, fmt.Errorf("PLATFORM_TOKEN_SECRET must be set when PLATFORM_DEV_INSECURE_SECRET=false")
	}

	defaultModel := env("PLATFORM_MODEL_DEFAULT", "lightweight")
	heavyModels := envList("PLATFORM_MODEL_HEAVY", []string{"storyweaver", "empath"})
	// Priced but outside the heavy tier. "assistant" is the literal,
	// instruction-following slot (formerly the RP default); it is kept because
	// transcribing without embellishing is a genuinely different strength from
	// the RP slot, not because it is a fallback.
	extraModels := envList("PLATFORM_MODEL_EXTRA", []string{"assistant"})

	// Default the allowlist to what we price: the default model, the heavy tier
	// and the extra priced tier. Anything else has to be named explicitly.
	defaultAllow := append(append([]string{defaultModel}, heavyModels...), extraModels...)

	c := &Config{
		Addr:        env("PLATFORM_ADDR", "127.0.0.1:8088"),
		DBURL:       env("PLATFORM_DB_URL", "postgres:///platform?host=/var/run/postgresql"),
		TLSCertFile: env("PLATFORM_TLS_CERT_FILE", ""),
		TLSKeyFile:  env("PLATFORM_TLS_KEY_FILE", ""),
		// Defaults empty: capture stays off until a deployment sets both the DSN
		// and the pepper. TrainingDSN being blank is itself the off switch.
		TrainingDSN: env("PLATFORM_TRAINING_DB_URL", ""),
		// A file path is the normal way to supply the pepper, so the secret never
		// appears in the process environment where anything running as the same
		// user can read it. The literal variable is still accepted for local runs.
		TrainingPepper:  secretFrom("PLATFORM_TRAINING_PEPPER_FILE", "PLATFORM_TRAINING_PEPPER"),
		TrainingEnabled: env("PLATFORM_TRAINING_ENABLED", "") == "1" || env("PLATFORM_TRAINING_ENABLED", "") == "true",
		BaseURL:         env("PLATFORM_BASE_URL", "http://127.0.0.1:8088"),

		AdNetwork: env("PLATFORM_ADAPTER_ADS", "mock"),
		Payments:  env("PLATFORM_ADAPTER_PAYMENTS", "mock"),
		Geo:       env("PLATFORM_ADAPTER_GEO", "mock"),
		ModelBack: env("PLATFORM_ADAPTER_MODEL", "ollama"),

		ModelBackendURL:      env("PLATFORM_MODEL_URL", "http://127.0.0.1:11434"),
		ModelKeepAlive:       env("PLATFORM_MODEL_KEEP_ALIVE", "10m"),
		EmbedURL:             env("PLATFORM_EMBED_URL", "http://127.0.0.1:8090"),
		EmbedBackend:         env("PLATFORM_EMBED_BACKEND", "ollama"),
		EmbedModel:           env("PLATFORM_EMBED_MODEL", "nomic-embed-text"),
		RerankURL:            env("PLATFORM_RERANK_URL", "http://127.0.0.1:8091"),
		DecisionURL:          strings.TrimSpace(os.Getenv("PLATFORM_DECISION_URL")),
		ClassifyURL:          strings.TrimSpace(os.Getenv("PLATFORM_CLASSIFY_URL")),
		AgeClassURL:          strings.TrimSpace(os.Getenv("PLATFORM_AGECLASS_URL")),
		AgeVisionURL:          strings.TrimSpace(os.Getenv("PLATFORM_AGEVISION_URL")),
		AdminEmails:            envList("PLATFORM_ADMIN_EMAILS", nil),
		RetrievalTimeout:     envDuration("PLATFORM_RETRIEVAL_TIMEOUT", 5*time.Second),
		RecallCandidates:     envInt("PLATFORM_RECALL_CANDIDATES", 20),
		RecallFinal:          envInt("PLATFORM_RECALL_FINAL", 5),
		ModelDefault:         defaultModel,
		ModelContextTokens:   envInt("PLATFORM_MODEL_CONTEXT", 8192),
		ModelAPIKey:          strings.TrimSpace(os.Getenv("PLATFORM_MODEL_API_KEY")),
		ModelProviderName:    strings.TrimSpace(os.Getenv("PLATFORM_MODEL_PROVIDER_NAME")),
		ModelExtendedSampler: envBool("PLATFORM_MODEL_EXTENDED_SAMPLER", true),
		ModelTimeout:         envDuration("PLATFORM_MODEL_TIMEOUT", 10*time.Minute),
		ModelHeavy:           heavyModels,
		ModelAllow:           envList("PLATFORM_MODEL_ALLOW", defaultAllow),

		DailyTurnCap:     envInt("PLATFORM_DAILY_TURN_CAP", 60),
		CheckpointEvery:  envInt("PLATFORM_CHECKPOINT_EVERY", 15),
		HeavyTurnCost:    envInt64("PLATFORM_HEAVY_TURN_COST", 2),
		GroupTurnCost:    envInt64("PLATFORM_GROUP_TURN_COST", 5),
		CoinPerAdBase:    envInt64("PLATFORM_COIN_PER_AD", 10),
		QuietHoursEnable: envBool("PLATFORM_QUIET_HOURS", false),
		QuietHoursUTC:    env("PLATFORM_QUIET_HOURS_UTC", "false"),
		QuietHoursFile:   env("PLATFORM_QUIET_HOURS_FILE", ""),
		QuietHoursMaxAge: time.Duration(envInt("PLATFORM_QUIET_HOURS_MAX_AGE_SEC", 300)) * time.Second,

		StreakBonus:          envInt64("PLATFORM_STREAK_BONUS", 5),
		ShareBonus:           envInt64("PLATFORM_SHARE_BONUS", 15),
		ShareEarnLimit:       envInt("PLATFORM_SHARE_EARN_LIMIT", 3),
		AdEarnLimit:          envInt("PLATFORM_AD_EARN_LIMIT", 3),
		MemoryQuotaBytes:   int64(envInt("PLATFORM_MEMORY_QUOTA_BYTES", 52428800)),
		MemoryOverageBlock: int64(envInt("PLATFORM_MEMORY_OVERAGE_BLOCK_BYTES", 52428800)),
		MemoryOveragePrice: envInt("PLATFORM_MEMORY_OVERAGE_PRICE", 15),
		ImportDailyLimit:     envInt("PLATFORM_IMPORT_DAILY_LIMIT", 50),
		AdEarnEnabled:        envBool("PLATFORM_AD_EARN_ENABLED", false),
		AdCheckpointsEnabled: envBool("PLATFORM_AD_CHECKPOINTS_ENABLED", false),
		CoinsEnabled:         envBool("PLATFORM_COINS_ENABLED", false),
		SubscriptionsEnabled: envBool("PLATFORM_SUBSCRIPTIONS_ENABLED", false),
		RP: samplingConfig{
			Temperature:      envFloat("PLATFORM_RP_TEMPERATURE", 0),
			TopP:             envFloat("PLATFORM_RP_TOP_P", 0),
			TopK:             envInt("PLATFORM_RP_TOP_K", 0),
			MinP:             envFloat("PLATFORM_RP_MIN_P", 0),
			TypicalP:         envFloat("PLATFORM_RP_TYPICAL_P", 0),
			RepeatPenalty:    envFloat("PLATFORM_RP_REPEAT_PENALTY", 0),
			RepeatLastN:      envInt("PLATFORM_RP_REPEAT_LAST_N", 0),
			PresencePenalty:  envFloat("PLATFORM_RP_PRESENCE_PENALTY", 0),
			FrequencyPenalty: envFloat("PLATFORM_RP_FREQUENCY_PENALTY", 0),
			MaxTokens:        envInt("PLATFORM_RP_MAX_TOKENS", 0),
		},
		CoinCurrency: env("PLATFORM_COIN_CURRENCY", "USD"),
		CoinPacks: map[string]CoinPack{
			"small":  newCoinPack("PLATFORM_COIN_PACK_SMALL", 100, 199),
			"medium": newCoinPack("PLATFORM_COIN_PACK_MEDIUM", 550, 499),
			"large":  newCoinPack("PLATFORM_COIN_PACK_LARGE", 1500, 999),
		},

		CheckpointRewardCoins: envInt64("PLATFORM_CHECKPOINT_REWARD_COINS", 10),
		CheckpointRewardTurns: envInt("PLATFORM_CHECKPOINT_REWARD_TURNS", 0),

		AuthRateLimit:  envInt("PLATFORM_AUTH_RATE_LIMIT", 10),
		AuthRateWindow: time.Duration(envInt("PLATFORM_AUTH_RATE_WINDOW_SEC", 300)) * time.Second,
		APIRateLimit:   envInt("PLATFORM_API_RATE_LIMIT", 120),
		APIRateWindow:  time.Duration(envInt("PLATFORM_API_RATE_WINDOW_SEC", 60)) * time.Second,

		WebAppEnable: envBool("PLATFORM_WEBAPP_ENABLE", true),
		CORSOrigins:  env("PLATFORM_CORS_ORIGINS", ""),

		ModelAllowEnforce: envBool("PLATFORM_MODEL_ALLOW_ENFORCE", true),
		ModelAllowTTL:     time.Duration(envInt("PLATFORM_MODEL_ALLOW_TTL_SEC", 60)) * time.Second,

		TokenSecret: []byte(secret),
		TokenTTL:    time.Duration(envInt("PLATFORM_TOKEN_TTL_HOURS", 720)) * time.Hour,

		RequestTimeout: time.Duration(envInt("PLATFORM_REQUEST_TIMEOUT_SEC", 120)) * time.Second,
		LogLevel:       env("PLATFORM_LOG_LEVEL", "info"),

		Linkvertise:   loadLinkvertiseConfig(),
		DevicesDSN:    env("PLATFORM_DEVICES_DB_URL", ""),
		ReviewDSN:     env("PLATFORM_REVIEW_DB_URL", ""),
		GeoASNCSV:     env("PLATFORM_GEOASN_CSV", ""),
		RedisURL:      env("PLATFORM_REDIS_URL", ""),
		RabbitMQURL:   env("PLATFORM_RABBITMQ_URL", ""),
		SMTPHost:      env("PLATFORM_SMTP_HOST", ""),
		SMTPPort:      envInt("PLATFORM_SMTP_PORT", 587),
		SMTPUser:      env("PLATFORM_SMTP_USER", ""),
		SMTPPass:      secretFrom("PLATFORM_SMTP_PASS_FILE", "PLATFORM_SMTP_PASS"),
		SMTPFrom:      env("PLATFORM_SMTP_FROM", ""),
		SuspendDryRun: envBool("PLATFORM_SUSPEND_DRYRUN", false),
		AgeHoldSLAHours: envInt("PLATFORM_AGE_HOLD_SLA_HOURS", 168),
		AgeModelEnforce: envBool("PLATFORM_AGE_MODEL_ENFORCE", false),
		// Enforcement v2: waves. enforce = real wave suspensions, with
		// review copies and appeals as the safety net.
		EnforcementMode: env("PLATFORM_ENFORCEMENT_MODE", "enforce"),
		WaveDelayHours:  envInt("PLATFORM_WAVE_DELAY_HOURS", 96),
	}

	return c, nil
}

// IsHeavyModel reports whether a model is in the coin-gated heavy tier.
func (c *Config) IsHeavyModel(model string) bool {
	name := normaliseModelName(model)
	if name == "" {
		return false
	}
	for _, m := range c.ModelHeavy {
		if normaliseModelName(m) == name {
			return true
		}
	}
	return false
}

// normaliseModelName reduces a model reference to its bare name: lower case,
// without a registry tag or a collection path.
//
// Model ids reach this code in several shapes -- an alias, `name:latest`, a
// fully-qualified pull -- and the cost of a turn must not depend on which one the
// caller happened to use. An exact comparison here is what let a pinned heavy
// model be billed as a cheap one.
func normaliseModelName(model string) string {
	name := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(name, ":"); i > 0 {
		name = name[:i]
	}
	if i := strings.LastIndex(name, "/"); i > 0 {
		name = name[i+1:]
	}
	return strings.TrimSpace(name)
}

// CoinPack is one purchasable bundle. Price is held in minor units so money
// never travels as a float.
type CoinPack struct {
	ID    string `json:"id"`
	Coins int64  `json:"coins"`
	Cents int64  `json:"cents"`
}

// newCoinPack reads a pack's coin amount and price, each overridable by env.
func newCoinPack(prefix string, coins, cents int64) CoinPack {
	return CoinPack{
		ID:    strings.ToLower(strings.TrimPrefix(prefix, "PLATFORM_COIN_PACK_")),
		Coins: envInt64(prefix+"_COINS", coins),
		Cents: envInt64(prefix+"_CENTS", cents),
	}
}
