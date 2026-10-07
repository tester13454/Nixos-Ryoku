package stoatcompat

// Client-assisted sources.
//
// Some hubs only answer a real browser: they sit behind bot management that
// hands out a clearance cookie to the browser and nothing else. Asking our
// server to fetch them is hopeless by construction, and asking the browser to
// fetch them works only when the hub's API also allows cross-origin reads.
//
// So the request flows the other way for those sources. The page calls the
// provider with the user's own session, then posts the raw upstream document
// here. This handler's whole job is to be a trust boundary, not a transport:
//
//   - It never receives a provider cookie or token. Whatever the page used
//     stays in the page; only the response body crosses over.
//   - It never fetches a URL the client supplies, so this cannot become an
//     SSRF proxy for anyone who can log in.
//   - Everything it accepts is untrusted input: size-capped, schema-checked,
//     string-clamped, and normalized into PublicCard before it is shown.
//   - Results are per-request. Nothing a client sends is cached or shared, so
//     one user's session cannot leak results into another user's grid.

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/mst/charplatform/internal/store"
)

// ingestProviders lists the upstream shapes we can normalize from a payload
// the browser fetched. Adding a hub that speaks one of these dialects is a
// one-line entry here.
var ingestProviders = map[string]func(map[string]any) []PublicCard{
	"janitor": parseJanitorHampter,
}

// handlePublicIngest normalizes a provider payload fetched by the client.
func (f *Facade) handlePublicIngest(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	var req struct {
		Provider string         `json:"provider"`
		Query    string         `json:"query"`
		Limit    int            `json:"limit"`
		Payload  map[string]any `json:"payload"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4<<20))
	defer r.Body.Close()
	if err := dec.Decode(&req); err != nil {
		compatErr(w, http.StatusBadRequest, "InvalidIngest")
		return
	}
	provider := strings.ToLower(strings.TrimSpace(req.Provider))
	parse, known := ingestProviders[provider]
	if !known || req.Payload == nil {
		compatErr(w, http.StatusBadRequest, "UnknownProvider")
		return
	}
	limit := req.Limit
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	cards := parse(req.Payload)
	if len(cards) > limit {
		cards = cards[:limit]
	}
	out := make([]any, 0, len(cards))
	for _, c := range cards {
		prompts := []string{}
		if strings.TrimSpace(c.SamplePrompt) != "" {
			prompts = append(prompts, c.SamplePrompt)
		}
		out = append(out, map[string]any{
			"id":          c.ID,
			"source":      c.Source,
			"name":        c.Name,
			"description": clampRunes(c.Description, 400),
			"creator":     c.Creator,
			"tags":        c.Tags,
			// Avatars from client-fetched payloads are proxied exactly like
			// server-fetched ones, so browsing still never leaks the user's IP
			// to a third-party CDN.
			"avatar_url":     proxiedAvatar(c.AvatarURL),
			"use_count":      c.UseCount,
			"sample_prompts": prompts,
		})
	}
	f.log.Info("stoatcompat client ingest", "provider", provider, "user", u.ID, "cards", len(out))
	writeJSON(w, http.StatusOK, map[string]any{"characters": out})
}

// parseJanitorHampter normalizes JanitorAI's public character feed. Janitor
// inverts two field names relative to the card spec: `description` is the
// public blurb while `personality` holds the real definition, so the blurb is
// what the grid shows and the definition stays out of the listing entirely.
func parseJanitorHampter(payload map[string]any) []PublicCard {
	rows, _ := payload["data"].([]any)
	out := make([]PublicCard, 0, len(rows))
	for _, row := range rows {
		hit, ok := row.(map[string]any)
		if !ok {
			continue
		}
		id := strField(hit, "id", "character_id", "_id")
		name := strField(hit, "chat_name", "name")
		if id == "" || name == "" {
			continue
		}
		// Explicit characters are filtered out here rather than trusted from
		// the client: our own gate is the only one that counts.
		if isExplicit(hit) {
			continue
		}
		avatar := strField(hit, "raw_avatar", "avatar")
		if avatar != "" && !strings.HasPrefix(avatar, "http") {
			avatar = "https://ella.janitorai.com/bot-avatars/" + avatar
		}
		var chats int64
		if stats, ok := hit["stats"].(map[string]any); ok {
			if v, ok := stats["chat"].(float64); ok {
				chats = int64(v)
			}
		}
		out = append(out, PublicCard{
			ID:          "janitor:" + id,
			Source:      "janitor",
			Name:        name,
			Description: strField(hit, "description", "tagline"),
			Creator:     strField(hit, "creator_name"),
			Tags:        janitorTags(hit),
			AvatarURL:   avatar,
			UseCount:    chats,
		})
	}
	return out
}

// janitorTags flattens both tag shapes Janitor returns: objects in `tags` and
// plain strings in `custom_tags`.
func janitorTags(hit map[string]any) []string {
	out := []string{}
	if arr, ok := hit["tags"].([]any); ok {
		for _, t := range arr {
			switch v := t.(type) {
			case string:
				if s := strings.TrimSpace(v); s != "" {
					out = append(out, s)
				}
			case map[string]any:
				if s := strField(v, "name", "title"); s != "" {
					out = append(out, s)
				}
			}
		}
	}
	for _, s := range strSliceField(hit, "custom_tags") {
		out = append(out, s)
	}
	if len(out) > 12 {
		out = out[:12]
	}
	return out
}

// isExplicit reports whether an upstream row is flagged adult. Providers label
// this inconsistently, so every spelling we have seen is checked.
func isExplicit(hit map[string]any) bool {
	for _, key := range []string{"is_nsfw", "isNsfw", "nsfw", "is_explicit"} {
		switch v := hit[key].(type) {
		case bool:
			if v {
				return true
			}
		case float64:
			if v != 0 {
				return true
			}
		}
	}
	return false
}

// janitorCardFromDetail turns a client-fetched Janitor character document into
// our import shape, honouring the inverted field names. The blub/definition
// swap is the whole reason this is not just mapGenericCard.
func janitorCardFromDetail(doc map[string]any) (store.RemoteCard, bool) {
	name := strField(doc, "chat_name", "name")
	if name == "" || isExplicit(doc) {
		return store.RemoteCard{}, false
	}
	personality := strField(doc, "personality")
	// Janitor calls the public blurb `description` and the real definition
	// `personality`; a card wants the definition in `description`.
	description := personality
	blurb := strField(doc, "description", "tagline")
	if description == "" {
		description = blurb
	}
	avatar := strField(doc, "raw_avatar", "avatar")
	if avatar != "" && !strings.HasPrefix(avatar, "http") {
		avatar = "https://ella.janitorai.com/bot-avatars/" + avatar
	}
	return store.RemoteCard{
		Name:                    name,
		Creator:                 strField(doc, "creator_name"),
		Description:             description,
		Personality:             blurb,
		Scenario:                strField(doc, "scenario"),
		FirstMes:                strField(doc, "first_message", "first_mes", "greeting"),
		MesExample:              strField(doc, "mes_example", "example_dialogue"),
		AlternateGreetings:      strSliceField(doc, "alternate_greetings"),
		SystemPrompt:            strField(doc, "system_prompt"),
		PostHistoryInstructions: strField(doc, "post_history_instructions"),
		Tags:                    janitorTags(doc),
		AvatarURL:               avatar,
		ContentRating:           "unknown",
		OwnerSource:             "janitor:" + strField(doc, "id", "character_id"),
	}, true
}
