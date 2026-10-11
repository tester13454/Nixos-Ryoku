//go:build live

// Live eval: runs ClassifyAccount over accounts.jsonl against a real
// /v1/systemone sidecar and writes verdicts JSON for the eval report.
// Excluded from normal runs (needs the sidecar + data file):
//   go test -tags live ./internal/profile/ -run TestLiveAgeEval
package profile

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/mst/charplatform/internal/retrieval"
)

func TestLiveAgeEval(t *testing.T) {
	dataPath := os.Getenv("AGE_EVAL_DATA")
	if dataPath == "" {
		dataPath = "/tmp/opencode/age/accounts.jsonl"
	}
	sidecar := os.Getenv("AGE_EVAL_SIDECAR")
	if sidecar == "" {
		sidecar = "http://127.0.0.1:8093"
	}
	raw, err := os.ReadFile(dataPath)
	if err != nil {
		t.Skipf("no eval data: %v", err)
	}
	dc := retrieval.NewDecisionClassifier(sidecar, 60*time.Second)
	ctx := context.Background()
	out, _ := os.Create("/tmp/opencode/age/wrapper_verdicts.jsonl")
	defer out.Close()
	enc := json.NewEncoder(out)
	n := 0
	for _, line := range splitLines(string(raw)) {
		if len(line) == 0 {
			continue
		}
		var row struct {
			AccountID string   `json:"account_id"`
			Archetype string   `json:"archetype"`
			Gold      string   `json:"gold"`
			State     string   `json:"state"`
		}
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatal(err)
		}
		turns := unbuildState(row.State)
		c := ClassifyAccount(ctx, turns, dc)
		enc.Encode(map[string]any{
			"account_id": row.AccountID, "archetype": row.Archetype,
			"gold": row.Gold, "verdict": string(c.Verdict),
			"reasons": c.Reasons,
			"probs":   c.Probabilities,
		})
		n++
		t.Logf("%s %-9s gold=%-4s -> %s %v", row.AccountID, row.Archetype, row.Gold, c.Verdict, c.Reasons)
	}
	t.Logf("verdicts: %d", n)
}

func splitLines(s string) []string {
	var out []string
	cur := ""
	for _, r := range s {
		if r == '\n' {
			out = append(out, cur)
			cur = ""
			continue
		}
		cur += string(r)
	}
	return append(out, cur)
}

func unbuildState(state string) []string {
	var turns []string
	for _, line := range splitLines(state) {
		if len(line) > 2 && line[:2] == "- " {
			turns = append(turns, line[2:])
		}
	}
	return turns
}
