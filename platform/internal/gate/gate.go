// Package gate implements the Usage Gate from the dev plan (WS4 §2).
//
// Order of evaluation per turn:
//  1. paid tiers (Power/BYOK, Temporal) bypass spend but still log usage
//  2. session budget (granted by ad checkpoints) is spent first
//  3. daily soft cap: free turns allowed up to the cap
//  4. beyond cap: heavy models cost coins; a short turn may cost nothing
//  5. quiet hours lift caps for preemptible traffic (WS9 analogue)
package gate

import (
	"context"
	"errors"
	"strings"

	"github.com/mst/charplatform/internal/adapters"
	"github.com/mst/charplatform/internal/config"
	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/store"
)

// Gate evaluates and charges a turn.
type Gate struct {
	cfg   *config.Config
	store *store.Store
	geo   adapters.GeoPort
	// quietHours reports whether the load-based quiet window is active.
	quietHours func() bool
}

func New(cfg *config.Config, st *store.Store, geo adapters.GeoPort, quiet func() bool) *Gate {
	if quiet == nil {
		quiet = func() bool { return false }
	}
	return &Gate{cfg: cfg, store: st, geo: geo, quietHours: quiet}
}

// GeoTier resolves the ad-value tier for a user under the same precedence rules
// turn billing uses: the store country wins, the peer address is the fallback.
//
// This exists because the coin paths used to resolve the tier independently of
// the gate, so a turn and the ad that paid for it could disagree about which
// market the user was in -- two halves of one economy reading two different
// sources. Callers that only have a store country (no request in hand) pass "".
func (g *Gate) GeoTier(ctx context.Context, u *domain.User, ipHint string) adapters.GeoTier {
	country := strings.TrimSpace(u.StoreCountry)
	if country == "" && ipHint != "" {
		if t, err := g.geo.Tier(ctx, ipHint); err == nil && t.Country != "" {
			country = t.Country
		}
	}
	t, err := g.geo.Tier(ctx, country)
	if err != nil {
		return adapters.GeoTier{Tier: "B", Country: country, Multiplier: 1.0}
	}
	if t.Multiplier <= 0 {
		t.Multiplier = 1.0
	}
	return t
}

// Evaluate decides whether a turn may proceed and what it costs.
//
// heavy is decided by IsHeavyModel, which only the caller can answer reliably
// once the model name has been validated against the backend's own list; ipHint
// is the peer address, used for geo tiering so the payout multiplier is not
// whatever the client claimed at registration.
func (g *Gate) Evaluate(ctx context.Context, u *domain.User, model, ipHint string, groupChat bool) (*domain.GateDecision, error) {
	day := store.Today()
	quiet := g.quietHours()
	heavy := g.cfg.IsHeavyModel(model)

	cost := int64(0)
	switch {
	case groupChat:
		cost = g.cfg.GroupTurnCost
	case heavy:
		cost = g.cfg.HeavyTurnCost
	}

	dec := &domain.GateDecision{Allowed: true, CostCoins: cost, QuietHours: quiet}

	// Paid tiers are unlimited (their own key or subscription); still counted.
	if u.Tier == domain.TierPower || u.Tier == domain.TierTemporal {
		if _, err := g.store.IncrementTurn(ctx, u.ID, day, heavy); err != nil {
			return nil, err
		}
		if cost > 0 {
			// Subscription tiers do not spend coins.
			dec.CostCoins = 0
		}
		return dec, nil
	}

	usage, err := g.store.UsageForDay(ctx, u.ID, day)
	if err != nil {
		return nil, err
	}

	// Quiet hours lift the daily cap and checkpoints (WS9).
	cap := g.cfg.DailyTurnCap
	if quiet {
		cap = cap * 4
	}

	withinDaily := usage.TurnsUsed < cap

	// Spend the ad-granted budget first, and trust only the write's result.
	// The read above is only a hint: concurrent turns can all see a positive
	// budget, so deciding from the read would hand out free turns beyond the
	// grant. The conditional UPDATE is the real test.
	spentBudget := false
	if usage.SessionBudget > 0 {
		spentBudget, err = g.store.SpendSessionBudget(ctx, u.ID, day)
		if err != nil {
			return nil, err
		}
	}

	// Free allowance or an ad-granted session budget.
	if withinDaily || spentBudget {
		if cost > 0 {
			multiplier, err := g.multiplierFor(ctx, u, ipHint)
			if err != nil {
				return nil, err
			}
			if _, err := g.store.DebitCoins(ctx, u.ID, cost, reasonFor(groupChat, heavy), "usage",
				u.GeoTier, multiplier, nil); err != nil {
				if errors.Is(err, store.ErrInsufficientCoins) {
					// A denied turn must not consume the budget it did not use.
					if spentBudget {
						if _, rerr := g.store.GrantSessionBudget(ctx, u.ID, day, 1, false); rerr != nil {
							return nil, rerr
						}
					}
					dec.Allowed = false
					dec.Reason = "insufficient_coins"
					dec.NeedsAd = true
					return dec, nil
				}
				return nil, err
			}
		}
		if _, err := g.store.IncrementTurn(ctx, u.ID, day, heavy); err != nil {
			return nil, err
		}
		// Ad checkpoint cadence (WS4 §2).
		if !quiet && g.cfg.CheckpointEvery > 0 &&
			(usage.TurnsUsed+1)%g.cfg.CheckpointEvery == 0 {
			dec.NeedsAd = true
		}
		return dec, nil
	}

	// Beyond the cap: only coin spend (or quiet hours) lets you continue.
	if quiet {
		if _, err := g.store.IncrementTurn(ctx, u.ID, day, heavy); err != nil {
			return nil, err
		}
		return dec, nil
	}

	beyondCost := g.cfg.CoinPerAdBase / 2 // tunable per plan §3.2
	if beyondCost < 1 {
		beyondCost = 1
	}
	if cost > beyondCost {
		beyondCost = cost
	}
	if _, err := g.store.DebitCoins(ctx, u.ID, beyondCost, domain.LedgerBeyondCap,
		"usage", u.GeoTier, 1.0, nil); err != nil {
		if errors.Is(err, store.ErrInsufficientCoins) {
			dec.Allowed = false
			dec.Reason = "cap_reached"
			dec.NeedsAd = true
			return dec, nil
		}
		return nil, err
	}
	dec.CostCoins = beyondCost
	if _, err := g.store.IncrementTurn(ctx, u.ID, day, heavy); err != nil {
		return nil, err
	}
	return dec, nil
}

