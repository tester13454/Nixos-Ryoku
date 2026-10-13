package api

// Ad checkpoint endpoints (Phase 5).
//
// The reward loop, stated precisely:
//   - the user asks whether a checkpoint is due;
//   - the ad plays (that is one impression, reported once, by the ad SDK);
//   - the client reports presence evidence, which the server grades;
//   - completing grants OUR coins and session budget.
//
// Completing a checkpoint never emits an ad-network event. Reporting extra
// engagement to inflate eCPM is invalid traffic, and the reward here exists to
// pay the user for watching, not to manufacture billable activity.

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/store"
)

// Presence thresholds. Kept here rather than in config because they encode a
// measurement standard (MRC viewability: >=50% of pixels in an in-focus tab
// for >=1 continuous second) rather than a business tunable.
const (
	minWatchMS        = 3000
	minFocusRatio     = 0.50
	minViewableSecond = 1
)

// checkpointTTL is how long an unpaid checkpoint stays payable before it is
// expired, so one ignored ad cannot block the user indefinitely.
const checkpointTTL = 6 * time.Hour

func (s *Server) handleCurrentCheckpoint(w http.ResponseWriter, r *http.Request, u *domain.User) {
	ctx := r.Context()
	if n, err := s.store.ExpireOldCheckpoints(ctx, u.ID, checkpointTTL); err != nil {
		s.log.Error("expire checkpoints", "err", err)
	} else if n > 0 {
		s.log.Debug("expired stale checkpoints", "count", n)
	}

	cp, err := s.store.DueCheckpoint(ctx, u.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeJSON(w, http.StatusOK, map[string]any{"checkpoint": nil, "due": false})
			return
		}
		openAIErr(w, http.StatusInternalServerError, "could not load checkpoint", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"checkpoint": cp, "due": true})
}

type completeCheckpointRequest struct {
	// Impression evidence. Exactly one impression is recorded per checkpoint.
	Network       string  `json:"network"`
	CreativeID    string  `json:"creative_id"`
	ViewableRatio float64 `json:"viewable_ratio"`
	ViewableSecs  int     `json:"viewable_seconds"`

	// Presence evidence, used to grade the attempt.
	WatchMS    int     `json:"watch_ms"`
	FocusRatio float64 `json:"focus_ratio"`
	TabVisible bool    `json:"tab_visible"`
}

// gradeCheckpoint applies the presence rules.
//
// These signals are client-reported, so they are recorded rather than trusted
// silently: the raw values and the verdict both land in
// checkpoint_attempts, which makes a bad grade auditable after the fact.
func gradeCheckpoint(req completeCheckpointRequest) (bool, string) {
	if !req.TabVisible {
		return false, "tab was not in the foreground"
	}
	if req.WatchMS < minWatchMS {
		return false, "watched too briefly"
	}
	if req.FocusRatio < minFocusRatio {
		return false, "insufficient focus time"
	}
	if req.ViewableRatio > 0 && req.ViewableSecs < minViewableSecond {
		return false, "never met the viewability threshold"
	}
	return true, ""
}

