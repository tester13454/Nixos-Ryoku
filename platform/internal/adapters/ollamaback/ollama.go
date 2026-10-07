// Package ollamaback streams completions from an Ollama server, which is how
// the platform self-hosts inference on the existing GPU (WS1, local variant).
package ollamaback

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/mst/charplatform/internal/adapters"
)

// Ollama talks to a local Ollama instance.
type Ollama struct {
	base string
	// keepAlive is the default residency window, e.g. "10m". Empty leaves the
	// backend's own default in place.
	keepAlive string
	hc        *http.Client
}

func New(base string, keepAlive string) *Ollama {
	return &Ollama{
		base:      strings.TrimRight(base, "/"),
		keepAlive: keepAlive,
		hc:        &http.Client{Timeout: 10 * time.Minute}, // long generations
	}
}

type ollamaChatRequest struct {
	Model string `json:"model"`
	// KeepAlive holds the weights resident after the response. Ollama evicts a
	// model after a short idle window by default, and eviction throws away the
	// cached prefix: the static card and system prompt get re-prefilled on the
	// next turn, which is the cost WS3 is trying to avoid.
	KeepAlive string          `json:"keep_alive,omitempty"`
	Messages  []ollamaMessage `json:"messages"`
	Stream    bool            `json:"stream"`
	Options   map[string]any  `json:"options,omitempty"`
}

type ollamaMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type ollamaChunk struct {
	Message         ollamaMessage `json:"message"`
	Done            bool          `json:"done"`
	PromptEvalCount int           `json:"prompt_eval_count"`
	EvalCount       int           `json:"eval_count"`
	Error           string        `json:"error,omitempty"`
}

func (o *Ollama) toMessages(msgs []adapters.ChatMessage) []ollamaMessage {
	out := make([]ollamaMessage, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, ollamaMessage{Role: m.Role, Content: m.Content})
	}
	return out
}

func (o *Ollama) options(req adapters.CompletionRequest) map[string]any {
	sp := req.Sampling.WithDefaults()
	opts := map[string]any{
		"num_predict": sp.MaxTokens,
		"temperature": sp.Temperature,
		"top_p":       sp.TopP,
		"top_k":       sp.TopK,
		"min_p":       sp.MinP,
		// Repetition penalty is what stops a small model re-phrasing the same
		// sentence until it loops; without it a roleplay turn drifts into verse.
		"repeat_penalty":    sp.RepeatPenalty,
		"repeat_last_n":     sp.RepeatLastN,
		"presence_penalty":  sp.PresencePenalty,
		"frequency_penalty": sp.FrequencyPenalty,
	}
	if sp.TypicalP > 0 {
		opts["typical_p"] = sp.TypicalP
	}
	if sp.NumCtx > 0 {
		opts["num_ctx"] = sp.NumCtx
	}
	if sp.Seed != 0 {
		opts["seed"] = sp.Seed
	}
	if len(sp.Stop) > 0 {
		opts["stop"] = sp.Stop
	}
	return opts
}

// Complete implements adapters.ModelPort.
func (o *Ollama) Complete(ctx context.Context, req adapters.CompletionRequest) (*adapters.CompletionResult, error) {
	body, err := json.Marshal(ollamaChatRequest{
		Model: req.Model, Messages: o.toMessages(req.Messages),
		Stream: false, KeepAlive: o.keepAlive, Options: o.options(req),
	})
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, o.base+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := o.hc.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("ollama complete: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("ollama status %d: %s", resp.StatusCode, truncate(string(b), 300))
	}
	var chunk ollamaChunk
	if err := json.NewDecoder(resp.Body).Decode(&chunk); err != nil {
		return nil, fmt.Errorf("ollama decode: %w", err)
	}
	if chunk.Error != "" {
		return nil, fmt.Errorf("ollama: %s", chunk.Error)
	}
	return &adapters.CompletionResult{
		Content: chunk.Message.Content,
		Usage: adapters.TokenUsage{
			InputTokens:  chunk.PromptEvalCount,
			OutputTokens: chunk.EvalCount,
		},
	}, nil
}

// Stream implements adapters.ModelPort, translating Ollama's NDJSON into
// deltas the API can re-frame as SSE.
func (o *Ollama) Stream(ctx context.Context, req adapters.CompletionRequest) (<-chan adapters.StreamChunk, <-chan error) {
	out := make(chan adapters.StreamChunk)
	errs := make(chan error, 1)

	go func() {
		defer close(out)
		defer close(errs)

		body, err := json.Marshal(ollamaChatRequest{
			Model: req.Model, Messages: o.toMessages(req.Messages),
			Stream: true, KeepAlive: o.keepAlive, Options: o.options(req),
		})
		if err != nil {
			errs <- err
			return
		}
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, o.base+"/api/chat", bytes.NewReader(body))
		if err != nil {
			errs <- err
			return
		}
		httpReq.Header.Set("Content-Type", "application/json")
		resp, err := o.hc.Do(httpReq)
		if err != nil {
			errs <- fmt.Errorf("ollama stream: %w", err)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(resp.Body)
			errs <- fmt.Errorf("ollama status %d: %s", resp.StatusCode, truncate(string(b), 300))
			return
		}

		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var chunk ollamaChunk
			if err := json.Unmarshal([]byte(line), &chunk); err != nil {
				continue // skip malformed line rather than killing the stream
			}
			if chunk.Error != "" {
				errs <- fmt.Errorf("ollama: %s", chunk.Error)
				return
			}
			if chunk.Message.Content != "" {
				select {
				case <-ctx.Done():
					return
				case out <- adapters.StreamChunk{Delta: chunk.Message.Content}:
				}
			}
			if chunk.Done {
				select {
				case out <- adapters.StreamChunk{Done: true}:
				case <-ctx.Done():
				}
				return
			}
		}
		if err := sc.Err(); err != nil {
			errs <- err
		}
	}()

	return out, errs
}

// Models implements adapters.ModelPort.
func (o *Ollama) Models(ctx context.Context) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.base+"/api/tags", nil)
	if err != nil {
		return nil, err
	}
	resp, err := o.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ollama models: %w", err)
	}
	defer resp.Body.Close()
	var payload struct {
		Models []struct {
			Name    string `json:"name"`
			Details struct {
				Family string `json:"family"`
			} `json:"details"`
		} `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("ollama models decode: %w", err)
	}
	out := make([]string, 0, len(payload.Models))
	for _, m := range payload.Models {
		// Surface the bare name; Ollama appends ":latest".
		out = append(out, strings.TrimSuffix(m.Name, ":latest"))
	}
	return out, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
