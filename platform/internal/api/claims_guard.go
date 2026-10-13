package api

import (
	"context"
	"net/http"
	"time"

	"github.com/mst/charplatform/internal/attest"
	"github.com/mst/charplatform/internal/claimdetect"
	"github.com/mst/charplatform/internal/flags"
	"github.com/mst/charplatform/internal/store"
)

// anomalyHoldMessage is the entire public contract of a held claim. No
// sub-reason, no score, no window: the detection criteria stay
// server-side, and the detail goes to abuse_flags where reviewers read it.
const anomalyHoldMessage = "Our systems have detected anomalies with this transaction. Your reward has been placed under review."

// claimIPHash salts the peer address for telemetry. Raw IPs never touch
// the claim tables; the daily-rotated HMAC is the only network signal.
func (s *Server) claimIPHash(r *http.Request) string {
	return attest.IPHashOrEmpty(s.cfg.TokenSecret, peerIP(r), time.Now())
}

// recordClaim appends one telemetry row. Telemetry must never fail a
// claim, so errors are logged and swallowed here, never returned.
func (s *Server) recordClaim(ctx context.Context, userID, flow, outcome, reason, ipHash, sessionRef string) {
	if err := s.store.RecordClaimEvent(ctx, userID, flow, outcome, reason, ipHash, sessionRef); err != nil {
		s.log.Warn("claim telemetry", "err", err)
	}
}

// claimAnomalyHold reports whether an account's long-horizon earn cadence
// looks scripted. On a hit it records the Layer 1 flag (the wave scorer,
// not this line, decides what it means) and returns true: the caller
// denies this claim with the generic hold message and writes no coins.
func (s *Server) claimAnomalyHold(ctx context.Context, userID string) bool {
	times, err := s.store.ClaimTimes(ctx, userID, time.Now().UTC().Add(-claimdetect.MacroWindow))
	if err != nil {
		s.log.Warn("claim cadence lookup", "err", err)
		return false
	}
	if !claimdetect.RigidCadence(times) {
		return false
	}
	em := &flags.EconomicEmitter{Base: flags.New(s.store)}
	if ferr := em.FlagEconomic(ctx, userID, "claim_cadence_outlier", map[string]any{
		"claims":            len(times),
		"interval_stddev_s": claimdetect.IntervalStdDev(times).Seconds(),
		"hour_entropy":      claimdetect.HourEntropy(times),
		"window":            "90d",
		"source":            "redeem_gate",
	}); ferr != nil {
		s.log.Warn("claim cadence flag", "err", ferr)
	}
	s.recordClaim(ctx, userID, store.ClaimFlowLinkvertise, store.ClaimRejected, "anomaly_hold", "", "")
	return true
}

// writeAnomalyHold denies a claim without teaching the caller why.
func writeAnomalyHold(w http.ResponseWriter) {
	openAIErr(w, http.StatusUnprocessableEntity, anomalyHoldMessage, "anomaly_detected")
}

// maybeRecoverOverage sweeps one account's memory subscription after
// any coin credit: the moment a graced balance reaches the price, the
// debit fires and the hold lifts without waiting for the hourly
// sweeper. Best-effort and silent by design: a billing sweep must
// never fail the credit it follows.
func (s *Server) maybeRecoverOverage(ctx context.Context, userID string) {
	bytes, err := s.store.MemoryUsage(ctx, userID)
	if err != nil || bytes <= s.cfg.MemoryQuotaBytes {
		return
	}
	ok, err := s.store.MemoryOverageCharge(ctx, userID, bytes,
		s.cfg.MemoryQuotaBytes, s.cfg.MemoryOverageBlock, s.cfg.MemoryOveragePrice)
	if err != nil {
		s.log.Warn("overage auto-take failed", "error", err, "user", userID)
		return
	}
	if ok {
		s.log.Info("overage auto-take succeeded", "user", userID)
	}
}
