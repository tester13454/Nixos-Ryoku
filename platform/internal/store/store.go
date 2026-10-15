// Package store is the Postgres persistence layer.
//
// Two invariants matter here and are enforced with SQL rather than Go:
//   - coins never go negative (a CHECK constraint plus a guarded UPDATE)
//   - balance mutations are atomic under concurrency (SELECT ... FOR UPDATE)
package store

import (
	"context"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mst/charplatform/internal/domain"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// ErrNotFound is returned when a lookup matches no row.
var ErrNotFound = errors.New("not found")

// ErrInsufficientCoins is returned when a debit would overdraw a balance.
var ErrInsufficientCoins = errors.New("insufficient coins")

// Store wraps a connection pool.
type Store struct {
	pool *pgxpool.Pool
	// byokAEAD encrypts user provider keys at rest (WS-B). Built by
	// EnsureAEAD from a server secret; nil disables BYOK writes.
	byokAEAD cipher.AEAD
}

// Open connects to Postgres and verifies reachability.
func Open(ctx context.Context, url string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse db url: %w", err)
	}
	// Fail fast rather than hanging on a bad socket.
	cfg.MaxConnLifetime = 30 * 60 * 1e9 // 30m in nanoseconds
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping: %w", err)
	}
	return &Store{pool: pool}, nil
}

func (s *Store) Close() { s.pool.Close() }

// Close releases the pool.
// newUUID returns a canonical hyphenated lowercase UUIDv4. The id columns are
// UUID type, so Postgres returns the hyphenated form whatever is supplied;
// generating it in that shape keeps in-memory values comparable with read-back
// ones.
func newUUID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("store: cannot read random bytes for an id: %v", err))
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant 10
	s := hex.EncodeToString(b)
	return s[0:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:32]
}

// compatIDAlphabet is Crockford's Base32 without I, L, O, or U. The decoder in
// the compatibility client derives timestamps from IDs, so these bytes must
// stay lexically sortable and exactly 26 characters long.
const compatIDAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// NewCompatID mints a ULID-shaped compatibility identifier whose first ten
// characters encode ts. The ID carries no platform identifier; the mapping row
// is the only link back.
func NewCompatID(ts time.Time) (string, error) {
	b := make([]byte, 10)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("compat id entropy: %w", err)
	}
	id := make([]byte, 0, 26)
	ms := uint64(ts.UTC().UnixMilli()) & ((1 << 48) - 1)
	for i := 0; i < 10; i++ {
		id = append(id, compatIDAlphabet[(ms>>(45-5*i))&31])
	}
	for i := 0; i < 10; i++ {
		for j := 0; j < 8; j += 5 {
			n := (int(b[i]) >> j) & 31
			id = append(id, compatIDAlphabet[n])
		}
	}
	return string(id[:26]), nil
}

