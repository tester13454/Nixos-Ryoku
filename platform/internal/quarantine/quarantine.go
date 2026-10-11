// Package quarantine inspects logins from unseen devices on distinct
// subnets: the async half of the secondary-device access gate.
//
// The ingress gate (internal/ingress, evaluated at login) decides which
// door an attempt takes; this package inspects what came through the
// quarantine door. A background worker sweeps pending rows, runs the
// three inspection tiers, and resolves each row exactly once: release
// registers the device, hold flags the account into the wave pipeline.
// Like every other worker, it is fail-open: detection must never take
// down serving.
package quarantine

import (
	"context"
	"log/slog"
	"time"

	"github.com/mst/charplatform/internal/bus"
	"github.com/mst/charplatform/internal/devices"
	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/flags"
	"github.com/mst/charplatform/internal/geoasn"
	"github.com/mst/charplatform/internal/ingress"
	"github.com/mst/charplatform/internal/store"
)

// Inspection tunables. Counts, not knobs: repetition is what separates a
// script from a user error, and each threshold below needs it.
const (
	// Interval is how often the worker sweeps. Hourly matches the other
	// detection passes; the 24-hour quarantine SLA is generous against it.
	Interval = time.Hour
	// PassLimit bounds one worker pass.
	PassLimit = 100
	// GraphBadFloor is how many already-flagged-or-suspended accounts
	// must share the incoming device hash to call it a sale or handoff.
	// Pure crowding never fails: a campus hash links hundreds of clean
	// accounts, and failing on count alone would ban libraries.
	GraphBadFloor = 2
	// SubnetVelocityFloor is how many distinct accounts may be
	// quarantined from one subnet hash in a week before the egress
	// itself is the signal (proxy-farm funnel).
	SubnetVelocityFloor = 5
	// SubnetVelocityHard fails unconditionally: at this density no
	// corroboration is needed to know the egress is farmed.
	SubnetVelocityHard = 8
	// BurnFloor is how many burned claim sessions corroborate a device
	// delta into a failure.
	BurnFloor = 3
	// HoldWeight is the Layer 1 flag weight for a failed inspection.
	// At 25 it needs a second family to schedule a wave, like every
	// attestation-band signal: MinFamilies does the rest.
	HoldWeight = 25
	// lookbacks.
	graphLookback   = 30 * 24 * time.Hour
	velocityWindow  = 7 * 24 * time.Hour
	claimLookback   = 30 * 24 * time.Hour
	subnetSeenSince = 90 * 24 * time.Hour
)

// Store is the persistence surface the worker needs. Satisfied by
// internal/store; tests substitute a fake.
type Store interface {
	DueQuarantines(ctx context.Context, limit int) ([]store.QuarantineRow, error)
	ResolveQuarantine(ctx context.Context, id int64, status string, inspector map[string]any) error
	SubnetAccountVelocity(ctx context.Context, subnetHash string, since time.Time) (int, error)
	SeenJA4(ctx context.Context, userID, ja4 string, excludeID int64, since time.Time) (bool, error)
	LatestReleasedGeo(ctx context.Context, userID string) (store.ReleasedGeo, bool, error)
	ClaimReasonCount(ctx context.Context, userID string, since time.Time, prefix string) (int, error)
	RecordFlag(ctx context.Context, f flags.Flag) error
	UserByID(ctx context.Context, id string) (*domain.User, error)
	FlaggedOrSuspendedCount(ctx context.Context, userIDs []string, since time.Time) (int, error)
}

// Devices is the linkage surface. Satisfied by internal/devices; nil
// means the graph tier abstains rather than failing the inspection.
type Devices interface {
	DeviceHashesForUser(ctx context.Context, userID string) ([]string, error)
	LinkedAccounts(ctx context.Context, hashes []string) ([]string, error)
	FingerprintsForUser(ctx context.Context, userID string) ([]devices.Fingerprint, error)
	RecordFingerprint(ctx context.Context, userID, stableHash string, full map[string]any) error
}

// Signals is one inspection's evidence, assembled by inspect().
type Signals struct {
	GraphTotal     int
	GraphBad       int
	SubnetVelocity int
	Burns          int
	Premature      int
	FastLandings   int
	DeviceDelta    bool
	// JA4Novel reports a TLS stack the account never presented before.
	// Automation reuses one stack everywhere; humans accumulate several
	// over years, so novelty alone is never a failure -- only company.
	JA4Novel bool
	// GeoImpossible reports two located logins no one traveler could
	// share. Strong corroboration, still not a solo verdict: the rule
	// below pairs it with a second signal.
	GeoImpossible bool
	// GeoDatacenter reports the incoming ASN is flagged hosting/VPN in
	// the range table. Evidence only: plenty of legitimate users sit
	// behind cloud egress.
	GeoDatacenter bool
	RiskScore     int
	DeviceCount   int
	GraphSkipped  bool
}

