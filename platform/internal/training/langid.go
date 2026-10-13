package training

import (
	"strings"
	"unicode"
)

// Language ID for dataset builds: stopword-based, dependency-free,
// honest about uncertainty. v1 covers eight Latin-script languages;
// anything else (including non-Latin-majority text) resolves to
// "unknown" rather than a guess, because a wrong language label
// silently poisons per-language training splits.
//
// Versioned as langid-v1: the dataset manifest records it, and any
// change to the sets below MUST bump the version so lineage stays
// truthful.

// LangIDVersion names this rule set. Bump on any change below.
const LangIDVersion = "langid-v1"

// LangResult is one identification.
type LangResult struct {
	Lang string  // en|es|de|fr|it|pt|nl|pl|unknown
	Conf float64 // 0..1, share of matched stopwords held by the winner
}

var stopwords = map[string][]string{
	"en": {"the", "and", "you", "that", "with", "have", "this", "from", "they", "what",
		"were", "your", "about", "would", "there", "their", "which", "when", "them", "then",
		"than", "into", "only", "over", "also", "after", "because", "very", "just", "like"},
	"es": {"que", "los", "las", "una", "para", "como", "pero", "este", "esta", "todo",
		"muy", "donde", "porque", "cuando", "desde", "hasta", "sobre", "entre", "siempre", "nunca",
		"también", "después", "antes", "durante", "contra", "según", "hacia", "quien", "cual", "esto"},
	"de": {"der", "die", "das", "und", "ist", "nicht", "eine", "einer", "mit", "sich",
		"auch", "auf", "für", "sind", "oder", "aber", "wenn", "dann", "noch", "schon",
		"sehr", "hier", "dort", "durch", "gegen", "ohne", "zwischen", "während", "wegen", "denn"},
	"fr": {"les", "des", "une", "dans", "pour", "avec", "tout", "plus", "cette", "mais",
		"comme", "tout", "très", "où", "quand", "parce", "depuis", "pendant", "contre", "entre",
		"sans", "sous", "vers", "chez", "donc", "alors", "aussi", "encore", "jamais", "toujours"},
	"it": {"che", "una", "della", "nella", "come", "sono", "anche", "molto", "dove", "quando",
		"perché", "sempre", "dopo", "prima", "durante", "contro", "senza", "sopra", "sotto", "verso",
		"quindi", "allora", "ancora", "tutto", "tutti", "molti", "questo", "questa", "quello", "molto"},
	"pt": {"que", "para", "como", "mais", "muito", "onde", "quando", "porque", "desde", "entre",
		"sempre", "depois", "antes", "durante", "contra", "sobre", "também", "ainda", "tudo", "todos",
		"muita", "muitas", "este", "esta", "isso", "aquele", "então", "agora", "hoje", "aqui"},
	"nl": {"een", "niet", "heeft", "voor", "met", "zijn", "wordt", "maar", "ook", "als",
		"door", "over", "onder", "tussen", "tegen", "zonder", "sinds", "tijdens", "vanwege", "terwijl",
		"daarom", "daarna", "daarvoor", "altijd", "nooit", "heel", "veel", "meer", "alle", "deze"},
	"pl": {"jest", "nie", "oraz", "tylko", "bardzo", "kiedy", "ponieważ", "dlatego", "zawsze", "nigdy",
		"przed", "przez", "między", "podczas", "bez", "przeciwko", "oprócz", "według", "wobec", "ponad",
		"także", "więc", "zatem", "jednak", "chociaż", "jeśli", "gdyby", "wtedy", "tutaj", "tam"},
}

// Identify returns the best language for text, or unknown. Rules:
//   - fewer than 4 tokens: unknown (no evidence, not a guess);
//   - non-Latin letters are the majority: unknown (v1 has no sets
//     for them; a wrong Latin label is worse than abstaining);
//   - winner needs >=2 distinct stopword hits AND a margin of >=2
//     over the runner-up (es/pt share heavily; the margin refuses
//     to pick between near-ties).
func Identify(text string) LangResult {
	tokens := tokenize(text)
	if len(tokens) < 4 {
		return LangResult{Lang: "unknown"}
	}
	nonLatin := 0
	for _, t := range tokens {
		for _, r := range t {
			if r > unicode.MaxASCII && !isLatinExtended(r) {
				nonLatin++
				break
			}
		}
	}
	if nonLatin*2 >= len(tokens) {
		return LangResult{Lang: "unknown"}
	}
	type scored struct {
		lang string
		hits map[string]bool
	}
	best, second := "", ""
	bestN, secondN := 0, 0
	total := 0
	for lang, set := range stopwords {
		seen := map[string]bool{}
		for _, tok := range tokens {
			for _, sw := range set {
				if tok == sw {
					seen[sw] = true
				}
			}
		}
		n := len(seen)
		total += n
		if n > bestN {
			second, secondN, best, bestN = best, bestN, lang, n
		} else if n > secondN {
			second, secondN = lang, n
		}
	}
	_ = second
	if bestN < 2 || bestN-secondN < 2 || total == 0 {
		return LangResult{Lang: "unknown"}
	}
	return LangResult{Lang: best, Conf: float64(bestN) / float64(total)}
}

func isLatinExtended(r rune) bool {
	return (r >= 0xC0 && r <= 0xFF) || (r >= 0x100 && r <= 0x17F)
}

func tokenize(text string) []string {
	var toks []string
	var cur []rune
	flush := func() {
		if len(cur) >= 2 {
			toks = append(toks, string(cur))
		}
		cur = cur[:0]
	}
	for _, r := range strings.ToLower(text) {
		if unicode.IsLetter(r) {
			cur = append(cur, r)
		} else {
			flush()
		}
	}
	flush()
	return toks
}