// GrantFromAd tops up session budget after a verified rewarded view.
func (g *Gate) GrantFromAd(ctx context.Context, u *domain.User, turns int) (*domain.DailyUsage, error) {
	return g.store.GrantSessionBudget(ctx, u.ID, store.Today(), turns, true)
}

// Snapshot renders the client-facing usage view.
func (g *Gate) Snapshot(ctx context.Context, u *domain.User) (*domain.UsageSnapshot, error) {
	usage, err := g.store.UsageForDay(ctx, u.ID, store.Today())
	if err != nil {
		return nil, err
	}
	quiet := g.quietHours()
	cap := g.cfg.DailyTurnCap
	if quiet {
		cap = cap * 4
	}
	return &domain.UsageSnapshot{
		Day:             usage.Day,
		TurnsUsed:       usage.TurnsUsed,
		DailyCap:        cap,
		HeavyTurnsUsed:  usage.HeavyTurnsUsed,
		SessionBudget:   usage.SessionBudget,
		CheckpointsSeen: usage.CheckpointsSeen,
		Coins:           u.Coins,
		GeoTier:         u.GeoTier,
		QuietHours:      quiet,
		Tier:            u.Tier,
	}, nil
}

// HeavyModelCost reports the coin price of a specific model, for the UI.
func (g *Gate) HeavyModelCost(model string) int64 {
	if g.cfg.IsHeavyModel(model) {
		return g.cfg.HeavyTurnCost
	}
	return 0
}

// TurnCost reports what one turn on a model costs, ignoring the tier discount a
// particular user may have.
//
// It exists so the model picker can label a choice honestly. Reading the cost off
// the model name in the client would duplicate the tier rules, and they are
// exactly the rules that decide whether someone is charged for the model they
// picked.
func (g *Gate) TurnCost(model string) int64 {
	return g.HeavyModelCost(model)
}

func (g *Gate) multiplierFor(ctx context.Context, u *domain.User, ipHint string) (float64, error) {
	// The store country wins when we have one. The plan (§3.3) asks for the tier
	// to be *pinned* to the store country specifically to blunt VPN arbitrage,
	// and the previous order did the opposite: it let the observed peer address
	// override the store country, so connecting through a VPN could only ever
	// move someone up a tier, never down. A user could self-report "US" for the
	// multiplier, then roam to claim a better IP-derived one as well.
	//
	// IP is still useful as the fallback for accounts registered without a store
	// country, where it is the only signal available.
	country := strings.TrimSpace(u.StoreCountry)
	if country == "" && ipHint != "" {
		if t, err := g.geo.Tier(ctx, ipHint); err == nil && t.Country != "" {
			country = t.Country
		}
	}
	if country == "" {
		// Nothing to go on. Fail open on the neutral multiplier rather than
		// blocking a turn on a lookup that cannot succeed.
		return 1.0, nil
	}
	t, err := g.geo.Tier(ctx, country)
	if err != nil {
		return 1.0, nil // never block a turn on a geo lookup failure
	}
	if t.Multiplier <= 0 {
		return 1.0, nil
	}
	return t.Multiplier, nil
}

func reasonFor(group, heavy bool) string {
	switch {
	case group:
		return domain.LedgerGroupTurn
	case heavy:
		return domain.LedgerHeavyTurn
	default:
		// Unreachable: Evaluate only charges when group or heavy is set. Kept
		// as a real constant rather than an inline literal, so the ledger
		// reason stays inside the domain vocabulary.
		return domain.LedgerTurn
	}
}

// Busy reports the inverse of the quiet window: the load detector's
// busy state, which is when the priority turnstile matters.
func (g *Gate) Busy() bool { return !g.quietHours() }