// FailReasons applies the verdict rules. FAIL when the graph ties the
// device to already-bad accounts, when a device delta rides with funnel
// or burn corroboration, or when the egress density alone convicts the
// subnet. Everything else passes. All rules need repetition or
// corroboration: no single weak signal holds an account.
func FailReasons(s Signals) []string {
	var out []string
	if s.GraphBad >= GraphBadFloor {
		out = append(out, "graph_bad_accounts")
	}
	if (s.DeviceDelta || s.JA4Novel) && (s.SubnetVelocity >= SubnetVelocityFloor || s.Burns >= BurnFloor) {
		out = append(out, "device_delta_corroborated")
	}
	if s.GeoImpossible && (s.DeviceDelta || s.JA4Novel || s.SubnetVelocity >= 3) {
		out = append(out, "geo_impossible_travel")
	}
	if s.SubnetVelocity >= SubnetVelocityHard {
		out = append(out, "subnet_funnel")
	}
	return out
}

// softwareRenderers are GPU buckets no real handheld or desktop ships as
// its primary renderer: a farm VM signature. An incoming login on one of
// these, against an account whose known devices are all hardware, is the
// handoff shape.
var softwareRenderers = map[string]bool{
	"swiftshader": true, "llvmpipe": true, "mesa": true,
}

// deviceDelta reports whether the incoming buckets look like a different
// machine class than every known device. Unknowns abstain rather than
// accuse: a missing bucket is absent data, not evidence.
func deviceDelta(known []devices.Fingerprint, incoming map[string]string) bool {
	inGPU := incoming["gpu"]
	if inGPU == "" || inGPU == "unknown" {
		return false
	}
	var ogGPUs []string
	for _, f := range known {
		g, _ := f.Full["gpu"].(string)
		if g != "" && g != "unknown" {
			ogGPUs = append(ogGPUs, g)
		}
	}
	if len(ogGPUs) == 0 {
		return false
	}
	for _, g := range ogGPUs {
		if g == inGPU {
			return false
		}
	}
	// A new GPU family alone is a device upgrade; a new GPU family that
	// is software rendering against hardware history is a handoff.
	return softwareRenderers[inGPU]
}

// Engine runs inspection passes.
type Engine struct {
	store   Store
	devices Devices
	bus     *bus.Bus
	log     *slog.Logger
}

// New builds an Engine. A nil devices store is valid: the graph tier
// abstains and inspection proceeds on telemetry alone.
func New(st Store, dev Devices, log *slog.Logger) *Engine {
	return &Engine{store: st, devices: dev, log: log}
}

// SetBus wires the wake-up stream and event exchange. Nil is valid: the
// database sweep stands alone and events stay in their tables.
func (e *Engine) SetBus(b *bus.Bus) { e.bus = b }

