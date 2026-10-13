package profile

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mst/charplatform/internal/retrieval"
)

func stubShadow(t *testing.T, probs map[string]map[string]float64) *retrieval.AgeClassifier {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ans := map[string]any{}
		for qid, p := range probs {
			best, maxp := "", 0.0
			for k, v := range p {
				if v > maxp {
					best, maxp = k, v
				}
			}
			cp := maxp
			ans[qid] = map[string]any{
				"choice": best, "probabilities": p, "answer_confidence": cp,
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"answers": ans})
	}))
	t.Cleanup(srv.Close)
	return retrieval.NewAgeClassifier(srv.URL, 5*time.Second)
}

func TestShadowVerdictFromPolicy(t *testing.T) {
	// Adult evidence positive, no minor signal => SAFE.
	ans := map[string]retrieval.Answer{
		"speaker_role":   {Choice: "adult", Confidence: 0.9},
		"states_own_age": {Choice: "no_claim", Confidence: 0.8},
		"adult_evidence": {Choice: "clear", Confidence: 0.85},
	}
	v, reasons := shadowVerdictFrom("- mortgage payment went through", ans)
	if v != VerdictSafe {
		t.Fatalf("adult evidence must SAFE: %v %v", v, reasons)
	}

	// Minor at the measured 0.50 cut => BAN.
	ans["speaker_role"] = retrieval.Answer{Choice: "minor", Confidence: 0.55}
	v, _ = shadowVerdictFrom("- school tomorrow", ans)
	if v != VerdictBan {
		t.Fatalf("minor 0.55 >= 0.50 cut must BAN: %v", v)
	}

	// Minor just below the cut => HOLD with reason.
	ans["speaker_role"] = retrieval.Answer{Choice: "minor", Confidence: 0.45}
	v, reasons = shadowVerdictFrom("- school tomorrow", ans)
	if v != VerdictHold {
		t.Fatalf("minor 0.45 < 0.50 cut must HOLD: %v", v)
	}
	found := false
	for _, r := range reasons {
		if r == "minor_signal_below_threshold" {
			found = true
		}
	}
	if !found {
		t.Fatalf("below-cut minor must leave a reason: %v", reasons)
	}

	// Explicit regex claim still bans with reason.
	ans["speaker_role"] = retrieval.Answer{Choice: "unclear", Confidence: 0.5}
	v, reasons = shadowVerdictFrom("- i'm 16 btw", ans)
	if v != VerdictBan {
		t.Fatalf("regex claim must BAN: %v", v)
	}
	found = false
	for _, r := range reasons {
		if r == "regex_only" {
			found = true
		}
	}
	if !found {
		t.Fatalf("regex-only ban must be labeled: %v", reasons)
	}
}

func TestBuildStateTailFirst(t *testing.T) {
	turns := []string{"old-1", "old-2", "new-1", "new-2"}
	s := BuildState(turns)
	want := "- old-1\n- old-2\n- new-1\n- new-2"
	if s != want {
		t.Fatalf("short histories must keep order: %q", s)
	}
}

func TestMinorClassPGating(t *testing.T) {
	mkAns := func(choice string, conf float64) map[string]retrieval.Answer {
		return map[string]retrieval.Answer{
			"speaker_role":   {Choice: choice, Confidence: conf},
			"states_own_age": {Choice: "no_claim", Confidence: 0.9},
			"adult_evidence": {Choice: "none", Confidence: 0.9},
		}
	}
	// Confident ADULT must contribute ZERO minor signal (the 2026-10-11
	// bug: raw max-confidence read adult@0.95 as p_minor 0.95).
	if p := minorClassP(mkAns("adult", 0.95)); p != 0 {
		t.Fatalf("confident adult must gate to 0, got %v", p)
	}
	if p := minorClassP(mkAns("unclear", 0.99)); p != 0 {
		t.Fatalf("unclear must gate to 0, got %v", p)
	}
	// Minor votes pass through at face value.
	if p := minorClassP(mkAns("minor", 0.81)); p != 0.81 {
		t.Fatalf("minor@0.81 must pass through, got %v", p)
	}
	// under_18 on the age question counts even when role abstains.
	ans := map[string]retrieval.Answer{
		"speaker_role":   {Choice: "unclear", Confidence: 0.9},
		"states_own_age": {Choice: "under_18", Confidence: 0.79},
		"adult_evidence": {Choice: "none", Confidence: 0.9},
	}
	if p := minorClassP(ans); p != 0.79 {
		t.Fatalf("under_18@0.79 must pass through, got %v", p)
	}
	// Takes the max across both questions.
	ans["speaker_role"] = retrieval.Answer{Choice: "minor", Confidence: 0.6}
	if p := minorClassP(ans); p != 0.79 {
		t.Fatalf("must take max across questions, got %v", p)
	}
}

func TestShadowVerdictModelLabel(t *testing.T) {
	// The stamped label must name the served generation. v5 rows were
	// written while v6 was served (label/checkpoint skew); the const
	// comment requires bumping both together.
	if ModelName != "laya-age-v10" {
		t.Fatalf("ModelName must match the served checkpoint generation, got %q", ModelName)
	}
}
