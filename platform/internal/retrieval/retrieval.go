// Package retrieval turns a user turn into ranked memory cards.
//
// It exists because the memory store had no read path: cards were written with
// an embedding on every extraction and then only ever listed newest-first. This
// package supplies the two model-backed stages that a real recall needs, and
// nothing else -- ranking policy lives in the store and the caller.
//
// Two backends, deliberately:
//
//   - Embeddings and reranking come from the llama.cpp sidecar, because Ollama
//     0.34.2 has no /v1/rerank endpoint at all and its embedder is a different
//     model at a different dimension.
//   - The Ollama path exists as a fallback so a missing sidecar degrades recall
//     quality rather than breaking chat. It is a *different embedding model*,
//     though, and vectors from the two are not interchangeable -- see Embedder.
package retrieval

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Embedder turns text into a pgvector literal.
//
// Dimension matters more than it looks. The store column is fixed width, and the
// sidecar and Ollama embedders do not agree: Qwen3-Embedding-0.6B yields 1024
// dimensions, nomic-embed-text yields 768. Mixing them silently produces recall
// that is merely bad rather than loudly broken, so Dim is checked by the caller
// against the schema.
type Embedder struct {
	hc   *http.Client
	mode string // "sidecar" or "ollama"
	base string
	// name is the model identifier sent to the backend.
	name string
	// dim is the width this backend produces.
	dim int
}

// NewSidecarEmbedder targets a llama.cpp server started with --embedding.
func NewSidecarEmbedder(base string, timeout time.Duration) *Embedder {
	return &Embedder{
		hc:   &http.Client{Timeout: timeout},
		mode: "sidecar",
		base: strings.TrimRight(base, "/"),
		// llama-server ignores the model field; it serves the one it was given.
		name: "embedding",
		dim:  1024,
	}
}

// NewOllamaEmbedder targets Ollama's /api/embed.
func NewOllamaEmbedder(base, model string, timeout time.Duration) *Embedder {
	return &Embedder{
		hc:   &http.Client{Timeout: timeout},
		mode: "ollama",
		base: strings.TrimRight(base, "/"),
		name: model,
		dim:  768,
	}
}

func (e *Embedder) Dim() int     { return e.dim }
func (e *Embedder) Mode() string { return e.mode }

// EmbedVector returns one embedding as floats. The public literal form stays
// the only shape SQL ever sees.
func (e *Embedder) EmbedVector(ctx context.Context, text string) ([]float32, error) {
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("retrieval: refusing to embed empty text")
	}
	var vecs [][]float32
	var err error
	if e.mode == "ollama" {
		vecs, err = e.embedOllama(ctx, []string{text})
	} else {
		vecs, err = e.embedSidecar(ctx, []string{text})
	}
	if err != nil {
		return nil, err
	}
	if len(vecs) != 1 {
		return nil, fmt.Errorf("retrieval: embedder returned %d vectors for 1 input", len(vecs))
	}
	return vecs[0], nil
}

// Embed returns a pgvector literal such as "[0.1,0.2,...]".
func (e *Embedder) Embed(ctx context.Context, text string) (string, error) {
	vec, err := e.EmbedVector(ctx, text)
	if err != nil {
		return "", err
	}
	return toPgVector(vec), nil
}

// EmbedVectors batches raw float vectors for in-process heads
// (same-author cosine, linear classifiers). Unlike EmbedBatch it skips
// pgvector serialisation: heads need arithmetic, not storage.
func (e *Embedder) EmbedVectors(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	if e == nil {
		return nil, fmt.Errorf("retrieval: no embedder")
	}
	if e.mode == "ollama" {
		return e.embedOllama(ctx, texts)
	}
	return e.embedSidecar(ctx, texts)
}

// EmbedBatch exists for re-embedding a user's whole card set during migration.
func (e *Embedder) EmbedBatch(ctx context.Context, texts []string) ([]string, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	if e.mode == "ollama" {
		vecs, err := e.embedOllama(ctx, texts)
		if err != nil {
			return nil, err
		}
		out := make([]string, 0, len(vecs))
		for _, v := range vecs {
			out = append(out, toPgVector(v))
		}
		return out, nil
	}
	vecs, err := e.embedSidecar(ctx, texts)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(vecs))
	for _, v := range vecs {
		out = append(out, toPgVector(v))
	}
	return out, nil
}

type sidecarEmbedRequest struct {
	Input []string `json:"input"`
}

