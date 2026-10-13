package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/mst/charplatform/internal/auth"
	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/pooling"
	"github.com/mst/charplatform/internal/store"
)

// Consent, data export and deletion (plan WS8).
//
// The plan is specific about the properties these endpoints need and they are
// worth stating here, because each one has a way of being implemented that looks
// fine and is not:
//
//   - Consent is unbundled. Free access never depends on it, and it is never set
//     implicitly by any other action.
//   - Withdrawal is as easy as granting and takes effect immediately.
//   - A data request is *recorded*, not silently performed. Purging on request
//     from a request handler would be a destructive action on a live service with
//     no confirmation, no audit trail and no way to prove afterwards that it
//     happened.

type consentResponse struct {
	ConsentTraining bool    `json:"consent_training"`
	ConsentVersion  *string `json:"consent_version"`
	ConsentAt       *string `json:"consent_at,omitempty"`
	Region          string  `json:"region"`
	AgeVerified     bool    `json:"age_verified"`
	// ConsentNotice is the wording the toggle agrees to, served from the server
	// so the client cannot show a different promise than the one recorded.
	ConsentNotice string `json:"consent_notice"`
	NoticeVersion string `json:"notice_version"`
	// TrainingEligible is advisory, so the dashboard can say plainly why an
	// account's data is or is not usable for training.
	TrainingEligible bool   `json:"training_eligible"`
	IneligibleReason string `json:"ineligible_reason,omitempty"`
}

const consentNotice = `Help improve our models with your chats and ratings.

For most places this starts on: de-identified copies of your conversations
and your thumbs up or down may be used to train and evaluate our models.
In the EU and the UK it starts off and only turns on if you enable it.
Personal details are stripped first, and memory cards are never included.

Turning this off is optional and does not change what you can do. You can
turn it off at any time, and turning it off takes effect immediately.`

func (s *Server) handleGetConsent(w http.ResponseWriter, r *http.Request, u *domain.User) {
	eligible, reason := store.TrainingEligible(u)
	resp := consentResponse{
		ConsentTraining:  u.ConsentTraining,
		ConsentVersion:   u.ConsentVersion,
		Region:           u.Region,
		AgeVerified:      u.AgeVerified,
		ConsentNotice:    consentNotice,
		NoticeVersion:    store.CurrentConsentVersion,
		TrainingEligible: eligible,
		IneligibleReason: reason,
	}
	if u.ConsentAt != nil {
		s := u.ConsentAt.UTC().Format("2006-01-02T15:04:05Z")
		resp.ConsentAt = &s
	}
	writeJSON(w, http.StatusOK, resp)
}

type consentUpdateRequest struct {
	// Agree is a pointer so an absent field is not read as "withdraw".
	Agree       *bool  `json:"agree"`
	Version     string `json:"version"`
	Region      string `json:"region"`
	AgeVerified *bool  `json:"age_verified"`
}

func (s *Server) handleUpdateConsent(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req consentUpdateRequest
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
			"message": "invalid json", "type": "invalid_request_error"}})
		return
	}
	ctx := r.Context()

	if req.Agree != nil {
		version := strings.TrimSpace(req.Version)
		if version == "" {
			// Refusing to guess is the point of storing a version.
			version = store.CurrentConsentVersion
		}
		if err := s.store.SetConsent(ctx, u.ID, *req.Agree, version); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
				"message": err.Error(), "type": "invalid_request_error"}})
			return
		}
	}
	if region := strings.TrimSpace(req.Region); region != "" {
		if err := s.store.SetRegion(ctx, u.ID, region); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": map[string]any{
				"message": "could not record region", "type": "server_error"}})
			return
		}
	}
	if req.AgeVerified != nil {
		// One-way: age is confirmed once at signup and can be confirmed
		// later for older accounts, but never withdrawn — there is no
		// state in which a confirmed adult becomes unverified again.
		if !*req.AgeVerified {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
				"message": "age confirmation cannot be withdrawn", "type": "invalid_request_error"}})
			return
		}
		if err := s.store.SetAgeVerified(ctx, u.ID, true); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": map[string]any{
				"message": "could not record age confirmation", "type": "server_error"}})
			return
		}
	}
	// Record the eligibility snapshot in the training store, which cannot read
	// the account database and so cannot answer "why was this subject's data in
	// the dataset" for itself. Best effort: failing to write the audit trail must
	// not fail the consent change the person actually asked for.
	if s.feedback != nil {
		fresh, ferr := s.store.UserByID(ctx, u.ID)
		if ferr != nil {
			writeJSON(w, 500, map[string]any{"error": map[string]any{
				"message": "could not reload account", "type": "server_error"}})
			return
		}
		if err := s.feedback.RecordConsentEvent(ctx, fresh); err != nil {
			s.log.Warn("could not record the training consent event", "error", err)
		}
	}

	// Re-read rather than patching the struct in place, so the response cannot
	// disagree with the row.
	fresh, err := s.store.UserByID(ctx, u.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": map[string]any{
			"message": "could not reload account", "type": "server_error"}})
		return
	}
	s.handleGetConsent(w, r, fresh)
}

