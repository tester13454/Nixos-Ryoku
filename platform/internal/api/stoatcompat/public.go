package stoatcompat

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mst/charplatform/internal/store"
)

// Public providers feed the Explore tab with character cards from outside
// our own database. Two very different shapes hide behind one normalized
// item, so every provider translates into PublicCard and the handlers never
// touch upstream schemas directly.
//
//   - Chub.ai: unauthenticated search + card PNG download work without a key
//     (SFW only). An optional CHUB_API_TOKEN is forwarded as a bearer when
//     set, which unlocks more results.
//   - Wyvern: anonymous SFW explore search plus a full character document, no
//     card PNG anywhere. See public_wyvern.go.
//   - Character Tavern: Meilisearch behind an API key. There is no usable
//     anonymous endpoint (their index API 401s without a bearer), so this
//     provider stays dormant unless TAVERN_SEARCH_URL + TAVERN_API_KEY are
//     configured.
//   - Hubs behind bot management (JanitorAI, JannyAI) only answer a real
//     browser. The page fetches those and posts the document to
//     /discover/public/ingest; see public_ingest.go. RisuAI and Wyvern
//     publish no documented anonymous search either way.
//
// Providers that answer "Automated access not permitted" are left alone
// rather than dressed up as a browser.
//
// Legal posture: nothing upstream ever lands in our database until a user
// deliberately clones a card. Browsing only proxies thumbnails through our
// own host (same allowlist), and every imported row records its provenance
// in owner_source.
// fallbackFields are the listing fields a client sends alongside a clone so a
// card whose document cannot be read can still be imported. It is a shortcut,
// not a requirement: the server can recover the same metadata from its own
// recent-results index, the provider's listing, or the id itself.
type fallbackFields struct {
	Name        string   `json:"name"`
	Creator     string   `json:"creator"`
	Description string   `json:"description"`
	Greeting    string   `json:"greeting"`
	Tags        []string `json:"tags"`
}

// asCard converts client-sent metadata into an import, or nil when there is no
// name to import under.
func (fb fallbackFields) asCard(kind, ref string) *store.RemoteCard {
	name := strings.TrimSpace(fb.Name)
	if name == "" {
		return nil
	}
	return &store.RemoteCard{
		Name:        clampRunes(name, 120),
		Creator:     clampRunes(strings.TrimSpace(fb.Creator), 80),
		Description: strings.TrimSpace(fb.Description),
		// Not clipped: a scene cut mid-sentence reads as a complete one, and the
		// store keeps card prose whole. The prompt builder budgets it per turn.
		FirstMes:      strings.TrimSpace(fb.Greeting),
		Tags:          capTags(fb.Tags, 12),
		ContentRating: "unknown",
		OwnerSource:   kind + ":" + ref,
	}
}

// errCardGone marks an upstream 404 for one specific card. It separates "this
// card no longer exists" (say so and stop) from "the card is there but its
// document could not be read" (import it from listing metadata instead). Without
// that distinction a fallback would invent a character from a typo'd id.
var errCardGone = errors.New("card not found upstream")

// Clone failure types. The API client reduces a failed response to its `type`,
// so each outcome gets its own rather than sharing one catch-all: "the card is
// gone" and "we could not read it" are different problems with different
// advice, and a client that only sees the type can still tell them apart.
const (
	cloneTypeGone       = "CharacterUnavailable"
	cloneTypeUnreadable = "CardUnreadable"
)

type PublicCard struct {
	ID           string   `json:"id"`
	Source       string   `json:"source"`
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Creator      string   `json:"creator"`
	Tags         []string `json:"tags"`
	AvatarURL    string   `json:"avatar_url"`
	UseCount     int64    `json:"use_count"`
	SamplePrompt string   `json:"sample_prompt"`
}

// providerQuery is one searcher's intent. Every provider speaks a different
// dialect for "popular" and for tags, so the client sends the abstract form and
// each adapter translates it.
type providerQuery struct {
	Sort string // "", "popular", "new", "top"
	Tag  string
}

// normalizeProviderSort folds anything unrecognized to the default feed.
func normalizeProviderSort(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "new", "newest", "recent":
		return "new"
	case "top", "top_rated", "rated":
		return "top"
	case "popular", "trending":
		return "popular"
	default:
		return ""
	}
}

// chubSort maps the abstract order onto Chub's own sort names.
func chubSort(order string) string {
	switch normalizeProviderSort(order) {
	case "new":
		return "created_at"
	case "top":
		return "trending"
	case "popular":
		return "download_count"
	default:
		return "default"
	}
}

// wyvernSort maps onto Wyvern's explore sorts.
func wyvernSort(order string) string {
	switch normalizeProviderSort(order) {
	case "new":
		return "created_at"
	case "top":
		return "votes"
	default:
		return "popular"
	}
}

// charavaultSort maps onto the CharaVault index sorts.
func charavaultSort(order string) string {
	switch normalizeProviderSort(order) {
	case "new":
		return "date_desc"
	case "top":
		return "tokens_desc"
	default:
		return "most_downloaded"
	}
}

// chubBaseURL is overridable for tests; production is the public gateway.
func chubBaseURL() string {
	if v := strings.TrimSpace(os.Getenv("CHUB_BASE_URL")); v != "" {
		return strings.TrimRight(v, "/")
	}
	return "https://api.chub.ai"
}

