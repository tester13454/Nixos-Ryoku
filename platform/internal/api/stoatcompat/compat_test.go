package stoatcompat

// Facade tests run against a fake CompatStore, so they need no database.
// The fake mints real ULIDs via store.NewCompatID, which keeps the time
// ordering assertions honest: anything the tests prove about ID sort order
// holds for the production mapping too.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/mst/charplatform/internal/auth"
	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/store"
)

type fakeStore struct {
	users      map[string]*domain.User // by email
	byHash     map[string]*domain.User // by session hash
	chars      []domain.Character
	catalog    []domain.Character // rows visible to ListPublicCharacters
	convs      []domain.Conversation
	msgs       map[string][]domain.Message    // by conversation id
	cursors    map[string]string              // conv id -> read platform message id
	reacts     map[string]map[string][]string // conv+"\x00"+msg -> emoji -> platform user ids
	settings   map[string]store.CompatSetting // synced client settings by key
	compat     map[string]string              // kind+"\x00"+platform -> compat
	compatTime map[string]time.Time           // compat id -> ts used to mint
	archived   map[string]bool                // conv ids taken off the sidebar
	deleted    []string

	// Storyline and engagement state.
	lineageSeq int
	events     map[string][]store.EngagementEvent // user id -> signals
	affinity   map[string]map[string]float64      // user id -> key -> score
	served     map[string]int                     // user id -> cards served
	strikes    map[string]int                     // user id -> strike count
	isTest     map[string]bool                    // user id -> operator immunity tag
	enforceLog []string                           // enforcement-log actions, in order
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		users:      map[string]*domain.User{},
		byHash:     map[string]*domain.User{},
		msgs:       map[string][]domain.Message{},
		cursors:    map[string]string{},
		compat:     map[string]string{},
		compatTime: map[string]time.Time{},
		archived:   map[string]bool{},
		events:     map[string][]store.EngagementEvent{},
		affinity:   map[string]map[string]float64{},
		served:     map[string]int{},
	}
}

func (f *fakeStore) UserByEmail(_ context.Context, email string) (*domain.User, error) {
	u, ok := f.users[strings.ToLower(email)]
	if !ok {
		return nil, fmt.Errorf("no such user")
	}
	if u.EmailVerifiedAt == nil {
		now := time.Now().UTC()
		u.EmailVerifiedAt = &now
	}
	return u, nil
}

func (f *fakeStore) IssueEmailVerifyToken(_ context.Context, _ string, _ time.Duration) (string, error) {
	return "fake-token", nil
}
func (f *fakeStore) EnqueueMail(_ context.Context, _, _, _, _ string) (string, error) {
	return "queued", nil
}
func (f *fakeStore) UserBySessionHash(_ context.Context, hash string) (*domain.User, error) {
	u, ok := f.byHash[hash]
	if !ok {
		return nil, fmt.Errorf("no such session")
	}
	if u.EmailVerifiedAt == nil {
		now := time.Now().UTC()
		u.EmailVerifiedAt = &now
	}
	return u, nil
}

func (f *fakeStore) PutSession(_ context.Context, hash, userID string, _ time.Time) error {
	for _, u := range f.users {
		if u.ID == userID {
			f.byHash[hash] = u
			return nil
		}
	}
	return fmt.Errorf("unknown user")
}

func (f *fakeStore) DeleteSession(_ context.Context, hash string) error {
	f.deleted = append(f.deleted, hash)
	delete(f.byHash, hash)
	return nil
}

func (f *fakeStore) CompatID(_ context.Context, kind, platformID string, ts time.Time) (string, error) {
	// Mirrors the production kind allowlist so unit tests catch the same
	// rejections the store would raise.
	switch kind {
	case "user", "character-user", "server", "channel", "message", "catalog", "session":
	default:
		return "", fmt.Errorf("compat id: unknown kind %q", kind)
	}
	key := kind + "\x00" + platformID
	if id, ok := f.compat[key]; ok {
		return id, nil
	}
	id, err := store.NewCompatID(ts)
	if err != nil {
		return "", err
	}
	f.compat[key] = id
	f.compatTime[id] = ts
	return id, nil
}

