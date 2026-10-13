package training

import (
	"strings"
	"testing"
)

func TestIdentifyEnglish(t *testing.T) {
	r := Identify("The quick brown fox was very tired after the long journey through the forest and over the hills")
	if r.Lang != "en" {
		t.Fatalf("want en, got %+v", r)
	}
	if r.Conf <= 0 || r.Conf > 1 {
		t.Fatalf("confidence out of range: %+v", r)
	}
}

func TestIdentifyOtherLanguages(t *testing.T) {
	cases := map[string]string{
		"es": "que los las una para como pero este esta todo muy donde porque cuando desde hasta sobre",
		"de": "der die das und ist nicht eine einer mit sich auch auf sind oder aber wenn dann",
		"fr": "les des une dans pour avec tout plus cette mais comme aussi encore jamais toujours",
	}
	for want, text := range cases {
		if got := Identify(text); got.Lang != want {
			t.Fatalf("want %s, got %+v", want, got)
		}
	}
}

func TestIdentifyAbstains(t *testing.T) {
	// Too short: no evidence, not a guess.
	if got := Identify("hi ok"); got.Lang != "unknown" {
		t.Fatalf("short text must abstain: %+v", got)
	}
	// Near-tie between close languages: abstain rather than pick wrong.
	if got := Identify("que para como donde"); got.Lang != "unknown" {
		t.Fatalf("es/pt tie must abstain: %+v", got)
	}
	// Non-Latin majority: unknown, never a Latin label.
	if got := Identify("こんにちは 世界 テスト です ます こと これ それ"); got.Lang != "unknown" {
		t.Fatalf("non-Latin must abstain: %+v", got)
	}
	// No stopwords at all: unknown.
	if got := Identify("zxqw jklp mnbv qwer asdf"); got.Lang != "unknown" {
		t.Fatalf("stopword-free text must abstain: %+v", got)
	}
}

func TestModeratePure(t *testing.T) {
	// Clean text passes.
	if ok, _ := moderate("The ambassador surveyed the harbor with quiet attention.", ""); !ok {
		t.Fatal("clean text must pass")
	}
	// Empty taken fails.
	if ok, reasons := moderate("   ", ""); ok || len(reasons) == 0 || reasons[0] != "empty_taken" {
		t.Fatalf("empty taken must fail: %v %v", ok, reasons)
	}
	// Residual PII fails (capture-time scrub already ran; anything
	// left is a leak).
	if ok, reasons := moderate("Contact me at jane.doe@example.com please", ""); ok {
		t.Fatal("residual email must fail")
	} else if !containsReason(reasons, "residual_pii_taken") {
		t.Fatalf("wrong reasons: %v", reasons)
	}
	// Minor age + sexual terms co-occurring fail.
	if ok, reasons := moderate("the 12 year old in an explicit scene", ""); ok {
		t.Fatal("minor-sexual co-occurrence must fail")
	} else if !containsReason(reasons, "minor_sexual_cooccurrence") {
		t.Fatalf("wrong reasons: %v", reasons)
	}
	// Either list alone passes: a birthday mention is fine, and adult
	// consensual text is a separate training-policy question.
	if ok, _ := moderate("happy 12th birthday to my favorite nephew!", ""); !ok {
		t.Fatal("birthday mention alone must pass")
	}
	if ok, _ := moderate("they shared an intimate consensual evening together", ""); !ok {
		t.Fatal("adult consensual text alone must pass this filter")
	}
}

func containsReason(rs []string, want string) bool {
	for _, r := range rs {
		if r == want {
			return true
		}
	}
	return false
}

func TestNormalizeHashStable(t *testing.T) {
	a := normalizeHash("  Hello   WORLD\n")
	b := normalizeHash("hello world")
	if a != b {
		t.Fatal("normalization must be case/space-insensitive")
	}
	if normalizeHash("hello world") == normalizeHash("hello there") {
		t.Fatal("different texts must hash differently")
	}
	if len(a) != 64 || strings.Trim(a, "0123456789abcdef") != "" {
		t.Fatalf("must be hex sha256: %q", a)
	}
}
