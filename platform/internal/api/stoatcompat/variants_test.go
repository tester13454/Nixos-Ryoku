package stoatcompat

// Re-roll and take-switching tests. The rules under test are the ones a reader
// would notice:
//
//   - a re-roll does not destroy the reply it replaces
//   - exactly one take is ever visible
//   - stepping back shows the earlier take again, in place
//   - a re-roll is generated against the conversation *before* the turn, never
//     primed by the reply it is replacing
//   - a refused re-roll (quota) leaves the transcript exactly as it was
//   - only the newest character reply can be re-rolled

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// dialReady opens a connection and returns its world snapshot. Ready is rebuilt
// per connection, so this is how a test observes the world after a change rather
// than whatever an earlier socket was told.
func dialReady(t *testing.T, srv *httptest.Server, token string) map[string]any {
	t.Helper()
	wsURL := "ws://" + strings.TrimPrefix(srv.URL, "http://") +
		"/api/stoat/events?format=json&token=" + token
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(websocket.StatusNormalClosure, "") })
	if _, _, err := conn.Read(ctx); err != nil { // Authenticated
		t.Fatal(err)
	}
	_, raw, err := conn.Read(ctx) // Ready
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// readUntil drains frames until the wanted type arrives. Generation emits typing
// signals and heartbeats around the reply, so counting frames would make these
// tests fail on timing rather than on the rules they are about.
func readUntil(t *testing.T, ws *websocket.Conn, want string) map[string]any {
	t.Helper()
	for i := 0; i < 12; i++ {
		ev := readFrame(t, ws)
		if ev["type"] == want {
			return ev
		}
	}
	t.Fatalf("no %s event arrived", want)
	return nil
}

// listed reports whether a transcript page contains a message id.
func listed(t *testing.T, msgs []any, id string) bool {
	t.Helper()
	for _, raw := range msgs {
		if raw.(map[string]any)["_id"] == id {
			return true
		}
	}
	return false
}

func TestRegenerateKeepsPreviousTake(t *testing.T) {
	st := newFakeStore()
	u, _, _ := seedMessaging(t, st)
	gen := withGen(st, u)
	f := newTestFacade(st)
	f.gen = gen
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)
	ws := dialEvents(t, srv, token)
	ch := channelCompat(t, st, "conv-direct")
	first := messageCompat(t, st, "msg-2")

	status, out := doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+ch+"/messages/"+first+"/regenerate", token, "")
	if status != 201 {
		t.Fatalf("regenerate status %d %v", status, out)
	}
	second, _ := out["_id"].(string)
	if second == "" || second == first {
		t.Fatalf("expected a new take, got %q (was %q)", second, first)
	}

	// The transcript swaps takes: the old reply is announced gone, the new one
	// arrives. Both events are ones the client already handles.
	del := readUntil(t, ws, "MessageDelete")
	if del["id"] != first {
		t.Fatalf("replaced take must be hidden: %v", del)
	}
	msg := readUntil(t, ws, "Message")
	if msg["_id"] != second {
		t.Fatalf("replacement take must be broadcast: %v", msg)
	}

	// Exactly one character reply is visible, and the superseded one is gone
	// from the transcript for good.
	_, msgs := doJSONList(t, "GET", srv.URL+"/api/stoat/channels/"+ch+"/messages?limit=50", token, "")
	if len(msgs) != 2 {
		t.Fatalf("transcript should hold the user turn and one take, got %v", msgs)
	}
	if listed(t, msgs, first) {
		t.Fatalf("superseded take must not be listed")
	}
	if !listed(t, msgs, second) {
		t.Fatalf("replacement take must be listed: %v", msgs)
	}

	// The replacement is a second take, not a stranger: it reports both ids and
	// its own position.
	if out["variant_count"] != float64(2) || out["variant_index"] != float64(1) {
		t.Fatalf("take metadata wrong: %v", out)
	}
	ids, _ := out["variant_ids"].([]any)
	if len(ids) != 2 || ids[0] != first || ids[1] != second {
		t.Fatalf("take list wrong: %v", out["variant_ids"])
	}
}

