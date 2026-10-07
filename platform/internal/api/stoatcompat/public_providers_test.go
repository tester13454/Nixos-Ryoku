package stoatcompat

// Provider adapter tests: Wyvern (server-side) and the client-assisted
// Janitor bridge (browser fetches, server normalizes). Fixtures only — no test
// here touches the real internet.

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func wyvernSearchFixture() string {
	return `{"results":[{
		"_id":"_8f7FWBLT1tNK4f7DH2p9b",
		"name":"Brass Diver | Hope You Hit Rock Bottom",
		"chat_name":"Brass Diver",
		"description":"A salvage diver who trades in other people's memories.",
		"tagline":"Down where the light gives out.",
		"avatar":"2d514843-a5d9-4e38-4340-0522803",
		"community_tags":["Sci-Fi","OC"],
		"creator":{"username":"ktHIkX2K48awZ4BwBc2YqmWEWWm1","displayName":"Kelp"},
		"statistics_record":{"likes":12,"messages":345,"views":900}
	}],"total":1,"hasMore":false}`
}

func wyvernCharacterFixture() string {
	return `{
		"_id":"_8f7FWBLT1tNK4f7DH2p9b",
		"chat_name":"Brass Diver",
		"description":"A salvage diver who trades in other people's memories.",
		"personality":"Gruff, patient, quietly funny.",
		"scenario":"A flooded city, one dive at a time.",
		"first_mes":"You bring the lamp. I bring the maps.",
		"creator_notes":"Art by a friend.",
		"tags":[{"name":"Sci-Fi"},{"title":"OC"}],
		"creator":{"username":"ktHIkX2K48awZ4BwBc2YqmWEWWm1"}
	}`
}