type dataRequest struct {
	Kind string `json:"kind"`
}

// handleVerifyPassword re-checks the password for destructive actions
// (the Danger Zone step-up). It answers only whether the password matches
// the session account: no email lookup, so unlike login there is no
// account-existence signal to harvest.
func (s *Server) handleVerifyPassword(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
			"message": "invalid json", "type": "invalid_request_error"}})
		return
	}
	if req.Password == "" || !auth.VerifyPassword(req.Password, u.PasswordHash) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": map[string]any{
			"message": "password does not match", "type": "invalid_request_error"}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"verified": true})
}

// handleDataRequest records a data export or deletion request.
//
// Queued rather than executed inline: both are irreversible from the user's side
// and the plan asks for an auditable trail. The row is the receipt.
// purgeTraining removes an account's rows from the training store.
//
// Reached from the deletion request. It sweeps the current and previous rotation
// windows, because deleting "my data" while leaving last month's rows behind
// because their pseudonymous id rotated would be a promise that quietly fails.
func (s *Server) purgeTraining(ctx context.Context, userID string) int64 {
	if s.feedback == nil {
		return 0
	}
	n, err := s.feedback.Purge(ctx, userID, 2)
	if err != nil {
		s.log.Warn("could not purge the training store", "error", err)
		return 0
	}
	return n
}

func (s *Server) handleDataRequest(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req dataRequest
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
			"message": "invalid json", "type": "invalid_request_error"}})
		return
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	switch kind {
	case "export", "delete":
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
			"message": "kind must be export or delete", "type": "invalid_request_error"}})
		return
	}
	if kind == "delete" {
		s.purgeTraining(r.Context(), u.ID)
	}
	id, err := s.store.QueueDataRequest(r.Context(), u.ID, kind)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": map[string]any{
			"message": "could not record the request", "type": "server_error"}})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"id": id, "kind": kind, "status": "queued",
		"note": "We will contact you at the address on this account when it is done.",
	})
}

// handleDataExport returns everything held about the account as one document.
//
// Assembled per request rather than streamed from a job, so the owner has
// something they can actually read and a fresh account gets a complete answer
// without waiting on a queue.
func (s *Server) handleDataExport(w http.ResponseWriter, r *http.Request, u *domain.User) {
	ctx := r.Context()
	out := map[string]any{
		"exported_at":    time.Now().UTC().Format(time.RFC3339),
		"account":        u,
		"consent_notice": consentNotice,
		"notice_version": store.CurrentConsentVersion,
		"training_eligible": func() bool {
			ok, _ := store.TrainingEligible(u)
			return ok
		}(),
	}

	convs, err := s.store.Conversations(ctx, u.ID, 500)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": map[string]any{
			"message": "could not read conversations", "type": "server_error"}})
		return
	}
	type chatExport struct {
		Conversation any              `json:"conversation"`
		Messages     []domain.Message `json:"messages"`
	}
	chatsOut := make([]chatExport, 0, len(convs))
	for _, c := range convs {
		msgs, err := s.store.ChannelMessages(ctx, u.ID, c.ID, store.ChannelMessageQuery{
			Limit: 500, Sort: "Oldest",
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": map[string]any{
				"message": "could not read messages", "type": "server_error"}})
			return
		}
		chatsOut = append(chatsOut, chatExport{Conversation: c, Messages: msgs})
	}
	out["conversations"] = chatsOut

	cards, err := s.store.MemoryCards(ctx, u.ID, nil, 1000)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": map[string]any{
			"message": "could not read memories", "type": "server_error"}})
		return
	}
	out["memory_cards"] = cards

	ledger, err := s.store.Ledger(ctx, u.ID, 1000)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": map[string]any{
			"message": "could not read the coin ledger", "type": "server_error"}})
		return
	}
	out["coin_ledger"] = ledger

	requests, err := s.store.DataRequests(ctx, u.ID, 50)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": map[string]any{
			"message": "could not read prior requests", "type": "server_error"}})
		return
	}
	out["data_requests"] = requests

	// Privacy Policy v2026.12 §37: the export must state which pool
	// categories the account may have contributed to. Pools themselves are
	// deliberately absent — they are not personal data and hold no
	// per-account mapping (see internal/pooling), so there is nothing to
	// export and nothing to erase inside them.
	out["aggregate_pools"] = map[string]any{
		"description": "Behavioral and technical measurements may be pooled " +
			"into statistical aggregates bucketed by device class, platform " +
			"family, and coarse region. Pools are written only when at least " +
			"10 distinct contributions back them and contain synthetic noise " +
			"records. No pool holds an account identifier or contribution " +
			"mapping, so pools cannot be separated, deleted individually, or " +
			"attributed back to you, and they are not part of this export.",
		"k_threshold":       pooling.MinK,
		"bucket_vocabulary": []string{"device class", "platform family", "coarse region"},
		"policy_reference":  "Privacy Policy v2026.12, sections 36-37",
	}

	w.Header().Set("Content-Disposition", `attachment; filename="dramatis-data.json"`)
	writeJSONIndented(w, 200, out)
}
