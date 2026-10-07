package scrub

import (
	"strings"
	"testing"
)

// The floor the plan asks for: identifying strings must be gone. A scrubber that
// only sometimes removes an email is worse than none, because the pipeline that
// depends on it stops being worth auditing.
func TestRemovesIdentifyingStrings(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		gone    string
		present string
	}{
		{"email", "write to alice@example.com tonight", "alice@example.com", "tonight"},
		{"url", "see https://example.com/thread/9 for context", "example.com", "context"},
		{"bare www", "see www.example.com/thread", "www.example.com", ""},
		{"handle", "ping @alice about it", "@alice", "about it"},
		{"ipv4", "came from 192.168.1.44 last night", "192.168.1.44", "last night"},
		{"card", "paid with 4539578763621486 today", "4539578763621486", "today"},
		{"grouped card", "card 4539 5787 6362 1486 ok", "4539 5787 6362 1486", "ok"},
		{"address", "lives at 42 Oak Street now", "42 Oak Street", "now"},
		{"money", "she paid me $4,200 for it", "$4,200", "for it"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Scrub(tc.in, Names{})
			if strings.Contains(got.Text, tc.gone) {
				t.Fatalf("%q survived scrubbing: %q", tc.gone, got.Text)
			}
			if tc.present != "" && !strings.Contains(got.Text, tc.present) {
				t.Fatalf("scrubbing destroyed unrelated text %q: %q", tc.present, got.Text)
			}
		})
	}
}

// The other half of the risk. A scrubber that eats anything digit-shaped turns
// roleplay into word soup, and a dataset full of <PHONE> where the text was
// about a date teaches a model nothing.
func TestLeavesOrdinaryProseAlone(t *testing.T) {
	cases := []string{
		"The siege began in 1492 and lasted three years.",
		"She had 4500 gold and 12 arrows left.",
		"He said 3 times that the door was open.",
		"Battle of the field at coordinates 12 north, 30 east.",
		"The tome was volume II of three.",
	}
	for _, in := range cases {
		got := Scrub(in, Names{})
		if got.Replaced != 0 {
			t.Errorf("%q had %d substitutions: %q", in, got.Replaced, got.Text)
		}
	}
}

// A digit run that is not a payment number must survive. Without the Luhn check
// the card pattern eats order numbers and two timestamps run together.
func TestDigitRunsThatAreNotCardsSurvive(t *testing.T) {
	for _, in := range []string{
		"order 1234567890123 shipped",
		"id 9876543210987654321",
	} {
		got := Scrub(in, Names{})
		if strings.Contains(got.Text, PlaceholderCard) {
			t.Errorf("%q was treated as a card number: %q", in, got.Text)
		}
	}
}

// Persona and account names are the two names certainly present, and a blanket
// capitalised-word rule cannot tell them from "The". Substitution is per name,
// longest first, so a surname is never orphaned.
func TestSubstitutesKnownNames(t *testing.T) {
	got := Scrub("Alice Johnson met Bob at the gate.", Names{
		User: "Alice Johnson",
		Char: "Bob",
	})
	if strings.Contains(got.Text, "Alice") || strings.Contains(got.Text, "Bob") {
		t.Fatalf("names survived: %q", got.Text)
	}
	if !strings.Contains(got.Text, "met "+PlaceholderPerson+" at the gate") {
		t.Fatalf("substitution mangled the sentence: %q", got.Text)
	}
	// "The" must survive: capitalisation is not the test.
	if Scrub("The wind rose.", Names{User: "The"}).Text != "The wind rose." {
		t.Error("an ordinary word was replaced as a name")
	}
}

// Full names have to win over their own first names.
func TestLongestNameWins(t *testing.T) {
	got := Scrub("Alice Johnson is here.", Names{Persona: []string{"Alice", "Alice Johnson"}})
	if strings.Contains(got.Text, "Johnson") {
		t.Fatalf("surname orphaned: %q", got.Text)
	}
}

// Scrubbing is applied to text that may already be scrubbed -- a note edited
// twice, or a re-scrub after a name is added. It has to be idempotent or
// placeholders accumulate.
func TestScrubbingIsIdempotent(t *testing.T) {
	names := Names{User: "Alice"}
	once := Scrub("Alice wrote to alice@example.com from 10.0.0.5", names)
	twice := Scrub(once.Text, names)
	if twice.Text != once.Text {
		t.Fatalf("not idempotent:\n  once:  %q\n  twice: %q", once.Text, twice.Text)
	}
}

// Newlines carry meaning to a model -- paragraph and turn structure -- so
// tidying whitespace must not collapse them.
func TestParagraphStructureSurvives(t *testing.T) {
	in := "First line.\n\nSecond line for alice@example.com.\n\nThird line."
	got := Scrub(in, Names{})
	if !strings.Contains(got.Text, "\n\n") {
		t.Fatalf("paragraph breaks collapsed: %q", got.Text)
	}
	if strings.Count(got.Text, "\n") != strings.Count(in, "\n") {
		t.Fatalf("line count changed: %q", got.Text)
	}
}

// The count is what lets the pipeline notice coverage collapsing. If a change to
// the patterns quietly stops matching, replaced-text going to zero is the only
// signal there is.
func TestReportsWhatItReplaced(t *testing.T) {
	if got := Scrub("a b c", Names{}); got.Replaced != 0 {
		t.Errorf("clean text reported %d replacements", got.Replaced)
	}
	if got := Scrub("x alice@example.com alice@example.com", Names{}); got.Replaced != 2 {
		t.Errorf("reported %d replacements, want 2", got.Replaced)
	}
}

func TestEmptyInputIsUntouched(t *testing.T) {
	for _, in := range []string{"", "   ", "\n"} {
		got := Scrub(in, Names{User: "Alice"})
		if got.Text != in {
			t.Errorf("%q became %q", in, got.Text)
		}
	}
}

// A name that would match a placeholder must not be replaced by itself, which
// would otherwise loop or double the angle brackets.
func TestPlaceholderShapedNamesAreSkipped(t *testing.T) {
	got := Scrub("already <EMAIL> here", Names{User: "<EMAIL>"})
	if strings.Contains(got.Text, "<<") || strings.Contains(got.Text, ">>") {
		t.Fatalf("placeholder was re-scrubbed: %q", got.Text)
	}
}
