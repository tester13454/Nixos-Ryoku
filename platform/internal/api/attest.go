package api

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/mst/charplatform/internal/attest"
	"github.com/mst/charplatform/internal/domain"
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
// Idempotent and re-runnable: a flagged user who re-attests clean on a
// real device is unblocked, which is the false-positive escape hatch.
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

	signals := attest.Signals{
		CpuMs: req.CpuMs, CpuSeed: req.CpuSeed, CpuFp: req.CpuFp,
		Cores: req.Cores, RamGB: req.RamGB, WebGLRenderer: req.WebGLRenderer,
		JitterClass: req.JitterClass, CanvasHash: req.CanvasHash, Mobile: req.Mobile,
		ScreenW: req.ScreenW, ScreenH: req.ScreenH, ColorDepth: req.ColorDepth,
		PixelRatio: req.PixelRatio, Timezone: req.Timezone, Language: req.Language,
		Touch: req.Touch,
		Velocity: velocity, AbuserMatches: matches,
	}
	score, failed := attest.ScoreAttestation(signals)

	// Device correlation: record the fingerprint, then check the ban
	// list. A banned-device hit forces a block regardless of score — the
	// device already proved itself once. Fail-open without the store.
	if s.devices != nil {
		stable := attest.StableHash(signals)
		_ = s.devices.RecordFingerprint(ctx, u.ID, stable, map[string]any{
			"cores": req.Cores, "ram_gb": req.RamGB,
			"screen": [2]int{req.ScreenW, req.ScreenH},
			"timezone": req.Timezone, "mobile": req.Mobile,
		})
		if banned, err := s.devices.IsBannedDevice(ctx, stable); err == nil && banned {
			score, failed = 100, []string{"banned_device"}
		}
	}

	blocked, monitored := attest.Route(score, failed)

	flags, _ := json.Marshal(failedFlags(failed))
	if err := s.store.SetAttestation(ctx, u.ID, score, blocked, string(flags)); err != nil {
		s.log.Error("attest persist", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not record attestation", "server_error")
		return
	}
	if err := s.store.LogAttestation(ctx, u.ID, ipHash, req.CpuMs, req.Cores, req.CanvasHash, score, failed); err != nil {
		s.log.Error("attest log", "err", err)
	}

	action := "allow"
	if blocked {
		action = "flag_suspicious"
	} else if monitored {
		action = "monitor"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"passed": !blocked, "action": action, "score": score, "monitored": monitored,
	})
}

func failedFlags(failed []string) map[string]bool {
	out := make(map[string]bool, len(failed))
	for _, f := range failed {
		out[f] = true
	}
	return out
}
