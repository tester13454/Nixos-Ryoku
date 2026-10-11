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
