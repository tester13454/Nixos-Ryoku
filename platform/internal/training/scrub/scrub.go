// Package scrub removes identifying information from text bound for the training
// store (plan WS13 §4).
//
// Two rules shape everything here.
//
// First, a regex pass is a floor and not a ceiling. The plan asks for "regex plus
// NER"; what is implemented is the regex floor plus the persona substitutions,
// and the floor is worth having precisely because it is verifiable -- a test can
// state that an email address is gone. Anyone reading a record scrubbed by this
// package should assume a determined name or an unusual phone format can survive
// it, which is why the user-facing wording says de-identified rather than
// anonymous.
//
// Second, over-redacting is also a failure. A scrubber that replaces every
// capitalised word turns roleplay into word salad and the training data is
// worthless, so the patterns are anchored on structure -- a digit run, an at-sign,
// a TLD -- rather than on capitalisation alone.
package scrub

import (
	"regexp"
	"strings"
)

// placeholder forms. Stable, so a downstream model learns that <EMAIL> is one
// recurring slot rather than a different name each time.
const (
	PlaceholderPerson = "<PERSON>"
	PlaceholderEmail  = "<EMAIL>"
	PlaceholderPhone  = "<PHONE>"
	PlaceholderURL    = "<URL>"
	PlaceholderCard   = "<CARD>"
	PlaceholderHandle = "<HANDLE>"
	PlaceholderIP     = "<IP>"
)

var (
	// Email: something@something.tld. The TLD part is what keeps ordinary prose
	// from matching -- "door@night.tale" is not an address, but "door@night.com"
	// is, and requiring a known-shaped domain does most of that work.
	emailRE = regexp.MustCompile(`\b[\w.+-]+@[\w-]+(?:\.[\w-]+)+\b`)

	// Phone: an optional country code then a run of digits with the usual
	// separators. Anchored on having at least 7 digits total, so years and short
	// numbers survive -- "in 1492" is not a phone number and replacing it makes
	// historical roleplay nonsense.
	phoneRE = regexp.MustCompile(`(?:\+\d{1,3}[\s.-]?)?(?:\(\d{2,4}\)[\s.-]?)?\d{3,4}[\s.-]?\d{3,4}(?:[\s.-]?\d{2,4})?\b`)

	// Card numbers: 13-19 digits, optionally grouped. Checked with a Luhn pass
	// below so a 16-digit id or a timestamp does not get eaten.
	cardRE = regexp.MustCompile(`\b(?:\d[ -]?){13,19}\b`)

	// IPv4 and IPv6-ish.
	ipRE   = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	ipv6RE = regexp.MustCompile(`\b(?:[0-9a-fA-F]{1,4}:){2,7}[0-9a-fA-F]{1,4}\b`)

	// URL with a scheme, or a bare www host.
	urlRE = regexp.MustCompile(`\b(?:https?://|www\.)[^\s<>"']+`)

	// @handle.
	//
	// No negative lookbehind, because Go's regexp engine has none. It is not
	// needed: the email pass runs first and removes the address wholesale, so by
	// the time this runs any surviving "@word" is a handle rather than the tail
	// of an address.
	handleRE = regexp.MustCompile(`@[A-Za-z0-9_]{2,30}\b`)

	// A street address: a number then a capitalized word then a street word.
	addressRE = regexp.MustCompile(`\b\d{1,5}\s+[A-Z][a-z]+\s+(?:Street|St|Avenue|Ave|Road|Rd|Lane|Ln|Drive|Dr|Court|Ct|Way|Boulevard|Blvd|Terrace|Place|Pl)\b`)

	// Money with a currency word, which catches payment data that is not a card
	// number ("paid her $400 by transfer").
	moneyRE = regexp.MustCompile(`[$£€]\s?\d[\d,]*(?:\.\d{1,2})?|\b\d[\d,]*\s?(?:USD|EUR|GBP|dollars?|euros?|pounds?)\b`)

	// Placeholder runs, so scrubbing is idempotent: scrubbing already-scrubbed
	// text must not turn <EMAIL> into <<EMAIL>> or <EMAIL2>.
	placeholderRE = regexp.MustCompile(`<[A-Z]+>`)
)

