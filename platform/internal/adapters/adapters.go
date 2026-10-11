// Package adapters defines the ports the platform depends on and the mock
// implementations used during development.
//
// The domain and service packages import only these interfaces, never a
// vendor SDK, so swapping mock -> real is a config change (WS4 adapters).
package adapters

import "context"

// GeoTier is the ad-value market tier a user belongs to (WS4 §3.3).
type GeoTier struct {
	Tier       string // A | B | C
	Country    string
	Multiplier float64 // scales coin payout per ad view
}

// GeoPort resolves a caller's market tier.
type GeoPort interface {
	// Tier resolves the tier for a caller. ipHint may be empty.
	Tier(ctx context.Context, ipHint string) (GeoTier, error)
}

// AdVerification is the server-side check of a rewarded view (WS4 §3).
type AdVerification struct {
	Valid   bool
	Network string
	Reason  string
}

// AdPort verifies rewarded-ad callbacks and issues reward tokens.
type AdPort interface {
	// Verify validates a callback for userID and returns the payout.
	Verify(ctx context.Context, userID, callbackToken string) (AdVerification, int64, error)
	// IssueToken mints a rewarded-view token for the client to complete.
	IssueToken(ctx context.Context, userID string) (string, error)
}

// PaymentPort abstracts subscription billing (WS7).
type PaymentPort interface {
	// CreateSubscription starts a subscription for a tier.
	CreateSubscription(ctx context.Context, userID string, tier string) (string, error)
	// CancelSubscription ends a subscription, returning the provider id.
	CancelSubscription(ctx context.Context, userID, subID string) error
	// PurchaseCoins takes payment for a named coin pack and returns the
	// transaction id.
	//
	// This is how the economy is funded. Earning coins by watching ads needs a
	// rewarded-video network with a completion callback and server-side
	// verification; a display network cannot supply either, and rewarding views
	// of a display ad violates the network's incentivised-traffic policy. So
	// coins are bought rather than watched for, which also removes the whole
	// anti-spoofing surface that ad-to-earn requires.
	PurchaseCoins(ctx context.Context, userID, pack string) (string, error)
}

// ChatMessage is one message passed to a model backend.
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Sampling is a full set of generation parameters.
//
// It exists because a model-agnostic request carrying only temperature and top_p
// cannot express what roleplay needs: a repetition penalty to stop a small model
// looping, top_k/min_p to keep the long tail out of the sample, and a real output
// cap so a runaway generation cannot hold a request open. Every field is
// optional; an unset value means "leave the backend's default alone", which is
// what lets one request shape serve backends with different parameter names.
type Sampling struct {
	MaxTokens        int
	Temperature      float64
	TopP             float64
	TopK             int
	MinP             float64
	TypicalP         float64
	RepeatPenalty    float64
	RepeatLastN      int
	PresencePenalty  float64
	FrequencyPenalty float64
	// NumCtx overrides the backend's context window for this request. Zero means
	// use whatever the model was created with.
	NumCtx int
	Stop   []string
	Seed   int
}

// CompletionRequest is a model-agnostic generation request (WS1 router).
type CompletionRequest struct {
	Model    string
	Messages []ChatMessage
	// Sampling carries the generation parameters. When it is the zero value the
	// backend defaults apply, which keeps existing call sites unchanged.
	Sampling Sampling
	// KeepAlive asks the backend to hold the model resident for this long after
	// the request. This is what preserves a prefix cache: a backend that
	// unloads the weights between turns discards the cached static prefix with
	// them, so every turn pays full prefill again.
	KeepAlive string
	Stream    bool
}

// WithDefaults fills unset sampling fields from the backend's own defaults,
// which are the ones the model was created or tuned with.
func (s Sampling) WithDefaults() Sampling {
	if s.Temperature <= 0 {
		s.Temperature = 0.9
	}
	if s.TopP <= 0 {
		s.TopP = 0.95
	}
	if s.TopK <= 0 {
		s.TopK = 40
	}
	if s.MinP <= 0 {
		s.MinP = 0.05
	}
	if s.RepeatPenalty <= 0 {
		s.RepeatPenalty = 1.05
	}
	if s.RepeatLastN <= 0 {
		s.RepeatLastN = 64
	}
	if s.MaxTokens <= 0 {
		s.MaxTokens = 512
	}
	return s
}

// TokenUsage reports consumption for cost accounting.
type TokenUsage struct {
	InputTokens  int
	OutputTokens int
}

// CompletionResult is a non-streaming completion.
type CompletionResult struct {
	Content string
	Usage   TokenUsage
}

// StreamChunk is one streamed delta.
type StreamChunk struct {
	Delta string
	Done  bool
}

// ModelPort is the inference backend (WS1). Implementations include Ollama
// locally and a future vLLM/SGLang cluster.
// Pinger is implemented by adapters that can validate credentials
// cheaply. BYOK key storage uses it to reject wrong keys at PUT time.
type Pinger interface {
	Ping(ctx context.Context) error
}

type ModelPort interface {
	// Complete performs a blocking completion.
	Complete(ctx context.Context, req CompletionRequest) (*CompletionResult, error)
	// Stream emits deltas on the returned channel until Done.
	Stream(ctx context.Context, req CompletionRequest) (<-chan StreamChunk, <-chan error)
	// Models lists available model ids.
	Models(ctx context.Context) ([]string, error)
}