func chubToken() string { return strings.TrimSpace(os.Getenv("CHUB_API_TOKEN")) }

// publicCache keeps upstream search results briefly so typing-driven search
// does not hammer someone else's free API on every keystroke. Entries live
// five minutes; the catalog underneath stays authoritative.
var publicCache = struct {
	sync.Mutex
	entries map[string]cachedPublic
}{entries: map[string]cachedPublic{}}

type cachedPublic struct {
	at    time.Time
	cards []PublicCard
}

// publicIndex remembers the cards we recently handed to a client, keyed by the
// public id. It exists so a clone can recover a card's listing fields without
// asking the client for them and without a second upstream round trip: if the
// card was on the wall a moment ago, the metadata is already here.
//
// This is the backstop that makes "visible but not clonable" impossible. The
// upstream document is still preferred; this is only used when it cannot be
// read.
var publicIndex = struct {
	sync.RWMutex
	byID  map[string]PublicCard
	order []string
}{byID: map[string]PublicCard{}}

const publicIndexMax = 800

func indexPublicCards(cards []PublicCard) {
	publicIndex.Lock()
	defer publicIndex.Unlock()
	for _, c := range cards {
		if c.ID == "" {
			continue
		}
		if _, seen := publicIndex.byID[c.ID]; !seen {
			publicIndex.order = append(publicIndex.order, c.ID)
		}
		publicIndex.byID[c.ID] = c
	}
	for len(publicIndex.order) > publicIndexMax {
		delete(publicIndex.byID, publicIndex.order[0])
		publicIndex.order = publicIndex.order[1:]
	}
}

// indexedCard returns a recently served card by its public id.
func indexedCard(id string) (PublicCard, bool) {
	publicIndex.RLock()
	defer publicIndex.RUnlock()
	c, ok := publicIndex.byID[id]
	return c, ok
}

func publicCacheGet(key string) ([]PublicCard, bool) {
	publicCache.Lock()
	defer publicCache.Unlock()
	e, ok := publicCache.entries[key]
	if !ok || time.Since(e.at) > 5*time.Minute {
		delete(publicCache.entries, key)
		return nil, false
	}
	return e.cards, true
}

func publicCachePut(key string, cards []PublicCard) {
	publicCache.Lock()
	defer publicCache.Unlock()
	if len(publicCache.entries) > 200 {
		publicCache.entries = map[string]cachedPublic{}
	}
	publicCache.entries[key] = cachedPublic{at: time.Now(), cards: cards}
}

func chubDo(ctx context.Context, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", chubBaseURL()+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "DramatisCatalog/0.1")
	req.Header.Set("Accept", "application/json")
	if tok := chubToken(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	client := &http.Client{Timeout: 15 * time.Second}
	return client.Do(req)
}

func decodeJSONBody(resp *http.Response, out any) error {
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("upstream status %d", resp.StatusCode)
	}
	dec := json.NewDecoder(io.LimitReader(resp.Body, 4<<20))
	return dec.Decode(out)
}

// searchChub queries the public catalog. nsfw=false keeps the family-safe
// slice; Chub's own flagging applies first and our content-rating gate
// applies again at clone time.
func searchChub(ctx context.Context, query string, limit, offset int, pq providerQuery) ([]PublicCard, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	path := "/search?search=" + url.QueryEscape(strings.TrimSpace(query)) +
		fmt.Sprintf("&first=%d&nsfw=false&sort=%s", limit, chubSort(pq.Sort))
	if tag := strings.TrimSpace(pq.Tag); tag != "" {
		path += "&topics=" + url.QueryEscape(tag)
	}
	if offset > 0 {
		// Chub pages with a 1-indexed page number alongside a page size.
		path += fmt.Sprintf("&page=%d", offset/limit+1)
	}
	resp, err := chubDo(ctx, path)
	if err != nil {
		return nil, err
	}
	var body struct {
		Data struct {
			Nodes []struct {
				FullPath    string   `json:"fullPath"`
				Name        string   `json:"name"`
				Description string   `json:"description"`
				Tagline     string   `json:"tagline"`
				Topics      []string `json:"topics"`
				AvatarURL   string   `json:"avatar_url"`
				NChats      int64    `json:"nChats"`
			} `json:"nodes"`
		} `json:"data"`
	}
	if err := decodeJSONBody(resp, &body); err != nil {
		return nil, err
	}
	out := make([]PublicCard, 0, len(body.Data.Nodes))
	for _, n := range body.Data.Nodes {
		if n.FullPath == "" || n.Name == "" {
			continue
		}
		creator := n.FullPath
		if i := strings.Index(creator, "/"); i > 0 {
			creator = creator[:i]
		}
		desc := strings.TrimSpace(n.Description)
		if desc == "" {
			desc = strings.TrimSpace(n.Tagline)
		}
		out = append(out, PublicCard{
			ID:          "chub:" + n.FullPath,
			Source:      "chub",
			Name:        n.Name,
			Description: desc,
			Creator:     creator,
			Tags:        n.Topics,
			AvatarURL:   n.AvatarURL,
			UseCount:    n.NChats,
		})
	}
	return out, nil
}

