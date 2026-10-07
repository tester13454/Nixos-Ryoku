# Embedded web app (Phase 4)

These three files are the canonical source of the first-party web app. They are
`go:embed`ed and served by this package on the same origin as the API.

Keeping them here rather than in a top-level `files/` directory is deliberate:
`go:embed` needs them inside the package at compile time, and a second copy
elsewhere would drift from the one that actually ships.

Served from `/`, with `/api/*` and `/v1/*` deliberately excluded from the SPA
fallback so an unknown API path 404s instead of quietly returning HTML.

Same-origin is the point: the app calls the API with relative paths and needs no
CORS allowlist entry, because a same-origin request is never preflighted.
