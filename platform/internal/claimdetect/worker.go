package claimdetect

import (
	"context"
	"log/slog"
	"time"

	"github.com/mst/charplatform/internal/flags"
	"github.com/mst/charplatform/internal/store"
)

// Interval is how often the macro scorer sweeps claim telemetry. Hourly,
// like the enforcement passes: waves fire on their own schedule, and more
// frequent scoring only means faster pickup. Fail-open throughout:
// detection must never take down serving.
const Interval = time.Hour

// MacroWindow is the long horizon the scorer reasons over. Rate limits
// own the 24-hour game; this owns the 90-day one.
const MacroWindow = 90 * 24 * time.Hour

// Run drives the scoring loop until ctx is cancelled: sweep expired
// telemetry, score every recent claimant's cadence, and flag rigid or
// burn-heavy accounts into the enforcement pipeline (Layer 1 flags; the
// wave scorer, not this loop, decides what they mean).
func Run(ctx context.Context, st *store.Store, log *slog.Logger) {
	run := func() {
		if n, err := st.SweepClaimTelemetry(ctx, store.ClaimTelemetryTTL); err != nil {
			log.Warn("claimdetect: sweep failed", "error", err)
		} else if n > 0 {
			log.Info("claimdetect: swept telemetry", "rows", n)
		}
		since := time.Now().UTC().Add(-MacroWindow)
		users, err := st.ClaimUsersSince(ctx, since)
		if err != nil {
			log.Warn("claimdetect: claimant listing failed", "error", err)
			return
		}
		em := &flags.EconomicEmitter{Base: flags.New(st)}
		flagged := 0
		for _, uid := range users {
			times, err := st.ClaimTimes(ctx, uid, since)
			if err != nil {
				continue
			}
			if RigidCadence(times) {
				if err := em.FlagEconomic(ctx, uid, "claim_cadence_outlier", map[string]any{
					"claims":            len(times),
					"interval_stddev_s": IntervalStdDev(times).Seconds(),
					"hour_entropy":      HourEntropy(times),
					"window":            "90d",
				}); err == nil {
					flagged++
				}
				continue
			}
			counts, err := st.ClaimOutcomeCounts(ctx, uid, since)
			if err != nil {
				continue
			}
			if counts[store.ClaimBurned] >= 5 && counts[store.ClaimBurned] > counts[store.ClaimCompleted] {
				if err := em.FlagEconomic(ctx, uid, "burn_rate_outlier", map[string]any{
					"burned":    counts[store.ClaimBurned],
					"completed": counts[store.ClaimCompleted],
					"rejected":  counts[store.ClaimRejected],
					"window":    "90d",
				}); err == nil {
					flagged++
				}
			}
		}
		log.Info("claimdetect: window processed", "claimants", len(users), "flagged", flagged)
	}

	run()
	t := time.NewTicker(Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			run()
		}
	}
}
