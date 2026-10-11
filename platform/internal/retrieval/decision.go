// Decision client for the Laya /v1/systemone sidecar.
//
// Shadow mode only: the memory worker asks Laya which canonical slot a
// predicate belongs to AFTER relations.py has already decided, and logs
// both answers. Nothing in the request path depends on this client; every
// method fails open (returns an error the caller logs and ignores).
//
// Request shape follows llama.cpp's server-decision.cpp: a state plus a
// map of questions, each a choice over criteria keys with descriptions.
// The response envelope is decoded tolerantly (both {"answers":{...}}
// and a bare question map) because the route's envelope is versioned
// with the master pin, not with this repo.
package retrieval

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// DecisionClassifier asks a /v1/systemone endpoint choice questions.
type DecisionClassifier struct {
	hc   *http.Client
	base string
}

// NewDecisionClassifier builds a client. An empty base disables it:
// Classify returns an error immediately and callers skip shadow logging.
func NewDecisionClassifier(base string, timeout time.Duration) *DecisionClassifier {
	return &DecisionClassifier{
		hc:   &http.Client{Timeout: timeout},
		base: strings.TrimRight(base, "/"),
	}
}

// Enabled reports whether shadow queries will be attempted.
func (d *DecisionClassifier) Enabled() bool { return d != nil && d.base != "" }

// Choice asks one choice question and returns the winning key, its
// probability map, and the calibrated confidence. Criteria maps option
// key -> human description (used by the model, not just a label).
func (d *DecisionClassifier) Choice(ctx context.Context, state, instructions string, criteria map[string]string) (string, map[string]float64, float64, error) {
	ans, err := d.Ask(ctx, state, map[string]Question{
		"q": {Instructions: instructions, Criteria: criteria},
	})
	if err != nil {
		return "", nil, 0, err
	}
	a, ok := ans["q"]
	if !ok {
		return "", nil, 0, fmt.Errorf("retrieval: decision: no answer for q")
	}
	return a.Choice, a.Probabilities, a.Confidence, nil
}

// Question is one choice question in a multi-question request.
type Question struct {
	Instructions string
	Criteria     map[string]string
}

// Answer is one parsed choice answer. Confidence is max(p) computed
// client-side: the llama.cpp sidecar returns choice/probabilities/
// confidence(entropy) only, so answer_confidence does not exist
// server-side (verified live). Gate on Confidence here, never on any
// entropy field the server may add.
type Answer struct {
	Choice        string
	Probabilities map[string]float64
	// Confidence is max(probabilities): the calibrated probability of
	// the reported answer (upstream's answer_confidence semantics).
	Confidence float64
}

// Ask posts one state with N choice questions and returns answers keyed
// by question id. One forward pass server-side; fail-open like Choice.
func (d *DecisionClassifier) Ask(ctx context.Context, state string, questions map[string]Question) (map[string]Answer, error) {
	if !d.Enabled() {
		return nil, fmt.Errorf("retrieval: decision sidecar not configured")
	}
	if len(questions) == 0 {
		return nil, fmt.Errorf("retrieval: decision needs questions")
	}
	qs := make(map[string]any, len(questions))
	for id, q := range questions {
		if len(q.Criteria) == 0 {
			return nil, fmt.Errorf("retrieval: decision question %q needs criteria", id)
		}
		qs[id] = map[string]any{
			"instructions": q.Instructions,
			"type":         "choice",
			"criteria":     q.Criteria,
		}
	}
	body, err := json.Marshal(map[string]any{"state": state, "questions": qs})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.base+"/v1/systemone", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("retrieval: decision: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("retrieval: decision: status %d: %s",
			resp.StatusCode, clip(string(raw), 200))
	}
	return parseAnswers(raw)
}

type decisionAnswer struct {
	Type          string             `json:"type"`
	Choice        string             `json:"choice"`
	Probabilities map[string]float64 `json:"probabilities"`
	Confidence    float64            `json:"confidence"`
}

// parseAnswers decodes envelope ({"answers":{...}}) or bare-map forms
// into per-question Answers. Confidence is recomputed as max(p): the
// server's entropy-based confidence is NOT a gate signal.
func parseAnswers(raw []byte) (map[string]Answer, error) {
	var env struct {
		Answers map[string]decisionAnswer `json:"answers"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("retrieval: decision decode: %w", err)
	}
	ans := env.Answers
	if len(ans) == 0 {
		var bare map[string]decisionAnswer
		if err := json.Unmarshal(raw, &bare); err != nil {
			return nil, fmt.Errorf("retrieval: decision decode: %w", err)
		}
		ans = bare
	}
	out := make(map[string]Answer, len(ans))
	for id, a := range ans {
		if a.Type != "" && a.Type != "choice" {
			return nil, fmt.Errorf("retrieval: decision: unexpected answer type %q", a.Type)
		}
		maxp := 0.0
		for _, p := range a.Probabilities {
			if p > maxp {
				maxp = p
			}
		}
		out[id] = Answer{Choice: a.Choice, Probabilities: a.Probabilities, Confidence: maxp}
	}
	return out, nil
}

func parseChoiceAnswer(raw []byte) (string, map[string]float64, float64, error) {
	ans, err := parseAnswers(raw)
	if err != nil {
		return "", nil, 0, err
	}
	a, ok := ans["q"]
	if !ok {
		return "", nil, 0, fmt.Errorf("retrieval: decision: no answer for q")
	}
	return a.Choice, a.Probabilities, a.Confidence, nil
}
