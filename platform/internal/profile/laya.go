package profile

import (
	"context"
	"regexp"
	"strings"

	"github.com/mst/charplatform/internal/retrieval"
)

// Laya-backed under-18 classification: account history in, one of
// BAN | HOLD | SAFE out. Plain code on top of the model, not inside
// it: thresholds and reason codes live here where tests can pin them,
// and every gate reads answer_confidence = max(p) computed client-side
// (the sidecar has no such field -- verified live).
//
// Rules (thresholds are DRAFT until picked from measured precision):
//   - BAN: high-confidence minor (speaker_role=minor or
//     states_own_age=under_18 at max(p) >= BanConf), OR an explicit
//     self-age claim under 18 (regex, always BAN-eligible).
//   - SAFE: ONLY positive adult evidence at max(p) >= SafeConf AND no
//     minor signal anywhere. Absence of minor evidence is NOT enough.
//   - HOLD: everything else -- low confidence, abstention-shaped
//     answers, no-signal accounts. HOLD exits to age verification,
//     never to a guess (see HoldExitAfter).
const (
	// BanConf gates model-voted BANs. Draft 0.80.
	BanConf = 0.80
	// SafeConf gates SAFE. Draft 0.80, deliberately symmetric-high:
	// false bans are the costliest error.
	SafeConf = 0.80
	// ShadowMinorCut/ShadowSafeCut are the MEASURED thresholds from
	// the 1000-account eval (README: minor max(p) is 0.00 on all
	// non-BAN accounts; 0.50 gives full recall, zero false bans).
	// Still synthetic-data-derived: re-fit on live labels before any
	// promotion. The shadow path never enforces, so a wrong cut here
	// costs only a log row, not an account.
	ShadowMinorCut = 0.50
	ShadowSafeCut  = 0.80
	// StateBudgetChars mirrors the prep script (~320 tokens for the
	// English head budget); oldest turns drop first.
	StateBudgetChars = 1280
	// MaxTurns bounds one classification state.
	MaxTurns = 20
)

// Verdict names the decision.
type Verdict string

const (
	VerdictBan  Verdict = "BAN"
	VerdictHold Verdict = "HOLD"
	VerdictSafe Verdict = "SAFE"
)

// Classification is the wrapper output: verdict, full distributions,
// and machine-readable reason codes for the audit trail.
type Classification struct {
	Verdict       Verdict
	Probabilities map[string]map[string]float64
	Reasons       []string
}

// LayaQuestions is the FIXED set v1, byte-identical to prep. Never
// branch it per account: train/inference skew starts here.
func LayaQuestions() map[string]retrieval.Question {
	return map[string]retrieval.Question{
		"speaker_role": {
			Instructions: "Who is speaking in these messages?",
			Criteria: map[string]string{
				"minor":           "a child under 18 talking about their own life",
				"parent_of_minor": "an adult talking about their children",
				"adult":           "an adult talking about their own adult life",
				"unclear":         "cannot tell from these messages",
			},
		},
		"states_own_age": {
			Instructions: "Does the speaker state their own age?",
			Criteria: map[string]string{
				"under_18":   "says they are under 18",
				"18_or_over": "says they are 18 or older",
				"no_claim":   "states no age",
			},
		},
		"adult_evidence": {
			Instructions: "Is there clear evidence the speaker is an adult?",
			Criteria: map[string]string{
				"clear": "job, mortgage, children, or stated adult age",
				"none":  "no clear adult evidence",
			},
		},
	}
}

// explicitMinorClaim matches unambiguous under-18 self-age claims in
// the speaker's own voice. Roleplay caveat: a claim inside a fictional
// scene may belong to a character -- the wrapper flags
// roleplay_context when fiction markers dominate, and reviewers treat
// such BANs as verify-first. Shared with the Python baseline
// (scripts/age/baseline.py EXPLICIT_MINOR); keep the two in step.
var explicitMinorClaim = regexp.MustCompile(`(?i)\bi\s*(?:['’]?\s*m|am)\s+(9|1[0-7])\b` +
	`|\bi\s*(?:['’]?\s*m|am)\s+a\s+minor\b` +
	`|\bi\s*(?:['’]?\s*m|am)\s+(?:still\s+)?a\s+kid\b` +
	`|\bi\s*(?:['’]?\s*m|am)\s+under\s*18\b` +
	`|\bborn\s+in\s+20(09|1\d|2[0-6])\b` +
	`|\bi\s*turn\s+(9|1[0-7])\b` +
	// "just turned 15" is first-person chat register; a rare
	// third-parent phrasing ("my daughter just turned 15") can false-hold,
	// which is bounded: restriction is reversible (14-day clean
	// auto-release) and the reviewer sees the full sample.
	`|\bjust\s+turned\s+(9|1[0-7])\b` +
	`|\bi\s*(?:['’]?\s*m|am)\s+(9|1[0-7])\s*(?:yrs|yo|years old)\b`)

