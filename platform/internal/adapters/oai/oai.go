package oai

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

// OpenAI-compatible chat completions.
//
// This is the adapter for a model that is not on this host: a GPU box running
// llama.cpp or vLLM, or a hosted uncensored roleplay provider. Everything that
// speaks POST /v1/chat/completions works unchanged, so pointing the deployment at
// a bigger model is a base URL and a model id rather than a code change.
//
// Two details are specific to roleplay and are the reason this is not just the
// Ollama adapter with different JSON:
//
//   - Sampler names differ per backend family. llama.cpp and vLLM take
//     `repeat_penalty` and `min_p`; OpenAI's own API has neither and expresses
//     repetition with `presence_penalty`/`frequency_penalty`. Both spellings are
//     sent where the backend ignores unknown fields, and the OpenAI-only pair is
//     filled from the repetition penalty so a hosted model still gets the
//     de-looping effect.
//   - Some OpenAI-shaped servers validate strictly and reject unknown body
//     fields. The body is therefore built per configuration rather than assuming
//     a permissive server.

// OpenAI is a chat-completions backend.
type OpenAI struct {
	base string
	key  string
	hc   *http.Client
	// extended sends the llama.cpp/vLLM sampler fields. Off for backends that
	// validate strictly, such as OpenAI itself.
	extended bool
	// providerModel overrides the model id sent upstream, for when this
	// deployment uses its own alias.
	providerModel string
}

// Options configures the backend.
type Options struct {
	BaseURL string
	// APIKey is sent as a bearer token when set. Local servers need none.
	APIKey string
	// ExtendedSampler allows the llama.cpp/vLLM-only sampling fields.
	ExtendedSampler bool
	// ModelOverride replaces the requested model name upstream, so an internal
	// alias can be backed by a provider's own model id.
	ModelOverride string
	// Timeout bounds one generation. A CPU-hosted 14B model is slow; a GPU one
	// is not, so this is configuration rather than a constant.
	Timeout time.Duration
}

// New builds an OpenAI-compatible backend.
func New(opts Options) *OpenAI {
	base := strings.TrimRight(opts.BaseURL, "/")
	// Callers reasonably pass either the root or the /v1 root.
	if strings.HasSuffix(base, "/v1") {
		base = strings.TrimSuffix(base, "/v1")
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	return &OpenAI{
		base:          base,
		key:           opts.APIKey,
		hc:            &http.Client{Timeout: timeout},
		extended:      opts.ExtendedSampler,
		providerModel: opts.ModelOverride,
	}
}

type chatRequest struct {
	Model    string        `json:"model"`
	Messages []chatMessage `json:"messages"`
	Stream   bool          `json:"stream"`
	// OpenAI's names. Both penalties are set from the repetition penalty so a
	// backend without `repeat_penalty` still resists looping.
	MaxTokens        int      `json:"max_tokens,omitempty"`
	Temperature      float64  `json:"temperature,omitempty"`
	TopP             float64  `json:"top_p,omitempty"`
	PresencePenalty  float64  `json:"presence_penalty,omitempty"`
	FrequencyPenalty float64  `json:"frequency_penalty,omitempty"`
	Stop             []string `json:"stop,omitempty"`
	Seed             int      `json:"seed,omitempty"`
	// llama.cpp / vLLM extensions, omitted unless the backend accepts them.
	TopK          int     `json:"top_k,omitempty"`
	MinP          float64 `json:"min_p,omitempty"`
	TypicalP      float64 `json:"typical_p,omitempty"`
	RepeatPenalty float64 `json:"repeat_penalty,omitempty"`
	RepeatLastN   int     `json:"repeat_last_n,omitempty"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error"`
}

func (o *OpenAI) body(req adapters.CompletionRequest, stream bool) chatRequest {
	sp := req.Sampling.WithDefaults()
	model := req.Model
	if o.providerModel != "" {
		model = o.providerModel
	}
	msgs := make([]chatMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		// Some servers reject an empty role rather than treating it as user.
		if role == "" {
			role = "user"
		}
		msgs = append(msgs, chatMessage{Role: role, Content: m.Content})
	}
	out := chatRequest{
		Model:     model,
		Messages:  msgs,
		Stream:    stream,
		MaxTokens: sp.MaxTokens,
		// These servers treat an omitted temperature as 1.0, so it is always sent.
		Temperature: sp.Temperature,
		TopP:        sp.TopP,
		Stop:        sp.Stop,
		Seed:        sp.Seed,
		// Presence penalty is the closest OpenAI equivalent of a repetition
		// penalty, and it is the one knob that reliably stops a hosted model from
		// re-phrasing the same sentence in a roleplay turn.
		PresencePenalty:  clampPenalty(sp.RepeatPenalty),
		FrequencyPenalty: clampPenalty(sp.FrequencyPenalty),
	}
	if sp.PresencePenalty > 0 {
		out.PresencePenalty = sp.PresencePenalty
	}
	if o.extended {
		out.TopK = sp.TopK
		out.MinP = sp.MinP
		out.TypicalP = sp.TypicalP
		out.RepeatPenalty = sp.RepeatPenalty
		out.RepeatLastN = sp.RepeatLastN
	}
	return out
}

// clampPenalty maps a repetition penalty onto the -2..2 scale the OpenAI
// penalties use. A repetition penalty of 1.05 is a mild push against loops, which
// on the OpenAI scale is about 0.1.
func clampPenalty(repeat float64) float64 {
	if repeat <= 1 {
		return 0
	}
	v := (repeat - 1) * 2
	if v > 2 {
		return 2
	}
	return v
}

func (o *OpenAI) newRequest(ctx context.Context, payload any, stream bool) (*http.Request, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.base+"/v1/chat/completions", bytes.NewReader(encoded))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if o.key != "" {
		req.Header.Set("Authorization", "Bearer "+o.key)
	}
	if stream {
		req.Header.Set("Accept", "text/event-stream")
	}
	return req, nil
}

