package stoatcompat

import (
	"context"
	"testing"

	"github.com/mst/charplatform/internal/auth"
	"github.com/mst/charplatform/internal/domain"
)

func authHash(password string) (string, error) {
	return auth.HashPassword(password)
}

func TestAccountCreate(t *testing.T) {
	st := newFakeStore()
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()

	status, _ := doJSON(t, "POST", srv.URL+"/api/stoat/auth/account/create", "", `{"email":"new@example.com","password":"long-enough-password","age_verified":true,"tos_accepted":true}`)
	if status != 200 {
		t.Fatalf("create status %d", status)
	}
	// The age gate is part of the account record: signup without it fails,
	// and the created account carries the confirmation.
	if u, err := st.UserByEmail(context.Background(), "new@example.com"); err != nil || !u.AgeVerified {
		t.Fatalf("created account must be age-verified: %v %+v", err, u)
	}
	// Same for the ToS gate: refused without it, stamped with it.
	if u, err := st.UserByEmail(context.Background(), "new@example.com"); err != nil || u.TosAgreedAt == nil {
		t.Fatalf("created account must carry a ToS timestamp: %v %+v", err, u)
	} else if u.PolicyVersion == nil || *u.PolicyVersion != "2026.10" {
		t.Fatalf("created account must carry the policy version: %+v", u)
	}
	// The new account logs in through the normal session path.
	sess := login(t, srv, `{"email":"new@example.com","password":"long-enough-password"}`)
	if sess["result"] != "Success" {
		t.Fatalf("new account cannot log in: %v", sess)
	}

	cases := []struct {
		name   string
		body   string
		status int
	}{
		{"duplicate", `{"email":"new@example.com","password":"long-enough-password","age_verified":true,"tos_accepted":true}`, 409},
		{"short password", `{"email":"other@example.com","password":"short","age_verified":true,"tos_accepted":true}`, 400},
		{"bad email", `{"email":"not-an-email","password":"long-enough-password","age_verified":true,"tos_accepted":true}`, 400},
		{"missing age confirmation", `{"email":"young@example.com","password":"long-enough-password","tos_accepted":true}`, 400},
		{"declined age confirmation", `{"email":"young2@example.com","password":"long-enough-password","age_verified":false,"tos_accepted":true}`, 400},
		{"missing ToS acceptance", `{"email":"notos@example.com","password":"long-enough-password","age_verified":true}`, 400},
		{"declined ToS acceptance", `{"email":"notos2@example.com","password":"long-enough-password","age_verified":true,"tos_accepted":false}`, 400},
		{"junk", `not json`, 400},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if status, out := doJSON(t, "POST", srv.URL+"/api/stoat/auth/account/create", "", tc.body); status != tc.status {
				t.Fatalf("status %d, want %d (%v)", status, tc.status, out)
			}
		})
	}
}

func TestAccountCreateConsentDefaultFollowsRegion(t *testing.T) {
	st := newFakeStore()
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()

	cases := []struct {
		email  string
		region string
		want   bool
	}{
		{"us@example.com", "US", true},
		{"de@example.com", "DE", false},
		{"gb@example.com", "gb", false},
		{"unknown@example.com", "", false},
		{"xx@example.com", "XX", false},
	}
	for _, tc := range cases {
		body := `{"email":"` + tc.email + `","password":"long-enough-password","age_verified":true,"tos_accepted":true,"region":"` + tc.region + `"}`
		if status, out := doJSON(t, "POST", srv.URL+"/api/stoat/auth/account/create", "", body); status != 200 {
			t.Fatalf("%s: status %d (%v)", tc.email, status, out)
		}
		u, err := st.UserByEmail(context.Background(), tc.email)
		if err != nil {
			t.Fatalf("%s: %v", tc.email, err)
		}
		if u.ConsentTraining != tc.want {
			t.Fatalf("%s (region %q): consent %v, want %v", tc.email, tc.region, u.ConsentTraining, tc.want)
		}
		if tc.want && (u.ConsentVersion == nil || u.ConsentAt == nil) {
			t.Fatalf("%s: default-on consent must be stamped with version and time", tc.email)
		}
		if !tc.want && (u.ConsentTraining || u.ConsentVersion != nil || u.ConsentAt != nil) {
			t.Fatalf("%s: default-off consent must leave no trace", tc.email)
		}
	}
}

func seedCatalog(t *testing.T, st *fakeStore, owner string) {
	t.Helper()
	st.catalog = []domain.Character{
		{ID: "pub-1", Name: "Nova", Description: "a starfarer", Tags: []string{"sci-fi"},
			ContentRating: "safe", Visibility: "public", Discoverable: true, DiscoveryState: "approved",
			SamplePrompts: []string{"Say hello"}, UseCount: 7},
		{ID: "pub-mature", Name: "Noir", Description: "dark tales", ContentRating: "mature",
			Visibility: "public", Discoverable: true, DiscoveryState: "approved"},
		{ID: "draft-1", Name: "Wip", Description: "not ready", ContentRating: "safe",
			Visibility: "public", Discoverable: true, DiscoveryState: "draft"},
		{ID: "priv-1", Name: "Mine", Description: "private", ContentRating: "safe",
			Visibility: "private", Discoverable: false, DiscoveryState: "draft"},
	}
	_ = owner
}

