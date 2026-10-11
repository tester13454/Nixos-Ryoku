package stoatcompat

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/mst/charplatform/internal/attest"
	"github.com/mst/charplatform/internal/auth"
	"github.com/mst/charplatform/internal/bus"
	"github.com/mst/charplatform/internal/ingress"
	"github.com/mst/charplatform/internal/tlsfp"
)

// handleLogin exchanges platform email + password credentials for a Stoat
// session. It reuses the platform's own credential check and session store,
// so both the first-party API and this facade share one password policy, one
// throttle budget, and one revocation path.
func (f *Facade) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email        string `json:"email"`
		Password     string `json:"password"`
		FriendlyName string `json:"friendly_name"`
		// The MFA variant of DataLogin carries mfa_ticket instead.
		MFATicket string `json:"mfa_ticket"`
		// Device carries stable signals for the secondary-device access
		// gate. Optional, like the registration door: absent means fewer
		// signals, never a block.
		Device *attest.DeviceSignals `json:"device,omitempty"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	defer r.Body.Close()
	if err := dec.Decode(&req); err != nil {
		compatErr(w, http.StatusBadRequest, "InvalidCredentials")
		return
	}
	if req.MFATicket != "" {
		// The platform has no second factor; say so plainly instead of
		// half-completing a challenge the fork cannot resolve.
		compatErr(w, http.StatusBadRequest, "MFANotSupported")
		return
	}
	u, err := f.store.UserByEmail(r.Context(), strings.TrimSpace(strings.ToLower(req.Email)))
	if err != nil || !auth.VerifyPassword(req.Password, u.PasswordHash) {
		compatErr(w, http.StatusUnauthorized, "InvalidCredentials")
		return
	}
	if u.Suspended {
		compatErr(w, http.StatusForbidden, "AccountSuspended")
		return
	}
	// Same ingress gate as the first-party login: rich accounts on
	// unseen hardware from a new subnet quarantine instead of signing
	// straight in.
	now := f.now()
	ip := peerIP(r)
	deviceHash, buckets := "", map[string]string{}
	if req.Device != nil {
		deviceHash = attest.StableHash(req.Device.Signals())
		buckets = attest.DeviceBuckets(req.Device)
	}
	in := ingress.Input{Coins: u.Coins, DeviceCount: -1}
	if f.devices != nil {
		if hashes, herr := f.devices.DeviceHashesForUser(r.Context(), u.ID); herr == nil {
			in.DeviceCount = len(hashes)
			for _, h := range hashes {
				if deviceHash != "" && h == deviceHash {
					in.SeenDevice = true
					break
				}
			}
		}
	}
	subnetHash := attest.SubnetHash(tokenSecret, ip, now)
	if seen, serr := f.store.SeenSubnet(r.Context(), u.ID, subnetHash, now.Add(-90*24*time.Hour)); serr == nil {
		in.SeenSubnet = seen
	}
	switch ingress.Evaluate(in) {
	case ingress.RejectMaxDevices:
		compatErr(w, http.StatusForbidden, "DeviceLimitExceeded")
		return
	case ingress.Quarantine:
		tok, err := f.auth.Issue()
		if err != nil {
			f.fail(w, "issue session", err)
			return
		}
		if err := f.store.PutSession(r.Context(), tok.Hash, u.ID, tok.ExpiresAt); err != nil {
			f.fail(w, "persist session", err)
			return
		}
		ja3, ja4 := "", ""
		if hello := tlsfp.HelloFromContext(r.Context()); hello != nil {
			ja3, ja4 = hello.JA3(), hello.JA4()
		}
		if err := f.store.CreateQuarantine(r.Context(), u.ID, tok.Hash, deviceHash, subnetHash,
			attest.IPHashOrEmpty(tokenSecret, ip, now), r.UserAgent(), ja3, ja4, buckets); err != nil {
			_ = f.store.DeleteSession(r.Context(), tok.Hash)
			f.fail(w, "quarantine record", err)
			return
		}
		if f.geoasn != nil {
			if info, ok := f.geoasn.Lookup(ip); ok {
				_ = f.store.UpdateQuarantineGeo(r.Context(), tok.Hash,
					int64(info.ASN), info.Org, info.Country, info.Lat, info.Lon,
					info.Datacenter, info.Proxy)
			}
		}
		if f.bus != nil {
			if err := f.bus.EnqueueInspect(r.Context(), bus.Job{
				UserID: u.ID, SessionTokenHash: tok.Hash,
				EnqueuedAt: now,
			}); err != nil && err != bus.ErrDisabled {
				f.log.Warn("inspect wake-up", "err", err)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":              "PENDING_AUTHORIZATION",
			"message":             "Authorizing this device. Please check back later (up to 24 hours).",
			"retry_after_seconds": 3600,
			"token":               tok.Value,
		})
		return
	}
	tok, err := f.auth.Issue()
	if err != nil {
		f.fail(w, "issue session", err)
		return
	}
	if err := f.store.PutSession(r.Context(), tok.Hash, u.ID, tok.ExpiresAt); err != nil {
		f.fail(w, "persist session", err)
		return
	}
	sessID, err := f.store.CompatID(r.Context(), "session", tok.Hash, now)
	if err != nil {
		f.fail(w, "session compat id", err)
		return
	}
	userID, err := f.store.CompatID(r.Context(), "user", u.ID, now)
	if err != nil {
		f.fail(w, "user compat id", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"result":  "Success",
		"_id":     sessID,
		"user_id": userID,
		"token":   tok.Value,
		"name":    req.FriendlyName,
	})
}

// handleLogout revokes the session named by X-Session-Token. Unknown tokens
// still answer success so logout is idempotent from the client's view.
func (f *Facade) handleLogout(w http.ResponseWriter, r *http.Request) {
	if raw := r.Header.Get("X-Session-Token"); raw != "" {
		_ = f.store.DeleteSession(r.Context(), f.auth.Hash(raw))
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}