// CompatID stores and returns a stable compatibility ID for one platform
// object. The caller-supplied timestamp controls lexical ordering.
func (s *Store) CompatID(ctx context.Context, kind, platformID string, ts time.Time) (string, error) {
	if kind != "user" && kind != "character-user" && kind != "server" && kind != "channel" && kind != "message" && kind != "catalog" && kind != "session" {
		return "", fmt.Errorf("compat id: unknown kind %q", kind)
	}
	if strings.TrimSpace(platformID) == "" {
		return "", fmt.Errorf("compat id: platform id is required")
	}
	for range 12 {
		id, err := NewCompatID(ts)
		if err != nil {
			return "", err
		}
		tag, err := s.pool.Exec(ctx,
			`INSERT INTO compat_ids (kind, platform_id, compat_id)
			 VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, kind, platformID, id)
		if err != nil {
			return "", fmt.Errorf("compat id insert: %w", err)
		}
		var out string
		err = s.pool.QueryRow(ctx,
			`SELECT compat_id FROM compat_ids WHERE kind=$1 AND platform_id=$2`,
			kind, platformID).Scan(&out)
		if err != nil {
			return "", fmt.Errorf("compat id lookup: %w", err)
		}
		_ = tag
		return out, nil
	}
	return "", fmt.Errorf("compat id: identifier collision; retry")
}

// PlatformIDByCompatID reverses a compatibility ID within one kind.
func (s *Store) PlatformIDByCompatID(ctx context.Context, kind, compatID string) (string, error) {
	var out string
	err := s.pool.QueryRow(ctx,
		`SELECT platform_id FROM compat_ids WHERE kind=$1 AND compat_id=$2`,
		kind, compatID).Scan(&out)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("compat id reverse lookup: %w", err)
	}
	return out, nil
}

// Pool exposes the underlying pool for health checks.
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// Migrate applies every embedded migration in lexical order. Migrations are
// idempotent (IF NOT EXISTS), so this is safe to call on every boot.
func (s *Store) Migrate(ctx context.Context) error {
	entries, err := migrationFS.ReadDir("migrations")
	if err != nil {
		return fmt.Errorf("read migrations: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		body, err := migrationFS.ReadFile("migrations/" + name)
		if err != nil {
			return fmt.Errorf("read %s: %w", name, err)
		}
		if _, err := s.pool.Exec(ctx, string(body)); err != nil {
			return fmt.Errorf("apply %s: %w", name, err)
		}
	}
	return nil
}

// --- Users ---------------------------------------------------------------

// userColumns is the single definition of what is loaded for an account.
//
// Consent fields live here rather than being fetched ad hoc: they were added to
// the account and would otherwise have been absent from one of the three read
// paths, and a consent flag that reads false because the column was not selected
// is worse than one that is not stored at all.
// `username` is here for the same reason as the consent fields: it is part of
// the account, and a read path that does not select it would hand back an account
// with no name for the character to call anybody.
const userColumns = `id, email, username, display_name, password_hash, tier, coins, geo_tier,
	store_country, consent_training, consent_version, consent_at, region,
	age_verified, coin_earning_blocked, risk_score, attestation_flags::text, registration_ip_hash, suspended,
	role, tos_agreed_at, policy_version, email_verified_at, age_hold, age_hold_since, created_at`

// prefixed qualifies a column list with a table alias, for a join.
func prefixed(cols string) string {
	parts := strings.Split(cols, ",")
	for i, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		parts[i] = "u." + p
	}
	return strings.Join(parts, ", ")
}

// scanUser reads one account row in userColumns order.
//
// registration_ip_hash scans through sql.NullString rather than COALESCE:
// the shared column list is also used prefixed (u.<col>) for joins, and a
// bare COALESCE(...) breaks under prefixing (u.COALESCE is not a column).
// A previous COALESCE-in-the-list fix for old NULL rows therefore broke
// every prefixed user lookup — i.e. all session auth — while the
// unprefixed paths kept working, which is why it presented as "login
// succeeds, everything after 401s".
func scanUser(row pgx.Row, u *domain.User) error {
	var regIP sql.NullString
	var holdSince sql.NullTime
	err := row.Scan(&u.ID, &u.Email, &u.Username, &u.DisplayName, &u.PasswordHash, &u.Tier, &u.Coins,
		&u.GeoTier, &u.StoreCountry, &u.ConsentTraining, &u.ConsentVersion, &u.ConsentAt,
		&u.Region, &u.AgeVerified, &u.CoinEarningBlocked, &u.RiskScore, &u.AttestationFlags,
		&regIP, &u.Suspended, &u.Role, &u.TosAgreedAt, &u.PolicyVersion, &u.EmailVerifiedAt,
		&u.AgeHold, &holdSince, &u.CreatedAt)
	if err != nil {
		return err
	}
	u.RegistrationIPHash = regIP.String
	if holdSince.Valid {
		t := holdSince.Time.UTC()
		u.AgeHoldSince = &t
	}
	return nil
}

// CreateUser inserts a new account.
func (s *Store) CreateUser(ctx context.Context, u *domain.User) error {
	err := s.pool.QueryRow(ctx,
		`INSERT INTO users (id, email, username, display_name, password_hash, tier, coins, geo_tier, store_country,
		                    consent_training, consent_version, consent_at, region, age_verified,
		                    coin_earning_blocked, risk_score, attestation_flags, registration_ip_hash,
		                    suspended, role, tos_agreed_at, policy_version)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17::jsonb,$18,$19,$20,$21,$22) RETURNING created_at`,
		u.ID, u.Email, u.Username, u.DisplayName, u.PasswordHash, u.Tier, u.Coins, u.GeoTier, u.StoreCountry,
		u.ConsentTraining, u.ConsentVersion, u.ConsentAt, u.Region, u.AgeVerified,
		u.CoinEarningBlocked, u.RiskScore, attestationJSON(u.AttestationFlags), u.RegistrationIPHash,
		u.Suspended, roleOrDefault(u.Role), u.TosAgreedAt, u.PolicyVersion,
	).Scan(&u.CreatedAt)
	if err != nil {
		return fmt.Errorf("create user: %w", err)
	}
	return nil
}

// roleOrDefault keeps the reviewer role out of every signup path: only
// an explicit operator UPDATE may promote an account, so inserts always
// land on 'user' unless the caller deliberately set otherwise.
func roleOrDefault(role string) string {
	if role == "" {
		return "user"
	}
	return role
}

// attestationJSON normalizes the flags payload for the JSONB column: empty
// means '{}', anything else must already be an object.
func attestationJSON(s string) string {
	if strings.TrimSpace(s) == "" {
		return "{}"
	}
	return s
}

// UserByEmail looks up an account by email.
func (s *Store) UserByEmail(ctx context.Context, email string) (*domain.User, error) {
	var u domain.User
	row := s.pool.QueryRow(ctx,
		`SELECT `+userColumns+` FROM users WHERE email = $1`, email,
	)
	if err := scanUser(row, &u); errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, fmt.Errorf("user by email: %w", err)
	}
	return &u, nil
}

// UserByID looks up an account by id.
func (s *Store) UserByID(ctx context.Context, id string) (*domain.User, error) {
	var u domain.User
	row := s.pool.QueryRow(ctx,
		`SELECT `+userColumns+` FROM users WHERE id = $1`, id,
	)
	if err := scanUser(row, &u); errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, fmt.Errorf("user by id: %w", err)
	}
	return &u, nil
}

// --- Sessions ------------------------------------------------------------

// PutSession stores a token hash with its expiry.
func (s *Store) PutSession(ctx context.Context, tokenHash, userID string, expiresAt time.Time) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1,$2,$3)`,
		tokenHash, userID, expiresAt)
	if err != nil {
		return fmt.Errorf("put session: %w", err)
	}
	return nil
}

