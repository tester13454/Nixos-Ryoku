// Package api exposes the HTTP surface: auth, usage, coins, chat, memory, and
// the OpenAI-compatible completion endpoint that SillyTavern targets.
//
// The OpenAI-compatible surface is deliberate: it lets an unmodified AGPL
// client (SillyTavern "Chat Completion -> Custom") sit in front of a fully
// proprietary backend, so all gating, coins and memory stay server-side.
package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/mst/charplatform/internal/adapters"
	"github.com/mst/charplatform/internal/adapters/linkvertise"
	"github.com/mst/charplatform/internal/api/stoatcompat"
	"github.com/mst/charplatform/internal/attest"
	"github.com/mst/charplatform/internal/auth"
	"github.com/mst/charplatform/internal/bus"
	"github.com/mst/charplatform/internal/config"
	"github.com/mst/charplatform/internal/devices"
	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/enforcement"
	"github.com/mst/charplatform/internal/feedback"
	"github.com/mst/charplatform/internal/flags"
	"github.com/mst/charplatform/internal/gate"
	"github.com/mst/charplatform/internal/mail"
	"github.com/mst/charplatform/internal/geoasn"
	"github.com/mst/charplatform/internal/ingress"
	"github.com/mst/charplatform/internal/queue"
	"github.com/mst/charplatform/internal/retrieval"
	"github.com/mst/charplatform/internal/review"
	"github.com/mst/charplatform/internal/store"
	"github.com/mst/charplatform/internal/tlsfp"
	"github.com/mst/charplatform/internal/training"
)

type ctxKey string

const (
	ctxUserKey  ctxKey = "user"
	ctxTokenKey ctxKey = "tokenhash"
)

// Server wires dependencies into HTTP handlers.
type Server struct {
	cfg    *config.Config
	store  *store.Store
	auth   *auth.Manager
	gate   *gate.Gate
	ads    adapters.AdPort
	pay    adapters.PaymentPort
	geo    adapters.GeoPort
	models adapters.ModelPort
	log    *slog.Logger
	mux    *http.ServeMux

	// allowlist resolves requested model names against the backend's own list.
	allowlist *modelAllowlist
	// authLimiter throttles unauthenticated credential endpoints.
	authLimiter *Limiter
	// apiLimiter throttles the metered routes for a signed-in caller.
	apiLimiter *Limiter
	// cors answers browser preflights for the first-party clients.
	cors http.Handler
	// memory recalls relevant cards for a turn. Nil when retrieval is disabled
	// or unconfigured, in which case chat simply runs without memory.
	memory *retrieval.Recaller
	// ageVision is the :8096 assurance sidecar for minor express
	// appeals. Nil/unreachable routes those appeals human instead.
	ageVision *retrieval.AgeVision
	// switches is the portal kill-switch board, shared with the facade
	// and the wave engine. Nil overrides: config rules.
	switches *enforcement.Switchboard
	// feedback gates what may be captured for model training (WS13). Nil when the
	// deployment has not configured the training store, which means capture is
	// off rather than broken.
	feedback *feedback.Checker
	// samplingOverride carries deployment-configured generation parameters,
	// applied on top of the per-model presets so a roleplay model can be retuned
	// without a rebuild.
	samplingOverride []samplingOverride
	lvAds            *linkvertise.LinkvertiseAds
	// devices correlates device fingerprints for anti-abuse. Nil when the
	// devices database is not provisioned: every check using it fails
	// open (no correlation) rather than failing the request.
	devices *devices.Store
	// enforcement is the v2 wave engine (Layers 2+3). Non-nil whenever the
	// devices store exists; mode comes from config (observe|enforce).
	enforcement *enforcement.Engine
	// review holds snapshots of automated bans for human verdicts. Nil
	// when the review database is not provisioned: suspensions still
	// execute, but no receipt reaches the reviewer queue.
	review *review.Store
	// turnstile is the busy-hours priority queue for generation
	// turns. Nil (never wired) means every turn takes the standard
	// lane, which is also the idle-hours behavior.
	turnstile *queue.Turnstile
	// compat is the Stoat facade, retained so late-wired stores (review)
	// propagate to it after construction.
	compat *stoatcompat.Facade
	// geoasn resolves IPs to network identity for quarantine Tier 2.
	// Nil when unconfigured: velocity analysis abstains everywhere.
	geoasn *geoasn.DB
	// bus carries inspection wake-ups (Redis) and enforcement events
	// (RabbitMQ). Nil when unconfigured: the database paths stand alone.
	bus *bus.Bus
}

// SetGeoASN wires the ASN range table after construction. Kept out of
// New like the review store: nil only skips geo attribution.
func (s *Server) SetGeoASN(db *geoasn.DB) {
	s.geoasn = db
	if s.compat != nil {
		stoatcompat.SetGeoASN(s.compat, db)
	}
}

// SetBus wires the message bus after construction. Nil (the default) is
// valid: inspection runs on the database sweep and events stay in their
// tables.
func (s *Server) SetBus(b *bus.Bus) {
	s.bus = b
	if s.compat != nil {
		stoatcompat.SetBus(s.compat, b)
	}
}

// Bus exposes the message bus for the background audit consumer in
// main. Nil when brokers are unconfigured.
func (s *Server) Bus() *bus.Bus { return s.bus }

// enqueueInspect pushes one inspection wake-up. Advisory: the worker's
// database sweep resolves the row regardless, so a bus failure only
// costs latency and is logged, never returned.
func (s *Server) enqueueInspect(ctx context.Context, userID, sessionTokenHash string) {
	if s.bus == nil {
		return
	}
	if err := s.bus.EnqueueInspect(ctx, bus.Job{
		UserID: userID, SessionTokenHash: sessionTokenHash,
		EnqueuedAt: time.Now().UTC(),
	}); err != nil && err != bus.ErrDisabled {
		s.log.Warn("inspect wake-up", "err", err)
	}
}

// publishEvent routes one enforcement notification. Notify-only: the
// database receipt is written first and a bus failure never rolls it
// back.
func (s *Server) publishEvent(ctx context.Context, ev bus.Event) {
	if s.bus == nil {
		return
	}
	if err := s.bus.PublishEvent(ctx, ev); err != nil && err != bus.ErrDisabled {
		s.log.Warn("enforcement event", "err", err)
	}
}

// SetReviewStore wires the human-review copy store after construction.
// Kept out of New so the signature -- and every test constructing a
// Server -- stays untouched: a nil review store only skips receipts.
func (s *Server) SetReviewStore(rs *review.Store) {
	s.review = rs
	if s.compat != nil {
		stoatcompat.SetReviewStore(s.compat, rs)
	}
}

// Enforcement exposes the wave engine for the background job runner in
// main. Nil when the devices store is absent (flag-only mode not wired).
func (s *Server) Enforcement() *enforcement.Engine { return s.enforcement }

// New builds the server. The feedback checker is optional: WS13 capture only
// happens when a training store was supplied, and the rest of the service is
// unaffected when it was not.
func New(cfg *config.Config, st *store.Store, am *auth.Manager, g *gate.Gate,
	ads adapters.AdPort, pay adapters.PaymentPort, geo adapters.GeoPort,
	models adapters.ModelPort, log *slog.Logger, trainingStore *training.Store, devicesStore *devices.Store) *Server {
	s := &Server{cfg: cfg, store: st, auth: am, gate: g,
		ads: ads, pay: pay, geo: geo, models: models, log: log, mux: http.NewServeMux(), devices: devicesStore}
	s.feedback = feedback.New(st, trainingStore, cfg.TrainingEnabled && cfg.TrainingDSN != "")
	if cfg.RP.HasAny() {
		r := cfg.RP
		s.samplingOverride = []samplingOverride{
			{r.Temperature, r.Temperature != 0},
			{r.TopP, r.TopP != 0},
			{float64(r.TopK), r.TopK != 0},
			{r.MinP, r.MinP != 0},
			{r.TypicalP, r.TypicalP != 0},
			{r.RepeatPenalty, r.RepeatPenalty != 0},
			{float64(r.RepeatLastN), r.RepeatLastN != 0},
			{r.PresencePenalty, r.PresencePenalty != 0},
			{r.FrequencyPenalty, r.FrequencyPenalty != 0},
			{float64(r.MaxTokens), r.MaxTokens != 0},
		}
	}
	s.lvAds = linkvertise.New(&cfg.Linkvertise, st)
	s.allowlist = newModelAllowlist(cfg.ModelAllow, models.Models, cfg.ModelAllowTTL)
	s.authLimiter = NewLimiter(cfg.AuthRateLimit, cfg.AuthRateWindow)
	// The general limiter covers the routes that cost money: completions,
	// imports and the coin/ad loop. It used to be configured and never
	// constructed, so those paths were only ever throttled by the coin caps
	// themselves -- which is the wrong layer to discover abuse at.
	s.apiLimiter = NewLimiter(cfg.APIRateLimit, cfg.APIRateWindow)
	s.cors = corsMiddleware(parseOriginList(cfg.CORSOrigins), s.mux)
	s.memory = buildRecaller(cfg, st, log)
	s.ageVision = retrieval.NewAgeVision(cfg.AgeVisionURL, 60*time.Second)
	s.switches = enforcement.NewSwitchboard()
	// Enforcement v2 (waves): scoring + execution engine. The devices store
	// is the linkage source; when it is absent the engine degrades to
	// flag-only (no roster growth, no hash sweep) rather than off.
	if devicesStore != nil {
		mode := enforcement.ModeObserve
		if cfg.EnforcementMode == "enforce" {
			mode = enforcement.ModeEnforce
		}
		s.enforcement = enforcement.New(enforcement.Deps{
			Store:  st,
			Device: devicesStore,
			Flags:  st,
			Ban: func(ctx context.Context, userID, ipHash, reason, caseID string) error {
				return s.suspendAccount(ctx, userID, ipHash, reason, caseID)
			},
			Log:       log,
			Mode:      mode,
			Switches:  s.switches,
			WaveDelay: time.Duration(cfg.WaveDelayHours) * time.Hour,
			// Reads s.bus at fire time, not build time: the bus is
			// wired after New returns, and publishEvent no-ops on nil.
			WaveExecuted: func(ctx context.Context, waveID string, banned int) {
				s.publishEvent(ctx, bus.Event{Type: bus.EventWaveExecuted,
					WaveID: waveID, Detail: map[string]any{"banned": banned}})
			},
		})
	}
	s.routes()
	return s
}

