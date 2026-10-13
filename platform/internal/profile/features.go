// Package profile is the longitudinal profiling engine.
//
// Where abuse_flags are flat 14-day observations, a profile is a
// per-account baseline with time decay: extractors update it, linear
// heads read it, and the appeal/review feedback loop tunes it. Everything
// here reads player text only (role=user rows); character prose is never
// profiled, which is what keeps roleplay from becoming a false positive.
//
// Rung 0 is heuristic (no trained weights): handcrafted stylistic and
// behavioral features with cohort-agnostic thresholds kept deliberately
// conservative. Rung 1 (linear heads over classify-sidecar embeddings)
// plugs into the same Score struct when a checkpoint clears eval.
package profile

import (
	"math"
	"strings"
	"time"
	"unicode"
)

// Sample is one player message with its timestamp.
type Sample struct {
	Body string
	At   time.Time
}

// Features is the extracted per-account vector. All ratios are 0-1;
// counts are raw. JSON-safe by construction (stored in account_profiles).
type Features struct {
	Messages       int     `json:"messages"`
	ExplicitClaims int     `json:"explicit_claims"` // first-person under-18 self-admissions in chat
	AvgLen         float64 `json:"avg_len"`
	ShortRatio     float64 `json:"short_ratio"` // <=20 chars
	UniqueRatio    float64 `json:"unique_ratio"`    // distinct/total tokens
	CapsRatio      float64 `json:"caps_ratio"`      // uppercase letters/letters
	PunctPer100    float64 `json:"punct_per_100"`   // ?! per 100 chars
	DupRatio       float64 `json:"dup_ratio"`       // duplicate bodies/messages
	NightRatio     float64 `json:"night_ratio"`     // 00:00-05:00 UTC
	MedianGapSecs  float64 `json:"median_gap_secs"` // inter-turn gap
	SchoolPer1k    float64 `json:"school_per_1k"`   // school markers/1k chars
	BirthdayHits   int     `json:"birthday_hits"`   // explicit age/birthday claims
	UpdatedUnix    int64   `json:"updated_unix"`
}

// schoolMarkers are Meta-style contextual minor clues: school life,
// grade levels, peer register. Matched case-insensitively on word
// boundaries in player text only. A lexicon hit is a signal, never a
// verdict: it feeds a corroboration-required score.
var schoolMarkers = []string{
	"homeroom", "locker", "cafeteria", "principal", "detention",
	"homework", "prom", "pep rally", "school bus", "my teacher",
	"my mom", "my dad", "grounded", "allowance", "curfew",
	"freshman", "sophomore", "junior year", "senior year",
	"middle school", "high school", "elementary",
	"8th grade", "9th grade", "10th grade", "11th grade", "12th grade",
	"my parents won't", "my parents wont", "not allowed to stay up",
}

var birthdayMarkers = []string{
	"my birthday", "i turn ", "i'm turning ", "just turned ",
	"sweet sixteen", "quince",
}

// Extract reduces samples to a feature vector. Pure and deterministic.
func Extract(samples []Sample) Features {
	var f Features
	n := len(samples)
	if n == 0 {
		return f
	}
	f.Messages = n
	var totalLen, short, letters, caps, punct, night int
	var totalChars int
	tokens := map[string]int{}
	bodies := map[string]int{}
	var gaps []float64
	var prev time.Time
	schoolHits := 0
	for i, s := range samples {
		body := s.Body
		totalLen += len(body)
		totalChars += len(body)
		if len(body) <= 20 {
			short++
		}
		for _, r := range body {
			if unicode.IsLetter(r) {
				letters++
				if unicode.IsUpper(r) {
					caps++
				}
			}
			if r == '?' || r == '!' {
				punct++
			}
		}
		for _, tok := range strings.Fields(strings.ToLower(body)) {
			tok = strings.Trim(tok, ".,!?;:\"'()")
			if tok != "" {
				tokens[tok]++
			}
		}
		bodies[body]++
		if h := s.At.UTC().Hour(); h < 5 {
			night++
		}
		if i > 0 && !prev.IsZero() && !s.At.IsZero() {
			if d := prev.Sub(s.At); d < 0 {
				if d > -24*time.Hour {
					gaps = append(gaps, -d.Seconds())
				}
			} else if d < 24*time.Hour {
				gaps = append(gaps, d.Seconds())
			}
		}
		prev = s.At
		lower := strings.ToLower(body)
		for _, m := range schoolMarkers {
			if strings.Contains(lower, m) {
				schoolHits++
				break
			}
		}
		for _, m := range birthdayMarkers {
			if strings.Contains(lower, m) {
				f.BirthdayHits++
				break
			}
		}
		// Explicit first-person under-18 self-admission in chat (rung0
		// v2, hard-boundary policy): the highest-precision single
		// signal. Fiction markers do NOT clear it -- RP-as-minor is
		// prohibited conduct, so the claim counts either way.
		if explicitMinorClaim.MatchString(body) {
			f.ExplicitClaims++
		}
	}
	f.AvgLen = float64(totalLen) / float64(n)
	f.ShortRatio = float64(short) / float64(n)
	f.NightRatio = float64(night) / float64(n)
	if letters > 0 {
		f.CapsRatio = float64(caps) / float64(letters)
	}
	if totalChars > 0 {
		f.PunctPer100 = float64(punct) / float64(totalChars) * 100
		f.SchoolPer1k = float64(schoolHits) / float64(totalChars) * 1000
	}
	tokTotal := 0
	for _, c := range tokens {
		tokTotal += c
	}
	if tokTotal > 0 {
		f.UniqueRatio = float64(len(tokens)) / float64(tokTotal)
	}
	dups := 0
	for _, c := range bodies {
		if c > 1 {
			dups += c - 1
		}
	}
	f.DupRatio = float64(dups) / float64(n)
	f.MedianGapSecs = median(gaps)
	f.UpdatedUnix = time.Now().UTC().Unix()
	return f
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	cp := append([]float64(nil), v...)
	for i := 1; i < len(cp); i++ {
		for j := i; j > 0 && cp[j] < cp[j-1]; j-- {
			cp[j], cp[j-1] = cp[j-1], cp[j]
		}
	}
	m := len(cp) / 2
	if len(cp)%2 == 1 {
		return cp[m]
	}
	return (cp[m-1] + cp[m]) / 2
}

// Cosine returns cosine similarity in [-1,1] (0 for degenerate input).
func Cosine(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}