// Run drives the inspection loop until ctx is cancelled.
func (e *Engine) Run(ctx context.Context) {
	run := func() {
		if err := e.Pass(ctx); err != nil {
			e.log.Warn("quarantine: pass failed", "error", err)
		}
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

// Pass inspects every due row once. Stream wake-ups drain first so a
// login inspects within seconds; the database sweep after covers rows
// whose wake-up was lost with the broker. Both converge on the same
// single-shot resolutions.
func (e *Engine) Pass(ctx context.Context) error {
	if e.bus != nil {
		if n, err := e.bus.PollInspect(ctx); err != nil && err != bus.ErrDisabled {
			e.log.Warn("quarantine: stream poll failed", "error", err)
		} else if n > 0 {
			e.log.Info("quarantine: stream wake-ups", "count", n)
		}
	}
	rows, err := e.store.DueQuarantines(ctx, PassLimit)
	if err != nil {
		return err
	}
	for _, q := range rows {
		if err := e.inspect(ctx, q); err != nil {
			e.log.Warn("quarantine: inspect failed", "row", q.ID, "error", err)
		}
	}
	return nil
}

// publish routes one notification; notify-only, never load-bearing.
func (e *Engine) publish(ctx context.Context, ev bus.Event) {
	if e.bus == nil {
		return
	}
	if err := e.bus.PublishEvent(ctx, ev); err != nil && err != bus.ErrDisabled {
		e.log.Warn("quarantine: event publish failed", "error", err)
	}
}

func withoutSelf(ids []string, self string) []string {
	var out []string
	for _, id := range ids {
		if id != self {
			out = append(out, id)
		}
	}
	return out
}

// inspect resolves one row: release registers the device, hold flags the
// account into the wave pipeline. A full device roster at release time
// converts a pass into a hold: there is no slot left to grant, so the
// attempt becomes a capacity case for a human, not a silent extra slot.
func (e *Engine) inspect(ctx context.Context, q store.QuarantineRow) error {
	var sig Signals
	evidence := map[string]any{"session_ref": q.SessionTokenHash}

	u, err := e.store.UserByID(ctx, q.UserID)
	if err != nil {
		return err
	}
	sig.RiskScore = u.RiskScore

	if e.devices != nil {
		hashes, err := e.devices.DeviceHashesForUser(ctx, q.UserID)
		if err == nil {
			sig.DeviceCount = len(hashes)
		}
		if q.DeviceHash != "" {
			linked, err := e.devices.LinkedAccounts(ctx, []string{q.DeviceHash})
			if err == nil {
				linked = withoutSelf(linked, q.UserID)
				sig.GraphTotal = len(linked)
				if n, err := e.store.FlaggedOrSuspendedCount(ctx, linked, time.Now().UTC().Add(-graphLookback)); err == nil {
					sig.GraphBad = n
				}
			}
		}
		known, err := e.devices.FingerprintsForUser(ctx, q.UserID)
		if err == nil {
			sig.DeviceDelta = deviceDelta(known, q.DeviceBuckets)
		}
	} else {
		sig.GraphSkipped = true
	}

	if q.SubnetHash != "" {
		if n, err := e.store.SubnetAccountVelocity(ctx, q.SubnetHash, time.Now().UTC().Add(-velocityWindow)); err == nil {
			sig.SubnetVelocity = n
		}
	}
	since := time.Now().UTC().Add(-claimLookback)
	if n, err := e.store.ClaimReasonCount(ctx, q.UserID, since, "burn:"); err == nil {
		sig.Burns = n
	}
	if n, err := e.store.ClaimReasonCount(ctx, q.UserID, since, "burn:premature"); err == nil {
		sig.Premature = n
	}
	if n, err := e.store.ClaimReasonCount(ctx, q.UserID, since, "flag:fast_landing"); err == nil {
		sig.FastLandings = n
	}

	if q.TLSJA4 != "" {
		if seen, err := e.store.SeenJA4(ctx, q.UserID, q.TLSJA4, q.ID, time.Now().UTC().Add(-subnetSeenSince)); err == nil {
			sig.JA4Novel = !seen
		}
	}
	// Tier 2 network: impossible travel against the last verified
	// location. Either side unlocated abstains; the helper enforces it.
	if prev, ok, err := e.store.LatestReleasedGeo(ctx, q.UserID); err == nil && ok {
		sig.GeoImpossible = geoasn.ImpossibleTravel(
			prev.Lat, prev.Lon, prev.CreatedAt, q.Lat, q.Lon, q.CreatedAt)
		evidence["prev_geo"] = map[string]any{"lat": prev.Lat, "lon": prev.Lon}
	}
	sig.GeoDatacenter = q.ASNDatacenter || q.ASNProxy
	evidence["asn_datacenter"] = q.ASNDatacenter
	evidence["asn_proxy"] = q.ASNProxy
	evidence["graph_total"] = sig.GraphTotal
	evidence["graph_bad"] = sig.GraphBad
	evidence["subnet_velocity"] = sig.SubnetVelocity
	evidence["burns"] = sig.Burns
	evidence["device_delta"] = sig.DeviceDelta
	evidence["ja4_novel"] = sig.JA4Novel
	evidence["geo_impossible"] = sig.GeoImpossible
	evidence["asn"] = q.ASN
	evidence["risk_score"] = sig.RiskScore
	if sig.GraphSkipped {
		evidence["graph"] = "skipped_no_devices_store"
	}

	if reasons := FailReasons(sig); len(reasons) > 0 {
		evidence["fail"] = reasons
		if err := e.store.RecordFlag(ctx, flags.Flag{
			UserID: q.UserID, Family: flags.FamilyDevice,
			Kind: "quarantine_hold", Weight: HoldWeight, Evidence: evidence,
		}); err != nil {
			return err
		}
		if err := e.store.ResolveQuarantine(ctx, q.ID, store.QuarantineHeld, evidence); err != nil {
			return err
		}
		e.publish(ctx, bus.Event{Type: bus.EventQuarantineHeld, UserID: q.UserID,
			Detail: map[string]any{"reasons": reasons}})
		return nil
	}

	// Pass -- unless the roster filled while inspection ran. A pass with
	// no slot left is held as a capacity case, not released into a
	// fourth slot the cap forbids.
	if e.devices != nil && sig.DeviceCount >= ingress.MaxDevicesPerAccount {
		evidence["fail"] = []string{"roster_full_at_release"}
		if err := e.store.RecordFlag(ctx, flags.Flag{
			UserID: q.UserID, Family: flags.FamilyDevice,
			Kind: "quarantine_hold", Weight: HoldWeight, Evidence: evidence,
		}); err != nil {
			return err
		}
		if err := e.store.ResolveQuarantine(ctx, q.ID, store.QuarantineHeld, evidence); err != nil {
			return err
		}
		e.publish(ctx, bus.Event{Type: bus.EventQuarantineHeld, UserID: q.UserID,
			Detail: map[string]any{"reasons": []string{"roster_full_at_release"}}})
		return nil
	}

	if e.devices != nil && q.DeviceHash != "" {
		_ = e.devices.RecordFingerprint(ctx, q.UserID, q.DeviceHash, map[string]any{
			"gpu": q.DeviceBuckets["gpu"], "screen": q.DeviceBuckets["screen"],
			"cores": q.DeviceBuckets["cores"], "via": "quarantine_release",
		})
	}
	evidence["result"] = "released"
	if err := e.store.ResolveQuarantine(ctx, q.ID, store.QuarantineReleased, evidence); err != nil {
		return err
	}
	e.publish(ctx, bus.Event{Type: bus.EventQuarantineReleased, UserID: q.UserID})
	return nil
}
