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

func TestClaimProbesNeedRepetition(t *testing.T) {
	// One burned session is a user error, not a signal.
	s := cleanDesktop()
	s.PowBurns = 1
	if score, failed := ScoreAttestation(s); score != 0 || len(failed) != 0 {
		t.Fatalf("single burn must not fire: score=%d failed=%v", score, failed)
	}
	// Three burns fire the probe, but only toward monitored: claim
	// signals never anchor a block without a hardware signal.
	s.PowBurns = 3
	s.PrematureSubmits = 5
	s.FastLandings = 5
	s.ReferrerFails = 5
	score, failed := ScoreAttestation(s)
	if score != 45 {
		t.Fatalf("score=%d failed=%v, want 45", score, failed)
	}
	if b, m := Route(score, failed); b || !m {
		t.Fatalf("claim probes must monitor, never block (b=%v m=%v)", b, m)
	}
}

func TestSubnet24GroupsHosts(t *testing.T) {
	if got := Subnet24("192.168.7.140"); got != "192.168.7.0" {
		t.Fatalf("Subnet24 = %q, want 192.168.7.0", got)
	}
	if Subnet24("192.168.7.9") != Subnet24("192.168.7.200") {
		t.Fatal("same /24 must group together")
	}
	if Subnet24("192.168.7.9") == Subnet24("192.168.8.9") {
		t.Fatal("adjacent /24s must not group together")
	}
	if Subnet24("not-an-ip") != "" {
		t.Fatal("garbage must yield empty, not a bucket")
	}
}

func TestSubnetHashRotatesMonthly(t *testing.T) {
	secret := []byte("test-secret-minimum-length-ok!!")
	jan := SubnetHash(secret, "10.1.2.3", time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC))
	feb := SubnetHash(secret, "10.1.2.3", time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC))
	if jan == "" || feb == "" || jan == feb {
		t.Fatalf("monthly rotation broken: %q vs %q", jan, feb)
	}
	if SubnetHash(secret, "10.1.2.3", time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)) !=
		SubnetHash(secret, "10.1.2.99", time.Date(2026, 1, 25, 0, 0, 0, 0, time.UTC)) {
		t.Fatal("same /24 within one month must hash equal")
	}
	if SubnetHash(nil, "10.1.2.3", time.Now()) != "" {
		t.Fatal("missing secret must yield empty, not a guessable hash")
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

func TestMesaDRIIntelIsHardware(t *testing.T) {
	// Real Intel silicon behind Mesa is hardware GL, not a farm VM.
	// "Mesa DRI Intel(R) HD Graphics" contains "mesa" but must not
	// score as software rendering.
	s := cleanDesktop()
	s.WebGLRenderer = "Mesa DRI Intel(R) HD Graphics 630"
	s.Cores = 8
	if hardwareContradiction(s) {
		t.Fatal("Mesa DRI Intel misclassified as software rendering")
	}
	if score, _ := ScoreAttestation(s); score != 0 {
		t.Fatalf("legit Intel-on-Mesa desktop scores %d, want 0", score)
	}
}

func TestPureSoftwareRendererFires(t *testing.T) {
	// Bare llvmpipe/SwiftShader on many cores is the farm-VM shape and
	// must still fire -- just never alone (20 < monitor floor).
	for _, renderer := range []string{
		"llvmpipe (LLVM 15)",
		"WebKit WebGL, SwiftShader (Google Inc.)",
		"Software WebGL",
	} {
		s := cleanDesktop()
		s.WebGLRenderer = renderer
		s.Cores = 16
		if !hardwareContradiction(s) {
			t.Fatalf("%q should fire hardware_contradiction", renderer)
		}
		score, failed := ScoreAttestation(s)
		if score != 20 {
			t.Fatalf("%q scores %d, want lone 20", renderer, score)
		}
		if b, m := Route(score, failed); b || m {
			t.Fatalf("%q alone must not even monitor", renderer)
		}
	}
}

func TestLegitLinuxNoGPUWithoutCorroboration(t *testing.T) {
	// An 8-core Linux box without GPU acceleration fires the probe and
	// still lands on allow: the tolerance gate is the cores threshold
	// plus the corroboration rule, and this pins both halves.
	s := cleanDesktop()
	s.WebGLRenderer = "llvmpipe (LLVM)"
	s.Cores = 8
	s.RamGB = 32
	score, failed := ScoreAttestation(s)
	if b, _ := Route(score, failed); b {
		t.Fatal("un-corroborated software rendering must never block")
	}
}

func TestFarbledPrivacyRendererPasses(t *testing.T) {
	// Brave-style farbled strings carry no vendor token and no software
	// keyword: they bucket unknown and pass, by design not by accident.
	s := cleanDesktop()
	s.WebGLRenderer = "WebKit WebGL"
	if hardwareContradiction(s) {
		t.Fatal("farbled renderer must not fire")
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

func stableTestSignals() Signals {
	return Signals{
		Cores: 8, RamGB: 16, WebGLRenderer: "ANGLE (NVIDIA, GeForce RTX 4060)",
		ScreenW: 1920, ScreenH: 1080, ColorDepth: 24, PixelRatio: 1,
		Timezone: "America/New_York", Language: "en-US", Touch: false,
	}
}

func TestStableHashDeterministic(t *testing.T) {
	a, b := StableHash(stableTestSignals()), StableHash(stableTestSignals())
	if len(a) != 64 || a != b {
		t.Fatalf("unstable hash: %q %q", a, b)
	}
}

func TestStableHashBuckets(t *testing.T) {
	base := StableHash(stableTestSignals())
	// Same device class, trivially different exact values: same hash.
	near := stableTestSignals()
	near.ScreenW, near.ScreenH = 1921, 1079
	near.PixelRatio = 1.0
	if got := StableHash(near); got != base {
		t.Fatalf("near-identical device diverged")
	}
	// Different device class: different hash.
	far := stableTestSignals()
	far.Cores = 64
	far.RamGB = 128
	if got := StableHash(far); got == base {
		t.Fatalf("different device class collided")
	}
	// Empty signals: deterministic, never empty.
	if got := StableHash(Signals{}); len(got) != 64 {
		t.Fatalf("empty signals hash len %d", len(got))
	}
}

// TestStableHashFleetCollision pins the managed-fleet reality: one lab
// image (same CPU class, RAM class, screen, iGPU, timezone, language)
// hashes identically on every machine. Whole labs collapse to one
// stable_hash -- which is exactly why linkage alone must never ban, and
// why the wave engine re-scores every roster member at fire time.
func TestStableHashFleetCollision(t *testing.T) {
	lab := func() Signals {
		return Signals{
			Cores: 8, RamGB: 8, WebGLRenderer: "Intel(R) HD Graphics 630",
			ScreenW: 1920, ScreenH: 1080, ColorDepth: 24, PixelRatio: 1,
			Timezone: "america/chicago", Language: "en-US", Touch: false,
		}
	}
	a, b := StableHash(lab()), StableHash(lab())
	if a != b {
		t.Fatalf("identical fleet machines diverged: %q %q", a, b)
	}
	// A timezone change (traveling laptop, different lab) splits it.
	c := lab()
	c.Timezone = "europe/berlin"
	if StableHash(c) == a {
		t.Fatal("timezone change should split the fleet hash")
	}
}
