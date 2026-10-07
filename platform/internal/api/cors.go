package api

// CORS.
//
// The first-party web client and the in-SillyTavern panel both run in a browser
// on a different origin from the API, and both send `Authorization`, which makes
// every call preflighted. Without an OPTIONS handler Go's ServeMux answers 405
// and the client sees nothing at all.
//
// The allowlist is explicit and default-empty. A wildcard origin would let any
// site on the user's machine drive the platform with a token it somehow
// obtained; the panel only ever needs its own origin.
//
// Loopback needs no TLS: Chrome and Firefox both treat http://127.0.0.1 as a
// secure context, so fetching the platform from an https SillyTavern page is
// not blocked as mixed content.

import (
	"net/http"
	"strings"
)

// corsMiddleware answers preflights and stamps the allow headers for allowed
// origins. Requests with no Origin header (curl, SillyTavern's own server-side
// fetch) pass through untouched.
func corsMiddleware(allowed []string, next http.Handler) http.Handler {
	set := make(map[string]bool, len(allowed))
	for _, o := range allowed {
		if o = strings.TrimRight(strings.TrimSpace(o), "/"); o != "" {
			set[o] = true
		}
	}
	// len==0 means "no browser origins allowed", which is the safe default for
	// a loopback-only deployment.
	enabled := len(set) > 0

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := strings.TrimRight(r.Header.Get("Origin"), "/")
		ok := enabled && origin != "" && set[origin]

		if ok {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
			h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			h.Set("Access-Control-Max-Age", "600")
			// The response varies by Origin, so a shared cache must not serve
			// one origin's allow header to another.
			h.Add("Vary", "Origin")
		}

		if r.Method == http.MethodOptions {
			if !ok {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// parseOriginList splits a comma-separated origin allowlist.
func parseOriginList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