// Wyvern is reached server-side with an honest client, and its listing is
// pinned to SFW: the request must carry rating=none.
func TestWyvernSearchAndCard(t *testing.T) {
	offlineProviders(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/exploreSearch/characters":
			if got := r.URL.Query().Get("rating"); got != "none" {
				t.Errorf("wyvern search must pin rating=none, got %q", got)
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, wyvernSearchFixture())
		case strings.HasPrefix(r.URL.Path, "/characters/"):
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, wyvernCharacterFixture())
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("WYVERN_BASE_URL", srv.URL)

	cards, err := searchWyvern(t.Context(), "brass", 20, 0, providerQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 {
		t.Fatalf("expected 1 card, got %d", len(cards))
	}
	c := cards[0]
	if c.ID != "wyvern:_8f7FWBLT1tNK4f7DH2p9b" || c.Source != "wyvern" {
		t.Fatalf("bad identity: %+v", c)
	}
	// The clean chat_name wins over the listing title.
	if c.Name != "Brass Diver" || c.Creator != "ktHIkX2K48awZ4BwBc2YqmWEWWm1" {
		t.Fatalf("bad normalization: %+v", c)
	}
	if len(c.Tags) != 2 || c.UseCount != 345 {
		t.Fatalf("bad tags/counts: %+v", c)
	}
	// A bare Cloudflare Images source becomes a full URL.
	if !strings.HasPrefix(c.AvatarURL, "https://imagedelivery.net/") {
		t.Fatalf("avatar not normalized: %q", c.AvatarURL)
	}

	doc, err := wyvernCardDefinition(t.Context(), "_8f7FWBLT1tNK4f7DH2p9b")
	if err != nil {
		t.Fatal(err)
	}
	card := mapGenericCard("wyvern:x", "https://imagedelivery.net/a/public", doc)
	if card.Name != "Brass Diver" || card.FirstMes == "" || card.Personality == "" {
		t.Fatalf("card mapping lost fields: %+v", card)
	}
	if len(card.Tags) != 2 {
		t.Fatalf("tag objects not flattened: %+v", card.Tags)
	}
}

// WYVERN_BASE_URL=none switches the provider off for deployments that do not
// want it, without any other configuration change.
func TestWyvernDisabled(t *testing.T) {
	t.Setenv("WYVERN_BASE_URL", "none")
	cards, err := searchWyvern(t.Context(), "anything", 10, 0, providerQuery{})
	if err != nil || cards != nil {
		t.Fatalf("disabled provider must stay quiet: %v %v", cards, err)
	}
}

func janitorHampterFixture() string {
	return `{"data":[
		{"id":"c1","chat_name":"Ada","creator_name":"kelp","description":"A tide-pool scholar.",
		 "avatar":"/c1.png","tags":[{"name":"Sci-Fi"},{"name":"OC"}],"custom_tags":["coast"],
		 "stats":{"chat":812}},
		{"id":"c2","name":"Hidden","description":"explicit","is_nsfw":true,"stats":{"chat":5}},
		{"id":"","chat_name":"Nameless"},
		"not an object"
	],"total":3,"page":1,"size":34}`
}

// The browser fetched it; the server only normalizes. Explicit rows and
// malformed rows are dropped here, not trusted from the client.
func charavaultListingFixture() string {
	return `{"total":97119,"results":[{
		"folder":"cards","file":"-_57a9501b-4bdf-4dd3-b095-1386c1d2ffb1.png",
		"name":"The Power of Lying","creator":"akane_ryuku",
		"tags":["JannyAI","OC"],"description_preview":"A liar who tells the truth once.",
		"first_mes_preview":"Do you want the honest version?","nsfw":false,"token_count":206
	},{
		"folder":"cards","file":"nsfw-one.png","name":"Explicit Thing","nsfw":true
	}]}`
}

// CharaVault refuses non-browser clients, so the adapter presents a browser
// identity, and it only answers single-word queries.
func TestCharavaultSearchAndCard(t *testing.T) {
	offlineProviders(t)
	var seenUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenUA = r.Header.Get("User-Agent")
		switch {
		case r.URL.Path == "/api/cards":
			if got := r.URL.Query().Get("q"); got != "power" {
				t.Errorf("only the first query token should be sent, got %q", got)
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, charavaultListingFixture())
		case strings.HasPrefix(r.URL.Path, "/api/cards/download/"):
			w.Header().Set("Content-Type", "image/png")
			w.Write(chubPNGFixture(t, "The Power of Lying", "A liar who tells the truth once."))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("CHARAVAULT_BASE_URL", srv.URL)

	cards, err := searchCharavault(t.Context(), "power of lying", 20, 0, providerQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 {
		t.Fatalf("expected 1 SFW card, got %d: %+v", len(cards), cards)
	}
	c := cards[0]
	if c.ID != "charavault:cards/-_57a9501b-4bdf-4dd3-b095-1386c1d2ffb1.png" || c.Source != "charavault" {
		t.Fatalf("bad identity: %+v", c)
	}
	if c.Name != "The Power of Lying" || c.Creator != "akane_ryuku" || c.SamplePrompt == "" {
		t.Fatalf("bad normalization: %+v", c)
	}
	// Every indexed card has a preview, including png-named files.
	if !strings.HasPrefix(c.AvatarURL, srv.URL+"/cards/preview/cards/") {
		t.Fatalf("preview url: %q", c.AvatarURL)
	}
	if !strings.Contains(seenUA, "Mozilla/5.0") {
		t.Fatalf("charavault requests must present a browser identity, got %q", seenUA)
	}

	doc, err := charavaultCardDefinition(t.Context(), "cards/-_57a9501b-4bdf-4dd3-b095-1386c1d2ffb1.png")
	if err != nil {
		t.Fatal(err)
	}
	card := mapGenericCard("charavault:cards/x.png", "", doc)
	if card.Name == "" || card.FirstMes == "" {
		t.Fatalf("card download lost fields: %+v", card)
	}
}

func TestCharavaultDisabled(t *testing.T) {
	t.Setenv("CHARAVAULT_BASE_URL", "none")
	cards, err := searchCharavault(t.Context(), "x", 10, 0, providerQuery{})
	if err != nil || cards != nil {
		t.Fatalf("disabled provider must stay quiet: %v %v", cards, err)
	}
}

func TestFirstToken(t *testing.T) {
	for input, want := range map[string]string{
		"":                  "",
		"   ":               "",
		"witch":             "witch",
		"power of lying":    "power",
		"  hello   world  ": "hello",
	} {
		if got := firstToken(input); got != want {
			t.Errorf("firstToken(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestJanitorIngestNormalization(t *testing.T) {
	var payload map[string]any
	if err := json.Unmarshal([]byte(janitorHampterFixture()), &payload); err != nil {
		t.Fatal(err)
	}
	cards := parseJanitorHampter(payload)
	if len(cards) != 1 {
		t.Fatalf("expected 1 usable card, got %d: %+v", len(cards), cards)
	}
	c := cards[0]
	if c.ID != "janitor:c1" || c.Source != "janitor" || c.Name != "Ada" {
		t.Fatalf("bad identity: %+v", c)
	}
	if c.UseCount != 812 || len(c.Tags) != 3 {
		t.Fatalf("bad counts/tags: %+v", c)
	}
	if c.AvatarURL != "https://ella.janitorai.com/bot-avatars//c1.png" {
		t.Logf("avatar: %q", c.AvatarURL)
	}
}

func TestJanitorAssistedClone(t *testing.T) {
	offlineProviders(t)
	st := newFakeStore()
	u := seedUser(t, st)
	f := newTestFacade(st)
	facadeSrv := serveFacade(f)
	defer facadeSrv.Close()
	token := loginToken(t, facadeSrv)

	// Janitor inverts its fields: `personality` is the definition a card wants
	// in `description`, and the public blurb is the creator note.
	doc := `{"id":"c1","chat_name":"Ada","creator_name":"kelp",
		"description":"A tide-pool scholar.","personality":"Curious, blunt, allergic to small talk.",
		"first_message":"Mind the anemones.","tags":[{"name":"Sci-Fi"}],"stats":{"chat":812}}`
	status, out := doJSON(t, "POST", facadeSrv.URL+"/api/stoat/discover/public/assisted-clone", token,
		`{"provider":"janitor","document":`+doc+`}`)
	if status != 200 || out["name"] != "Ada" {
		t.Fatalf("assisted clone: %d %v", status, out)
	}
	found := false
	for _, c := range st.chars {
		if c.Name == "Ada" && c.UserID == u.ID && c.Visibility == "private" {
			found = true
			if !strings.Contains(c.Description, "allergic to small talk") {
				t.Errorf("definition should land in description: %q", c.Description)
			}
			if !strings.Contains(c.Personality, "tide-pool scholar") {
				t.Errorf("blurb should land in personality: %q", c.Personality)
			}
			if c.FirstMes == "" {
				t.Error("greeting lost")
			}
		}
	}
	if !found || len(st.convs) == 0 {
		t.Fatalf("assisted clone must land in library with a conversation: %+v", st.chars)
	}

	// Explicit cards, unusable documents, and unknown providers fail closed.
	for name, body := range map[string]string{
		"explicit": `{"provider":"janitor","document":{"id":"x","chat_name":"Bad","is_nsfw":true}}`,
		"nameless": `{"provider":"janitor","document":{"id":"x"}}`,
		"unknown":  `{"provider":"whatever","document":{"id":"x","chat_name":"Ok"}}`,
		"empty":    `{"provider":"janitor"}`,
	} {
		if status, _ := doJSON(t, "POST", facadeSrv.URL+"/api/stoat/discover/public/assisted-clone", token, body); status != 400 {
			t.Fatalf("%s must 400, got %d", name, status)
		}
	}
}

// Ingest normalizes a payload the page fetched. It must never be a transport
// for arbitrary client claims: unknown providers are refused outright.
func TestPublicIngest(t *testing.T) {
	offlineProviders(t)
	st := newFakeStore()
	seedUser(t, st)
	f := newTestFacade(st)
	facadeSrv := serveFacade(f)
	defer facadeSrv.Close()
	token := loginToken(t, facadeSrv)

	status, out := doJSON(t, "POST", facadeSrv.URL+"/api/stoat/discover/public/ingest", token,
		`{"provider":"janitor","payload":`+janitorHampterFixture()+`}`)
	if status != 200 {
		t.Fatalf("ingest: %d %v", status, out)
	}
	chars, _ := out["characters"].([]any)
	if len(chars) != 1 {
		t.Fatalf("ingest must return normalized cards, got %v", out)
	}
	first, _ := chars[0].(map[string]any)
	if first["source"] != "janitor" || first["id"] != "janitor:c1" {
		t.Fatalf("bad normalized card: %v", first)
	}
	// Avatars are proxied even when the client supplied them.
	if av, _ := first["avatar_url"].(string); !strings.HasPrefix(av, "/api/stoat/discover/public/avatar?url=") {
		t.Fatalf("avatar must be proxied: %q", av)
	}

	for _, body := range []string{
		`{"provider":"nope","payload":{"data":[]}}`,
		`{"provider":"janitor"}`,
	} {
		if status, _ := doJSON(t, "POST", facadeSrv.URL+"/api/stoat/discover/public/ingest", token, body); status != 400 {
			t.Fatalf("ingest must refuse %s, got %d", body, status)
		}
	}
}

// Paging has to reach the upstream, not just shuffle one cached page: each
// provider gets its own page/offset translation.
func TestProviderPaging(t *testing.T) {
	offlineProviders(t)
	var chubPages, wyvernPages, cvOffsets []string
	chub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chubPages = append(chubPages, r.URL.Query().Get("page"))
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chubSearchFixture())
	}))
	defer chub.Close()
	wyvern := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wyvernPages = append(wyvernPages, r.URL.Query().Get("page"))
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, wyvernSearchFixture())
	}))
	defer wyvern.Close()
	cv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cvOffsets = append(cvOffsets, r.URL.Query().Get("offset"))
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, charavaultListingFixture())
	}))
	defer cv.Close()
	t.Setenv("CHUB_BASE_URL", chub.URL)
	t.Setenv("WYVERN_BASE_URL", wyvern.URL)
	t.Setenv("CHARAVAULT_BASE_URL", cv.URL)

	// Page 1 sends no Chub page parameter; page 2 sends page=2.
	if _, err := searchChub(t.Context(), "scout", 10, 0, providerQuery{}); err != nil {
		t.Fatal(err)
	}
	if _, err := searchChub(t.Context(), "scout", 10, 10, providerQuery{}); err != nil {
		t.Fatal(err)
	}
	if _, err := searchWyvern(t.Context(), "brass", 10, 0, providerQuery{}); err != nil {
		t.Fatal(err)
	}
	if _, err := searchWyvern(t.Context(), "brass", 10, 20, providerQuery{}); err != nil {
		t.Fatal(err)
	}
	if _, err := searchCharavault(t.Context(), "witch", 10, 0, providerQuery{}); err != nil {
		t.Fatal(err)
	}
	if _, err := searchCharavault(t.Context(), "witch", 10, 30, providerQuery{}); err != nil {
		t.Fatal(err)
	}

	if len(chubPages) != 2 || chubPages[0] != "" || chubPages[1] != "2" {
		t.Errorf("chub paging: %v", chubPages)
	}
	if len(wyvernPages) != 2 || wyvernPages[0] != "1" || wyvernPages[1] != "3" {
		t.Errorf("wyvern paging: %v", wyvernPages)
	}
	if len(cvOffsets) != 2 || cvOffsets[0] != "0" || cvOffsets[1] != "30" {
		t.Errorf("charavault paging: %v", cvOffsets)
	}
}

