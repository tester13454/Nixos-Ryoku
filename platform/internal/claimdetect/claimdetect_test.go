package claimdetect

import (
	"testing"
	"time"
)

func dailyAt(hour int, days int, base time.Time) []time.Time {
	out := make([]time.Time, 0, days)
	for i := 0; i < days; i++ {
		out = append(out, time.Date(base.Year(), base.Month(), base.Day()+i, hour, 0, 0, 0, time.UTC))
	}
	return out
}

func TestRigidCronDetected(t *testing.T) {
	// 8am every day for 90 days: the exact farming shape from the spec.
	times := dailyAt(8, 90, time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC))
	if !RigidCadence(times) {
		t.Fatalf("90-day 8am cron not flagged: stddev=%v entropy=%.2f",
			IntervalStdDev(times), HourEntropy(times))
	}
}

func TestHumanRoutinePasses(t *testing.T) {
	// Same hour-ish but drifting intervals and scattered hours: a commuter.
	base := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	times := []time.Time{
		base.Add(7*time.Hour + 12*time.Minute),
		base.AddDate(0, 0, 1).Add(8*time.Hour + 47*time.Minute),
		base.AddDate(0, 0, 2).Add(18*time.Hour + 5*time.Minute),
		base.AddDate(0, 0, 4).Add(7*time.Hour + 33*time.Minute),
		base.AddDate(0, 0, 5).Add(12*time.Hour + 58*time.Minute),
		base.AddDate(0, 0, 7).Add(9*time.Hour + 21*time.Minute),
		base.AddDate(0, 0, 9).Add(20*time.Hour + 44*time.Minute),
	}
	if RigidCadence(times) {
		t.Fatalf("drifting human routine flagged: stddev=%v entropy=%.2f",
			IntervalStdDev(times), HourEntropy(times))
	}
}

func TestTooFewClaimsPasses(t *testing.T) {
	times := dailyAt(8, 3, time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC))
	if RigidCadence(times) {
		t.Fatal("3-claim new account flagged as a pattern")
	}
}
