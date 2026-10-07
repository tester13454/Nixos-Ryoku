package stoatcompat

// Wyvern (wyvern.chat) is the one large hub that serves a real, anonymous,
// CORS-free JSON API to ordinary clients: its explore search answers a plain
// GET and the character endpoint returns the full card fields inline. There is
// no card PNG anywhere on the site, so the detail document is mapped straight
// into our import shape.
//
// We deliberately do not fake a browser identity to reach providers that
// answer "Automated access not permitted" (CharaVault does). A source that
// refuses automated clients is not ours to talk to; Wyvern is happy to serve
// us, and the client-assisted bridge in public_ingest.go covers the hubs that
// only answer a real browser.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/mst/charplatform/internal/store"
)

// wyvernBaseURL is overridable for tests. Setting WYVERN_BASE_URL to "none"
// switches the provider off for a deployment that does not want it.
func wyvernBaseURL() string {
	v := strings.TrimSpace(os.Getenv("WYVERN_BASE_URL"))
	if strings.EqualFold(v, "none") || strings.EqualFold(v, "off") {
		return ""
	}
	if v != "" {
		return strings.TrimRight(v, "/")
	}
	return "https://api.wyvern.chat"
}

// wyvernFetch performs one bounded GET against the Wyvern API.
func wyvernFetch(ctx context.Context, path string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", wyvernBaseURL()+path, nil)
	if err != nil {
		return err
	}
	// Wyvern serves anonymous clients happily; identify ourselves honestly.
	req.Header.Set("User-Agent", "DramatisCatalog/0.1")
	req.Header.Set("Accept", "application/json")
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("wyvern %s: %w", path, errCardGone)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("wyvern status %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
}

// wyvernAvatar normalizes Wyvern's image references. Bare sources need the
// Cloudflare Images delivery prefix; full URLs pass through.
func wyvernAvatar(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		return raw
	}
	return "https://imagedelivery.net/Dv4koOwHQU3XnXLqtl0aVQ/" + raw + "/public"
}

// searchWyvern queries the SFW explore feed. rating=none is appended so an
// unauthenticated request cannot pull explicit cards into the grid.
func searchWyvern(ctx context.Context, query string, limit, offset int, pq providerQuery) ([]PublicCard, error) {
	base := wyvernBaseURL()
	if base == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	// Wyvern pages 1-indexed.
	page := offset/limit + 1
	path := fmt.Sprintf("/exploreSearch/characters?limit=%d&page=%d&rating=none&sort=%s", limit, page, wyvernSort(pq.Sort))
	if tag := strings.TrimSpace(pq.Tag); tag != "" {
		path += "&tags=" + url.QueryEscape(tag)
	}
	if q := strings.TrimSpace(query); q != "" {
		path += "&q=" + url.QueryEscape(q)
	}
	var body struct {
		Results []struct {
			ID          string `json:"_id"`
			Name        string `json:"name"`
			ChatName    string `json:"chat_name"`
			Description string `json:"description"`
			Tagline     string `json:"tagline"`
			Avatar      string `json:"avatar"`
			Tags        []string
			Creator     struct {
				Username string `json:"username"`
			} `json:"creator"`
			CommunityTags []string `json:"community_tags"`
			Statistics    struct {
				Likes    int64 `json:"likes"`
				Messages int64 `json:"messages"`
				Views    int64 `json:"views"`
			} `json:"statistics_record"`
		} `json:"results"`
	}
	// Tags arrive as a heterogeneous array; decode it loosely.
	if err := wyvernFetch(ctx, path, &body); err != nil {
		return nil, err
	}
	out := make([]PublicCard, 0, len(body.Results))
	for _, r := range body.Results {
		id := strings.TrimSpace(r.ID)
		if id == "" {
			continue
		}
		name := strings.TrimSpace(r.ChatName)
		if name == "" {
			name = strings.TrimSpace(r.Name)
		}
		if name == "" {
			continue
		}
		desc := strings.TrimSpace(r.Description)
		if desc == "" {
			desc = strings.TrimSpace(r.Tagline)
		}
		tags := append([]string{}, r.CommunityTags...)
		out = append(out, PublicCard{
			ID:          "wyvern:" + id,
			Source:      "wyvern",
			Name:        name,
			Description: desc,
			Creator:     strings.TrimSpace(r.Creator.Username),
			Tags:        tags,
			AvatarURL:   wyvernAvatar(r.Avatar),
			UseCount:    r.Statistics.Messages,
		})
	}
	return out, nil
}

