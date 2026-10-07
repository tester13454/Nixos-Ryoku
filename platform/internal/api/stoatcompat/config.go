package stoatcompat

import (
	"net/http"
	"strings"
)

// handleConfig serves the RevoltConfig discovery document at the facade root.
//
// The fork calls GET {apiURL}/ on boot and caches it as cli.configuration,
// which drives the WebSocket URL, media/proxy endpoints, and limit checks.
// Every capability we do not implement is advertised disabled; the fork hides
// or degrades those code paths instead of calling endpoints that do not
// exist.
func (f *Facade) handleConfig(w http.ResponseWriter, r *http.Request) {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := r.Host
	base := scheme + "://" + host
	wsURL := "ws://" + host + "/api/stoat/events"
	if scheme == "https" {
		wsURL = "wss://" + host + "/api/stoat/events"
	}
	userLimits := map[string]any{
		"outgoing_friend_requests": 0,
		"bots":                     0,
		"message_length":           10000,
		"message_attachments":      0,
		"servers":                  200,
		"voice_quality":            0,
		"video":                    false,
		"video_resolution":         []int{},
		"video_aspect_ratio":       []int{},
		"file_upload_size_limits":  map[string]int{},
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"revolt": "0.16.1-compat",
		"features": map[string]any{
			"captcha":     map[string]any{"enabled": false, "key": ""},
			"email":       false,
			"invite_only": false,
			"autumn": map[string]any{
				"enabled": true,
				"url":     base + "/api/stoat/assets",
			},
			"january": map[string]any{"enabled": false, "url": ""},
			"livekit": map[string]any{"enabled": false, "nodes": []any{}},
			"limits": map[string]any{
				"global": map[string]any{
					"group_size":               25,
					"message_embeds":           0,
					"message_replies":          5,
					"message_reactions":        20,
					"server_emoji":             0,
					"server_roles":             0,
					"server_channels":          200,
					"body_limit_size":          262144,
					"restrict_server_creation": []string{},
					"new_user_hours":           0,
				},
				"new_user": userLimits,
				"default":  userLimits,
			},
			"legal_links": map[string]any{
				"terms_of_service": "",
				"privacy_policy":   "",
				"guidelines":       "",
			},
		},
		"ws":    wsURL,
		"app":   base + "/",
		"vapid": "",
		"build": map[string]any{
			"commit_sha":       "unknown",
			"commit_timestamp": "",
			"semver":           "0.16.1-compat",
			"origin_url":       "",
			"timestamp":        "",
		},
	})
}