func (s *Server) handleCompleteCheckpoint(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req completeCheckpointRequest
	if err := decodeJSON(r, &req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}
	ctx := r.Context()
	cpID := r.PathValue("id")

	cp, err := s.store.CheckpointForUser(ctx, u.ID, cpID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			openAIErr(w, http.StatusNotFound, "checkpoint not found", "invalid_request_error")
			return
		}
		openAIErr(w, http.StatusInternalServerError, "could not load checkpoint", "server_error")
		return
	}
	if cp.State != "due" {
		openAIErr(w, http.StatusConflict, "checkpoint is no longer payable", "invalid_request_error")
		return
	}

	passed, reason := gradeCheckpoint(req)
	if err := s.store.RecordAttempt(ctx, cpID, u.ID, req.WatchMS, req.FocusRatio,
		req.TabVisible, passed, reason); err != nil {
		s.log.Error("record attempt", "err", err)
	}

	// The impression is the billable artifact, so it is recorded only for an
	// attempt that passed. Recording it before grading would mean a user who
	// switched tabs once had burned their single impression for that
	// checkpoint and could then never complete it -- the server would keep
	// refusing with 409 while the ad had genuinely been watched.
	if !passed {
		// A failed grade is recorded but not paid, and the checkpoint stays due
		// so the user can retry with a genuine watch. The message is generic
		// on purpose: the sub-reason names grading thresholds, and the full
		// checkpoint (with its reward amounts) is not echoed back on failure.
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error": map[string]any{
				"message": "human verification failed",
				"type":    "verification_failed",
			},
			"graded": false,
		})
		return
	}

	// One impression per checkpoint. A second attempt hits the primary key and
	// is reported, not absorbed, so over-reporting is visible.
	if req.ViewableRatio > 0 {
		if err := s.store.RecordImpression(ctx, cpID, u.ID, req.Network,
			req.CreativeID, req.ViewableRatio, req.ViewableSecs); err != nil {
			if errors.Is(err, store.ErrCheckpointConsumed) {
				openAIErr(w, http.StatusConflict,
					"an impression was already recorded for this checkpoint", "invalid_request_error")
				return
			}
			s.log.Error("record impression", "err", err)
			openAIErr(w, http.StatusInternalServerError, "could not record impression", "server_error")
			return
		}
	}

	completed, err := s.store.CompleteCheckpoint(ctx, cpID, u.ID, req.Network)
	if err != nil {
		if errors.Is(err, store.ErrCheckpointConsumed) {
			openAIErr(w, http.StatusConflict, "checkpoint already completed", "invalid_request_error")
			return
		}
		s.log.Error("complete checkpoint", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not complete checkpoint", "server_error")
		return
	}

	if s.claimAnomalyHold(ctx, u.ID) {
		s.recordClaim(ctx, u.ID, store.ClaimFlowCheckpoint, store.ClaimRejected, "anomaly_hold", s.claimIPHash(r), cpID)
		writeAnomalyHold(w)
		return
	}

	// awarded echoes exactly what the ledger received. The reward row
	// carries the base amount; the credit applies the market multiplier,
	// so reporting the base as "awarded" would lie about what landed.
	balance := u.Coins
	awarded := int64(0)
	if completed.RewardCoins > 0 {
		// Apply the same geo multiplier the direct ad path uses. This credit
		// hardcoded a 1.0 multiplier and the registration-time tier, so a
		// checkpoint paid full price in every market: the one completion path
		// that is cheapest to reach, since it needs no ad token at all.
		gt := s.gate.GeoTier(ctx, u, "")
		payout := int64(float64(completed.RewardCoins) * gt.Multiplier)
		if payout < 1 {
			payout = 1
		}
		bal, err := s.store.CreditCoins(ctx, u.ID, payout,
			domain.LedgerAdReward, checkpointLedgerSource(req.Network), gt.Tier, gt.Multiplier, &cpID)
		if err != nil {
			s.log.Error("credit checkpoint reward", "err", err)
			openAIErr(w, http.StatusInternalServerError, "could not credit reward", "server_error")
			return
		}
		balance = bal
		awarded = payout
		s.recordClaim(ctx, u.ID, store.ClaimFlowCheckpoint, store.ClaimCompleted, "", s.claimIPHash(r), cpID)
		s.maybeRecoverOverage(ctx, u.ID)
	}

	var budget int
	if completed.RewardTurns > 0 {
		usage, err := s.store.GrantSessionBudget(ctx, u.ID, store.Today(), completed.RewardTurns, true)
		if err != nil {
			s.log.Error("grant checkpoint turns", "err", err)
		} else if usage != nil {
			budget = usage.SessionBudget
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"checkpoint":     completed,
		"graded":         true,
		"coins":          balance,
		"awarded":        awarded,
		"session_budget": budget,
	})
}

func sourceOr(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

// checkpointLedgerSource allowlists the ledger source for checkpoint
// credits. The network name arrives from the client, so letting it flow
// verbatim into coin_ledger would let anyone write arbitrary source
// strings into the financial audit trail.
func checkpointLedgerSource(network string) string {
	switch strings.ToLower(strings.TrimSpace(network)) {
	case "rewarded", "linkvertise", "mock":
		return strings.ToLower(strings.TrimSpace(network))
	default:
		return "rewarded"
	}
}

func (s *Server) handleAdRewardHistory(w http.ResponseWriter, r *http.Request, u *domain.User) {
	rows, err := s.store.AdRewardHistory(r.Context(), u.ID, 100)
	if err != nil {
		s.log.Error("ad reward history", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not load history", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rewards": rows})
}
