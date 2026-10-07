package stoatcompat

import (
	"context"
	"fmt"
	"hash/fnv"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mst/charplatform/internal/domain"
)

// handleServerMembers answers the client's member sync with the room owner's
// view of the server: the caller plus every participating character-user.
// The wire shape carries both sides because the client's hydrator inserts
// users and memberships in one pass.
func (f *Facade) handleServerMembers(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	ctx := r.Context()
	charID, err := f.store.PlatformIDByCompatID(ctx, "server", r.PathValue("id"))
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownServer")
		return
	}
	char, err := f.store.CharacterForUser(ctx, u.ID, charID)
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownServer")
		return
	}
	selfDTO, self, err := f.selfDTO(ctx, u)
	if err != nil {
		f.fail(w, "user compat id", err)
		return
	}
	srv := r.PathValue("id")
	joined := f.now().UTC().Format(time.RFC3339)
	users := []any{selfDTO}
	members := []any{map[string]any{
		"_id":       map[string]any{"server": srv, "user": self},
		"joined_at": joined,
	}}
	convs, err := f.store.Conversations(ctx, u.ID, 200)
	if err != nil {
		f.fail(w, "list conversations", err)
		return
	}
	seen := map[string]bool{char.ID: true}
	add := func(id string) {
		if seen[id] {
			return
		}
		seen[id] = true
		c, err := f.store.CharacterForUser(ctx, u.ID, id)
		if err != nil {
			return
		}
		dto, cu, err := f.charUserDTO(ctx, self, *c)
		if err != nil {
			return
		}
		users = append(users, dto)
		members = append(members, map[string]any{
			"_id":       map[string]any{"server": srv, "user": cu},
			"joined_at": joined,
		})
	}
	for _, c := range convs {
		ids := c.CharacterIDs
		if c.Kind != domain.ConversationGroup && c.CharacterID != nil {
			ids = []string{*c.CharacterID}
		}
		hit := false
		for _, id := range ids {
			if id == char.ID {
				hit = true
				break
			}
		}
		if !hit {
			continue
		}
		for _, id := range ids {
			add(id)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": members, "users": users})
}

// handleDefaultAvatar serves a deterministic placeholder portrait: the
// account's initial on a stable hue. Nobody uploads avatars (no file
// backend), so every user and character-user resolves here instead of
// producing broken images across the client.
//
// Deliberately unauthenticated: browsers load avatars through <img> tags,
// which cannot attach the session header. The URL itself is the capability —
// a 26-character unguessable id naming a username initial — and names are
// recorded only when projected to an authenticated session, so nothing here
// is enumerable without already knowing the id.
func (f *Facade) handleDefaultAvatar(w http.ResponseWriter, r *http.Request) {
	name := f.avatarName(r.PathValue("id"))
	initial := "?"
	if name != "" {
		initial = strings.ToUpper(string([]rune(name)[0]))
	}
	initial = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(initial)
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	hue := h.Sum32() % 360
	svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="128" height="128">`+
		`<rect width="128" height="128" fill="hsl(%d,45%%,38%%)"/>`+
		`<text x="64" y="84" font-family="system-ui,sans-serif" font-size="64" font-weight="600" fill="white" text-anchor="middle">%s</text></svg>`,
		hue, initial)
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write([]byte(svg))
}

// handleAsset serves one avatar image. The client resolves every File to
// {autumn}/{tag}/{id}, so this endpoint is the only place a character's stored
// portrait can be honoured: serving generated initials here is what made every
// server in the rail read as a bare letter. Real portraits are preferred, and
// the generated initial remains the fallback.
//
// Unauthenticated for the same reason as handleDefaultAvatar: <img> cannot
// carry the session header.
func (f *Facade) handleAsset(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("tag") != "avatars" {
		compatErr(w, http.StatusNotFound, "UnknownEndpoint")
		return
	}
	id := r.PathValue("id")
	if img, ctype, ok := f.portraitFor(r.Context(), id); ok {
		w.Header().Set("Content-Type", ctype)
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(img)
		return
	}
	f.handleDefaultAvatar(w, r)
}

// portraitFor resolves an avatar compat id to its owner and, when that owner
// has a portrait from a source we trust, fetches it. Everything is inlined here
// so a caller gets an image in one request.
func (f *Facade) portraitFor(ctx context.Context, compatID string) ([]byte, string, bool) {
	if compatID == "" {
		return nil, "", false
	}
	// Serve from memory when we have it: this endpoint runs once per rail icon
	// per page load, and a miss costs a request to a provider CDN.
	f.portraitCacheMu.Lock()
	hit, ok := f.portraitCache[compatID]
	f.portraitCacheMu.Unlock()
	if ok && time.Since(hit.at) < portraitCacheTTL {
		return hit.raw, hit.ctype, true
	}

	remote := f.remoteAvatarFor(ctx, compatID)
	if remote == "" {
		return nil, "", false
	}
	target, err := url.Parse(remote)
	if err != nil || !strings.EqualFold(target.Scheme, "https") || !avatarProxyHosts()[strings.ToLower(target.Host)] {
		return nil, "", false
	}
	ctype, raw, err := fetchProxiedImage(ctx, target)
	if err != nil {
		return nil, "", false
	}
	f.portraitCacheMu.Lock()
	if f.portraitCache == nil {
		f.portraitCache = map[string]portraitEntry{}
	}
	// Bounded: a deployment with many imported characters should not grow this
	// without limit. Dropping the whole map at the cap is crude but cheap, and
	// portraits are refetchable.
	if len(f.portraitCache) >= portraitCacheMax {
		f.portraitCache = map[string]portraitEntry{}
	}
	f.portraitCache[compatID] = portraitEntry{ctype: ctype, raw: raw, at: time.Now()}
	f.portraitCacheMu.Unlock()
	return raw, ctype, true
}

const (
	portraitCacheTTL = 30 * time.Minute
	portraitCacheMax = 512
)

// remoteAvatarFor looks a portrait up in the cached index, refreshing it when it
// is empty or a little stale. The index is small and changes only on import, so
// a short TTL keeps a freshly imported character from showing initials until
// the next restart.
func (f *Facade) remoteAvatarFor(ctx context.Context, compatID string) string {
	f.remoteAvatarsMu.Lock()
	if len(f.remoteAvatars) == 0 || time.Since(f.remoteAvatarsAt) > time.Minute {
		index, err := f.store.PublicAvatarURLs(ctx)
		if err != nil {
			f.log.Debug("stoatcompat portrait index", "err", err)
		} else {
			f.remoteAvatars = index
			f.remoteAvatarsAt = time.Now()
		}
	}
	remote := f.remoteAvatars[compatID]
	f.remoteAvatarsMu.Unlock()
	return remote
}

// portraitFor resolves an avatar compat id to its owner and, when that owner
// has a portrait from a source we trust, fetches it. Everything is inlined here
// so a caller gets an image in one request.
// handleUnknown answers every unmapped facade path with a JSON 404. Without
// this, unknown /api/stoat paths fall through to the SPA fallback and come
// back as HTML, which the client's typed fetch layer cannot parse — a client
// bug would surface as a confusing rendering failure instead of a typed
// error with a path in the access log.
func (f *Facade) handleUnknown(w http.ResponseWriter, r *http.Request) {
	compatErr(w, http.StatusNotFound, "UnknownEndpoint")
}
