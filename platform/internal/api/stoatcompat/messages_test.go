package stoatcompat

// Messaging tests drive the full send/history/mutation surface through HTTP
// plus a live WebSocket, proving the broadcast fan-out as well as the
// projections. Generation is a scripted fake; the production Generator is
// covered by the api package's own tests.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/mst/charplatform/internal/domain"
)

type genCall struct {
	charID  string
	history []domain.Message
}

type fakeGenerator struct {
	calls      []genCall
	quota      bool
	failSecond bool
	st         *fakeStore
	uid        string
}

// Models implements the generator contract. The fake advertises two so the
// picker's accept/refuse behaviour can be tested.
func (g *fakeGenerator) Models(_ context.Context) ([]ModelOption, error) {
	return []ModelOption{
		{ID: "lightweight", Default: true},
		{ID: "storyweaver", Heavy: true, Cost: 2},
	}, nil
}

func (g *fakeGenerator) GenerateReply(_ context.Context, u *domain.User, conv *domain.Conversation, char *domain.Character, history []domain.Message) (*domain.Message, error) {
	g.calls = append(g.calls, genCall{charID: char.ID, history: history})
	if g.quota {
		return nil, &QuotaError{Reason: "out of coins"}
	}
	if g.failSecond && len(g.calls) == 2 {
		return nil, fmt.Errorf("model exploded")
	}
	// Like the production generator, replies are persisted: later speakers
	// in a fan-out must see earlier turns in reloaded history.
	charID := char.ID
	m := &domain.Message{
		ID: newPlatformID(), ConversationID: conv.ID, Role: domain.RoleAssistant,
		CharacterID: &charID, Content: "reply from " + char.Name,
	}
	if err := g.st.AddMessage(context.Background(), g.uid, m); err != nil {
		return nil, err
	}
	cp := *m
	return &cp, nil
}

func withGen(st *fakeStore, u *domain.User, quota ...bool) *fakeGenerator {
	q := len(quota) > 0 && quota[0]
	return &fakeGenerator{st: st, uid: u.ID, quota: q}
}

func seedMessaging(t *testing.T, st *fakeStore) (*domain.User, domain.Character, domain.Character) {
	t.Helper()
	u := seedUser(t, st)
	charA := domain.Character{ID: "char-a", Name: "Aria", Description: "oracle"}
	charB := domain.Character{ID: "char-b", Name: "Bram", Description: "knight"}
	st.chars = []domain.Character{charA, charB}
	directChar := charA.ID
	st.convs = []domain.Conversation{
		{ID: "conv-direct", UserID: u.ID, CharacterID: &directChar, Kind: domain.ConversationDirect, Title: "Aria"},
		{ID: "conv-group", UserID: u.ID, Kind: domain.ConversationGroup, Title: "Party",
			CharacterIDs: []string{charA.ID, charB.ID}},
	}
	author := u.ID
	charACopy := charA.ID
	st.msgs["conv-direct"] = []domain.Message{
		{ID: "msg-1", ConversationID: "conv-direct", AuthorUserID: &author, Role: domain.RoleUser,
			Content: "hello", CreatedAt: testNow.Add(-time.Hour)},
		{ID: "msg-2", ConversationID: "conv-direct", Role: domain.RoleAssistant, CharacterID: &charACopy,
			Content: "hi there", CreatedAt: testNow.Add(-30 * time.Minute)},
	}
	return u, charA, charB
}

