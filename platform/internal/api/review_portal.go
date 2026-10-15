package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/store"
)

// Reviewer/support portal: account lookup and support actions.
//
// Lookup is reviewer-visible; money, roles, and test tags are
// admin-only (see requireAdmin). Every mutating call requires a
// non-empty reason, is throttled, and writes an op_* audit row to
// enforcement_log — there is no silent operator path. The bundle
// endpoint is built field-by-field and never includes password
// hashes, session tokens, or BYOK keys.

// requireAdmin gates operator-money/role routes on the admin role.
// Bootstrap and last-admin rules live in the promote handler; this
// gate only checks the caller's current tier.
func (s *Server) requireAdmin(next authedHandler) http.Handler {
	return s.authed(func(w http.ResponseWriter, r *http.Request, u *domain.User) {
		if u.Role != "admin" {
			openAIErr(w, http.StatusForbidden, "admin access required", "invalid_request_error")
			return
		}
		next(w, r, u)
	})
}

// opReason decodes a reason-bearing body. Shared shape: every portal
// mutation carries its justification for the audit row.
func opReason[T any](w http.ResponseWriter, r *http.Request, req *T, getReason func(*T) string) (string, bool) {
	if err := decodeJSON(r, req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return "", false
	}
	if strings.TrimSpace(getReason(req)) == "" {
		openAIErr(w, http.StatusBadRequest, "an operator reason is required", "invalid_request_error")
		return "", false
	}
	return strings.TrimSpace(getReason(req)), true
}

// auditOp records one operator action. Target may be nil for
// non-account actions (waves, switches); the operator and reason
// always travel in the detail.
func (s *Server) auditOp(ctx context.Context, action string, target *string, operator, reason string, extra map[string]any) {
	detail := map[string]any{"operator": operator, "reason": reason}
	for k, v := range extra {
		detail[k] = v
	}
	_ = s.store.LogEnforcement(ctx, nil, target, action, detail)
}

type accountQuery struct {
	Email    string `json:"email"`
	Username string `json:"username"`
	ID       string `json:"id"`
}

// handleLookupAccount returns the support bundle for one account,
// found by email, display name, or id. Reviewer-visible; field-built
// so secrets can never leak through a struct tag change.
func (s *Server) handleLookupAccount(w http.ResponseWriter, r *http.Request, _ *domain.User) {
	q := r.URL.Query()
	var (
		u   *domain.User
		err error
	)
	ctx := r.Context()
	switch {
	case q.Get("email") != "":
		u, err = s.store.UserByEmail(ctx, strings.TrimSpace(strings.ToLower(q.Get("email"))))
	case q.Get("username") != "":
		u, err = s.store.UserByName(ctx, strings.TrimSpace(q.Get("username")))
	case q.Get("id") != "":
		u, err = s.store.UserByID(ctx, strings.TrimSpace(q.Get("id")))
	default:
		openAIErr(w, http.StatusBadRequest, "email, username, or id is required", "invalid_request_error")
		return
	}
	if err != nil {
		openAIErr(w, http.StatusNotFound, "account not found", "invalid_request_error")
		return
	}
	strikes, _ := s.store.StrikesForUser(ctx, u.ID)
	appeals, _ := s.store.AppealsForUser(ctx, u.ID, 20)
	ents, _ := s.store.ListEntitlements(ctx, u.ID)
	log, _ := s.store.RecentEnforcement(ctx, u.ID, 20)
	banCode, _ := s.store.BanReason(ctx, u.ID)
	isTest, _ := s.store.IsTestAccount(ctx, u.ID)
	if strikes == nil {
		strikes = []store.StrikeRef{}
	}
	if appeals == nil {
		appeals = []store.Appeal{}
	}
	if ents == nil {
		ents = []store.Entitlement{}
	}
	if log == nil {
		log = []store.EnforcementEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"account": map[string]any{
			"id": u.ID, "email": u.Email, "username": u.Username,
			"display_name": u.DisplayName, "tier": u.Tier, "coins": u.Coins,
			"role": u.Role, "suspended": u.Suspended,
			"ban_reason_code": banCode, "age_hold": u.AgeHold,
			"coin_earning_blocked": u.CoinEarningBlocked,
			"is_test":              isTest, "policy_version": u.PolicyVersion,
			"created_at": u.CreatedAt,
		},
		"strikes":      strikes,
		"appeals":      appeals,
		"entitlements": ents,
		"audit":        log,
	})
}

type roleChangeRequest struct {
	UserID string `json:"user_id"`
	Role   string `json:"role"`
	Reason string `json:"reason"`
}