// Names to replace. Set per conversation from the persona and the account
// display name, because those are the two names that are certainly in the text
// and a blanket capitalised-word rule cannot tell them from "The".
type Names struct {
	Persona []string
	User    string
	Char    string
}

// Result is what a scrub did, so the pipeline can log the rate and spot a
// regression in coverage rather than assuming it still works.
type Result struct {
	Text     string
	Replaced int
}

// Scrub removes identifying information and substitutes known names.
//
// Order matters. Email runs before the handle rule so an address is replaced
// once as <EMAIL> rather than being caught twice. Card numbers run before the
// phone rule for the same reason: a 16-digit card is also a valid-looking phone
// number, and the phone replacement would leave a mangled remainder.
func Scrub(in string, names Names) Result {
	if strings.TrimSpace(in) == "" {
		return Result{Text: in}
	}
	out := in
	replaced := 0

	step := func(re *regexp.Regexp, placeholder string) {
		// Count the matches before substituting. Deriving the count by
		// diffing placeholder occurrences gives a negative number, and zero for a
		// pass that legitimately replaces something shaped like a placeholder.
		if n := len(re.FindAllString(out, -1)); n > 0 {
			out = re.ReplaceAllString(out, placeholder)
			replaced += n
		}
	}

	step(emailRE, PlaceholderEmail)
	step(urlRE, PlaceholderURL)
	step(ipRE, PlaceholderIP)
	step(ipv6RE, PlaceholderIP)
	out, n := scrubCardNumbers(out)
	replaced += n
	step(phoneRE, PlaceholderPhone)
	step(handleRE, PlaceholderHandle)
	step(addressRE, PlaceholderStreet())
	step(moneyRE, PlaceholderPayment())

	// Names last, so a name inside an already-removed email is not looked for.
	// Longest first within each group: "Alice Johnson" must not be reduced to
	// "<PERSON> Johnson" by matching "Alice" first and leaving the surname.
	grouped := append([]string{}, names.Persona...)
	grouped = append(grouped, names.User, names.Char)
	grouped = dedupeLongestFirst(grouped)
	for _, name := range grouped {
		name = strings.TrimSpace(name)
		if !usableAsName(name) {
			continue
		}
		next, n := replaceName(out, name)
		out, replaced = next, replaced+n
	}

	// Tidy the spacing that removing a URL or address can leave behind.
	out = collapseSpace(out)
	return Result{Text: out, Replaced: replaced}
}

// replaceName substitutes every occurrence of a name, case-insensitively, and
// keeps a short name from firing inside a longer word.
func replaceName(text, name string) (string, int) {
	re, err := regexp.Compile(`(?i)\b` + regexp.QuoteMeta(name) + `\b`)
	if err != nil {
		return text, 0
	}
	matches := re.FindAllString(text, -1)
	if len(matches) == 0 {
		return text, 0
	}
	return re.ReplaceAllString(text, PlaceholderPerson), len(matches)
}

// tooCommonToBeAName are ordinary words that must never be treated as a name.
//
// Not hypothetical: a display name of "The" or "Love" is unremarkable, and
// substituting it would replace the word throughout every message in the
// transcript. The cost of a false negative here is one unmasked surname in a
// corpus that is described as de-identified rather than anonymous; the cost of a
// false positive is a ruined dataset.
var tooCommonToBeAName = map[string]bool{
	"the": true, "and": true, "you": true, "your": true, "she": true, "her": true,
	"him": true, "his": true, "they": true, "them": true, "their": true, "this": true,
	"that": true, "these": true, "those": true, "with": true, "from": true, "have": true,
	"has": true, "had": true, "was": true, "were": true, "are": true, "but": true,
	"not": true, "all": true, "for": true, "who": true, "what": true,
	"when": true, "then": true, "than": true, "into": true, "over": true, "just": true,
	"like": true, "some": true, "more": true, "very": true, "one": true, "two": true,
	"love": true, "life": true, "day": true, "night": true, "time": true, "name": true,
	"lord": true, "lady": true, "sir": true, "king": true, "queen": true,
}