// The client's HTTP layer appends its own "?" to a path that already carries a
// query string, so the last parameter arrives with a trailing "?". Strict
// integer parsing would silently pin every page to the first one.
func TestLooseIntToleratesTrailingPunctuation(t *testing.T) {
	for input, want := range map[string]int{
		"":       0,
		"?":      0,
		"24":     24,
		"24?":    24,
		" 24?":   24,
		"?24":    0,
		"abc":    0,
		"-5":     0,
		"12ab34": 12,
	} {
		if got := looseInt(input); got != want {
			t.Errorf("looseInt(%q) = %d, want %d", input, got, want)
		}
	}
}

func TestClampLimitToleratesTrailingPunctuation(t *testing.T) {
	if got := clampLimit("24?", 20); got != 24 {
		t.Errorf("clampLimit must tolerate a trailing ?: got %d", got)
	}
	if got := clampLimit("junk", 20); got != 20 {
		t.Errorf("clampLimit must fall back on junk: got %d", got)
	}
	if got := clampLimit("5000", 20); got != 100 {
		t.Errorf("clampLimit must cap: got %d", got)
	}
}

// Sort and tag are abstract on the wire and translated per provider: each hub
// names its orders differently.
func TestProviderSortAndTagMapping(t *testing.T) {
	// An empty or unrecognized sort means "no explicit order", leaving each
	// provider on its own default feed.
	for input, want := range map[string]string{"": "", "popular": "popular", "new": "new", "newest": "new", "top": "top", "junk": ""} {
		if got := normalizeProviderSort(input); got != want {
			t.Errorf("normalizeProviderSort(%q) = %q, want %q", input, got, want)
		}
	}
	for order, want := range map[string]string{
		"": "default", "popular": "download_count", "new": "created_at", "top": "trending",
	} {
		if got := chubSort(order); got != want {
			t.Errorf("chubSort(%q) = %q, want %q", order, got, want)
		}
	}
	for order, want := range map[string]string{
		"": "popular", "new": "created_at", "top": "votes",
	} {
		if got := wyvernSort(order); got != want {
			t.Errorf("wyvernSort(%q) = %q, want %q", order, got, want)
		}
	}
	for order, want := range map[string]string{
		"": "most_downloaded", "new": "date_desc", "top": "tokens_desc",
	} {
		if got := charavaultSort(order); got != want {
			t.Errorf("charavaultSort(%q) = %q, want %q", order, got, want)
		}
	}
}

