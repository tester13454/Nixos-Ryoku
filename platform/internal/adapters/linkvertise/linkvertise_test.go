package linkvertise

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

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

	ok, err := testAds(srv.URL, "test-token").verifyAntiBypass(context.Background(), "somehash")
	if err != nil {
		t.Fatalf("transport-level 500 should reject without error, got %v", err)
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
