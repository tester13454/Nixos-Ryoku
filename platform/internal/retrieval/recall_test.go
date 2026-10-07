package retrieval

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/store"
)

type fakeStore struct {
	// hits is returned in order, ignoring the query vector. The vector is only
	// checked for emptiness, because verifying cosine ordering is Postgres's job
	// and is covered by the store tests.
	hits   []store.RecalledCard
	lastQ  string
	lastUC int
	err    error
}

func (f *fakeStore) RecallMemoryCards(_ context.Context, _ string, _ *string,
	q string, limit int) ([]store.RecalledCard, error) {
	f.lastQ = q
	f.lastUC = limit
	if f.err != nil {
		return nil, f.err
	}
	if limit < len(f.hits) {
		return f.hits[:limit], nil
	}
	return f.hits, nil
}

func card(layer, subj, pred, obj string) store.RecalledCard {
	return store.RecalledCard{MemoryCard: domain.MemoryCard{
		Layer: layer, Subject: subj, Predicate: pred, Object: obj,
	}}
}

func embedServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/embeddings" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"embedding": []float32{0.1, 0.2}}},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestRecallReranksAndTruncates(t *testing.T) {
	srv := embedServer(t)
	// The reranker returns results out of index order on purpose, exactly as
	// llama.cpp does -- it ranks by score, not by input position.
	rr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results": []map[string]any{
				{"index": 2, "relevance_score": 9.0},
				{"index": 0, "relevance_score": 1.0},
				{"index": 1, "relevance_score": 5.0},
			},
		})
	}))
	defer rr.Close()

	fs := &fakeStore{hits: []store.RecalledCard{
		card("L3", "maya", "lives in", "porto"),
		card("L3", "maya", "works at", "hospital"),
		card("L3", "maya", "is allergic to", "penicillin"),
		card("L3", "unrelated", "is", "thing"),
	}}
	rc := NewRecaller(NewSidecarEmbedder(srv.URL, 0), NewReranker(rr.URL, 0), fs).SetDepth(3, 2)

	got, err := rc.Recall(context.Background(), "u1", nil, "where does maya work")
	if err != nil {
		t.Fatalf("Recall: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d cards, want 2 (final=2)", len(got))
	}
	// Order must follow the reranker (2, 0, 1), not the vector order (0, 1, 2),
	// then be cut to final=2.
	if got[0].Object != "penicillin" || got[1].Object != "porto" {
		t.Errorf("rerank order not applied: got %q then %q", got[0].Object, got[1].Object)
	}
	if fs.lastUC != 3 {
		t.Errorf("vector search depth = %d, want 3", fs.lastUC)
	}
	if fs.lastQ == "" {
		t.Error("store was called with an empty query vector")
	}
}

// The reranker is the expensive half. If it fails we still have a usable ranking,
// and dropping to no memory at all would be a worse outcome than an imperfect one.
func TestRecallFallsBackToVectorOrder(t *testing.T) {
	srv := embedServer(t)
	rr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer rr.Close()

	fs := &fakeStore{hits: []store.RecalledCard{
		card("L3", "a", "is", "first"),
		card("L3", "b", "is", "second"),
	}}
	rc := NewRecaller(NewSidecarEmbedder(srv.URL, 0), NewReranker(rr.URL, 0), fs)

	got, err := rc.Recall(context.Background(), "u1", nil, "q")
	if err != nil {
		t.Fatalf("a reranker failure must not fail the turn, got %v", err)
	}
	if len(got) != 2 || got[0].Object != "first" {
		t.Errorf("expected vector order preserved, got %+v", got)
	}
}

func TestRecallPropagatesEmbedFailure(t *testing.T) {
	rr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer rr.Close()
	fs := &fakeStore{}
	// Port 1 is closed, so embedding fails. With no vector there is nothing to
	// rank by, so this must be an error rather than a silent empty result.
	rc := NewRecaller(NewSidecarEmbedder("http://127.0.0.1:1", 0), NewReranker(rr.URL, 0), fs)
	if _, err := rc.Recall(context.Background(), "u1", nil, "q"); err == nil {
		t.Fatal("expected an error when the embedder is unreachable")
	}
}

func TestRecallNoCandidates(t *testing.T) {
	srv := embedServer(t)
	fs := &fakeStore{}
	rc := NewRecaller(NewSidecarEmbedder(srv.URL, 0), nil, fs)
	got, err := rc.Recall(context.Background(), "u1", nil, "q")
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v; want empty and no error", got, err)
	}
}

func TestFormatSeparatesFactsFromSummaries(t *testing.T) {
	out := Format([]store.RecalledCard{
		card("L3", "maya", "lives in", "porto"),
		{MemoryCard: domain.MemoryCard{Layer: "L2", Content: "They compared notes on the harbour."}},
	})
	for _, want := range []string{"Facts:", "Earlier in this conversation:", "maya lives in porto", "harbour"} {
		if !contains(out, want) {
			t.Errorf("formatted memory missing %q:\n%s", want, out)
		}
	}
	// Facts must come before the narrative recap so the model treats them as
	// authoritative.
	if idx(out, "Facts:") > idx(out, "Earlier in this conversation:") {
		t.Errorf("facts must precede the recap:\n%s", out)
	}
}

func TestFormatEmptyIsEmpty(t *testing.T) {
	if got := Format(nil); got != "" {
		t.Errorf("Format(nil) = %q, want empty", got)
	}
}

func TestCardTextPrefersProseOverTriple(t *testing.T) {
	// The reranker must see a sentence-like string. A pipe-joined triple breaks
	// "works at a hospital" across separators and the cross-encoder scores it
	// worse for a question phrased as "where does maya work".
	got := cardText(domain.MemoryCard{
		Subject: "maya", Predicate: "works at", Object: "a hospital", Layer: "L3",
	})
	if got != "maya works at a hospital." {
		t.Errorf("cardText = %q", got)
	}
	got = cardText(domain.MemoryCard{Content: "Only prose here.", Layer: "L2"})
	if got != "Only prose here." {
		t.Errorf("cardText fallback = %q", got)
	}
}

func contains(hay, needle string) bool {
	return idx(hay, needle) >= 0
}

func idx(hay, needle string) int {
	for i := 0; i+len(needle) <= len(hay); i++ {
		if hay[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}
