// Package enforcement is Layers 2+3 of enforcement v2: scoring flags
// into cases, growing rosters through device linkage, and executing
// delayed wave bans.
//
// Modes: observe records everything (cases, waves, would-be bans in
// enforcement_log) but suspends nobody; enforce executes. The mode is
// config, not code, so flipping is a one-line change after a cycle of
// observed data — the pipeline is identical otherwise.
package enforcement

import (
	"context"
	"log/slog"
	"sort"
	"time"

	"github.com/mst/charplatform/internal/flags"
)

// Tunables. Config over constants where operators may want to turn a
// knob; constants where a value is a safety invariant.
const (
	// CaseFloor is the score a case needs to schedule a wave.
	CaseFloor = 60
	// MinFamilies is the distinct-family floor. No single signal family
	// can suspend: hard structural rule, not a weight.
	MinFamilies = 2
	// FamilyCap bounds one family's contribution to a score, so a noisy
	// emitter cannot carry a case alone.
	FamilyCap = 40
	// WaveDelay is how long a wave gathers before it fires.
	WaveDelay = 4 * 24 * time.Hour
	// FlagWindow is how far back scoring looks.
	FlagWindow = 14 * 24 * time.Hour
	// MaxPerRun bounds a single executor pass (defensive: a runaway
	// scorer should not suspend ten thousand accounts in one go).
	MaxPerRun = 500
	// LinkageWeight is the device-family weight recorded when an account
	// joins a case through hash linkage. It matches hash_banned on
	// purpose: the scorer must not distinguish "linked to a banned hash"
	// from "observed on a banned hash" by weight. Pinned by test: a
	// single linkage flag still cannot pass the floor, so linkage alone
	// never bans -- the fire-time re-check enforces it.
	LinkageWeight = 40
	// PersistentSpareStreak is how many consecutive spares with
	// still-active linkage escalate to a corroborating flag. The
	// escalation still needs a second family to schedule anything: it
	// raises attention, never bans.
	PersistentSpareStreak = 3
	// PersistentLinkageWeight is that escalation's weight.
	PersistentLinkageWeight = 20
	// TightenedFloor and TightenedFamilies are the bar for
	// linkage-originated cases: device points that came only from
	// coarse-hash association (campus collisions certain) need more
	// corroboration than device points observed on a banned hash. A
	// linkage case passes at 70+/2-family or 60+/3-family breadth.
	// Farm alts with real earn trails clear it; linked commuters with
	// earn-only corroboration do not. Pinned by the synthetic suite.
	TightenedFloor    = 70
	TightenedFamilies = 3
)

// Mode is the enforcement posture.
type Mode string

const (
	ModeObserve Mode = "observe"
	ModeEnforce Mode = "enforce"
)

// Deps is what the engine needs. Declared narrow; store satisfies it.
type Deps struct {
	Flags  flags.Store
	Store  CaseStore
	Device DeviceSource
	Ban    BanFunc
	Log    *slog.Logger
	Mode   Mode
	// Switches optionally overrides Mode at fire time (portal
	// kill-switch). Nil means config rules; see Switchboard.
	Switches *Switchboard
	Now    func() time.Time
	// WaveDelay is how long a wave gathers before it fires. Zero means
	// the WaveDelay default: operators tune cadence here, never the
	// safety invariants (CaseFloor, MinFamilies), which stay constants
	// because no deployment should be able to single-signal ban.
	WaveDelay time.Duration
	// WaveExecuted fires after a wave completes, for notify-only hooks
	// (event bus, metrics). Nil means nobody listens: the database
	// receipts are the record either way.
	WaveExecuted func(ctx context.Context, waveID string, banned int)
}

