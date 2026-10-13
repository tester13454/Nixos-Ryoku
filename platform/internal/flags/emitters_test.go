package flags

import (
	"context"
	"testing"
	"time"
)

type memStore struct {
	flags []Flag
}

func (m *memStore) RecordFlag(_ context.Context, f Flag) error {
	m.flags = append(m.flags, f)
	return nil
}

func (m *memStore) FlagsForUser(_ context.Context, _ string, _ time.Time) ([]Flag, error) {
	return nil, nil
}

func TestEconomicKindsCoverMacroSignals(t *testing.T) {
	ms := &memStore{}
	em := &EconomicEmitter{Base: New(ms)}
	for _, kind := range []string{
		"pow_session_burned", "premature_submit", "dwell_exploit",
		"reward_ratio_outlier", "claim_cadence_outlier", "burn_rate_outlier",
		"fast_landing_repeated", "referrer_fail_repeated",
		"budget_velocity_outlier", "checkpoint_retry_abuse",
	} {
		if err := em.FlagEconomic(context.Background(), "u1", kind, nil); err != nil {
			t.Fatalf("kind %q rejected: %v", kind, err)
		}
	}
	if len(ms.flags) != 10 {
		t.Fatalf("recorded %d flags, want 10", len(ms.flags))
	}
	if err := em.FlagEconomic(context.Background(), "u1", "invented_kind", nil); err == nil {
		t.Fatal("unknown economic kind accepted")
	}
}

func TestAgeEmitterBands(t *testing.T) {
	ms := &memStore{}
	em := &AgeEmitter{Base: New(ms)}
	ctx := context.Background()
	if err := em.FlagAge(ctx, "u1", "behavioral_minor_pattern", 20, nil); err != nil {
		t.Fatal(err)
	}
	if len(ms.flags) != 0 {
		t.Fatal("low score must not emit")
	}
	if err := em.FlagAge(ctx, "u1", "behavioral_minor_pattern", 90, nil); err != nil {
		t.Fatal(err)
	}
	if len(ms.flags) != 1 || ms.flags[0].Family != FamilyAge || ms.flags[0].Weight != 25 {
		t.Fatalf("high score must emit age/25: %+v", ms.flags)
	}
}

func TestAuthorshipEmitterBands(t *testing.T) {
	ms := &memStore{}
	em := &AuthorshipEmitter{Base: New(ms)}
	ctx := context.Background()
	if err := em.FlagSameAuthor(ctx, "u1", "u2", 0.5); err != nil {
		t.Fatal(err)
	}
	if len(ms.flags) != 0 {
		t.Fatal("low similarity must not emit")
	}
	if err := em.FlagSameAuthor(ctx, "u1", "u2", 0.92); err != nil {
		t.Fatal(err)
	}
	if len(ms.flags) != 1 || ms.flags[0].Family != FamilyDevice || ms.flags[0].Weight != 25 {
		t.Fatalf("high similarity must emit device/25: %+v", ms.flags)
	}
	if err := em.FlagAuthorHandoff(ctx, "u1", 0.4); err != nil {
		t.Fatal(err)
	}
	if len(ms.flags) != 2 {
		t.Fatal("handoff must always emit")
	}
}

func TestDeviceEmitterBands(t *testing.T) {
	ms := &memStore{}
	em := &DeviceEmitter{Base: New(ms)}
	ctx := context.Background()
	if err := em.FlagHashBanned(ctx, "h1", "ban_evasion_suspected", []string{"u1", "u2"}); err != nil {
		t.Fatal(err)
	}
	if len(ms.flags) != 2 {
		t.Fatalf("must flag every linked account: %+v", ms.flags)
	}
	for _, f := range ms.flags {
		if f.Family != FamilyDevice || f.Weight != 45 {
			t.Fatalf("evasion reason must carry the 45 premium: %+v", f)
		}
		if f.Kind != "hash_banned:h1" {
			t.Fatalf("kind must name the hash: %+v", f)
		}
	}
	ms2 := &memStore{}
	em2 := &DeviceEmitter{Base: New(ms2)}
	if err := em2.FlagHashBanned(ctx, "h2", "manual_review", []string{"u3"}); err != nil {
		t.Fatal(err)
	}
	if len(ms2.flags) != 1 || ms2.flags[0].Weight != 40 {
		t.Fatalf("plain ban must weigh 40: %+v", ms2.flags)
	}
}
