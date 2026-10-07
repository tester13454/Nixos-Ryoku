package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestWebAppServesIndexAtRoot(t *testing.T) {
	h := webappHandler()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("content-type = %q", ct)
	}
	if !strings.Contains(rec.Body.String(), "<html") {
		t.Fatal("index.html was not served")
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("index must not be cached, got %q", cc)
	}
}

// A client-side route must survive a page refresh.
func TestWebAppFallsBackToIndexForUnknownPaths(t *testing.T) {
	h := webappHandler()
	for _, p := range []string{"/chat", "/memory", "/import", "/nope/deep/path"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("%s: status = %d, want 200", p, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "<html") {
			t.Errorf("%s: expected the SPA shell", p)
		}
	}
}

// The SPA fallback must never shadow an API path: an unknown API route has to
// 404, not quietly return HTML that the client then fails to parse.
func TestWebAppDoesNotShadowAPIPaths(t *testing.T) {
	h := webappHandler()
	for _, p := range []string{"/api/", "/api/does-not-exist", "/v1/anything", "/healthz/x"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", p, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "<html") {
			t.Errorf("%s: API path must not return the SPA shell", p)
		}
	}
}

func TestWebAppServesAssets(t *testing.T) {
	h := webappHandler()
	req := httptest.NewRequest(http.MethodGet, "/app.js", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if len(rec.Body.Bytes()) == 0 {
		t.Fatal("app.js was empty")
	}
}

func TestWebAppRejectsNonReadMethods(t *testing.T) {
	h := webappHandler()
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		req := httptest.NewRequest(m, "/", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s: status = %d, want 405", m, rec.Code)
		}
	}
}

// ads.txt is read off the site root by ad networks. It must never fall through
// to the SPA: a 200 of HTML is read as a malformed seller declaration, which
// blocks monetisation outright rather than degrading quietly.
func TestAdsTxtIsServedAsTextOr404(t *testing.T) {
	h := webappHandler()

	t.Run("unconfigured is a 404", func(t *testing.T) {
		if strings.TrimSpace(os.Getenv("PLATFORM_ADS_TXT")) == "" {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ads.txt", nil))
			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404", rec.Code)
			}
		}
	})

	t.Run("configured is plain text", func(t *testing.T) {
		t.Setenv("PLATFORM_ADS_TXT", "google.com, pub-123, DIRECT, f08c47fec0942fa0")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ads.txt", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
			t.Fatalf("content-type = %q, want text/plain", ct)
		}
		if !strings.Contains(rec.Body.String(), "google.com") {
			t.Fatalf("body = %q", rec.Body.String())
		}
	})

	t.Run("never the app shell", func(t *testing.T) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ads.txt", nil))
		body := rec.Body.String()
		if strings.Contains(body, "<!doctype html") || strings.Contains(body, "<div id=") {
			t.Fatalf("ads.txt served the SPA shell instead of a seller declaration")
		}
	})
}
