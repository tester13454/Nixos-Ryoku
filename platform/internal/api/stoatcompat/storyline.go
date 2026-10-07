package stoatcompat

import (
	"encoding/json"
	"math/rand"
	"net/http"
	"sort"
	"strings"

	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/store"
)

// decodeBody reads one small JSON body. The size cap matches the other facade
// writers so a storyline request cannot be used to push a large payload.
func decodeBody(r *http.Request, v any) error {
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<16)).Decode(v)
}

// publicCardDTO is the one projection of a public card, shared by the plain
// catalog route and the ranked one so the two can never drift into disagreeing
// about what a card looks like to the client.
func publicCardDTO(c PublicCard) map[string]any {
	prompts := []string{}
	if strings.TrimSpace(c.SamplePrompt) != "" {
		prompts = append(prompts, c.SamplePrompt)
	}
	return map[string]any{
		"id":     c.ID,
		"source": c.Source,
		"name":   c.Name,
		// Upstream blurbs run to paragraphs of changelog and links; the full
		// text still lands in the card on clone, the grid only needs a teaser.
		"description":    clampRunes(c.Description, 400),
		"creator":        c.Creator,
		"tags":           c.Tags,
		"avatar_url":     proxiedAvatar(c.AvatarURL),
		"use_count":      c.UseCount,
		"sample_prompts": prompts,
	}
}

// Storylines: a character can carry several independent stories.
//
// The distinction throughout is between a *reset* and a *branch*. A reset opens
// a fresh conversation at the card's own greeting and shares nothing with the
// old one. A branch replays history up to a chosen message and then diverges,
// so the reader keeps the setup they liked and tries a different turn. Both
// return a new channel rather than mutating the old one, because collapsing a
// chat in place would destroy the story the reader was stepping out of.

// handleSoftReset opens a new storyline for the same character.
func (f *Facade) handleSoftReset(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	src, ok := f.resolveChannel(r, u)
	if !ok {
		compatErr(w, http.StatusNotFound, "UnknownChannel")
		return
	}

	child, err := f.store.SoftReset(r.Context(), u.ID, src.ID)
	if err != nil {
		compatErr(w, http.StatusBadRequest, "SoftResetFailed")
		return
	}
	f.writeNewChannel(w, r, u, child)
}

// handleBranch replays this channel's history into a new one and diverges.
//
// The message id is a message in the *source* channel, which is why it is
// resolved here rather than passed straight through: the client sends the id it
// is looking at, and the store validates that it really belongs to the room
// being branched.
func (f *Facade) handleBranch(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	src, ok := f.resolveChannel(r, u)
	if !ok {
		compatErr(w, http.StatusNotFound, "UnknownChannel")
		return
	}

	var req struct {
		MessageID string `json:"message_id"`
		Label     string `json:"label"`
	}
	if r.ContentLength > 0 {
		if err := decodeBody(r, &req); err != nil {
			compatErr(w, http.StatusBadRequest, "InvalidRequest")
			return
		}
	}

	// The cutoff arrives as a compat id and the lineage column stores the
	// platform id, so translate rather than storing two different identifiers
	// for the same message.
	platformMessageID := ""
	if strings.TrimSpace(req.MessageID) != "" {
		id, err := f.store.PlatformIDByCompatID(r.Context(), "message", req.MessageID)
		if err != nil {
			compatErr(w, http.StatusBadRequest, "UnknownMessage")
			return
		}
		platformMessageID = id
	}

	child, err := f.store.BranchConversation(r.Context(), u.ID, src.ID, platformMessageID, req.Label)
	if err != nil {
		compatErr(w, http.StatusBadRequest, "BranchFailed")
		return
	}
	f.writeNewChannel(w, r, u, child)
}

// writeNewChannel projects a freshly created storyline as a channel the client
// can open, so the frontend does not need a second lookup after either action.
func (f *Facade) writeNewChannel(w http.ResponseWriter, r *http.Request, u *domain.User, child *domain.Conversation) {
	ctx := r.Context()
	owner, isGroup := roomFiling(child)
	directName, directDesc := "", ""
	if !isGroup && owner != "" {
		if c, err := f.store.CharacterForUser(ctx, u.ID, owner); err == nil {
			directName = c.Name
			directDesc = strings.TrimSpace(c.Description)
		}
	}
	dto, err := f.channelDTO(ctx, u.ID, *child, owner, directName, directDesc, isGroup)
	if err != nil {
		f.fail(w, "project new channel", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"channel": dto})
}

// handleRecordEngagement accepts a batch of reader signals.
//
// Batched because a card wall produces view events in bursts and one request
// per card would spend more time in HTTP than in the scoring it is trying to
// trigger. These signals are advisory: a beacon that fails costs a little
// personalisation and must never interrupt browsing, so the client treats a
// non-2xx here as ignorable.
func (f *Facade) handleRecordEngagement(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	var req struct {
		Events []store.EngagementEvent `json:"events"`
	}
	if err := decodeBody(r, &req); err != nil {
		compatErr(w, http.StatusBadRequest, "InvalidRequest")
		return
	}
	if len(req.Events) == 0 {
		writeJSON(w, http.StatusAccepted, map[string]int{"recorded": 0})
		return
	}
	n, err := f.store.RecordEngagement(r.Context(), u.ID, req.Events)
	if err != nil {
		compatErr(w, http.StatusBadRequest, "InvalidEngagement")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]int{"recorded": n})
}

