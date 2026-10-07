package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/feedback"
	"github.com/mst/charplatform/internal/store"
)

// Thumbs up/down on a reply, plus the reason chips a thumb-down opens
// (plan WS13 §3).
//
// What leaves the platform depends on eligibility, and the response says which
// case it was. The rating is recorded either way -- it is the reader's own
// feedback about their own conversation -- but "recorded" and "sent for training"
// are different promises and the client is told which one it got.

type feedbackRequest struct {
	// Rating is 1 or -1. Zero is not a rating: "no opinion" is not weak
	// approval, and storing it as such would bias every dataset built from it.
	Rating int `json:"rating"`
	// Rejected are the other takes of this turn that the reader moved away from.
	// Sent because a preference pair needs the losing side.
	Rejected []string `json:"rejected"`
	Reasons  []string `json:"reasons"`
	Note     string   `json:"note"`
}

func (s *Server) handleFeedback(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req feedbackRequest
	if err := decodeJSON(r, &req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}
	// Strict here: a thumbs endpoint that accepted zero would let a missing rating
	// be stored as a verdict. Zero means "no verdict" and arrives through the
	// preference endpoint instead.
	if req.Rating != 1 && req.Rating != -1 {
		openAIErr(w, http.StatusBadRequest, "rating must be 1 or -1", "invalid_request_error")
		return
	}
	s.recordFeedback(w, r, u, req)
}

// handlePreference records "the reader kept this take and rejected that one"
// without a thumbs verdict (plan WS13 §3, implicit signals).
//
// Kept separate from the thumbs route because it is a different fact. Folding it
// into a rating would mean inventing a verdict for a reader who made a choice
// between two replies but expressed no opinion about either.
func (s *Server) handlePreference(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req feedbackRequest
	if err := decodeJSON(r, &req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}
	if len(req.Rejected) == 0 {
		// Nothing was passed over, so there is no preference to record.
		openAIErr(w, http.StatusBadRequest, "no rejected take was given", "invalid_request_error")
		return
	}
	s.recordFeedback(w, r, u, req)
}

func (s *Server) recordFeedback(w http.ResponseWriter, r *http.Request, u *domain.User, req feedbackRequest) {

	ctx := r.Context()
	compatID := r.PathValue("id")
	msg, err := s.store.MessageByCompatForUser(ctx, u.ID, compatID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			openAIErr(w, http.StatusNotFound, "message not found", "invalid_request_error")
			return
		}
		openAIErr(w, http.StatusInternalServerError, "could not load the message", "server_error")
		return
	}
	if msg.Role != "assistant" && msg.Role != "bot" {
		// Rating your own message is not feedback about the model.
		openAIErr(w, http.StatusBadRequest, "only the character's replies can be rated", "invalid_request_error")
		return
	}

	subject, err := s.feedbackSubject(ctx, u, msg)
	if err != nil {
		openAIErr(w, http.StatusInternalServerError, "could not check eligibility", "server_error")
		return
	}

	// The rejected takes, as text, when the reader supplied their ids.
	var rejectedText []string
	for _, id := range req.Rejected {
		if strings.TrimSpace(id) == "" || id == msg.ID {
			continue
		}
		other, err := s.store.MessageByCompatForUser(ctx, u.ID, id)
		if err != nil {
			// A take that is gone is not worth failing the whole rating over.
			continue
		}
		rejectedText = append(rejectedText, other.Content)
	}

	captured := false
	reason := ""
	if s.feedback != nil {
		if err := s.feedback.Capture(ctx, subject, feedback.Input{
			MessageID:    msg.ID,
			Rating:       req.Rating,
			Reasons:      req.Reasons,
			Note:         req.Note,
			TakenText:    msg.Content,
			RejectedText: strings.Join(rejectedText, "\n\n"),
		}); err != nil {
			if !errors.Is(err, feedback.ErrNotEligible) {
				openAIErr(w, http.StatusInternalServerError, "could not record feedback", "server_error")
				return
			}
			reason = string(feedback.ReasonOf(err))
		} else {
			captured = true
		}
	} else {
		reason = string(feedback.TrainingDisabled)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"recorded":          true,
		"training_captured": captured,
		"ineligible_reason": reason,
	})
}

// feedbackSubject assembles what eligibility is judged against: the account, plus
// the three facts about provenance that the plan excludes on.
func (s *Server) feedbackSubject(ctx context.Context, u *domain.User, msg *domain.Message) (feedback.Subject, error) {
	conv, err := s.store.ConversationScoped(ctx, u.ID, msg.ConversationID)
	if err != nil {
		return feedback.Subject{}, err
	}

	subject := feedback.Subject{User: u, CharacterIsOwn: false}
	if conv.CharacterID != nil {
		owner, err := s.store.CharacterOwner(ctx, *conv.CharacterID)
		if err == nil {
			subject.CharacterIsOwn = owner == u.ID
		}
		// An unresolvable owner is treated as third-party: the exclusion is the
		// safe direction, and "we could not tell" is not consent.
	}
	// WS13 §1 also excludes imported chat histories and moderation-flagged
	// conversations. Neither has a producer in this codebase yet -- there is no
	// history-import path and conversations have no moderation flag column -- so
	// both are left false rather than being faked. The fields exist so that when
	// those producers arrive they cannot be forgotten: the exclusion is enforced
	// here, not at the producer.
	return subject, nil
}
