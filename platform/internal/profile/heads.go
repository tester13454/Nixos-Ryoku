package profile

// Rung-0 linear heads: handcrafted weights over Features, versioned so
// Rung-1 (trained weights over classify-sidecar embeddings) can replace
// them without changing call sites. Scores are 0-100 minor-likelihood
// (age) or 0-1 similarity (authorship). Thresholds are conservative on
// purpose: these heads gate restriction and corroboration, never
// suspension.

// HeadsVersion names the weight set behind a score. Evidence rows carry
// it so a later weight set never rewrites what an old one meant.
const HeadsVersion = "rung0-v1"

// Age thresholds.
const (
	// AgeRestrictAt suspends nothing: at this score the worker blocks
	// coin earning (reversible) and records an age-family flag.
	AgeRestrictAt = 65
	// AgeReleaseBelow auto-releases a restriction after ReleaseDays of
	// sub-threshold scores (self-appeal + behavior, no ID collection).
	AgeReleaseBelow = 45
	ReleaseDays     = 14
)

// AgeScore converts features to a 0-100 minor-likelihood. Roleplay
// cannot easily fake the joint pattern: school markers AND night-heavy
// sessions AND compressed register (short, low-diversity, punctuated).
// Any single channel firing alone scores low -- corroboration is
// structural, not just policy.
func AgeScore(f Features) int {
	if f.Messages < 5 {
		return 0 // abstain on thin histories
	}
	score := 0.0
	// School-life markers: strongest single channel, still capped.
	switch {
	case f.SchoolPer1k >= 3:
		score += 40
	case f.SchoolPer1k >= 1.5:
		score += 28
	case f.SchoolPer1k >= 0.5:
		score += 15
	}
	// Explicit birthday/age claims in chat (player voice only).
	if f.BirthdayHits > 0 {
		score += 20
	}
	// Night-heavy sessions corroborate.
	switch {
	case f.NightRatio >= 0.5:
		score += 15
	case f.NightRatio >= 0.3:
		score += 8
	}
	// Compressed register: short + low diversity + heavy punctuation.
	register := 0.0
	if f.ShortRatio >= 0.6 {
		register += 8
	} else if f.ShortRatio >= 0.4 {
		register += 4
	}
	if f.Messages >= 10 && f.UniqueRatio > 0 && f.UniqueRatio < 0.45 {
		register += 6
	}
	if f.PunctPer100 >= 4 {
		register += 4
	}
	// Register only counts with company: without markers or birthday
	// hits it is capped to noise level (adults text like this too).
	if f.SchoolPer1k < 0.5 && f.BirthdayHits == 0 && register > 6 {
		register = 6
	}
	score += register
	if score > 100 {
		score = 100
	}
	return int(score)
}

// AgeKinds names the dominant channels behind a score for evidence.
func AgeKinds(f Features) []string {
	var kinds []string
	if f.SchoolPer1k >= 0.5 {
		kinds = append(kinds, "school_markers")
	}
	if f.BirthdayHits > 0 {
		kinds = append(kinds, "birthday_claims")
	}
	if f.NightRatio >= 0.3 {
		kinds = append(kinds, "night_pattern")
	}
	if f.ShortRatio >= 0.4 {
		kinds = append(kinds, "compressed_register")
	}
	return kinds
}

// MachineCadence reports whether inter-turn gaps look scripted: many
// turns with a tight median gap. Pure; the worker decides emission.
func MachineCadence(f Features) bool {
	return f.Messages >= 20 && f.MedianGapSecs > 0 && f.MedianGapSecs < 20
}

// CopyPaste reports heavy duplicate-message traffic.
func CopyPaste(f Features) bool {
	return f.Messages >= 10 && f.DupRatio > 0.4
}
