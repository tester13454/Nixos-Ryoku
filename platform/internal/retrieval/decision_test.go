package retrieval

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestDecisionChoiceEnvelope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/systemone" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		qs, ok := body["questions"].(map[string]any)
		if !ok || qs["q"] == nil {
			t.Fatal("missing questions.q")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"answers": map[string]any{
				"q": map[string]any{
					"type":          "choice",
					"choice":        "location",
					"probabilities": map[string]any{"location": 0.8, "occupation": 0.2},
					"confidence":    0.6,
				},
			},
		})
	}))
	defer srv.Close()
	d := NewDecisionClassifier(srv.URL, 5*time.Second)
	if !d.Enabled() {
		t.Fatal("client should be enabled")
	}
	choice, probs, conf, err := d.Choice(context.Background(), "lives in", "pick", map[string]string{
		"location": "where someone lives", "occupation": "what someone does",
	})
	if err != nil {
		t.Fatal(err)
	}
	if choice != "location" || probs["location"] != 0.8 || conf != 0.8 {
		t.Fatalf("bad parse: %q %v %v", choice, probs, conf)
	}
	// Confidence is max(p) computed client-side (0.8), NOT the server's
	// entropy confidence (0.6 in the stub): gate semantics asserted here.
}

func TestDecisionChoiceBareMap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"q": map[string]any{
				"type":          "choice",
				"choice":        "age",
				"probabilities": map[string]any{"age": 0.9},
				"confidence":    0.8,
			},
		})
	}))
	defer srv.Close()
	d := NewDecisionClassifier(srv.URL, 5*time.Second)
	choice, _, _, err := d.Choice(context.Background(), "is 12", "pick", map[string]string{"age": "x"})
	if err != nil || choice != "age" {
		t.Fatalf("bare map must parse: %v %q", err, choice)
	}
}

func TestDecisionDisabled(t *testing.T) {
	d := NewDecisionClassifier("", 5*time.Second)
	if d.Enabled() {
		t.Fatal("empty base must be disabled")
	}
	if _, _, _, err := d.Choice(context.Background(), "x", "y", map[string]string{"a": "b"}); err == nil {
		t.Fatal("disabled client must error")
	}
}

func TestDecisionServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	d := NewDecisionClassifier(srv.URL, 5*time.Second)
	if _, _, _, err := d.Choice(context.Background(), "x", "y", map[string]string{"a": "b"}); err == nil {
		t.Fatal("non-200 must error")
	}
}
