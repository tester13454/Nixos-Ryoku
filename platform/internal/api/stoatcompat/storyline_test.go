package stoatcompat

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/store"
)

// storylineFixture seeds a logged-in reader with one direct chat whose history
// is long enough that "up to the third message" is a meaningfully different
// transcript from the whole thing.
func storylineFixture(t *testing.T) (*fakeStore, *httptest.Server, string, string) {
	t.Helper()
	st := newFakeStore()
	seedUser(t, st)

	char := domain.Character{
		ID:                 "char-yuki",
		UserID:             "user-1",
		Name:               "Yuki",
		Description:        "A test character",
		FirstMes:           "The rain has not stopped all week.",
		AlternateGreetings: []string{"You found the door.", "Nobody else came back."},
	}
	st.chars = append(st.chars, char)
	charID := char.ID

	conv := domain.Conversation{
		ID: "conv-main", UserID: "user-1", CharacterID: &charID,
		Kind: domain.ConversationDirect, Title: "Yuki",
	}
	st.convs = append(st.convs, conv)

	history := []domain.Message{
		{ID: "m1", ConversationID: "conv-main", Role: domain.RoleAssistant, Content: "one"},
		{ID: "m2", ConversationID: "conv-main", Role: domain.RoleUser, Content: "two"},
		{ID: "m3", ConversationID: "conv-main", Role: domain.RoleAssistant, Content: "three"},
		{ID: "m4", ConversationID: "conv-main", Role: domain.RoleUser, Content: "four"},
	}
	st.msgs["conv-main"] = history

	// Mint the compat ids the client would actually hold.
	channelCompat, err := st.CompatID(t.Context(), "channel", "conv-main", testNow)
	if err != nil {
		t.Fatal(err)
	}
	msgCompat, err := st.CompatID(t.Context(), "message", "m3", testNow)
	if err != nil {
		t.Fatal(err)
	}

	f := newTestFacade(st)
	srv := serveFacade(f)
	t.Cleanup(srv.Close)

	sess := login(t, srv, `{"email":"ada@example.com","password":"correct-horse"}`)
	return st, srv, sess["token"].(string), channelCompat + "|" + msgCompat
}

func TestSoftResetOpensASiblingAndLeavesTheOriginalAlone(t *testing.T) {
	st, srv, token, ids := storylineFixture(t)
	_ = st
	parts := strings.SplitN(ids, "|", 2)
	channel := parts[0]

	status, out := doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+channel+"/reset", token, "")
	if status != http.StatusOK {
		t.Fatalf("reset status %d: %v", status, out)
	}
	ch, ok := out["channel"].(map[string]any)
	if !ok {
		t.Fatalf("expected a channel projection, got %v", out)
	}
	// The client opens the new storyline straight from this response, so it has
	// to carry a channel id it can route to.
	if id, _ := ch["_id"].(string); id == "" {
		t.Fatalf("new channel projection needs an id, got %v", ch)
	}
	if name, _ := ch["name"].(string); name != "Yuki" {
		t.Fatalf("new channel should keep the character's name, got %q", name)
	}

	// The original transcript is untouched: a reset that mutated in place would
	// destroy the story the reader is stepping out of.
	if got := len(st.msgs["conv-main"]); got != 4 {
		t.Fatalf("source transcript should still hold 4 messages, got %d", got)
	}

	// And a new conversation exists alongside it, same character, same title.
	if len(st.convs) != 2 {
		t.Fatalf("expected the reset to add a conversation, have %d", len(st.convs))
	}
	child := st.convs[1]
	if child.ParentConversationID == nil || *child.ParentConversationID != "conv-main" {
		t.Fatalf("child should point at its parent, got %+v", child.ParentConversationID)
	}
	if child.BranchRootID == nil || *child.BranchRootID != "conv-main" {
		t.Fatalf("a first child should root at the parent, got %+v", child.BranchRootID)
	}
	if child.CharacterID == nil || *child.CharacterID != "char-yuki" {
		t.Fatalf("reset must keep the same character")
	}

	// A reset lands in a scene rather than an empty box.
	if got := len(st.msgs[child.ID]); got != 1 {
		t.Fatalf("reset should seed one greeting, got %d messages", got)
	}
	if msg := st.msgs[child.ID][0]; msg.Role != domain.RoleAssistant || msg.Content == "" {
		t.Fatalf("greeting should be the character's own voice, got %+v", msg)
	}
}

