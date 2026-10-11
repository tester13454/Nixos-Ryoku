// Package mail sends account-address mail through a configured SMTP
// relay: email-verification links and appeal-outcome notices.
//
// Design rules, all load-bearing:
//   - Nothing sends inline from request handlers. Verdicts and links
//     are queued into mail_outbox; the worker owns delivery, retries
//     with backoff, and parks poison rows as failed for an operator.
//   - Bodies are rendered once at enqueue time, so a retry sends
//     exactly what the first attempt would have -- rendering must not
//     drift between attempts.
//   - Appeal outcomes queue only for verified addresses (see
//     MaybeQueueAppealOutcome). Unverified skips are logged, never
//     silent: a missing email must read as "not sent", not "sent".
//   - Empty SMTP host disables everything. No mailer, no sends, no
//     errors: the outbox simply never drains.
package mail

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net"
	"net/smtp"
	"strings"
	"time"

	"github.com/mst/charplatform/internal/store"
)

// Templates for queued sends.
const (
	TemplateVerifyLink    = "verify_link"
	TemplateAppealGranted = "appeal_granted"
	TemplateAppealDenied  = "appeal_denied"
)

// Config selects the relay. Password arrives via file (never the Nix
// store); everything else is plain config.
type Config struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
}

// Enabled reports whether sending is configured.
func (c Config) Enabled() bool { return strings.TrimSpace(c.Host) != "" }

// VerifyLinkBody renders the confirmation message. The link targets the
// GET verify endpoint (single-use, 24h expiry); see the API for why the
// token rides a query string there.
func VerifyLinkBody(baseURL, token string) (subject, body string) {
	link := strings.TrimRight(baseURL, "/") + "/api/auth/email/verify?token=" + token
	return "Confirm your email address",
		"Hello,\n\n" +
			"Confirm this is your address by opening this link within 24 hours:\n\n" +
			link + "\n\n" +
			"If you did not request this, ignore this message -- nothing changes.\n"
}

// AppealGrantedBody renders a grant notice: what was reversed, why, in
// the reviewer's own recorded words.
func AppealGrantedBody(appealID, reason string) (subject, body string) {
	return "Your appeal was granted",
		"Hello,\n\n" +
			"A person reviewed your appeal (" + appealID + ") and granted it.\n\n" +
			"What this reverses: the suspension is lifted, coin earning is unblocked, " +
			"and your devices and network identifiers are removed from the blocklists.\n\n" +
			"Reviewer's reason:\n" + reason + "\n\n" +
			"If anything still looks wrong on your next login, reply through a new appeal.\n"
}

// AppealDeniedBody renders a denial: finality, the dispute pointer the
// Terms promise, and the recorded reason. No reviewer identity: the
// owner sees what was decided and why, never who decided it.
func AppealDeniedBody(appealID, reason string) (subject, body string) {
	return "Decision on your appeal",
		"Hello,\n\n" +
			"A person reviewed your appeal (" + appealID + ") and denied it.\n\n" +
			"Reviewer's reason:\n" + reason + "\n\n" +
			"This decision is final under the appeal process. The remaining avenue " +
			"is the dispute mechanism in section 25 of the Terms of Service.\n"
}

// outcomeSkipped is returned when no mail queues by policy (not by
// failure): the caller logs it, and the appeal receipt shows sent-never.
var outcomeSkipped = fmt.Errorf("mail: skipped (address unverified)")

// IsSkipped reports a policy skip as distinct from an error.
func IsSkipped(err error) bool { return err == outcomeSkipped }

// MaybeQueueAppealOutcome queues a verdict notice for a freshly decided
// appeal. Verified addresses only: verdicts must not go to typos,
// strangers, or throwaways. Returns IsSkipped(true) when the address is
// unverified -- the caller logs it so "never sent" stays visible.
func MaybeQueueAppealOutcome(ctx context.Context, st *store.Store, userID, appealID, verdict, reason string) error {
	u, err := st.UserByID(ctx, userID)
	if err != nil {
		return fmt.Errorf("mail: appeal user: %w", err)
	}
	if u.EmailVerifiedAt == nil {
		return outcomeSkipped
	}
	var subject, body string
	switch verdict {
	case "granted":
		subject, body = AppealGrantedBody(appealID, reason)
	case "denied":
		subject, body = AppealDeniedBody(appealID, reason)
	default:
		return fmt.Errorf("mail: unknown verdict %q", verdict)
	}
	template := TemplateAppealGranted
	if verdict == "denied" {
		template = TemplateAppealDenied
	}
	_, err = st.EnqueueMail(ctx, u.Email, template, subject, body)
	return err
}

