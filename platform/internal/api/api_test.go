package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLimiterAllowsUpToLimit(t *testing.T) {
	l := NewLimiter(3, time.Minute)
	for i := 0; i < 3; i++ {
		if !l.Allow("k") {
			t.Fatalf("request %d should have been allowed", i)
		}
	}
	if l.Allow("k") {
		t.Fatal("4th request should have been rejected")
	}
}

func TestLimiterRefillsOverTime(t *testing.T) {
	l := NewLimiter(10, 10*time.Second) // 1 token/second
	for i := 0; i < 10; i++ {
		l.Allow("k")
	}
	if l.Allow("k") {
		t.Fatal("bucket should be empty")
	}
	now := time.Now()
	l.now = func() time.Time { return now.Add(3 * time.Second) }
	if !l.Allow("k") {
		t.Fatal("bucket should have refilled")
	}
}

func TestLimiterIsolatesKeys(t *testing.T) {
	l := NewLimiter(1, time.Minute)
	if !l.Allow("a") {
		t.Fatal("first request for a should pass")
	}
	if !l.Allow("b") {
		t.Fatal("b must not be affected by a's exhaustion")
	}
	if l.Allow("a") {
		t.Fatal("a should still be exhausted")
	}
}

func TestLimiterDisabledByNonPositiveLimit(t *testing.T) {
	for _, limit := range []int{0, -1} {
		l := NewLimiter(limit, time.Minute)
		for i := 0; i < 1000; i++ {
			if !l.Allow("k") {
				t.Fatalf("limit %d should disable limiting", limit)
			}
		}
	}
}

func TestLimiterConcurrentUseIsSafe(t *testing.T) {
	l := NewLimiter(100, time.Minute)
	var allowed int64
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if l.Allow("shared") {
				atomic.AddInt64(&allowed, 1)
			}
		}()
	}
	wg.Wait()
	if got := atomic.LoadInt64(&allowed); got > 100 {
		t.Fatalf("allowed %d, limit is 100", got)
	}
}

func TestPeerIPIgnoresForwardedFor(t *testing.T) {
	// A caller must not be able to forge a fresh identity per request by
	// adding a header, which would reset their own bucket every time.
	r := httptest.NewRequest("POST", "/api/auth/login", nil)
	r.RemoteAddr = "10.0.0.5:12345"
	r.Header.Set("X-Forwarded-For", "1.2.3.4")
	if got := peerIP(r); got != "10.0.0.5" {
		t.Fatalf("peerIP honoured X-Forwarded-For: got %q", got)
	}
}

// The configured set is what we price, so it is what we serve. These stand in
// for PLATFORM_MODEL_ALLOW: the default model plus the heavy tier.
var cfgAllow = []string{"lightweight", "storyweaver", "empath"}