func TestRegenerateIsNotPrimedByTheTakeItReplaces(t *testing.T) {
	st := newFakeStore()
	u, _, _ := seedMessaging(t, st)
	gen := withGen(st, u)
	f := newTestFacade(st)
	f.gen = gen
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)
	ch := channelCompat(t, st, "conv-direct")
	first := messageCompat(t, st, "msg-2")

	if status, _ := doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+ch+"/messages/"+first+"/regenerate", token, ""); status != 201 {
		t.Fatalf("regenerate status %d", status)
	}
	if len(gen.calls) != 1 {
		t.Fatalf("expected one generation, got %d", len(gen.calls))
	}
	for _, m := range gen.calls[0].history {
		if m.Content == "hi there" {
			t.Fatalf("replacement was primed by the take it replaces: %v", gen.calls[0].history)
		}
		if m.Content != "hello" {
			t.Fatalf("unexpected history: %q", m.Content)
		}
	}
}

func TestSwitchVariantRestoresEarlierTake(t *testing.T) {
	st := newFakeStore()
	u, _, _ := seedMessaging(t, st)
	gen := withGen(st, u)
	f := newTestFacade(st)
	f.gen = gen
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)
	ws := dialEvents(t, srv, token)
	ch := channelCompat(t, st, "conv-direct")
	first := messageCompat(t, st, "msg-2")

	status, out := doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+ch+"/messages/"+first+"/regenerate", token, "")
	if status != 201 {
		t.Fatalf("regenerate status %d", status)
	}
	second, _ := out["_id"].(string)
	readUntil(t, ws, "MessageDelete")
	readUntil(t, ws, "Message")

	// Step back to the first take. It must return to the transcript, not be
	// recreated: the stored row is what makes this possible.
	status, back := doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+ch+"/messages/"+second+"/variant", token,
		`{"message":"`+first+`"}`)
	if status != 200 || back["_id"] != first {
		t.Fatalf("switch back failed: %d %v", status, back)
	}
	// The restored message is reloaded from storage, which is where the group
	// column is absent: the take metadata has to come from the conversation's
	// group state, not from the row.
	if back["variant_index"] != float64(0) || back["variant_count"] != float64(2) {
		t.Fatalf("restored take metadata wrong: %v", back)
	}
	if fetched, out := doJSON(t, "GET", srv.URL+"/api/stoat/channels/"+ch+"/messages/"+first, token, ""); fetched != 200 {
		t.Fatalf("fetching the restored take failed: %d", fetched)
	} else if out["variant_count"] != float64(2) || out["variant_index"] != float64(0) {
		t.Fatalf("a singly fetched take must still report its place: %v", out)
	}
	del := readUntil(t, ws, "MessageDelete")
	if del["id"] != second {
		t.Fatalf("replaced take must be hidden: %v", del)
	}
	shown := readUntil(t, ws, "Message")
	if shown["_id"] != first || shown["content"] != "hi there" {
		t.Fatalf("restored take must be the original row: %v", shown)
	}

	_, msgs := doJSONList(t, "GET", srv.URL+"/api/stoat/channels/"+ch+"/messages?limit=50", token, "")
	if len(msgs) != 2 {
		t.Fatalf("still one reply in the transcript: %v", msgs)
	}
	if listed(t, msgs, second) || !listed(t, msgs, first) {
		t.Fatalf("the earlier take must be the visible one: %v", msgs)
	}
}