// tavernConfigured reports whether the optional Character Tavern credentials
// are present. Without them the provider yields nothing rather than failing.
func tavernConfigured() bool {
	return strings.TrimSpace(os.Getenv("TAVERN_SEARCH_URL")) != "" &&
		strings.TrimSpace(os.Getenv("TAVERN_API_KEY")) != ""
}

// searchTavern queries a Meilisearch-compatible Character Tavern endpoint
// when configured. The index name defaults to "cards" and is overridable.
func searchTavern(ctx context.Context, query string, limit, _ int, _ providerQuery) ([]PublicCard, error) {
	if !tavernConfigured() {
		return nil, nil
	}
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("TAVERN_SEARCH_URL")), "/")
	index := strings.TrimSpace(os.Getenv("TAVERN_INDEX"))
	if index == "" {
		index = "cards"
	}
	payload, _ := json.Marshal(map[string]any{"q": query, "limit": limit})
	req, err := http.NewRequestWithContext(ctx, "POST", base+"/indexes/"+index+"/search", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(os.Getenv("TAVERN_API_KEY")))
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	var body struct {
		Hits []struct {
			ID          string   `json:"id"`
			Name        string   `json:"name"`
			Description string   `json:"description"`
			Creator     string   `json:"creator"`
			Tags        []string `json:"tags"`
			AvatarURL   string   `json:"avatar_url"`
		} `json:"hits"`
	}
	if err := decodeJSONBody(resp, &body); err != nil {
		return nil, err
	}
	out := make([]PublicCard, 0, len(body.Hits))
	for _, h := range body.Hits {
		if h.ID == "" || h.Name == "" {
			continue
		}
		out = append(out, PublicCard{
			ID: "tavern:" + h.ID, Source: "tavern", Name: h.Name,
			Description: h.Description, Creator: h.Creator, Tags: h.Tags,
			AvatarURL: h.AvatarURL,
		})
	}
	return out, nil
}

// searchPublic merges every configured provider. One provider failing must
// not blank the others: errors are logged and the survivors render.
//
// Results are interleaved rather than concatenated. Chub answers hundreds of
// hits for any query, so appending in provider order would let it fill the
// whole grid and the other sources would never appear.
func searchPublic(ctx context.Context, log *slog.Logger, query string, limit, offset int, pq providerQuery) []PublicCard {
	key := "q=" + strings.ToLower(strings.TrimSpace(query)) +
		"&n=" + fmt.Sprint(limit) + "&o=" + fmt.Sprint(offset) +
		"&s=" + normalizeProviderSort(pq.Sort) + "&t=" + strings.ToLower(strings.TrimSpace(pq.Tag))
	if cached, ok := publicCacheGet(key); ok {
		return cached
	}
	groups := make([][]PublicCard, 0, 4)
	collect := func(name string, cards []PublicCard, err error) {
		if err != nil {
			log.Warn("stoatcompat "+name+" search", "err", err)
			return
		}
		if len(cards) > 0 {
			groups = append(groups, cards)
		}
	}
	if cards, err := searchChub(ctx, query, limit, offset, pq); err != nil {
		log.Warn("stoatcompat chub search", "err", err)
	} else {
		groups = append(groups, cards)
	}
	tavern, err := searchTavern(ctx, query, limit, offset, pq)
	collect("tavern", tavern, err)
	wyvern, err := searchWyvern(ctx, query, limit, offset, pq)
	collect("wyvern", wyvern, err)
	charavault, err := searchCharavault(ctx, query, limit, offset, pq)
	collect("charavault", charavault, err)

	// The merged page honours the caller's limit exactly. Returning more than
	// asked would overlap with the next offset page and duplicate cards in the
	// client's list.
	out := interleave(groups, min(limit, 50))
	publicCachePut(key, out)
	indexPublicCards(out)
	return out
}

// interleave round-robins across provider result sets so every configured
// source gets visible slots, then caps the merged list.
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func interleave(groups [][]PublicCard, cap int) []PublicCard {
	out := []PublicCard{}
	for round := 0; len(out) < cap; round++ {
		added := false
		for _, g := range groups {
			if round >= len(g) {
				continue
			}
			out = append(out, g[round])
			added = true
			if len(out) >= cap {
				break
			}
		}
		if !added {
			break
		}
	}
	return out
}

