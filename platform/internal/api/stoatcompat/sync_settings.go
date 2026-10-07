package stoatcompat

import (
	"encoding/json"
	"net/http"
)

// syncedKeys is the exact set the fork synchronises (notification state,
// channel ordering, release notes, server folders). Anything else is ignored
// on write and omitted on read — this table is not a generic key-value store.
var syncedKeys = []string{"ordering", "notifications", "release-notes", "server-folders"}

func isSyncedKey(key string) bool {
	for _, k := range syncedKeys {
		if k == key {
			return true
		}
	}
	return false
}

// handleSyncSettingsFetch answers the boot-time settings sync with one
// [revision, value] pair per known key. Unknown keys are omitted rather than
// erroring so a newer client never wedges against this backend.
func (f *Facade) handleSyncSettingsFetch(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	var req struct {
		Keys []string `json:"keys"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	defer r.Body.Close()
	if err := dec.Decode(&req); err != nil {
		compatErr(w, http.StatusBadRequest, "InvalidSync")
		return
	}
	keys := make([]string, 0, len(req.Keys))
	for _, key := range req.Keys {
		if isSyncedKey(key) {
			keys = append(keys, key)
		}
	}
	rows, err := f.store.CompatSettings(r.Context(), u.ID, keys)
	if err != nil {
		f.fail(w, "fetch settings", err)
		return
	}
	out := map[string]any{}
	for key, st := range rows {
		out[key] = []any{st.Revision, st.Value}
	}
	writeJSON(w, http.StatusOK, out)
}

// handleSyncSettingsSet stores one revision per known key when it is newer
// than what is kept. Values are opaque client state; the size bound is
// enforced by the store.
func (f *Facade) handleSyncSettingsSet(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	var req map[string]any
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	defer r.Body.Close()
	if err := dec.Decode(&req); err != nil {
		compatErr(w, http.StatusBadRequest, "InvalidSync")
		return
	}
	var revision int64
	if ts, ok := req["timestamp"].(float64); ok && ts > 0 {
		revision = int64(ts)
	}
	for key, raw := range req {
		if !isSyncedKey(key) {
			continue
		}
		value, ok := raw.(string)
		if !ok {
			continue
		}
		if err := f.store.SetCompatSetting(r.Context(), u.ID, key, revision, value); err != nil {
			f.fail(w, "store settings", err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}
