// Package stoatcompat is the private backend's Stoat-protocol facade.
//
// The public Stoat-derived frontend speaks the Stoat HTTP + WebSocket API
// (RevoltConfig discovery, X-Session-Token auth, Ready event, resource
// collections). This package translates that protocol onto the platform's
// own storage and auth without exposing any backend internals: every value
// crossing this boundary is a presentation DTO built by the projectors in
// ready.go, never a storage row, migration detail, prompt, model name, or
// internal URL.
//
// Scope is intentionally narrow. Only the endpoints the fork's boot and chat
// paths call are served; anything else returns 404 so missing coverage is
// visible in tests instead of silently half-working.
package stoatcompat

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/mst/charplatform/internal/auth"
	"github.com/mst/charplatform/internal/bus"
	"github.com/mst/charplatform/internal/devices"
	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/enforcement"
	"github.com/mst/charplatform/internal/flags"
	"github.com/mst/charplatform/internal/geoasn"
	"github.com/mst/charplatform/internal/review"
	"github.com/mst/charplatform/internal/store"
)

// CompatStore is the exact storage surface the facade needs. *store.Store
// satisfies it; tests substitute a fake. Keeping the interface narrow pins
// the privacy boundary: the facade cannot reach tables it has no business
// projecting.
type CompatStore interface {
	UserByEmail(ctx context.Context, email string) (*domain.User, error)
	UserBySessionHash(ctx context.Context, tokenHash string) (*domain.User, error)
	IssueEmailVerifyToken(ctx context.Context, userID string, ttl time.Duration) (string, error)
	EnqueueMail(ctx context.Context, toEmail, template, subject, body string) (string, error)
	PutSession(ctx context.Context, tokenHash, userID string, expiresAt time.Time) error
	DeleteSession(ctx context.Context, tokenHash string) error
	// Moderation surface: strikes, suspension, and attestation flags.
	// Narrow on purpose — the facade can record and enforce, never audit.
	RecordStrike(ctx context.Context, userID, reason string) (int, error)
	SetSuspended(ctx context.Context, userID string, suspended bool) error
	DebitCoins(ctx context.Context, userID string, amount int64, reason, source, geoTier string, multiplier float64, refID *string) (int64, error)
	GroupCapacity(ctx context.Context, userID string) (int, error)
	SetSuspendedIP(ctx context.Context, userID, ipHash string) error
	DeleteSessionsForUser(ctx context.Context, userID string) (int64, error)
	SetAttestation(ctx context.Context, userID string, score int, blocked bool, flagsJSON string) error
	// Suspension-audit surface: the facade's own suspend path files the
	// same appeal receipts, linkage flags, and review snapshots as the
	// first-party path, so no door bans without a paper trail.
	UserByID(ctx context.Context, id string) (*domain.User, error)
	StrikesForUser(ctx context.Context, userID string) ([]store.StrikeRef, error)
	FlagsForUser(ctx context.Context, userID string, since time.Time) ([]flags.Flag, error)
	RecordFlag(ctx context.Context, f flags.Flag) error
	RecordAppealWithRef(ctx context.Context, userID string, waveID, caseID *string, reasonCode, flow string) (string, error)
	ClassifySuspension(ctx context.Context, userID, reason, caseID string) (string, string)
	SetBanReason(ctx context.Context, userID, code string, detail any) error
	// Test-account immunity + audit parity with the first-party door:
	// the facade refuses test accounts exactly like suspendAccount.
	IsTestAccount(ctx context.Context, userID string) (bool, error)
	LogEnforcement(ctx context.Context, waveID, userID *string, action string, reasons map[string]any) error
	// Quarantine surface: the facade evaluates the same ingress gate and
	// enforces the same pending-session restriction as the first party.
	CreateQuarantine(ctx context.Context, userID, sessionTokenHash, deviceHash, subnetHash, ipHash, userAgent, ja3, ja4 string, buckets map[string]string) error
	UpdateQuarantineGeo(ctx context.Context, sessionTokenHash string, asn int64, org, country string, lat, lon float64, datacenter, proxy bool) error
	SessionQuarantined(ctx context.Context, sessionTokenHash string) (bool, error)
	SeenSubnet(ctx context.Context, userID, subnetHash string, since time.Time) (bool, error)
	CompatID(ctx context.Context, kind, platformID string, ts time.Time) (string, error)
	PlatformIDByCompatID(ctx context.Context, kind, compatID string) (string, error)
	ListCharacters(ctx context.Context, userID string, limit int) ([]domain.Character, error)
	CharacterForUser(ctx context.Context, userID, characterID string) (*domain.Character, error)
	Conversations(ctx context.Context, userID string, limit int) ([]domain.Conversation, error)
	ConversationForUser(ctx context.Context, userID, conversationID string) (*domain.Conversation, error)
	ConversationParticipants(ctx context.Context, userID, conversationID string) ([]string, error)
	ConversationReadCursor(ctx context.Context, userID, conversationID string) (string, error)
	SetConversationRead(ctx context.Context, userID, conversationID, messageID string) error
	LatestVisibleMessageID(ctx context.Context, userID, conversationID string) (string, error)
	MessageForUser(ctx context.Context, userID, conversationID, messageID string) (*domain.Message, error)
	MessagesForUser(ctx context.Context, userID, conversationID string, limit int) ([]domain.Message, error)
	ChannelMessages(ctx context.Context, userID, conversationID string, q store.ChannelMessageQuery) ([]domain.Message, error)
	ChannelSearch(ctx context.Context, userID, conversationID string, q store.ChannelSearchQuery) ([]domain.Message, error)
	AddMessage(ctx context.Context, userID string, m *domain.Message) error
	EditMessage(ctx context.Context, userID, conversationID, messageID, content string) (*domain.Message, error)
	DeleteMessage(ctx context.Context, userID, conversationID, messageID string) error
	DeleteCharacter(ctx context.Context, userID, characterID string) error
	PinMessage(ctx context.Context, userID, conversationID, messageID string) error
	UnpinMessage(ctx context.Context, userID, conversationID, messageID string) error
	AddReaction(ctx context.Context, userID, conversationID, messageID, emoji string) error
	RemoveReaction(ctx context.Context, userID, conversationID, messageID, emoji string, removeAll bool) error
	Reactions(ctx context.Context, userID, conversationID, messageID string) (map[string][]string, error)
	// Alternate takes of one turn: a re-roll keeps the reply it replaces and
	// supersedes it, so the transcript shows one take and the others stay
	// reachable.
	MessageVariant(ctx context.Context, userID, conversationID, messageID string) (store.MessageVariantState, error)
	ConversationVariants(ctx context.Context, conversationID string) (map[string]store.MessageVariantState, error)
	SetMessageVariantGroup(ctx context.Context, userID, conversationID, messageID, group string) error
	ActivateMessageVariant(ctx context.Context, userID, conversationID, group, keepID string) ([]string, error)
	LastAssistantMessage(ctx context.Context, userID, conversationID string) (*domain.Message, error)
	// SetConversationModel pins a chat to one model, or clears the pin.
	SetConversationModel(ctx context.Context, userID, conversationID, model string) error
	UpdateConversation(ctx context.Context, userID, conversationID, title, model string) (*domain.Conversation, error)
	// ArchiveConversation takes a chat off the sidebar without destroying its
	// transcript, so re-adding the character later starts clean.
	ArchiveConversation(ctx context.Context, userID, conversationID string) error
	CreateConversation(ctx context.Context, c *domain.Conversation) error
	CreateUser(ctx context.Context, u *domain.User) error
	ListPublicCharacters(ctx context.Context, query string, tags []string, includeMature bool, limit int) ([]domain.Character, error)
	// PublicAvatarURLs indexes the portraits that arrived with public cards, so
	// the avatar endpoint can serve a real picture instead of initials.
	PublicAvatarURLs(ctx context.Context) (map[string]string, error)
	ClonePublicCharacter(ctx context.Context, userID, characterID string) (*domain.Character, error)
	PublishCharacter(ctx context.Context, userID, characterID, visibility string, samplePrompts []string) (*domain.Character, error)
	CompatSettings(ctx context.Context, userID string, keys []string) (map[string]store.CompatSetting, error)
	SetCompatSetting(ctx context.Context, userID, key string, revision int64, value string) error
	ImportRemoteCard(ctx context.Context, userID string, card store.RemoteCard) (*domain.Character, error)

	// Storylines. SoftReset opens a fresh conversation at the card's greeting;
	// BranchConversation replays history up to a message and diverges. Neither
	// touches the conversation it came from.
	SoftReset(ctx context.Context, userID, conversationID string) (*domain.Conversation, error)
	BranchConversation(ctx context.Context, userID, conversationID, messageID, label string) (*domain.Conversation, error)
	// LatestDirectConversationForCharacter picks the storyline to branch from when
	// the caller addressed the character rather than a specific chat.
	LatestDirectConversationForCharacter(ctx context.Context, userID, characterID string) (*domain.Conversation, error)

	// Engagement. RecordEngagement appends reader signals and folds them into
	// the same transaction, so the log and the scores cannot disagree.
	RecordEngagement(ctx context.Context, userID string, events []store.EngagementEvent) (int, error)
	AffinityScores(ctx context.Context, userID string, limit int) ([]store.AffinityScore, error)
	ServedCardIDs(ctx context.Context, userID string, since time.Duration) (map[string]struct{}, error)
	RecordServed(ctx context.Context, userID string, n int) error
}

