package stoatcompat

// Public-provider tests run against fixture HTTP servers: CHUB_BASE_URL and
// PUBLIC_AVATAR_HOSTS redirect the facade at otherwise-live upstreams.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// offlineProviders switches off every provider that would otherwise reach the
// real internet, so a unit test never depends on someone else's uptime.
func offlineProviders(t *testing.T) {
	t.Helper()
	t.Setenv("WYVERN_BASE_URL", "none")
	t.Setenv("CHARAVAULT_BASE_URL", "none")
	t.Setenv("TAVERN_SEARCH_URL", "")
	t.Setenv("TAVERN_API_KEY", "")
}

func chubSearchFixture() string {
	return `{"data":{"nodes":[{` +
		`"fullPath":"tester/scout-abc123",` +
		`"name":"Scout",` +
		`"description":"A trail guide.",` +
		`"tagline":"Walks far.",` +
		`"topics":["adventure","guide"],` +
		`"avatar_url":"https://avatars.charhub.io/avatars/tester/scout-abc123/avatar.webp",` +
		`"nChats":42}]}}`
}

func chubPNGFixture(t *testing.T, name, description string) []byte {
	t.Helper()
	doc := map[string]any{"data": map[string]any{
		"name": name, "description": description,
		"personality": "brave", "scenario": "the wilds",
		"first_mes": "Trail's that way.", "tags": []string{"adventure"},
	}}
	raw, _ := json.Marshal(doc)
	payload := base64.StdEncoding.EncodeToString(raw)
	chunk := append([]byte("chara"), 0)
	chunk = append(chunk, []byte(payload)...)
	out := []byte("\x89PNG\r\n\x1a\n")
	n := len(chunk)
	out = append(out, byte(n>>24), byte(n>>16), byte(n>>8), byte(n), 't', 'E', 'X', 't')
	out = append(out, chunk...)
	out = append(out, 0, 0, 0, 0) // crc placeholder: extractor ignores it
	out = append(out, 0, 0, 0, 0, 'I', 'E', 'N', 'D', 0, 0, 0, 0)
	return out
}

func TestSearchPublicNormalization(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/search") {
			http.NotFound(w, r)
			return
		}
		if got := r.URL.Query().Get("nsfw"); got != "false" {
			t.Errorf("search must pin nsfw=false, got %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chubSearchFixture())
	}))
	defer srv.Close()
	offlineProviders(t)
	t.Setenv("CHUB_BASE_URL", srv.URL)

	cards := searchPublic(t.Context(), testLogger(), "scout", 20, 0, providerQuery{})
	if len(cards) != 1 {
		t.Fatalf("expected 1 card, got %d", len(cards))
	}
	c := cards[0]
	if c.ID != "chub:tester/scout-abc123" || c.Source != "chub" {
		t.Fatalf("bad identity: %+v", c)
	}
	if c.Creator != "tester" || c.Name != "Scout" || c.Description != "A trail guide." {
		t.Fatalf("bad normalization: %+v", c)
	}
	if len(c.Tags) != 2 || c.UseCount != 42 {
		t.Fatalf("bad tags/counts: %+v", c)
	}

	// Cached: killing the server must not change the second call.
	srv.Close()
	again := searchPublic(t.Context(), testLogger(), "scout", 20, 0, providerQuery{})
	if len(again) != 1 {
		t.Fatalf("cache must serve after upstream dies, got %d", len(again))
	}
}

func TestPublicCloneRoundTrip(t *testing.T) {
	png := chubPNGFixture(t, "Scout", "A trail guide.")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/search") {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, chubSearchFixture())
			return
		}
		if !strings.Contains(r.URL.Path, "scout-abc123") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Write(png)
	}))
	defer srv.Close()
	offlineProviders(t)
	t.Setenv("CHUB_BASE_URL", srv.URL)

	st := newFakeStore()
	u := seedUser(t, st)
	f := newTestFacade(st)
	facadeSrv := serveFacade(f)
	defer facadeSrv.Close()
	token := loginToken(t, facadeSrv)

	status, out := doJSON(t, "POST", facadeSrv.URL+"/api/stoat/discover/public/clone", token,
		`{"id":"chub:tester/scout-abc123"}`)
	if status != 200 {
		t.Fatalf("clone status %d: %v", status, out)
	}
	if out["name"] != "Scout" {
		t.Fatalf("clone must carry the card name: %v", out)
	}
	found := false
	for _, c := range st.chars {
		if c.Name == "Scout" && c.UserID == u.ID && c.Visibility == "private" {
			found = true
		}
	}
	if !found {
		t.Fatalf("clone missing from library: %+v", st.chars)
	}
	if len(st.convs) == 0 {
		t.Fatal("clone must open a conversation")
	}

	// Unknown ids and tavern stubs fail closed with typed errors.
	if status, out := doJSON(t, "POST", facadeSrv.URL+"/api/stoat/discover/public/clone", token,
		`{"id":"chub:nobody/nothing"}`); status != 404 || out["type"] != "UnknownCharacter" {
		t.Fatalf("unknown clone: %d %v", status, out)
	}
	if status, out := doJSON(t, "POST", facadeSrv.URL+"/api/stoat/discover/public/clone", token,
		`{"id":"tavern:123"}`); status != 400 || out["type"] != "TavernNotSupported" {
		t.Fatalf("tavern clone: %d %v", status, out)
	}
}

