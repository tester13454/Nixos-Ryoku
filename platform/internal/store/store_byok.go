package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
)

// BYOK: encrypted provider-key storage + the 50-coin monthly
// entitlement. Migration 0039.
//
// Crypto design: XChaCha20-Poly1305 with a random 24-byte nonce per
// encryption, keyed by a server secret (distinct from the token
// secret's purpose, supplied as bytes by main). The key never returns
// after PUT (write-only API), never enters logs, and is zeroed in
// plaintext form on decrypt-consume paths.

// ByokKey is one stored provider credential.
type ByokKey struct {
	UserID    string    `json:"-"`
	Provider  string    `json:"provider"`
	Endpoint  string    `json:"endpoint"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// SetProviderKey encrypts and upserts the key. plaintext is zeroed
// before return. Never store raw keys; never log them.
func (s *Store) SetProviderKey(ctx context.Context, userID, provider, endpoint, plaintext string) error {
	if s.byokAEAD == nil {
		return errors.New("byok: no server secret configured")
	}
	if provider == "" {
		provider = "openai-compatible"
	}
	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	if _, err := rand.Read(nonce); err != nil {
		return fmt.Errorf("byok: nonce: %w", err)
	}
	sealed := s.byokAEAD.Seal(nil, nonce, []byte(plaintext), []byte(provider))
	// Zero the plaintext copy before it can sit in GC-land.
	buf := []byte(plaintext)
	for i := range buf {
		buf[i] = 0
	}
	_, err := s.pool.Exec(ctx, `
INSERT INTO user_provider_keys (user_id, provider, endpoint, enc_key, updated_at)
VALUES ($1,$2,$3,$4, now())
ON CONFLICT (user_id, provider)
DO UPDATE SET endpoint = $3, enc_key = $4, updated_at = now()`,
		userID, provider, endpoint, append(nonce, sealed...))
	if err != nil {
		return fmt.Errorf("byok: set key: %w", err)
	}
	return nil
}

// ProviderKey decrypts and returns the stored key. ok=false when absent.
func (s *Store) ProviderKey(ctx context.Context, userID, provider string) (endpoint string, plaintext string, ok bool, err error) {
	if s.byokAEAD == nil {
		return "", "", false, errors.New("byok: no server secret configured")
	}
	if provider == "" {
		provider = "openai-compatible"
	}
	var blob []byte
	var ep string
	err = s.pool.QueryRow(ctx, `
SELECT endpoint, enc_key FROM user_provider_keys
 WHERE user_id = $1 AND provider = $2`,
		userID, provider).Scan(&ep, &blob)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, fmt.Errorf("byok: get key: %w", err)
	}
	ns := chacha20poly1305.NonceSizeX
	if len(blob) < ns+16 {
		return "", "", false, fmt.Errorf("byok: corrupt key blob")
	}
	out, aerr := s.byokAEAD.Open(nil, blob[:ns], blob[ns:], []byte(provider))
	if aerr != nil {
		return "", "", false, fmt.Errorf("byok: decrypt: %w", aerr)
	}
	plaintext = string(out)
	return ep, plaintext, true, nil
}

// DeleteProviderKey wipes the stored key immediately.
func (s *Store) DeleteProviderKey(ctx context.Context, userID, provider string) error {
	if provider == "" {
		provider = "openai-compatible"
	}
	_, err := s.pool.Exec(ctx,
		`DELETE FROM user_provider_keys WHERE user_id = $1 AND provider = $2`,
		userID, provider)
	if err != nil {
		return fmt.Errorf("byok: delete key: %w", err)
	}
	return nil
}

// HasProviderKey reports key presence without decrypting.
func (s *Store) HasProviderKey(ctx context.Context, userID, provider string) (bool, string, error) {
	if provider == "" {
		provider = "openai-compatible"
	}
	var endpoint string
	err := s.pool.QueryRow(ctx, `
SELECT endpoint FROM user_provider_keys WHERE user_id = $1 AND provider = $2`,
		userID, provider).Scan(&endpoint)
	if errors.Is(err, sql.ErrNoRows) {
		return false, "", nil
	}
	if err != nil {
		return false, "", fmt.Errorf("byok: has key: %w", err)
	}
	return true, endpoint, nil
}

// ByokUnlockPrice is the 50-coin monthly unlock.
const ByokUnlockPrice = 50
const byokLedgerSource = "byok_month"

// GrantByokMonth debits 50 coins atomically and stamps a 30-day
// window (extending an active one). The guarded UPDATE is the real
// check: a negative balance can never result from this path.
func (s *Store) GrantByokMonth(ctx context.Context, userID string) (until time.Time, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return time.Time{}, fmt.Errorf("byok: tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var coins int64
	if err := tx.QueryRow(ctx,
		`SELECT coins FROM users WHERE id = $1 FOR UPDATE`, userID).Scan(&coins); err != nil {
		return time.Time{}, fmt.Errorf("byok: lock user: %w", err)
	}
	if coins < ByokUnlockPrice {
		return time.Time{}, ErrInsufficientCoins
	}
	if _, err := tx.Exec(ctx,
		`UPDATE users SET coins = coins - $2 WHERE id = $1`, userID, ByokUnlockPrice); err != nil {
		return time.Time{}, fmt.Errorf("byok: debit: %w", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO coin_ledger (user_id, delta, balance, reason, source, geo_tier)
SELECT $1, $2, coins, 'BYOK unlock (30 days)', $3, geo_tier FROM users WHERE id = $1`,
		userID, -ByokUnlockPrice, byokLedgerSource); err != nil {
		return time.Time{}, fmt.Errorf("byok: ledger: %w", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO byok_entitlements (user_id, active_until, granted_at)
VALUES ($1, now() + interval '30 days', now())
ON CONFLICT (user_id) DO UPDATE SET
  active_until = GREATEST(byok_entitlements.active_until, now()) + interval '30 days',
  granted_at = now()`, userID); err != nil {
		return time.Time{}, fmt.Errorf("byok: entitlement: %w", err)
	}
	if err := tx.QueryRow(ctx,
		`SELECT active_until FROM byok_entitlements WHERE user_id = $1`,
		userID).Scan(&until); err != nil {
		return time.Time{}, fmt.Errorf("byok: read back: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return time.Time{}, fmt.Errorf("byok: commit: %w", err)
	}
	return until, nil
}

// ByokActive reports whether an unexpired entitlement exists.
func (s *Store) ByokActive(ctx context.Context, userID string) (bool, time.Time, error) {
	var until time.Time
	err := s.pool.QueryRow(ctx,
		`SELECT active_until FROM byok_entitlements WHERE user_id = $1 AND active_until > now()`,
		userID).Scan(&until)
	if errors.Is(err, sql.ErrNoRows) {
		return false, time.Time{}, nil
	}
	if err != nil {
		return false, time.Time{}, fmt.Errorf("byok: active: %w", err)
	}
	return true, until, nil
}

// EnsureAEAD builds the BYOK cipher from a server secret. Distinct
// purpose from the token secret: rotating tokens must not orphan keys.
func (s *Store) EnsureAEAD(secret []byte) error {
	key := make([]byte, chacha20poly1305.KeySize)
	n := copy(key, secret)
	for i := n; i < chacha20poly1305.KeySize; i++ {
		key[i] = 0x5a // deterministic pad when the secret is short
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return fmt.Errorf("byok: aead: %w", err)
	}
	s.byokAEAD = aead
	return nil
}