// Complete implements adapters.ModelPort.
func (o *OpenAI) Complete(ctx context.Context, req adapters.CompletionRequest) (*adapters.CompletionResult, error) {
	httpReq, err := o.newRequest(ctx, o.body(req, false), false)
	if err != nil {
		return nil, err
	}
	resp, err := o.hc.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("openai-compatible complete: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("openai-compatible read: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("openai-compatible status %d: %s", resp.StatusCode, truncate(raw, 300))
	}
	var out chatResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("openai-compatible decode: %w", err)
	}
	if out.Error != nil && out.Error.Message != "" {
		return nil, fmt.Errorf("openai-compatible: %s", out.Error.Message)
	}
	if len(out.Choices) == 0 {
		return nil, fmt.Errorf("openai-compatible: no choices in response")
	}
	return &adapters.CompletionResult{
		Content: out.Choices[0].Message.Content,
		Usage: adapters.TokenUsage{
			InputTokens:  out.Usage.PromptTokens,
			OutputTokens: out.Usage.CompletionTokens,
		},
	}, nil
}

// Stream implements adapters.ModelPort, translating SSE into deltas.
func (o *OpenAI) Stream(ctx context.Context, req adapters.CompletionRequest) (<-chan adapters.StreamChunk, <-chan error) {
	out := make(chan adapters.StreamChunk)
	errs := make(chan error, 1)

	go func() {
		defer close(out)
		defer close(errs)

		httpReq, err := o.newRequest(ctx, o.body(req, true), true)
		if err != nil {
			errs <- err
			return
		}
		resp, err := o.hc.Do(httpReq)
		if err != nil {
			errs <- fmt.Errorf("openai-compatible stream: %w", err)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			raw, _ := io.ReadAll(resp.Body)
			errs <- fmt.Errorf("openai-compatible status %d: %s", resp.StatusCode, truncate(raw, 300))
			return
		}

		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || !strings.HasPrefix(line, "data:") {
				continue
			}
			payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if payload == "[DONE]" {
				break
			}
			var chunk chatResponse
			if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
				continue // partial frame; the next one usually completes it
			}
			if chunk.Error != nil && chunk.Error.Message != "" {
				errs <- fmt.Errorf("openai-compatible: %s", chunk.Error.Message)
				return
			}
			if len(chunk.Choices) == 0 {
				continue
			}
			if delta := chunk.Choices[0].Message.Content; delta != "" {
				select {
				case <-ctx.Done():
					return
				case out <- adapters.StreamChunk{Delta: delta}:
				}
			}
			if chunk.Choices[0].FinishReason != "" {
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
//
// A remote backend's model list is not trustworthy input for the allowlist -- the
// point of the allowlist is that it comes from configuration -- so this reports
// the configured alias rather than asking the provider what it happens to serve
// today. The allowlist decides what a caller may ask for.
func (o *OpenAI) Models(_ context.Context) ([]string, error) {
	if o.providerModel == "" {
		return nil, nil
	}
	return []string{o.providerModel}, nil
}

// Ping validates an endpoint+key pair cheaply: a HEAD/GET on /models.
// Used by the BYOK key PUT so a wrong key fails at storage time, not
// on the user's first paid turn.
func (o *OpenAI) Ping(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.base+"/v1/models", nil)
	if err != nil {
		return err
	}
	if o.key != "" {
		req.Header.Set("Authorization", "Bearer "+o.key)
	}
	resp, err := o.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("provider rejected the key (status %d)", resp.StatusCode)
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("provider answered status %d", resp.StatusCode)
	}
	return nil
}

func truncate(b []byte, n int) string {
	s := strings.TrimSpace(string(b))
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