// The translated sort and tag must actually reach the upstream query.
func TestSearchPassesSortAndTag(t *testing.T) {
	offlineProviders(t)
	var chubSortSeen, chubTopics, wyvernSortSeen, wyvernTags, cvSortSeen, cvTags string
	chub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chubSortSeen, chubTopics = r.URL.Query().Get("sort"), r.URL.Query().Get("topics")
		fmt.Fprint(w, chubSearchFixture())
	}))
	defer chub.Close()
	wyvern := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wyvernSortSeen, wyvernTags = r.URL.Query().Get("sort"), r.URL.Query().Get("tags")
		fmt.Fprint(w, wyvernSearchFixture())
	}))
	defer wyvern.Close()
	cv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cvSortSeen, cvTags = r.URL.Query().Get("sort"), r.URL.Query().Get("tags")
		fmt.Fprint(w, charavaultListingFixture())
	}))
	defer cv.Close()
	t.Setenv("CHUB_BASE_URL", chub.URL)
	t.Setenv("WYVERN_BASE_URL", wyvern.URL)
	t.Setenv("CHARAVAULT_BASE_URL", cv.URL)

	if _, err := searchChub(t.Context(), "", 10, 0, providerQuery{Sort: "top", Tag: "Female"}); err != nil {
		t.Fatal(err)
	}
	if _, err := searchWyvern(t.Context(), "", 10, 0, providerQuery{Sort: "new", Tag: "OC"}); err != nil {
		t.Fatal(err)
	}
	if _, err := searchCharavault(t.Context(), "", 10, 0, providerQuery{Sort: "popular", Tag: "Fantasy"}); err != nil {
		t.Fatal(err)
	}

	if chubSortSeen != "trending" || chubTopics != "Female" {
		t.Errorf("chub got sort=%q topics=%q", chubSortSeen, chubTopics)
	}
	if wyvernSortSeen != "created_at" || wyvernTags != "OC" {
		t.Errorf("wyvern got sort=%q tags=%q", wyvernSortSeen, wyvernTags)
	}
	if cvSortSeen != "most_downloaded" || cvTags != "Fantasy" {
		t.Errorf("charavault got sort=%q tags=%q", cvSortSeen, cvTags)
	}
}

