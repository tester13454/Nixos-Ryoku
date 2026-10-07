package api

// Model allowlist.
//
// The completion route forwarded `metadata.model` straight to inference with
// no validation, while the coin gate classified "heavy" by exact string match
// against a list of aliases. That combination made the gate decorative: the
// aliases are created over base Ollama tags, so requesting the base tag
// (e.g. "HammerAI/mythomax-l2:latest" instead of "storyweaver") returned
// identical heavy inference for free.
//
// The fix is to resolve the request against the backend's own advertised model
// list, cached briefly, and fail closed on anything unrecognised.

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// modelAllowlist resolves requested models against what we configure, and only
// then confirms the backend can actually serve it.
//
// The authoritative set is `permitted`, which comes from configuration rather
// than from the backend's inventory. That distinction is the whole point: the
// aliases are created over base Ollama tags, so the backend advertises the base
// tags as well, and the coin gate classifies "heavy" by exact alias match.
// Allowing whatever the backend lists would let a caller name the base tag
// behind a paid alias and receive identical heavy inference for free.
type modelAllowlist struct {
	permitted map[string]string // normalised name -> canonical name
	available map[string]string // what the backend reports, cached
	fetch     func(ctx context.Context) ([]string, error)
	ttl       time.Duration

	mu       sync.Mutex
	loaded   time.Time
	now      func() time.Time
	inFlight chan struct{} // collapses concurrent refreshes
}

// newModelAllowlist builds the resolver from the configured names.
func newModelAllowlist(configured []string, fetch func(context.Context) ([]string, error),
	ttl time.Duration) *modelAllowlist {

	permitted := make(map[string]string, len(configured)*2)
	for _, n := range configured {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		permitted[normaliseModelName(n)] = n
		// Also index the tag-stripped form so ":latest" resolves either way.
		if idx := strings.LastIndex(n, ":"); idx > 0 {
			permitted[normaliseModelName(n[idx+1:])] = n
		}
	}
	return &modelAllowlist{
		permitted: permitted,
		fetch:     fetch,
		ttl:       ttl,
		now:       time.Now,
		inFlight:  make(chan struct{}, 1),
	}
}

// normaliseModelName folds the forms the same underlying model arrives in:
// "storyweaver" and "storyweaver:latest" are one model.
func normaliseModelName(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	if idx := strings.Index(n, ":"); idx > 0 {
		// Keep a ":latest" suffix off, but preserve a namespace like
		// "library/storyweaver" or "hammermythomax:latest".
		if n[idx:] == ":latest" {
			n = n[:idx]
		}
	}
	return n
}

// available returns the backend's advertised set, refreshing when stale. A
// refresh failure falls back to the last good set rather than blocking turns.
func (m *modelAllowlist) backendSet(ctx context.Context) (map[string]string, error) {
	m.mu.Lock()
	if m.available != nil && m.now().Sub(m.loaded) < m.ttl {
		out := m.available
		m.mu.Unlock()
		return out, nil
	}
	m.mu.Unlock()

	// Collapse concurrent refreshes onto one in-flight fetch.
	select {
	case m.inFlight <- struct{}{}:
		defer func() { <-m.inFlight }()
	default:
		// Another goroutine is fetching; wait briefly for its result.
		select {
		case <-time.After(5 * time.Second):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		m.mu.Lock()
		if m.available != nil {
			out := m.available
			m.mu.Unlock()
			return out, nil
		}
		m.mu.Unlock()
	}

	names, err := m.fetch(ctx)
	if err != nil {
		m.mu.Lock()
		cached := m.available
		m.mu.Unlock()
		if cached != nil {
			return cached, nil // serve the last known good set
		}
		// A backend we cannot reach must not silently widen the allowlist, and
		// must not block a configured model either: fall back to "unknown"
		// and let the configuration decide.
		return nil, nil
	}

	set := make(map[string]string, len(names)*2)
	for _, n := range names {
		set[normaliseModelName(n)] = n
		if idx := strings.LastIndex(n, ":"); idx > 0 {
			set[normaliseModelName(n[idx+1:])] = n
		}
	}

	m.mu.Lock()
	m.available = set
	m.loaded = m.now()
	m.mu.Unlock()
	return set, nil
}

// resolve maps a requested model onto a canonical name.
//
// The configured allowlist is authoritative: a model the backend advertises but
// we do not permit is still refused, which is what stops a base tag behind a
// paid alias from being served for free. When the backend's list is reachable,
// the canonical name it reports is preferred so inference always gets a name the
// backend recognises.
// canonical returns the configured name for an alias without consulting the
// backend, for callers that need to know what a model is called rather than
// whether it can be reached right now.
func (m *modelAllowlist) canonical(requested string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if canonical, ok := m.permitted[normaliseModelName(requested)]; ok {
		return canonical, nil
	}
	return requested, fmt.Errorf("model %q is not configured", requested)
}

func (m *modelAllowlist) resolve(ctx context.Context, requested string) (string, error) {
	key := normaliseModelName(requested)
	canonical, permitted := m.permitted[key]
	if !permitted {
		return "", fmt.Errorf("model %q is not available", requested)
	}
	set, err := m.backendSet(ctx)
	if err != nil || set == nil {
		// Backend inventory unknown: trust the configuration.
		return canonical, nil
	}
	if backendName, ok := set[key]; ok {
		return backendName, nil
	}
	return canonical, nil
}