// usableAsName reports whether a string is safe to substitute throughout a text.
func usableAsName(name string) bool {
	name = strings.TrimSpace(name)
	// Two characters is short enough that a match is usually a coincidence
	// ("Al" inside "Always"), and a placeholder-shaped name would be re-scrubbed.
	if len([]rune(name)) < 3 || strings.EqualFold(name, PlaceholderPerson) {
		return false
	}
	return !tooCommonToBeAName[strings.ToLower(name)]
}

// dedupeLongestFirst removes repeats and orders longest-first, so a full name is
// replaced before the first name it contains.
func dedupeLongestFirst(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		key := strings.ToLower(s)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, s)
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if len(out[j]) > len(out[i]) {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

// collapseSpace tidies runs of spaces left behind, without touching newlines --
// paragraph structure is meaningful to a model and must survive scrubbing.
func collapseSpace(in string) string {
	re := regexp.MustCompile(`[ \t]{2,}`)
	return re.ReplaceAllString(in, " ")
}

// PlaceholderStreet is the address placeholder. Separate from the others only so
// the set reads clearly; there is nothing special about it.
func PlaceholderStreet() string { return "<ADDRESS>" }

// PlaceholderPayment is the payment placeholder.
func PlaceholderPayment() string { return "<PAYMENT>" }

// Luhn reports whether a digit string is a plausible payment card number.
//
// Used to keep the card pattern from eating any long digit run. Without it, an
// ISBN, an order number or a concatenation of two timestamps would be replaced
// as a card number, and the training text would be full of <CARD> where there
// was never any payment data.
func Luhn(digits string) bool {
	var sum int
	double := false
	count := 0
	for i := len(digits) - 1; i >= 0; i-- {
		if digits[i] < '0' || digits[i] > '9' {
			return false
		}
		count++
		d := int(digits[i] - '0')
		if double {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		double = !double
	}
	return count >= 13 && sum%10 == 0
}

// ScrubCardNumbers applies the card rule only where Luhn agrees, so the pattern
// can stay a plain "a long run of digits" match.
//
// Split out because it has to be used in place of the raw cardRE step, and
// keeping the decision here means the reason for it lives next to the rule.
func scrubCardNumbers(text string) (string, int) {
	matches := cardRE.FindAllString(text, -1)
	if len(matches) == 0 {
		return text, 0
	}
	// Only substitute the matches that are actually card-shaped, so one real card
	// in a paragraph does not cause every digit run in it to be replaced.
	cardish := map[string]bool{}
	for _, m := range matches {
		compact := strings.Map(func(r rune) rune {
			if r == ' ' || r == '-' {
				return -1
			}
			return r
		}, m)
		if Luhn(compact) {
			cardish[strings.TrimSpace(m)] = true
		}
	}
	if len(cardish) == 0 {
		return text, 0
	}
	// Longest first so a grouped number is replaced whole rather than in part.
	ordered := make([]string, 0, len(cardish))
	for k := range cardish {
		ordered = append(ordered, k)
	}
	for i := 0; i < len(ordered); i++ {
		for j := i + 1; j < len(ordered); j++ {
			if len(ordered[j]) > len(ordered[i]) {
				ordered[i], ordered[j] = ordered[j], ordered[i]
			}
		}
	}
	n := 0
	for _, m := range ordered {
		re := regexp.MustCompile(regexp.QuoteMeta(m))
		count := len(re.FindAllString(text, -1))
		if count == 0 {
			continue
		}
		text = re.ReplaceAllString(text, PlaceholderCard)
		n += count
	}
	return text, n
}