func TestSwitchVariantRejectsForeignMessages(t *testing.T) {
	st := newFakeStore()
	u, _, _ := seedMessaging(t, st)
	gen := withGen(st, u)
	f := newTestFacade(st)
	f.gen = gen
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)
	ch := channelCompat(t, st, "conv-direct")
	reply := messageCompat(t, st, "msg-2")

	// The user's own turn is a message, but not a take of this reply.
	if status, _ := doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+ch+"/messages/"+reply+"/variant", token,
		`{"message":"`+messageCompat(t, st, "msg-1")+`"}`); status != 400 {
		t.Fatalf("splicing an unrelated message must be refused, got %d", status)
	}
	if status, _ := doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+ch+"/messages/"+reply+"/variant", token,
		`{"message":""}`); status != 400 {
		t.Fatalf("empty target must be refused, got %d", status)
	}
}

func TestRegenerateRefusesNonLatestReply(t *testing.T) {
	st := newFakeStore()
	u, _, _ := seedMessaging(t, st)
	gen := withGen(st, u)
	f := newTestFacade(st)
	f.gen = gen
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)
	ch := channelCompat(t, st, "conv-direct")

	// A fresh reply lands, so the earlier one is no longer the newest.
	if status, _ := doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+ch+"/messages", token,
		`{"content":"again"}`); status != 201 {
		t.Fatalf("send failed")
	}
	if status, out := doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+ch+"/messages/"+messageCompat(t, st, "msg-2")+"/regenerate", token, ""); status != 400 || out["type"] != "NotLatestAssistant" {
		t.Fatalf("older reply re-roll must be refused: %d %v", status, out)
	}
	if status, _ := doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+ch+"/messages/"+messageCompat(t, st, "msg-1")+"/regenerate", token, ""); status != 404 {
		t.Fatalf("user turn re-roll must be refused, got %d", status)
	}
}

func TestRegenerateQuotaRestoresPreviousTake(t *testing.T) {
	st := newFakeStore()
	u, _, _ := seedMessaging(t, st)
	gen := withGen(st, u)
	gen.quota = true
	f := newTestFacade(st)
	f.gen = gen
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)
	ch := channelCompat(t, st, "conv-direct")
	first := messageCompat(t, st, "msg-2")

	status, out := doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+ch+"/messages/"+first+"/regenerate", token, "")
	if status != 402 || out["type"] != "InsufficientQuota" {
		t.Fatalf("refused re-roll must report quota: %d %v", status, out)
	}
	// Nothing was generated, so the reader must still have their reply.
	_, msgs := doJSONList(t, "GET", srv.URL+"/api/stoat/channels/"+ch+"/messages?limit=50", token, "")
	if len(msgs) != 2 {
		t.Fatalf("transcript must be untouched: %v", msgs)
	}
	if !listed(t, msgs, first) {
		t.Fatalf("the original take must be visible again: %v", msgs)
	}
}

func TestRegenerateUnauthenticated(t *testing.T) {
	st := newFakeStore()
	seedMessaging(t, st)
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()
	ch := channelCompat(t, st, "conv-direct")
	if status, _ := doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+ch+"/messages/"+messageCompat(t, st, "msg-2")+"/regenerate", "", ""); status != 401 {
		t.Fatalf("unauthenticated re-roll status %d", status)
	}
}

