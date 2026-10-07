package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCORSPreflightFromAllowedOrigin(t *testing.T) {
	h := corsMiddleware([]string{"https://box.ts.net"}, http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))

	req := httptest.NewRequest(http.MethodOptions, "/api/me", nil)
	req.Header.Set("Origin", "https://box.ts.net")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("preflight status = %d, want 204", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://box.ts.net" {
		t.Fatalf("allow-origin = %q", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Headers"); got == "" ||
		!strings.Contains(got, "Authorization") {
		t.Fatalf("allow-headers must include Authorization, got %q", got)
	}
	if rec.Header().Get("Vary") != "Origin" {
		t.Fatal("Vary: Origin is required so caches cannot cross-serve origins")
	}
}

// The whole point of an allowlist: an unrelated site must not be able to drive
// the platform from the user's browser.
func TestCORSPreflightFromUnknownOriginIsRefused(t *testing.T) {
	h := corsMiddleware([]string{"https://box.ts.net"}, http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))

	req := httptest.NewRequest(http.MethodOptions, "/api/me", nil)
	req.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code == http.StatusNoContent {
		t.Fatal("an unlisted origin must not receive a successful preflight")
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("allow-origin leaked for an unlisted origin: %q", got)
	}
}

func TestCORSDefaultDeniesAllOrigins(t *testing.T) {
	h := corsMiddleware(nil, http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))

	req := httptest.NewRequest(http.MethodOptions, "/api/me", nil)
	req.Header.Set("Origin", "https://box.ts.net")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code == http.StatusNoContent {
		t.Fatal("with no allowlist configured, no origin should be accepted")
	}
}

func TestCORSNonPreflightSetsHeaders(t *testing.T) {
	h := corsMiddleware([]string{"https://box.ts.net/"}, http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))

	req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	req.Header.Set("Origin", "https://box.ts.net")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("the request should still be served, got %d", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://box.ts.net" {
		t.Fatalf("allow-origin = %q", got)
	}
}

// Non-browser clients (curl, SillyTavern's server-side fetch) send no Origin
// and must be unaffected.
func TestCORSPassesThroughNonBrowserRequests(t *testing.T) {
	called := false
	h := corsMiddleware([]string{"https://box.ts.net"}, http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			called = true
			w.WriteHeader(http.StatusTeapot)
		}))

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if !called {
		t.Fatal("handler was not reached")
	}
	if rec.Code != http.StatusTeapot {
		t.Fatalf("status = %d, want the handler's 418", rec.Code)
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("no Origin header means no CORS headers")
	}
}

func TestParseOriginList(t *testing.T) {
	got := parseOriginList(" https://a.ts.net , https://b.ts.net ,")
	if len(got) != 2 || got[0] != "https://a.ts.net" || got[1] != "https://b.ts.net" {
		t.Fatalf("got %#v", got)
	}
	if parseOriginList("") != nil || parseOriginList("   ") != nil {
		t.Fatal("blank input should yield no origins")
	}
}