func (f *fakeStore) PlatformIDByCompatID(_ context.Context, kind, compatID string) (string, error) {
	for key, id := range f.compat {
		if id == compatID && strings.HasPrefix(key, kind+"\x00") {
			return strings.TrimPrefix(key, kind+"\x00"), nil
		}
	}
	return "", fmt.Errorf("unknown compat id")
}

func (f *fakeStore) ListCharacters(_ context.Context, _ string, _ int) ([]domain.Character, error) {
	return f.chars, nil
}

func (f *fakeStore) Conversations(_ context.Context, _ string, _ int) ([]domain.Conversation, error) {
	// Archived rooms drop out of the list, as they do in the store: that is what
	// takes a deleted chat off the sidebar.
	out := []domain.Conversation{}
	for _, c := range f.convs {
		if !f.archived[c.ID] {
			out = append(out, c)
		}
	}
	return out, nil
}

func (f *fakeStore) ConversationParticipants(_ context.Context, _, convID string) ([]string, error) {
	for _, c := range f.convs {
		if c.ID == convID {
			return c.CharacterIDs, nil
		}
	}
	return nil, fmt.Errorf("no such conversation")
}

// PublicAvatarURLs mirrors the real index: only provider-sourced portraits.
func (f *fakeStore) PublicAvatarURLs(context.Context) (map[string]string, error) {
	out := map[string]string{}
	for _, c := range f.chars {
		if c.AvatarURL == "" || c.OwnerSource == "" {
			continue
		}
		if id, err := f.CompatID(context.Background(), "character-user", c.ID, testNow); err == nil {
			out[id] = c.AvatarURL
		}
	}
	return out, nil
}

func (f *fakeStore) ConversationReadCursor(_ context.Context, _, convID string) (string, error) {
	return f.cursors[convID], nil
}

func (f *fakeStore) LatestVisibleMessageID(_ context.Context, _, convID string) (string, error) {
	ms := f.msgs[convID]
	if len(ms) == 0 {
		return "", nil
	}
	return ms[len(ms)-1].ID, nil
}

func (f *fakeStore) MessageForUser(_ context.Context, _, convID, messageID string) (*domain.Message, error) {
	for _, m := range f.msgs[convID] {
		if m.ID == messageID {
			cp := m
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("no such message")
}

var testNow = time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC)

func newTestFacade(st *fakeStore) *Facade {
	am := auth.NewManager([]byte("test-secret-32-bytes-long........"), time.Hour)
	f := New(st, am, slog.New(slog.NewTextHandler(io.Discard, nil)))
	// The test clock is the fake store's clock: production's replay
	// invariant is "row predates request start", which only reproduces when
	// both sides share one clock.
	f.now = func() time.Time { return fakeClock }
	return f
}

func serveFacade(f *Facade) *httptest.Server {
	mux := http.NewServeMux()
	f.Mount(mux, func(next http.Handler) http.Handler { return next })
	return httptest.NewServer(mux)
}

func seedUser(t *testing.T, st *fakeStore) *domain.User {
	t.Helper()
	hash, err := auth.HashPassword("correct-horse")
	if err != nil {
		t.Fatal(err)
	}
	u := &domain.User{ID: "user-1", Email: "ada@example.com", DisplayName: "Ada", PasswordHash: hash}
	st.users[u.Email] = u
	return u
}

func login(t *testing.T, srv *httptest.Server, body string) map[string]any {
	t.Helper()
	resp, err := http.Post(srv.URL+"/api/stoat/auth/session/login", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status %d: %v", resp.StatusCode, out)
	}
	return out
}

func TestConfigShape(t *testing.T) {
	f := newTestFacade(newFakeStore())
	srv := serveFacade(f)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/stoat/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var cfg map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&cfg); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"revolt", "features", "ws", "app", "vapid", "build"} {
		if _, ok := cfg[key]; !ok {
			t.Fatalf("config missing %q", key)
		}
	}
	ws := cfg["ws"].(string)
	if !strings.HasPrefix(ws, "ws://") || !strings.HasSuffix(ws, "/api/stoat/events") {
		t.Fatalf("unexpected ws url %q", ws)
	}
	features := cfg["features"].(map[string]any)
	for _, disabled := range []string{"january", "livekit"} {
		svc := features[disabled].(map[string]any)
		if svc["enabled"] != false {
			t.Fatalf("%s should be disabled", disabled)
		}
	}
	autumn := features["autumn"].(map[string]any)
	if autumn["enabled"] != true {
		t.Fatalf("autumn must be enabled so icons resolve via File.createFileURL")
	}
	if autumnURL, ok := autumn["url"].(string); !ok || !strings.HasSuffix(autumnURL, "/api/stoat/assets") {
		t.Fatalf("unexpected autumn url %q", autumn["url"])
	}
	limits := features["limits"].(map[string]any)
	for _, scope := range []string{"global", "new_user", "default"} {
		if _, ok := limits[scope]; !ok {
			t.Fatalf("limits missing %q", scope)
		}
	}
}