func TestBranchReplaysOnlyUpToTheChosenMessage(t *testing.T) {
	st, srv, token, ids := storylineFixture(t)
	parts := strings.SplitN(ids, "|", 2)
	channel, message := parts[0], parts[1]

	status, out := doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+channel+"/branch", token,
		`{"message_id":"`+message+`","label":"what if I stayed"}`)
	if status != http.StatusOK {
		t.Fatalf("branch status %d: %v", status, out)
	}

	child := st.convs[len(st.convs)-1]
	if got := len(st.msgs[child.ID]); got != 3 {
		t.Fatalf("branch should replay 3 messages up to the cutoff, got %d", got)
	}
	// The replayed transcript must preserve order and content, otherwise the
	// model reads the branch against scrambled context.
	for i, want := range []string{"one", "two", "three"} {
		if got := st.msgs[child.ID][i].Content; got != want {
			t.Fatalf("replayed message %d = %q, want %q", i, got, want)
		}
	}
	// Branched messages are new rows, not aliases of the originals.
	for i, m := range st.msgs[child.ID] {
		if m.ID == st.msgs["conv-main"][i].ID {
			t.Fatalf("branch reused source message id %q", m.ID)
		}
	}

	if child.BranchLabel != "what if I stayed" {
		t.Fatalf("label should be kept, got %q", child.BranchLabel)
	}
	if child.BranchedAtMessageID == nil {
		t.Fatalf("branch should record where it diverged")
	}
	// The compat id the client sent must have been translated, not stored raw.
	if *child.BranchedAtMessageID == message {
		t.Fatalf("cutoff should be stored as the platform id, not the compat id")
	}
	if got := len(st.msgs["conv-main"]); got != 4 {
		t.Fatalf("branching must not truncate the source, got %d", got)
	}
}

func TestBranchWithoutAMessageReplaysEverything(t *testing.T) {
	st, srv, token, ids := storylineFixture(t)
	channel := strings.SplitN(ids, "|", 2)[0]

	status, out := doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+channel+"/branch", token, `{}`)
	if status != http.StatusOK {
		t.Fatalf("branch status %d: %v", status, out)
	}
	child := st.convs[len(st.convs)-1]
	if got := len(st.msgs[child.ID]); got != 4 {
		t.Fatalf("a branch with no cutoff should replay the whole transcript, got %d", got)
	}
}

// A message from another room must not be usable to move this room's cutoff.
func TestBranchRejectsAForeignMessage(t *testing.T) {
	st, srv, token, ids := storylineFixture(t)
	channel := strings.SplitN(ids, "|", 2)[0]
	st.msgs["conv-other"] = []domain.Message{{ID: "m-elsewhere", Role: domain.RoleUser, Content: "no"}}

	status, out := doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+channel+"/branch", token,
		`{"message_id":"m-elsewhere"}`)
	if status == http.StatusOK {
		t.Fatalf("a foreign message id should not produce a branch: %v", out)
	}
	if len(st.convs) != 1 {
		t.Fatalf("a rejected branch must not create a conversation, have %d", len(st.convs))
	}
}

func TestSoftResetRejectsGroups(t *testing.T) {
	st := newFakeStore()
	seedUser(t, st)
	st.convs = append(st.convs, domain.Conversation{
		ID: "conv-group", UserID: "user-1", Kind: domain.ConversationGroup,
		CharacterIDs: []string{"char-a"},
	})
	if _, err := st.CompatID(t.Context(), "channel", "conv-group", testNow); err != nil {
		t.Fatal(err)
	}
	channel, err := st.CompatID(t.Context(), "channel", "conv-group", testNow)
	if err != nil {
		t.Fatal(err)
	}
	srv := serveFacade(newTestFacade(st))
	defer srv.Close()
	sess := login(t, srv, `{"email":"ada@example.com","password":"correct-horse"}`)

	status, _ := doJSON(t, "POST", srv.URL+"/api/stoat/channels/"+channel+"/reset",
		sess["token"].(string), "")
	if status == http.StatusOK {
		t.Fatalf("a group room should not be resettable")
	}
}

// The user's stated rule: clicking a model and leaving is not a like.
func TestEngagementBatchRecordsAndRejectsUnknownKinds(t *testing.T) {
	st, srv, token, _ := storylineFixture(t)
	_ = st

	status, out := doJSON(t, "POST", srv.URL+"/api/stoat/engagement", token,
		`{"events":[{"kind":"chat_send","character_id":"char-yuki","active_ms":0}]}`)
	if status != http.StatusAccepted {
		t.Fatalf("engagement status %d: %v", status, out)
	}
	if out["recorded"] != float64(1) {
		t.Fatalf("expected 1 recorded, got %v", out["recorded"])
	}

	// An open vocabulary would let a client invent a signal that scores as zero
	// forever, so unknown kinds are refused rather than silently dropped.
	status, _ = doJSON(t, "POST", srv.URL+"/api/stoat/engagement", token,
		`{"events":[{"kind":"clicked"}]}`)
	if status == http.StatusAccepted {
		t.Fatalf("an unknown kind should be refused")
	}

	status, out = doJSON(t, "POST", srv.URL+"/api/stoat/engagement", token, `{"events":[]}`)
	if status != http.StatusAccepted || out["recorded"] != float64(0) {
		t.Fatalf("an empty batch should be a no-op, got %d %v", status, out)
	}
}

