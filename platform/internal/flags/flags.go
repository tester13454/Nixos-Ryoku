// Package flags collects anti-abuse observations.
//
// Layer 1 of enforcement v2: emitters record FLAGS — observations tied
// to an account with a weight and raw evidence — and nothing else. A
// flag never suspends; scoring (Layer 2) and the wave executor
// (Layer 3) act on aggregates. Keeping the write path dumb is what
// makes the pipeline auditable: every suspension traces back to rows
// anyone can read.
package flags

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// Family names the signal source. Weights are per-family capped at
// scoring time, so a chatty family cannot dominate a case.
const (
	FamilyDevice      = "device"
	FamilyAttestation = "attestation"
	FamilyVelocity    = "velocity"
	FamilyEconomic    = "economic"
	FamilyBehavioral  = "behavioral"
	FamilyContent     = "content"
	// FamilyAge carries minor-likelihood observations from the
	// profiling engine (text + behavioral age signals). Like every
	// family it is capped at scoring time and can never suspend
	// alone: an age flag needs a second family for a wave.
	FamilyAge = "age"
)

// Flag is one observation. Evidence holds whatever raw facts produced
// it (hashes are already opaque; nothing raw like IPs goes in).
type Flag struct {
	UserID     string
	Family     string
	Kind       string
	Weight     int
	Evidence   map[string]any
	ObservedAt time.Time
}

// Store is the persistence surface. Declared here, satisfied by
// internal/store, so emitters stay testable without a database.
type Store interface {
	RecordFlag(ctx context.Context, f Flag) error
	FlagsForUser(ctx context.Context, userID string, since time.Time) ([]Flag, error)
}

// Emitter records one flag. Failures are swallowed by callers (flags
// are advisory), but the emitter itself returns the error so tests can
// see it.
type Emitter struct {
	store Store
	now   func() time.Time
}

// New builds an Emitter.
func New(store Store) *Emitter {
	return &Emitter{store: store, now: time.Now}
}

// Record validates and writes one flag. Weight must be positive and
// bounded: a misconfigured emitter should fail loudly in tests rather
// than poison scores with a 10^6 weight.
func (e *Emitter) Record(ctx context.Context, userID, family, kind string, weight int, evidence map[string]any) error {
	if userID == "" {
		return fmt.Errorf("flag: empty user id")
	}
	if weight <= 0 || weight > 100 {
		return fmt.Errorf("flag: weight %d out of range (1..100)", weight)
	}
	if !knownFamily(family) {
		return fmt.Errorf("flag: unknown family %q", family)
	}
	if e == nil || e.store == nil {
		return fmt.Errorf("flag: no store")
	}
	if evidence == nil {
		evidence = map[string]any{}
	}
	f := Flag{
		UserID:     userID,
		Family:     family,
		Kind:       kind,
		Weight:     weight,
		Evidence:   evidence,
		ObservedAt: e.now().UTC(),
	}
	return e.store.RecordFlag(ctx, f)
}

func knownFamily(f string) bool {
	switch f {
	case FamilyDevice, FamilyAttestation, FamilyVelocity,
		FamilyEconomic, FamilyBehavioral, FamilyContent, FamilyAge:
		return true
	}
	return false
}

// marshalEvidence is a helper for emitters that want to log the same
// evidence they recorded.
func marshalEvidence(m map[string]any) string {
	b, err := json.Marshal(m)
	if err != nil {
		return "{}"
	}
	return string(b)
}
