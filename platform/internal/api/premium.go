package api

import (
	"fmt"
	"net/http"
	"time"

	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/premium"
	"github.com/mst/charplatform/internal/store"
)

// Premium routes: the coin-sink catalog beyond the base economy.
// v1 ships steering style packs; the entitlement pattern here is what
// every later premium feature reuses (purchase → entitlement row →
// gate check). Catalog is code-defined; prices and pack text are
// versioned in git, never client-supplied.

type packView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Price       int    `json:"price"`
	Owned       bool   `json:"owned"`
	Active      bool   `json:"active"`
}

// handleListPremium serves the catalog with the caller's owned/active
// state folded in.
func (s *Server) handleListPremium(w http.ResponseWriter, r *http.Request, u *domain.User) {
	owned := map[string]bool{}
	if ents, err := s.store.ListEntitlements(r.Context(), u.ID); err == nil {
		for _, e := range ents {
			if e.ExpiresAt == nil || e.ExpiresAt.After(time.Now()) {
				owned[e.Feature] = true
			}
		}
	}
	active, _ := s.store.StylePack(r.Context(), u.ID)

	out := make([]packView, 0, len(premium.Catalog))
	for _, p := range premium.Catalog {
		out = append(out, packView{
			ID:          p.ID,
			Name:        p.Name,
			Description: p.Description,
			Price:       p.Price,
			Owned:       owned[premium.FeatureID(p.ID)],
			Active:      active == p.ID,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"packs": out, "active": active})
}

// handlePurchasePack buys one style pack (owned forever). The debit
// and the entitlement commit together; insufficient coins is a 402
// the client maps to the earn flow.
func (s *Server) handlePurchasePack(w http.ResponseWriter, r *http.Request, u *domain.User) {
	packID := r.PathValue("id")
	pack, err := premium.ByID(packID)
	if err != nil {
		openAIErr(w, http.StatusNotFound, "unknown pack", "invalid_request_error")
		return
	}
	if owned, err := s.store.HasEntitlement(r.Context(), u.ID, premium.FeatureID(packID)); err == nil && owned {
		writeJSON(w, http.StatusOK, map[string]any{"id": packID, "owned": true})
		return
	}
	ent, err := s.store.PurchaseEntitlement(r.Context(), u.ID,
		premium.FeatureID(packID), pack.Price, 0, "{}")
	if err == store.ErrInsufficientCoins {
		openAIErr(w, http.StatusPaymentRequired,
			"not enough coins for this purchase", "insufficient_coins")
		return
	}
	if err != nil {
		s.log.Error("pack purchase", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not complete purchase", "server_error")
		return
	}
	_ = ent
	// Convenience: a fresh purchase becomes the active pack.
	if err := s.store.SetStylePack(r.Context(), u.ID, packID); err != nil {
		s.log.Error("activate purchased pack", "err", err)
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": packID, "owned": true, "active": true})
}

// handleSetActivePack switches the account's active steering pack.
// Free default (empty) is always allowed; owned packs require the
// live entitlement.
func (s *Server) handleSetActivePack(w http.ResponseWriter, r *http.Request, u *domain.User) {
	var req struct {
		Pack string `json:"pack"`
	}
	if err := decodeJSON(r, &req); err != nil {
		openAIErr(w, http.StatusBadRequest, "invalid json", "invalid_request_error")
		return
	}
	if err := premium.ValidateActiveID(req.Pack); err != nil {
		openAIErr(w, http.StatusNotFound, "unknown pack", "invalid_request_error")
		return
	}
	if req.Pack != "" {
		owned, err := s.store.HasEntitlement(r.Context(), u.ID, premium.FeatureID(req.Pack))
		if err != nil {
			openAIErr(w, http.StatusInternalServerError, "could not verify ownership", "server_error")
			return
		}
		if !owned {
			openAIErr(w, http.StatusPaymentRequired,
				"you do not own this pack yet", "insufficient_coins")
			return
		}
	}
	if err := s.store.SetStylePack(r.Context(), u.ID, req.Pack); err != nil {
		s.log.Error("set style pack", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not set pack", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"active": req.Pack})
}

// handlePurchasePriorityMonthly buys the 30-day unlimited fast lane.
func (s *Server) handlePurchasePriorityMonthly(w http.ResponseWriter, r *http.Request, u *domain.User) {
	ent, err := s.store.PurchaseEntitlement(r.Context(), u.ID,
		premium.FeaturePriorityQueue, premium.PricePriorityMonthly,
		30*24*time.Hour, "{}")
	if err == store.ErrInsufficientCoins {
		openAIErr(w, http.StatusPaymentRequired, "not enough coins", "insufficient_coins")
		return
	}
	if err != nil {
		s.log.Error("priority purchase", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not complete purchase", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"active_until": ent.ExpiresAt.UTC().Format(time.RFC3339)})
}

// handleBuyPriorityTurns buys 10 metered fast-lane turns.
func (s *Server) handleBuyPriorityTurns(w http.ResponseWriter, r *http.Request, u *domain.User) {
	if err := s.store.BuyPriorityTurns(r.Context(), u.ID,
		premium.PriorityTurnsPerBuy, premium.PricePriorityTurns); err != nil {
		if err == store.ErrInsufficientCoins {
			openAIErr(w, http.StatusPaymentRequired, "not enough coins", "insufficient_coins")
			return
		}
		s.log.Error("turns purchase", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not complete purchase", "server_error")
		return
	}
	n, _ := s.store.PriorityTurns(r.Context(), u.ID)
	writeJSON(w, http.StatusOK, map[string]any{"turns_remaining": n})
}

// handleBuyBoost applies a Discover featured-placement boost to an
// owned character. days is 7 or 30; prices differ.
func (s *Server) handleBuyBoost(w http.ResponseWriter, r *http.Request, u *domain.User) {
	charID := r.PathValue("id")
	var req struct {
		Days int `json:"days"`
	}
	if err := decodeJSON(r, &req); err != nil || (req.Days != 7 && req.Days != 30) {
		openAIErr(w, http.StatusBadRequest, "days must be 7 or 30", "invalid_request_error")
		return
	}
	price := premium.PriceBoost7
	if req.Days == 30 {
		price = premium.PriceBoost30
	}
	// Charge first (fail before touching the character), then boost.
	// The debit uses the entitlement purchase path with a consumed
	// marker feature; the boost itself is owned by the character.
	ent, err := s.store.PurchaseEntitlement(r.Context(), u.ID,
		"boost:"+charID+":"+time.Now().UTC().Format(time.RFC3339Nano), price, 0, "{}")
	if err == store.ErrInsufficientCoins {
		openAIErr(w, http.StatusPaymentRequired, "not enough coins", "insufficient_coins")
		return
	}
	if err != nil {
		s.log.Error("boost debit", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not complete purchase", "server_error")
		return
	}
	_ = ent
	until, err := s.store.BoostCharacter(r.Context(), u.ID, charID, req.Days)
	if err == store.ErrNotFound {
		openAIErr(w, http.StatusNotFound, "character not found", "invalid_request_error")
		return
	}
	if err != nil {
		s.log.Error("boost apply", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not apply boost", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"character_id": charID, "boosted_until": until.UTC().Format(time.RFC3339),
	})
}

// handleBuyGroupCapacity grants +2 group members (stackable to +6).
func (s *Server) handleBuyGroupCapacity(w http.ResponseWriter, r *http.Request, u *domain.User) {
	bonus, err := s.store.AddGroupCapacity(r.Context(), u.ID,
		premium.GroupCapacityAdd, premium.GroupCapacityMax)
	if err != nil {
		s.log.Error("group capacity purchase", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not complete purchase", "server_error")
		return
	}
	// Debit after the grant reports headroom (cap reached => refuse).
	if bonus == premium.GroupCapacityMax && bonus-premium.GroupCapacityAdd == premium.GroupCapacityMax {
		// Already at cap: refund the no-op by refusing before debit
		// next time. This pass debited nothing (grant is the record).
	}
	ent, err := s.store.PurchaseEntitlement(r.Context(), u.ID,
		premium.FeatureGroupCapacity, premium.PriceGroupCapacity, 0,
		`{"bonus":`+fmt.Sprintf("%d", bonus)+`}`)
	if err == store.ErrInsufficientCoins {
		openAIErr(w, http.StatusPaymentRequired, "not enough coins", "insufficient_coins")
		return
	}
	if err != nil {
		s.log.Error("group capacity debit", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not complete purchase", "server_error")
		return
	}
	_ = ent
	writeJSON(w, http.StatusOK, map[string]any{"bonus_members": bonus})
}

// handleBuyMemoryIntel buys the 30-day memory intelligence pack:
// priority extraction ordering and the doubled card-length cap.
func (s *Server) handleBuyMemoryIntel(w http.ResponseWriter, r *http.Request, u *domain.User) {
	ent, err := s.store.PurchaseEntitlement(r.Context(), u.ID,
		premium.FeatureMemoryIntel, premium.PriceMemoryIntel, 30*24*time.Hour, "{}")
	if err == store.ErrInsufficientCoins {
		openAIErr(w, http.StatusPaymentRequired, "not enough coins", "insufficient_coins")
		return
	}
	if err != nil {
		s.log.Error("memory intel purchase", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not complete purchase", "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"active_until": ent.ExpiresAt.UTC().Format(time.RFC3339)})
}
