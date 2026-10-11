package store

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/mst/charplatform/internal/config"
)

var (
	ErrLVSessionNotFound  = errors.New("linkvertise session not found")
	ErrLVSessionExpired   = errors.New("linkvertise session expired")
	ErrLVSessionCompleted = errors.New("linkvertise session already completed")
	ErrLVRateLimited      = errors.New("linkvertise rate limit exceeded")
	ErrLVInvalidHMAC      = errors.New("invalid callback signature")
	ErrLVGeoBlocked       = errors.New("linkvertise not available in your region")
	ErrLVAnubisRequired   = errors.New("anubis verification required")
	ErrLVAttemptsSpent    = errors.New("proof attempts exhausted")
)

type LinkvertiseSession struct {
	ID             string
	UserID         string
	CoinAmount     int64
	CoinPackID     string
	LVLinkID       string
	SessionToken   string
	HMACSignature  string
	CreatedAt      time.Time
	ExpiresAt      time.Time
	CompletedAt    *time.Time
	IPAddress      string
	UserAgent      string
	AnubisVerified bool
	PowNonce       string
	PowIssuedAt    *time.Time
	PowBits        int
	LandedAt       *time.Time
	PowAttempts    int
}

func (s *Store) CreateLVSession(ctx context.Context, userID, packID, lvLinkID, ip, ua, anubisToken string, cfg *config.LinkvertiseConfig) (*LinkvertiseSession, error) {
	if cfg.AnubisEnabled && anubisToken == "" {
		return nil, ErrLVAnubisRequired
	}

	if err := s.checkLVRateLimit(ctx, userID, cfg); err != nil {
		return nil, err
	}

	var pack *config.LinkvertiseCoinPack
	for i := range cfg.CoinPacks {
		if cfg.CoinPacks[i].ID == packID {
			pack = &cfg.CoinPacks[i]
			break
		}
	}
	if pack == nil {
		return nil, fmt.Errorf("invalid pack: %s", packID)
	}

	token, err := newSessionToken()
	if err != nil {
		return nil, fmt.Errorf("generate session token: %w", err)
	}

	// Invalidate any existing uncompleted session for this user. This prevents
	// parallel session stacking: a user cannot accumulate multiple live tokens
	// and then redeem all of them after the same wall-clock wait.
	if _, err := s.pool.Exec(ctx,
		`UPDATE linkvertise_sessions SET completed_at = now() WHERE user_id = $1 AND completed_at IS NULL AND expires_at > now()`,
		userID); err != nil {
		return nil, fmt.Errorf("invalidate old sessions: %w", err)
	}

	hmacSig := signLVToken(cfg.CallbackSecret, userID, token, pack.Coins)
	expiresAt := time.Now().Add(cfg.SessionTTL)

	anubisVerified := cfg.AnubisEnabled && anubisToken != ""

	_, err = s.pool.Exec(ctx,
		`INSERT INTO linkvertise_sessions (user_id, coin_amount, coin_pack_id, lv_link_id, session_token, hmac_signature, expires_at, ip_address, user_agent, anubis_verified)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		userID, pack.Coins, packID, lvLinkID, token, hmacSig, expiresAt, nilIP(ip), ua, anubisVerified)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, fmt.Errorf("session token collision: %w", err)
		}
		return nil, fmt.Errorf("create lv session: %w", err)
	}

	return &LinkvertiseSession{
		UserID: userID, CoinAmount: pack.Coins, CoinPackID: packID,
		LVLinkID: lvLinkID, SessionToken: token, HMACSignature: hmacSig,
		CreatedAt: time.Now(), ExpiresAt: expiresAt,
		IPAddress: ip, UserAgent: ua, AnubisVerified: anubisVerified,
	}, nil
}

func (s *Store) GetLVSession(ctx context.Context, token string) (*LinkvertiseSession, error) {
	var sess LinkvertiseSession
	var completedAt *time.Time
	var powIssuedAt *time.Time
	var landedAt *time.Time
	var ip net.IP
	err := s.pool.QueryRow(ctx,
		`SELECT id::text, user_id::text, coin_amount, coin_pack_id, lv_link_id,
		        session_token, hmac_signature, created_at, expires_at, completed_at,
		        ip_address, user_agent, anubis_verified, COALESCE(pow_nonce, ''), pow_issued_at,
		        lv_landed_at, COALESCE(pow_attempts, 0), COALESCE(pow_bits, 0)
		 FROM linkvertise_sessions WHERE session_token = $1`, token).
		Scan(&sess.ID, &sess.UserID, &sess.CoinAmount, &sess.CoinPackID, &sess.LVLinkID,
			&sess.SessionToken, &sess.HMACSignature, &sess.CreatedAt, &sess.ExpiresAt,
			&completedAt, &ip, &sess.UserAgent, &sess.AnubisVerified,
			&sess.PowNonce, &powIssuedAt, &landedAt, &sess.PowAttempts, &sess.PowBits)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrLVSessionNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get lv session: %w", err)
	}
	if completedAt != nil {
		sess.CompletedAt = completedAt
	}
	if powIssuedAt != nil {
		sess.PowIssuedAt = powIssuedAt
	}
	if landedAt != nil {
		sess.LandedAt = landedAt
	}
	if ip != nil {
		sess.IPAddress = ip.String()
	}
	return &sess, nil
}

// SetLVPowChallenge issues the proof-of-work nonce for a session, once: a
// second call returns the existing nonce AND the stored difficulty rather
// than minting fresh ones, so reloading the challenge page cannot farm
// nonces or downgrade difficulty.
func (s *Store) SetLVPowChallenge(ctx context.Context, token string, bits int) (nonce string, issued time.Time, keptBits int, err error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, 0, fmt.Errorf("pow nonce: %w", err)
	}
	nonce = hex.EncodeToString(raw)
	err = s.pool.QueryRow(ctx,
		`UPDATE linkvertise_sessions
		    SET pow_nonce = COALESCE(pow_nonce, $2),
		        pow_issued_at = COALESCE(pow_issued_at, now()),
		        pow_bits = CASE WHEN pow_nonce IS NULL THEN $3 ELSE pow_bits END
		  WHERE session_token = $1 AND completed_at IS NULL AND expires_at > now()
		  RETURNING pow_nonce, pow_issued_at, pow_bits`,
		token, nonce, bits).Scan(&nonce, &issued, &keptBits)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", time.Time{}, 0, ErrLVSessionCompleted
	}
	if err != nil {
		return "", time.Time{}, 0, fmt.Errorf("set pow challenge: %w", err)
	}
	return nonce, issued, keptBits, nil
}

// MarkLVLanded records the first callback hit carrying a live session token,
// set-once like the PoW nonce. Completion requires both session age and
// landing age, so re-clicking "get access" (which mints a fresh session with
// a NULL landed_at) restarts both clocks instead of shortcutting the wait.
func (s *Store) MarkLVLanded(ctx context.Context, token string) (time.Time, error) {
	var landed time.Time
	err := s.pool.QueryRow(ctx,
		`UPDATE linkvertise_sessions
		    SET lv_landed_at = COALESCE(lv_landed_at, now())
		  WHERE session_token = $1 AND completed_at IS NULL AND expires_at > now()
		  RETURNING lv_landed_at`,
		token).Scan(&landed)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, ErrLVSessionCompleted
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("mark landed: %w", err)
	}
	return landed, nil
}

// BumpLVPowAttempts counts one failed proof attempt. The adapter compares
// against the configured cap; a session that burns through it is dead.
func (s *Store) BumpLVPowAttempts(ctx context.Context, token string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx,
		`UPDATE linkvertise_sessions
		    SET pow_attempts = COALESCE(pow_attempts, 0) + 1
		  WHERE session_token = $1 AND completed_at IS NULL
		  RETURNING pow_attempts`,
		token).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrLVSessionCompleted
	}
	if err != nil {
		return 0, fmt.Errorf("bump pow attempts: %w", err)
	}
	return n, nil
}

func (s *Store) CompleteLVSession(ctx context.Context, token string) (*LinkvertiseSession, error) {
	var sess LinkvertiseSession
	var completedAt *time.Time
	var ip net.IP
	err := s.pool.QueryRow(ctx,
		`UPDATE linkvertise_sessions
		   SET completed_at = now()
		 WHERE session_token = $1 AND completed_at IS NULL AND expires_at > now()
		 RETURNING id::text, user_id::text, coin_amount, coin_pack_id, lv_link_id,
		           session_token, hmac_signature, created_at, expires_at, completed_at,
		           ip_address, user_agent, anubis_verified`, token).
		Scan(&sess.ID, &sess.UserID, &sess.CoinAmount, &sess.CoinPackID, &sess.LVLinkID,
			&sess.SessionToken, &sess.HMACSignature, &sess.CreatedAt, &sess.ExpiresAt,
			&completedAt, &ip, &sess.UserAgent, &sess.AnubisVerified)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrLVSessionCompleted
	}
	if err != nil {
		return nil, fmt.Errorf("complete lv session: %w", err)
	}
	if completedAt != nil {
		sess.CompletedAt = completedAt
	}
	if ip != nil {
		sess.IPAddress = ip.String()
	}
	return &sess, nil
}

func (s *Store) checkLVRateLimit(ctx context.Context, userID string, cfg *config.LinkvertiseConfig) error {
	hourKey := time.Now().Truncate(time.Hour)
	dayKey := time.Now().Truncate(24 * time.Hour)

	for _, limit := range []struct {
		window time.Time
		max    int
	}{
		{hourKey, cfg.RateLimitHour},
		{dayKey, cfg.RateLimitDay},
	} {
		tag, err := s.pool.Exec(ctx,
			`INSERT INTO linkvertise_rate_limits (user_id, window_start, request_count)
			 VALUES ($1, $2, 1)
			 ON CONFLICT (user_id, window_start) DO UPDATE
			   SET request_count = linkvertise_rate_limits.request_count + 1
			   WHERE linkvertise_rate_limits.request_count < $3`,
			userID, limit.window, limit.max)
		if err != nil {
			return fmt.Errorf("rate limit check: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return ErrLVRateLimited
		}
	}
	return nil
}

func newSessionToken() (string, error) {
	b := make([]byte, 16)
	_, err := rand.Read(b)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func signLVToken(secret, userID, token string, coins int64) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(userID + "|" + token + "|" + strconv.FormatInt(coins, 10)))
	return hex.EncodeToString(mac.Sum(nil))
}

func VerifyLVToken(secret, userID, token string, coins int64, providedSig string) bool {
	expected := signLVToken(secret, userID, token, coins)
	return hmac.Equal([]byte(expected), []byte(providedSig))
}

func nilIP(ip string) any {
	if ip == "" {
		return nil
	}
	return net.ParseIP(ip)
}