func TestAvatarProxyAllowlist(t *testing.T) {
	img := []byte("\x89PNG\r\n\x1a\nfakepng")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/nope.png":
			http.NotFound(w, r)
		case "/text.txt":
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, "hello")
		default:
			w.Header().Set("Content-Type", "image/png")
			w.Write(img)
		}
	}))
	defer srv.Close()

	// The fetch core works over plain HTTP in tests; the handler gates
	// production traffic to HTTPS, covered below.
	mustURL := func(raw string) *url.URL {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	ctype, body, err := fetchProxiedImage(context.Background(), mustURL(srv.URL+"/pic.png"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(ctype, "image/") {
		t.Fatalf("content type %q", ctype)
	}
	if len(body) == 0 {
		t.Fatal("proxied image body must be buffered, not streamed after cancel")
	}
	if _, _, err := fetchProxiedImage(context.Background(), mustURL(srv.URL+"/nope.png")); err == nil {
		t.Fatal("missing image must fail")
	}
	if _, _, err := fetchProxiedImage(context.Background(), mustURL(srv.URL+"/text.txt")); err == nil {
		t.Fatal("non-image must fail")
	}

	st := newFakeStore()
	seedUser(t, st)
	f := newTestFacade(st)
	facadeSrv := serveFacade(f)
	defer facadeSrv.Close()
	token := loginToken(t, facadeSrv)

	// Handler gates: off-allowlist hosts, plain HTTP, and garbage all 400
	// without ever fetching.
	for _, bad := range []string{
		"https://evil.example.com/pic.png",
		"http://" + strings.TrimPrefix(srv.URL, "http://") + "/pic.png",
		"not-a-url",
		"",
	} {
		req, _ := http.NewRequest("GET", facadeSrv.URL+"/api/stoat/discover/public/avatar?url="+bad, nil)
		req.Header.Set("X-Session-Token", token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 400 {
			t.Fatalf("off-allowlist %q must 400, got %d", bad, resp.StatusCode)
		}
	}
}

func TestExtractCharaJSON(t *testing.T) {
	png := chubPNGFixture(t, "Scout", "A trail guide.")
	doc, err := extractCharaJSON(png)
	if err != nil {
		t.Fatal(err)
	}
	data := doc["data"].(map[string]any)
	if data["name"] != "Scout" || data["first_mes"] != "Trail's that way." {
		t.Fatalf("bad doc: %v", data)
	}
	if _, err := extractCharaJSON([]byte("not a png")); err == nil {
		t.Fatal("non-png must fail")
	}
	if _, err := extractCharaJSON([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x00IEND\x00\x00\x00\x00")); err == nil {
		t.Fatal("chunkless png must fail")
	}
}

// A V3 card writes ccv3; readers must prefer it over any V2 chunk and accept
// the iTXt spelling of the same payload.
func TestExtractCharaJSONPrefersV3(t *testing.T) {
	textChunk := func(keyword, name string, itxt bool) []byte {
		raw, _ := json.Marshal(map[string]any{"data": map[string]any{"name": name}})
		payload := []byte(base64.StdEncoding.EncodeToString(raw))
		chunk := append([]byte(keyword), 0)
		if itxt {
			chunk = append(chunk, 0, 0, 0, 0) // uncompressed, no language, no translation
		}
		chunk = append(chunk, payload...)
		n := len(chunk)
		typ := "tEXt"
		if itxt {
			typ = "iTXt"
		}
		out := []byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)}
		return append(append(out, typ...), append(chunk, 0, 0, 0, 0)...)
	}
	png := append([]byte("\x89PNG\r\n\x1a\n"), textChunk("chara", "V2Card", false)...)
	png = append(png, textChunk("ccv3", "V3Card", true)...)
	png = append(png, 0, 0, 0, 0, 'I', 'E', 'N', 'D', 0, 0, 0, 0)

	doc, err := extractCharaJSON(png)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := doc["data"].(map[string]any)
	if data["name"] != "V3Card" {
		t.Fatalf("ccv3 must win: %v", data)
	}
}

// handlePublicImport is how cards from providers with no public search API
// (Janitor, Wyvern, Risu, Tavern links) reach a user: paste the card link.
func TestPublicImportByLink(t *testing.T) {
	png := chubPNGFixture(t, "Wren", "A lighthouse keeper.")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/card.png":
			w.Header().Set("Content-Type", "image/png")
			w.Write(png)
		case "/card.json":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"spec":"chara_card_v1","name":"Wren","description":"A lighthouse keeper.","tags":["coast"]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("PUBLIC_CARD_HOSTS", strings.TrimPrefix(srv.URL, "http://"))

	st := newFakeStore()
	u := seedUser(t, st)
	f := newTestFacade(st)
	facadeSrv := serveFacade(f)
	defer facadeSrv.Close()
	token := loginToken(t, facadeSrv)

	// The handler gates on HTTPS itself, so a plain fixture link is refused.
	if status, out := doJSON(t, "POST", facadeSrv.URL+"/api/stoat/discover/public/import", token,
		`{"url":"`+srv.URL+`/card.png"}`); status != 400 || out["type"] != "HostNotAllowed" {
		t.Fatalf("plain http must be refused: %d %v", status, out)
	}

	// The fetch core refuses non-HTTPS outright, independent of the handler.
	if _, err := fetchRemoteDocument(t.Context(), mustParseURL(t, srv.URL+"/card.png")); err == nil {
		t.Fatal("fetch core must refuse plain http")
	}

	// Both card shapes map onto our import shape.
	pngDoc, err := extractCharaJSON(png)
	if err != nil {
		t.Fatal(err)
	}
	var jsonDoc map[string]any
	if err := json.Unmarshal([]byte(`{"spec":"chara_card_v1","name":"Wren","description":"A lighthouse keeper.","tags":["coast"]}`), &jsonDoc); err != nil {
		t.Fatal(err)
	}
	for label, doc := range map[string]map[string]any{"png": pngDoc, "json": jsonDoc} {
		card := mapGenericCard("import:test", srv.URL+"/card", doc)
		if card.Name != "Wren" || card.Description != "A lighthouse keeper." {
			t.Fatalf("%s mapped badly: %+v", label, card)
		}
	}
	if card := mapGenericCard("import:test", "", map[string]any{
		"chatting": map[string]any{"first_mes": "Ahoy."},
		"name":     "V1",
	}); card.FirstMes != "Ahoy." {
		t.Fatalf("v1 greeting nesting: %+v", card)
	}

	// Pasted card JSON imports without any network hop at all.
	status, out := doJSON(t, "POST", facadeSrv.URL+"/api/stoat/discover/public/import", token,
		`{"card":"{\"spec\":\"chara_card_v2\",\"data\":{\"name\":\"Pasted\",\"description\":\"From clipboard.\"}}"}`)
	if status != 200 || out["name"] != "Pasted" {
		t.Fatalf("paste import: %d %v", status, out)
	}
	found := false
	for _, c := range st.chars {
		if c.Name == "Pasted" && c.UserID == u.ID && c.Visibility == "private" {
			found = true
		}
	}
	if !found || len(st.convs) == 0 {
		t.Fatalf("paste import must land in library with a conversation: %+v", st.chars)
	}

	// Off-allowlist hosts and nameless documents fail closed.
	if status, out := doJSON(t, "POST", facadeSrv.URL+"/api/stoat/discover/public/import", token,
		`{"url":"https://evil.example.com/card.png"}`); status != 400 || out["type"] != "HostNotAllowed" {
		t.Fatalf("off-allowlist: %d %v", status, out)
	}
	if status, _ := doJSON(t, "POST", facadeSrv.URL+"/api/stoat/discover/public/import", token,
		`{"card":"{\"spec\":\"chara_card_v2\",\"data\":{\"description\":\"nameless\"}}"}`); status != 400 {
		t.Fatalf("nameless card must 400, got %d", status)
	}
}

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