func TestNormaliseModelName(t *testing.T) {
	cases := map[string]string{
		"storyweaver":                 "storyweaver",
		"storyweaver:latest":          "storyweaver",
		"StoryWeaver":                 "storyweaver",
		"  empath  ":                  "empath",
		"HammerAI/mythomax-l2:latest": "hammerai/mythomax-l2",
		// A size tag is part of the model's identity, so it is preserved; only
		// the implicit ":latest" alias is folded away.
		"llama3.2:3b":                "llama3.2:3b",
		"library/storyweaver:latest": "library/storyweaver",
	}
	for in, want := range cases {
		if got := normaliseModelName(in); got != want {
			t.Errorf("normaliseModelName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestModelAllowlistResolvesAliases(t *testing.T) {
	m := newModelAllowlist(cfgAllow, func(context.Context) ([]string, error) {
		return []string{"storyweaver:latest", "empath:latest", "lightweight:latest"}, nil
	}, time.Minute)

	for _, want := range []string{"storyweaver", "storyweaver:latest", "empath", "lightweight"} {
		got, err := m.resolve(context.Background(), want)
		if err != nil {
			t.Fatalf("resolve(%q): %v", want, err)
		}
		if got == "" {
			t.Fatalf("resolve(%q) returned empty", want)
		}
	}
}

// The whole point: a model the backend does not serve must not reach
// inference, because the coin gate only recognises the aliases.
func TestModelAllowlistRejectsUnknownModel(t *testing.T) {
	m := newModelAllowlist(cfgAllow, func(context.Context) ([]string, error) {
		return []string{"storyweaver:latest", "lightweight:latest"}, nil
	}, time.Minute)

	if _, err := m.resolve(context.Background(), "HammerAI/mythomax-l2:latest"); err == nil {
		t.Fatal("an unadvertised model must not resolve")
	}
}

func TestModelAllowlistCaches(t *testing.T) {
	var calls int64
	m := newModelAllowlist(cfgAllow, func(context.Context) ([]string, error) {
		atomic.AddInt64(&calls, 1)
		return []string{"lightweight:latest"}, nil
	}, time.Minute)
	for i := 0; i < 5; i++ {
		if _, err := m.resolve(context.Background(), "lightweight"); err != nil {
			t.Fatal(err)
		}
	}
	if got := atomic.LoadInt64(&calls); got != 1 {
		t.Fatalf("fetched %d times, want 1 (cached)", got)
	}
}

func TestModelAllowlistRefreshesAfterTTL(t *testing.T) {
	var calls int64
	m := newModelAllowlist(cfgAllow, func(context.Context) ([]string, error) {
		atomic.AddInt64(&calls, 1)
		return []string{"lightweight:latest"}, nil
	}, time.Minute)
	now := time.Now()
	m.now = func() time.Time { return now }

	if _, err := m.resolve(context.Background(), "lightweight"); err != nil {
		t.Fatal(err)
	}
	m.now = func() time.Time { return now.Add(2 * time.Minute) }
	if _, err := m.resolve(context.Background(), "lightweight"); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt64(&calls); got != 2 {
		t.Fatalf("fetched %d times, want 2 (refreshed after TTL)", got)
	}
}

// A refresh failure must not take inference down; the last good list stands.
func TestModelAllowlistFallsBackToLastGoodList(t *testing.T) {
	var fail atomic.Bool
	m := newModelAllowlist(cfgAllow, func(context.Context) ([]string, error) {
		if fail.Load() {
			return nil, errors.New("backend down")
		}
		return []string{"lightweight:latest"}, nil
	}, time.Minute)
	now := time.Now()
	m.now = func() time.Time { return now }

	if _, err := m.resolve(context.Background(), "lightweight"); err != nil {
		t.Fatal(err)
	}
	fail.Store(true)
	m.now = func() time.Time { return now.Add(2 * time.Minute) }
	if _, err := m.resolve(context.Background(), "lightweight"); err != nil {
		t.Fatalf("should serve the cached list when a refresh fails: %v", err)
	}
}

// An unreachable backend must not widen the allowlist, and must not block a
// configured model either. Both directions matter: the first is the monetization
// guard, the second is availability.
func TestModelAllowlistBackendOutageDoesNotWidenOrBlock(t *testing.T) {
	m := newModelAllowlist(cfgAllow, func(context.Context) ([]string, error) {
		return nil, errors.New("backend down")
	}, time.Minute)

	// A configured model still resolves: the backend inventory is advisory.
	if _, err := m.resolve(context.Background(), "storyweaver"); err != nil {
		t.Fatalf("a configured model must survive a backend outage: %v", err)
	}
	// An unconfigured model is still refused, so an outage cannot be used to
	// reach a base tag behind a paid alias.
	if _, err := m.resolve(context.Background(), "HammerAI/mythomax-l2:latest"); err == nil {
		t.Fatal("an unconfigured model must stay refused during a backend outage")
	}
}

// The regression that motivated the configured allowlist: the backend advertises
// the base tags the aliases are built from, and the coin gate classifies "heavy"
// by exact alias match. Allowing whatever the backend lists would let a caller
// name the base tag and get identical heavy inference for free.
func TestModelAllowlistRefusesBackendAdvertisedButUnpriced(t *testing.T) {
	m := newModelAllowlist(cfgAllow, func(context.Context) ([]string, error) {
		return []string{
			"lightweight:latest", "storyweaver:latest", "empath:latest",
			"HammerAI/mythomax-l2:latest",
			"openhermes:7b-mistral-v2.5-q4_K_M",
		}, nil
	}, time.Minute)

	for _, base := range []string{
		"HammerAI/mythomax-l2:latest",
		"openhermes:7b-mistral-v2.5-q4_K_M",
	} {
		if _, err := m.resolve(context.Background(), base); err == nil {
			t.Errorf("%s is advertised by the backend but not priced by us; it must be refused", base)
		}
	}
	// And the aliases still work.
	for _, ok := range []string{"lightweight", "storyweaver", "storyweaver:latest", "empath"} {
		if _, err := m.resolve(context.Background(), ok); err != nil {
			t.Errorf("%s should resolve: %v", ok, err)
		}
	}
}

// Presence grading for the ad checkpoint. These thresholds are the fraud
// control: a client that reports a completed ad without a genuine watch must
// not be paid.
func TestGradeCheckpoint(t *testing.T) {
	good := completeCheckpointRequest{
		TabVisible: true, WatchMS: 8000, FocusRatio: 0.9, ViewableRatio: 0.6, ViewableSecs: 3,
	}
	if ok, why := gradeCheckpoint(good); !ok {
		t.Fatalf("a genuine watch should pass, got %q", why)
	}

	cases := []struct {
		name string
		req  completeCheckpointRequest
	}{
		{"background tab", completeCheckpointRequest{TabVisible: false, WatchMS: 9000, FocusRatio: 0.9}},
		{"watched too briefly", completeCheckpointRequest{TabVisible: true, WatchMS: 500, FocusRatio: 0.9}},
		{"insufficient focus", completeCheckpointRequest{TabVisible: true, WatchMS: 9000, FocusRatio: 0.1}},
		{"below viewability threshold", completeCheckpointRequest{
			TabVisible: true, WatchMS: 9000, FocusRatio: 0.9, ViewableRatio: 0.9, ViewableSecs: 0}},
	}
	for _, tc := range cases {
		if ok, _ := gradeCheckpoint(tc.req); ok {
			t.Errorf("%s should not pass", tc.name)
		}
	}
}

// A client that omits impression evidence entirely is still paid for the
// checkpoint; the impression is what we report, not what we require.
func TestGradeCheckpointAllowsAbsentImpression(t *testing.T) {
	ok, why := gradeCheckpoint(completeCheckpointRequest{
		TabVisible: true, WatchMS: 9000, FocusRatio: 0.9,
	})
	if !ok {
		t.Fatalf("absence of impression data should not block: %q", why)
	}
}

func TestTruncateTitle(t *testing.T) {
	if got := truncateTitle("short"); got != "short" {
		t.Fatalf("got %q", got)
	}
	long := ""
	for i := 0; i < 100; i++ {
		long += "x"
	}
	if got := truncateTitle(long); len(got) != 48 {
		t.Fatalf("want 48 chars, got %d", len(got))
	}
}

func TestApproxTokensAreMonotonic(t *testing.T) {
	if approxTokensText("") != 0 {
		t.Fatal("empty text should be 0 tokens")
	}
	a := approxTokensText("hello there")
	b := approxTokensText("hello there, this is much longer text")
	if b <= a {
		t.Fatalf("longer text should estimate more tokens: %d vs %d", b, a)
	}
}

func TestClientIPHandlesMissingPort(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "unix-socket"
	if got := clientIP(r); got != "unix-socket" {
		t.Fatalf("got %q", got)
	}
}

// The web client is the Stoat SDK, which authenticates with X-Session-Token,
// while the account routes historically only accepted Authorization: Bearer.
// A caller using the SDK's own header got an opaque 401. Both must work, and
// neither may let a request through without a token.
func TestSessionTokenAcceptsEitherHeader(t *testing.T) {
	cases := []struct {
		name   string
		header map[string]string
		want   string
	}{
		{"bearer", map[string]string{"Authorization": "Bearer tok123"}, "tok123"},
		{"session token header", map[string]string{"X-Session-Token": "tok123"}, "tok123"},
		{"bare authorization value", map[string]string{"Authorization": "tok123"}, "tok123"},
		{"bearer with odd spacing", map[string]string{"Authorization": "Bearer  tok123 "}, "tok123"},
		{"nothing", map[string]string{}, ""},
		{"empty session header", map[string]string{"X-Session-Token": "  "}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
			for k, v := range tc.header {
				req.Header.Set(k, v)
			}
			if got := sessionToken(req); got != tc.want {
				t.Fatalf("sessionToken = %q, want %q", got, tc.want)
			}
		})
	}
}

// The mock geo adapter echoes its IP hint back as `Country`, so a country taken
// straight from the adapter is whatever the caller passed in. Storing "127.0.0.1"
// as a store country breaks the payout multiplier lookup, which matches on
// country and would then fall through to its default for every account.
func TestCountryShapeIsCheckedBeforeStoring(t *testing.T) {
	for _, s := range []string{"GB", "us", "de", "FR"} {
		if !looksLikeCountry(s) {
			t.Errorf("%q should be accepted", s)
		}
	}
	for _, s := range []string{"127.0.0.1", "2001:db8::1", "GBR", "", "U", "12", "U1"} {
		if looksLikeCountry(s) {
			t.Errorf("%q should be rejected", s)
		}
	}
}

func TestPeerIPHonoursTrustedProxy(t *testing.T) {
	r := httptest.NewRequest("POST", "/api/auth/login", nil)
	r.RemoteAddr = "127.0.0.1:12345"
	r.Header.Set("X-Forwarded-For", "203.0.113.9, 100.87.196.108")
	r.Header.Set("X-Forwarded-Proto", "https")
	if got := peerIP(r); got != "100.87.196.108" {
		t.Fatalf("peerIP last trusted entry: got %q", got)
	}
	r2 := httptest.NewRequest("POST", "/api/auth/login", nil)
	r2.RemoteAddr = "100.80.0.1:12345"
	r2.Header.Set("X-Forwarded-For", "198.51.100.7")
	r2.Header.Set("X-Forwarded-Proto", "https")
	if got := peerIP(r2); got != "198.51.100.7" {
		t.Fatalf("peerIP CGNAT peer: got %q", got)
	}
}