// UserBySessionHash resolves a live session token hash to its user.
func (s *Store) UserBySessionHash(ctx context.Context, tokenHash string) (*domain.User, error) {
	var u domain.User
	row := s.pool.QueryRow(ctx,
		`SELECT `+prefixed(userColumns)+`
		 FROM sessions s JOIN users u ON u.id = s.user_id
		 WHERE s.token_hash = $1 AND s.expires_at > now()`, tokenHash,
	)
	if err := scanUser(row, &u); errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, fmt.Errorf("session lookup: %w", err)
	}
	return &u, nil
}

// DeleteSession revokes a single token.
func (s *Store) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, tokenHash)
	return err
}

// --- Coins (atomic) ------------------------------------------------------

// CreditCoins adds coins and appends a ledger row in one transaction.
func (s *Store) CreditCoins(ctx context.Context, userID string, amount int64, reason, source, geoTier string, multiplier float64, refID *string) (int64, error) {
	return s.adjust(ctx, userID, amount, reason, source, geoTier, multiplier, refID)
}

// DebitCoins removes coins, refusing to overdraw. The UPDATE guard makes the
// check and the write a single atomic step even under concurrent turns.
func (s *Store) DebitCoins(ctx context.Context, userID string, amount int64, reason, source, geoTier string, multiplier float64, refID *string) (int64, error) {
	if amount < 0 {
		return 0, fmt.Errorf("debit amount must be positive")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var balance int64
	err = tx.QueryRow(ctx,
		`UPDATE users SET coins = coins - $2
		 WHERE id = $1 AND coins >= $2
		 RETURNING coins`, userID, amount).Scan(&balance)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrInsufficientCoins
	}
	if err != nil {
		return 0, fmt.Errorf("debit: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO coin_ledger (user_id, delta, balance, reason, source, geo_tier, multiplier, ref_id)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		userID, -amount, balance, reason, source, geoTier, multiplier, refID); err != nil {
		return 0, fmt.Errorf("ledger insert: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit: %w", err)
	}
	return balance, nil
}

// adjust is the shared implementation behind CreditCoins.
//
// Credits must be positive: a negative amount here would bypass the
// overdraft guard in DebitCoins and silently drain a balance, so a
// misconfigured caller fails loudly instead of minting an overdraft.
func (s *Store) adjust(ctx context.Context, userID string, amount int64, reason, source, geoTier string, multiplier float64, refID *string) (int64, error) {
	if amount <= 0 {
		return 0, fmt.Errorf("credit amount must be positive")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var balance int64
	if err := tx.QueryRow(ctx,
		`UPDATE users SET coins = coins + $2 WHERE id = $1 RETURNING coins`,
		userID, amount).Scan(&balance); err != nil {
		return 0, fmt.Errorf("credit: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO coin_ledger (user_id, delta, balance, reason, source, geo_tier, multiplier, ref_id)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		userID, amount, balance, reason, source, geoTier, multiplier, refID); err != nil {
		return 0, fmt.Errorf("ledger insert: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit: %w", err)
	}
	return balance, nil
}

// AdRewardSeen reports whether a rewarded-view token was already credited.
func (s *Store) AdRewardSeen(ctx context.Context, token string) (bool, error) {
	var exists bool
	err := s.pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM ad_rewards WHERE token = $1)`, token).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("ad reward lookup: %w", err)
	}
	return exists, nil
}

// RecordAdReward stores a rewarded-view token for idempotent crediting.
func (s *Store) RecordAdReward(ctx context.Context, token, userID string, coins int64, network string) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO ad_rewards (token, user_id, coins, network) VALUES ($1,$2,$3,$4)`,
		token, userID, coins, network)
	return err
}

// Ledger lists recent entries for a user.
func (s *Store) Ledger(ctx context.Context, userID string, limit int) ([]domain.LedgerEntry, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id::text, user_id::text, delta, balance, reason, source, geo_tier, multiplier, ref_id, created_at
		 FROM coin_ledger WHERE user_id = $1 ORDER BY created_at DESC, id DESC LIMIT $2`,
		userID, limit)
	if err != nil {
		return nil, fmt.Errorf("ledger query: %w", err)
	}
	defer rows.Close()
	out := []domain.LedgerEntry{}
	for rows.Next() {
		var e domain.LedgerEntry
		if err := rows.Scan(&e.ID, &e.UserID, &e.Delta, &e.Balance, &e.Reason, &e.Source,
			&e.GeoTier, &e.Multiplier, &e.RefID, &e.CreatedAt); err != nil {
			return nil, fmt.Errorf("ledger scan: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// --- Consent (plan WS8 §2) ------------------------------------------------

// ErrUnknownConsentVersion is returned when an account is asked to agree to a
// notice version the server does not recognise.
var ErrUnknownConsentVersion = errors.New("unknown consent notice version")

// CurrentConsentVersion is the wording accounts agree to when they opt in.
//
// The version is stored alongside the flag because "agreed" without knowing to
// which notice is not consent, and the notice has to be able to change without
// invalidating or silently re-granting what people agreed to.
//
// Bumped when the *meaning* of the switch changed: model-data collection is
// now on by default for new accounts outside opt-in regions, so the promise
// being recorded differs from the 2026-10-06 wording. Existing rows keep
// their old version string untouched — the bump governs new agreements only,
// never rewrites history.
const CurrentConsentVersion = "2026-10-08"

// optInRegions must explicitly opt in to model-data collection; everywhere
// else new accounts default to collecting with an opt-out switch. EU-27
// plus the UK, where pre-ticked consent is not valid consent.
var optInRegions = map[string]bool{
	"AT": true, "BE": true, "BG": true, "HR": true, "CY": true, "CZ": true,
	"DK": true, "EE": true, "FI": true, "FR": true, "DE": true, "GR": true,
	"HU": true, "IE": true, "IT": true, "LV": true, "LT": true, "LU": true,
	"MT": true, "NL": true, "PL": true, "PT": true, "RO": true, "SK": true,
	"SI": true, "ES": true, "SE": true, "GB": true,
}

// knownCountries is the ISO 3166-1 alpha-2 set. Membership (not shape)
// decides whether a region string is real: a well-formed but fictitious
// code like "XX" must fail safe to opt-in, not opt a stranger's data in.
var knownCountries = map[string]bool{
	"AF": true, "AX": true, "AL": true, "DZ": true, "AS": true, "AD": true,
	"AO": true, "AI": true, "AQ": true, "AG": true, "AR": true, "AM": true,
	"AW": true, "AU": true, "AT": true, "AZ": true, "BS": true, "BH": true,
	"BD": true, "BB": true, "BY": true, "BE": true, "BZ": true, "BJ": true,
	"BM": true, "BT": true, "BO": true, "BQ": true, "BA": true, "BW": true,
	"BV": true, "BR": true, "IO": true, "BN": true, "BG": true, "BF": true,
	"BI": true, "CV": true, "KH": true, "CM": true, "CA": true, "KY": true,
	"CF": true, "TD": true, "CL": true, "CN": true, "CX": true, "CC": true,
	"CO": true, "KM": true, "CG": true, "CD": true, "CK": true, "CR": true,
	"CI": true, "HR": true, "CU": true, "CW": true, "CY": true, "CZ": true,
	"DK": true, "DJ": true, "DM": true, "DO": true, "EC": true, "EG": true,
	"SV": true, "GQ": true, "ER": true, "EE": true, "SZ": true, "ET": true,
	"FK": true, "FO": true, "FJ": true, "FI": true, "FR": true, "GF": true,
	"PF": true, "TF": true, "GA": true, "GM": true, "GE": true, "DE": true,
	"GH": true, "GI": true, "GR": true, "GL": true, "GD": true, "GP": true,
	"GU": true, "GT": true, "GG": true, "GN": true, "GW": true, "GY": true,
	"HT": true, "HM": true, "VA": true, "HN": true, "HK": true, "HU": true,
	"IS": true, "IN": true, "ID": true, "IR": true, "IQ": true, "IE": true,
	"IM": true, "IL": true, "IT": true, "JM": true, "JP": true, "JE": true,
	"JO": true, "KZ": true, "KE": true, "KI": true, "KP": true, "KR": true,
	"KW": true, "KG": true, "LA": true, "LV": true, "LB": true, "LS": true,
	"LR": true, "LY": true, "LI": true, "LT": true, "LU": true, "MO": true,
	"MG": true, "MW": true, "MY": true, "MV": true, "ML": true, "MT": true,
	"MH": true, "MQ": true, "MR": true, "MU": true, "YT": true, "MX": true,
	"FM": true, "MD": true, "MC": true, "MN": true, "ME": true, "MS": true,
	"MA": true, "MZ": true, "MM": true, "NA": true, "NR": true, "NP": true,
	"NL": true, "NC": true, "NZ": true, "NI": true, "NE": true, "NG": true,
	"NU": true, "NF": true, "MK": true, "MP": true, "NO": true, "OM": true,
	"PK": true, "PW": true, "PS": true, "PA": true, "PG": true, "PY": true,
	"PE": true, "PH": true, "PN": true, "PL": true, "PT": true, "PR": true,
	"QA": true, "RE": true, "RO": true, "RU": true, "RW": true, "BL": true,
	"SH": true, "KN": true, "LC": true, "MF": true, "PM": true, "VC": true,
	"WS": true, "SM": true, "ST": true, "SA": true, "SN": true, "RS": true,
	"SC": true, "SL": true, "SG": true, "SX": true, "SK": true, "SI": true,
	"SB": true, "SO": true, "ZA": true, "GS": true, "SS": true, "ES": true,
	"LK": true, "SD": true, "SR": true, "SJ": true, "SE": true, "CH": true,
	"SY": true, "TW": true, "TJ": true, "TZ": true, "TH": true, "TL": true,
	"TG": true, "TK": true, "TO": true, "TT": true, "TN": true, "TR": true,
	"TM": true, "TC": true, "TV": true, "UG": true, "UA": true, "AE": true,
	"GB": true, "US": true, "UM": true, "UY": true, "UZ": true, "VU": true,
	"VE": true, "VN": true, "VG": true, "VI": true, "WF": true, "EH": true,
	"YE": true, "ZM": true, "ZW": true,
}

// IsKnownCountry reports whether s is a real ISO 3166-1 alpha-2 code.
func IsKnownCountry(s string) bool {
	return knownCountries[strings.ToUpper(strings.TrimSpace(s))]
}

// PolicyVersion names the current ToS/Privacy/AUP text set. Bumped only
// when the wording changes; agreement rows keep the version they were
// made under.
const PolicyVersion = "2026.15"

// IsOptInRegion reports whether a country requires explicit opt-in.
func IsOptInRegion(country string) bool {
	return optInRegions[strings.ToUpper(strings.TrimSpace(country))]
}

// DefaultTrainingConsent reports the collection default for a new
// registration in region. Empty or unknown regions fail safe to opt-in
// (false): an unrecognized market must never silently opt someone in.
func DefaultTrainingConsent(region string) bool {
	region = strings.ToUpper(strings.TrimSpace(region))
	if region == "" {
		return false
	}
	return !IsOptInRegion(region)
}

// SetConsent records or withdraws agreement to use de-identified chats and
// ratings for model improvement.
//
// Withdrawing clears the timestamp as well as the flag: leaving a consent_at
// behind would keep implying a live agreement, which is the kind of record that
// turns into a compliance finding later.
func (s *Store) SetConsent(ctx context.Context, userID string, agree bool, version string) error {
	// An empty version means "the notice as it stands now", which is what the
	// API sends when the client did not specify one. A non-empty version that is
	// not the current one is refused rather than silently corrected: agreeing to
	// wording we did not show is exactly what storing a version prevents.
	version = strings.TrimSpace(version)
	if agree && version == "" {
		version = CurrentConsentVersion
	}
	if agree && version != CurrentConsentVersion {
		return ErrUnknownConsentVersion
	}
	var granted *string
	var at *time.Time
	if agree {
		granted = &version
		now := time.Now().UTC()
		at = &now
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE users
		    SET consent_training = $2, consent_version = $3, consent_at = $4
		  WHERE id = $1`,
		userID, agree, granted, at)
	if err != nil {
		return fmt.Errorf("set consent: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetRegion records where the owner is, which decides whether the notice is
// opt-in or notice-and-opt-out.
func (s *Store) SetRegion(ctx context.Context, userID, region string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE users SET region = $2 WHERE id = $1`,
		userID, strings.ToUpper(strings.TrimSpace(region)))
	if err != nil {
		return fmt.Errorf("set region: %w", err)
	}
	return nil
}

// SetPolicyAgreed stamps a policy agreement. One-way by API contract (no
// endpoint clears it); re-acknowledging overwrites with the same values.
func (s *Store) SetPolicyAgreed(ctx context.Context, userID, version string, at time.Time) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE users SET tos_agreed_at = $2, policy_version = $3 WHERE id = $1`,
		userID, at, version)
	if err != nil {
		return fmt.Errorf("set policy agreed: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetAgeVerified records the owner's confirmation that they are an adult. The
// plan excludes unverified accounts from model training data entirely, so this
// gates eligibility rather than being a preference.
func (s *Store) SetAgeVerified(ctx context.Context, userID string, verified bool) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE users SET age_verified = $2 WHERE id = $1`, userID, verified)
	if err != nil {
		return fmt.Errorf("set age verified: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// TrainingEligible reports whether an account's data may be used for model
// training, and why not when it may not.
//
// This is the single gate the training pipeline is supposed to ask. It is a
// function rather than a column because eligibility is a conjunction of several
// independent facts -- consent, age, tier, opt-out -- and scattering that logic
// across the pipeline is how an ineligible row eventually gets used.
func TrainingEligible(u *domain.User) (bool, string) {
	if u.ConsentTraining && u.ConsentVersion == nil {
		return false, "consent recorded without a notice version"
	}
	if !u.ConsentTraining {
		return false, "no consent"
	}
	if !u.AgeVerified {
		return false, "age not verified"
	}
	// The plan excludes BYOK and Temporal Memory accounts: one promises zero
	// logging and never uses its data for training, the other promises encrypted
	// personal storage excluded from training unless separately opted in.
	switch u.Tier {
	case domain.TierPower, domain.TierTemporal:
		return false, "tier promises data is not used for training"
	}
	return true, ""
}

// QueueDataRequest records an export or deletion request and returns its id.
//
// Recorded rather than performed: both are irreversible from the owner's side,
// and the plan asks for an auditable trail rather than a handler that quietly
// deletes a live account's data on a POST.
func (s *Store) QueueDataRequest(ctx context.Context, userID, kind string) (string, error) {
	id := newUUID()
	_, err := s.pool.Exec(ctx,
		`INSERT INTO data_requests (id, user_id, kind, status)
		 VALUES ($1,$2,$3,'queued')`,
		id, userID, kind)
	if err != nil {
		return "", fmt.Errorf("queue data request: %w", err)
	}
	return id, nil
}

// DataRequests lists an account's export/deletion requests, newest first.
func (s *Store) DataRequests(ctx context.Context, userID string, limit int) ([]map[string]any, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, kind, status, created_at, completed_at
		   FROM data_requests WHERE user_id = $1
		  ORDER BY created_at DESC LIMIT $2`, userID, limit)
	if err != nil {
		return nil, fmt.Errorf("data requests: %w", err)
	}
	defer rows.Close()

	out := make([]map[string]any, 0, limit)
	for rows.Next() {
		var id, kind, status string
		var created time.Time
		var completed *time.Time
		if err := rows.Scan(&id, &kind, &status, &created, &completed); err != nil {
			return nil, fmt.Errorf("data request scan: %w", err)
		}
		entry := map[string]any{
			"id": id, "kind": kind, "status": status,
			"created_at": created.UTC().Format(time.RFC3339),
		}
		if completed != nil {
			entry["completed_at"] = completed.UTC().Format(time.RFC3339)
		}
		out = append(out, entry)
	}
	return out, rows.Err()
}

// MaxUsernameRunes bounds the name characters call the reader.
//
// Small on purpose. The value is substituted verbatim into a prompt and sent to
// the model on every turn, so it has to be a name and not a paragraph.
const MaxUsernameRunes = 40

// ErrBadUsername is returned for a name that could not be used safely in a prompt.
var ErrBadUsername = errors.New("a username must be 1-40 characters with no line breaks or control characters")

// SetUsername records the name characters call the reader.
//
// An empty name clears it rather than storing "", so the account falls back to
// the generic name instead of being addressed as nothing.
func (s *Store) SetUsername(ctx context.Context, userID, username string) error {
	username = strings.TrimSpace(username)
	if username == "" {
		tag, err := s.pool.Exec(ctx,
			`UPDATE users SET username = NULL WHERE id = $1`, userID)
		if err != nil {
			return fmt.Errorf("clear username: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	}
	if len([]rune(username)) > MaxUsernameRunes {
		return ErrBadUsername
	}
	// A newline in this value would let a card author, or the reader, inject extra
	// lines into an otherwise structured prompt.
	for _, r := range username {
		if r < 0x20 || r == 0x7f {
			return ErrBadUsername
		}
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE users SET username = $2 WHERE id = $1`, userID, username)
	if err != nil {
		return fmt.Errorf("set username: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
