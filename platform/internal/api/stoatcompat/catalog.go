package stoatcompat

import (
	"encoding/json"
	"net/http"
	"strings"
)

// handleCatalogList serves the public character catalog for the fork's
// discovery page. Only rows the owner published as public, discoverable, and
// approved appear; everything else is invisible here regardless of id.
func (f *Facade) handleCatalogList(w http.ResponseWriter, r *http.Request) {
	if _, ok := f.sessionUser(r); !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	var tags []string
	if raw := strings.TrimSpace(q.Get("tags")); raw != "" {
		tags = strings.Split(raw, ",")
	}
	// Mature and explicit rows never surface here: this client has no age
	// verification, so the safe-ratings gate stays closed regardless of the
	// row's approval state.
	chars, err := f.store.ListPublicCharacters(ctx, strings.TrimSpace(q.Get("query")), tags, false, 100)
	if err != nil {
		f.fail(w, "list catalog", err)
		return
	}
	out := make([]any, 0, len(chars))
	for _, c := range chars {
		id, err := f.store.CompatID(ctx, "catalog", c.ID, f.now())
		if err != nil {
			f.fail(w, "catalog compat id", err)
			return
		}
		out = append(out, map[string]any{
			"id":             id,
			"source":         "local",
			"name":           c.Name,
			"description":    c.Description,
			"creator":        c.Creator,
			"tags":           c.Tags,
			"avatar_url":     proxiedAvatar(c.AvatarURL),
			"use_count":      c.UseCount,
			"sample_prompts": c.SamplePrompts,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"characters": out})
}

// handleCatalogClone copies a public character into the caller's own library
// so it appears as a server after the next Ready. The store re-checks the
// public/approved gate, so resolving another user's private id here fails
// closed.
func (f *Facade) handleCatalogClone(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	ctx := r.Context()
	// Both failures below used to be a bare 404 with nothing logged, so a
	// catalog card that could not be cloned was indistinguishable from a
	// provider card with unreadable artwork — and untraceable after the fact.
	platformID, err := f.store.PlatformIDByCompatID(ctx, "catalog", r.PathValue("id"))
	if err != nil {
		f.log.Warn("stoatcompat catalog clone: id not resolvable",
			"id", r.PathValue("id"), "user", u.ID, "err", err)
		compatErrReason(w, http.StatusNotFound, cloneTypeGone, "no_longer_available")
		return
	}
	copy, err := f.store.ClonePublicCharacter(ctx, u.ID, platformID)
	if err != nil {
		// The store re-checks the public/approved gate, so this is either a
		// row that stopped being public or one the caller may not copy.
		f.log.Warn("stoatcompat catalog clone: refused by store",
			"character", platformID, "user", u.ID, "err", err)
		compatErrReason(w, http.StatusNotFound, cloneTypeGone, "no_longer_available")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": copy.ID, "name": copy.Name})
}

// handleCharacterPublish sets the catalog visibility of one owned character.
// Publishing is what moves a character from the private library into the
// public catalog (subject to the store's approval gate); unpublishing pulls
// it back. Only the owner can change this.
func (f *Facade) handleCharacterPublish(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	var req struct {
		Visibility    string   `json:"visibility"`
		SamplePrompts []string `json:"sample_prompts"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	defer r.Body.Close()
	if err := dec.Decode(&req); err != nil {
		compatErr(w, http.StatusBadRequest, "InvalidPublish")
		return
	}
	ctx := r.Context()
	charID := r.PathValue("id")
	// The path carries a character-user compat id (the only character handle
	// the client holds); resolve it within the caller's library.
	platformID, err := f.store.PlatformIDByCompatID(ctx, "character-user", charID)
	if err != nil {
		// Fall back to a raw platform id for API-driven publishing scripts.
		platformID = strings.TrimSpace(charID)
	}
	c, err := f.store.PublishCharacter(ctx, u.ID, platformID, req.Visibility, req.SamplePrompts)
	if err != nil {
		// Deliberately a 404 outward (no ownership oracle), but the real
		// cause belongs in the server log for operators.
		f.log.Warn("stoatcompat publish", "err", err)
		compatErr(w, http.StatusNotFound, "UnknownCharacter")
		return
	}
	// Publish fee (ToS §13, roster #5): publishing to the public
	// Discover catalog costs 15 coins. Private/unlisted publishes are
	// free; the fee fires only when the card actually went public.
	if c.Visibility == "public" && c.Discoverable {
		if _, perr := f.store.DebitCoins(ctx, u.ID, 15, "Discover publish: "+c.Name,
			"subscription", "B", 1.0, nil); perr != nil {
			// Cannot afford the fee: the publish is rolled back to
			// private rather than left half-published. The card stays
			// owned; the owner can publish when they have the coins.
			if _, rerr := f.store.PublishCharacter(ctx, u.ID, platformID, "private", req.SamplePrompts); rerr != nil {
				f.log.Error("publish fee rollback", "err", rerr)
			}
			compatErr(w, http.StatusPaymentRequired, "PublishFeeRequired")
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": charID, "visibility": c.Visibility, "discovery_state": c.DiscoveryState,
	})
}
