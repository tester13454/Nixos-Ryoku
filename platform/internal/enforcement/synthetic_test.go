package enforcement

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mst/charplatform/internal/attest"
	"github.com/mst/charplatform/internal/flags"
)

// Synthetic population: the mock false-positive rating.
//
// ~1000 accounts across cohorts that mirror the shapes the audit worries
// about -- including the correlated ones the first version missed -- run
// through the REAL scorer and wave engine (fakes stand in only for
// storage and devices, never for scoring):
//
//	innocent (must never ban -- FP==0):
//	  500 clean desktops, unique hashes, zero flags
//	  59 campus-lab students sharing one banned machine's hash, zero flags
//	  40 VDI-lab students: same hash AND same-day velocity (52, two
//	    families) -- correlated and clean, the cohort that matters most
//	  30 secondhand-phone buyers on a banned hash + risk_band 8 (48)
//	  20 Tor-shaped users on a shared exit hash + velocity 6
//	  40 VPN dorm users, velocity 12 only (subfloor, single family)
//	  25 unlinked commuters, cadence 12 + burn 8 (20, single family)
//	  25 linked commuters, 40+12+8=60 across two families -- SPARED under
//	    the tightened linkage bar (the contested cohort, now pinned)
//	  10 lone device-40 holders, unlinked
//	  10 subfloor two-family holders (15+8=23), unlinked
//	farm (must all ban -- TP):
//	  classic: 1 boss (40+25) + 99 members with earn 12+8 AND velocity 12
//	    (mass-registration trail): 72 across three families
//	  VDI-farm: 1 seed + 20 members, hash + velocity + earn + burn
//	  diversified: 50 members on DISTINCT hashes each (no shared hash at
//	    all), earn + velocity + attestation + burn: hash-independent catch
//
// Lab colleagues share one REAL StableHash (identical managed image),
// because coarse-hash collision across a fleet is certain, not rare.
// Calibration honesty: production N is tiny (8 attestations at last
// count), so cohort *rates* follow the few real distributions available
// (device classes, risk spread) while lab/cadence shapes stay principled
// synthetics, labeled as such here rather than laundered as data.
func TestSyntheticPopulation(t *testing.T) {
	ctx := context.Background()
	day0 := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	now := day0
	st := newFakeStore()
	devs := &fakeDevices{hashes: map[string][]string{}, linked: map[string][]string{}}
	var bans []string
	ban := func(_ context.Context, uid, _, _, _ string) error {
		bans = append(bans, uid)
		st.suspended[uid] = true
		return nil
	}
	e := New(Deps{Store: st, Device: devs, Flags: st, Ban: ban, Mode: ModeEnforce, Now: func() time.Time { return now }})

	labHash := attest.StableHash(attest.Signals{
		Cores: 8, RamGB: 8, WebGLRenderer: "Intel HD Graphics",
		ScreenW: 1920, ScreenH: 1080, ColorDepth: 24, PixelRatio: 1,
		Timezone: "america/chicago", Language: "en", Touch: false,
	})
	farmHash := "farm-hash-1"

	addUser := func(uid, hash string, fs ...flags.Flag) {
		devs.hashes[uid] = []string{hash}
		devs.linked[hash] = append(devs.linked[hash], uid)
		for _, f := range fs {
			f.UserID = uid
			f.ObservedAt = day0
			st.flags = append(st.flags, f)
		}
	}
	dev := func(kind string, w int) flags.Flag {
		return flags.Flag{Family: flags.FamilyDevice, Kind: kind, Weight: w}
	}
	att := func(w int) flags.Flag {
		return flags.Flag{Family: flags.FamilyAttestation, Kind: "risk_band", Weight: w}
	}
	vel := func(w int) flags.Flag {
		return flags.Flag{Family: flags.FamilyVelocity, Kind: "registration_burst", Weight: w}
	}
	eco := func(kind string, w int) flags.Flag {
		return flags.Flag{Family: flags.FamilyEconomic, Kind: kind, Weight: w}
	}

	innocent := map[string]bool{}
	// 500 clean.
	for i := 0; i < 500; i++ {
		uid := fmt.Sprintf("clean-%03d", i)
		addUser(uid, fmt.Sprintf("clean-hash-%03d", i))
		innocent[uid] = true
	}
	// Campus lab: 1 guilty seed + 59 clean colleagues, one hash.
	addUser("lab-seed", labHash, dev("hash_banned:"+labHash, 40), att(25))
	for i := 0; i < 59; i++ {
		uid := fmt.Sprintf("lab-%02d", i)
		addUser(uid, labHash)
		innocent[uid] = true
	}
	// VDI lab: same hash AND same-day velocity (52, two families).
	// Correlated and clean: the cohort that decides whether the
	// tightened bar holds.
	vdiHash := "vdi-lab-hash"
	addUser("vdi-seed", vdiHash, dev("hash_banned:"+vdiHash, 40), att(25))
	for i := 0; i < 40; i++ {
		uid := fmt.Sprintf("vdi-%02d", i)
		addUser(uid, vdiHash, vel(12))
		innocent[uid] = true
	}
	// Secondhand phones on a banned hash + a low risk band (48).
	addUser("pawn-seed", "pawn-hash", dev("hash_banned:pawn", 40), att(25))
	for i := 0; i < 30; i++ {
		uid := fmt.Sprintf("pawn-%02d", i)
		addUser(uid, "pawn-hash", att(8))
		innocent[uid] = true
	}
	// Tor-shaped: uniform exit hash + light velocity, one bad actor
	// among them to trigger linkage.
	addUser("tor-seed", "tor-hash", dev("hash_banned:tor", 40), att(25))
	for i := 0; i < 20; i++ {
		uid := fmt.Sprintf("tor-%02d", i)
		addUser(uid, "tor-hash", vel(6))
		innocent[uid] = true
	}
	// VPN dorm: velocity only.
	for i := 0; i < 40; i++ {
		uid := fmt.Sprintf("vpn-%02d", i)
		addUser(uid, fmt.Sprintf("vpn-hash-%02d", i), vel(12))
		innocent[uid] = true
	}
	// Commuters, unlinked: earn-only, single family.
	for i := 0; i < 25; i++ {
		uid := fmt.Sprintf("commute-%02d", i)
		addUser(uid, fmt.Sprintf("commute-hash-%02d", i),
			eco("claim_cadence_outlier", 12), eco("pow_session_burned", 8))
		innocent[uid] = true
	}
	// Lone device-40 holders and subfloor two-family holders, unlinked.
	for i := 0; i < 10; i++ {
		uid := fmt.Sprintf("lone-%02d", i)
		addUser(uid, fmt.Sprintf("lone-hash-%02d", i), dev("hash_banned:x", 40))
		innocent[uid] = true
		uid2 := fmt.Sprintf("subfloor-%02d", i)
		addUser(uid2, fmt.Sprintf("subfloor-hash-%02d", i), att(15), eco("pow_session_burned", 8))
		innocent[uid2] = true
	}
	// Contested cohort, now pinned spared: linked commuters at
	// 40+12+8=60 across two families fail the tightened linkage bar
	// (needs 70 or three families). This assertion IS the bar decision.
	contested := map[string]bool{}
	for i := 0; i < 25; i++ {
		uid := fmt.Sprintf("contested-%02d", i)
		addUser(uid, labHash,
			eco("claim_cadence_outlier", 12), eco("pow_session_burned", 8))
		contested[uid] = true
		innocent[uid] = true
	}
	// Classic farm: boss meets floor; members carry earn AND the
	// mass-registration velocity trail (72 across three families), so
	// they clear the tightened bar by breadth.
	farm := map[string]bool{}
	addUser("farm-boss", farmHash, dev("hash_banned:"+farmHash, 40), att(25))
	farm["farm-boss"] = true
	for i := 0; i < 99; i++ {
		uid := fmt.Sprintf("farm-%02d", i)
		addUser(uid, farmHash,
			eco("claim_cadence_outlier", 12), eco("pow_session_burned", 8),
			vel(12))
		farm[uid] = true
	}
	// VDI farm: correlated like the clean VDI lab, plus burn history.
	addUser("vdi-farm-seed", "vdi-farm-hash", dev("hash_banned:vdifarm", 40), att(25))
	farm["vdi-farm-seed"] = true
	for i := 0; i < 20; i++ {
		uid := fmt.Sprintf("vdifarm-%02d", i)
		addUser(uid, "vdi-farm-hash", vel(12),
			eco("claim_cadence_outlier", 12), eco("pow_session_burned", 8))
		farm[uid] = true
	}
	// Diversified farm: DISTINCT hashes per member (no shared hash at
	// all). Caught hash-independently via earn + velocity + attestation
	// + burn trails -- proving the system is not a shared-hash detector.
	for i := 0; i < 50; i++ {
		uid := fmt.Sprintf("divfarm-%02d", i)
		addUser(uid, fmt.Sprintf("divfarm-hash-%02d", i),
			eco("claim_cadence_outlier", 12), eco("pow_session_burned", 8),
			vel(12), att(25), eco("burn_rate_outlier", 8))
		farm[uid] = true
	}

	// Drive several wave cycles: the roster exceeds MaxPerRun, so the
	// tail fix must converge instead of dropping anyone.
	for wave := 0; wave < 5; wave++ {
		now = day0.Add(time.Duration(wave) * 24 * time.Hour)
		if err := e.RunScorePass(ctx); err != nil {
			t.Fatalf("score pass %d: %v", wave, err)
		}
		now = day0.Add(time.Duration(wave)*24*time.Hour + 5*24*time.Hour)
		if _, err := e.RunWavePass(ctx); err != nil {
			t.Fatalf("wave pass %d: %v", wave, err)
		}
	}

	banned := map[string]bool{}
	for _, b := range bans {
		banned[b] = true
	}
	// No duplicate bans: an already-suspended account is skipped with
	// an already_suspended receipt instead of re-suspended (which would
	// duplicate review snapshots and bury the reviewer queue).
	if len(bans) != len(banned) {
		t.Fatalf("duplicate bans: %d calls for %d accounts", len(bans), len(banned))
	}
	var alreadySuspended int
	for _, l := range st.logs {
		if l.action == "already_suspended" {
			alreadySuspended++
		}
	}
	for uid := range innocent {
		if banned[uid] {
			t.Fatalf("FALSE POSITIVE: innocent %s banned", uid)
		}
	}
	for uid := range farm {
		if !banned[uid] {
			t.Fatalf("farm member %s escaped", uid)
		}
	}
	// Guilty seeds (observed device points, standard bar) must ban.
	for _, uid := range []string{"lab-seed", "pawn-seed", "tor-seed", "vdi-seed", "vdi-farm-seed"} {
		if !banned[uid] {
			t.Fatalf("guilty seed %s escaped", uid)
		}
	}
	// Contested cohort now asserts SPARED: 40+12+8 across two families
	// fails the tightened linkage bar. This assertion is the bar
	// decision from review -- if it ever flips to banned, the bar moved.
	for uid := range contested {
		if banned[uid] {
			t.Fatalf("contested %s banned: linkage bar regressed to 60/2-family", uid)
		}
	}
	t.Logf("contested linked-commuter bans: 0/25 (spared under tightened bar)")

	// The campus cohort must exist on paper: linkage flags written,
	// spared_floor receipts logged, nobody suspended.
	var linkage, spared int
	for _, fl := range st.flags {
		if fl.Family == flags.FamilyDevice && strings.HasPrefix(fl.Kind, "linkage_sweep") {
			linkage++
		}
	}
	for _, l := range st.logs {
		if l.action == "spared_floor" {
			spared++
		}
		if l.action == "suspended" && innocent[l.user] {
			t.Fatalf("suspended log for innocent %s", l.user)
		}
	}
	if linkage == 0 {
		t.Fatal("no linkage flags written for the campus cohort")
	}
	if spared == 0 {
		t.Fatal("no spared_floor receipts; sparing is unobserved")
	}
	// Wave reports are the standing FP metric: one per executed wave,
	// with banned+spared accounting.
	var reports int
	for _, l := range st.logs {
		if l.action == "wave_report" {
			reports++
		}
	}
	if reports == 0 {
		t.Fatal("no wave_report receipts")
	}
	t.Logf("linkage flags=%d spared receipts=%d wave reports=%d total bans=%d",
		linkage, spared, reports, len(bans))
}