// chubCardDefinition downloads a card PNG (bounded) and extracts the Tavern
// V2 JSON from its tEXt "chara" chunk. PNG parsing is manual on purpose: the
// standard library exposes no text chunks, and no new dependency is worth a
// whole imaging library for thirty lines of chunk walking.
func chubCardDefinition(ctx context.Context, fullPath string) (map[string]any, error) {
	imgURL := chubBaseURL() + "/avatars/" + fullPath + "/chara_card_v2.png"
	if strings.HasPrefix(chubBaseURL(), "https://api.chub.ai") {
		imgURL = "https://avatars.charhub.io/avatars/" + fullPath + "/chara_card_v2.png"
	}
	req, err := http.NewRequestWithContext(ctx, "GET", imgURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "DramatisCatalog/0.1")
	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("chub card %s: %w", fullPath, errCardGone)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("card download status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	return extractCharaJSON(raw)
}

// extractCharaJSON walks PNG chunks for the embedded Tavern card document and
// base64-decodes its payload. PNG parsing is manual on purpose: the standard
// library exposes no text chunks, and no new dependency is worth a whole
// imaging library for chunk walking. Card spec V3 ("ccv3") wins over V2
// ("chara"), matching how readers everywhere resolve the two.
func extractCharaJSON(raw []byte) (map[string]any, error) {
	if len(raw) < 8 || string(raw[:8]) != "\x89PNG\r\n\x1a\n" {
		return nil, fmt.Errorf("not a png")
	}
	var v2, v3 []byte
	off := 8
	for off+8 <= len(raw) {
		length := int(raw[off])<<24 | int(raw[off+1])<<16 | int(raw[off+2])<<8 | int(raw[off+3])
		typ := string(raw[off+4 : off+8])
		if typ == "IEND" {
			break
		}
		if (typ == "tEXt" || typ == "iTXt") && off+8+length <= len(raw) {
			if text, key, ok := pngTextChunk(raw[off+8:off+8+length], typ == "iTXt"); ok {
				// Both keywords carry base64-encoded JSON per the card spec.
				// Other text chunks (Software, Creation Time, XMP) are not
				// base64 and must simply be ignored — never skip the chunk,
				// or the walk never advances past them.
				if decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(text))); err == nil {
					switch key {
					case "chara":
						v2 = decoded
					case "ccv3":
						v3 = decoded
					}
				}
			}
		}
		off += 8 + length + 4
		if off >= len(raw) {
			break
		}
	}
	for _, payload := range [][]byte{v3, v2} {
		if len(payload) == 0 {
			continue
		}
		var doc map[string]any
		if err := json.Unmarshal(payload, &doc); err != nil {
			return nil, fmt.Errorf("card json: %w", err)
		}
		return doc, nil
	}
	return nil, fmt.Errorf("no card chunk")
}

// pngTextChunk splits a tEXt/iTXt chunk into its keyword and text payload.
// iTXt is accepted uncompressed (compression flag 0); compressed iTXt is
// skipped because no hub we import from writes it.
func pngTextChunk(data []byte, itxt bool) ([]byte, string, bool) {
	i := bytes.IndexByte(data, 0)
	if i <= 0 {
		return nil, "", false
	}
	keyword := string(data[:i])
	rest := data[i+1:]
	if !itxt {
		return rest, keyword, true
	}
	// iTXt: compression flag, compression method, language tag, translated
	// keyword, then the text itself.
	if len(rest) < 2 || rest[0] != 0 {
		return nil, "", false
	}
	rest = rest[2:]
	for range 2 { // language tag, translated keyword
		j := bytes.IndexByte(rest, 0)
		if j < 0 {
			return nil, "", false
		}
		rest = rest[j+1:]
	}
	return rest, keyword, true
}

