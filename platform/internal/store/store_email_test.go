package store

// DB-backed tests for email verification tokens and the mail outbox.
//
// Pinned properties: tokens are single-use (second redeem misses),
// expired tokens miss exactly like unknown ones (no oracle), verify
// stamps the account, and outbox rows move queued -> sent or queued ->
// retry -> failed with backoff recorded.

import (
	"context"
	"testing"
	"time"

	"github.com/mst/charplatform/internal/domain"
)

func emailUser(t *testing.T, s *Store) string {
	t.Helper()
	u := &domain.User{
		ID: newID(), Email: "mail-" + newID() + "@example.com",
		DisplayName: "M", PasswordHash: "x", Tier: domain.TierFree,
	}
	if err := s.CreateUser(context.Background(), u); err != nil {
		t.Fatalf("create user: %v", err)
	}
	return u.ID
}

func TestVerifyTokenRoundTrip(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	uid := emailUser(t, s)

	raw, err := s.IssueEmailVerifyToken(ctx, uid, time.Hour)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	got, err := s.ConsumeEmailVerifyToken(ctx, raw)
	if err != nil {
		t.Fatalf("consume: %v", err)
	}
	if got != uid {
		t.Fatalf("consumed user = %q, want %q", got, uid)
	}
	u, err := s.UserByID(ctx, uid)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if u.EmailVerifiedAt == nil {
		t.Fatal("account not stamped verified")
	}
	// Second redeem misses: single-use.
	if _, err := s.ConsumeEmailVerifyToken(ctx, raw); err == nil {
		t.Fatal("double redeem should miss")
	}
}

func TestVerifyTokenExpiryAndUnknown(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	uid := emailUser(t, s)

	raw, err := s.IssueEmailVerifyToken(ctx, uid, -time.Second)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if _, err := s.ConsumeEmailVerifyToken(ctx, raw); err == nil {
		t.Fatal("expired token should miss")
	}
	if _, err := s.ConsumeEmailVerifyToken(ctx, "deadbeef"); err == nil {
		t.Fatal("unknown token should miss")
	}
	// Re-request replaces: only the newest link works.
	first, _ := s.IssueEmailVerifyToken(ctx, uid, time.Hour)
	second, _ := s.IssueEmailVerifyToken(ctx, uid, time.Hour)
	if _, err := s.ConsumeEmailVerifyToken(ctx, first); err == nil {
		t.Fatal("superseded token should miss")
	}
	if _, err := s.ConsumeEmailVerifyToken(ctx, second); err != nil {
		t.Fatalf("newest token should redeem: %v", err)
	}
}

func TestMailOutboxLifecycle(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()

	id, err := s.EnqueueMail(ctx, "a@example.com", "t", "subj", "body")
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	due, err := s.DueMail(ctx, 25)
	if err != nil || len(due) != 1 || due[0].ID != id {
		t.Fatalf("due=%d err=%v", len(due), err)
	}
	if err := s.MarkMailFailed(ctx, id, "conn refused", time.Minute); err != nil {
		t.Fatalf("mark failed: %v", err)
	}
	// Not yet due: backoff holds it back.
	if due, _ := s.DueMail(ctx, 25); len(due) != 0 {
		t.Fatalf("backoff not honored: %d due", len(due))
	}
	// Exhaust the budget: 8 failures park it.
	for i := 0; i < MailMaxAttempts; i++ {
		_ = s.MarkMailFailed(ctx, id, "down", -time.Hour)
	}
	due, _ = s.DueMail(ctx, 25)
	for _, m := range due {
		if m.ID == id {
			t.Fatal("exhausted row still due")
		}
	}
	var status string
	if err := s.pool.QueryRow(ctx,
		`SELECT status FROM mail_outbox WHERE id = $1`, id).Scan(&status); err != nil || status != "failed" {
		t.Fatalf("status = %q err = %v, want failed", status, err)
	}

	id2, _ := s.EnqueueMail(ctx, "b@example.com", "t", "s", "b")
	if err := s.MarkMailSent(ctx, id2); err != nil {
		t.Fatalf("mark sent: %v", err)
	}
	if err := s.MarkMailSent(ctx, id2); err == nil {
		t.Fatal("double sent should miss")
	}
}
