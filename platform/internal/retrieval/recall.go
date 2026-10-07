package retrieval

import (
	"context"
	"fmt"
	"strings"

	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/store"
)

// CardStore is the slice of the memory store that recall needs.
//
// Declared as an interface so this package stays testable without a live
// Postgres, and so the recall policy (how deep to search, how much to rerank,
// how many cards to inject) is testable independently of SQL.
type CardStore interface {
	RecallMemoryCards(ctx context.Context, userID string, characterID *string,
		queryVec string, limit int) ([]store.RecalledCard, error)
}

// Recaller runs the two-stage retrieval: bi-encoder candidate generation, then
// cross-encoder reranking.
//
// Both stages are load-bearing rather than belt-and-braces. The vector search is
// fast (single-digit milliseconds) but compares a query and a card
// independently, so it confuses neighbouring places -- a card about Lisbon ranks
// well against a question about Porto. The reranker reads the pair together and
// fixes exactly that, at ~9.5ms per document on this GPU.
type Recaller struct {
	embed  *Embedder
	rerank *Reranker
	store  CardStore

	// candidates is how deep the vector search goes. It must exceed final,
	// because the whole point of the reranker is to reorder a shortlist.
	candidates int
	// final is how many cards reach the prompt.
	final int
}

// NewRecaller defaults to the measured operating point: search 20, rerank those
// 20, inject the best 5. Reranking 50 measured ~479ms against 20's ~191ms, and
// the extra candidates changed nothing on the fixtures used to pick this.
func NewRecaller(embed *Embedder, rerank *Reranker, st CardStore) *Recaller {
	return &Recaller{embed: embed, rerank: rerank, store: st, candidates: 20, final: 5}
}

func (r *Recaller) SetDepth(candidates, final int) *Recaller {
	if candidates > 0 {
		r.candidates = candidates
	}
	if final > 0 {
		r.final = final
	}
	return r
}

// EmbedCard embeds one card's retrieval text and reports the vector's width.
// Manual memory writes need the same sidecar path as recall, not a second
// embedder implementation, so the check happens against the live vector rather
// than configuration alone.
func (r *Recaller) EmbedCard(ctx context.Context, text string) (string, int, error) {
	vec, err := r.embed.EmbedVector(ctx, text)
	if err != nil {
		return "", 0, err
	}
	return VectorLiteral(vec), len(vec), nil
}

// Recall returns the cards most relevant to query, best first.
//
// Degradation is deliberate and one-directional. If the reranker is unavailable
// the vector ranking is used as-is rather than failing the turn, because
// imperfect memory is much better than none. If the embedder is unavailable there
// is nothing to rank by at all, so that is reported as an error and the caller
// decides.
func (r *Recaller) Recall(ctx context.Context, userID string, characterID *string,
	query string) ([]store.RecalledCard, error) {
	vec, err := r.embed.Embed(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("recall: embed query: %w", err)
	}
	hits, err := r.store.RecallMemoryCards(ctx, userID, characterID, vec, r.candidates)
	if err != nil {
		return nil, fmt.Errorf("recall: vector search: %w", err)
	}
	if len(hits) == 0 {
		return nil, nil
	}
	if r.rerank == nil || len(hits) == 1 {
		return take(hits, r.final), nil
	}

	docs := make([]string, len(hits))
	for i, h := range hits {
		docs[i] = cardText(h.MemoryCard)
	}
	scored, err := r.rerank.Rerank(ctx, query, docs)
	if err != nil || len(scored) == 0 {
		// Log-worthy but not turn-fatal; see the method comment.
		return take(hits, r.final), nil
	}
	out := make([]store.RecalledCard, 0, len(scored))
	for _, s := range scored {
		out = append(out, hits[s.Index])
	}
	return take(out, r.final), nil
}

func take(in []store.RecalledCard, n int) []store.RecalledCard {
	if n > 0 && len(in) > n {
		return in[:n]
	}
	return in
}

// cardText is what both the reranker and the model see.
//
// The prose form is used rather than the bare triple because a query like "where
// does Maya work" needs the sentence to match the slot "works at"; the
// pipe-joined triple fragments the phrase the reranker is trying to score.
func cardText(c domain.MemoryCard) string {
	switch {
	case c.Subject != "" && c.Predicate != "" && c.Object != "":
		return strings.TrimSpace(c.Subject + " " + c.Predicate + " " + c.Object + ".")
	case c.Content != "":
		return c.Content
	default:
		return strings.TrimSpace(c.Subject + " " + c.Predicate + " " + c.Object)
	}
}

// Format renders recalled cards as a system message.
//
// Grouped by layer and labelled, because an undifferentiated list of sentences
// gets treated by the model as flavour text rather than as established fact.
// The superseded-value hazard is handled upstream: retired cards are excluded by
// the query, so nothing here needs to warn about them.
func Format(cards []store.RecalledCard) string {
	if len(cards) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("What you already know about this user. Treat it as established fact; ")
	b.WriteString("do not contradict it or ask again about it.\n")

	facts := make([]string, 0, len(cards))
	summaries := make([]string, 0, len(cards))
	for _, c := range cards {
		if c.Layer == "L2" {
			summaries = append(summaries, strings.TrimSpace(c.Content))
			continue
		}
		line := strings.TrimSpace(c.Subject + " " + c.Predicate + " " + c.Object)
		if line == "" {
			line = strings.TrimSpace(c.Content)
		}
		if line != "" {
			facts = append(facts, "- "+line+".")
		}
	}
	if len(facts) > 0 {
		b.WriteString("\nFacts:\n")
		b.WriteString(strings.Join(facts, "\n"))
	}
	if len(summaries) > 0 {
		b.WriteString("\nEarlier in this conversation:\n")
		for _, s := range summaries {
			b.WriteString("- " + s + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}
