// Age-classifier client for the shadow laya-age service (:8095).
//
// Mirrors DecisionClassifier's shape but targets the Python
// laya.load service, which returns answer_confidence directly.
// Fail-open everywhere: the shadow classifier must never take down
// the profiler, let alone a chat turn.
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

// AgeClassifier asks the fixed question set of the shadow service.
type AgeClassifier struct {
	hc   *http.Client
	base string
}

// NewAgeClassifier builds a client; empty base disables it.
func NewAgeClassifier(base string, timeout time.Duration) *AgeClassifier {
	return &AgeClassifier{
		hc:   &http.Client{Timeout: timeout},
		base: strings.TrimRight(base, "/"),
	}
}

// Enabled reports whether shadow calls will be attempted.
func (a *AgeClassifier) Enabled() bool { return a != nil && a.base != "" }

type agePredictRequest struct {
	State     string            `json:"state"`
	Questions map[string]any    `json:"questions"`
}

// Predict posts the state + questions and returns per-question
// answers keyed by id, with Confidence = answer_confidence when the
// service provides it (it does), falling back to max(p).
func (a *AgeClassifier) Predict(ctx context.Context, state string, questions map[string]any) (map[string]Answer, error) {
	if !a.Enabled() {
		return nil, fmt.Errorf("retrieval: age classifier not configured")
	}
	body, err := json.Marshal(agePredictRequest{State: state, Questions: questions})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		a.base+"/predict", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("retrieval: age predict: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("retrieval: age predict: status %d: %s",
			resp.StatusCode, clip(string(raw), 200))
	}
	return parseAgeAnswers(raw)
}

func parseAgeAnswers(raw []byte) (map[string]Answer, error) {
	var env struct {
		Answers map[string]struct {
			Choice        string             `json:"choice"`
			Probabilities map[string]float64 `json:"probabilities"`
			Confidence    float64            `json:"confidence"`
			AnswerConf    *float64           `json:"answer_confidence"`
		} `json:"answers"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("retrieval: age decode: %w", err)
	}
	out := make(map[string]Answer, len(env.Answers))
	for id, a := range env.Answers {
		conf := a.AnswerConf
		if conf == nil {
			maxp := 0.0
			for _, p := range a.Probabilities {
				if p > maxp {
					maxp = p
				}
			}
			conf = &maxp
		}
		out[id] = Answer{Choice: a.Choice, Probabilities: a.Probabilities, Confidence: *conf}
	}
	return out, nil
}