// buildRecaller assembles the retrieval pipeline from config, or returns nil if
// it is not fully configured.
//
// Returning nil rather than a half-built object is deliberate: a missing
// sidecar must degrade to "no memory", never to a chat endpoint that errors on
// every turn.
func buildRecaller(cfg *config.Config, st *store.Store, log *slog.Logger) *retrieval.Recaller {
	if cfg.EmbedURL == "" {
		log.Warn("memory recall disabled: no embedder URL configured")
		return nil
	}
	// The embedder must agree with the width already stored in
	// memory_embeddings. Selecting the wrong one fails the $1::vector cast at
	// query time, so the choice is config rather than a guess.
	var embed *retrieval.Embedder
	switch cfg.EmbedBackend {
	case "sidecar":
		embed = retrieval.NewSidecarEmbedder(cfg.EmbedURL, cfg.RetrievalTimeout)
	case "ollama":
		embed = retrieval.NewOllamaEmbedder(cfg.ModelBackendURL, cfg.EmbedModel, cfg.RetrievalTimeout)
	default:
		log.Error("unknown embed backend; memory recall disabled",
			"backend", cfg.EmbedBackend)
		return nil
	}
	log.Info("memory recall configured",
		"embed_backend", embed.Mode(), "embed_dim", embed.Dim(),
		"embed_url", cfg.EmbedURL, "rerank_url", cfg.RerankURL)
	var rr *retrieval.Reranker
	if cfg.RerankURL != "" {
		rr = retrieval.NewReranker(cfg.RerankURL, cfg.RetrievalTimeout)
	} else {
		log.Warn("memory recall running without a reranker; vector order only")
	}
	rc := retrieval.NewRecaller(embed, rr, st)
	return rc.SetDepth(cfg.RecallCandidates, cfg.RecallFinal)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Baseline hardening for a public deployment.
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
	w.Header().Set("Content-Security-Policy",
		"default-src 'self'; script-src 'self' https://pagead2.googlesyndication.com; "+
			"style-src 'self' 'unsafe-inline'; img-src 'self' data:; "+
			"font-src 'self' data:; connect-src 'self' https://geo.revolt.chat; "+
			"frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
	s.cors.ServeHTTP(w, r)
}

// clientIP returns the peer address for geo tiering and rate-limit identity.
func clientIP(r *http.Request) string { return peerIP(r) }

func (s *Server) routes() {
	s.mux.HandleFunc("GET /healthz", s.handleHealth)

	// Credential endpoints are throttled per peer address. They run PBKDF2 and
	// were previously unthrottled, which is a cheap CPU-exhaustion vector.
	s.mux.Handle("POST /api/auth/register", s.throttleAuth(http.HandlerFunc(s.handleRegister)))
	s.mux.Handle("POST /api/auth/login", s.throttleAuth(http.HandlerFunc(s.handleLogin)))
	s.mux.HandleFunc("POST /api/auth/logout", s.handleLogout)

	s.mux.Handle("GET /api/me", s.authed(s.handleMe))

	// Consent and data rights (plan WS8). Consent is a first-class, unbundled
	// setting with a withdrawal that is exactly as easy as granting it; the data
	// endpoints give the owner a way to see and to ask about what is held.
	// The name characters call the reader, substituted for {{user}}.
	s.mux.Handle("POST /api/me/username", s.throttleAPI(s.authed(s.handleSetUsername)))
	s.mux.Handle("GET /api/me/consent", s.authed(s.handleGetConsent))
	s.mux.Handle("POST /api/me/consent", s.throttleAPI(s.authed(s.handleUpdateConsent)))
	s.mux.Handle("GET /api/me/data", s.authed(s.handleDataExport))
	s.mux.Handle("POST /api/me/data-requests", s.throttleAPI(s.authed(s.handleDataRequest)))
	s.mux.Handle("GET /api/me/coin-packs", s.authed(s.handleCoinPacks))
	s.mux.Handle("POST /api/me/coins/purchase", s.throttleAPI(s.authed(s.handlePurchaseCoins)))
	if s.cfg.Linkvertise.Enabled {
		s.mux.Handle("POST /api/me/coins/linkvertise/start", s.throttleAPI(s.authed(s.handleLinkvertiseStart)))
		s.mux.Handle("POST /api/me/coins/linkvertise/verify", s.throttleAPI(s.authed(s.handleLinkvertiseVerify)))
		s.mux.Handle("GET /api/linkvertise/callback", http.HandlerFunc(s.handleLinkvertiseCallback))
		s.mux.Handle("POST /api/linkvertise/complete", s.throttleAPI(http.HandlerFunc(s.handleLinkvertiseComplete)))
		// Validator-friendly aliases: link shorteners and destination-URL
		// checkers sometimes probe the parent path. Both return the same
		// informational 200 as a bare callback hit, with no side effects
		// and no coin movement. (GET patterns also answer HEAD; net/http
		// strips the body automatically, so no separate HEAD routes.)
		s.mux.Handle("GET /api/linkvertise/", http.HandlerFunc(s.handleLinkvertiseInfo))
		s.mux.Handle("GET /api/linkvertise", http.HandlerFunc(s.handleLinkvertiseInfo))
	}
	s.mux.Handle("GET /api/me/linkvertise-packs", s.authed(s.handleLVPacks))
	s.mux.Handle("POST /api/me/attest", s.throttleAPI(s.authed(s.handleAttest)))
	// Step-up check for destructive actions. PBKDF2-costly like login,
	// so throttled; verifies against the session account, never by email,
	// so there is no oracle variant of this endpoint.
	s.mux.Handle("POST /api/me/verify-password", s.throttleAPI(s.authed(s.handleVerifyPassword)))
	// Suspension appeals. Filing and listing are self-service; grant,
	// deny, and the review queue require the reviewer role. Suspensions
	// auto-file on execution, so every ban has a receipt before review.
	s.mux.Handle("POST /api/me/appeals", s.throttleAPI(s.authed(s.handleAppeal)))
	s.mux.Handle("GET /api/me/appeals", s.authed(s.handleListAppeals))
	// Express lanes: flow state for the owner, spam attestation
	// self-release. Suspended sessions may reach this subtree (see
	// isAppealPath); each handler enforces owner-only access.
	s.mux.Handle("GET /api/me/appeals/{id}/flow", s.authed(s.handleAppealFlow))
	s.mux.Handle("POST /api/me/appeals/{id}/express/attest", s.throttleAPI(s.authed(s.handleExpressAttest)))
	s.mux.Handle("POST /api/me/appeals/{id}/express/verify", s.throttleAPI(s.authed(s.handleExpressVerify)))
	s.mux.Handle("POST /api/me/appeals/{id}/express/decline", s.throttleAPI(s.authed(s.handleExpressDecline)))
	s.mux.Handle("POST /api/review/appeals/{id}/overturn", s.throttleAPI(s.requireReviewer(s.handleOverturnAppeal)))
	// Support portal: account lookup (reviewer) plus money/role/test
	// actions (admin). Every mutation needs a reason and audit row.
	s.mux.Handle("GET /api/review/accounts", s.throttleAPI(s.requireReviewer(s.handleLookupAccount)))
	s.mux.Handle("POST /api/review/accounts/role", s.throttleAPI(s.authed(s.handleSetRole)))
	s.mux.Handle("POST /api/review/accounts/coins", s.throttleAPI(s.requireAdmin(s.handleGrantCoins)))
	s.mux.Handle("POST /api/review/accounts/entitlement", s.throttleAPI(s.requireAdmin(s.handleGrantEntitlement)))
	s.mux.Handle("POST /api/review/accounts/test-tag", s.throttleAPI(s.requireAdmin(s.handleSetTestTag)))
	s.mux.Handle("POST /api/review/devices/unban", s.throttleAPI(s.requireAdmin(s.handleUnbanHashes)))
	// Ops console: quarantine, waves, kill-switches, mail. Reads for
	// reviewers, mutations for admins.
	s.mux.Handle("GET /api/review/quarantine", s.throttleAPI(s.requireReviewer(s.handleListQuarantine)))
	s.mux.Handle("POST /api/review/quarantine/{id}/resolve", s.throttleAPI(s.requireAdmin(s.handleResolveQuarantine)))
	s.mux.Handle("GET /api/review/waves", s.throttleAPI(s.requireReviewer(s.handleListWaves)))
	s.mux.Handle("POST /api/review/waves/{id}/cancel", s.throttleAPI(s.requireAdmin(s.handleCancelWave)))
	s.mux.Handle("GET /api/review/switches", s.throttleAPI(s.requireReviewer(s.handleGetSwitches)))
	s.mux.Handle("POST /api/review/switches", s.throttleAPI(s.requireAdmin(s.handleSetSwitches)))
	s.mux.Handle("GET /api/review/mail", s.throttleAPI(s.requireReviewer(s.handleListMail)))
	s.mux.Handle("POST /api/review/mail/{id}/requeue", s.throttleAPI(s.requireAdmin(s.handleRequeueMail)))
	// Email verification: proving control of the account address before
	// anything is ever sent to it.
	s.mux.Handle("POST /api/me/email/verify-request", s.throttleAPI(s.authed(s.handleEmailVerifyRequest)))
	s.mux.Handle("POST /api/auth/email/verify", s.throttleAuth(http.HandlerFunc(s.handleEmailVerifyJSON)))
	s.mux.Handle("GET /api/auth/email/verify", http.HandlerFunc(s.handleEmailVerifyLink))
	// Device-quarantine status. Reachable on a pending session (see
	// authed): this is the poll target the 202 login response points at.
	s.mux.Handle("GET /api/me/device-status", s.authed(s.handleDeviceStatus))
	s.mux.Handle("POST /api/review/appeals/{id}/grant", s.throttleAPI(s.requireReviewer(s.handleGrantAppeal)))
	s.mux.Handle("POST /api/review/appeals/{id}/deny", s.throttleAPI(s.requireReviewer(s.handleDenyAppeal)))
	s.mux.Handle("GET /api/review/bans", s.throttleAPI(s.requireReviewer(s.handleListReviewBans)))
	// Escalated underage holds: reviewer release (hold cleared, monitoring
	// stood down) or ban (full suspension with its own appeal). Same
	// reviewer gate as appeal verdicts; the queue above already lists
	// age_hold copies.
	s.mux.Handle("POST /api/review/holds/{id}/release", s.throttleAPI(s.requireReviewer(s.handleReleaseHold)))
	s.mux.Handle("POST /api/review/holds/{id}/ban", s.throttleAPI(s.requireReviewer(s.handleBanHold)))
	// Premium (style packs v1): catalog with owned/active state,
	// purchase (coin debit + entitlement in one transaction), and
	// activation. Activation of the free default (empty) is ungated.
	s.mux.Handle("GET /api/me/premium", s.authed(s.handleListPremium))
	s.mux.Handle("POST /api/me/premium/style/{id}/purchase", s.throttleAPI(s.authed(s.handlePurchasePack)))
	s.mux.Handle("POST /api/me/style-pack", s.throttleAPI(s.authed(s.handleSetActivePack)))
	// Roster features: priority queue, Discover boosts, group capacity,
	// memory intelligence. All coin-debit purchases on the entitlement
	// pattern; per-feature gates read the rows at point of use.
	s.mux.Handle("POST /api/me/premium/priority/monthly", s.throttleAPI(s.authed(s.handlePurchasePriorityMonthly)))
	s.mux.Handle("POST /api/me/premium/priority/turns", s.throttleAPI(s.authed(s.handleBuyPriorityTurns)))
	s.mux.Handle("POST /api/me/premium/boost/{id}", s.throttleAPI(s.authed(s.handleBuyBoost)))
	s.mux.Handle("POST /api/me/premium/group-capacity", s.throttleAPI(s.authed(s.handleBuyGroupCapacity)))
	s.mux.Handle("POST /api/me/premium/memory-intel", s.throttleAPI(s.authed(s.handleBuyMemoryIntel)))
	s.mux.Handle("GET /api/me/premium/themes", s.authed(s.handleListThemes))
	s.mux.Handle("POST /api/me/premium/themes/{id}/purchase", s.throttleAPI(s.authed(s.handleBuyTheme)))
	// Canonical legal texts + the account's own agreement audit trail.
	s.mux.Handle("GET /api/me/policies", s.authed(s.handleGetPolicies))
	s.mux.Handle("POST /api/me/policies/acknowledge", s.throttleAPI(s.authed(s.handleAcknowledgePolicies)))
	// BYOK: write-only key management + the 50-coin monthly unlock.
	// The key never returns after PUT; GET reports presence only.
	s.mux.Handle("GET /api/me/provider-key", s.authed(s.handleGetProviderKey))
	s.mux.Handle("PUT /api/me/provider-key", s.throttleAPI(s.authed(s.handlePutProviderKey)))
	s.mux.Handle("DELETE /api/me/provider-key", s.authed(s.handleDeleteProviderKey))
	s.mux.Handle("POST /api/me/byok/unlock", s.throttleAPI(s.authed(s.handleUnlockByok)))
	s.mux.Handle("GET /api/me/usage", s.authed(s.handleUsage))
	s.mux.Handle("GET /api/me/ledger", s.authed(s.handleLedger))
	// Memory metering (WS-C): the account's stored-memory byte count.
	s.mux.Handle("GET /api/me/memory-usage", s.authed(s.handleMemoryUsage))
	// Watch-an-ad-to-earn and the mid-session ad checkpoint both require a
	// rewarded-video network: something that reports a completed view and can
	// have that completion verified server-side. A display network cannot, so
	// these stay unregistered unless one is configured. Leaving the earn route
	// mounted without a verifiable completion signal would mean trusting the
	// client's word that an ad was watched, which is a coin faucet.
	if s.cfg.AdEarnEnabled {
		s.mux.Handle("POST /api/me/coins/earn", s.throttleAPI(s.authed(s.handleEarn)))
		// Dev affordance: mint a mock rewarded-view token so the coin loop is
		// testable without a live ad network. Only registered for the mock adapter.
		if s.cfg.AdNetwork == "mock" {
			s.mux.Handle("POST /api/me/ads/issue", s.authed(s.handleIssueAdToken))
		}
	}
	s.mux.Handle("POST /api/me/subscription", s.throttleAPI(s.authed(s.handleSubscribe)))

	s.mux.Handle("GET /api/models", s.authed(s.handleModels))
	// Prompt inspection shows a caller their own card and conversation as the
	// model will see them. It reads only their own material and generates
	// nothing, so it is safe to leave on in production.
	s.mux.Handle("GET /api/prompts/preview", s.authed(s.handlePromptPreview))
	s.mux.Handle("GET /api/characters", s.authed(s.handleListCharacters))
	s.mux.Handle("GET /api/characters/{id}", s.authed(s.handleGetCharacter))
	s.mux.Handle("POST /api/characters/import", s.throttleAPI(s.authed(s.handleImportCharacter)))
	// Create from scratch (roster #5): stays private; Discover
	// publishing is the separate 15-coin step via the facade route.
	s.mux.Handle("POST /api/characters", s.throttleAPI(s.authed(s.handleCreateCharacter)))
	s.mux.Handle("GET /api/conversations", s.authed(s.handleConversations))
	s.mux.Handle("POST /api/conversations", s.throttleAPI(s.authed(s.handleCreateConversation)))
	s.mux.Handle("GET /api/conversations/{id}/messages", s.authed(s.handleMessages))
	s.mux.Handle("GET /api/memory/cards", s.authed(s.handleMemoryCards))
	// The write side of Memory Cards. Without it the cards are visible but not
	// manageable: a user could read what the engine remembered about them and do
	// nothing about it, which is the worst of both -- not a memory feature, and
	// not something they can correct.
	s.mux.Handle("POST /api/memory/cards", s.throttleAPI(s.authed(s.handleCreateMemoryCard)))
	s.mux.Handle("PUT /api/memory/cards/{id}", s.throttleAPI(s.authed(s.handleUpdateMemoryCard)))
	s.mux.Handle("DELETE /api/memory/cards/{id}", s.authed(s.handleDeleteMemoryCard))

	// Thumbs up/down on a reply (WS13 §3). Rated by message compat id, because
	// that is the only id form the client holds.
	s.mux.Handle("POST /api/messages/{id}/feedback", s.throttleAPI(s.authed(s.handleFeedback)))
	// Chosen-over-rejected takes, with no thumbs verdict. Separate from the route
	// above because it is a different fact, not a rating of zero.
	s.mux.Handle("POST /api/messages/{id}/preference", s.throttleAPI(s.authed(s.handlePreference)))

	// Ad checkpoints (Phase 5). One impression per break is enforced by the
	// unique key in the schema, not by the client. Gated for the same reason as
	// the earn route: without a completable rewarded ad there is nothing to
	// show, so mounting it could only lock a user's input for no reward.
	if s.cfg.AdCheckpointsEnabled {
		s.mux.Handle("GET /api/ad/checkpoint", s.authed(s.handleCurrentCheckpoint))
		s.mux.Handle("POST /api/ad/checkpoints/{id}/complete", s.throttleAPI(s.authed(s.handleCompleteCheckpoint)))
	}
	s.mux.Handle("GET /api/me/ad-rewards", s.authed(s.handleAdRewardHistory))

	// The completion pipe. This is the only route SillyTavern needs.
	s.mux.Handle("POST /v1/chat/completions", s.throttleAPI(s.authed(s.handleChatCompletions)))

	// Stoat-compatible facade for the public forked frontend. Same-origin
	// under /api/stoat; serves presentation DTOs only, never internals.
	// The server itself backs channel sends so replies bill and remember
	// exactly like completion turns.
	compatFacade := stoatcompat.New(s.store, s.auth, s.log)
	compatFacade.SetBaseURL(s.cfg.BaseURL)
	s.compat = compatFacade
	stoatcompat.SetTokenSecret(s.cfg.TokenSecret)
	stoatcompat.SetDevicesStore(compatFacade, s.devices)
	stoatcompat.SetSuspendDryRun(compatFacade, s.cfg.SuspendDryRun)
	stoatcompat.SetSwitchboard(compatFacade, s.switches)
	stoatcompat.SetReviewStore(compatFacade, s.review)
	compatFacade.SetGenerator(s)
	compatFacade.Mount(s.mux, s.throttleAuth)

	// The first-party web app, same-origin, so it needs no CORS allowlist entry.
	// Registered last so every API route wins.
	if s.cfg.WebAppEnable {
		s.mux.Handle("/", webappHandler())
	}
}

// throttleAuth rejects a peer that has exhausted its credential-request budget.
func (s *Server) throttleAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.authLimiter.Allow(clientKey(r, "")) {
			w.Header().Set("Retry-After", "60")
			openAIErr(w, http.StatusTooManyRequests,
				"too many attempts, try again later", "rate_limit_error")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// throttleAPI rate-limits the metered routes. It keys on the authenticated
// session when there is one and the peer address otherwise, so an unauthenticated
// flood and a single abusive session are both bounded.
func (s *Server) throttleAPI(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.apiLimiter.Allow(clientKey(r, s.apiKey(r))) {
			w.Header().Set("Retry-After", "60")
			openAIErr(w, http.StatusTooManyRequests,
				"too many requests, slow down", "rate_limit_error")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// apiKey returns the session token hash for an already-authenticated request,
// or "" when there is no usable session.
func (s *Server) apiKey(r *http.Request) string {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		return "tok:" + strings.TrimPrefix(h, "Bearer ")
	}
	if h := strings.TrimSpace(r.Header.Get("X-Session-Token")); h != "" {
		return "tok:" + h
	}
	if t := r.URL.Query().Get("token"); t != "" {
		return "tok:" + t
	}
	return ""
}

// --- middleware ----------------------------------------------------------

type authedHandler func(http.ResponseWriter, *http.Request, *domain.User)

// sessionToken pulls the session token out of a request, accepting either header
// the client is known to send.
//
// The account routes predate the compatibility facade and expect
// "Authorization: Bearer". The Stoat SDK, which is what actually calls these
// from the web client, sends "X-Session-Token" -- so a browser caller got a 401
// with no obvious cause. Accepting both is the fix that lets one handler serve
// the facade client and plain curl without either side having to translate.
func sessionToken(r *http.Request) string {
	if h := r.Header.Get("Authorization"); h != "" {
		if strings.HasPrefix(h, "Bearer ") {
			return strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
		}
	}
	// Also tolerate a bare Authorization value, which is how some SDKs send it.
	if raw := strings.TrimSpace(r.Header.Get("Authorization")); raw != "" &&
		!strings.Contains(raw, " ") {
		return raw
	}
	return strings.TrimSpace(r.Header.Get("X-Session-Token"))
}

func (s *Server) authed(next authedHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := sessionToken(r)
		if raw == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error": map[string]any{"message": "missing session token", "type": "invalid_request_error"}})
			return
		}
		hash := s.auth.Hash(raw)
		u, err := s.store.UserBySessionHash(r.Context(), hash)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error": map[string]any{"message": "invalid or expired session", "type": "invalid_request_error"}})
			return
		}
		// Live kill-switch check, not just login-time: suspension revokes
		// sessions, but a token minted before the wave must not survive
		// on a connection the revocation has not reached yet.
		//
		// One door stays open: the appeal endpoints. A suspended account
		// whose tokens were all revoked can still log in (which mints a
		// token) and reach the /api/me/appeals subtree -- filing, reading
		// its own appeal, flow state, and express self-release.
		// Everything else answers 403.
		if u.Suspended && !suspendedOpen(r.URL.Path, r.Method) {
			writeJSON(w, http.StatusForbidden, map[string]any{
				"error": map[string]any{"message": "this account has been suspended", "type": "invalid_request_error"}})
			return
		}
		// Email verification gate: an account that has not confirmed
		// control of its address may only read its own identity and
		// request a verification link. This keeps unverified accounts
		// from spending coins, chatting, or earning until the link is
		// clicked, without locking them out of the verification flow.
		if u.EmailVerifiedAt == nil && !emailVerifiedOpen(r.URL.Path, r.Method) {
			writeJSON(w, http.StatusForbidden, map[string]any{
				"error": map[string]any{"message": "email verification required", "type": "invalid_request_error"}})
			return
		}
		// Device quarantine: a session minted under PENDING_AUTHORIZATION
		// opens only the status and appeal doors until inspection clears
		// it. The lookup failure mode is open (a missing row must not
		// lock a legitimate user out); the pending row itself is what
		// restricts, and only its presence does.
		if q, qerr := s.store.SessionQuarantined(r.Context(), hash); qerr == nil && q &&
			!isAppealPath(r.URL.Path) && r.URL.Path != "/api/me/device-status" {
			writeJSON(w, http.StatusForbidden, map[string]any{
				"error": map[string]any{"message": "this device is pending authorization", "type": "invalid_request_error"}})
			return
		}
		next(w, r, u)
	})
}