// wyvernCharacter fetches one character document.
func wyvernCharacter(ctx context.Context, id string) (map[string]any, error) {
	var doc map[string]any
	if err := wyvernFetch(ctx, "/characters/"+url.PathEscape(id), &doc); err != nil {
		return nil, err
	}
	return doc, nil
}

// wyvernCardDefinition maps a Wyvern character document onto the Tavern card
// shape the rest of the importer speaks. Wyvern ships no PNG, so this
// synthesized document is the card.
func wyvernCardDefinition(ctx context.Context, id string) (map[string]any, error) {
	doc, err := wyvernCharacter(ctx, id)
	if err != nil {
		return nil, err
	}
	name := strField(doc, "chat_name", "name")
	if name == "" {
		return nil, fmt.Errorf("wyvern card has no name")
	}
	data := map[string]any{
		"name":          name,
		"description":   strField(doc, "description"),
		"personality":   strField(doc, "personality"),
		"scenario":      strField(doc, "scenario"),
		"first_mes":     strField(doc, "first_mes", "first_message"),
		"mes_example":   strField(doc, "mes_example"),
		"creator_notes": strField(doc, "creator_notes", "character_note"),
		"tags":          wyvernTags(doc),
	}
	// The portrait is carried at the top level, where the importer reads it:
	// Wyvern ships no card image, so losing it here is what left every imported
	// Wyvern character faceless in the server rail.
	return map[string]any{
		"spec":         "chara_card_v2",
		"spec_version": "2.0",
		"avatar":       wyvernAvatar(strField(doc, "avatar")),
		"data":         data,
	}, nil
}

// wyvernListingCard finds a character in Wyvern's explore feed by id. Wyvern
// ids are opaque, so a card whose detail document cannot be read can still be
// imported from the listing. The walk is bounded: this is a recovery path, not
// a crawler.
func wyvernListingCard(ctx context.Context, id string) *store.RemoteCard {
	if strings.TrimSpace(id) == "" {
		return nil
	}
	const maxPages = 5
	for page := 1; page <= maxPages; page++ {
		var body struct {
			Results []struct {
				ID            string   `json:"_id"`
				ChatName      string   `json:"chat_name"`
				Name          string   `json:"name"`
				Description   string   `json:"description"`
				Avatar        string   `json:"avatar"`
				CommunityTags []string `json:"community_tags"`
				Creator       struct {
					Username string `json:"username"`
				} `json:"creator"`
			} `json:"results"`
		}
		path := fmt.Sprintf("/exploreSearch/characters?limit=48&page=%d&rating=none&sort=popular", page)
		if err := wyvernFetch(ctx, path, &body); err != nil {
			return nil
		}
		if len(body.Results) == 0 {
			return nil
		}
		for _, r := range body.Results {
			if r.ID != id {
				continue
			}
			name := strings.TrimSpace(r.ChatName)
			if name == "" {
				name = strings.TrimSpace(r.Name)
			}
			if name == "" {
				return nil
			}
			return &store.RemoteCard{
				Name:          clampRunes(name, 120),
				Creator:       clampRunes(strings.TrimSpace(r.Creator.Username), 80),
				Description:   strings.TrimSpace(r.Description),
				Tags:          capTags(r.CommunityTags, 12),
				AvatarURL:     wyvernAvatar(r.Avatar),
				ContentRating: "unknown",
				OwnerSource:   "wyvern:" + id,
			}
		}
	}
	return nil
}

// wyvernTags pulls tags out of whichever shape the document used.
func wyvernTags(doc map[string]any) []string {
	out := []string{}
	for _, key := range []string{"tags", "community_tags"} {
		arr, ok := doc[key].([]any)
		if !ok {
			continue
		}
		for _, v := range arr {
			switch t := v.(type) {
			case string:
				if s := strings.TrimSpace(t); s != "" {
					out = append(out, s)
				}
			case map[string]any:
				if s := strField(t, "name", "title"); s != "" {
					out = append(out, s)
				}
			}
		}
	}
	if len(out) > 12 {
		out = out[:12]
	}
	return out
}
