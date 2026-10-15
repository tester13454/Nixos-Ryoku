package enforcement

import "sync"

// Switchboard holds operator-overridable enforcement posture for the
// portal kill-switches. A nil override means "follow config"; a set
// one wins until cleared. One board is shared by the first-party
// server, the facade, and the wave engine so a single toggle covers
// every lane identically. Mutex-guarded: toggles arrive on HTTP
// routes while passes read them on the scheduler.
type Switchboard struct {
	mu     sync.RWMutex
	mode   *Mode
	dryRun *bool
}

// NewSwitchboard builds an empty board (everything follows config).
func NewSwitchboard() *Switchboard { return &Switchboard{} }

// Mode returns the effective wave-engine posture.
func (b *Switchboard) Mode(fallback Mode) Mode {
	if b == nil {
		return fallback
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.mode == nil {
		return fallback
	}
	return *b.mode
}

// DryRun returns the effective suspend kill-switch.
func (b *Switchboard) DryRun(fallback bool) bool {
	if b == nil {
		return fallback
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.dryRun == nil {
		return fallback
	}
	return *b.dryRun
}

// ModeSet reports whether an override is live (for status displays).
func (b *Switchboard) ModeSet() bool {
	if b == nil {
		return false
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.mode != nil
}

// DryRunSet reports whether an override is live (for status displays).
func (b *Switchboard) DryRunSet() bool {
	if b == nil {
		return false
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.dryRun != nil
}

// SetMode overrides (or with nil, clears) the engine posture.
func (b *Switchboard) SetMode(m *Mode) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.mode = m
}

// SetDryRun overrides (or with nil, clears) the kill-switch.
func (b *Switchboard) SetDryRun(d *bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.dryRun = d
}
