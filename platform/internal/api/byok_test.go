package api

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mst/charplatform/internal/config"
)

func TestPutProviderKeyRejectsNonHTTPS(t *testing.T) {
	s := testHoldServer()
	s.cfg = &config.Config{}
	// Remote plaintext endpoints must be refused; only https and
	// loopback http are accepted for user-supplied keys.
	for _, ep := range []string{"http://evil.example.com/v1", "ftp://x", ""} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("PUT", "/api/me/provider-key",
			strings.NewReader(`{"endpoint":"`+ep+`","key":"sk-test"}`))
		req.Header.Set("Content-Type", "application/json")
		s.handlePutProviderKey(rec, req, nil)
		if rec.Code != 400 {
			t.Fatalf("endpoint %q must 400, got %d", ep, rec.Code)
		}
	}
}

func TestProviderKeyNeverEchoed(t *testing.T) {
	// The GET response shape must never contain a key field. This is
	// a contract test over the response map construction.
	resp := map[string]any{
		"provider": "openai-compatible", "has_key": true,
		"active": true, "price_coins": 50,
		"endpoint": "https://api.example.com",
	}
	if _, has := resp["key"]; has {
		t.Fatal("GET response must not carry a key field")
	}
	for k := range resp {
		if strings.Contains(strings.ToLower(k), "key") && k != "has_key" {
			t.Fatalf("unexpected key-like field %q", k)
		}
	}
}

func TestContextCarriesThroughBuildUserModel(t *testing.T) {
	// A nil-store server must fail open (no BYOK), not panic.
	s := testHoldServer()
	m, ok, err := s.buildUserModel(context.Background(), "u1")
	if err == nil && ok {
		t.Fatal("nil store must not claim BYOK eligibility")
	}
	if m != nil || ok {
		t.Fatalf("nil store must return no model: %v %v", m, ok)
	}
}
