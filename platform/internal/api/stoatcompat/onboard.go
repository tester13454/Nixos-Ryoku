package stoatcompat

import (
	"net/http"
)

// handleOnboardHello tells the fork whether the account needs onboarding.
// Platform accounts always carry a display name from registration, so the
// answer is always false and the client proceeds straight to connect.
func (f *Facade) handleOnboardHello(w http.ResponseWriter, r *http.Request) {
	if _, ok := f.sessionUser(r); !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"onboarding": false})
}

// handleOnboardComplete accepts the onboarding username the fork would send
// for a fresh Stoat account. Because handleOnboardHello never requires
// onboarding this route is unreachable in practice, but serving it keeps a
// client that races the two calls from wedging on a 404.
func (f *Facade) handleOnboardComplete(w http.ResponseWriter, r *http.Request) {
	if _, ok := f.sessionUser(r); !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}
