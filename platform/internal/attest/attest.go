// Package attest scores onboarding device attestation for account-farming
// defense. Scoring is pure (no DB, no clock) so it is unit-testable; the
// API layer supplies server-computed inputs (IP velocity, fingerprint
// matches) and persists the verdict. Client numbers are advisory — the
// block/monitor decision weights server-computed signals heaviest.
package attest

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
)

const (
	// RiskBlockCoins soft-bans coin earning. Unreachable on any single
	// signal alone (max single weight is 30): blocking always needs
	// corroboration, which is what keeps VPN/Tor populations out of it.
	RiskBlockCoins = 60
	// RiskMonitored forces elevated proof-of-work without blocking.
	RiskMonitored = 35

	// IPVelocityLimit caps signups per salted IP hash per VelocityWindow.
	IPVelocityLimit = 10
	// CanvasMatchMin distinct blocked-tied IPs before a canvas hash counts.
	CanvasMatchMin = 2

	// CpuPuzzleRounds must match the frontend worker exactly.
	CpuPuzzleRounds = 250000
)

// Signals is everything scoring needs. CpuMs/Cores/etc. arrive from the
// client and are treated as claims; Velocity and AbuserMatches are
// computed server-side and trusted.
type Signals struct {
	CpuMs         int
	CpuSeed       int64
	CpuFp         string
	Cores         int
	RamGB         float64
	WebGLRenderer string
	JitterClass   string // "flat" | "graduated" | ""
	CanvasHash    string
	Mobile        bool
	Velocity      int
	AbuserMatches int
}

// VerifyCpuFp recomputes the worker's Puzzle-A chain: FNV-style imul over
// CpuPuzzleRounds starting from the client-supplied seed. A mismatch means
// the payload was forged without running the work.
func VerifyCpuFp(seed int64, fp string) bool {
	h := uint32(seed)
	for i := 0; i < CpuPuzzleRounds; i++ {
		h = h ^ uint32(i)
		h = h * 0x01000193
	}
	var b [4]byte
	b[0], b[1], b[2], b[3] = byte(h>>24), byte(h>>16), byte(h>>8), byte(h)
	return strings.EqualFold(hex.EncodeToString(b[:]), strings.TrimSpace(fp))
}

// ScoreAttestation returns 0-100 and the fired check names.
func ScoreAttestation(s Signals) (int, []string) {
	score := 0
	var failed []string
	fire := func(name string, w int) {
		score += w
		failed = append(failed, name)
	}

	if s.Velocity >= IPVelocityLimit {
		fire("ip_velocity", 25)
	}

	// Device-class calibrated: phones legitimately score like cheap VPS
	// nodes, so thresholds differ and the check is one vote, never alone.
	slowAt, tooFastAt := 1000, 5
	if s.Mobile {
		slowAt = 2500
	}
	cpuOK := VerifyCpuFp(s.CpuSeed, s.CpuFp)
	if s.CpuMs > slowAt || s.CpuMs < tooFastAt || !cpuOK {
		fire("cpu_anomaly", 20)
	}

	if hardwareContradiction(s) {
		fire("hardware_contradiction", 20)
	}

	if s.JitterClass == "flat" {
		fire("timing_flat", 5)
	}

	if s.CanvasHash != "" && s.AbuserMatches >= CanvasMatchMin {
		fire("banned_fingerprint", 30)
	}

	if score > 100 {
		score = 100
	}
	return score, failed
}

// Route maps a score plus its corroboration to an action. Blocking needs a
// hardware-anchored signal (cpu or contradiction): velocity+fingerprint
// alone caps at monitor, which keeps shared-IP and uniform-fingerprint
// populations (VPN, Tor, campuses) out of auto-ban.
func Route(score int, failed []string) (blocked, monitored bool) {
	anchored := false
	for _, f := range failed {
		if f == "cpu_anomaly" || f == "hardware_contradiction" {
			anchored = true
			break
		}
	}
	if score >= RiskBlockCoins && anchored {
		return true, false
	}
	if score >= RiskMonitored {
		return false, true
	}
	return false, false
}

// hardwareContradiction flags only crude, tolerance-first combos. Brave and
// other privacy browsers farble renderer strings into generic values —
// those read as "unknown", never as software rendering, so they pass.
func hardwareContradiction(s Signals) bool {
	r := strings.ToLower(s.WebGLRenderer)
	software := strings.Contains(r, "swiftshader") ||
		strings.Contains(r, "llvmpipe") ||
		strings.Contains(r, "mesa") ||
		strings.Contains(r, "software") ||
		strings.Contains(r, "basic render")
	if software && s.Cores >= 8 {
		return true
	}
	if s.RamGB > 0 && s.RamGB <= 1 && s.Cores >= 8 {
		return true
	}
	return false
}

// IPHash salts with the date so buckets rotate automatically with nothing
// stored. The raw IP never touches the disk.
func IPHash(secret []byte, ip string, now time.Time) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(now.UTC().Format("2006-01-02") + "|" + strings.TrimSpace(ip)))
	return hex.EncodeToString(mac.Sum(nil))
}

// IPHashOrEmpty is IPHash that yields "" when no secret is configured
// (offline tooling). Velocity counting treats "" as unattributable.
func IPHashOrEmpty(secret []byte, ip string, now time.Time) string {
	if len(secret) == 0 || strings.TrimSpace(ip) == "" {
		return ""
	}
	return IPHash(secret, ip, now)
}

// CpuAnomalyThreshold exposes the calibrated bound for telemetry copy.
func CpuAnomalyThreshold(mobile bool) int {
	if mobile {
		return 2500
	}
	return 1000
}