// isAppealPath reports whether a path belongs to the appeal subtree.
// Suspended and quarantined sessions may reach exactly these doors;
// every handler inside still enforces owner-only access, so opening
// the subtree opens no other account's data.
func isAppealPath(path string) bool {
	return path == "/api/me/appeals" || strings.HasPrefix(path, "/api/me/appeals/")
}

// suspendedOpen reports the extra doors a suspended (banned) session
// may use beyond the appeal subtree: its own identity (renders the
// settings/appeal UI, hold banners, verification state) and the email
// verification request (verdicts travel by verified email, and a ban
// must not cut off the very channel its outcome uses). Everything
// here is owner-only data or a self-service request; nothing reaches
// another account.
func suspendedOpen(path, method string) bool {
	if isAppealPath(path) {
		return true
	}
	if method == http.MethodGet && path == "/api/me" {
		return true
	}
	return method == http.MethodPost && path == "/api/me/email/verify-request"
}
// emailVerifiedOpen reports the doors an unverified account may use.
func emailVerifiedOpen(path, method string) bool {
	if isAppealPath(path) {
		return true
	}
	if method == http.MethodGet && path == "/api/me" {
		return true
	}
	return method == http.MethodPost && path == "/api/me/email/verify-request"
}

// --- helpers -------------------------------------------------------------

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	// Canonical hyphenated lowercase UUID. The columns are UUID type, so
	// Postgres will store and return the hyphenated form regardless of what we
	// hand it -- emitting it here keeps the in-memory value identical to what a
	// read-back gives, instead of differing only in punctuation.
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant
	s := hex.EncodeToString(b)
	return s[0:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:32]
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func openAIErr(w http.ResponseWriter, status int, msg, typ string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]any{"message": msg, "type": typ, "code": nil}})
}