var _ CompatStore = (*store.Store)(nil)

// QuotaError reports a generation refused by the usage gate. The facade maps
// it to 402 so the client can surface the pay-or-wait state honestly.
type QuotaError struct {
	Reason string
}

func (e *QuotaError) Error() string { return "quota exceeded: " + e.Reason }

// Generator produces one assistant reply in a conversation and persists it.
// The production implementation lives in the api package (it owns the model
// backends, gate, and memory); tests substitute a fake.
type Generator interface {
	GenerateReply(ctx context.Context, u *domain.User, conv *domain.Conversation, char *domain.Character, history []domain.Message) (*domain.Message, error)
	// Models lists the models a chat may be pinned to. The facade owns no model
	// configuration of its own, so it asks the same component that would run the
	// turn -- otherwise the picker could offer a model generation would refuse.
	Models(ctx context.Context) ([]ModelOption, error)
}

// ModelOption is one selectable model, with what a turn on it costs.
type ModelOption struct {
	ID string `json:"id"`
	// Heavy marks the pricier tier, so the client can label it.
	Heavy bool  `json:"heavy"`
	Cost  int64 `json:"cost"`
	// Default marks the deployment's own choice, which is what a chat uses until
	// someone picks otherwise.
	Default bool `json:"default"`
}

// Facade serves the Stoat-compatible API under /api/stoat.
type Facade struct {
	store   CompatStore
	auth    *auth.Manager
	log     *slog.Logger
	baseURL string
	now     func() time.Time
	hub   *Hub
	gen   Generator

	// devices correlates device fingerprints for anti-abuse. Nil when the
	// devices database is not provisioned: every check using it fails
	// open (no correlation) rather than failing the request.
	devices *devices.Store
	// suspendDryRun records strikes and logs would-be suspensions without
	// executing them. Defaults false: enforcement is live, and the appeal
	// lifecycle is the remedy for a wrong call. The flag remains as an
	// emergency kill-switch.
	suspendDryRun bool
	// switches optionally overrides suspendDryRun at fire time (portal
	// kill-switch), shared with the first-party server and wave engine.
	switches *enforcement.Switchboard
	// review holds snapshots of automated bans for human verdicts. Nil
	// when unprovisioned: suspensions still execute, minus the receipt.
	review *review.Store
	// geoasn resolves IPs to network identity for quarantine Tier 2.
	// Nil when unconfigured: velocity analysis abstains everywhere.
	geoasn *geoasn.DB
	// bus carries inspection wake-ups. Nil when unconfigured: the
	// database sweep stands alone.
	bus *bus.Bus

	// avatars records display names by protocol user id as they are
	// projected, so the unauthenticated avatar endpoint can initial them
	// without a session or an ownership check.
	avatarsMu sync.Mutex
	avatars   map[string]string

	// remoteAvatars maps avatar compat id to the portrait that came with the
	// public card it was imported from, so the assets endpoint can serve a real
	// picture instead of generated initials.
	remoteAvatarsMu sync.Mutex
	remoteAvatars   map[string]string
	remoteAvatarsAt time.Time

	// portraitCache holds fetched portraits in memory: the assets endpoint is
	// hit once per rail icon per page load, and every miss is a request to
	// somebody else's CDN.
	portraitCacheMu sync.Mutex
	portraitCache   map[string]portraitEntry
}