func TestLoginRoundTrip(t *testing.T) {
	st := newFakeStore()
	seedUser(t, st)
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()

	sess := login(t, srv, `{"email":"ada@example.com","password":"correct-horse","friendly_name":"test"}`)
	if sess["result"] != "Success" {
		t.Fatalf("unexpected result: %v", sess)
	}
	for _, key := range []string{"_id", "user_id", "token"} {
		if sess[key] == "" {
			t.Fatalf("session missing %q", key)
		}
	}

	// The issued token authenticates the onboard + sync endpoints.
	req, _ := http.NewRequest("GET", srv.URL+"/api/stoat/onboard/hello", nil)
	req.Header.Set("X-Session-Token", sess["token"].(string))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var hello map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&hello)
	if hello["onboarding"] != false {
		t.Fatalf("expected onboarding=false, got %v", hello)
	}

	// Logout revokes it.
	lreq, _ := http.NewRequest("POST", srv.URL+"/api/stoat/auth/session/logout", nil)
	lreq.Header.Set("X-Session-Token", sess["token"].(string))
	lresp, err := http.DefaultClient.Do(lreq)
	if err != nil {
		t.Fatal(err)
	}
	lresp.Body.Close()
	if lresp.StatusCode != http.StatusOK {
		t.Fatalf("logout status %d", lresp.StatusCode)
	}
	req2, _ := http.NewRequest("GET", srv.URL+"/api/stoat/onboard/hello", nil)
	req2.Header.Set("X-Session-Token", sess["token"].(string))
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked token still accepted: %d", resp2.StatusCode)
	}
}

func TestLoginRejects(t *testing.T) {
	st := newFakeStore()
	seedUser(t, st)
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()

	cases := []struct {
		name   string
		body   string
		status int
	}{
		{"wrong password", `{"email":"ada@example.com","password":"nope"}`, 401},
		{"unknown email", `{"email":"nobody@example.com","password":"x"}`, 401},
		{"mfa variant", `{"mfa_ticket":"abc","friendly_name":"t"}`, 400},
		{"malformed", `not json`, 400},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := http.Post(srv.URL+"/api/stoat/auth/session/login", "application/json", strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var out map[string]any
			_ = json.NewDecoder(resp.Body).Decode(&out)
			if resp.StatusCode != tc.status {
				t.Fatalf("status %d, want %d (%v)", resp.StatusCode, tc.status, out)
			}
			if _, ok := out["type"]; !ok {
				t.Fatalf("error envelope missing type: %v", out)
			}
		})
	}
}