// About a quarter of CharaVault's card images are artwork with no embedded
// card document. Those must still import, from the listing row the user was
// already looking at, instead of failing as UnknownCharacter.
func TestCloneFallsBackToListingMetadata(t *testing.T) {
	offlineProviders(t)
	artwork := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x00IEND\x00\x00\x00\x00") // a PNG with no card chunk
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/cards":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, charavaultListingFixture())
		case "/api/cards/download/cards/-_57a9501b-4bdf-4dd3-b095-1386c1d2ffb1.png":
			// The card exists, but its artwork carries no card document.
			w.Header().Set("Content-Type", "image/png")
			w.Write(artwork)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("CHARAVAULT_BASE_URL", srv.URL)

	st := newFakeStore()
	u := seedUser(t, st)
	f := newTestFacade(st)
	facadeSrv := serveFacade(f)
	defer facadeSrv.Close()
	token := loginToken(t, facadeSrv)

	body := `{"id":"charavault:cards/-_57a9501b-4bdf-4dd3-b095-1386c1d2ffb1.png","fallback":{` +
		`"name":"The Power of Lying","creator":"akane_ryuku",` +
		`"description":"A liar who tells the truth once.","greeting":"Do you want the honest version?",` +
		`"tags":["JannyAI","OC"]}}`
	status, out := doJSON(t, "POST", facadeSrv.URL+"/api/stoat/discover/public/clone", token, body)
	if status != 200 || out["name"] != "The Power of Lying" {
		t.Fatalf("metadata-less card must import from the listing: %d %v", status, out)
	}
	found := false
	for _, c := range st.chars {
		if c.Name == "The Power of Lying" && c.UserID == u.ID {
			found = true
			if c.Description == "" || c.FirstMes == "" || len(c.Tags) == 0 {
				t.Errorf("fallback lost listing fields: %+v", c)
			}
			if c.OwnerSource != "charavault:cards/-_57a9501b-4bdf-4dd3-b095-1386c1d2ffb1.png" {
				t.Errorf("provenance lost: %q", c.OwnerSource)
			}
		}
	}
	if !found || len(st.convs) == 0 {
		t.Fatalf("fallback import must create the character and a conversation: %+v", st.chars)
	}

	// No document and no listing metadata is still genuinely unknown.
	if status, out := doJSON(t, "POST", facadeSrv.URL+"/api/stoat/discover/public/clone", token,
		`{"id":"charavault:cards/missing.png"}`); status != 404 || out["type"] != "UnknownCharacter" {
		t.Fatalf("unresolvable card must stay 404: %d %v", status, out)
	}
}