func TestCatalogList(t *testing.T) {
	st := newFakeStore()
	u := seedUser(t, st)
	seedCatalog(t, st, u.ID)
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)

	status, out := doJSON(t, "GET", srv.URL+"/api/stoat/discover/characters", token, "")
	if status != 200 {
		t.Fatalf("status %d", status)
	}
	chars := out["characters"].([]any)
	if len(chars) != 1 || chars[0].(map[string]any)["name"] != "Nova" {
		t.Fatalf("only the approved safe row must surface: %v", chars)
	}
	item := chars[0].(map[string]any)
	for _, key := range []string{"id", "name", "description", "tags", "use_count", "sample_prompts"} {
		if _, ok := item[key]; !ok {
			t.Fatalf("catalog item missing %q: %v", key, item)
		}
	}
	if _, ok := item["personality"]; ok {
		t.Fatalf("prompt material must not leak into the catalog: %v", item)
	}

	_, out = doJSON(t, "GET", srv.URL+"/api/stoat/discover/characters?query=starfarer", token, "")
	if len(out["characters"].([]any)) != 1 {
		t.Fatalf("query must match: %v", out)
	}
	_, out = doJSON(t, "GET", srv.URL+"/api/stoat/discover/characters?query=nothing-here", token, "")
	if len(out["characters"].([]any)) != 0 {
		t.Fatalf("query must filter: %v", out)
	}
	if status, _ := doJSON(t, "GET", srv.URL+"/api/stoat/discover/characters", "", ""); status != 401 {
		t.Fatalf("catalog requires auth: %d", status)
	}
}

func TestCatalogClone(t *testing.T) {
	st := newFakeStore()
	u := seedUser(t, st)
	seedCatalog(t, st, u.ID)
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)

	catalogID, err := st.CompatID(context.Background(), "catalog", "pub-1", fakeClock)
	if err != nil {
		t.Fatal(err)
	}
	status, out := doJSON(t, "POST", srv.URL+"/api/stoat/discover/characters/"+catalogID+"/clone", token, "")
	if status != 200 || out["name"] != "Nova" {
		t.Fatalf("clone failed: %d %v", status, out)
	}
	// The clone lands in the caller's library.
	found := false
	for _, c := range st.chars {
		if c.Name == "Nova" && c.UserID == u.ID && c.Visibility == "private" {
			found = true
		}
	}
	if !found {
		t.Fatalf("clone missing from library: %+v", st.chars)
	}

	// Private and draft rows are not clonable, even by id.
	privID, _ := st.CompatID(context.Background(), "catalog", "priv-1", fakeClock)
	if status, _ := doJSON(t, "POST", srv.URL+"/api/stoat/discover/characters/"+privID+"/clone", token, ""); status != 404 {
		t.Fatalf("private clone status %d", status)
	}
	draftID, _ := st.CompatID(context.Background(), "catalog", "draft-1", fakeClock)
	if status, _ := doJSON(t, "POST", srv.URL+"/api/stoat/discover/characters/"+draftID+"/clone", token, ""); status != 404 {
		t.Fatalf("draft clone status %d", status)
	}
}

func TestCharacterPublish(t *testing.T) {
	st := newFakeStore()
	u := seedUser(t, st)
	st.chars = []domain.Character{
		{ID: "mine-1", UserID: u.ID, Name: "Solo", Description: "mine", ContentRating: "safe", Visibility: "private"},
	}
	f := newTestFacade(st)
	srv := serveFacade(f)
	defer srv.Close()
	token := loginToken(t, srv)
	cuID, _ := st.CompatID(context.Background(), "character-user", "mine-1", fakeClock)

	status, out := doJSON(t, "POST", srv.URL+"/api/stoat/characters/"+cuID+"/publish", token,
		`{"visibility":"public","sample_prompts":["hi"]}`)
	if status != 200 || out["visibility"] != "public" {
		t.Fatalf("publish failed: %d %v", status, out)
	}
	status, out = doJSON(t, "POST", srv.URL+"/api/stoat/characters/"+cuID+"/publish", token,
		`{"visibility":"private"}`)
	if status != 200 || out["visibility"] != "private" {
		t.Fatalf("unpublish failed: %d %v", status, out)
	}
	if status, _ := doJSON(t, "POST", srv.URL+"/api/stoat/characters/"+cuID+"/publish", token,
		`{"visibility":"everywhere"}`); status != 404 {
		t.Fatalf("bad visibility status %d", status)
	}
	// A stranger's handle resolves against their own empty library.
	hash, err := authHash("second-user-password")
	if err != nil {
		t.Fatal(err)
	}
	other := &domain.User{ID: "user-2", Email: "b@example.com", DisplayName: "B", PasswordHash: hash}
	st.users[other.Email] = other
	otherSess := login(t, srv, `{"email":"b@example.com","password":"second-user-password"}`)
	otherToken := otherSess["token"].(string)
	if status, _ := doJSON(t, "POST", srv.URL+"/api/stoat/characters/"+cuID+"/publish", otherToken, `{"visibility":"public"}`); status != 404 {
		t.Fatalf("stranger publish status %d", status)
	}
	if status, _ := doJSON(t, "POST", srv.URL+"/api/stoat/characters/"+cuID+"/publish", "x", `{"visibility":"public"}`); status != 401 {
		t.Fatalf("unauthenticated publish status %d", status)
	}
}

func TestAgeSelfReportHitMirror(t *testing.T) {
	// The facade carries its own copy (it cannot import the api package
	// back). This pins the two copies to identical verdicts on the cases
	// that matter, so a fix in one place cannot silently diverge.
	for _, s := range []string{"i'm 12", "I am 15", "im a minor", "born in 2014"} {
		if !ageSelfReportHit(s) {
			t.Errorf("missed %q", s)
		}
	}
	for _, s := range []string{"Nova", "i have 12 cats", "minor issue", "born in 1990", ""} {
		if ageSelfReportHit(s) {
			t.Errorf("false positive on %q", s)
		}
	}
}