func seedWorld(st *fakeStore, u *domain.User) (charA, charB domain.Character) {
	charA = domain.Character{ID: "char-a", Name: "Aria", Description: "A test oracle"}
	charB = domain.Character{ID: "char-b", Name: "Bram", Description: "A test knight"}
	st.chars = []domain.Character{charA, charB}
	directChar := charA.ID
	st.convs = []domain.Conversation{
		{ID: "conv-direct", UserID: u.ID, CharacterID: &directChar, Kind: domain.ConversationDirect, Title: "Aria"},
		{ID: "conv-group", UserID: u.ID, Kind: domain.ConversationGroup, Title: "Party",
			CharacterIDs: []string{charA.ID, charB.ID}},
		{ID: "conv-empty", UserID: u.ID, Kind: domain.ConversationGroup, Title: "Quiet",
			CharacterIDs: []string{charB.ID}},
	}
	m1 := domain.Message{ID: "msg-1", ConversationID: "conv-direct", Role: domain.RoleUser,
		Content: "hello", CreatedAt: testNow.Add(-time.Hour)}
	m2 := domain.Message{ID: "msg-2", ConversationID: "conv-direct", Role: domain.RoleAssistant,
		Content: "hi", CreatedAt: testNow.Add(-30 * time.Minute)}
	m3 := domain.Message{ID: "msg-3", ConversationID: "conv-group", Role: domain.RoleUser,
		Content: "party?", CreatedAt: testNow.Add(-10 * time.Minute)}
	st.msgs["conv-direct"] = []domain.Message{m1, m2}
	st.msgs["conv-group"] = []domain.Message{m3}
	return charA, charB
}

func authedGet(t *testing.T, srv *httptest.Server, path, token string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest("GET", srv.URL+path, nil)
	req.Header.Set("X-Session-Token", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		_ = json.NewDecoder(resp.Body).Decode(&out)
	}
	return resp.StatusCode, out
}

