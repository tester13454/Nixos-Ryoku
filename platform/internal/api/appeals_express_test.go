package api

import "testing"

func TestIsAppealPath(t *testing.T) {
	open := []string{
		"/api/me/appeals",
		"/api/me/appeals/abc/flow",
		"/api/me/appeals/abc/express/attest",
	}
	for _, p := range open {
		if !isAppealPath(p) {
			t.Errorf("isAppealPath(%q) = false, want true", p)
		}
	}
	closed := []string{
		"/api/me",
		"/api/me/appeals-evil",
		"/api/me/device-status",
		"/api/review/appeals/abc/grant",
		"/v1/chat/completions",
		"",
	}
	for _, p := range closed {
		if isAppealPath(p) {
			t.Errorf("isAppealPath(%q) = true, want false", p)
		}
	}
}

func TestSuspendedOpen(t *testing.T) {
	open := [][2]string{
		{"/api/me/appeals", "GET"},
		{"/api/me/appeals", "POST"},
		{"/api/me/appeals/abc/flow", "GET"},
		{"/api/me/appeals/abc/express/verify", "POST"},
		{"/api/me", "GET"},
		{"/api/me/email/verify-request", "POST"},
	}
	for _, c := range open {
		if !suspendedOpen(c[0], c[1]) {
			t.Errorf("suspendedOpen(%q, %q) = false, want true", c[0], c[1])
		}
	}
	closed := [][2]string{
		{"/api/me", "POST"},
		{"/api/me", "PATCH"},
		{"/api/me/email/verify-request", "GET"},
		{"/api/me/coins/purchase", "POST"},
		{"/api/me/appeals-evil", "GET"},
		{"/v1/chat/completions", "POST"},
		{"/api/review/appeals/abc/grant", "POST"},
	}
	for _, c := range closed {
		if suspendedOpen(c[0], c[1]) {
			t.Errorf("suspendedOpen(%q, %q) = true, want false", c[0], c[1])
		}
	}
}
