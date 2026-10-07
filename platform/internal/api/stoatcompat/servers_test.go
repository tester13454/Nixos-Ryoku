package stoatcompat

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mst/charplatform/internal/domain"
)

// The rail used to show a bare letter for every character, because the assets
// endpoint only ever generated initials even when the character carried a real
// portrait from the card it was imported from. These cover both halves of the
// fix: an untrusted portrait source must not become a way to pull arbitrary
// images through the avatar endpoint, and a character with no portrait must
// still get a usable image rather than a broken one.
func TestAssetEndpointFallsBackSafely(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("\x89PNG\r\n\x1a\nreal-portrait-bytes"))
	}))
	defer upstream.Close()

	st := newFakeStore()
	u := seedUser(t, st)
	st.chars = append(st.chars,
		domain.Character{
			ID: "char-1", UserID: u.ID, Name: "Fuwamoco",
			AvatarURL:   upstream.URL + "/portrait.png",
			OwnerSource: "wyvern:_76JHzQQqVWwkL7YG7jG4M",
		},
		domain.Character{ID: "char-2", UserID: u.ID, Name: "Homemade"},
	)

	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()

	compatID, err := f.store.CompatID(t.Context(), "character-user", "char-1", testNow)
	if err != nil {
		t.Fatal(err)
	}
	plainID, err := f.store.CompatID(t.Context(), "character-user", "char-2", testNow)
	if err != nil {
		t.Fatal(err)
	}

	// The fixture host is plain HTTP and not allowlisted, so the stored portrait
	// is refused and the generated initial is served instead.
	resp, err := http.Get(srv.URL + "/api/stoat/assets/avatars/" + compatID)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("avatar endpoint status %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/svg+xml" {
		t.Fatalf("untrusted portrait source must fall back to initials, got %q", ct)
	}

	// A character with no portrait at all is unaffected.
	resp2, err := http.Get(srv.URL + "/api/stoat/assets/avatars/" + plainID)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if ct := resp2.Header.Get("Content-Type"); ct != "image/svg+xml" {
		t.Fatalf("portrait-less character must get initials, got %q", ct)
	}

	// An unrelated tag is still refused outright.
	resp3, err := http.Get(srv.URL + "/api/stoat/assets/backgrounds/" + compatID)
	if err != nil {
		t.Fatal(err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown tag must 404, got %d", resp3.StatusCode)
	}
}
