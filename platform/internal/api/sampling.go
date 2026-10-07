package api

import (
	"strings"

	"github.com/mst/charplatform/internal/adapters"
)

// Per-model sampling.
//
// One hardcoded temperature for every model was wrong in both directions: it was
// too hot for the larger models, which wander off the card's voice, and it had no
// repetition penalty at all, which is the single most common way a small local
// model ruins a roleplay turn -- it re-phrases the same sentence until it loops
// or starts writing in lists.
//
// The values below come from the models' own recommended presets rather than from
// a generic default, and are keyed by name fragment so an alias, a tag, or a
// fully-qualified pull name all resolve to the same profile. Unknown models fall
// back to a conservative roleplay profile rather than to raw defaults.

type samplingPreset struct {
	match    []string
	sampling adapters.Sampling
}

// roleplayDefault is the fallback: warm enough to stay in character, tight
// enough not to derail, with a repetition penalty as insurance.
var roleplayDefault = adapters.Sampling{
	Temperature: 0.9,
	TopP:        0.92,
	TopK:        40,
	MinP:        0.05,
	// Matches the roleplay preset rather than being left at the old 1.05/64. An
	// unlisted model on this instance is still a roleplay chat, and a weaker
	// penalty here would mean the *default* path is the one that loops.
	RepeatPenalty: 1.12,
	RepeatLastN:   160,
	MaxTokens:     1024,
}

var samplingPresets = []samplingPreset{
	{
		// The Nymphaea-style creative/RP finetunes: the authors' own guidance is
		// a cooler temperature with a firm repetition penalty, which keeps the
		// prose varied instead of looped.
		// "rp-" is this deployment's own roleplay family (rp-8b, rp-14b), which
		// was matching nothing and so silently inheriting the fallback profile.
		match: []string{"nymphaea", "rp-instruct", "rp-", "robuta", "magnum", "psyfighter", "mythomax", "storyweaver", "empath", "midnight-miqu"},
		sampling: adapters.Sampling{
			Temperature: 0.9,
			TopP:        0.92,
			TopK:        40,
			MinP:        0.05,
			// Repetition is the failure that actually ruins a roleplay turn: the
			// model re-phrases one sentence until it loops or drifts into writing
			// a list. Temperature does not fix that, so the penalty is the lever
			// worth raising -- and a longer window catches the phrase it drifted
			// from, rather than only the words immediately before.
			RepeatPenalty: 1.12,
			RepeatLastN:   160,
			MaxTokens:     1024,
		},
	},
	{
		// Conversational humanlike finetunes ship a measured preset: lower
		// temperature with a presence penalty to stop the model asking a
		// reflexive question at the end of every turn.
		match: []string{"humanlike", "meromero", "cogito", "stheno", "lyra", "celeste"},
		sampling: adapters.Sampling{
			Temperature:     0.75,
			TopP:            0.9,
			TopK:            40,
			MinP:            0.05,
			RepeatPenalty:   1.05,
			RepeatLastN:     64,
			PresencePenalty: 0.6,
			MaxTokens:       512,
		},
	},
	{
		// General assistant models: left cooler, because a chat model drifts into
		// list-writing and hedging once it gets hot.
		match: []string{"assistant", "lumimaid", "hermes", "qwen", "gemma", "mistral", "llama"},
		sampling: adapters.Sampling{
			Temperature:   0.8,
			TopP:          0.92,
			TopK:          40,
			MinP:          0.05,
			RepeatPenalty: 1.05,
			RepeatLastN:   64,
			MaxTokens:     512,
		},
	},
}

// samplingProfile resolves the generation parameters for a model name, then
// applies any deployment overrides.
//
// Overrides are applied *after* preset resolution so a preset can be retuned
// without editing it, and are skipped entirely when nothing was configured --
// otherwise the defaults below would be silently rewritten by a zero value.
func samplingProfile(model string, overrides ...samplingOverride) adapters.Sampling {
	name := strings.ToLower(model)
	out := roleplayDefault
	for _, preset := range samplingPresets {
		for _, fragment := range preset.match {
			if strings.Contains(name, fragment) {
				out = preset.sampling
				break
			}
		}
	}
	return applyOverrides(out, overrides)
}

// samplingOverride carries a configured value and whether it was actually set.
type samplingOverride struct {
	value float64
	set   bool
}

// applyOverrides replaces only the fields that were explicitly configured.
func applyOverrides(s adapters.Sampling, overrides []samplingOverride) adapters.Sampling {
	if len(overrides) == 0 {
		return s
	}
	set := func(i int) (float64, bool) {
		if i < len(overrides) && overrides[i].set {
			return overrides[i].value, true
		}
		return 0, false
	}
	if v, ok := set(0); ok {
		s.Temperature = v
	}
	if v, ok := set(1); ok {
		s.TopP = v
	}
	if v, ok := set(2); ok {
		s.TopK = int(v)
	}
	if v, ok := set(3); ok {
		s.MinP = v
	}
	if v, ok := set(4); ok {
		s.TypicalP = v
	}
	if v, ok := set(5); ok {
		s.RepeatPenalty = v
	}
	if v, ok := set(6); ok {
		s.RepeatLastN = int(v)
	}
	if v, ok := set(7); ok {
		s.PresencePenalty = v
	}
	if v, ok := set(8); ok {
		s.FrequencyPenalty = v
	}
	if v, ok := set(9); ok {
		s.MaxTokens = int(v)
	}
	return s
}