// CaseStore is the case/wave persistence surface.
type CaseStore interface {
	FlagsSince(ctx context.Context, since time.Time) ([]flags.Flag, error)
	OpenCase(ctx context.Context, userID string, score int, families []string) (string, error)
	AddCaseMember(ctx context.Context, caseID, userID string, score int, families []string) error
	CaseMembers(ctx context.Context, caseID string) ([]string, error)
	SuspendedAccounts(ctx context.Context, userIDs []string) (map[string]bool, error)
	BumpSpared(ctx context.Context, caseID, userID string) (int, error)
	BumpSparedStreak(ctx context.Context, userID string) (int, error)
	ResetSparedStreak(ctx context.Context, userID string) error
	UpdateCaseStatus(ctx context.Context, caseID, status string) error
	OpenCases(ctx context.Context) ([]string, error)
	OpenWave(ctx context.Context, firesAt time.Time) (string, error)
	OpenWaveID(ctx context.Context) (string, bool, error)
	AttachCaseToWave(ctx context.Context, caseID string) error
	DueWave(ctx context.Context, now time.Time) (string, []string, error)
	CompleteWave(ctx context.Context, waveID string, banned int, processed []string) error
	LogEnforcement(ctx context.Context, waveID, userID *string, action string, reasons map[string]any) error
}

// DeviceSource resolves the opaque accounts sharing a device/IP hash.
type DeviceSource interface {
	// DeviceHashesForUser lists the opaque hashes seen for an account.
	DeviceHashesForUser(ctx context.Context, userID string) ([]string, error)
	// LinkedAccounts lists accounts observed on any of the hashes.
	LinkedAccounts(ctx context.Context, hashes []string) ([]string, error)
}

// BanFunc suspends one account. It is the first-party suspendAccount
// (sessions revoked, devices and IP hashes blacklisted). caseID carries
// the roster the member fired from so the auto-filed appeal links back
// to it; empty when the ban originates outside a wave.
type BanFunc func(ctx context.Context, userID, ipHash, reason, caseID string) error

// Score is the weighted aggregate for one account over the window.
type Score struct {
	UserID       string
	Total        int
	FamilyTotals map[string]int // family -> capped sum
}

// Families returns the distinct families contributing to the score.
func (s Score) Families() []string {
	out := make([]string, 0, len(s.FamilyTotals))
	for f := range s.FamilyTotals {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

// ScoreAccount applies the per-family cap and sums. Deterministic and
// pure: the whole pipeline is testable without a database.
func ScoreAccount(fs []flags.Flag) Score {
	s := Score{FamilyTotals: map[string]int{}}
	for _, f := range fs {
		if f.Weight <= 0 { // malformed flags never contribute
			continue
		}
		s.UserID = f.UserID
		capped := f.Weight
		if s.FamilyTotals[f.Family]+capped > FamilyCap {
			capped = FamilyCap - s.FamilyTotals[f.Family]
		}
		if capped > 0 {
			s.FamilyTotals[f.Family] += capped
			s.Total += capped
		}
	}
	return s
}

// MeetsFloor reports whether a score can schedule a wave: the numeric
// floor AND the distinct-family rule.
func (s Score) MeetsFloor() bool {
	return s.Total >= CaseFloor && len(s.FamilyTotals) >= MinFamilies
}

// MeetsTightenedFloor is the bar for linkage-originated cases: 70+
// across at least two families, or 60+ across at least three (breadth
// over depth -- a third corroborating family counts as much as twenty
// more points from the same two).
func (s Score) MeetsTightenedFloor() bool {
	fams := len(s.FamilyTotals)
	return (s.Total >= TightenedFloor && fams >= MinFamilies) ||
		(fams >= TightenedFamilies && s.Total >= CaseFloor)
}

// DeviceProvenance reports whether any contributing device points exist
// and whether they came only from linkage association. Ban-observation
// kinds (hash_banned and anything else) count as observed: only the
// sweep's own linkage kinds trigger the tightened bar.
func DeviceProvenance(fs []flags.Flag) (hasDevice, linkageOnly bool) {
	linkageOnly = true
	for _, f := range fs {
		if f.Family != flags.FamilyDevice || f.Weight <= 0 {
			continue
		}
		hasDevice = true
		if f.Kind != "linkage_sweep" && f.Kind != "persistent_linkage" {
			return true, false
		}
	}
	return hasDevice, hasDevice && linkageOnly
}

// PassesFloor applies the provenance-aware bar used identically at
// score time and fire time: linkage-originated device points need the
// tightened floor, everything else the standard one.
func PassesFloor(fs []flags.Flag, score Score) bool {
	if hasDevice, linkageOnly := DeviceProvenance(fs); hasDevice && linkageOnly {
		return score.MeetsTightenedFloor()
	}
	return score.MeetsFloor()
}