func TestSyncUnreads(t *testing.T) {
	st := newFakeStore()
	u := seedUser(t, st)
	seedWorld(st, u)
	// Direct room caught up; group room unread; empty room silent.
	st.cursors["conv-direct"] = "msg-2"
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()

	sess := login(t, srv, `{"email":"ada@example.com","password":"correct-horse"}`)
	token := sess["token"].(string)

	// Prime compat IDs through the same minting path Ready uses.
	req, _ := http.NewRequest("GET", srv.URL+"/api/stoat/sync/unreads", nil)
	req.Header.Set("X-Session-Token", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out []any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	// Every visible room is reported with where the reader stopped, and exactly
	// one of them is actually unread. The client compares each last_id against
	// its channel's newest message, so listing only the unread ones -- which is
	// what this used to do -- leaves every other channel looking unread.
	byRoom := map[string]any{}
	for _, e := range out {
		entry := e.(map[string]any)
		byRoom[entry["_id"].(map[string]any)["channel"].(string)] = entry
	}
	if len(byRoom) != 2 {
		t.Fatalf("expected the two rooms with messages, got %d: %v", len(byRoom), out)
	}
	direct, err2 := f.store.CompatID(context.Background(), "channel", "conv-direct", f.now())
	if err2 != nil {
		t.Fatal(err2)
	}
	if byRoom[direct] == nil {
		t.Fatalf("the caught-up room must still be reported: %v", out)
	}
	if byRoom[direct].(map[string]any)["last_id"] == nil {
		t.Fatal("a read room must carry its cursor, or the client cannot tell it is read")
	}

	group, err2 := f.store.CompatID(context.Background(), "channel", "conv-group", f.now())
	if err2 != nil {
		t.Fatal(err2)
	}
	entry := byRoom[group]
	if entry == nil {
		t.Fatalf("the unread room must be reported: %v", out)
	}
	if entry.(map[string]any)["last_id"] != nil {
		t.Fatalf("group room has no cursor, last_id should be null: %v", entry)
	}

	// Mark the group room read at its only message; both rooms now have a cursor,
	// so nothing is reported as unread. The entries stay, because the client
	// needs the cursors to know that.
	st.cursors["conv-group"] = "msg-3"
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	var out2 []any
	_ = json.NewDecoder(resp2.Body).Decode(&out2)
	for _, e := range out2 {
		if e.(map[string]any)["last_id"] == nil {
			t.Fatalf("every caught-up room should carry a cursor: %v", out2)
		}
	}
	if len(out2) != 2 {
		t.Fatalf("both rooms should still be reported with their cursors: %v", out2)
	}

	// Rewind the direct room's cursor: its entry must now report a cursor minted
	// with the message's own creation time, so client-side ULID sort stays
	// correct, while the group room keeps its caught-up one.
	st.cursors["conv-direct"] = "msg-1"
	resp3, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp3.Body.Close()
	var out3 []any
	_ = json.NewDecoder(resp3.Body).Decode(&out3)
	byRoom3 := map[string]any{}
	for _, e := range out3 {
		entry := e.(map[string]any)
		byRoom3[entry["_id"].(map[string]any)["channel"].(string)] = entry
	}
	directEntry := byRoom3[direct]
	if directEntry == nil {
		t.Fatalf("the rewound room must be reported: %v", out3)
	}
	lastID, ok := directEntry.(map[string]any)["last_id"].(string)
	if !ok {
		t.Fatalf("a rewound room should carry a cursor: %v", directEntry)
	}
	if got := st.compatTime[lastID]; !got.Equal(testNow.Add(-time.Hour)) {
		t.Fatalf("cursor id minted with %v, want message created_at", got)
	}
}

func TestWebSocketHandshake(t *testing.T) {
	st := newFakeStore()
	u := seedUser(t, st)
	seedWorld(st, u)
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()

	sess := login(t, srv, `{"email":"ada@example.com","password":"correct-horse"}`)
	wsURL := "ws://" + strings.TrimPrefix(srv.URL, "http://") +
		"/api/stoat/events?format=json&token=" + sess["token"].(string)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close(websocket.StatusNormalClosure, "")

	_, first, err := ws.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var authMsg map[string]any
	_ = json.Unmarshal(first, &authMsg)
	if authMsg["type"] != "Authenticated" {
		t.Fatalf("first frame should be Authenticated: %s", first)
	}

	_, second, err := ws.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var readyMsg map[string]any
	_ = json.Unmarshal(second, &readyMsg)
	if readyMsg["type"] != "Ready" {
		t.Fatalf("second frame should be Ready: %s", second)
	}
	for _, key := range []string{"users", "servers", "channels", "members"} {
		arr, ok := readyMsg[key].([]any)
		if !ok || len(arr) == 0 {
			t.Fatalf("Ready.%s missing or empty", key)
		}
	}
	users := readyMsg["users"].([]any)
	self := users[0].(map[string]any)
	if self["relationship"] != "User" {
		t.Fatalf("first user should be self: %v", self)
	}
	if self["discriminator"] == nil || len(self["discriminator"].(string)) != 4 {
		t.Fatalf("self needs a 4-digit discriminator: %v", self)
	}
	peer := users[1].(map[string]any)
	if bot, ok := peer["bot"].(map[string]any); !ok || bot["owner"] != self["_id"] {
		t.Fatalf("character user must be a bot owned by self: %v", peer)
	}

	channels := readyMsg["channels"].([]any)
	if len(channels) != 3 {
		t.Fatalf("expected 3 rooms, got %d", len(channels))
	}
	names := map[string]string{}
	for _, c := range channels {
		ch := c.(map[string]any)
		if ch["channel_type"] != "TextChannel" {
			t.Fatalf("rooms must project as TextChannel: %v", ch)
		}
		if ch["server"] == nil {
			t.Fatalf("room must belong to a server: %v", ch)
		}
		if _, ok := ch["last_message_id"]; !ok {
			t.Fatalf("channel missing last_message_id key: %v", ch)
		}
		names[ch["_id"].(string)] = ch["name"].(string)
	}
	found := map[string]bool{}
	for _, name := range names {
		found[name] = true
	}
	for _, want := range []string{"Aria", "Party", "Quiet"} {
		if !found[want] {
			t.Fatalf("expected room %q in %v", want, names)
		}
	}

	servers := readyMsg["servers"].([]any)
	if len(servers) != 2 {
		t.Fatalf("expected one server per character, got %d", len(servers))
	}
	for _, s := range servers {
		srv := s.(map[string]any)
		if srv["owner"] != self["_id"] {
			t.Fatalf("server must be self-owned: %v", srv)
		}
		if len(srv["channels"].([]any)) == 0 {
			t.Fatalf("server must list channels: %v", srv)
		}
		icon, ok := srv["icon"].(map[string]any)
		if !ok || icon["tag"] != "avatars" {
			t.Fatalf("server needs an avatars icon DTO: %v", srv)
		}
	}
}

// The deterministic placeholder avatar must resolve through the assets
// route that the client builds File URLs from.
func TestAssetsAvatarEndpoint(t *testing.T) {
	st := newFakeStore()
	seedUser(t, st)
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)
	// Ready primes avatar names into the id->name cache.
	ws := dialEvents(t, srv, token)
	defer ws.Close(websocket.StatusNormalClosure, "")
	selfID, _ := st.CompatID(context.Background(), "user", "user-1", testNow)
	req, _ := http.NewRequest("GET", srv.URL+"/api/stoat/assets/avatars/"+selfID, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Type"), "svg") {
		t.Fatalf("avatar asset status %d type %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if !strings.Contains(string(raw), ">A<") {
		t.Fatalf("avatar asset must carry the initial: %s", raw)
	}
}

func TestWebSocketRejects(t *testing.T) {
	st := newFakeStore()
	seedUser(t, st)
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()
	base := "ws://" + strings.TrimPrefix(srv.URL, "http://") + "/api/stoat/events"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// A bogus token completes the handshake and is rejected inside the
	// protocol with an InvalidSession Error frame (see
	// TestWebSocketRevokedTokenGetsInvalidSessionFrame for the why).
	ws, _, err := websocket.Dial(ctx, base+"?format=json&token=bogus", nil)
	if err != nil {
		t.Fatalf("bad token dial must succeed: %v", err)
	}
	defer ws.Close(websocket.StatusNormalClosure, "")
	_, raw, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(raw), "InvalidSession") {
		t.Fatalf("expected InvalidSession frame, got: %s", raw)
	}

	if _, _, err := websocket.Dial(ctx, base+"?format=msgpack&token=x", nil); err == nil {
		t.Fatal("non-json format should fail the handshake")
	}
}

