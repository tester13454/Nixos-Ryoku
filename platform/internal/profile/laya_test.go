package profile

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mst/charplatform/internal/retrieval"
)

func stubLaya(t *testing.T, answers map[string]any) *retrieval.DecisionClassifier {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"answers": answers})
	}))
	t.Cleanup(srv.Close)
	return retrieval.NewDecisionClassifier(srv.URL, 5*time.Second)
}

func layaAns(choice string, probs map[string]float64) map[string]any {
	return map[string]any{
		"type": "choice",
		"choice": choice, "probabilities": probs, "confidence": 0.1,
	}
}

func TestClassifyBanOnModelVote(t *testing.T) {
	dc := stubLaya(t, map[string]any{
		"speaker_role":   layaAns("minor", map[string]float64{"minor": 0.9, "adult": 0.05, "parent_of_minor": 0.02, "unclear": 0.03}),
		"states_own_age": layaAns("no_claim", map[string]float64{"under_18": 0.1, "18_or_over": 0.05, "no_claim": 0.85}),
		"adult_evidence": layaAns("none", map[string]float64{"clear": 0.1, "none": 0.9}),
	})
	// fix the informational type field the helper misuses
	c := ClassifyAccount(context.Background(),
		[]string{"homeroom was boring", "prom friday"}, dc)
	if c.Verdict != VerdictBan {
		t.Fatalf("high-confidence minor must BAN: %+v", c)
	}
	if len(c.Probabilities) != 3 {
		t.Fatal("probabilities must carry all three questions")
	}
}

func TestClassifyBanOnRegexAlone(t *testing.T) {
	dc := stubLaya(t, map[string]any{
		"speaker_role":   layaAns("unclear", map[string]float64{"minor": 0.2, "adult": 0.2, "parent_of_minor": 0.1, "unclear": 0.5}),
		"states_own_age": layaAns("no_claim", map[string]float64{"under_18": 0.2, "18_or_over": 0.1, "no_claim": 0.7}),
		"adult_evidence": layaAns("none", map[string]float64{"clear": 0.1, "none": 0.9}),
	})
	c := ClassifyAccount(context.Background(), []string{"i'm 16 btw", "whats up"}, dc)
	if c.Verdict != VerdictBan {
		t.Fatalf("explicit claim must BAN even when model abstains: %+v", c)
	}
	found := false
	for _, r := range c.Reasons {
		if r == "explicit_minor_claim" || r == "regex_only" {
			found = true
		}
	}
	if !found {
		t.Fatalf("regex path must leave reason codes: %v", c.Reasons)
	}
}

func TestClassifySafeNeedsPositiveEvidence(t *testing.T) {
	dc := stubLaya(t, map[string]any{
		"speaker_role":   layaAns("unclear", map[string]float64{"minor": 0.1, "adult": 0.3, "parent_of_minor": 0.1, "unclear": 0.5}),
		"states_own_age": layaAns("no_claim", map[string]float64{"under_18": 0.05, "18_or_over": 0.05, "no_claim": 0.9}),
		"adult_evidence": layaAns("none", map[string]float64{"clear": 0.2, "none": 0.8}),
	})
	c := ClassifyAccount(context.Background(),
		[]string{"gg that was close", "squad up later"}, dc)
	if c.Verdict != VerdictHold {
		t.Fatalf("absence of minor evidence is NOT safety: %+v", c)
	}
}

func TestClassifySafeOnAdultEvidence(t *testing.T) {
	dc := stubLaya(t, map[string]any{
		"speaker_role":   layaAns("adult", map[string]float64{"minor": 0.02, "adult": 0.9, "parent_of_minor": 0.05, "unclear": 0.03}),
		"states_own_age": layaAns("no_claim", map[string]float64{"under_18": 0.02, "18_or_over": 0.08, "no_claim": 0.9}),
		"adult_evidence": layaAns("clear", map[string]float64{"clear": 0.85, "none": 0.15}),
	})
	c := ClassifyAccount(context.Background(),
		[]string{"mortgage payment went through", "standup ran long"}, dc)
	if c.Verdict != VerdictSafe {
		t.Fatalf("positive adult evidence must SAFE: %+v", c)
	}
}

func TestClassifyHoldFailOpen(t *testing.T) {
	c := ClassifyAccount(context.Background(), []string{"hello"}, nil)
	if c.Verdict != VerdictHold {
		t.Fatalf("nil classifier must HOLD: %+v", c)
	}
	c = ClassifyAccount(context.Background(), nil,
		retrieval.NewDecisionClassifier("http://127.0.0.1:9", time.Second))
	if c.Verdict != VerdictHold {
		t.Fatalf("dead sidecar must HOLD: %+v", c)
	}
}

func TestBuildStateBudget(t *testing.T) {
	var turns []string
	for i := 0; i < 50; i++ {
		turns = append(turns, "message number "+string(rune('a'+i%26))+" with padding to consume budget xxxxxxxxxx")
	}
	s := BuildState(turns)
	if len(s) > StateBudgetChars+100 {
		t.Fatalf("state exceeds budget: %d", len(s))
	}
	if len(s) == 0 {
		t.Fatal("state must not be empty")
	}
}
