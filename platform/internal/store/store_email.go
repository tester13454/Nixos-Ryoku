package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"
)

// VerifyTokenTTL bounds the confirmation window: long enough to click
// through from an inbox, short enough that a leaked link dies quickly.
const VerifyTokenTTL = 24 * time.Hour

// emailToken mints a raw confirmation token and its stored hash. Hashes
// only, mirroring sessions: a table read must never yield a usable link.
func emailToken() (raw, hash string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", fmt.Errorf("email token entropy: %w", err)
	}
	raw = hex.EncodeToString(b)
	sum := sha256.Sum256([]byte(raw))
	return raw, hex.EncodeToString(sum[:]), nil
}

// IssueEmailVerifyToken records a confirmation token for an account,
// replacing any outstanding one: only the newest link works, so a
// re-request invalidates whatever is sitting in the old inbox.
func (s *Store) IssueEmailVerifyToken(ctx context.Context, userID string, ttl time.Duration) (string, error) {
	if ttl == 0 {
		ttl = VerifyTokenTTL
	}
	raw, hash, err := emailToken()
	if err != nil {
		return "", err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("begin verify token: %w", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `DELETE FROM email_verify_tokens WHERE user_id = $1`, userID); err != nil {
		return "", fmt.Errorf("clear verify tokens: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO email_verify_tokens (token_hash, user_id, expires_at)
		 VALUES ($1,$2,now() + $3::interval)`,
		hash, userID, ttl.String()); err != nil {
		return "", fmt.Errorf("store verify token: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("commit verify token: %w", err)
	}
	return raw, nil
}

// ConsumeEmailVerifyToken redeems a token exactly once and stamps the
// account verified. Unknown, expired, and already-spent tokens share one
// outcome (ErrNotFound): distinguishing them would oracle live tokens.
func (s *Store) ConsumeEmailVerifyToken(ctx context.Context, rawToken string) (string, error) {
	sum := sha256.Sum256([]byte(rawToken))
	hash := hex.EncodeToString(sum[:])
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("begin consume token: %w", err)
	}
	defer tx.Rollback(ctx)
	var userID string
	err = tx.QueryRow(ctx,
		`DELETE FROM email_verify_tokens
		  WHERE token_hash = $1 AND expires_at > now()
		  RETURNING user_id::text`, hash).Scan(&userID)
	if err != nil {
		return "", ErrNotFound
	}
	if _, err := tx.Exec(ctx,
		`UPDATE users SET email_verified_at = now() WHERE id = $1`, userID); err != nil {
		return "", fmt.Errorf("stamp verified: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("commit consume token: %w", err)
	}
	return userID, nil
}

// --- Mail outbox ---------------------------------------------------------

// MailMaxAttempts bounds delivery retries before a row parks as failed
// for an operator to inspect. Backoff between attempts is computed by
// the sender, not stored as policy here.
const MailMaxAttempts = 8

// MailMessage is one queued send.
type MailMessage struct {
	ID        string
	ToEmail   string
	Template  string
	Subject   string
	Body      string
	Status    string
	Attempts  int
	CreatedAt time.Time
}

// EnqueueMail records an outbound message for the sender worker. The raw
// body is stored so a retry sends exactly what the first attempt would
// have -- rendering must not drift between attempts.
func (s *Store) EnqueueMail(ctx context.Context, toEmail, template, subject, body string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx,
		`INSERT INTO mail_outbox (to_email, template, subject, body)
		 VALUES ($1,$2,$3,$4) RETURNING id::text`,
		toEmail, template, subject, body).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("enqueue mail: %w", err)
	}
	return id, nil
}

// DueMail lists sends ready for an attempt, oldest first, bounded for
// one worker pass.
func (s *Store) DueMail(ctx context.Context, limit int) ([]MailMessage, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	rows, err := s.pool.Query(ctx, `
SELECT id::text, to_email, template, subject, body, status, attempts, created_at
  FROM mail_outbox
 WHERE status IN ('queued','retry') AND next_retry_at <= now()
 ORDER BY created_at LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("due mail: %w", err)
	}
	defer rows.Close()
	var out []MailMessage
	for rows.Next() {
		var m MailMessage
		if err := rows.Scan(&m.ID, &m.ToEmail, &m.Template, &m.Subject, &m.Body,
			&m.Status, &m.Attempts, &m.CreatedAt); err != nil {
			return nil, fmt.Errorf("mail scan: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// MarkMailSent closes a send successfully.
func (s *Store) MarkMailSent(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE mail_outbox SET status = 'sent', sent_at = now()
		  WHERE id = $1 AND status IN ('queued','retry')`, id)
	if err != nil {
		return fmt.Errorf("mark mail sent: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// MarkMailFailed records a failed attempt with backoff, parking the row
// as failed past the attempt budget. The error text is operator
// diagnostics, never client-facing.
func (s *Store) MarkMailFailed(ctx context.Context, id, reason string, backoff time.Duration) error {
	if backoff <= 0 {
		backoff = time.Minute
	}
	tag, err := s.pool.Exec(ctx, `
UPDATE mail_outbox
   SET attempts = attempts + 1,
       last_error = $2,
       next_retry_at = now() + $3::interval,
       status = CASE WHEN attempts + 1 >= $4 THEN 'failed' ELSE 'retry' END
 WHERE id = $1 AND status IN ('queued','retry')`, id, reason, backoff.String(), MailMaxAttempts)
	if err != nil {
		return fmt.Errorf("mark mail failed: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetEmailVerified marks an account's address as verified at the given time.
func (s *Store) SetEmailVerified(ctx context.Context, userID string, at time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE users SET email_verified_at = $2 WHERE id = $1`, userID, at)
	if err != nil {
		return fmt.Errorf("set email verified: %w", err)
	}
	return nil
}