func decodeJSON(r *http.Request, v any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4<<20))
	return dec.Decode(v)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if err := s.store.Pool().Ping(ctx); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "db_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// --- auth handlers -------------------------------------------------------

type registerRequest struct {
	// Username is the name the character will call this reader.
	Username    string `json:"username"`
	Email       string `json:"email"`
	Password    string `json:"password"`
	DisplayName string `json:"display_name"`
	Country     string `json:"country"`
	// Region selects the training-data default: opt-out everywhere except
	// the opt-in regions. Empty or unrecognized fails safe to opt-in.
	Region string `json:"region"`
	// AgeVerified confirms the owner is 18 or older. Registration is
	// refused without it: the age gate lives at signup, not in settings.
	AgeVerified bool `json:"age_verified"`
	// TosAccepted confirms the owner agreed to the ToS, Privacy Policy
	// and Community Guidelines. Registration is refused without it.
	TosAccepted bool `json:"tos_accepted"`
	// Device carries pre-registration stable signals for the banned-device
	// check. Optional: absent means unchecked at the door (the post-login
	// attestation still records and gates).
	Device *attest.DeviceSignals `json:"device,omitempty"`
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req registerRequest
	if err := decodeJSON(r, &req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}
	req.Email = strings.TrimSpace(strings.ToLower(req.Email))
	if !strings.Contains(req.Email, "@") || len(req.Password) < 10 {
		openAIErr(w, http.StatusBadRequest, "valid email and >=10 char password required", "invalid_request_error")
		return
	}
	if !req.AgeVerified {
		openAIErr(w, http.StatusBadRequest, "you must confirm you are 18 or older to create an account", "invalid_request_error")
		return
	}
	if !req.TosAccepted {
		openAIErr(w, http.StatusBadRequest, "you must accept the Terms of Service and Privacy Policy to create an account", "invalid_request_error")
		return
	}
	if req.DisplayName == "" {
		req.DisplayName = req.Email
	}
	// Do not confirm whether an address is already registered.
	//
	// 409 for a known address and 201 for a new one is a free account-existence
	// oracle, and it is the kind that feeds credential stuffing against the login
	// form rather than anything clever to work around. The status and the message
	// are now identical either way.
	//
	// What is *not* done here is the real fix: telling an applicant to go and
	// verify by email. Until that flow exists the response body still differs,
	// because a genuinely new account receives a session token and an existing one
	// cannot, so a determined caller can still distinguish them. That residual is
	// deliberate rather than overlooked -- issuing a token for an existing address
	// would be an account takeover, which is far worse than the enumeration.
	alreadyRegistered := false
	if _, err := s.store.UserByEmail(r.Context(), req.Email); err == nil {
		alreadyRegistered = true
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		s.log.Error("password hash", "err", err)
		openAIErr(w, http.StatusInternalServerError, "internal error", "server_error")
		return
	}
	// The market comes from the request's own address, never from the body.
	//
	// Two faults in one line. The adapter's second argument is an *IP hint*, and
	// it was being given a country code, so the detection was being fed garbage.
	// And the country from the body was then stored as the account's permanent
	// store_country -- which the gate prefers over the peer IP when computing the
	// payout multiplier, so registering with {"country":"US"} bought a lifetime
	// A-tier valuation. Anyone could pick their own market.
	gt, _ := s.geo.Tier(r.Context(), peerIP(r))
	// Only persist the country when it actually looks like one.
	//
	// The adapter contract is an IP hint in and a resolved market out, but the
	// mock echoes its input straight back as `Country` -- so passing the peer IP
	// here stores "127.0.0.1" as a store country. That is worse than storing
	// nothing: the payout multiplier is looked up by country, so a junk value
	// matches no market and silently falls back to the default.
	country := strings.ToUpper(strings.TrimSpace(gt.Country))
	if !looksLikeCountry(country) {
		country = ""
	}
	// Assigned at registration rather than left null and resolved on read: a name
	// that silently changes the first time somebody visits a settings page is
	// worse than an unremarkable one, and the reader can see and change it.
	username := DefaultUserName
	if req.Username != "" {
		username = strings.TrimSpace(req.Username)
	}
	now := time.Now().UTC()
	policyVer := store.PolicyVersion
	u := &domain.User{
		ID: newID(), Email: req.Email, Username: &username, DisplayName: req.DisplayName,
		PasswordHash: hash, Tier: domain.TierFree, Coins: 0,
		GeoTier: gt.Tier, StoreCountry: country,
		// Confirmed at signup (registration refuses without it).
		AgeVerified: true,
		// ToS/Privacy acceptance, stamped like any other agreement so a
		// data request can show what was agreed to and when.
		TosAgreedAt:   &now,
		PolicyVersion: &policyVer,
		// Blocked at registration; only a verified Linkvertise strict hash unblocks.
		CoinEarningBlocked: true,
		RegistrationIPHash: attest.IPHashOrEmpty(s.cfg.TokenSecret, peerIP(r), time.Now()),
	}
	// Training-data default follows the region: opt-out everywhere except
	// the opt-in regions, which stay off until explicitly enabled. The
	// agreement is stamped like a real opt-in click — version plus time —
	// so a data request can show what was agreed to and when.
	//
	// Region resolution prefers the explicit signup value, falls back to
	// the geo-derived country, and lands on empty (fail-safe opt-in) when
	// neither looks like a real alpha-2 code. Garbage never opts in.
	u.Region = strings.ToUpper(strings.TrimSpace(req.Region))
	if !store.IsKnownCountry(u.Region) {
		u.Region = ""
		if store.IsKnownCountry(country) {
			u.Region = country
		}
	}
	if store.DefaultTrainingConsent(u.Region) {
		ver := store.CurrentConsentVersion
		now := time.Now().UTC()
		u.ConsentTraining = true
		u.ConsentVersion = &ver
		u.ConsentAt = &now
	}

	// Do not create a second account for an address that already has one, and do
	// not hand back a session for it either.
	if alreadyRegistered {
		// Logged rather than returned. This is the signal an operator wants, and
		// giving it to the caller is what turned it into an oracle.
		s.log.Info("register for an existing address", "email", req.Email, "remote", peerIP(r))
		// Same status and same body shape as the happy path below.
		writeJSON(w, http.StatusOK, map[string]any{
			"status": "check your email to continue",
		})
		return
	}

	// Registration burst block: too many accounts from one IP hash in
	// 24h is a bot farm, not a household. Neutral 403 (no oracle).
	if n, verr := s.store.SignupVelocity(r.Context(), u.RegistrationIPHash, 24*time.Hour); verr == nil && n >= 3 {
		openAIErr(w, http.StatusForbidden, "registration is not available for this device", "invalid_request_error")
		return
	}
	// Re-registration block: banned devices and IPs never get an account.
	// Neutral message (no ban oracle); checked before any write.
	if s.registrationBlocked(r.Context(), req.Device, u.RegistrationIPHash) {
		openAIErr(w, http.StatusForbidden, "registration is not available for this device", "invalid_request_error")
		return
	}

	if err := s.store.CreateUser(r.Context(), u); err != nil {
		s.log.Error("create user", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not create account", "server_error")
		return
	}
	// Layer 1 flag: registration bursts become scoring input. Counted on
	// the account's own daily salted IP hash, same value attestation uses.
	if n, verr := s.store.SignupVelocity(r.Context(), u.RegistrationIPHash, 24*time.Hour); verr == nil && n >= 3 {
		ve := &flags.VelocityEmitter{Base: flags.New(s.store)}
		if ferr := ve.FlagVelocity(r.Context(), u.ID, n, false); ferr != nil {
			s.log.Debug("register velocity flag", "err", ferr)
		}
	}
	if ageSelfReportHit(username) || (req.DisplayName != "" && ageSelfReportHit(req.DisplayName)) {
		if n, err := s.store.RecordStrike(r.Context(), u.ID, "underage_self_report:signup"); err == nil && n >= 3 {
			ipHash := attest.IPHashOrEmpty(s.cfg.TokenSecret, peerIP(r), time.Now())
			if serr := s.suspendAccount(r.Context(), u.ID, ipHash, "underage_self_report", ""); serr != nil {
				s.log.Error("suspend account", "err", serr)
			}
		} else if err != nil {
			s.log.Error("record strike", "err", err)
		}
	}
	// If no SMTP is configured, verification mail cannot be delivered:
	// mark the account verified and issue a session so the deployment
	// stays usable (fail-open for mail, not for auth).
	if strings.TrimSpace(s.cfg.SMTPHost) == "" {
		now := time.Now().UTC()
		u.EmailVerifiedAt = &now
		_ = s.store.SetEmailVerified(r.Context(), u.ID, now)
		s.issueSession(w, r.Context(), u)
		return
	}
	// Otherwise require verification: mint a single-use link and queue it.
	raw, err := s.store.IssueEmailVerifyToken(r.Context(), u.ID, store.VerifyTokenTTL)
	if err != nil {
		s.log.Error("issue verify token", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not start verification", "server_error")
		return
	}
	subject, body := mail.VerifyLinkBody(s.cfg.BaseURL, raw)
	if _, err := s.store.EnqueueMail(r.Context(), u.Email, mail.TemplateVerifyLink, subject, body); err != nil {
		s.log.Error("queue verify mail", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not start verification", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "check your email to continue"})
}

// registrationBlocked reports whether a device or IP blacklist covers this
// signup. Fail-open without the devices store; fail closed on a positive
// match. Always called before CreateUser.
func (s *Server) registrationBlocked(ctx context.Context, device *attest.DeviceSignals, ipHash string) bool {
	if s.devices == nil {
		return false
	}
	if device != nil {
		if banned, err := s.devices.IsBannedDevice(ctx, attest.StableHash(device.Signals())); err == nil && banned {
			return true
		}
	}
	if banned, err := s.devices.IsBannedIP(ctx, ipHash); err == nil && banned {
		return true
	}
	return false
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	// Device carries stable signals for the secondary-device access
	// gate. Optional: absent means fewer signals, never a block (the
	// post-login attestation still gates).
	Device *attest.DeviceSignals `json:"device,omitempty"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := decodeJSON(r, &req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}
	u, err := s.store.UserByEmail(r.Context(), strings.TrimSpace(strings.ToLower(req.Email)))
	if err != nil || !auth.VerifyPassword(req.Password, u.PasswordHash) {
		// Record only the hashed peer address: Aegis needs a stable entity
		// for failure-volume detection but must never receive a raw IP.
		s.logSecurity(r.Context(), nil, "auth.login_failure", "", "failure", map[string]any{
			"ip_hash": attest.IPHashOrEmpty(s.cfg.TokenSecret, peerIP(r), time.Now()),
		})
		openAIErr(w, http.StatusUnauthorized, "invalid credentials", "invalid_request_error")
		return
	}
	// Suspended accounts still receive a session, but it opens exactly
	// one door (see authed): the appeal endpoints. Refusing login
	// outright would make "file an appeal from your Account at any time"
	// unreachable the moment it matters, since suspension revokes every
	// prior token. The suspended flag in the payload tells the client to
	// route to the appeal UI instead of the app. The existence signal
	// this leaks (correct password on a banned address) is the price of
	// a reachable appeal path, and only after valid credentials.
	//
	// Secondary-device access gate: rich accounts arriving on unseen
	// hardware from a new subnet quarantine instead of signing straight
	// in (marketplace / proxy-farming handoff defense). Collection is
	// advisory; evaluation below is authoritative.
	now := time.Now()
	ip := peerIP(r)
	deviceHash, buckets := "", map[string]string{}
	if req.Device != nil {
		deviceHash = attest.StableHash(req.Device.Signals())
		buckets = attest.DeviceBuckets(req.Device)
	}
	in := ingress.Input{Coins: u.Coins, DeviceCount: -1}
	if s.devices != nil {
		if hashes, herr := s.devices.DeviceHashesForUser(r.Context(), u.ID); herr == nil {
			in.DeviceCount = len(hashes)
			for _, h := range hashes {
				if deviceHash != "" && h == deviceHash {
					in.SeenDevice = true
					break
				}
			}
		}
	}
	subnetHash := attest.SubnetHash(s.cfg.TokenSecret, ip, now)
	if seen, serr := s.store.SeenSubnet(r.Context(), u.ID, subnetHash, now.Add(-90*24*time.Hour)); serr == nil {
		in.SeenSubnet = seen
	}
	switch ingress.Evaluate(in) {
	case ingress.RejectMaxDevices:
		openAIErr(w, http.StatusForbidden, "too many devices on this account", "invalid_request_error")
		return
	case ingress.Quarantine:
		tok, err := s.auth.Issue()
		if err != nil {
			openAIErr(w, http.StatusInternalServerError, "could not issue session", "server_error")
			return
		}
		if err := s.store.PutSession(r.Context(), tok.Hash, u.ID, tok.ExpiresAt); err != nil {
			s.log.Error("session store", "err", err)
			openAIErr(w, http.StatusInternalServerError, "could not persist session", "server_error")
			return
		}
		// TLS fingerprints arrive via ConnContext when the listener
		// terminated TLS itself; behind an edge proxy there is no
		// hello and both stay empty (absent abstains downstream).
		ja3, ja4 := "", ""
		if hello := tlsfp.HelloFromContext(r.Context()); hello != nil {
			ja3, ja4 = hello.JA3(), hello.JA4()
		}
		if err := s.store.CreateQuarantine(r.Context(), u.ID, tok.Hash, deviceHash, subnetHash,
			attest.IPHashOrEmpty(s.cfg.TokenSecret, ip, now), r.UserAgent(), ja3, ja4, buckets); err != nil {
			// Fail closed on the write: an unrestricted session for a
			// held login is a bypass, so revoke and report.
			_ = s.store.DeleteSession(r.Context(), tok.Hash)
			s.log.Error("quarantine record", "err", err)
			openAIErr(w, http.StatusInternalServerError, "could not authorize device", "server_error")
			return
		}
		// Network identity for Tier-2 velocity. Best effort after the
		// row exists: a missed lookup leaves zeroes, and zeroes abstain.
		if s.geoasn != nil {
			if info, ok := s.geoasn.Lookup(ip); ok {
				_ = s.store.UpdateQuarantineGeo(r.Context(), tok.Hash,
					int64(info.ASN), info.Org, info.Country, info.Lat, info.Lon,
					info.Datacenter, info.Proxy)
			}
		}
		// Wake the inspection worker through the stream; the hourly
		// database sweep is the backstop if the bus is down.
		s.enqueueInspect(r.Context(), u.ID, tok.Hash)
		s.logSecurity(r.Context(), u, "auth.login_quarantine", u.ID, "held", map[string]any{
			"ip_hash": attest.IPHashOrEmpty(s.cfg.TokenSecret, ip, now),
		})
		writeJSON(w, http.StatusAccepted, map[string]any{
			"status":              "PENDING_AUTHORIZATION",
			"message":             "Authorizing this device. Please check back later (up to 24 hours).",
			"retry_after_seconds": 3600,
			"token":               tok.Value,
		})
		return
	}
	s.logSecurity(r.Context(), u, "auth.login_success", u.ID, "success", map[string]any{
		"ip_hash": attest.IPHashOrEmpty(s.cfg.TokenSecret, ip, now),
	})
	s.issueSession(w, r.Context(), u)
}

// logSecurity appends one row to the append-only security_audit stream that
// Aegis tails. Failure is logged but never surfaced: row triggers remain a
// second witness, and the user-facing action must not hinge on telemetry.
func (s *Server) logSecurity(ctx context.Context, u *domain.User, action, target, outcome string, detail map[string]any) {
	entry := store.SecurityAuditEntry{
		Action:  action,
		Target:  target,
		Outcome: outcome,
		Detail:  detail,
	}
	if u != nil {
		entry.ActorID = u.ID
		entry.ActorRole = u.Role
	}
	if err := s.store.AppendSecurityAudit(ctx, entry); err != nil {
		s.log.Warn("security audit write", "action", action, "err", err)
	}
}

func (s *Server) issueSession(w http.ResponseWriter, ctx context.Context, u *domain.User) {
	tok, err := s.auth.Issue()
	if err != nil {
		openAIErr(w, http.StatusInternalServerError, "could not issue session", "server_error")
		return
	}
	if err := s.store.PutSession(ctx, tok.Hash, u.ID, tok.ExpiresAt); err != nil {
		s.log.Error("session store", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not persist session", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"token": tok.Value,
		"user": map[string]any{
			"id": u.ID, "email": u.Email, "display_name": u.DisplayName,
			"tier": u.Tier, "coins": u.Coins, "geo_tier": u.GeoTier,
			"suspended": u.Suspended,
		},
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	h := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer"))
	if h != "" {
		_ = s.store.DeleteSession(r.Context(), s.auth.Hash(h))
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged_out"})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request, u *domain.User) {
	writeJSON(w, http.StatusOK, map[string]any{
		"id": u.ID, "email": u.Email, "display_name": u.DisplayName,
		// Both the stored name and the one actually in use. They differ when the
		// stored value is unusable, and the settings page needs to show what the
		// model will really say rather than what is in the column.
		"username":      promptUserName(u),
		"username_set":  u.Username != nil,
		"tier":          u.Tier,
		"role":          u.Role,
		"coins":         u.Coins,
		"geo_tier":      u.GeoTier,
		"store_country": u.StoreCountry,
		// Verification badge state: whether verdicts can reach this
		// address by email. Omitted (null) when never verified.
		"email_verified_at": u.EmailVerifiedAt,
		// Restriction state for the client banner: an age hold freezes
		// earning and bot creation while review runs. Omitted (null)
		// when the account is not held.
		"age_hold":       u.AgeHold,
		"age_hold_since": u.AgeHoldSince,
	})
}

// handleSetUsername records the name characters call the reader.
func (s *Server) handleSetUsername(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req struct {
		Username string `json:"username"`
	}
	if err := decodeJSON(r, &req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}
	if err := s.store.SetUsername(r.Context(), u.ID, req.Username); err != nil {
		if errors.Is(err, store.ErrBadUsername) {
			openAIErr(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
			return
		}
		openAIErr(w, http.StatusInternalServerError, "could not save the name", "server_error")
		return
	}
	// Underage self-reports on renames strike like signup ones. Observes
	// only: the rename already landed.
	s.checkAgeSelfReport(r.Context(), u.ID,
		attest.IPHashOrEmpty(s.cfg.TokenSecret, peerIP(r), time.Now()), req.Username, "username")
	fresh, err := s.store.UserByID(r.Context(), u.ID)
	if err != nil {
		openAIErr(w, http.StatusInternalServerError, "could not reload account", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"username":     promptUserName(fresh),
		"username_set": fresh.Username != nil,
	})
}

// --- usage / coins -------------------------------------------------------

func (s *Server) handleUsage(w http.ResponseWriter, r *http.Request, u *domain.User) {
	snap, err := s.gate.Snapshot(r.Context(), u)
	if err != nil {
		s.log.Error("usage snapshot", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not load usage", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleLedger(w http.ResponseWriter, r *http.Request, u *domain.User) {
	entries, err := s.store.Ledger(r.Context(), u.ID, 100)
	if err != nil {
		s.log.Error("ledger", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not load ledger", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

func (s *Server) handleIssueAdToken(w http.ResponseWriter, r *http.Request, u *domain.User) {
	tok, err := s.ads.IssueToken(r.Context(), u.ID)
	if err != nil {
		openAIErr(w, http.StatusInternalServerError, "could not issue ad token", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"token":   tok,
		"network": "mock",
		"verify":  "/api/me/coins/earn",
		"note":    "dev only: simulates a rewarded view; a real network posts its own callback",
	})
}

type earnRequest struct {
	// source is ad | streak | share
	Source string `json:"source"`
	// token is the rewarded-view callback issued by the ad network.
	Token string `json:"token"`
}

func (s *Server) handleEarn(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req earnRequest
	if err := decodeJSON(r, &req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}
	ctx := r.Context()
	// Farming gate, mirroring the Linkvertise flow: a flagged account
	// cannot earn through any path, not just the newest one.
	if u.CoinEarningBlocked {
		openAIErr(w, http.StatusForbidden, "Suspicious activity was found. Coins can no longer be earned on this account.", "earn_blocked")
		return
	}

	switch req.Source {
	case "ad":
		if req.Token == "" {
			openAIErr(w, http.StatusBadRequest, "ad source requires a verification token", "invalid_request_error")
			return
		}
		// Idempotent: a replayed token cannot farm coins (WS4 §3).
		seen, err := s.store.AdRewardSeen(ctx, req.Token)
		if err != nil {
			s.log.Error("ad reward seen", "err", err)
			openAIErr(w, http.StatusInternalServerError, "verification failed", "server_error")
			return
		}
		if seen {
			openAIErr(w, http.StatusConflict, "reward already credited", "invalid_request_error")
			return
		}
		ver, coins, err := s.ads.Verify(ctx, u.ID, req.Token)
		if err != nil {
			s.log.Error("ad verify", "err", err)
			openAIErr(w, http.StatusInternalServerError, "verification failed", "server_error")
			return
		}
		if !ver.Valid {
			// Generic rejection: the verification reason names internal
			// checks (token ownership, network identity) that the client
			// must not learn to probe. The detail stays in server logs.
			openAIErr(w, http.StatusBadRequest, "ad verification rejected", "invalid_request_error")
			return
		}
		// Take the day's ad slot before any coin is written. Token single-use is
		// not a rate limit: a user can mint unlimited tokens from
		// POST /api/me/ads/issue and each redeems once, so without this the ad
		// path was a faucet and coins buy the heavy-model bypass.
		if _, err := s.store.ClaimEarn(ctx, u.ID, store.Today(), "ad", s.cfg.AdEarnLimit); err != nil {
			if errors.Is(err, store.ErrEarnCapped) {
				openAIErr(w, http.StatusConflict,
					"daily ad reward limit reached", "invalid_request_error")
				return
			}
			s.log.Error("ad claim", "err", err)
			openAIErr(w, http.StatusInternalServerError, "could not credit reward", "server_error")
			return
		}
		if s.claimAnomalyHold(ctx, u.ID) {
			s.store.ReleaseEarnClaim(ctx, u.ID, store.Today(), "ad")
			s.recordClaim(ctx, u.ID, store.ClaimFlowAd, store.ClaimRejected, "anomaly_hold", s.claimIPHash(r), req.Token)
			writeAnomalyHold(w)
			return
		}
		gt := s.gate.GeoTier(ctx, u, "")
		payout := int64(float64(coins) * gt.Multiplier)
		if payout < 1 {
			payout = 1
		}
		if err := s.store.RecordAdReward(ctx, req.Token, u.ID, payout, ver.Network); err != nil {
			s.store.ReleaseEarnClaim(ctx, u.ID, store.Today(), "ad")
			s.log.Error("record ad reward", "err", err)
			openAIErr(w, http.StatusInternalServerError, "could not credit reward", "server_error")
			return
		}
		bal, err := s.store.CreditCoins(ctx, u.ID, payout, domain.LedgerAdReward, ver.Network, gt.Tier, gt.Multiplier, &req.Token)
		if err != nil {
			s.store.ReleaseEarnClaim(ctx, u.ID, store.Today(), "ad")
			s.log.Error("credit ad reward", "err", err)
			openAIErr(w, http.StatusInternalServerError, "could not credit reward", "server_error")
			return
		}
		s.recordClaim(ctx, u.ID, store.ClaimFlowAd, store.ClaimCompleted, "", s.claimIPHash(r), req.Token)
		s.maybeRecoverOverage(ctx, u.ID)
		usage, _ := s.gate.GrantFromAd(ctx, u, s.cfg.CheckpointEvery)
		writeJSON(w, http.StatusOK, map[string]any{
			"coins": bal, "awarded": payout, "geo_tier": gt.Tier,
			"session_budget": usage.SessionBudget,
		})

	case "streak", "share":
		// These are dev-only earn paths. Previously they had no idempotency
		// key, no daily cap and no rate limit, so looping this endpoint minted
		// unlimited coins -- and coins are what buy the heavy-model bypass, so
		// it defeated the entire economy.
		//
		// The claim is taken atomically against the daily table before any
		// credit is written, so concurrent requests cannot both win.
		amount := s.cfg.StreakBonus
		reason := domain.LedgerStreakBonus
		limit := 1
		if req.Source == "share" {
			amount = s.cfg.ShareBonus
			reason = domain.LedgerShareBonus
			limit = s.cfg.ShareEarnLimit
		}
		if limit < 1 || amount < 1 {
			openAIErr(w, http.StatusBadRequest, "earn source is not available", "invalid_request_error")
			return
		}

		if req.Source == "streak" {
			claimed, err := s.store.MarkStreakClaimed(ctx, u.ID, store.Today())
			if err != nil {
				s.log.Error("streak claim", "err", err)
				openAIErr(w, http.StatusInternalServerError, "could not credit", "server_error")
				return
			}
			if !claimed {
				openAIErr(w, http.StatusConflict, "streak already claimed today", "invalid_request_error")
				return
			}
		} else if _, err := s.store.ClaimEarn(ctx, u.ID, store.Today(), req.Source, limit); err != nil {
			if errors.Is(err, store.ErrEarnCapped) {
				openAIErr(w, http.StatusConflict,
					"share reward already claimed today", "invalid_request_error")
				return
			}
			s.log.Error("share claim", "err", err)
			openAIErr(w, http.StatusInternalServerError, "could not credit", "server_error")
			return
		}

		if s.claimAnomalyHold(ctx, u.ID) {
			if req.Source == "streak" {
				s.store.ReleaseStreakClaim(ctx, u.ID, store.Today())
			} else {
				s.store.ReleaseEarnClaim(ctx, u.ID, store.Today(), req.Source)
			}
			s.recordClaim(ctx, u.ID, req.Source, store.ClaimRejected, "anomaly_hold", s.claimIPHash(r), "")
			writeAnomalyHold(w)
			return
		}
		bal, err := s.store.CreditCoins(ctx, u.ID, amount, reason, "mock", u.GeoTier, 1.0, nil)
		if err != nil {
			// Release the claim so a failed credit is not silently consumed.
			if req.Source == "streak" {
				s.store.ReleaseStreakClaim(ctx, u.ID, store.Today())
			} else {
				s.store.ReleaseEarnClaim(ctx, u.ID, store.Today(), req.Source)
			}
			openAIErr(w, http.StatusInternalServerError, "could not credit", "server_error")
			return
		}
		s.recordClaim(ctx, u.ID, req.Source, store.ClaimCompleted, "", s.claimIPHash(r), "")
		s.maybeRecoverOverage(ctx, u.ID)
		writeJSON(w, http.StatusOK, map[string]any{
			"coins": bal, "awarded": amount, "source": req.Source,
		})

	default:
		openAIErr(w, http.StatusBadRequest, "unknown earn source", "invalid_request_error")
	}
}

type subscribeRequest struct {
	Tier string `json:"tier"`
}

func (s *Server) handleSubscribe(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req subscribeRequest
	if err := decodeJSON(r, &req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}
	switch req.Tier {
	case string(domain.TierTemporal), string(domain.TierPower):
	default:
		openAIErr(w, http.StatusBadRequest, "tier must be temporal or power", "invalid_request_error")
		return
	}
	// Two gates, because either alone is a way to hand out a paid tier for free.
	//
	// The flag is the normal one and mirrors coin purchases. The adapter check is
	// the safety net: a "mock" payment adapter takes no money by definition, so
	// it must never be able to grant an entitlement even if the flag is switched
	// on by accident. Previously the handler wrote the tier whenever
	// CreateSubscription returned without error, and the mock adapter always does,
	// which made Temporal Memory -- unlimited turns, heavy models at no coin cost
	// -- obtainable by anyone who could type the request.
	if !s.cfg.SubscriptionsEnabled {
		openAIErr(w, http.StatusServiceUnavailable, "subscriptions are not available on this instance", "invalid_request_error")
		return
	}
	if strings.EqualFold(s.cfg.Payments, "mock") {
		s.log.Error("refusing a paid tier with a mock payment adapter",
			"user", u.ID, "tier", req.Tier)
		openAIErr(w, http.StatusServiceUnavailable, "payments are not configured on this instance", "invalid_request_error")
		return
	}
	subID, err := s.pay.CreateSubscription(r.Context(), u.ID, req.Tier)
	if err != nil {
		openAIErr(w, http.StatusInternalServerError, "could not start subscription", "server_error")
		return
	}
	if _, err := s.store.Pool().Exec(r.Context(),
		`UPDATE users SET tier = $2 WHERE id = $1`, u.ID, req.Tier); err != nil {
		openAIErr(w, http.StatusInternalServerError, "could not upgrade tier", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"subscription_id": subID, "tier": req.Tier})
}

// --- models / chat / memory ---------------------------------------------

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request, u *domain.User) {
	models, err := s.models.Models(r.Context())
	if err != nil {
		openAIErr(w, http.StatusBadGateway, "model backend unavailable", "server_error")
		return
	}
	type entry struct {
		ID    string `json:"id"`
		Heavy bool   `json:"heavy"`
		Cost  int64  `json:"cost_coins"`
	}
	out := make([]entry, 0, len(models))
	for _, m := range models {
		out = append(out, entry{ID: m, Heavy: s.cfg.IsHeavyModel(m), Cost: s.gate.HeavyModelCost(m)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": out})
}

func (s *Server) handleConversations(w http.ResponseWriter, r *http.Request, u *domain.User) {
	cs, err := s.store.Conversations(r.Context(), u.ID, 50)
	if err != nil {
		openAIErr(w, http.StatusInternalServerError, "could not list conversations", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"conversations": cs})
}

// looksLikeCountry reports whether s is shaped like an ISO 3166-1 alpha-2 code.
func looksLikeCountry(s string) bool {
	if len(s) != 2 {
		return false
	}
	for i := 0; i < 2; i++ {
		c := s[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) {
			return false
		}
	}
	return true
}

type createConversationRequest struct {
	CharacterID  *string  `json:"character_id"`
	CharacterIDs []string `json:"character_ids"`
	Title        string   `json:"title"`
	Model        string   `json:"model"`
}

func (s *Server) handleCreateConversation(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req createConversationRequest
	if err := decodeJSON(r, &req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}
	if req.Title == "" {
		req.Title = "New chat"
	}
	if req.Model == "" {
		req.Model = s.cfg.ModelDefault
	}
	// A single-character chat has to name a character the caller owns. The group
	// path below has always checked this; the direct path did not, which let any
	// authenticated user seed a conversation from another account's card and read
	// its greeting back. 404 rather than 403 so the existence of the id stays
	// unconfirmable, matching every other character read in this file.
	if req.CharacterID != nil && strings.TrimSpace(*req.CharacterID) != "" {
		if err := s.store.CharacterUsableBy(r.Context(), u.ID, strings.TrimSpace(*req.CharacterID)); err != nil {
			openAIErr(w, http.StatusNotFound, "character not found", "invalid_request_error")
			return
		}
	} else {
		req.CharacterID = nil
	}
	c := &domain.Conversation{ID: newID(), UserID: u.ID, CharacterID: req.CharacterID,
		Title: req.Title, Model: req.Model}
	if len(req.CharacterIDs) > 0 {
		// Group rooms name their roster explicitly; every id must be a
		// character the caller owns, enforced by the store below.
		seen := map[string]bool{}
		for _, id := range req.CharacterIDs {
			id = strings.TrimSpace(id)
			if id == "" || seen[id] {
				openAIErr(w, http.StatusBadRequest, "character_ids must be unique and non-empty", "invalid_request_error")
				return
			}
			seen[id] = true
			if err := s.store.CharacterUsableBy(r.Context(), u.ID, id); err != nil {
				openAIErr(w, http.StatusNotFound, "character not found", "invalid_request_error")
				return
			}
		}
		c.Kind = domain.ConversationGroup
		c.CharacterID = nil
		c.CharacterIDs = req.CharacterIDs
	}
	if err := s.store.CreateConversation(r.Context(), c); err != nil {
		openAIErr(w, http.StatusInternalServerError, "could not create conversation", "server_error")
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

func (s *Server) handleMessages(w http.ResponseWriter, r *http.Request, u *domain.User) {
	id := r.PathValue("id")
	// Ownership-scoped: an unscoped read let any authenticated user read any
	// transcript by UUID.
	msgs, err := s.store.MessagesForUser(r.Context(), u.ID, id, 500)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			// 404 rather than 403: a stranger should not learn that the id
			// exists at all.
			openAIErr(w, http.StatusNotFound, "conversation not found", "invalid_request_error")
			return
		}
		openAIErr(w, http.StatusInternalServerError, "could not load messages", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": msgs})
}

// handleMemoryCards lists the memory held for a character.
//
// Scope arrives as either a character id or a conversation id, because the
// client only has the conversation to hand at the point it opens this view, and
// making it work out which character that is would mean duplicating the
// conversation-to-character mapping in the client. Resolving it here keeps the
// mapping in one place.
func (s *Server) handleMemoryCards(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var charID *string
	if v := r.URL.Query().Get("character_id"); v != "" {
		charID = &v
	} else if convID := r.URL.Query().Get("conversation"); convID != "" {
		conv, err := s.store.ConversationScoped(r.Context(), u.ID, convID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				openAIErr(w, http.StatusNotFound, "conversation not found", "invalid_request_error")
				return
			}
			openAIErr(w, http.StatusInternalServerError, "could not resolve the conversation", "server_error")
			return
		}
		charID = conv.CharacterID
	}
	cards, err := s.store.MemoryCards(r.Context(), u.ID, charID, 200)
	if err != nil {
		openAIErr(w, http.StatusInternalServerError, "could not load memory", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cards": cards})
}

// memoryCardRequest is the body for creating or editing a memory card.
//
// Layer is accepted on create and ignored on update. It is named explicitly
// rather than inferred so the client can state which layer it means, and the
// store then refuses anything it does not own the right to write.
type memoryCardRequest struct {
	Layer          string  `json:"layer"`
	Kind           string  `json:"kind"`
	Subject        string  `json:"subject"`
	Predicate      string  `json:"predicate"`
	Object         string  `json:"object"`
	Content        string  `json:"content"`
	CharacterID    *string `json:"character_id"`
	Conversation   string  `json:"conversation"`
	ConversationID *string `json:"conversation_id"`
	Pinned         bool    `json:"pinned"`
}

// memoryCardError maps a storage rejection onto a status code.
//
// A rejected edit is the client's problem, not a server fault, and answering 500
// would tell the UI to offer a retry for something retrying cannot fix.
func memoryCardError(w http.ResponseWriter, err error, verb string) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		openAIErr(w, http.StatusNotFound, "memory card not found", "invalid_request_error")
	case errors.Is(err, store.ErrNotEditable):
		openAIErr(w, http.StatusForbidden, err.Error(), "invalid_request_error")
	case errors.Is(err, store.ErrEmptyMemory),
		errors.Is(err, store.ErrMemoryTooLong),
		errors.Is(err, store.ErrBadMemoryKind):
		openAIErr(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
	default:
		openAIErr(w, http.StatusInternalServerError, "could not "+verb+" card", "server_error")
	}
}

func (s *Server) handleCreateMemoryCard(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req memoryCardRequest
	if err := decodeJSON(r, &req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}
	layer := strings.TrimSpace(req.Layer)
	if layer == "" {
		layer = "L1"
	}
	// When a conversation is given, the character comes from it rather than from
	// the request. The client reaches this from a channel and has no character id
	// to send, and accepting one it could have invented would let a card be
	// filed against a character it was never about -- which then gets recalled
	// into unrelated conversations.
	if convID := strings.TrimSpace(req.Conversation); convID != "" {
		conv, err := s.store.ConversationScoped(r.Context(), u.ID, convID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				openAIErr(w, http.StatusNotFound, "conversation not found", "invalid_request_error")
				return
			}
			openAIErr(w, http.StatusInternalServerError, "could not resolve the conversation", "server_error")
			return
		}
		req.CharacterID = conv.CharacterID
		req.ConversationID = &conv.ID
	}
	if req.CharacterID != nil && strings.TrimSpace(*req.CharacterID) != "" {
		trimmed := strings.TrimSpace(*req.CharacterID)
		if err := s.store.CharacterUsableBy(r.Context(), u.ID, trimmed); err != nil {
			openAIErr(w, http.StatusBadRequest, "character not found", "invalid_request_error")
			return
		}
		req.CharacterID = &trimmed
	}
	card := domain.MemoryCard{
		UserID:         u.ID,
		CharacterID:    req.CharacterID,
		ConversationID: req.ConversationID,
		Layer:          layer,
		Kind:           req.Kind,
		Subject:        req.Subject,
		Predicate:      req.Predicate,
		Object:         req.Object,
		Content:        req.Content,
		Pinned:         req.Pinned,
	}
	if err := s.store.CreateMemoryCard(r.Context(), &card); err != nil {
		memoryCardError(w, err, "create")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"card": card})
}

func (s *Server) handleUpdateMemoryCard(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req memoryCardRequest
	if err := decodeJSON(r, &req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}
	// A partial edit must not silently blank a field the client did not send, so
	// content is required rather than defaulted: this is a full replace of the
	// card's text, which is what the UI's editor produces.
	if err := s.store.UpdateMemoryCard(r.Context(), u.ID, r.PathValue("id"),
		req.Content, req.Kind, req.Pinned); err != nil {
		memoryCardError(w, err, "update")
		return
	}
	cards, err := s.store.MemoryCards(r.Context(), u.ID, nil, 200)
	if err != nil {
		openAIErr(w, http.StatusInternalServerError, "could not reload cards", "server_error")
		return
	}
	for _, c := range cards {
		if c.ID == r.PathValue("id") {
			writeJSON(w, http.StatusOK, map[string]any{"card": c})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

func (s *Server) handleDeleteMemoryCard(w http.ResponseWriter, r *http.Request, u *domain.User) {
	if err := s.store.DeleteMemoryCard(r.Context(), u.ID, r.PathValue("id")); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			openAIErr(w, http.StatusNotFound, "memory card not found", "invalid_request_error")
			return
		}
		openAIErr(w, http.StatusInternalServerError, "could not delete card", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// --- coin purchases ------------------------------------------------------

type purchaseRequest struct {
	Pack string `json:"pack"`
}

// handleCoinPacks publishes the price list so the client never hardcodes money
// amounts. Prices come from config, not from the request.
//
// enabled means a purchase will actually succeed: the flag on AND a real
// payment adapter. A mock adapter takes no money, and the purchase route
// refuses it, so advertising enabled there would be a button that always
// fails.
func (s *Server) handleCoinPacks(w http.ResponseWriter, r *http.Request, u *domain.User) {
	out := make([]config.CoinPack, 0, len(s.cfg.CoinPacks))
	for _, id := range []string{"small", "medium", "large"} {
		if p, ok := s.cfg.CoinPacks[id]; ok {
			p.ID = id
			out = append(out, p)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"packs":    out,
		"currency": s.cfg.CoinCurrency,
		"enabled":  s.cfg.CoinsEnabled && !strings.EqualFold(s.cfg.Payments, "mock"),
	})
}

func (s *Server) handleLVPacks(w http.ResponseWriter, r *http.Request, u *domain.User) {
	if !s.cfg.Linkvertise.Enabled {
		writeJSON(w, http.StatusOK, map[string]any{"packs": []any{}, "enabled": false})
		return
	}
	out := make([]config.LinkvertiseCoinPack, 0, len(s.cfg.Linkvertise.CoinPacks))
	for _, p := range s.cfg.Linkvertise.CoinPacks {
		out = append(out, p)
	}
	writeJSON(w, http.StatusOK, map[string]any{"packs": out, "enabled": true})
}

// handlePurchaseCoins takes payment for a coin pack and credits the coins.
//
// The coins and the money are both recorded in the ledger, so the balance is
// always explainable: the ref id ties the credit to the transaction. Packs are
// resolved server-side from the configured list; a client cannot invent an
// amount, only choose from what is on offer.
func (s *Server) handlePurchaseCoins(w http.ResponseWriter, r *http.Request, u *domain.User) {
	if !s.cfg.CoinsEnabled {
		openAIErr(w, http.StatusServiceUnavailable,
			"coin purchases are not available", "invalid_request_error")
		return
	}
	var req purchaseRequest
	if err := decodeJSON(r, &req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}
	pack, ok := s.cfg.CoinPacks[req.Pack]
	if !ok {
		openAIErr(w, http.StatusBadRequest, "unknown coin pack", "invalid_request_error")
		return
	}
	pack.ID = req.Pack
	// A mock payment adapter takes no money by definition, so it must
	// never be able to mint coins even if the flag is switched on by
	// accident. Mirrors the subscription gate.
	if strings.EqualFold(s.cfg.Payments, "mock") {
		s.log.Error("refusing coin purchase with a mock payment adapter", "user", u.ID, "pack", req.Pack)
		openAIErr(w, http.StatusServiceUnavailable, "payments are not configured on this instance", "invalid_request_error")
		return
	}
	txn, err := s.pay.PurchaseCoins(r.Context(), u.ID, req.Pack)
	if err != nil {
		s.log.Error("purchase coins", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not take payment", "server_error")
		return
	}
	bal, err := s.store.CreditCoins(r.Context(), u.ID, pack.Coins,
		domain.LedgerCoinPurchase, s.cfg.Payments, u.GeoTier, 1.0, &txn)
	if err != nil {
		s.log.Error("credit coin purchase", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not credit coins", "server_error")
		return
	}
	s.maybeRecoverOverage(r.Context(), u.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"transaction_id": txn,
		"pack":           pack.ID,
		"coins":          pack.Coins,
		"paid_cents":     pack.Cents,
		"currency":       s.cfg.CoinCurrency,
		"balance":        bal,
	})
}

// handleMemoryUsage reports the account's metered stored-memory bytes
// plus the pricing terms (WS-C overage): free quota, block size and
// price, and how many writes are deferred for lack of overage coins.
// Read-only; the client renders the meter from these fields.
func (s *Server) handleMemoryUsage(w http.ResponseWriter, r *http.Request, u *domain.User) {
	b, err := s.store.MemoryUsage(r.Context(), u.ID)
	if err != nil {
		openAIErr(w, http.StatusInternalServerError, "could not read memory usage", "server_error")
		return
	}
	deferred, err := s.store.MemoryDeferred(r.Context(), u.ID)
	if err != nil {
		openAIErr(w, http.StatusInternalServerError, "could not read memory usage", "server_error")
		return
	}
	resp := map[string]any{
		"bytes":           b,
		"quota_bytes":     s.cfg.MemoryQuotaBytes,
		"overage_block":   s.cfg.MemoryOverageBlock,
		"overage_price":   s.cfg.MemoryOveragePrice,
		"deferred_writes": deferred,
	}
	// Subscription state for the billing prompt: active window, grace
	// countdown, read lock, partial coverage (covered bytes), and
	// whether the balance is short.
	if sub, serr := s.store.MemorySub(r.Context(), u.ID); serr == nil && sub.HasRow {
		resp["sub_active_until"] = sub.ActiveUntil.UTC().Format(time.RFC3339)
		covered := s.cfg.MemoryQuotaBytes + sub.CoveredExtraBytes
		if covered < s.cfg.MemoryQuotaBytes {
			covered = s.cfg.MemoryQuotaBytes
		}
		resp["covered_bytes"] = covered
		if sub.GraceSince != nil {
			resp["grace_until"] = sub.GraceSince.Add(72 * time.Hour).UTC().Format(time.RFC3339)
			resp["read_locked"] = time.Now().UTC().After(sub.ActiveUntil) && b > covered
			resp["prompt_earn"] = sub.PromptEarn
			var owed int64
			if b > s.cfg.MemoryQuotaBytes {
				excess := b - s.cfg.MemoryQuotaBytes
				owed = (excess + s.cfg.MemoryOverageBlock - 1) / s.cfg.MemoryOverageBlock
			}
			resp["blocks_owed"] = owed
		}
	}
	writeJSON(w, http.StatusOK, resp)
}