// portraitEntry is one cached image plus when it was stored.
type portraitEntry struct {
	ctype string
	raw   []byte
	at    time.Time
}

// tokenSecret salts registration IP hashes. Set once at startup by the
// service that owns configuration; the refresh tool never registers, so
// it leaves this unset and registration IP attribution is skipped there.
var tokenSecret []byte

// SetTokenSecret wires configuration that lives outside the facade.
func SetTokenSecret(b []byte) { tokenSecret = b }

// New builds a Facade over the platform's store and session manager.
func New(st CompatStore, am *auth.Manager, log *slog.Logger) *Facade {
	return &Facade{store: st, auth: am, log: log, now: time.Now, hub: newHub(),
		avatars: map[string]string{}, suspendDryRun: false}
}

// SetBaseURL configures the public base URL used for verification links.
func (f *Facade) SetBaseURL(url string) { f.baseURL = strings.TrimRight(strings.TrimSpace(url), "/") }

// SetReviewStore wires the human-review copy store. Nil (the default) is
// valid: suspensions execute without a receipt when unprovisioned.
func SetReviewStore(f *Facade, st *review.Store) { f.review = st }

// SetGeoASN wires the ASN range table. Nil (the default) is valid:
// velocity analysis abstains without it.
func SetGeoASN(f *Facade, db *geoasn.DB) { f.geoasn = db }

