package attest

import (
	"testing"
	"time"
)

func fpFor(seed int64) string {
	h := uint32(seed)
	for i := 0; i < CpuPuzzleRounds; i++ {
		h = h ^ uint32(i)
		h = h * 0x01000193
	}
	const hexd = "0123456789abcdef"
	b := []byte{byte(h >> 24), byte(h >> 16), byte(h >> 8), byte(h)}
	out := make([]byte, 0, 8)
	for _, c := range b {
		out = append(out, hexd[c>>4], hexd[c&15])
	}
	return string(out)
}

func cleanDesktop() Signals {
	return Signals{
		CpuMs: 180, CpuSeed: 42, CpuFp: fpFor(42),
		Cores: 8, RamGB: 16, WebGLRenderer: "ANGLE (NVIDIA, NVIDIA GeForce RTX 4060)",
		JitterClass: "graduated", CanvasHash: "abc123", Mobile: false,
		Velocity: 1, AbuserMatches: 0,
	}
}

func TestCleanDesktopScoresZero(t *testing.T) {
	score, failed := ScoreAttestation(cleanDesktop())
	if score != 0 || len(failed) != 0 {
		t.Fatalf("score=%d failed=%v", score, failed)
	}
	if b, m := Route(score, failed); b || m {
		t.Fatalf("clean must allow")
	}
}

func TestFarmVMBlocked(t *testing.T) {
	s := cleanDesktop()
	s.CpuMs = 1500
	s.Cores = 32
	s.RamGB = 64
	s.WebGLRenderer = "WebKit WebGL, SwiftShader (Google Inc.)"
	s.Velocity = 12
	score, failed := ScoreAttestation(s)
	// 25 + 20 + 20 = 65, anchored by cpu+hardware
	if score != 65 {
		t.Fatalf("score=%d failed=%v", score, failed)
	}
	if b, _ := Route(score, failed); !b {
		t.Fatalf("farm must block")
	}
}

func TestSharedIPNeverBlocksAlone(t *testing.T) {
	// VPN/Tor-shaped: velocity + banned fingerprint + flat jitter, but no
	// hardware-anchored signal. Score hits 60 yet must only monitor.
	s := cleanDesktop()
	s.Velocity = 12
	s.AbuserMatches = 3
	s.JitterClass = "flat"
	score, failed := ScoreAttestation(s)
	if score != 60 {
		t.Fatalf("score=%d failed=%v", score, failed)
	}
	b, m := Route(score, failed)
	if b || !m {
		t.Fatalf("shared-population must monitor, not block (b=%v m=%v)", b, m)
	}
}

func TestMobileCalibrated(t *testing.T) {
	s := cleanDesktop()
	s.Mobile = true
	s.CpuMs = 1800 // slow for desktop, normal for a phone
	s.Cores = 8
	s.WebGLRenderer = "ANGLE (ARM, Mali-G78)"
	score, failed := ScoreAttestation(s)
	if score != 0 {
		t.Fatalf("mobile must not flag: score=%d failed=%v", score, failed)
	}
}

func TestForgedCpuFp(t *testing.T) {
	s := cleanDesktop()
	s.CpuFp = "deadbeef"
	score, failed := ScoreAttestation(s)
	if score != 20 {
		t.Fatalf("score=%d failed=%v", score, failed)
	}
	if b, m := Route(score, failed); b || m {
		t.Fatalf("lone cpu anomaly must not even monitor: score=%d", score)
	}
}

func TestTooFastCpu(t *testing.T) {
	s := cleanDesktop()
	s.CpuMs = 1 // impossible: faster than the work itself
	if score, _ := ScoreAttestation(s); score != 20 {
		t.Fatalf("score=%d", score)
	}
}

func TestWeightsBounded(t *testing.T) {
	s := cleanDesktop()
	s.CpuMs = 5000
	s.Cores = 64
	s.RamGB = 128
	s.WebGLRenderer = "llvmpipe (LLVM)"
	s.JitterClass = "flat"
	s.CanvasHash = "x"
	s.AbuserMatches = 9
	s.Velocity = 99
	score, _ := ScoreAttestation(s)
	if score > 100 {
		t.Fatalf("score=%d exceeds bound", score)
	}
}

func TestIPHashRotates(t *testing.T) {
	secret := []byte("test-secret")
	a := IPHash(secret, "1.2.3.4", time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC))
	b := IPHash(secret, "1.2.3.4", time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC))
	c := IPHash(secret, "5.6.7.8", time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC))
	if len(a) != 64 || a == b || a == c {
		t.Fatalf("rotation/isolation broken")
	}
	if IPHashOrEmpty(nil, "1.2.3.4", time.Now()) != "" {
		t.Fatalf("empty secret must yield empty hash")
	}
}