func channelCompat(t *testing.T, st *fakeStore, convID string) string {
	t.Helper()
	id, err := st.CompatID(context.Background(), "channel", convID, testNow)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func messageCompat(t *testing.T, st *fakeStore, msgID string) string {
	t.Helper()
	id, err := st.CompatID(context.Background(), "message", msgID, testNow)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func doJSON(t *testing.T, method, url, token, body string) (int, map[string]any) {
	t.Helper()
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("X-Session-Token", token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return resp.StatusCode, out
}

func doJSONList(t *testing.T, method, url, token, body string) (int, []any) {
	t.Helper()
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("X-Session-Token", token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out []any
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("expected JSON array, got %s", raw)
		}
	}
	return resp.StatusCode, out
}

// dialEvents opens a socket and consumes the boot frames, returning the
// connection positioned at live traffic.
func dialEvents(t *testing.T, srv *httptest.Server, token string) *websocket.Conn {
	t.Helper()
	wsURL := "ws://" + strings.TrimPrefix(srv.URL, "http://") +
		"/api/stoat/events?format=json&token=" + token
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close(websocket.StatusNormalClosure, "") })
	if _, _, err := ws.Read(ctx); err != nil { // Authenticated
		t.Fatal(err)
	}
	if _, _, err := ws.Read(ctx); err != nil { // Ready
		t.Fatal(err)
	}
	return ws
}

func readFrame(t *testing.T, ws *websocket.Conn) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, raw, err := ws.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("bad frame: %s", raw)
	}
	return out
}

func loginToken(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	return login(t, srv, `{"email":"ada@example.com","password":"correct-horse"}`)["token"].(string)
}

func TestHistoryProjection(t *testing.T) {
	st := newFakeStore()
	u, _, _ := seedMessaging(t, st)
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)
	ch := channelCompat(t, st, "conv-direct")

	status, msgs := doJSONList(t, "GET", srv.URL+"/api/stoat/channels/"+ch+"/messages?limit=50", token, "")
	if status != 200 {
		t.Fatalf("status %d: %v", status, msgs)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages, got %v", msgs)
	}
	// Latest-first: the character reply comes before the user turn.
	first := msgs[0].(map[string]any)
	second := msgs[1].(map[string]any)
	if first["content"] != "hi there" || second["content"] != "hello" {
		t.Fatalf("wrong order: %v %v", first["content"], second["content"])
	}
	selfID, _ := st.CompatID(context.Background(), "user", u.ID, testNow)
	if second["author"] != selfID {
		t.Fatalf("user turn must name self: %v", second)
	}
	ariaID, _ := st.CompatID(context.Background(), "character-user", "char-a", testNow)
	if first["author"] != ariaID {
		t.Fatalf("character turn must name the character-user: %v", first)
	}
	if _, ok := first["masquerade"]; !ok {
		t.Fatalf("character turn needs a masquerade: %v", first)
	}

	// Pagination: before the reply returns only the older turn.
	replyCompat := messageCompat(t, st, "msg-2")
	status, msgs = doJSONList(t, "GET", srv.URL+"/api/stoat/channels/"+ch+"/messages?before="+replyCompat, token, "")
	if status != 200 || len(msgs) != 1 || msgs[0].(map[string]any)["content"] != "hello" {
		t.Fatalf("before-anchor failed: %d %v", status, msgs)
	}

	// Unknown channel and unknown anchor both 404 without leaking.
	if status, _ := doJSON(t, "GET", srv.URL+"/api/stoat/channels/bogus/messages", token, ""); status != 404 {
		t.Fatalf("unknown channel status %d", status)
	}

	// The client's hydration path always asks for bundled users.
	status, out := doJSON(t, "GET", srv.URL+"/api/stoat/channels/"+ch+"/messages?limit=50&include_users=true", token, "")
	if status != 200 {
		t.Fatalf("bundled history status %d", status)
	}
	bundled, ok := out["messages"].([]any)
	if !ok || len(bundled) != 2 {
		t.Fatalf("bundled history must carry messages: %v", out)
	}
	bundledUsers, ok := out["users"].([]any)
	if !ok || len(bundledUsers) != 2 {
		t.Fatalf("bundled history must carry both authors: %v", out)
	}
	if status, _ := doJSON(t, "GET", srv.URL+"/api/stoat/channels/"+ch+"/messages?before=bogus", token, ""); status != 404 {
		t.Fatalf("unknown anchor status %d", status)
	}
}