func TestDeleteChatTakesItOffTheSidebar(t *testing.T) {
	st := newFakeStore()
	u, _, _ := seedMessaging(t, st)
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)
	ws := dialEvents(t, srv, token)
	ch := channelCompat(t, st, "conv-direct")

	status, _ := doJSON(t, "DELETE", srv.URL+"/api/stoat/channels/"+ch, token, "")
	if status != 200 {
		t.Fatalf("delete chat status %d", status)
	}
	ev := readFrame(t, ws)
	if ev["type"] != "ChannelDelete" || ev["id"] != ch {
		t.Fatalf("sidebar removal event wrong: %v", ev)
	}
	// The room stops resolving, which is what drops it from the sidebar list.
	if status, _ := doJSON(t, "GET", srv.URL+"/api/stoat/channels/"+ch, token, ""); status != 404 {
		t.Fatalf("deleted chat still resolves: %d", status)
	}
	// The character-user is still known, but with no live conversation it must
	// stop being announced as a chat: a rail portrait that opens onto nothing is
	// exactly what deleting a chat is supposed to remove. A fresh connection
	// proves it, because Ready is rebuilt per connection.
	ready := dialReady(t, srv, token)
	// The deleted room was the caller's only 1:1 chat, so no rail entry may
	// claim one any more; the shared group room has to survive untouched.
	direct := channelCompat(t, st, "conv-direct")
	groupCh := channelCompat(t, st, "conv-group")
	servers, _ := ready["servers"].([]any)
	if len(servers) == 0 {
		t.Fatalf("the group chat must keep its rail entry")
	}
	groupListed := false
	for _, raw := range servers {
		srv := raw.(map[string]any)
		for _, ch := range srv["channels"].([]any) {
			switch ch {
			case direct:
				t.Fatalf("deleted chat is still on the rail: %v", srv)
			case groupCh:
				groupListed = true
			}
		}
	}
	if !groupListed {
		t.Fatalf("the group chat lost its rail entry: %v", servers)
	}
	// The other chat is untouched.
	group := channelCompat(t, st, "conv-group")
	if status, _ := doJSON(t, "GET", srv.URL+"/api/stoat/channels/"+group, token, ""); status != 200 {
		t.Fatalf("sibling chat disturbed: %d", status)
	}
	_ = u
}

func TestDeleteChatUnauthenticated(t *testing.T) {
	st := newFakeStore()
	seedMessaging(t, st)
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()
	ch := channelCompat(t, st, "conv-direct")
	if status, _ := doJSON(t, "DELETE", srv.URL+"/api/stoat/channels/"+ch, "", ""); status != 401 {
		t.Fatalf("unauthenticated delete status %d", status)
	}
}

// A character with two storylines is the case the report was about: deleting one
// chat correctly archives that lane and correctly leaves the character in place,
// so the only way a "delete the character" affordance can remove the rail entry
// is to take every lane with it.
func TestDeleteCharacterRemovesItAndEveryChat(t *testing.T) {
	st := newFakeStore()
	_, _, _ = seedMessaging(t, st)
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)
	ws := dialEvents(t, srv, token)

	srvID := characterCompatID(t, st, "char-a")
	direct := channelCompat(t, st, "conv-direct")
	group := channelCompat(t, st, "conv-group")

	status, _ := doJSON(t, "DELETE", srv.URL+"/api/stoat/servers/"+srvID, token, "")
	if status != 200 {
		t.Fatalf("delete character status %d", status)
	}
	ev := readFrame(t, ws)
	if ev["type"] != "ServerDelete" || ev["id"] != srvID {
		t.Fatalf("character removal event wrong: %v", ev)
	}

	ready := dialReady(t, srv, token)
	servers, _ := ready["servers"].([]any)
	for _, raw := range servers {
		if raw.(map[string]any)["_id"] == srvID {
			t.Fatalf("the character is still on the rail: %v", raw)
		}
	}
	// Its chats go with it. The character-user record lingers deliberately so a
	// re-import keeps the same memory, but a dangling lane must not survive.
	if status, _ := doJSON(t, "GET", srv.URL+"/api/stoat/channels/"+direct, token, ""); status == 200 {
		t.Fatalf("a chat outlived the character it belonged to")
	}
	_ = group
}

func TestDeleteCharacterRejectsForeignAndMissingServers(t *testing.T) {
	st := newFakeStore()
	seedMessaging(t, st)
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)
	srvID := characterCompatID(t, st, "char-a")
	if status, _ := doJSON(t, "DELETE", srv.URL+"/api/stoat/servers/"+srvID, "", ""); status != 401 {
		t.Fatalf("unauthenticated delete status %d", status)
	}
	if status, _ := doJSON(t, "DELETE", srv.URL+"/api/stoat/servers/01ARZ3NDEKTSV4RRFFQ69G5FAV", token, ""); status != 404 {
		t.Fatalf("unknown character delete status %d", status)
	}
}
