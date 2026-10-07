package retrieval

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestVectorLiteral(t *testing.T) {
	got := VectorLiteral([]float32{1, -0.5, 0.25})
	want := "[1,-0.5,0.25]"
	if got != want {
		t.Fatalf("VectorLiteral = %q, want %q", got, want)
	}
	if got := VectorLiteral(nil); got != "[]" {
		t.Fatalf("VectorLiteral(nil) = %q, want %q", got, "[]")
	}
}

func TestEmbedRejectsEmptyText(t *testing.T) {
	// An empty string embedded anyway yields a valid-but-meaningless vector that
	// will match everything at roughly the same distance, quietly degrading
	// recall. Refuse instead.
	e := NewSidecarEmbedder("http://127.0.0.1:1", 0)
	if _, err := e.Embed(context.Background(), "   "); err == nil {
		t.Fatal("expected an error for blank input")
	}
}

func TestSidecarEmbed(t *testing.T) {
	var gotInput []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		var req sidecarEmbedRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode: %v", err)
		}
		gotInput = req.Input
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"embedding": []float32{0.1, 0.2, 0.3}}},
		})
	}))
	defer srv.Close()

	e := NewSidecarEmbedder(srv.URL, 0)
	vec, err := e.Embed(context.Background(), "where does maya work")
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if vec != "[0.1,0.2,0.3]" {
		t.Errorf("vector = %q", vec)
	}
	if len(gotInput) != 1 || gotInput[0] != "where does maya work" {
		t.Errorf("server saw input %v", gotInput)
	}
}

func TestSidecarEmbedReportsBackendError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"model not loaded"}`))
	}))
	defer srv.Close()

	e := NewSidecarEmbedder(srv.URL, 0)
	_, err := e.Embed(context.Background(), "hello")
	if err == nil {
		t.Fatal("expected an error")
	}
	// The message has to name the cause, or a sidecar that failed to start is
	// indistinguishable from a bad query in the logs.
	if !strings.Contains(err.Error(), "model not loaded") {
		t.Errorf("error %q does not include the backend message", err)
	}
}

func TestOllamaEmbed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/embed" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		var req ollamaEmbedRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if req.Model != "nomic-embed-text" {
			t.Errorf("model = %q", req.Model)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"embeddings": [][]float32{{0.5, 0.5}},
		})
	}))
	defer srv.Close()

	e := NewOllamaEmbedder(srv.URL, "nomic-embed-text", 0)
	vec, err := e.Embed(context.Background(), "hi")
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if vec != "[0.5,0.5]" {
		t.Errorf("vector = %q", vec)
	}
}

// The two backends disagree on width. A caller that mixes them gets recall that
// is quietly worse rather than loudly broken, so the dimension is part of the
// constructor contract and is asserted here.
func TestEmbedderDimensionsDiffer(t *testing.T) {
	if got := NewSidecarEmbedder("http://x", 0).Dim(); got != 1024 {
		t.Errorf("sidecar dim = %d, want 1024", got)
	}
	if got := NewOllamaEmbedder("http://x", "nomic-embed-text", 0).Dim(); got != 768 {
		t.Errorf("ollama dim = %d, want 768", got)
	}
}

func TestRerank(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req rerankRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(req.Documents) != 2 {
			t.Errorf("server saw %d documents", len(req.Documents))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results": []map[string]any{
				{"index": 1, "relevance_score": 4.25},
				{"index": 0, "relevance_score": -11.02},
			},
		})
	}))
	defer srv.Close()

	r := NewReranker(srv.URL, 0)
	got, err := r.Rerank(context.Background(), "where does maya work",
		[]string{"unrelated", "maya works at a hospital"})
	if err != nil {
		t.Fatalf("Rerank: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d results, want 2", len(got))
	}
	if got[0].Index != 1 || got[0].Score != 4.25 {
		t.Errorf("best result = %+v, want index 1 score 4.25", got[0])
	}
}

// A cross-encoder that emits an index the caller cannot use must not be allowed
// to shift every later candidate by one.
func TestRerankRejectsOutOfRangeIndex(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results": []map[string]any{{"index": 7, "relevance_score": 1}},
		})
	}))
	defer srv.Close()

	r := NewReranker(srv.URL, 0)
	if _, err := r.Rerank(context.Background(), "q", []string{"only one doc"}); err == nil {
		t.Fatal("expected an error for an out-of-range index")
	}
}

func TestRerankNoDocuments(t *testing.T) {
	r := NewReranker("http://127.0.0.1:1", 0)
	got, err := r.Rerank(context.Background(), "q", nil)
	if err != nil || got != nil {
		t.Fatalf("Rerank(nil docs) = %v, %v; want nil, nil", got, err)
	}
}

func TestRerankRejectsEmptyQuery(t *testing.T) {
	r := NewReranker("http://127.0.0.1:1", 0)
	if _, err := r.Rerank(context.Background(), "  ", []string{"a"}); err == nil {
		t.Fatal("expected an error for a blank query")
	}
}
