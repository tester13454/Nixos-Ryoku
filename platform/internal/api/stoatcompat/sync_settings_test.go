package stoatcompat

import (
	"testing"
)

func TestSettingsSyncRoundTrip(t *testing.T) {
	st := newFakeStore()
	seedUser(t, st)
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)

	// Empty store answers with an empty object, never null.
	status, out := doJSON(t, "POST", srv.URL+"/api/stoat/sync/settings/fetch", token,
		`{"keys":["ordering","notifications","release-notes","server-folders"]}`)
	if status != 200 || len(out) != 0 {
		t.Fatalf("fresh fetch: %d %v", status, out)
	}

	// Store one revision, read it back in wire form.
	status, _ = doJSON(t, "POST", srv.URL+"/api/stoat/sync/settings/set", token,
		`{"timestamp":1728000000000,"notifications":"{\"muted\":[]}","bogus-key":"x"}`)
	if status != 200 {
		t.Fatalf("set status %d", status)
	}
	status, out = doJSON(t, "POST", srv.URL+"/api/stoat/sync/settings/fetch", token,
		`{"keys":["notifications","bogus-key"]}`)
	if status != 200 {
		t.Fatalf("fetch status %d", status)
	}
	pair, ok := out["notifications"].([]any)
	if !ok || len(pair) != 2 || int64(pair[0].(float64)) != 1728000000000 || pair[1] != `{"muted":[]}` {
		t.Fatalf("bad wire pair: %v", out)
	}
	if _, ok := out["bogus-key"]; ok {
		t.Fatalf("unknown keys must be omitted: %v", out)
	}

	// Stale writes lose to newer revisions without erroring.
	status, _ = doJSON(t, "POST", srv.URL+"/api/stoat/sync/settings/set", token,
		`{"timestamp":1000,"notifications":"{\"muted\":[\"x\"]}"}`)
	if status != 200 {
		t.Fatalf("stale set status %d", status)
	}
	_, out = doJSON(t, "POST", srv.URL+"/api/stoat/sync/settings/fetch", token,
		`{"keys":["notifications"]}`)
	if out["notifications"].([]any)[1] != `{"muted":[]}` {
		t.Fatalf("stale write must not win: %v", out)
	}

	if status, _ := doJSON(t, "POST", srv.URL+"/api/stoat/sync/settings/fetch", "", `{"keys":[]}`); status != 401 {
		t.Fatalf("unauthenticated fetch status %d", status)
	}
	if status, _ := doJSON(t, "POST", srv.URL+"/api/stoat/sync/settings/set", token, `broken`); status != 400 {
		t.Fatalf("malformed set status %d", status)
	}
}