func strField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func strSliceField(m map[string]any, key string) []string {
	out := []string{}
	switch arr := m[key].(type) {
	case []string:
		// Documents we synthesize in memory carry []string; parsed JSON
		// carries []any.
		for _, s := range arr {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	case []any:
		for _, v := range arr {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	}
	return out
}

// proxiedAvatar rewrites a remote avatar through our allowlisted image
// proxy so browsing the catalog never hands the user's IP to a third-party
// CDN directly. Relative: the client resolves it same-origin.
func proxiedAvatar(remote string) string {
	remote = strings.TrimSpace(remote)
	if remote == "" {
		return ""
	}
	return "/api/stoat/discover/public/avatar?url=" + url.QueryEscape(remote)
}

// handlePublicList serves the Explore tab: normalized cards from every
// configured upstream provider. Local rows never appear here; this surface
// is other people's cards, and cloning is what brings one home.
func (f *Facade) handlePublicList(w http.ResponseWriter, r *http.Request) {
	if _, ok := f.sessionUser(r); !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	q := r.URL.Query()
	limit := clampLimit(q.Get("limit"), 24)
	offset := looseInt(q.Get("offset"))
	cards := searchPublic(r.Context(), f.log, q.Get("query"), limit, offset, providerQuery{
		Sort: q.Get("sort"),
		Tag:  q.Get("tag"),
	})
	out := make([]any, 0, len(cards))
	for _, c := range cards {
		out = append(out, publicCardDTO(c))
	}
	writeJSON(w, http.StatusOK, map[string]any{"characters": out})
}

// clampRunes trims a string to at most n runes without splitting a UTF-8
// sequence, so provider text can be shortened for previews.
// looseInt parses a non-negative integer, tolerating stray punctuation. The
// client's HTTP layer appends its own "?" to a path that already carries a
// query string, so the final parameter arrives as e.g. "24?". Parsing that
// strictly fails and silently pins every page to the first one.
func looseInt(v string) int {
	v = strings.TrimSpace(v)
	end := 0
	for end < len(v) && v[end] >= '0' && v[end] <= '9' {
		end++
	}
	n, err := strconv.Atoi(v[:end])
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func clampRunes(s string, n int) string {
	s = strings.TrimSpace(s)
	if n <= 0 || len(s) <= n {
		return s
	}
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return strings.TrimSpace(string(runes[:n])) + "…"
}

// handlePublicAssistedClone installs a card from a hub only a browser can
// reach. The page has already fetched the character document with the user's
// own session; it posts that document here and we import it. No provider
// credential and no provider URL ever reaches the server.
func (f *Facade) handlePublicAssistedClone(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	var req struct {
		Provider string         `json:"provider"`
		Document map[string]any `json:"document"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4<<20))
	defer r.Body.Close()
	if err := dec.Decode(&req); err != nil || req.Document == nil {
		compatErr(w, http.StatusBadRequest, "InvalidClone")
		return
	}
	if strings.ToLower(strings.TrimSpace(req.Provider)) != "janitor" {
		compatErr(w, http.StatusBadRequest, "UnknownProvider")
		return
	}
	card, usable := janitorCardFromDetail(req.Document)
	if !usable {
		compatErr(w, http.StatusBadRequest, "UnusableCard")
		return
	}
	implanted, err := f.store.ImportRemoteCard(r.Context(), u.ID, card)
	if err != nil {
		f.fail(w, "import assisted card", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": implanted.ID, "name": implanted.Name})
}

// handlePublicClone installs one upstream card into the caller's library
// with its own conversation, exactly like a local catalog clone.
func (f *Facade) handlePublicClone(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	// Fallback carries the listing fields the client already shows for this
	// card. It is a shortcut, not a requirement: the server can recover the same
	// metadata from its own recent-results index or the provider's listing.
	//
	// Trusting it is bounded: it only fills the importing user's own private
	// character, and they can already set that text through the ordinary
	// character API. It cannot publish, impersonate another account, or touch
	// anyone else's data.
	var req struct {
		ID       string         `json:"id"`
		Fallback fallbackFields `json:"fallback"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	defer r.Body.Close()
	if err := dec.Decode(&req); err != nil {
		compatErr(w, http.StatusBadRequest, "InvalidClone")
		return
	}
	ctx := r.Context()
	kind, ref, _ := strings.Cut(strings.TrimSpace(req.ID), ":")
	card, reason := f.FetchRemoteCard(ctx, kind, ref, req.ID, req.Fallback)
	if reason != "" {
		switch reason {
		case reasonUnsupported:
			compatErr(w, http.StatusBadRequest, "TavernNotSupported")
		case reasonUnknownProvider:
			compatErrReason(w, http.StatusNotFound, "UnknownProvider", "unknown_provider")
		case reasonGoneUpstream:
			compatErrReason(w, http.StatusNotFound, "UnknownCharacter", "no_longer_available")
		default:
			compatErrReason(w, http.StatusNotFound, "UnknownCharacter", reason)
		}
		return
	}
	implanted, err := f.store.ImportRemoteCard(ctx, u.ID, card)
	if err != nil {
		f.log.Warn("stoatcompat clone: import rejected", "provider", kind, "id", req.ID, "err", err)
		compatErrReason(w, http.StatusBadRequest, cloneTypeUnreadable, "unreadable_source")
		return
	}
	f.log.Debug("stoatcompat clone: installed", "provider", kind, "id", req.ID, "name", implanted.Name)
	writeJSON(w, http.StatusOK, map[string]any{"id": implanted.ID, "name": implanted.Name})
}

// mapChubCard translates a Tavern V2 document into our import shape. Only static
// card fields cross the boundary: extensions, scripts, and lorebooks stay
// upstream, because they carry executable or unbounded content this product has
// no place for.
func mapChubCard(fullPath string, doc map[string]any) store.RemoteCard {
	data, _ := doc["data"].(map[string]any)
	if data == nil {
		data = doc
	}
	// Chub puts the character prose in `persona` and leaves `description` short,
	// so an empty description falls back to it rather than reaching the model with
	// nothing. Both spellings are accepted because cards in the wild use both.
	description := strField(data, "description")
	if description == "" {
		description = strField(data, "persona", "char_persona")
	}
	return store.RemoteCard{
		Name:                    strField(data, "name", "char_name"),
		Creator:                 firstPathSegment(fullPath),
		Description:             description,
		Personality:             strField(data, "personality"),
		Scenario:                strField(data, "scenario"),
		FirstMes:                strField(data, "first_mes", "greeting"),
		MesExample:              strField(data, "mes_example", "example_dialogue"),
		AlternateGreetings:      strSliceField(data, "alternate_greetings"),
		SystemPrompt:            strField(data, "system_prompt"),
		PostHistoryInstructions: strField(data, "post_history_instructions"),
		Tags:                    strSliceField(data, "tags"),
		AvatarURL:               "https://avatars.charhub.io/avatars/" + fullPath + "/avatar.webp",
		ContentRating:           "unknown",
		OwnerSource:             "chub:" + fullPath,
	}
}

func firstPathSegment(path string) string {
	if i := strings.Index(path, "/"); i > 0 {
		return path[:i]
	}
	return path
}

// cardImportHosts is the exact set of hosts handlePublicImport will fetch a
// card from. Almost every other hub (JanitorAI, Wyvern, RisuAI, Character
// Tavern, Sakura.fm, BotBrowser) sits behind Cloudflare or an API key, so
// instead of shipping brittle per-site scrapers we let a user paste a direct
// card PNG/JSON link from a host we trust. Hosts are additive through
// PUBLIC_CARD_HOSTS for self-hosted frontsends and mirrors.
func cardImportHosts() map[string]bool {
	hosts := map[string]bool{
		"avatars.charhub.io":         true,
		"static.charactertavern.com": true,
		"charactertavern.com":        true,
		"images.janitorai.com":       true,
		"janitorai.com":              true,
		"janitor.pro":                true,
		"cdn.wyvern.chat":            true,
		"wyvern.chat":                true,
		"cdn.risuai.net":             true,
		"risuai.net":                 true,
		"api.risuai.net":             true,
	}
	for _, h := range strings.Split(os.Getenv("PUBLIC_CARD_HOSTS"), ",") {
		if h = strings.TrimSpace(strings.ToLower(h)); h != "" {
			hosts[h] = true
		}
	}
	return hosts
}

// fetchRemoteDocument retrieves a character card document from an allowlisted
// HTTPS host. PNG cards carry the spec inside a text chunk; JSON cards are the
// document itself. Bodies are bounded so a hostile host cannot stream us a
// gigabyte.
func fetchRemoteDocument(ctx context.Context, target *url.URL) (map[string]any, error) {
	if !strings.EqualFold(target.Scheme, "https") || !cardImportHosts()[strings.ToLower(target.Host)] {
		return nil, fmt.Errorf("host not allowed")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", target.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "DramatisCatalog/0.1")
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("card status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if len(raw) > 0 && string(raw[:min(8, len(raw))]) == "\x89PNG\r\n\x1a\n" {
		return extractCharaJSON(raw)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("card json: %w", err)
	}
	return doc, nil
}

// fallbackCard builds an import from whatever metadata is available when a
// provider's card file cannot be read.
//
// The ladder, best first:
//  1. the listing fields the client was already showing (sent with the request),
//  2. the in-process index of cards this server recently served,
//  3. the provider's own listing, looked up again for this id,
//  4. a name derived from the id itself.
//
// Steps 2-4 mean the client is not required for a card to be clonable: any card
// this server put on a wall can be imported, which is what makes "visible but
// not clonable" an unreachable state rather than a support ticket.
//
// It returns nil only when there is genuinely nothing, so UnknownCharacter
// keeps meaning "no such character".
// providerListingCard re-queries a provider's listing for one id. Only Wyvern
// needs it (opaque ids); the others carry their name in the id itself.
func (f *Facade) providerListingCard(ctx context.Context, kind, ref string) *store.RemoteCard {
	if kind == "wyvern" {
		return wyvernListingCard(ctx, ref)
	}
	return nil
}

// allowNameFromID gates the last rung. Deriving a name from an id is a guess,
// and it is only reasonable for a card upstream still acknowledges but whose
// document we could not parse. When upstream says the id is gone, a derived
// name would invent a character out of a typo.
func (f *Facade) fallbackCard(ctx context.Context, kind, ref string, sent fallbackFields, allowNameFromID bool) *store.RemoteCard {
	if card := sent.asCard(kind, ref); card != nil {
		return card
	}
	if c, ok := indexedCard(kind + ":" + ref); ok && strings.TrimSpace(c.Name) != "" {
		return &store.RemoteCard{
			Name:          clampRunes(c.Name, 120),
			Creator:       clampRunes(c.Creator, 80),
			Description:   strings.TrimSpace(c.Description),
			FirstMes:      strings.TrimSpace(c.SamplePrompt),
			Tags:          capTags(c.Tags, 12),
			AvatarURL:     c.AvatarURL,
			ContentRating: "unknown",
			OwnerSource:   kind + ":" + ref,
		}
	}
	if c := f.providerListingCard(ctx, kind, ref); c != nil {
		return c
	}
	if kind == "wyvern" {
		if c := wyvernListingCard(ctx, ref); c != nil {
			return c
		}
	}
	if name := deriveNameFromID(kind, ref); allowNameFromID && name != "" {
		return &store.RemoteCard{
			Name:          clampRunes(name, 120),
			ContentRating: "unknown",
			OwnerSource:   kind + ":" + ref,
		}
	}
	return nil
}

// recoverCloneCard decides what to do when a provider's card document cannot be
// used, and says why if nothing can be recovered.
//
// The order matters. Metadata the caller already had beats an upstream 404: our
// own id format could be wrong, and refusing on a 404 would break every clone at
// once rather than one card. An unrecoverable failure returns a reason the
// client can explain.
func (f *Facade) recoverCloneCard(ctx context.Context, kind, ref, fullID string, docErr error, sent fallbackFields) (*store.RemoteCard, string) {
	gone := errors.Is(docErr, errCardGone)
	if card := f.fallbackCard(ctx, kind, ref, sent, !gone); card != nil {
		if gone {
			f.log.Warn("stoatcompat clone: upstream 404, importing from known metadata",
				"provider", kind, "id", fullID)
		} else {
			f.log.Warn("stoatcompat clone: provider document unreadable, importing from metadata",
				"provider", kind, "id", fullID, "err", docErr)
		}
		return card, ""
	}
	if gone {
		f.log.Warn("stoatcompat clone: card gone upstream", "provider", kind, "id", fullID)
		return nil, "no_longer_available"
	}
	f.log.Warn("stoatcompat clone: document unreadable and no metadata to recover",
		"provider", kind, "id", fullID, "err", docErr)
	return nil, "unreadable_source"
}

// deriveNameFromID recovers a display name from the public id alone. CharaVault
// ids are "folder/creator - Name.png" and Chub ids are "creator/name-hash", so
// both carry the name. Wyvern ids are opaque, which is why that provider needs
// the lookup above.
func deriveNameFromID(kind, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	switch kind {
	case "charavault":
		_, file, ok := strings.Cut(ref, "/")
		if !ok {
			return ""
		}
		name := file
		if i := strings.LastIndex(name, "."); i > 0 {
			name = name[:i]
		}
		// Stored filenames are prefixed with the creator: "who - Name".
		if _, after, found := strings.Cut(name, " - "); found {
			name = after
		}
		return strings.TrimSpace(name)
	case "chub":
		if !strings.Contains(ref, "/") {
			return ""
		}
		parts := strings.Split(ref, "/")
		name := parts[len(parts)-1]
		// Chub slugs end in a content hash: "the-kingdoms-finest-f31659e6".
		if i := strings.LastIndex(name, "-"); i > 0 {
			tail := name[i+1:]
			if len(tail) >= 6 && isHex(tail) {
				name = name[:i]
			}
		}
		return strings.TrimSpace(strings.ReplaceAll(name, "-", " "))
	}
	return ""
}

func isHex(s string) bool {
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'f', r >= 'A' && r <= 'F':
		default:
			return false
		}
	}
	return len(s) > 0
}

// mapGenericCard translates any Tavern card document (V1 flat, V2/V3 nested)
// into our import shape. Only static card fields cross the boundary:
// extensions, scripts, and lorebooks stay upstream.
func mapGenericCard(source, avatar string, doc map[string]any) store.RemoteCard {
	data, _ := doc["data"].(map[string]any)
	if data == nil {
		data = doc
	}
	creator := strField(doc, "creator")
	if creator == "" {
		creator = source
	}
	// V1 keeps the prompt fields at the top level and nests the greeting.
	first := strField(data, "first_mes", "greeting")
	var nested map[string]any
	if n, ok := data["chatting"].(map[string]any); ok {
		nested = n
		if first == "" {
			first = strField(nested, "first_mes", "greeting")
		}
	}
	// The rest of the card's prompt material, looked for in both layouts.
	//
	// Without this, a Wyvern or CharaVault clone silently lost the example
	// dialogue and any author instructions: the greeting was extracted but the
	// fields that actually tell a model how the character speaks were not. That
	// is the same defect as dropping these columns in the store, just one layer
	// further upstream, so both halves are fixed together.
	field := func(names ...string) string {
		if v := strField(data, names...); v != "" {
			return v
		}
		if nested != nil {
			return strField(nested, names...)
		}
		return ""
	}
	return store.RemoteCard{
		Name:         strField(data, "name", "char_name"),
		Creator:      creator,
		Description:  strField(data, "description"),
		Personality:  strField(data, "personality"),
		Scenario:     strField(data, "scenario"),
		FirstMes:     first,
		MesExample:   field("mes_example", "example_dialogue", "example_messages"),
		SystemPrompt: field("system_prompt"),
		PostHistoryInstructions: field(
			"post_history_instructions", "post_history", "jailbreak",
		),
		AlternateGreetings: strSliceField(data, "alternate_greetings"),
		Tags:               strSliceField(data, "tags"),
		AvatarURL:          avatar,
		ContentRating:      "unknown",
		OwnerSource:        source,
	}
}

// handlePublicImport installs a card the user linked directly. This is the
// path for providers with no public search API: the user copies a card PNG or
// JSON link from wherever they found it and we import that, recording the
// source host as provenance.
func (f *Facade) handlePublicImport(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	var req struct {
		URL  string `json:"url"`
		Card string `json:"card"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 8<<20))
	defer r.Body.Close()
	if err := dec.Decode(&req); err != nil {
		compatErr(w, http.StatusBadRequest, "InvalidImport")
		return
	}
	ctx := r.Context()
	var doc map[string]any
	var source, avatar string
	if raw := strings.TrimSpace(req.Card); raw != "" {
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			compatErr(w, http.StatusBadRequest, "InvalidCard")
			return
		}
		source = "import:paste"
	} else {
		target, err := url.Parse(strings.TrimSpace(req.URL))
		if err != nil || target.Host == "" {
			compatErr(w, http.StatusBadRequest, "InvalidImport")
			return
		}
		if !strings.EqualFold(target.Scheme, "https") || !cardImportHosts()[strings.ToLower(target.Host)] {
			compatErr(w, http.StatusBadRequest, "HostNotAllowed")
			return
		}
		doc, err = fetchRemoteDocument(ctx, target)
		if err != nil {
			f.log.Warn("stoatcompat card import", "host", target.Host, "err", err)
			compatErr(w, http.StatusBadGateway, "CardUnreadable")
			return
		}
		source = "import:" + strings.ToLower(target.Host)
		avatar = target.String()
	}
	card := mapGenericCard(source, avatar, doc)
	if strings.TrimSpace(card.Name) == "" {
		compatErr(w, http.StatusBadRequest, "InvalidCard")
		return
	}
	implanted, err := f.store.ImportRemoteCard(ctx, u.ID, card)
	if err != nil {
		f.fail(w, "import linked card", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": implanted.ID, "name": implanted.Name})
}

// avatarProxyHosts is the exact set of remote hosts the image proxy will
// fetch from. Tests extend it via PUBLIC_AVATAR_HOSTS; production stays
// pinned to the catalog CDNs so the endpoint can never become an open
// fetch-anything proxy.
func avatarProxyHosts() map[string]bool {
	hosts := map[string]bool{
		"avatars.charhub.io": true,
		// Wyvern serves avatars from Cloudflare Images.
		"imagedelivery.net": true,
		// CharaVault previews reject non-browser clients.
		"charavault.net": true,
	}
	for _, h := range strings.Split(os.Getenv("PUBLIC_AVATAR_HOSTS"), ",") {
		if h = strings.TrimSpace(strings.ToLower(h)); h != "" {
			hosts[h] = true
		}
	}
	return hosts
}

// fetchProxiedImage retrieves one remote image with tight bounds and returns
// the buffered bytes plus content type. The caller owns allowlisting; this
// function fetches, type-checks, and caps. The body is read here rather than
// streamed to the caller: a deferred cancel would fire on return and abort the
// read that follows it.
func fetchProxiedImage(ctx context.Context, target *url.URL) (string, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", target.String(), nil)
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("User-Agent", browserUserAgent())
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("avatar status %d", resp.StatusCode)
	}
	ctype := resp.Header.Get("Content-Type")
	if !strings.HasPrefix(strings.ToLower(ctype), "image/") {
		return "", nil, fmt.Errorf("not an image: %q", ctype)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 3<<20))
	if err != nil {
		return "", nil, err
	}
	return ctype, raw, nil
}

// handlePublicAvatar proxies one allowlisted catalog image so clients never
// talk to third-party CDNs directly. Anything off-allowlist, non-HTTPS, or
// non-image is refused outright.
func (f *Facade) handlePublicAvatar(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("url")
	target, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(target.Scheme, "https") || !avatarProxyHosts()[strings.ToLower(target.Host)] {
		compatErr(w, http.StatusBadRequest, "InvalidAvatar")
		return
	}
	ctype, body, err := fetchProxiedImage(r.Context(), target)
	if err != nil {
		compatErr(w, http.StatusBadGateway, "AvatarUnreachable")
		return
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(body)
}

// Failure reasons from FetchRemoteCard. Strings rather than errors because the
// clone route maps them onto the client error vocabulary and the maintenance tool
// reports them verbatim; a typed error would only be stringified again on one of
// the two paths.
const (
	reasonUnsupported     = "provider_unsupported"
	reasonUnknownProvider = "unknown_provider"
	reasonGoneUpstream    = "no_longer_available"
)

// FetchRemoteCard reads one card from its hub by provider id, falling back to
// client metadata when the card document cannot be read.
//
// Shared with the maintenance tool that re-reads stored card text: a repair must
// go through exactly the path a clone does, or it could quietly succeed against a
// different source than the one that produced the original.
//
// Returns the card and a failure reason; the reason is empty on success.
func (f *Facade) FetchRemoteCard(ctx context.Context, kind, ref, rawID string,
	sent fallbackFields) (store.RemoteCard, string) {

	switch kind {
	case "chub":
		if doc, err := chubCardDefinition(ctx, ref); err == nil && len(doc) > 0 {
			return mapChubCard(ref, doc), ""
		} else if card, reason := f.recoverCloneCard(ctx, kind, ref, rawID, err, sent); card != nil {
			return *card, ""
		} else {
			return store.RemoteCard{}, reason
		}

	case "wyvern":
		// Wyvern serves no card PNG; the character document is the card.
		if doc, err := wyvernCardDefinition(ctx, ref); err == nil && len(doc) > 0 {
			return mapGenericCard("wyvern:"+ref, strField(doc, "avatar"), doc), ""
		} else if card, reason := f.recoverCloneCard(ctx, kind, ref, rawID, err, sent); card != nil {
			return *card, ""
		} else {
			return store.RemoteCard{}, reason
		}

	case "charavault":
		if doc, err := charavaultCardDefinition(ctx, ref); err == nil && len(doc) > 0 {
			return mapGenericCard("charavault:"+ref, charavaultPreviewURL(ref), doc), ""
		} else if card, reason := f.recoverCloneCard(ctx, kind, ref, rawID, err, sent); card != nil {
			return *card, ""
		} else {
			return store.RemoteCard{}, reason
		}

	case "tavern":
		f.log.Warn("stoatcompat card fetch: provider has no card fetch",
			"provider", kind, "id", ref)
		return store.RemoteCard{}, reasonUnsupported

	default:
		f.log.Warn("stoatcompat card fetch: unknown provider prefix", "id", rawID)
		return store.RemoteCard{}, reasonUnknownProvider
	}
}

// EmptyFallback is a nil client-supplied fallback, for callers that read a card
// from its provider rather than from a request body -- the maintenance repair
// tool, notably. Without it those callers would have to construct an unexported
// type to say "nothing to fall back on".
func EmptyFallback() fallbackFields { return fallbackFields{} }
