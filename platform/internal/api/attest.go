package api

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/mst/charplatform/internal/attest"
	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/flags"
)

type attestRequest struct {
	CpuMs         int     `json:"cpu_ms"`
	CpuSeed       int64   `json:"cpu_seed"`
	CpuFp         string  `json:"cpu_fp"`
	Cores         int     `json:"cores"`
	RamGB         float64 `json:"ram_gb"`
	WebGLRenderer string  `json:"webgl_renderer"`
	JitterClass   string  `json:"jitter"`
	CanvasHash    string  `json:"canvas_hash"`
	Mobile        bool    `json:"mobile"`
	ScreenW       int     `json:"screen_w"`
	ScreenH       int     `json:"screen_h"`
	ColorDepth    int     `json:"color_depth"`
	PixelRatio    float64 `json:"pixel_ratio"`
	Timezone      string  `json:"timezone"`
	Language      string  `json:"language"`
	Touch         bool    `json:"touch"`
}

// handleAttest scores one onboarding attestation and routes the account.
// Monitor-grade: attestation may add a block for a suspicious account but
// never clears an existing one. Re-attesting clean does not unblock earning;
// the Linkvertise strict hash is the real anti-farm gate.
// Rate-limited like everything else, so farms cannot probe-score for free.
func (s *Server) handleAttest(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req attestRequest
	if err := decodeJSON(r, &req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}
	ctx := r.Context()
	now := time.Now()

	ipHash := attest.IPHash(s.cfg.TokenSecret, peerIP(r), now)
	velocity, err := s.store.SignupVelocity(ctx, ipHash, 24*time.Hour)
	if err != nil {
		s.log.Error("attest velocity", "err", err)
		velocity = 0
	}
	matches := 0
	if req.CanvasHash != "" {
		matches, err = s.store.CanvasAbuserMatches(ctx, req.CanvasHash, 30*24*time.Hour)
		if err != nil {
			s.log.Error("attest canvas match", "err", err)
			matches = 0
		}
	}

	// Claim-abuse counters are server-computed from telemetry over the
	// trailing 30 days. A fresh account has no history and scores zero
	// here, which is correct: these probes need repetition to fire.
	claimSince := now.Add(-30 * 24 * time.Hour)
	powBurns, _ := s.store.ClaimReasonCount(ctx, u.ID, claimSince, "burn:")
	premature, _ := s.store.ClaimReasonCount(ctx, u.ID, claimSince, "burn:premature")
	fastLandings, _ := s.store.ClaimReasonCount(ctx, u.ID, claimSince, "flag:fast_landing")
	referrerFails, _ := s.store.ClaimReasonCount(ctx, u.ID, claimSince, "reject:bad_referrer")

	signals := attest.Signals{
		CpuMs: req.CpuMs, CpuSeed: req.CpuSeed, CpuFp: req.CpuFp,
		Cores: req.Cores, RamGB: req.RamGB, WebGLRenderer: req.WebGLRenderer,
		JitterClass: req.JitterClass, CanvasHash: req.CanvasHash, Mobile: req.Mobile,
		ScreenW: req.ScreenW, ScreenH: req.ScreenH, ColorDepth: req.ColorDepth,
		PixelRatio: req.PixelRatio, Timezone: req.Timezone, Language: req.Language,
		Touch:    req.Touch,
		Velocity: velocity, AbuserMatches: matches,
		PowBurns: powBurns, PrematureSubmits: premature,
		FastLandings: fastLandings, ReferrerFails: referrerFails,
	}
	score, failed := attest.ScoreAttestation(signals)

	// Device correlation: record the fingerprint, then check the ban
	// list. A banned-device hit forces a block regardless of score — the
	// device already proved itself once. Fail-open without the store.
	if s.devices != nil {
		stable := attest.StableHash(signals)
		_ = s.devices.RecordFingerprint(ctx, u.ID, stable, map[string]any{
			"cores": req.Cores, "ram_gb": req.RamGB,
			"screen":   [2]int{req.ScreenW, req.ScreenH},
			"timezone": req.Timezone, "mobile": req.Mobile,
			// GPU family bucket, not the renderer string: the
			// quarantine worker diffs this against incoming logins
			// to spot handoffs (phone account arriving on
			// SwiftShader), and a family name cannot re-identify.
			"gpu": attest.GPUFamily(req.WebGLRenderer),
		})
		if banned, err := s.devices.IsBannedDevice(ctx, stable); err == nil && banned {
			score, failed = 100, []string{"banned_device"}
		}
	}

	blocked, monitored := attest.Route(score, failed)
	// Attestation is monitor-grade: it may add a block for a suspicious
	// account, but it must never clear one. A single synthetic, passing
	// attestation is not proof of legitimacy -- the Linkvertise strict
	// hash is the real anti-farm gate. Preserve any existing block.
	blocked = blocked || u.CoinEarningBlocked

	flagPayload, _ := json.Marshal(failedFlags(failed))
	if err := s.store.SetAttestation(ctx, u.ID, score, blocked, string(flagPayload)); err != nil {
		s.log.Error("attest persist", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not record attestation", "server_error")
		return
	}
	if err := s.store.LogAttestation(ctx, u.ID, ipHash, req.CpuMs, req.Cores, req.CanvasHash, score, failed); err != nil {
		s.log.Error("attest log", "err", err)
	}

	// Layer 1 flag: attestation outcomes become scoring input for the
	// wave engine instead of dying in this handler. Advisory like
	// everything else -- the scorer, not this line, decides meaning.
	ae := &flags.AttestationEmitter{Base: flags.New(s.store)}
	if ferr := ae.FlagAttestation(ctx, u.ID, score, failed, matches >= attest.CanvasMatchMin && req.CanvasHash != ""); ferr != nil {
		s.log.Debug("attest flag", "err", ferr)
	}

	action := "allow"
	if blocked {
		action = "flag_suspicious"
	} else if monitored {
		action = "monitor"
	}
	// The exact score stays server-side: it is the verification formula
	// the client would hill-climb against. Passed/action/monitored is the
	// full contract the client needs (monitored drives elevated PoW).
	writeJSON(w, http.StatusOK, map[string]any{
		"passed": !blocked, "action": action, "monitored": monitored,
	})
}

func failedFlags(failed []string) map[string]bool {
	out := make(map[string]bool, len(failed))
	for _, f := range failed {
		out[f] = true
	}
	return out
}
