// Age-vision client for the assurance sidecar (:8096).
//
// The sidecar runs YuNet detection + MiniFASNet anti-spoof + MiVOLO age
// estimation over appeal-supplied frames and returns a triage verdict:
// adult | minor | review | spoof. Fail-closed on transport (an error is
// an error), but callers treat errors as "route human", never as deny:
// an unreachable sidecar must not decide appeals.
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

// AgeVision is the :8096 sidecar client. Empty base disables it.
type AgeVision struct {
	hc   *http.Client
	base string
}

// NewAgeVision builds a client; empty base disables it.
func NewAgeVision(base string, timeout time.Duration) *AgeVision {
	return &AgeVision{
		hc:   &http.Client{Timeout: timeout},
		base: strings.TrimRight(base, "/"),
	}
}

// Enabled reports whether sidecar calls will be attempted.
func (a *AgeVision) Enabled() bool { return a != nil && a.base != "" }

// VisionVerdict is one /verify answer. Frames are never stored: they
// travel in the request body and die with it.
type VisionVerdict struct {
	Decision string   `json:"decision"`
	Age      *float64 `json:"age,omitempty"`
	Gender   string   `json:"gender,omitempty"`
	LiveProb float64  `json:"live_prob"`
	Reasons  []string `json:"reasons"`
}

// Verify posts base64 frames and returns the triage verdict.
func (a *AgeVision) Verify(ctx context.Context, frames []string) (*VisionVerdict, error) {
	if !a.Enabled() {
		return nil, fmt.Errorf("retrieval: age vision not configured")
	}
	body, err := json.Marshal(map[string]any{"frames_b64": frames})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		a.base+"/verify", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("retrieval: age verify: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("retrieval: age verify: status %d: %s",
			resp.StatusCode, clip(string(raw), 200))
	}
	var v VisionVerdict
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("retrieval: age verify decode: %w", err)
	}
	switch v.Decision {
	case "adult", "minor", "review", "spoof":
		return &v, nil
	default:
		return nil, fmt.Errorf("retrieval: age verify: unknown decision %q", v.Decision)
	}
}