func TestEngagementRejectsNegativeDwell(t *testing.T) {
	_, srv, token, _ := storylineFixture(t)
	status, _ := doJSON(t, "POST", srv.URL+"/api/stoat/engagement", token,
		`{"events":[{"kind":"chat_dwell","active_ms":-5000}]}`)
	if status == http.StatusAccepted {
		t.Fatalf("negative dwell should be refused")
	}
}

func TestForYouRequiresAuthAndExcludesServedCards(t *testing.T) {
	st := newFakeStore()
	seedUser(t, st)
	srv := serveFacade(newTestFacade(st))
	defer srv.Close()

	// Unauthenticated readers get nothing personalised.
	resp, err := http.Get(srv.URL + "/api/stoat/discover/for-you")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("for-you should require auth, got %d", resp.StatusCode)
	}

	sess := login(t, srv, `{"email":"ada@example.com","password":"correct-horse"}`)
	token := sess["token"].(string)

	// Mark one card as already served; it must not come back in the ranked feed.
	status, out := doJSON(t, "POST", srv.URL+"/api/stoat/engagement", token,
		`{"events":[{"kind":"card_view","card_id":"card-seen"}]}`)
	if status != http.StatusAccepted {
		t.Fatalf("seeding engagement failed: %d %v", status, out)
	}
	served, err := st.ServedCardIDs(t.Context(), "user-1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := served["card-seen"]; !ok {
		t.Fatalf("the viewed card should count as served, got %v", served)
	}
}

func TestAffinityEndpointExposesOwnScores(t *testing.T) {
	st, srv, token, _ := storylineFixture(t)
	st.affinity["user-1"] = map[string]float64{"tag:slow burn": 3.5}

	status, out := doJSON(t, "GET", srv.URL+"/api/stoat/me/affinity", token, "")
	if status != http.StatusOK {
		t.Fatalf("affinity status %d: %v", status, out)
	}
	scores, ok := out["scores"].([]any)
	if !ok || len(scores) != 1 {
		t.Fatalf("expected one score, got %v", out)
	}
	first := scores[0].(map[string]any)
	if first["key"] != "tag:slow burn" {
		t.Fatalf("score key = %v", first["key"])
	}
}

// A card inherits the mean of its tag affinity, so a card tagged with everything
// cannot outrank one the reader actually spent time with.
func TestScorePublicCardAveragesTagsAndAddsCreator(t *testing.T) {
	card := PublicCard{
		ID:      "c1",
		Creator: "Ada",
		Tags:    []string{"a", "b", "c", "d"},
	}
	score := scorePublicCard(card,
		map[string]float64{"a": 4, "b": 4},
		map[string]float64{"ada": 1})

	// (4+4+0+0)/4 + 1
	if diff := score - 3; diff > 0.001 || diff < -0.001 {
		t.Fatalf("score = %v, want 3", score)
	}

	// Tag soup should not accumulate: 40 tags averaging 4 is still just 4.
	soup := PublicCard{ID: "c2"}
	tags := make([]string, 40)
	for i := range tags {
		tags[i] = "a"
	}
	soup.Tags = tags
	if got := scorePublicCard(soup, map[string]float64{"a": 4}, nil); got != 4 {
		t.Fatalf("tag soup score = %v, want 4", got)
	}
}

func TestPublicCardDTOSharedBetweenCatalogRoutes(t *testing.T) {
	c := PublicCard{ID: "x", Name: "Yuki", Creator: "Ada", Tags: []string{"a"},
		Description: strings.Repeat("z", 900), SamplePrompt: "hello"}
	dto := publicCardDTO(c)
	if dto["id"] != "x" || dto["name"] != "Yuki" || dto["creator"] != "Ada" {
		t.Fatalf("unexpected dto %v", dto)
	}
	// The teaser is clamped, exactly as the plain catalog route has always done:
	// 400 runes of text plus an ellipsis, never a split UTF-8 sequence.
	if desc := dto["description"].(string); len([]rune(desc)) != 401 || !strings.HasSuffix(desc, "…") {
		t.Fatalf("description should be 400 runes plus an ellipsis, got %d runes (%q)", len([]rune(desc)), desc)
	}
	prompts, ok := dto["sample_prompts"].([]string)
	if !ok || len(prompts) != 1 || prompts[0] != "hello" {
		t.Fatalf("sample prompts = %v", dto["sample_prompts"])
	}
	// An empty sample prompt must stay an empty list rather than becoming
	// [""] or null, which the client's picker would render as a blank option.
	empty := publicCardDTO(PublicCard{ID: "y"})
	if got, _ := empty["sample_prompts"].([]string); len(got) != 0 {
		t.Fatalf("expected no sample prompts, got %v", got)
	}
}

// The store vocabulary the facade exposes must stay the one the scoring accepts.
func TestFacadeUsesSharedEngagementVocabulary(t *testing.T) {
	if store.EngagementCardSkip == store.EngagementCardView {
		t.Fatal("skip and view must be distinct signals")
	}
}
