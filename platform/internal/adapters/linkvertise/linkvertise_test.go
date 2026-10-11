package linkvertise

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mst/charplatform/internal/config"
)

func testAds(srvURL, apiKey string) *LinkvertiseAds {
	return &LinkvertiseAds{
		cfg: &config.LinkvertiseConfig{
			Enabled:   true,
			APIKey:    apiKey,
			VerifyURL: srvURL,
		},
		httpClient: &http.Client{},
	}
}

func TestVerifyAntiBypassTrue(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("expected POST, got %s", r.Method)
		}
		if got := r.URL.Query().Get("token"); got != "test-token" {
			t.Errorf("token = %q", got)
		}
		if got := r.URL.Query().Get("hash"); got == "" {
			t.Errorf("missing hash param")
		}
		_, _ = w.Write([]byte("TRUE"))
	}))
	defer srv.Close()

	ok, err := testAds(srv.URL, "test-token").verifyAntiBypass(context.Background(), "somehash")
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
}

func TestVerifyAntiBypassFalse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("FALSE"))
	}))
	defer srv.Close()

	ok, err := testAds(srv.URL, "test-token").verifyAntiBypass(context.Background(), "badhash")
	if err != nil || ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
}

func TestVerifyAntiBypassTransportFailureClosed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	// A 500 with a non-FALSE body is NOT a definitive rejection: it must
	// surface as an error so callers fall through instead of burning.
	ok, err := testAds(srv.URL, "test-token").verifyAntiBypass(context.Background(), "somehash")
	if err == nil {
		t.Fatalf("garbage body must error")
	}
	if ok {
		t.Fatalf("500 body must not verify")
	}
}

func TestVerifyAntiBypassNoKeyClosed(t *testing.T) {
	ok, err := testAds("http://127.0.0.1:1", "").verifyAntiBypass(context.Background(), "somehash")
	if ok || err == nil {
		t.Fatalf("missing API token must fail closed, ok=%v err=%v", ok, err)
	}
}

func TestCheckProofRoundTrip(t *testing.T) {
	const nonce = "00112233445566778899aabbccddeeff"
	const bits = 12
	var found uint64
	foundIt := false
	// 12 bits ≈ 4096 hashes; fast even in a unit test.
	for c := uint64(0); c < 1<<20; c++ {
		if CheckProof(nonce, c, bits) {
			found, foundIt = c, true
			break
		}
	}
	if !foundIt {
		t.Fatalf("no solution found in range")
	}
	if !CheckProof(nonce, found, bits) {
		t.Fatalf("valid solution rejected")
	}
	// A different counter is overwhelmingly likely invalid; find one that is.
	for c := found + 1; ; c++ {
		if !CheckProof(nonce, c, bits) {
			break
		}
		if c-found > 1<<20 {
			t.Fatalf("could not find an invalid counter")
		}
	}
	if CheckProof("", 0, bits) || CheckProof(nonce, 0, 0) || CheckProof(nonce, 0, 999) {
		t.Fatalf("malformed inputs must be rejected")
	}
}

func TestPowBitsForLanding(t *testing.T) {
	cfg := &config.LinkvertiseConfig{PowBits: 21, PowBitsFast: 24, FastLandingSecs: 15}
	created := time.Now()
	// Instant landing (adblock-pass signature) earns the expensive proof.
	fast := created.Add(5 * time.Second)
	if got := powBitsForLanding(cfg, created, &fast); got != 24 {
		t.Fatalf("fast landing bits = %d, want 24", got)
	}
	// Normal landing keeps base cost.
	slow := created.Add(45 * time.Second)
	if got := powBitsForLanding(cfg, created, &slow); got != 21 {
		t.Fatalf("slow landing bits = %d, want 21", got)
	}
	// Missing stamp falls back to base, never zero.
	if got := powBitsForLanding(cfg, created, nil); got != 21 {
		t.Fatalf("nil landing bits = %d, want 21", got)
	}
}