func TestSendDirectWithReply(t *testing.T) {
	st := newFakeStore()
	u, _, _ := seedMessaging(t, st)
	f := newTestFacade(st)
	gen := withGen(st, u)
	f.SetGenerator(gen)
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)
	ws := dialEvents(t, srv, token)
	ch := channelCompat(t, st, "conv-direct")

	req, _ := http.NewRequest("POST", srv.URL+"/api/stoat/channels/"+ch+"/messages",
		strings.NewReader(`{"content":"how are you?"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Session-Token", token)
	req.Header.Set("Idempotency-Key", "key-1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var created map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&created)
	if resp.StatusCode != 201 {
		t.Fatalf("status %d: %v", resp.StatusCode, created)
	}
	selfID, _ := st.CompatID(context.Background(), "user", u.ID, testNow)
	if created["author"] != selfID || created["content"] != "how are you?" {
		t.Fatalf("bad created DTO: %v", created)
	}

	if len(gen.calls) != 1 {
		t.Fatalf("expected 1 generation, got %d", len(gen.calls))
	}
	if gen.calls[0].charID != "char-a" {
		t.Fatalf("direct reply must come from Aria: %+v", gen.calls[0])
	}
	last := gen.calls[0].history[len(gen.calls[0].history)-1]
	if last.Content != "how are you?" {
		t.Fatalf("history must end with the new turn: %+v", last)
	}

	// Both turns arrive live: the user message, then Aria's reply, wrapped
	// in a typing indicator for the generation window.
	userEv := readFrame(t, ws)
	startEv := readFrame(t, ws)
	stopEv := readFrame(t, ws)
	replyEv := readFrame(t, ws)
	if userEv["type"] != "Message" || userEv["_id"] != created["_id"] {
		t.Fatalf("first event must be the user message: %v", userEv)
	}
	ariaID, _ := st.CompatID(context.Background(), "character-user", "char-a", fakeClock)
	if startEv["type"] != "ChannelStartTyping" || startEv["user"] != ariaID {
		t.Fatalf("typing must start for Aria: %v", startEv)
	}
	if replyEv["type"] != "Message" || replyEv["content"] != "reply from Aria" {
		t.Fatalf("second event must be the reply: %v", replyEv)
	}
	if replyEv["author"] != ariaID {
		t.Fatalf("reply must name Aria: %v", replyEv)
	}
	if stopEv["type"] != "ChannelStopTyping" || stopEv["user"] != ariaID {
		t.Fatalf("typing must stop for Aria: %v", stopEv)
	}
	if _, ok := replyEv["user"]; !ok {
		t.Fatalf("events must embed the author: %v", replyEv)
	}
}

func TestSendGroupFansOutInOrder(t *testing.T) {
	st := newFakeStore()
	u, _, _ := seedMessaging(t, st)
	f := newTestFacade(st)
	gen := withGen(st, u)
	f.SetGenerator(gen)
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)
	ws := dialEvents(t, srv, token)
	ch := channelCompat(t, st, "conv-group")

	status, created := doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+ch+"/messages", token,
		`{"content":"hello party"}`)
	if status != 201 {
		t.Fatalf("status %d: %v", status, created)
	}
	if len(gen.calls) != 2 {
		t.Fatalf("expected 2 generations, got %d", len(gen.calls))
	}
	if gen.calls[0].charID != "char-a" || gen.calls[1].charID != "char-b" {
		t.Fatalf("roster order violated: %+v", gen.calls)
	}
	// Bram's history must include Aria's earlier reply (sequential fan-out).
	found := false
	for _, m := range gen.calls[1].history {
		if m.Content == "reply from Aria" {
			found = true
		}
	}
	if !found {
		t.Fatalf("second speaker must see the first reply: %+v", gen.calls[1].history)
	}
	replies := []map[string]any{}
	for i := 0; i < 7; i++ {
		ev := readFrame(t, ws)
		if ev["type"] != "Message" && ev["type"] != "ChannelStartTyping" && ev["type"] != "ChannelStopTyping" {
			t.Fatalf("expected Message/typing event, got %v", ev)
		}
		if ev["type"] == "Message" && ev["_id"] != created["_id"] {
			replies = append(replies, ev)
		}
	}
	if len(replies) != 2 {
		t.Fatalf("expected 2 group replies, got %d", len(replies))
	}
}

func TestSendCarriesNonce(t *testing.T) {
	st := newFakeStore()
	seedMessaging(t, st)
	f := newTestFacade(st)
	// No generator: the persisted user turn is the whole story here.
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)
	ws := dialEvents(t, srv, token)
	ch := channelCompat(t, st, "conv-direct")

	req, _ := http.NewRequest("POST", srv.URL+"/api/stoat/channels/"+ch+"/messages",
		strings.NewReader(`{"content":"nonce check"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Session-Token", token)
	req.Header.Set("Idempotency-Key", "nonce-key-1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var created map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&created)
	if resp.StatusCode != 201 {
		t.Fatalf("status %d: %v", resp.StatusCode, created)
	}
	if created["nonce"] != "nonce-key-1" {
		t.Fatalf("response must echo the nonce: %v", created)
	}
	ev := readFrame(t, ws)
	if ev["type"] != "Message" || ev["nonce"] != "nonce-key-1" {
		t.Fatalf("broadcast must carry the nonce: %v", ev)
	}

	// History projects it too, so fetched rows reconcile as well.
	_, msgs := doJSONList(t, "GET", srv.URL+"/api/stoat/channels/"+ch+"/messages?limit=50", token, "")
	top := msgs[0].(map[string]any)
	if top["content"] != "nonce check" || top["nonce"] != "nonce-key-1" {
		t.Fatalf("history must carry the nonce: %v", top)
	}
}

func TestSendGroupSurvivesSpeakerFailure(t *testing.T) {
	st := newFakeStore()
	u, _, _ := seedMessaging(t, st)
	f := newTestFacade(st)
	gen := withGen(st, u)
	gen.failSecond = true
	f.SetGenerator(gen)
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)
	ws := dialEvents(t, srv, token)
	ch := channelCompat(t, st, "conv-group")

	status, created := doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+ch+"/messages", token,
		`{"content":"party with a dropout"}`)
	if status != 201 {
		t.Fatalf("partial fan-out must still be 201, got %d: %v", status, created)
	}
	// Drain: user + startA + stopA + replyA + startB + stopB, no replyB, no panic.
	seenReply := 0
	for i := 0; i < 6; i++ {
		ev := readFrame(t, ws)
		if ev["type"] == "Message" && ev["_id"] != created["_id"] {
			seenReply++
		}
	}
	if seenReply != 1 {
		t.Fatalf("expected exactly 1 reply after a speaker failure, got %d", seenReply)
	}
}

func TestSendIsIdempotent(t *testing.T) {
	st := newFakeStore()
	u, _, _ := seedMessaging(t, st)
	f := newTestFacade(st)
	gen := withGen(st, u)
	f.SetGenerator(gen)
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)
	ch := channelCompat(t, st, "conv-direct")

	post := func() (int, map[string]any) {
		req, _ := http.NewRequest("POST", srv.URL+"/api/stoat/channels/"+ch+"/messages",
			strings.NewReader(`{"content":"once only"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Session-Token", token)
		req.Header.Set("Idempotency-Key", "same-key")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	s1, first := post()
	s2, second := post()
	if s1 != 201 || s2 != 200 {
		t.Fatalf("replay must return 200, got %d then %d", s1, s2)
	}
	if first["_id"] != second["_id"] {
		t.Fatalf("replay must return the original row: %v vs %v", first, second)
	}
	if len(gen.calls) != 1 {
		t.Fatalf("replay must not regenerate, calls=%d", len(gen.calls))
	}
}

func TestSendQuotaRetractsTurn(t *testing.T) {
	st := newFakeStore()
	u, _, _ := seedMessaging(t, st)
	f := newTestFacade(st)
	f.SetGenerator(withGen(st, u, true))
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)
	ch := channelCompat(t, st, "conv-direct")

	status, out := doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+ch+"/messages", token,
		`{"content":"can I afford this?"}`)
	if status != 402 {
		t.Fatalf("quota refusal must be 402, got %d: %v", status, out)
	}
	if out["type"] != "InsufficientQuota" {
		t.Fatalf("quota error type wrong: %v", out)
	}
	// The user turn was retracted: history shows only the seeded rows.
	_, msgs := doJSONList(t, "GET", srv.URL+"/api/stoat/channels/"+ch+"/messages?limit=50", token, "")
	if len(msgs) != 2 {
		t.Fatalf("retracted turn must vanish, got %v", msgs)
	}
}

func TestSendValidation(t *testing.T) {
	st := newFakeStore()
	seedMessaging(t, st)
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)
	ch := channelCompat(t, st, "conv-direct")

	for name, body := range map[string]string{
		"empty":   `{"content":"  "}`,
		"too big": fmt.Sprintf(`{"content":%q}`, strings.Repeat("x", 4001)),
		"junk":    `not json`,
	} {
		if status, _ := doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+ch+"/messages", token, body); status != 400 {
			t.Fatalf("%s: status %d", name, status)
		}
	}
}

func TestEditDelete(t *testing.T) {
	st := newFakeStore()
	seedMessaging(t, st)
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)
	ws := dialEvents(t, srv, token)
	ch := channelCompat(t, st, "conv-direct")
	own := messageCompat(t, st, "msg-1")
	chars := messageCompat(t, st, "msg-2")

	status, out := doJSON(t, "PATCH", srv.URL+"/api/stoat/channels/"+ch+"/messages/"+own, token,
		`{"content":"hello edited"}`)
	if status != 200 || out["content"] != "hello edited" {
		t.Fatalf("edit failed: %d %v", status, out)
	}
	if _, ok := out["edited"]; !ok {
		t.Fatalf("edited timestamp missing: %v", out)
	}
	ev := readFrame(t, ws)
	if ev["type"] != "MessageUpdate" || ev["content"] != "hello edited" {
		t.Fatalf("bad update event: %v", ev)
	}

	// Character turns are not editable by the caller.
	if status, _ := doJSON(t, "PATCH", srv.URL+"/api/stoat/channels/"+ch+"/messages/"+chars, token,
		`{"content":"hijack"}`); status != 404 {
		t.Fatalf("character edit status %d", status)
	}

	// Delete tombstones the row and broadcasts the removal.
	if status, _ := doJSON(t, "DELETE", srv.URL+"/api/stoat/channels/"+ch+"/messages/"+own, token, ""); status != 200 {
		t.Fatalf("delete status %d", status)
	}
	del := readFrame(t, ws)
	if del["type"] != "MessageDelete" || del["id"] != own {
		t.Fatalf("bad delete event: %v", del)
	}
	_, msgs := doJSONList(t, "GET", srv.URL+"/api/stoat/channels/"+ch+"/messages?limit=50", token, "")
	if len(msgs) != 1 {
		t.Fatalf("tombstoned row must vanish, got %v", msgs)
	}
}

func TestPinsAndSearch(t *testing.T) {
	st := newFakeStore()
	seedMessaging(t, st)
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)
	ws := dialEvents(t, srv, token)
	ch := channelCompat(t, st, "conv-direct")
	target := messageCompat(t, st, "msg-2")

	if status, _ := doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+ch+"/messages/"+target+"/pin", token, ""); status != 200 {
		t.Fatalf("pin status %d", status)
	}
	ev := readFrame(t, ws)
	if ev["type"] != "MessageUpdate" || ev["pinned"] != true {
		t.Fatalf("bad pin event: %v", ev)
	}

	// Pinned-only search (the fork's pins panel) finds it.
	status, out := doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+ch+"/search", token,
		`{"pinned":true,"sort":"Latest","include_users":true}`)
	if status != 200 {
		t.Fatalf("search status %d", status)
	}
	if len(out["messages"].([]any)) != 1 {
		t.Fatalf("pinned search must find one: %v", out)
	}
	if len(out["users"].([]any)) != 1 {
		t.Fatalf("search must include the author: %v", out)
	}

	// Text search matches content, and query+pinned is rejected.
	status, out = doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+ch+"/search", token,
		`{"query":"hi there","include_users":true}`)
	if status != 200 || len(out["messages"].([]any)) != 1 {
		t.Fatalf("text search failed: %d %v", status, out)
	}
	if status, _ := doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+ch+"/search", token,
		`{"query":"x","pinned":true}`); status != 400 {
		t.Fatalf("query+pinned status %d", status)
	}

	if status, _ := doJSON(t, "DELETE", srv.URL+"/api/stoat/channels/"+ch+"/messages/"+target+"/pin", token, ""); status != 200 {
		t.Fatalf("unpin status %d", status)
	}
	_ = readFrame(t, ws) // unpin update
	_, out = doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+ch+"/search", token, `{"pinned":true}`)
	if len(out["messages"].([]any)) != 0 {
		t.Fatalf("unpinned row must leave search: %v", out)
	}
}

func TestReactions(t *testing.T) {
	st := newFakeStore()
	u, _, _ := seedMessaging(t, st)
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)
	ws := dialEvents(t, srv, token)
	ch := channelCompat(t, st, "conv-direct")
	target := messageCompat(t, st, "msg-2")
	selfID, _ := st.CompatID(context.Background(), "user", u.ID, testNow)

	req, _ := http.NewRequest("PUT", srv.URL+"/api/stoat/channels/"+ch+"/messages/"+target+"/reactions/❤️", nil)
	req.Header.Set("X-Session-Token", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("react status %d", resp.StatusCode)
	}
	ev := readFrame(t, ws)
	reacts := ev["reactions"].(map[string]any)
	if fmt.Sprint(reacts["❤️"]) != fmt.Sprintf("[%s]", selfID) {
		t.Fatalf("reaction must name the protocol user, got %v", reacts)
	}

	if status, _ := doJSON(t, "DELETE", srv.URL+"/api/stoat/channels/"+ch+"/messages/"+target+"/reactions/❤️", token, ""); status != 200 {
		t.Fatalf("unreact status %d", status)
	}
	ev = readFrame(t, ws)
	if len(ev["reactions"].(map[string]any)) != 0 {
		t.Fatalf("reactions must clear: %v", ev)
	}
}

func TestAckClearsUnreads(t *testing.T) {
	st := newFakeStore()
	seedMessaging(t, st)
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)
	ch := channelCompat(t, st, "conv-direct")

	// One unread room before the ack.
	req, _ := http.NewRequest("GET", srv.URL+"/api/stoat/sync/unreads", nil)
	req.Header.Set("X-Session-Token", token)
	resp, _ := http.DefaultClient.Do(req)
	var before []any
	_ = json.NewDecoder(resp.Body).Decode(&before)
	resp.Body.Close()
	if len(before) != 1 {
		t.Fatalf("expected 1 unread, got %v", before)
	}

	latest := messageCompat(t, st, "msg-2")
	areq, _ := http.NewRequest("PUT", srv.URL+"/api/stoat/channels/"+ch+"/ack/"+latest, nil)
	areq.Header.Set("X-Session-Token", token)
	aresp, err := http.DefaultClient.Do(areq)
	if err != nil {
		t.Fatal(err)
	}
	aresp.Body.Close()
	if aresp.StatusCode != 200 {
		t.Fatalf("ack status %d", aresp.StatusCode)
	}
	resp2, _ := http.DefaultClient.Do(req)
	var after []any
	_ = json.NewDecoder(resp2.Body).Decode(&after)
	resp2.Body.Close()
	// The room stays in the list -- the client needs its read cursor -- but it
	// must no longer be reported as unread.
	for _, e := range after {
		entry := e.(map[string]any)
		if entry["_id"].(map[string]any)["channel"] != ch {
			continue
		}
		if entry["last_id"] != latest {
			t.Fatalf("after acking, the cursor should equal the newest message: %v", entry)
		}
	}
}

func TestCreateGroup(t *testing.T) {
	st := newFakeStore()
	u, _, _ := seedMessaging(t, st)
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)
	_ = u

	ariaID, _ := st.CompatID(context.Background(), "character-user", "char-a", fakeClock)
	bramID, _ := st.CompatID(context.Background(), "character-user", "char-b", fakeClock)

	status, out := doJSON(t, "POST", srv.URL+"/api/stoat/channels/group", token,
		`{"name":"Duo","recipients":["`+ariaID+`","`+bramID+`"]}`)
	if status != 201 || out["channel_type"] != "TextChannel" || out["name"] != "Duo" {
		t.Fatalf("group create failed: %d %v", status, out)
	}

	// Default title joins participant names.
	status, out = doJSON(t, "POST", srv.URL+"/api/stoat/channels/group", token,
		`{"recipients":["`+ariaID+`"]}`)
	if status != 201 || out["name"] != "Aria" {
		t.Fatalf("default title failed: %d %v", status, out)
	}

	for name, body := range map[string]string{
		"empty roster":   `{"recipients":[]}`,
		"unknown peer":   `{"recipients":["01234567890123456789012345"]}`,
		"duplicate peer": `{"recipients":["` + ariaID + `","` + ariaID + `"]}`,
		"junk":           `not json`,
	} {
		if status, _ := doJSON(t, "POST", srv.URL+"/api/stoat/channels/group", token, body); status < 400 {
			t.Fatalf("%s: status %d", name, status)
		}
	}
	if status, _ := doJSON(t, "POST", srv.URL+"/api/stoat/channels/group", "", `{"recipients":[]}`); status != 401 {
		t.Fatalf("unauthenticated status %d", status)
	}
}

func TestServerMembersAndAvatarAndUnknown(t *testing.T) {
	st := newFakeStore()
	u, _, _ := seedMessaging(t, st)
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)

	srvID, err := st.CompatID(context.Background(), "server", "char-a", fakeClock)
	if err != nil {
		t.Fatal(err)
	}
	status, out := doJSON(t, "GET", srv.URL+"/api/stoat/servers/"+srvID+"/members", token, "")
	if status != 200 {
		t.Fatalf("members status %d", status)
	}
	if len(out["members"].([]any)) != 2 || len(out["users"].([]any)) != 2 {
		t.Fatalf("members must be self + aria: %v", out)
	}
	if status, _ := doJSON(t, "GET", srv.URL+"/api/stoat/servers/01234567890123456789012345/members", token, ""); status != 404 {
		t.Fatalf("unknown server status %d", status)
	}

	ariaID, _ := st.CompatID(context.Background(), "character-user", "char-a", fakeClock)
	// The user record is projected first (as Ready does), which records the
	// display name the avatar endpoint initials.
	if status, _ := doJSON(t, "GET", srv.URL+"/api/stoat/users/"+ariaID, token, ""); status != 200 {
		t.Fatalf("user lookup status %d", status)
	}
	req, _ := http.NewRequest("GET", srv.URL+"/api/stoat/users/"+ariaID+"/default_avatar", nil)
	req.Header.Set("X-Session-Token", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Type"), "svg") {
		t.Fatalf("avatar status %d type %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if !strings.Contains(string(raw), ">A<") {
		t.Fatalf("avatar must carry the initial: %s", raw)
	}

	// Unknown facade paths answer JSON, never the SPA shell.
	status, out = doJSON(t, "GET", srv.URL+"/api/stoat/nope/nothing", token, "")
	if status != 404 || out["type"] != "UnknownEndpoint" {
		t.Fatalf("unknown path: %d %v", status, out)
	}
	_ = u
}

func TestUserAndChannelEndpoints(t *testing.T) {
	st := newFakeStore()
	u, charA, _ := seedMessaging(t, st)
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)

	// @me and self id resolve; strangers 404.
	for _, id := range []string{"@me"} {
		if status, out := doJSON(t, "GET", srv.URL+"/api/stoat/users/"+id, token, ""); status != 200 || out["relationship"] != "User" {
			t.Fatalf("self lookup %s: %d %v", id, status, out)
		}
	}
	ariaID, _ := st.CompatID(context.Background(), "character-user", charA.ID, testNow)
	if status, out := doJSON(t, "GET", srv.URL+"/api/stoat/users/"+ariaID, token, ""); status != 200 || out["username"] != "Aria" {
		t.Fatalf("character lookup: %d %v", status, out)
	}
	if status, out := doJSON(t, "GET", srv.URL+"/api/stoat/users/"+ariaID+"/profile", token, ""); status != 200 || out["content"] == nil {
		t.Fatalf("character profile needs content: %d %v", status, out)
	}
	if status, _ := doJSON(t, "GET", srv.URL+"/api/stoat/users/01234567890123456789012345", token, ""); status != 404 {
		t.Fatalf("unknown user status %d", status)
	}
	_ = u

	// openDM returns the existing direct room, then reuses it.
	status, dm := doJSON(t, "GET", srv.URL+"/api/stoat/users/"+ariaID+"/dm", token, "")
	if status != 200 || dm["channel_type"] != "TextChannel" || dm["name"] != "Aria" {
		t.Fatalf("openDM: %d %v", status, dm)
	}
	_, dm2 := doJSON(t, "GET", srv.URL+"/api/stoat/users/"+ariaID+"/dm", token, "")
	if dm["_id"] != dm2["_id"] {
		t.Fatalf("openDM must reuse the room: %v vs %v", dm, dm2)
	}

	// Channel fetch + members.
	ch := channelCompat(t, st, "conv-group")
	if status, out := doJSON(t, "GET", srv.URL+"/api/stoat/channels/"+ch, token, ""); status != 200 || out["name"] != "Party" {
		t.Fatalf("channel fetch: %d %v", status, out)
	}
	if status, out := doJSONList(t, "GET", srv.URL+"/api/stoat/channels/"+ch+"/members", token, ""); status != 200 || len(out) != 3 {
		t.Fatalf("members must be self + 2 characters: %d %v", status, out)
	}
	if status, out := doJSONList(t, "GET", srv.URL+"/api/stoat/users/dms", token, ""); status != 200 || len(out) != 0 {
		t.Fatalf("dm index must be empty: %d %v", status, out)
	}
}

func characterCompatID(t *testing.T, st *fakeStore, charID string) string {
	t.Helper()
	id, err := st.CompatID(context.Background(), "server", charID, testNow)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// A quota refusal withdraws the user turn, and the client has to be told. The
// turn is broadcast before generation runs, so a server-side-only retraction
// leaves it rendered until the next history read -- which is how one out-of-coins
// refusal came to look like a message sent twice.
func TestQuotaRefusalRetractsTheTurnForTheClient(t *testing.T) {
	st := newFakeStore()
	u, _, _ := seedMessaging(t, st)
	f := newTestFacade(st)
	// The gate refuses the reply.
	f.gen = withGen(st, u, true)
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)
	ws := dialEvents(t, srv, token)
	ch := channelCompat(t, st, "conv-direct")

	status, _ := doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+ch+"/messages", token,
		`{"content":"buy me a map"}`)
	if status != http.StatusPaymentRequired {
		t.Fatalf("expected 402, got %d", status)
	}
	// The client must receive both the turn and its withdrawal.
	first := readUntil(t, ws, "Message")
	del := readUntil(t, ws, "MessageDelete")
	if del["id"] != first["_id"] {
		t.Fatalf("withdrew %v but broadcast %v", del["id"], first["_id"])
	}
	if del["channel"] != ch {
		t.Fatalf("withdrawal carries channel %v, want %v", del["channel"], ch)
	}
}
