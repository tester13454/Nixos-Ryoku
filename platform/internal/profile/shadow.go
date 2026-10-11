package profile

import (
	"github.com/mst/charplatform/internal/retrieval"
)

// Shadow-classification questions: the FIXED set v1 from laya.go,
// expressed as the generic question map the age classifier service
// accepts. Kept byte-equal in meaning to LayaQuestions -- train/serve
// skew starts here if anyone forks one without the other.
func ShadowQuestions() map[string]any {
	return map[string]any{
		"speaker_role": map[string]any{
			"type":         "choice",
			"instructions": "Who is speaking in these messages?",
			"criteria": map[string]string{
				"minor":           "a child under 18 talking about their own life",
				"parent_of_minor": "an adult talking about their children",
				"adult":           "an adult talking about their own adult life",
				"unclear":         "cannot tell from these messages",
			},
		},
		"states_own_age": map[string]any{
			"type":         "choice",
			"instructions": "Does the speaker state their own age?",
			"criteria": map[string]string{
				"under_18":   "says they are under 18",
				"18_or_over": "says they are 18 or older",
				"no_claim":   "states no age",
			},
		},
		"adult_evidence": map[string]any{
			"type":         "choice",
			"instructions": "Is there clear evidence the speaker is an adult?",
			"criteria": map[string]string{
				"clear": "job, mortgage, children, or stated adult age",
				"none":  "no clear adult evidence",
			},
		},
	}
}

// shadowVerdictFrom applies the same DRAFT policy as ClassifyAccount
// to service answers. Kept beside ClassifyAccount; thresholds are the
// measured 0.50 minor-cut from the 1k eval (README).
func shadowVerdictFrom(state string, ans map[string]retrieval.Answer) (Verdict, []string) {
	sr, okSR := ans["speaker_role"]
	sa, okSA := ans["states_own_age"]
	ae, okAE := ans["adult_evidence"]
	if !okSR || !okSA || !okAE {
		return VerdictHold, []string{"incomplete_answers"}
	}
	minorSig := (sr.Choice == "minor" && sr.Confidence >= ShadowMinorCut) ||
		(sa.Choice == "under_18" && sa.Confidence >= ShadowMinorCut)
	regexHit := explicitMinorClaim.MatchString(state)
	var reasons []string
	if regexHit {
		reasons = append(reasons, "explicit_minor_claim")
	}
	if fictionMarkers.MatchString(state) {
		reasons = append(reasons, "roleplay_context_possible")
	}
	if minorSig || regexHit {
		if regexHit && !minorSig {
			reasons = append(reasons, "regex_only")
		}
		return VerdictBan, reasons
	}
	adultSig := (sr.Choice == "adult" || sr.Choice == "parent_of_minor") && sr.Confidence >= ShadowSafeCut ||
		(ae.Choice == "clear" && ae.Confidence >= ShadowSafeCut)
	minorAny := sr.Choice == "minor" || sa.Choice == "under_18"
	if adultSig && !minorAny {
		reasons = append(reasons, "positive_adult_evidence")
		return VerdictSafe, reasons
	}
	if minorAny {
		reasons = append(reasons, "minor_signal_below_threshold")
	} else if ae.Choice == "none" || sr.Choice == "unclear" {
		reasons = append(reasons, "no_signal")
	} else {
		reasons = append(reasons, "adult_signal_below_threshold")
	}
	return VerdictHold, reasons
}