// sendOne delivers a single message: STARTTLS when the server offers it,
// PLAIN auth only over an encrypted channel, direct TLS on 465.
func sendOne(cfg Config, to, subject, body string) error {
	addr := fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
	headers := "From: " + cfg.From + "\r\n" +
		"To: " + to + "\r\n" +
		"Subject: " + subject + "\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n\r\n"
	msg := []byte(headers + body)

	if cfg.Port == 465 {
		tlsCfg := &tls.Config{ServerName: cfg.Host}
		conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 15 * time.Second}, "tcp", addr, tlsCfg)
		if err != nil {
			return fmt.Errorf("mail: dial TLS: %w", err)
		}
		defer conn.Close()
		c, err := smtp.NewClient(conn, cfg.Host)
		if err != nil {
			return fmt.Errorf("mail: client: %w", err)
		}
		defer c.Close()
		return transact(c, cfg, to, msg)
	}

	c, err := smtp.Dial(addr)
	if err != nil {
		return fmt.Errorf("mail: dial: %w", err)
	}
	defer c.Close()
	if ok, _ := c.Extension("STARTTLS"); ok {
		if err := c.StartTLS(&tls.Config{ServerName: cfg.Host}); err != nil {
			return fmt.Errorf("mail: starttls: %w", err)
		}
	}
	return transact(c, cfg, to, msg)
}

// transact runs auth (never in cleartext) and the envelope.
func transact(c *smtp.Client, cfg Config, to string, msg []byte) error {
	if cfg.Username != "" {
		// smtp.PlainAuth refuses to run without TLS; the error text
		// says so plainly, which is the behavior we want to keep.
		if err := c.Auth(smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)); err != nil {
			return fmt.Errorf("mail: auth: %w", err)
		}
	}
	if err := c.Mail(cfg.From); err != nil {
		return fmt.Errorf("mail: from: %w", err)
	}
	if err := c.Rcpt(to); err != nil {
		return fmt.Errorf("mail: rcpt: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("mail: data: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		_ = w.Close()
		return fmt.Errorf("mail: write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("mail: commit: %w", err)
	}
	return c.Quit()
}

// backoff spaces retries: linear in attempts, capped, so a dead relay
// does not spin the worker and a flapping one still drains.
func backoff(attempts int) time.Duration {
	d := time.Duration(attempts+1) * 5 * time.Minute
	if d > 4*time.Hour {
		d = 4 * time.Hour
	}
	return d
}

// Worker polls the outbox and delivers. Interval and batch mirror the
// other background jobs; every failure path is log-and-continue and the
// database rows are the audit trail.
type Worker struct {
	store *store.Store
	cfg   Config
	log   *slog.Logger
}

// New builds a Worker. A disabled config is valid: Run then idles,
// which keeps one code path for "no mailer" and "mailer down".
func New(st *store.Store, cfg Config, log *slog.Logger) *Worker {
	return &Worker{store: st, cfg: cfg, log: log}
}

// Run drives the delivery loop until ctx is cancelled.
func (w *Worker) Run(ctx context.Context) {
	if !w.cfg.Enabled() {
		w.log.Info("mail: no relay configured; outbox will not drain")
		return
	}
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	w.pass(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			w.pass(ctx)
		}
	}
}

func (w *Worker) pass(ctx context.Context) {
	msgs, err := w.store.DueMail(ctx, 25)
	if err != nil {
		w.log.Warn("mail: due listing failed", "error", err)
		return
	}
	for _, m := range msgs {
		if err := sendOne(w.cfg, m.ToEmail, m.Subject, m.Body); err != nil {
			w.log.Warn("mail: send failed", "id", m.ID, "attempt", m.Attempts+1, "error", err)
			if ferr := w.store.MarkMailFailed(ctx, m.ID, err.Error(), backoff(m.Attempts)); ferr != nil {
				w.log.Warn("mail: fail bookkeeping failed", "id", m.ID, "error", ferr)
			}
			continue
		}
		if err := w.store.MarkMailSent(ctx, m.ID); err != nil {
			w.log.Warn("mail: sent bookkeeping failed", "id", m.ID, "error", err)
		}
	}
}
