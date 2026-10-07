package api

// Static asset serving for the first-party web app (Phase 4).
//
// The app is served by this process on the same origin as the API, which is
// the whole reason it needs no CORS: a same-origin request is never preflighted.
// That is safer than an allowlist because there is no second origin to reason
// about at all.
//
// Assets are embedded at build time, so the binary stays self-contained and the
// app works with no network access beyond this listener.
//
// Routes are registered on a prefix because the app calls the API with relative
// paths like /api/me/usage -- it must not assume it is mounted at /.

import (
	"embed"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
)

//go:embed webapp
var webappFS embed.FS

// webappDir overrides the embedded app when PLATFORM_WEBAPP_DIR points at a
// directory (the NixOS module sets it to the built frontend package). This
// keeps generated bundles out of the repository: the embedded copy is only a
// fallback for bare `go run` development.
func webappRoot() fs.FS {
	if dir := strings.TrimSpace(os.Getenv("PLATFORM_WEBAPP_DIR")); dir != "" {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return os.DirFS(dir)
		}
	}
	sub, err := fs.Sub(webappFS, "webapp")
	if err != nil {
		// Only reachable if the embed directive and this path disagree, which
		// is a build-time mistake rather than a runtime condition.
		panic("api: embedded webapp missing: " + err.Error())
	}
	return sub
}

// webappHandler serves the embedded single-page app.
//
// Every unmatched GET falls back to index.html so client-side routes survive a
// page refresh, but /api/* and /v1/* are excluded: an unknown API path must 404
// as JSON rather than silently returning HTML, which would turn a client bug
// into a confusing parse error.
func webappHandler() http.Handler {
	sub := webappRoot()
	files := http.FileServer(http.FS(sub))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Never shadow the API. This is checked before the method test because
		// it is the more specific rule: an unknown /api/ path is a missing route
		// (404) whatever verb it was called with, not a verb problem on the SPA.
		if strings.HasPrefix(r.URL.Path, "/api/") ||
			strings.HasPrefix(r.URL.Path, "/v1/") ||
			strings.HasPrefix(r.URL.Path, "/healthz") {
			http.NotFound(w, r)
			return
		}
		// ads.txt is read by ad networks from the site root and must be plain
		// text. Letting it fall through to the SPA returned the app shell with a
		// 200, which is worse than a 404: a network fetches it, sees HTML, and
		// treats the site's seller declarations as malformed. Serve the
		// configured list, or 404 when there is none.
		if r.URL.Path == "/ads.txt" {
			body := strings.TrimSpace(os.Getenv("PLATFORM_ADS_TXT"))
			if body == "" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Cache-Control", "public, max-age=3600")
			w.Write([]byte(body + "\n"))
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		clean := path.Clean("/" + strings.TrimPrefix(r.URL.Path, "/"))
		if clean == "/" {
			serveIndex(w, r, sub)
			return
		}
		if f, err := sub.Open(strings.TrimPrefix(clean, "/")); err == nil {
			f.Close()
			// Hashed assets can be cached hard; index.html must not be.
			if strings.HasPrefix(clean, "/assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			r.URL.Path = clean
			files.ServeHTTP(w, r)
			return
		}
		// Unknown path: hand it to the SPA router.
		serveIndex(w, r, sub)
	})
}

func serveIndex(w http.ResponseWriter, r *http.Request, sub fs.FS) {
	b, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		http.Error(w, "app not built", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	w.Write(b)
}