// SetBus wires the inspection wake-up stream. Nil (the default) is
// valid: the database sweep stands alone.
func SetBus(f *Facade, b *bus.Bus) { f.bus = b }

// SetDevicesStore wires the anti-abuse device store. Nil (the default) is
// valid: device checks fail open without it.
func SetDevicesStore(f *Facade, st *devices.Store) { f.devices = st }

// SetSuspendDryRun switches strike enforcement between logging and
// executing. Pass an explicit false to go live.
func SetSuspendDryRun(f *Facade, dryRun bool) { f.suspendDryRun = dryRun }

// SetSwitchboard shares the portal kill-switch board. Nil (the default)
// is valid: the constructor flag rules, as before.
func SetSwitchboard(f *Facade, b *enforcement.Switchboard) { f.switches = b }

// avatarName returns the recorded display name for one protocol user id.
func (f *Facade) avatarName(compatID string) string {
	f.avatarsMu.Lock()
	defer f.avatarsMu.Unlock()
	return f.avatars[compatID]
}

// recordAvatar remembers the display name behind one protocol user id.
func (f *Facade) recordAvatar(compatID, name string) {
	if compatID == "" || name == "" {
		return
	}
	f.avatarsMu.Lock()
	defer f.avatarsMu.Unlock()
	f.avatars[compatID] = name
}

// SetGenerator attaches the reply producer. Sends without a generator persist
// the user's message but produce no reply; production always sets one.
func (f *Facade) SetGenerator(g Generator) { f.gen = g }

