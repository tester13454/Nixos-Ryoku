// Package claimdetect scores earn-claim cadence for macro-pattern farming.
//
// A script that claims 5 coins at 8am every day for 90 days looks normal
// in any 24-hour window and passes every rate limit -- the rigidity only
// shows across horizons. These functions are pure (no DB, no clock) so the
// thresholds are unit-testable; the store supplies timestamps and the
// worker in this package turns scores into flags.
package claimdetect

import (
	"math"
	"sort"
	"time"
)

const (
	// MinClaims is the smallest sample a rigidity verdict needs. Fewer
	// than five successes is a new account, not a pattern.
	MinClaims = 5
	// MaxIntervalStdDev bounds how clockwork consecutive claims may be.
	// A daily cron lands within minutes; human routines drift by hours.
	MaxIntervalStdDev = 2 * time.Hour
	// MaxHourEntropy bounds timestamp spread across the 24-hour dial, in
	// bits (uniform over 24 buckets is ~4.58). Always-8am scores near 0.
	MaxHourEntropy = 2.5
)

// IntervalStdDev returns the standard deviation of gaps between
// consecutive claims. Scripted cadences collapse toward zero.
func IntervalStdDev(times []time.Time) time.Duration {
	if len(times) < 2 {
		return 0
	}
	ts := append([]time.Time(nil), times...)
	sort.Slice(ts, func(i, j int) bool { return ts[i].Before(ts[j]) })
	var sum float64
	gaps := make([]float64, 0, len(ts)-1)
	for i := 1; i < len(ts); i++ {
		g := ts[i].Sub(ts[i-1]).Seconds()
		gaps = append(gaps, g)
		sum += g
	}
	mean := sum / float64(len(gaps))
	var v float64
	for _, g := range gaps {
		d := g - mean
		v += d * d
	}
	return time.Duration(math.Sqrt(v/float64(len(gaps))) * float64(time.Second))
}

// HourEntropy returns the Shannon entropy of claim hours-of-day over 24
// buckets. Cron-like execution clusters into one bucket; human claiming
// spreads across the dial.
func HourEntropy(times []time.Time) float64 {
	if len(times) == 0 {
		return 0
	}
	var buckets [24]int
	for _, t := range times {
		buckets[t.UTC().Hour()]++
	}
	var h float64
	n := float64(len(times))
	for _, c := range buckets {
		if c == 0 {
			continue
		}
		p := float64(c) / n
		h -= p * math.Log2(p)
	}
	return h
}

// RigidCadence reports whether claim timestamps look scripted: enough
// samples, clockwork intervals, and a narrow hour-of-day band. All three
// must hold -- any two alone describe legitimate routines (a commuter who
// claims on the train every weekday has low entropy but drifting
// intervals; a night-shift worker has regular intervals across varied
// hours).
func RigidCadence(times []time.Time) bool {
	if len(times) < MinClaims {
		return false
	}
	return IntervalStdDev(times) <= MaxIntervalStdDev && HourEntropy(times) <= MaxHourEntropy
}