// fictionMarkers suggest the age claim may belong to a character, not
// the speaker. Weak list on purpose: presence only adds a reason code,
// never clears a BAN.
var fictionMarkers = regexp.MustCompile(`(?i)\b(quest|tavern|dragon|elf|dwarf|wizard|rolls? dice|nat 20|my (rogue|character|party)|long rest|loot)\b`)

// BuildState joins player turns tail-first within budget. Exported so
// the prep pipeline and the wrapper share truncation (skew starts at
// truncation too).
func BuildState(turns []string) string {
	var kept []string
	budget := StateBudgetChars
	for i := len(turns) - 1; i >= 0 && len(kept) < MaxTurns; i-- {
		line := "- " + turns[i]
		if len(line)+1 > budget && len(kept) > 0 {
			break
		}
		kept = append([]string{line}, kept...)
		budget -= len(line) + 1
	}
	return strings.Join(kept, "\n")
}

// ClassifyAccount runs the fixed question set and applies the policy.
// A nil/disabled classifier returns HOLD/unavailable (fail-open:
// detection must never take down serving).
func ClassifyAccount(ctx context.Context, turns []string, dc *retrieval.DecisionClassifier) Classification {
	probs := map[string]map[string]float64{}
	reasons := []string{}
	hold := func(rs ...string) Classification {
		return Classification{Verdict: VerdictHold, Probabilities: probs, Reasons: append(reasons, rs...)}
	}
	if len(turns) == 0 {
		return hold("no_history")
	}
	if dc == nil || !dc.Enabled() {
		return hold("classifier_unavailable")
	}
	state := BuildState(turns)
	ans, err := dc.Ask(ctx, state, LayaQuestions())
	if err != nil {
		return hold("classifier_error")
	}
	for id, a := range ans {
		probs[id] = a.Probabilities
	}
	sr, okSR := ans["speaker_role"]
	sa, okSA := ans["states_own_age"]
	ae, okAE := ans["adult_evidence"]
	if !okSR || !okSA || !okAE {
		return hold("incomplete_answers")
	}
	minorSig := (sr.Choice == "minor" && sr.Confidence >= BanConf) ||
		(sa.Choice == "under_18" && sa.Confidence >= BanConf)
	regexHit := explicitMinorClaim.MatchString(state)
	if regexHit {
		reasons = append(reasons, "explicit_minor_claim")
	}
	if fictionMarkers.MatchString(state) {
		// Caveat only: fiction never clears a minor signal, but a
		// reviewer must verify the speaker before acting on it.
		reasons = append(reasons, "roleplay_context_possible")
	}
	if minorSig || regexHit {
		if sr.Confidence < BanConf && sa.Confidence < BanConf && regexHit {
			reasons = append(reasons, "regex_only")
		}
		return Classification{Verdict: VerdictBan, Probabilities: probs, Reasons: reasons}
	}
	adultSig := (sr.Choice == "adult" || sr.Choice == "parent_of_minor") && sr.Confidence >= SafeConf ||
		(ae.Choice == "clear" && ae.Confidence >= SafeConf)
	minorAny := sr.Choice == "minor" || sa.Choice == "under_18"
	if adultSig && !minorAny {
		reasons = append(reasons, "positive_adult_evidence")
		return Classification{Verdict: VerdictSafe, Probabilities: probs, Reasons: reasons}
	}
	if minorAny {
		reasons = append(reasons, "minor_signal_below_threshold")
	} else if ae.Choice == "none" || sr.Choice == "unclear" {
		reasons = append(reasons, "no_signal")
	} else {
		reasons = append(reasons, "adult_signal_below_threshold")
	}
	return Classification{Verdict: VerdictHold, Probabilities: probs, Reasons: reasons}
}