// Mount registers every facade route. throttle wraps the credential endpoint
// exactly like the first-party login so both doors share one abuse budget.
func (f *Facade) Mount(mux *http.ServeMux, throttle func(http.Handler) http.Handler) {
	mux.HandleFunc("GET /api/stoat/{$}", f.handleConfig)
	mux.Handle("POST /api/stoat/auth/session/login",
		throttle(http.HandlerFunc(f.handleLogin)))
	mux.HandleFunc("POST /api/stoat/auth/session/logout", f.handleLogout)
	mux.HandleFunc("GET /api/stoat/onboard/hello", f.handleOnboardHello)
	mux.HandleFunc("POST /api/stoat/onboard/complete", f.handleOnboardComplete)
	mux.HandleFunc("GET /api/stoat/sync/unreads", f.handleSyncUnreads)
	mux.HandleFunc("GET /api/stoat/events", f.handleEvents)

	mux.HandleFunc("GET /api/stoat/users/{id}", f.handleGetUser)
	mux.HandleFunc("GET /api/stoat/users/{id}/profile", f.handleGetProfile)
	mux.HandleFunc("GET /api/stoat/users/{id}/dm", f.handleOpenDM)
	mux.HandleFunc("GET /api/stoat/users/dms", f.handleListDMs)

	mux.HandleFunc("GET /api/stoat/channels/{id}", f.handleGetChannel)
	mux.HandleFunc("PATCH /api/stoat/channels/{id}", f.handleEditChannel)
	mux.HandleFunc("POST /api/stoat/channels/{id}/reset", f.handleSoftReset)
	mux.HandleFunc("POST /api/stoat/channels/{id}/branch", f.handleBranch)
	mux.HandleFunc("GET /api/stoat/models", f.handleModels)
	mux.HandleFunc("DELETE /api/stoat/channels/{id}", f.handleDeleteChannel)
	mux.HandleFunc("GET /api/stoat/channels/{id}/members", f.handleChannelMembers)
	mux.HandleFunc("GET /api/stoat/channels/{id}/messages", f.handleListMessages)
	mux.HandleFunc("POST /api/stoat/channels/{id}/messages", f.handleSendMessage)
	mux.HandleFunc("POST /api/stoat/channels/{id}/search", f.handleSearchMessages)
	mux.HandleFunc("GET /api/stoat/channels/{id}/messages/{msg}", f.handleGetMessage)
	mux.HandleFunc("PATCH /api/stoat/channels/{id}/messages/{msg}", f.handleEditMessage)
	mux.HandleFunc("DELETE /api/stoat/channels/{id}/messages/{msg}", f.handleDeleteMessage)
	mux.HandleFunc("POST /api/stoat/channels/{id}/messages/{msg}/regenerate", f.handleRegenerateMessage)
	mux.HandleFunc("POST /api/stoat/channels/{id}/messages/{msg}/variant", f.handleSwitchVariant)
	mux.HandleFunc("POST /api/stoat/channels/{id}/messages/{msg}/pin", f.handlePinMessage)
	mux.HandleFunc("DELETE /api/stoat/channels/{id}/messages/{msg}/pin", f.handleUnpinMessage)
	mux.HandleFunc("PUT /api/stoat/channels/{id}/messages/{msg}/reactions/{emoji}", f.handleAddReaction)
	mux.HandleFunc("DELETE /api/stoat/servers/{id}", f.handleDeleteServer)
	mux.HandleFunc("DELETE /api/stoat/channels/{id}/messages/{msg}/reactions/{emoji}", f.handleRemoveReaction)
	mux.HandleFunc("PUT /api/stoat/channels/{id}/ack/{msg}", f.handleAck)

	mux.Handle("POST /api/stoat/auth/account/create",
		throttle(http.HandlerFunc(f.handleAccountCreate)))
	mux.HandleFunc("GET /api/stoat/discover/characters", f.handleCatalogList)
	mux.HandleFunc("POST /api/stoat/discover/characters/{id}/clone", f.handleCatalogClone)
	mux.HandleFunc("GET /api/stoat/discover/public", f.handlePublicList)
	mux.HandleFunc("GET /api/stoat/discover/for-you", f.handleForYou)
	mux.HandleFunc("POST /api/stoat/engagement", f.handleRecordEngagement)
	mux.HandleFunc("GET /api/stoat/me/affinity", f.handleAffinity)
	mux.HandleFunc("POST /api/stoat/discover/public/clone", f.handlePublicClone)
	mux.HandleFunc("POST /api/stoat/discover/public/import", f.handlePublicImport)
	mux.HandleFunc("POST /api/stoat/discover/public/ingest", f.handlePublicIngest)
	mux.HandleFunc("POST /api/stoat/discover/public/assisted-clone", f.handlePublicAssistedClone)
	mux.HandleFunc("GET /api/stoat/discover/public/avatar", f.handlePublicAvatar)
	mux.HandleFunc("POST /api/stoat/characters/{id}/publish", f.handleCharacterPublish)
	mux.HandleFunc("POST /api/stoat/channels/group", f.handleCreateGroup)
	mux.HandleFunc("POST /api/stoat/sync/settings/fetch", f.handleSyncSettingsFetch)
	mux.HandleFunc("POST /api/stoat/sync/settings/set", f.handleSyncSettingsSet)
	mux.HandleFunc("GET /api/stoat/servers/{id}/members", f.handleServerMembers)
	mux.HandleFunc("POST /api/stoat/servers/{id}/channels", f.handleServerCreateChannel)
	mux.HandleFunc("GET /api/stoat/users/{id}/default_avatar", f.handleDefaultAvatar)
	mux.HandleFunc("GET /api/stoat/assets/{tag}/{id}", f.handleAsset)

	// Registered last: unknown facade paths answer JSON, never the SPA.
	mux.HandleFunc("/api/stoat/", f.handleUnknown)
}