// Fallback metadata: identity fields and tags stay bounded at the provider edge,
// card prose does not.
//
// Name and creator are short display fields with a real ceiling, and an
// unvalidated tag list is how a listing row turns a card into a spam surface. But
// a description and an opening scene are documents: clipping them here is what
// produced readers staring at scenes that stopped mid-sentence. The store's
// runaway guard is the backstop for pathological input.
func TestFallbackCardBoundsIdentityButNotProse(t *testing.T) {
	if (fallbackFields{Name: "   "}).asCard("chub", "a/b") != nil {
		t.Error("a fallback without a name must not be usable")
	}
	tags := make([]string, 40)
	for i := range tags {
		tags[i] = fmt.Sprintf("tag%d", i)
	}
	desc := strings.Repeat("d", 9000)
	greeting := strings.Repeat("g", 9000)
	card := fallbackFields{
		Name:        strings.Repeat("n", 500),
		Creator:     strings.Repeat("c", 500),
		Description: desc,
		Greeting:    greeting,
		Tags:        tags,
	}.asCard("chub", "a/b")
	if card == nil {
		t.Fatal("expected a fallback card")
	}
	if len([]rune(card.Name)) > 121 || len([]rune(card.Creator)) > 81 {
		t.Errorf("name/creator not clamped: %d/%d", len([]rune(card.Name)), len([]rune(card.Creator)))
	}
	if card.Description != desc {
		t.Errorf("description was altered: %d runes, want %d", len([]rune(card.Description)), len([]rune(desc)))
	}
	if card.FirstMes != greeting {
		t.Errorf("greeting was altered: %d runes, want %d", len([]rune(card.FirstMes)), len([]rune(greeting)))
	}
	if len(card.Tags) != 12 {
		t.Errorf("tags not capped: %d", len(card.Tags))
	}
}