// handleSetRole changes an operator tier. Admin-only, except the
// bootstrap: when no admin exists yet, an email named in
// PLATFORM_ADMIN_EMAILS may promote (once an admin exists the gate
// is admin-only forever). Demoting the last admin is refused.
func (s *Server) handleSetRole(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req roleChangeRequest
	reason, ok := opReason(w, r, &req, func(q *roleChangeRequest) string { return q.Reason })
	if !ok {
		return
	}
	if !store.ValidRole(req.Role) || req.UserID == "" {
		openAIErr(w, http.StatusBadRequest, "user_id and a valid role are required", "invalid_request_error")
		return
	}
	ctx := r.Context()
	if u.Role != "admin" {
		admins, err := s.store.CountAdmins(ctx)
		if err != nil || admins > 0 || !s.adminEmail(u.Email) {
			openAIErr(w, http.StatusForbidden, "admin access required", "invalid_request_error")
			return
		}
		// Bootstrap promotion must itself be an admin promotion:
		// the first privileged account is an admin, never a reviewer.
		if req.Role != "admin" {
			openAIErr(w, http.StatusForbidden, "bootstrap promotion must be to admin", "invalid_request_error")
			return
		}
	}
	target, err := s.store.UserByID(ctx, req.UserID)
	if err != nil {
		openAIErr(w, http.StatusNotFound, "account not found", "invalid_request_error")
		return
	}
	if target.Role == "admin" && req.Role != "admin" {
		if n, err := s.store.CountAdmins(ctx); err != nil || n <= 1 {
			openAIErr(w, http.StatusConflict, "cannot demote the last admin", "invalid_request_error")
			return
		}
	}
	if err := s.store.SetRole(ctx, req.UserID, req.Role); err != nil {
		s.log.Error("portal set role", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not set role", "server_error")
		return
	}
	s.auditOp(ctx, "op_role_change", &req.UserID, u.ID, reason, map[string]any{
		"from": target.Role, "to": req.Role,
	})
	writeJSON(w, http.StatusOK, map[string]any{"user_id": req.UserID, "role": req.Role})
}

// adminEmail reports whether an address is named as a bootstrap admin.
func (s *Server) adminEmail(email string) bool {
	for _, e := range s.cfg.AdminEmails {
		if strings.EqualFold(strings.TrimSpace(e), strings.TrimSpace(email)) {
			return true
		}
	}
	return false
}

type coinGrantRequest struct {
	UserID string `json:"user_id"`
	Coins  int64  `json:"coins"`
	Reason string `json:"reason"`
}

// handleGrantCoins moves coins by operator hand (support compensation,
// goodwill). Positive or negative, never zero, bounded per call; the
// ledger row carries the operator reason, and the audit row carries it
// again. Admin-only.
func (s *Server) handleGrantCoins(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req coinGrantRequest
	reason, ok := opReason(w, r, &req, func(q *coinGrantRequest) string { return q.Reason })
	if !ok {
		return
	}
	if req.UserID == "" || req.Coins == 0 || req.Coins > 100000 || req.Coins < -100000 {
		openAIErr(w, http.StatusBadRequest, "user_id and a nonzero coin amount within ±100000 are required", "invalid_request_error")
		return
	}
	ctx := r.Context()
	target, err := s.store.UserByID(ctx, req.UserID)
	if err != nil {
		openAIErr(w, http.StatusNotFound, "account not found", "invalid_request_error")
		return
	}
	var balance int64
	if req.Coins > 0 {
		balance, err = s.store.CreditCoins(ctx, req.UserID, req.Coins,
			"support: "+reason, "support_grant", string(target.GeoTier), 1.0, nil)
	} else {
		// Negative grants move through the same overdraw-guarded debit
		// path a purchase uses. A support deduction must never be able
		// to mint a negative balance by bypassing that guard.
		balance, err = s.store.DebitCoins(ctx, req.UserID, -req.Coins,
			"support: "+reason, "support_debit", string(target.GeoTier), 1.0, nil)
		if errors.Is(err, store.ErrInsufficientCoins) {
			openAIErr(w, http.StatusConflict, "insufficient coins for the requested deduction", "invalid_request_error")
			return
		}
	}
	if err != nil {
		s.log.Error("portal coin grant", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not move coins", "server_error")
		return
	}
	s.auditOp(ctx, "op_coin_grant", &req.UserID, u.ID, reason, map[string]any{
		"coins": req.Coins, "balance": balance,
	})
	writeJSON(w, http.StatusOK, map[string]any{"user_id": req.UserID, "balance": balance})
}

type entitlementGrantRequest struct {
	UserID  string `json:"user_id"`
	Feature string `json:"feature"`
	Days    int    `json:"days"`
	Reason  string `json:"reason"`
}

// handleGrantEntitlement bestows a premium feature without a coin
// debit (support compensation, test grants). Days <= 0 means owned
// forever. Admin-only.
func (s *Server) handleGrantEntitlement(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req entitlementGrantRequest
	reason, ok := opReason(w, r, &req, func(q *entitlementGrantRequest) string { return q.Reason })
	if !ok {
		return
	}
	if req.UserID == "" || strings.TrimSpace(req.Feature) == "" || req.Days < 0 || req.Days > 365 {
		openAIErr(w, http.StatusBadRequest, "user_id, feature, and days 0-365 are required", "invalid_request_error")
		return
	}
	ctx := r.Context()
	if _, err := s.store.UserByID(ctx, req.UserID); err != nil {
		openAIErr(w, http.StatusNotFound, "account not found", "invalid_request_error")
		return
	}
	var ttl time.Duration
	if req.Days > 0 {
		ttl = time.Duration(req.Days) * 24 * time.Hour
	}
	ent, err := s.store.GrantEntitlement(ctx, req.UserID, strings.TrimSpace(req.Feature), ttl,
		`{"grant":"support"}`)
	if err != nil {
		s.log.Error("portal entitlement grant", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not grant entitlement", "server_error")
		return
	}
	s.auditOp(ctx, "op_entitlement_grant", &req.UserID, u.ID, reason, map[string]any{
		"feature": ent.Feature, "days": req.Days,
	})
	writeJSON(w, http.StatusOK, map[string]any{"user_id": req.UserID, "feature": ent.Feature})
}

type testTagRequest struct {
	UserID string `json:"user_id"`
	IsTest bool   `json:"is_test"`
	Reason string `json:"reason"`
}

// handleSetTestTag flips operator test immunity without SQL. Test
// accounts keep every visible ban label but refuse the irreversible
// act — the safe way to drill enforcement. Admin-only.
func (s *Server) handleSetTestTag(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req testTagRequest
	reason, ok := opReason(w, r, &req, func(q *testTagRequest) string { return q.Reason })
	if !ok {
		return
	}
	if req.UserID == "" {
		openAIErr(w, http.StatusBadRequest, "user_id is required", "invalid_request_error")
		return
	}
	ctx := r.Context()
	if _, err := s.store.UserByID(ctx, req.UserID); err != nil {
		openAIErr(w, http.StatusNotFound, "account not found", "invalid_request_error")
		return
	}
	if err := s.store.SetTestTag(ctx, req.UserID, req.IsTest); err != nil {
		s.log.Error("portal test tag", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not set test tag", "server_error")
		return
	}
	s.auditOp(ctx, "op_test_tag", &req.UserID, u.ID, reason, map[string]any{
		"is_test": req.IsTest,
	})
	writeJSON(w, http.StatusOK, map[string]any{"user_id": req.UserID, "is_test": req.IsTest})
}

type unbanRequest struct {
	DeviceHash string `json:"device_hash"`
	IPHash     string `json:"ip_hash"`
	Reason     string `json:"reason"`
}

// handleUnbanHashes releases device/IP blacklist entries outside an
// appeal (stale bans, shared hardware cleared). At least one hash is
// required. Admin-only; appeal grants remain the normal path.
func (s *Server) handleUnbanHashes(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req unbanRequest
	reason, ok := opReason(w, r, &req, func(q *unbanRequest) string { return q.Reason })
	if !ok {
		return
	}
	if s.devices == nil {
		openAIErr(w, http.StatusServiceUnavailable, "device store unprovisioned", "server_error")
		return
	}
	if strings.TrimSpace(req.DeviceHash) == "" && strings.TrimSpace(req.IPHash) == "" {
		openAIErr(w, http.StatusBadRequest, "device_hash or ip_hash is required", "invalid_request_error")
		return
	}
	ctx := r.Context()
	if h := strings.TrimSpace(req.DeviceHash); h != "" {
		_ = s.devices.UnbanDevice(ctx, h)
	}
	if h := strings.TrimSpace(req.IPHash); h != "" {
		_ = s.devices.UnbanIP(ctx, h)
	}
	s.auditOp(ctx, "op_unban", nil, u.ID, reason, map[string]any{
		"device": strings.TrimSpace(req.DeviceHash) != "",
		"ip":     strings.TrimSpace(req.IPHash) != "",
	})
	writeJSON(w, http.StatusOK, map[string]any{"unbanned": true})
}
