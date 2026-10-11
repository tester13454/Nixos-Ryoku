package api

import (
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mst/charplatform/internal/domain"
)

func testHoldServer() *Server {
	return &Server{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func TestImportFrozenOnHold(t *testing.T) {
	s := testHoldServer()
	req := httptest.NewRequest("POST", "/api/characters/import",
		strings.NewReader(`{"card":{}}`))
	rec := httptest.NewRecorder()
	s.handleImportCharacter(rec, req, &domain.User{AgeHold: true})
	if rec.Code != 403 {
		t.Fatalf("held import must 403, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "age_hold") {
		t.Fatalf("held import must carry age_hold code: %s", rec.Body.String())
	}
}

func TestImportPassesGateWhenClear(t *testing.T) {
	s := testHoldServer()
	// Invalid JSON must reach the decoder (400), proving the hold gate
	// did not fire first. The store is nil here, so valid JSON would
	// panic -- invalid JSON is the controlled probe.
	req := httptest.NewRequest("POST", "/api/characters/import",
		strings.NewReader(`{invalid`))
	rec := httptest.NewRecorder()
	s.handleImportCharacter(rec, req, &domain.User{})
	if rec.Code != 400 {
		t.Fatalf("clear import with bad json must 400, got %d", rec.Code)
	}
}