func TestCharacterlessRoomStaysUsable(t *testing.T) {
	st := newFakeStore()
	u := seedUser(t, st)
	st.convs = []domain.Conversation{
		{ID: "conv-legacy", UserID: u.ID, Kind: domain.ConversationDirect, Title: "Old notes"},
	}
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()

	sess := login(t, srv, `{"email":"ada@example.com","password":"correct-horse"}`)
	wsURL := "ws://" + strings.TrimPrefix(srv.URL, "http://") +
		"/api/stoat/events?format=json&token=" + sess["token"].(string)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close(websocket.StatusNormalClosure, "")
	_, _, _ = ws.Read(ctx) // Authenticated
	_, second, err := ws.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var readyMsg map[string]any
	_ = json.Unmarshal(second, &readyMsg)
	channels := readyMsg["channels"].([]any)
	if len(channels) != 1 {
		t.Fatalf("expected the legacy room, got %v", channels)
	}
	ch := channels[0].(map[string]any)
	if ch["channel_type"] != "TextChannel" {
		t.Fatalf("character-less room must project as TextChannel, got %v", ch["channel_type"])
	}
	if ch["name"] != "Old notes" {
		t.Fatalf("legacy room keeps its title, got %v", ch["name"])
	}
}

// A revoked/unknown session token must be rejected INSIDE the websocket
// protocol (an InvalidSession Error frame), never as an HTTP handshake
// 401: a handshake rejection reaches the client as a generic socket
// error, which its lifecycle reads as TemporaryFailure — the endless
// reconnect loop that strands a suspended user on the connecting
// screen with no path back to login.
func TestWebSocketRevokedTokenGetsInvalidSessionFrame(t *testing.T) {
	st := newFakeStore()
	u := seedUser(t, st)
	seedWorld(st, u)
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()

	sess := login(t, srv, `{"email":"ada@example.com","password":"correct-horse"}`)
	// Revoke every session server-side, mirroring suspension.
	if _, err := st.DeleteSessionsForUser(context.Background(), u.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}

	wsURL := "ws://" + strings.TrimPrefix(srv.URL, "http://") +
		"/api/stoat/events?format=json&token=" + sess["token"].(string)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial must succeed (rejection happens in-protocol): %v", err)
	}
	defer ws.Close(websocket.StatusNormalClosure, "")

	_, raw, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read error frame: %v", err)
	}
	var frame struct {
		Type string `json:"type"`
		Data struct {
			Type string `json:"type"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &frame); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if frame.Type != "Error" || frame.Data.Type != "InvalidSession" {
		t.Fatalf("expected Error/InvalidSession frame, got: %s", raw)
	}
}

// A live token on a suspended account gets the same frame treatment.
func TestWebSocketSuspendedUserGetsInvalidSessionFrame(t *testing.T) {
	st := newFakeStore()
	u := seedUser(t, st)
	seedWorld(st, u)
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()

	sess := login(t, srv, `{"email":"ada@example.com","password":"correct-horse"}`)
	if err := st.SetSuspended(context.Background(), u.ID, true); err != nil {
		t.Fatalf("suspend: %v", err)
	}

	wsURL := "ws://" + strings.TrimPrefix(srv.URL, "http://") +
		"/api/stoat/events?format=json&token=" + sess["token"].(string)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer ws.Close(websocket.StatusNormalClosure, "")

	_, raw, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(raw), "InvalidSession") {
		t.Fatalf("expected InvalidSession frame, got: %s", raw)
	}
}

// Both doors must refuse test accounts identically: the facade used to
// lack the choke, so it would ban accounts the first party spared.
func TestFacadeSuspendRefusesTestAccount(t *testing.T) {
	st := newFakeStore()
	u := seedUser(t, st)
	f := newTestFacade(st)
	st.SetTestAccount(u.ID, true)

	f.suspend(context.Background(), u.ID, "iphash-x", "underage_self_report")
	if u.Suspended {
		t.Fatal("facade must not suspend test accounts")
	}
	found := false
	for _, a := range st.enforceLog {
		if a == "test_account_would_suspend" {
			found = true
		}
	}
	if !found {
		t.Fatalf("refusal must be logged: %v", st.enforceLog)
	}
}

// Facade suspend happy path still bans, flags linkage, and files the
// appeal receipt (devices nil here: the ban/IP/flag chain is covered
// by the first-party integration test with a real devices store).
func TestFacadeSuspendHappyPath(t *testing.T) {
	st := newFakeStore()
	u := seedUser(t, st)
	f := newTestFacade(st)

	f.suspend(context.Background(), u.ID, "iphash-y", "underage_self_report")
	if !u.Suspended {
		t.Fatal("facade must suspend normal accounts")
	}
	if !u.CoinEarningBlocked {
		t.Fatal("facade must block earning")
	}
}