type sidecarEmbedResponse struct {
	Data []struct {
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
	Error string `json:"error,omitempty"`
}

func (e *Embedder) embedSidecar(ctx context.Context, texts []string) ([][]float32, error) {
	body, err := json.Marshal(sidecarEmbedRequest{Input: texts})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.base+"/v1/embeddings",
		bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("retrieval: sidecar embed: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("retrieval: sidecar embed: status %d: %s",
			resp.StatusCode, clip(string(raw), 200))
	}
	var out sidecarEmbedResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("retrieval: sidecar embed decode: %w", err)
	}
	if out.Error != "" {
		return nil, fmt.Errorf("retrieval: sidecar embed: %s", out.Error)
	}
	vecs := make([][]float32, 0, len(out.Data))
	for _, d := range out.Data {
		vecs = append(vecs, d.Embedding)
	}
	return vecs, nil
}

type ollamaEmbedRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

type ollamaEmbedResponse struct {
	Embeddings [][]float32 `json:"embeddings"`
	Error      string      `json:"error,omitempty"`
}

func (e *Embedder) embedOllama(ctx context.Context, texts []string) ([][]float32, error) {
	body, err := json.Marshal(ollamaEmbedRequest{Model: e.name, Input: texts})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.base+"/api/embed",
		bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("retrieval: ollama embed: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("retrieval: ollama embed: status %d: %s",
			resp.StatusCode, clip(string(raw), 200))
	}
	var out ollamaEmbedResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("retrieval: ollama embed decode: %w", err)
	}
	if out.Error != "" {
		return nil, fmt.Errorf("retrieval: ollama embed: %s", out.Error)
	}
	return out.Embeddings, nil
}

// Reranker rescores candidates with a cross-encoder.
//
// This is a genuine second stage, not a cosmetic one: a bi-encoder scores query
// and document independently, so a card about Lisbon competes well against a
// question about Porto. A cross-encoder reads both together and is markedly
// better at exactly that, which is the dominant error mode here.
//
// Measured cost is ~9.5ms per document on this GPU, so callers should rerank a
// shortlist (20 is the measured sweet spot, ~190ms) rather than a full result
// set.
type Reranker struct {
	hc   *http.Client
	base string
}

func NewReranker(base string, timeout time.Duration) *Reranker {
	return &Reranker{
		hc:   &http.Client{Timeout: timeout},
		base: strings.TrimRight(base, "/"),
	}
}

type rerankRequest struct {
	Query     string   `json:"query"`
	Documents []string `json:"documents"`
}

type rerankResponse struct {
	Results []struct {
		Index          int     `json:"index"`
		RelevanceScore float64 `json:"relevance_score"`
	} `json:"results"`
	Error string `json:"error,omitempty"`
}

// Rerank returns candidate indices ordered best-first, carrying the cross-encoder
// score alongside each one.
func (r *Reranker) Rerank(ctx context.Context, query string, docs []string) ([]Scored, error) {
	if len(docs) == 0 {
		return nil, nil
	}
	if strings.TrimSpace(query) == "" {
		return nil, fmt.Errorf("retrieval: rerank needs a query")
	}
	body, err := json.Marshal(rerankRequest{Query: query, Documents: docs})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.base+"/v1/rerank",
		bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("retrieval: rerank: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("retrieval: rerank: status %d: %s",
			resp.StatusCode, clip(string(raw), 200))
	}
	var out rerankResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("retrieval: rerank decode: %w", err)
	}
	if out.Error != "" {
		return nil, fmt.Errorf("retrieval: rerank: %s", out.Error)
	}
	scored := make([]Scored, 0, len(out.Results))
	for _, res := range out.Results {
		if res.Index < 0 || res.Index >= len(docs) {
			// A malformed index must not silently shift every later candidate.
			return nil, fmt.Errorf("retrieval: rerank returned out-of-range index %d for %d docs",
				res.Index, len(docs))
		}
		scored = append(scored, Scored{Index: res.Index, Score: res.RelevanceScore})
	}
	return scored, nil
}

// Scored pairs a candidate's original position with its rerank score.
type Scored struct {
	Index int
	Score float64
}

// VectorLiteral renders a float slice as a pgvector literal.
func VectorLiteral(v []float32) string { return toPgVector(v) }

func toPgVector(v []float32) string {
	var b strings.Builder
	b.WriteByte('[')
	for i, f := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%g", f)
	}
	b.WriteByte(']')
	return b.String()
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
