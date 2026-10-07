// Package mock provides deterministic in-memory adapters for local
// development and tests. Every external vendor call is behind one of these.
package mock

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/mst/charplatform/internal/adapters"
)

// --- Geo -----------------------------------------------------------------

// Geo assigns a market tier from an explicit hint, defaulting to B.
type Geo struct {
	mu sync.Mutex
	// byCountry lets tests pin a tier per country.
	byCountry map[string]string
}

func NewGeo() *Geo { return &Geo{byCountry: map[string]string{}} }

// SetCountryTier pins a country to a tier (test hook).
func (g *Geo) SetCountryTier(country, tier string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.byCountry[strings.ToUpper(country)] = tier
}

func tierFor(country string) (string, float64) {
	switch strings.ToUpper(country) {
	case "US", "CA", "GB", "UK", "AU", "DE", "FR", "NL", "SE", "IE":
		return "A", 1.0 // high eCPM: full payout
	case "IN", "BR", "MX", "ID", "PH", "VN", "NG", "PK":
		return "C", 0.3 // low eCPM: reduced payout
	default:
		return "B", 0.6
	}
}

// Tier implements adapters.GeoPort.
func (g *Geo) Tier(_ context.Context, ipHint string) (adapters.GeoTier, error) {
	country := strings.ToUpper(strings.TrimSpace(ipHint))
	g.mu.Lock()
	if t, ok := g.byCountry[country]; ok {
		g.mu.Unlock()
		m := 1.0
		if t == "C" {
			m = 0.3
		} else if t == "B" {
			m = 0.6
		}
		return adapters.GeoTier{Tier: t, Country: country, Multiplier: m}, nil
	}
	g.mu.Unlock()
	// Unknown country must NOT default to the highest-paying tier: that
	// would pay out full eCPM for traffic we cannot price. Fall through to
	// tier B (mid) instead.
	t, m := tierFor(country)
	return adapters.GeoTier{Tier: t, Country: country, Multiplier: m}, nil
}

// --- Ads -----------------------------------------------------------------

// Ads issues and verifies rewarded views. Verification requires the token to
// have been issued by IssueToken, mirroring the server-side check in WS4 §3.
type Ads struct {
	mu     sync.Mutex
	issued map[string]string // token -> userID
	base   int64
}

func NewAds(baseCoins int64) *Ads {
	return &Ads{issued: map[string]string{}, base: baseCoins}
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// IssueToken implements adapters.AdPort.
func (a *Ads) IssueToken(_ context.Context, userID string) (string, error) {
	tok := "mock_ad_" + randHex(8)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.issued[tok] = userID
	return tok, nil
}

// Verify implements adapters.AdPort.
func (a *Ads) Verify(_ context.Context, userID, callbackToken string) (adapters.AdVerification, int64, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	owner, ok := a.issued[callbackToken]
	if !ok {
		return adapters.AdVerification{Valid: false, Network: "mock", Reason: "unknown token"}, 0, nil
	}
	if owner != userID {
		return adapters.AdVerification{Valid: false, Network: "mock", Reason: "token belongs to another user"}, 0, nil
	}
	// Single-use: burn the token so replays cannot farm coins.
	delete(a.issued, callbackToken)
	return adapters.AdVerification{Valid: true, Network: "mock"}, a.base, nil
}

// Base exposes the configured payout for tests.
func (a *Ads) Base() int64 { return a.base }

// --- Payments ------------------------------------------------------------

// Payments simulates subscription and coin-purchase lifecycle.
type Payments struct {
	mu        sync.Mutex
	subs      map[string]string // subID -> userID
	purchases map[string]string // txnID -> userID
}

func NewPayments() *Payments {
	return &Payments{subs: map[string]string{}, purchases: map[string]string{}}
}

// CreateSubscription implements adapters.PaymentPort.
func (p *Payments) CreateSubscription(_ context.Context, userID, tier string) (string, error) {
	id := "mock_sub_" + randHex(6)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.subs[id] = userID
	_ = tier
	return id, nil
}

// PurchaseCoins implements adapters.PaymentPort.
func (p *Payments) PurchaseCoins(_ context.Context, userID, pack string) (string, error) {
	id := "mock_buy_" + pack + "_" + randHex(6)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.purchases[id] = userID
	return id, nil
}

// CancelSubscription implements adapters.PaymentPort.
func (p *Payments) CancelSubscription(_ context.Context, _, subID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.subs, subID)
	return nil
}

// --- Model ---------------------------------------------------------------

// Model echoes a deterministic reply so the whole request path can be
// exercised without any GPU.
type Model struct{}

func NewModel() *Model { return &Model{} }

func (m *Model) Complete(_ context.Context, req adapters.CompletionRequest) (*adapters.CompletionResult, error) {
	return &adapters.CompletionResult{
		Content: fmt.Sprintf("[mock:%s] %s", req.Model, spokenText(lastUser(req.Messages))),
		Usage:   adapters.TokenUsage{InputTokens: approxTokens(req.Messages), OutputTokens: 8},
	}, nil
}

func (m *Model) Stream(ctx context.Context, req adapters.CompletionRequest) (<-chan adapters.StreamChunk, <-chan error) {
	out := make(chan adapters.StreamChunk)
	errs := make(chan error, 1)
	go func() {
		defer close(out)
		defer close(errs)
		text := fmt.Sprintf("[mock:%s] %s", req.Model, spokenText(lastUser(req.Messages)))
		for _, word := range strings.Fields(text) {
			select {
			case <-ctx.Done():
				return
			case out <- adapters.StreamChunk{Delta: word + " "}:
			}
		}
		out <- adapters.StreamChunk{Done: true}
	}()
	return out, errs
}

func (m *Model) Models(_ context.Context) ([]string, error) {
	return []string{"mock-1", "mock-2"}, nil
}

// reminderPattern matches the closing style reminder that prompt packing folds
// into the last user turn for template families that reject a trailing system
// message.
//
// The mock echoes the last user turn verbatim, which is what makes it useful for
// asserting what reached the model -- and which also means it would echo the
// reminder back as if the reader had said it. A real model treats a parenthesised
// aside as an instruction rather than dialogue; the mock should model that, or
// every transcript assertion would carry an instruction nobody wrote.
var reminderPattern = regexp.MustCompile(`\s*\(Remember:[^)]*\)\s*$`)

// spokenText strips instruction asides from an echoed user turn.
func spokenText(content string) string {
	return strings.TrimSpace(reminderPattern.ReplaceAllString(content, ""))
}

// lastUser returns the final user turn, capped only high enough to bound memory.
//
// It used to truncate to 120 characters, which made this double blind to the two
// things the prompt tests now assert on: a macro that failed to resolve and the
// style reminder appended to the turn. A canary that cannot see the prompt cannot
// report on it.
func lastUser(msgs []adapters.ChatMessage) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			return truncate(msgs[i].Content, 4000)
		}
	}
	return "(no user message)"
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func approxTokens(msgs []adapters.ChatMessage) int {
	total := 0
	for _, m := range msgs {
		total += len(m.Content) / 4
	}
	return total
}