// handleAffinity exposes a reader's own scores.
//
// Deliberately visible. A recommendation list nobody can inspect is
// indistinguishable from arbitrary, and being able to see "this was suggested
// because you read three slow-burn chats" is also the only practical way to tell
// whether the weights are doing anything sensible.
func (f *Facade) handleAffinity(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	scores, err := f.store.AffinityScores(r.Context(), u.ID, 50)
	if err != nil {
		f.fail(w, "load affinity", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"scores": scores})
}

// handleForYou ranks the public catalog by what this reader actually reads.
//
// The ranking is intentionally simple and inspectable rather than learned: a
// card inherits the affinity of its creator and the mean of its tags, exploration
// widens while someone has seen little, and recently-served cards are held back.
// Nothing here is a black box, which means a disappointing feed can be
// diagnosed rather than merely endured.
func (f *Facade) handleForYou(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	limit := clampLimit(r.URL.Query().Get("limit"), 24)

	// Rank after fetching, so the pool has to be comfortably larger than the
	// page: the interesting cards are only identifiable once the scores are
	// known, and they may be anywhere in the provider merge.
	const pool = 120
	candidates := searchPublic(r.Context(), f.log, "", pool, 0, providerQuery{Sort: "default"})

	scores, err := f.store.AffinityScores(r.Context(), u.ID, 200)
	if err != nil {
		f.fail(w, "load affinity", err)
		return
	}
	served, err := f.store.ServedCardIDs(r.Context(), u.ID, 0)
	if err != nil {
		f.fail(w, "load served", err)
		return
	}

	tagAffinity := map[string]float64{}
	creatorAffinity := map[string]float64{}
	highest := map[string]float64{}
	for _, sc := range scores {
		kind, value, ok := strings.Cut(sc.Key, ":")
		if !ok {
			continue
		}
		switch kind {
		case "tag":
			if _, dup := tagAffinity[value]; !dup {
				tagAffinity[value] = sc.Affinity
			}
		case "creator":
			if _, dup := creatorAffinity[value]; !dup {
				creatorAffinity[value] = sc.Affinity
			}
		case "character":
			if _, dup := highest[value]; !dup {
				highest[value] = sc.Affinity
			}
		}
	}

	explore, exploit := store.FeedWeights(len(served))

	type ranked struct {
		card  PublicCard
		score float64
	}
	picked := make([]ranked, 0, len(candidates))
	seen := map[string]bool{}

	for _, card := range candidates {
		if card.ID == "" || seen[card.ID] {
			continue
		}
		seen[card.ID] = true

		exploitScore := scorePublicCard(card, tagAffinity, creatorAffinity)

		// For a reader with no history, every card has equal exploit and equal
		// exploration, so what you see is purely the provider's default order —
		// the visible complaint was that refreshing changed nothing. Small random
		// jitter breaks that deadlock: refreshing now surfaces a different subset,
		// while served cards still fall and newly served ones stop appearing.
		exploreScore := 1.0 + rand.Float64()*0.5
		if _, already := served[card.ID]; already {
			exploreScore = -1.0
		}
		picked = append(picked, ranked{card: card, score: exploitScore*exploit + exploreScore*explore})
	}

	sort.SliceStable(picked, func(i, j int) bool { return picked[i].score > picked[j].score })

	out := make([]PublicCard, 0, limit)
	have := map[string]bool{}
	for _, p := range picked {
		if len(out) >= limit {
			break
		}
		if _, already := served[p.card.ID]; already || have[p.card.ID] {
			continue
		}
		have[p.card.ID] = true
		out = append(out, p.card)
	}

	// Backfill rather than returning a short feed: someone who has genuinely
	// seen everything should get repeats in rank order, not an empty wall.
	for _, p := range picked {
		if len(out) >= limit {
			break
		}
		if have[p.card.ID] {
			continue
		}
		have[p.card.ID] = true
		out = append(out, p.card)
	}

	if err := f.store.RecordServed(r.Context(), u.ID, len(out)); err != nil {
		f.fail(w, "record served", err)
		return
	}

	outAny := make([]any, 0, len(out))
	for _, c := range out {
		outAny = append(outAny, publicCardDTO(c))
	}
	writeJSON(w, http.StatusOK, map[string]any{"characters": outAny, "explore": explore})
}

// scorePublicCard sums the affinity a card inherits from its metadata.
//
// Averaging the tag contribution rather than summing it is what stops a card
// that was merely tagged with forty things from outranking one the reader has
// actually spent an evening with.
func scorePublicCard(card PublicCard, tagAffinity, creatorAffinity map[string]float64) float64 {
	score := 0.0
	if creator := strings.ToLower(strings.TrimSpace(card.Creator)); creator != "" {
		score += creatorAffinity[creator]
	}
	if len(card.Tags) > 0 {
		sum := 0.0
		for _, tag := range card.Tags {
			sum += tagAffinity[strings.ToLower(strings.TrimSpace(tag))]
		}
		score += sum / float64(len(card.Tags))
	}
	return score
}