// sessionUser resolves the caller from the Stoat X-Session-Token header. The
// raw token never leaves this function; only its hash touches storage.
// Suspended accounts resolve to nothing: a token minted before the wave
// must not survive on this door either.
func (f *Facade) sessionUser(r *http.Request) (*domain.User, bool) {
	raw := r.Header.Get("X-Session-Token")
	if raw == "" {
		return nil, false
	}
	u, err := f.store.UserBySessionHash(r.Context(), f.auth.Hash(raw))
	if err != nil {
		return nil, false
	}
	if u.Suspended {
		return nil, false
	}
	// Unverified accounts cannot use the facade: email verification is
	// required before any access, matching the first-party gate.
	if u.EmailVerifiedAt == nil {
		return nil, false
	}
	// Device quarantine, mirroring the first-party middleware: a pending
	// session resolves to nothing on this door (the first-party status
	// endpoint, which accepts X-Session-Token, is the poll target).
	if q, qerr := f.store.SessionQuarantined(r.Context(), f.auth.Hash(raw)); qerr == nil && q {
		return nil, false
	}
	return u, true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// compatErr answers with the Stoat error envelope. Types are stable protocol
// strings, never internal error text: backend failures all map to
// "InternalError" so stack details cannot leak through the public client.
func compatErr(w http.ResponseWriter, status int, typ string) {
	writeJSON(w, status, map[string]string{"type": typ})
}

// compatErrReason is compatErr plus a machine-readable cause. The client maps
// the reason to a sentence, so a failure can say what actually went wrong
// instead of every problem looking like "unknown character".
func compatErrReason(w http.ResponseWriter, status int, typ, reason string) {
	writeJSON(w, status, map[string]string{"type": typ, "reason": reason})
}

// fail maps a backend failure to a generic 500 without leaking internals.
func (f *Facade) fail(w http.ResponseWriter, op string, err error) {
	f.log.Error("stoatcompat "+op, "err", err)
	compatErr(w, http.StatusInternalServerError, "InternalError")
}