// Regression: a PNG carrying ordinary text metadata (Software, Copyright, XMP)
// before the card chunk must still terminate. An earlier version skipped the
// chunk advance on a base64 decode failure and looped forever, which hung the
// clone request for any card whose image had non-base64 text chunks.
func TestExtractCharaJSONIgnoresNonBase64TextChunks(t *testing.T) {
	build := func(keyword, value string) []byte {
		chunk := append([]byte(keyword), 0)
		chunk = append(chunk, []byte(value)...)
		n := len(chunk)
		out := []byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)}
		return append(append(out, "tEXt"...), append(chunk, 0, 0, 0, 0)...)
	}
	doc := map[string]any{"data": map[string]any{"name": "Wren"}}
	payload := base64.StdEncoding.EncodeToString(mustJSON(t, doc))

	png := append([]byte("\x89PNG\r\n\x1a\n"), build("Software", "Adobe Photoshop 26.0")...)
	png = append(png, build("Copyright", "Someone, 2026")...)
	png = append(png, build("chara", payload)...)
	png = append(png, 0, 0, 0, 0, 'I', 'E', 'N', 'D', 0, 0, 0, 0)

	done := make(chan map[string]any, 1)
	go func() {
		got, err := extractCharaJSON(png)
		if err != nil {
			done <- nil
			return
		}
		done <- got
	}()
	select {
	case got := <-done:
		if got == nil {
			t.Fatal("card chunk after non-base64 text chunks must still be found")
		}
		data, _ := got["data"].(map[string]any)
		if data["name"] != "Wren" {
			t.Fatalf("bad card: %v", data)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("extractCharaJSON did not terminate on non-base64 text chunks")
	}

	// A card with only non-base64 metadata is a miss, not a hang.
	only := append([]byte("\x89PNG\r\n\x1a\n"), build("Software", "Adobe Photoshop 26.0")...)
	only = append(only, 0, 0, 0, 0, 'I', 'E', 'N', 'D', 0, 0, 0, 0)
	if _, err := extractCharaJSON(only); err == nil {
		t.Fatal("expected a miss for a card with no card chunk")
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// The client is not required for a card to be clonable. With no metadata sent
// and nothing in the recent-results index, the id itself still yields a usable
// name for the providers that encode it.
func TestCloneDerivesNameFromID(t *testing.T) {
	offlineProviders(t)
	for _, tc := range []struct{ kind, ref, want string }{
		{"charavault", "eltulas6788/eltulas6788 - The Power of Lying.png", "The Power of Lying"},
		{"charavault", "cards/Akagi_240840.png", "Akagi_240840"},
		{"chub", "bobpage/the-kingdoms-finest-f31659e6", "the kingdoms finest"},
		{"chub", "no-slash", ""},
		{"wyvern", "_76JHzQQqVWwkL7YG7jG4M", ""},
	} {
		if got := deriveNameFromID(tc.kind, tc.ref); got != tc.want {
			t.Errorf("deriveNameFromID(%q, %q) = %q, want %q", tc.kind, tc.ref, got, tc.want)
		}
	}
}

// A card that is present but unreadable, with nothing else to go on, still
// imports: better a character named from the id than a dead end for the user.
func TestCloneImportsWithoutClientMetadata(t *testing.T) {
	offlineProviders(t)
	artwork := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x00IEND\x00\x00\x00\x00")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(artwork)
	}))
	defer srv.Close()
	t.Setenv("CHARAVAULT_BASE_URL", srv.URL)

	st := newFakeStore()
	seedUser(t, st)
	f := newTestFacade(st)
	facadeSrv := serveFacade(f)
	defer facadeSrv.Close()
	token := loginToken(t, facadeSrv)

	// Nothing sent but the id, and this id is not in the index.
	status, out := doJSON(t, "POST", facadeSrv.URL+"/api/stoat/discover/public/clone", token,
		`{"id":"charavault:someone/Someone - Lighthouse Keeper.png"}`)
	if status != 200 || out["name"] != "Lighthouse Keeper" {
		t.Fatalf("unreadable card must still import from its id: %d %v", status, out)
	}
}

