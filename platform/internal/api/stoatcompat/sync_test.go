package stoatcompat

import (
	"encoding/json"
	"net/http"
	"testing"
)

// A read cursor pointing at a message that can no longer be resolved — a
// deleted message is the common case — used to fail the whole unreads sync.
// That failure propagated into WebSocket Ready, which left the client on
// "Connecting" forever with no way back. It must be skipped instead, and the
// rest of the sync must survive.
func TestSyncUnreadsSkipsUnresolvableCursor(t *testing.T) {
	st := newFakeStore()
	u := seedUser(t, st)
	seedWorld(st, u)
	// A cursor id that does not exist in this conversation, exactly like one
	// left behind by a deleted message.
	st.cursors["conv-direct"] = "msg-deleted"

	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()

	token := login(t, srv, `{"email":"ada@example.com","password":"correct-horse"}`)["token"].(string)

	status, out := doJSON(t, "GET", srv.URL+"/api/stoat/sync/unreads", token, "")
	if status != http.StatusOK {
		t.Fatalf("a dangling cursor must not fail the sync: %d %v", status, out)
	}
	// The unread endpoint answers with a bare array, so decode it directly.
	req, _ := http.NewRequest("GET", srv.URL+"/api/stoat/sync/unreads", nil)
	req.Header.Set("X-Session-Token", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var rows []any
	if err := json.NewDecoder(resp.Body).Decode(&rows); err != nil {
		t.Fatalf("expected a JSON array: %v", err)
	}
	// The unreadable room is skipped, and a genuinely unread room is still
	// reported: one bad cursor must not blind the whole sync.
	reported := false
	for _, r := range rows {
		row, _ := r.(map[string]any)
		id, _ := row["_id"].(map[string]any)
		if id["channel"] != nil {
			reported = true
		}
	}
	if !reported {
		t.Fatalf("the rest of the sync should still report unread rooms: %v", rows)
	}
}
