package api

import (
	"net/http"
	"strings"

	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/mail"
	"github.com/mst/charplatform/internal/store"
)

// Email verification: proving control of the account address.
//
// Registration asserts an address by shape only, so nothing may be
// *sent* there until the owner clicks through. The appeal-outcome mailer
// gates on EmailVerifiedAt for exactly this reason. Tokens are
// hash-stored, single-use, 24h.

// handleEmailVerifyRequest mints a confirmation link for the caller's
// own address and queues it. Already-verified accounts get a plain
// status (no new token, no new mail): re-requesting must not mint
// forever. The response never carries the token -- it travels by email
// or not at all.
func (s *Server) handleEmailVerifyRequest(w http.ResponseWriter, r *http.Request, u *domain.User) {
	ctx := r.Context()
	if u.EmailVerifiedAt != nil {
		writeJSON(w, http.StatusOK, map[string]any{"status": "verified"})
		return
	}
	raw, err := s.store.IssueEmailVerifyToken(ctx, u.ID, store.VerifyTokenTTL)
	if err != nil {
		s.log.Error("issue verify token", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not start verification", "server_error")
		return
	}
	subject, body := mail.VerifyLinkBody(s.cfg.BaseURL, raw)
	if _, err := s.store.EnqueueMail(ctx, u.Email, mail.TemplateVerifyLink, subject, body); err != nil {
		s.log.Error("queue verify mail", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not start verification", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "sent"})
}

type emailVerifyRequest struct {
	Token string `json:"token"`
}

// handleEmailVerifyJSON redeems a token from a JSON body: the no-log-
// leakage path (query strings land in access logs; bodies do not).
func (s *Server) handleEmailVerifyJSON(w http.ResponseWriter, r *http.Request) {
	var req emailVerifyRequest
	if err := decodeJSON(r, &req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}
	if strings.TrimSpace(req.Token) == "" {
		openAIErr(w, http.StatusBadRequest, "token is required", "invalid_request_error")
		return
	}
	if _, err := s.store.ConsumeEmailVerifyToken(r.Context(), strings.TrimSpace(req.Token)); err != nil {
		// One answer for unknown, expired, and spent: distinguishing
		// them oracles live tokens.
		openAIErr(w, http.StatusNotFound, "verification link is invalid or expired", "invalid_request_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "verified"})
}

// handleEmailVerifyLink redeems a token from a mailed link and lands on
// the app with a success flag, following the Linkvertise callback
// pattern. Single-use and short-lived, which bounds the query-string
// exposure to one click.
func (s *Server) handleEmailVerifyLink(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(r.URL.Query().Get("token"))
	if token == "" {
		writeLinkvertiseLanding(w, "Email verification needs a link. Request a fresh one from your account.")
		return
	}
	if _, err := s.store.ConsumeEmailVerifyToken(r.Context(), token); err != nil {
		writeLinkvertiseLanding(w, "That verification link is invalid or expired. Request a fresh one from your account.")
		return
	}
	http.Redirect(w, r, "/?email_verified=1", http.StatusFound)
}

// queueAppealOutcomeMail queues a verdict notice after grant/deny.
// Verified addresses only (see MaybeQueueAppealOutcome); skips and
// failures are logged so "never sent" stays visible in the trail.
func (s *Server) queueAppealOutcomeMail(r *http.Request, userID, appealID, verdict, reason string) {
	if err := mail.MaybeQueueAppealOutcome(r.Context(), s.store, userID, appealID, verdict, reason); err != nil {
		if mail.IsSkipped(err) {
			s.log.Info("appeal mail skipped: address unverified", "appeal", appealID, "user", userID)
			return
		}
		s.log.Error("appeal mail queue", "err", err)
	}
}