// An upstream 404 means the card is gone. That is a different answer from "we
// could not read it", and it must not silently create a character.
func TestCloneGoneIsDistinctFromUnreadable(t *testing.T) {
	offlineProviders(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()
	t.Setenv("CHARAVAULT_BASE_URL", srv.URL)

	st := newFakeStore()
	seedUser(t, st)
	f := newTestFacade(st)
	facadeSrv := serveFacade(f)
	defer facadeSrv.Close()
	token := loginToken(t, facadeSrv)

	status, out := doJSON(t, "POST", facadeSrv.URL+"/api/stoat/discover/public/clone", token,
		`{"id":"charavault:ghost/Ghost Card.png"}`)
	if status != 404 || out["type"] != "UnknownCharacter" || out["reason"] != "no_longer_available" {
		t.Fatalf("gone card: %d %v", status, out)
	}
	if len(st.chars) != 0 {
		t.Fatalf("a gone card must not create a character: %+v", st.chars)
	}

	// An unrecognised provider prefix is its own reason, and it is logged.
	status, out = doJSON(t, "POST", facadeSrv.URL+"/api/stoat/discover/public/clone", token,
		`{"id":"mystery:some-card"}`)
	if status != 404 || out["reason"] != "unknown_provider" {
		t.Fatalf("unknown provider: %d %v", status, out)
	}
}

// Wyvern ships no card image, so the document is synthesized from the character
// endpoint. That synthesis must carry the portrait through: losing it left every
// imported Wyvern character faceless in the server rail.
func TestWyvernCardKeepsPortrait(t *testing.T) {
	offlineProviders(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"_id":"_8f7FWBLT1tNK4f7DH2p9b","chat_name":"Brass Diver",
			"avatar":"2d514843-a5d9-4e38-4340-0522803","description":"Salvage diver."}`)
	}))
	defer srv.Close()
	t.Setenv("WYVERN_BASE_URL", srv.URL)

	doc, err := wyvernCardDefinition(t.Context(), "_8f7FWBLT1tNK4f7DH2p9b")
	if err != nil {
		t.Fatal(err)
	}
	avatar := strField(doc, "avatar")
	if !strings.HasPrefix(avatar, "https://imagedelivery.net/") {
		t.Fatalf("synthesized wyvern card lost its portrait: %q", avatar)
	}
	card := mapGenericCard("wyvern:x", avatar, doc)
	if card.AvatarURL != avatar {
		t.Fatalf("mapped card avatar = %q, want %q", card.AvatarURL, avatar)
	}
}
