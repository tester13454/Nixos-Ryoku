package api

import "testing"

// The deployment's own roleplay family must not fall through to a generic
// profile. rp-8b and rp-14b matched no preset at all before this, so they
// silently inherited whatever the fallback happened to be.
func TestRoleplayModelsResolveToTheCreativeProfile(t *testing.T) {
	for _, model := range []string{"rp-8b", "rp-14b", "RP-14B-Instruct", "rp-22b"} {
		got := samplingProfile(model)
		if got.Temperature != 0.9 {
			t.Errorf("%s: temperature = %v, want 0.9", model, got.Temperature)
		}
		// Repetition is what actually breaks a roleplay turn, so the profile
		// carries a real penalty and a window long enough to catch it.
		if got.RepeatPenalty < 1.1 {
			t.Errorf("%s: repeat penalty = %v, want at least 1.1", model, got.RepeatPenalty)
		}
		if got.RepeatLastN < 128 {
			t.Errorf("%s: repeat window = %v, want at least 128", model, got.RepeatLastN)
		}
		if got.MaxTokens < 1024 {
			t.Errorf("%s: max tokens = %v; roleplay turns get cut off below this", model, got.MaxTokens)
		}
	}
}

// A model that matches nothing still gets the roleplay fallback rather than raw
// backend defaults.
func TestUnknownModelGetsTheRoleplayFallback(t *testing.T) {
	got := samplingProfile("some-unlisted-model")
	if got.Temperature != roleplayDefault.Temperature {
		t.Errorf("temperature = %v, want the fallback %v", got.Temperature, roleplayDefault.Temperature)
	}
	if got.RepeatPenalty < 1.1 {
		t.Errorf("the fallback needs a repetition penalty too, got %v", got.RepeatPenalty)
	}
}

// Overrides must replace only what was set. An unset field has to survive, or
// every deployment that tuned one value would silently reset the other eight.
func TestOverridesReplaceOnlyWhatWasSet(t *testing.T) {
	base := samplingProfile("rp-14b")

	tuned := samplingProfile("rp-14b",
		samplingOverride{0.7, true}, // temperature
		samplingOverride{0, false},  // top_p, unset
		samplingOverride{0, false},  // top_k
	)
	if tuned.Temperature != 0.7 {
		t.Errorf("temperature = %v, want the override 0.7", tuned.Temperature)
	}
	if tuned.TopP != base.TopP {
		t.Errorf("top_p = %v; an unset override must not clear the preset's %v", tuned.TopP, base.TopP)
	}
	if tuned.RepeatPenalty != base.RepeatPenalty {
		t.Errorf("repeat penalty = %v, want the preset's %v", tuned.RepeatPenalty, base.RepeatPenalty)
	}
}

// With no overrides configured, the presets must be untouched.
func TestNoOverridesLeavesThePresetAlone(t *testing.T) {
	base := samplingProfile("rp-14b")
	got := samplingProfile("rp-14b", nil...)
	// Compared field by field rather than with == : Sampling carries a []string
	// for stop sequences, which makes the struct uncomparable.
	if got.Temperature != base.Temperature || got.TopP != base.TopP ||
		got.RepeatPenalty != base.RepeatPenalty || got.MaxTokens != base.MaxTokens {
		t.Errorf("an empty override list changed the profile:\n got %+v\nwant %+v", got, base)
	}
}

// An override applies to every model, since a deployment asking for a hotter
// setting wants it everywhere rather than on one preset.
func TestOverridesApplyAcrossProfiles(t *testing.T) {
	got := samplingProfile("hermes-3", samplingOverride{1.05, true})
	if got.Temperature != 1.05 {
		t.Fatalf("temperature = %v, want 1.05", got.Temperature)
	}
}
