package enforcement

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/mst/charplatform/internal/flags"
)

// Engine drives Layers 2 and 3.
type Engine struct {
	d Deps
}

// New builds an Engine.
// effMode is the posture for this pass: portal override wins,
// config is the fallback. Read per pass (not per construction) so a
// kill-switch flip takes effect on the next scheduled run without a
// restart.
func (e *Engine) effMode() Mode {
	if e.d.Switches != nil {
		return e.d.Switches.Mode(e.d.Mode)
	}
	return e.d.Mode
}

func New(d Deps) *Engine {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = discardLogger()
	}
	if d.WaveDelay <= 0 {
		d.WaveDelay = WaveDelay
	}
	return &Engine{d: d}
}

// RunScorePass is Layer 2: score the window, open or grow cases,
// schedule waves. Runs nightly (and once at startup); idempotent.
func (e *Engine) RunScorePass(ctx context.Context) error {
	now := e.d.Now()
	all, err := e.d.Store.FlagsSince(ctx, now.Add(-FlagWindow))
	if err != nil {
		return fmt.Errorf("score pass: %w", err)
	}

	// Group by account.
	byUser := map[string][]flags.Flag{}
	for _, f := range all {
		byUser[f.UserID] = append(byUser[f.UserID], f)
	}

	// Ensure a wave window exists so cases have somewhere to schedule.
	waveID, open, err := e.d.Store.OpenWaveID(ctx)
	if err != nil {
		return err
	}
	if !open {
		waveID, err = e.d.Store.OpenWave(ctx, now.Add(e.d.WaveDelay))
		if err != nil {
			return fmt.Errorf("open wave: %w", err)
		}
	}

	for uid, fs := range byUser {
		score := ScoreAccount(fs)
		if !PassesFloor(fs, score) {
			continue
		}
		fams := score.Families()
		if err := e.upsertCase(ctx, waveID, uid, score, fams); err != nil {
			e.d.Log.Warn("enforcement: case upsert failed", "user", uid, "err", err)
			continue
		}
	}
	if err := e.growRosters(ctx); err != nil {
		return err
	}
	// Arm everything still gathering: gathering is the accumulate
	// state (score passes add members, linkage grows rosters) and
	// scheduled is the armed state (due waves fire it). Attaching at
	// open time starved growRosters -- every case was scheduled before
	// linkage ever ran -- so attachment happens here, after growth.
	gathering, err := e.d.Store.OpenCases(ctx)
	if err != nil {
		return err
	}
	for _, cid := range gathering {
		if err := e.d.Store.AttachCaseToWave(ctx, cid); err != nil {
			return err
		}
		_ = e.d.Store.LogEnforcement(ctx, &waveID, nil, "case_scheduled", map[string]any{
			"case": cid,
		})
	}
	return nil
}

// upsertCase opens a case for a newly-qualifying account or grows the
// roster of an already-gathering/scheduled case it belongs to.
func (e *Engine) upsertCase(ctx context.Context, waveID, userID string, score Score, fams []string) error {
	cases, err := e.d.Store.OpenCases(ctx)
	if err != nil {
		return err
	}
	// A qualifying account joins the open case if one exists (one wave
	// window, one broad case set — cross-technique membership is the
	// design). Otherwise a new case opens.
	if len(cases) > 0 {
		// Prefer a case the account is already in; otherwise the oldest
		// gathering case; otherwise open a new one.
		for _, cid := range cases {
			members, err := e.d.Store.CaseMembers(ctx, cid)
			if err != nil {
				return err
			}
			for _, m := range members {
				if m == userID {
					return e.d.Store.AddCaseMember(ctx, cid, userID, score.Total, fams)
				}
			}
		}
		return e.d.Store.AddCaseMember(ctx, cases[0], userID, score.Total, fams)
	}
	if _, err := e.d.Store.OpenCase(ctx, userID, score.Total, fams); err != nil {
		return err
	}
	return e.d.Store.LogEnforcement(ctx, &waveID, &userID, "case_opened", map[string]any{
		"score": score.Total, "families": fams,
	})
}

// growRosters pulls linked accounts into open cases: anyone sharing a
// member's device/IP hashes joins, which is how late-joining evaders
// (D in the design doc) end up inside a wave that opened before they
// existed.
//
// Joining writes a real linkage flag first, then scores the member's
// own flags (including it) for the membership row. Joining alone bans
// nothing: the fire-time review in RunWavePass re-scores every roster
// member and spares anyone below the floor.
func (e *Engine) growRosters(ctx context.Context) error {
	if e.d.Device == nil {
		return nil
	}
	cases, err := e.d.Store.OpenCases(ctx)
	if err != nil {
		return err
	}
	for _, cid := range cases {
		members, err := e.d.Store.CaseMembers(ctx, cid)
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, m := range members {
			seen[m] = true
		}
		for _, m := range members {
			hashes, err := e.d.Device.DeviceHashesForUser(ctx, m)
			if err != nil || len(hashes) == 0 {
				continue
			}
			linked, err := e.d.Device.LinkedAccounts(ctx, hashes)
			if err != nil {
				continue
			}
			for _, l := range linked {
				if seen[l] {
					continue
				}
				if err := e.addLinked(ctx, cid, m, l, hashes); err != nil {
					e.d.Log.Warn("enforcement: link join failed", "user", l, "err", err)
					continue
				}
				seen[l] = true
			}
		}
	}
	return nil
}

// addLinked records a linkage observation and joins the account with its
// honestly-computed score: own window flags including the new linkage
// flag. A prior pass's identical observation is not re-recorded, so
// hourly passes cannot stack linkage weight by repetition.
func (e *Engine) addLinked(ctx context.Context, caseID, viaMember, userID string, hashes []string) error {
	if e.d.Flags == nil {
		return fmt.Errorf("enforcement: no flags store for linkage join")
	}
	since := e.d.Now().Add(-FlagWindow)
	own, err := e.d.Flags.FlagsForUser(ctx, userID, since)
	if err != nil {
		return err
	}
	// A prior pass's identical observation is not re-recorded: hourly
	// passes must not stack linkage weight by repetition, nor spam the
	// log with a sweep line per pass per member.
	for _, f := range own {
		if f.Family == flags.FamilyDevice && strings.HasPrefix(f.Kind, "linkage_sweep") {
			score := ScoreAccount(own)
			return e.d.Store.AddCaseMember(ctx, caseID, userID, score.Total, score.Families())
		}
	}
	if err := e.d.Flags.RecordFlag(ctx, flags.Flag{
		UserID: userID, Family: flags.FamilyDevice,
		Kind:   "linkage_sweep",
		Weight: LinkageWeight,
		Evidence: map[string]any{
			"hashes": hashes, "via_member": viaMember, "case": caseID,
		},
		ObservedAt: e.d.Now().UTC(),
	}); err != nil {
		return err
	}
	own, err = e.d.Flags.FlagsForUser(ctx, userID, since)
	if err != nil {
		return err
	}
	score := ScoreAccount(own)
	if err := e.d.Store.AddCaseMember(ctx, caseID, userID, score.Total, score.Families()); err != nil {
		return err
	}
	return e.d.Store.LogEnforcement(ctx, nil, &userID, "linked_sweep", map[string]any{
		"case": caseID, "via_member": viaMember,
		"score": score.Total, "families": score.Families(),
	})
}

// reviewMember enforces the provenance-aware floor at fire time:
// linkage alone never bans, and linkage-originated cases need the
// tightened bar. A flags-lookup failure spares safe -- the engine never
// bans blind -- and is logged as such by the caller.
func (e *Engine) reviewMember(ctx context.Context, uid string) (bool, Score, error) {
	if e.d.Flags == nil {
		return false, Score{}, fmt.Errorf("enforcement: no flags store for review")
	}
	fs, err := e.d.Flags.FlagsForUser(ctx, uid, e.d.Now().Add(-FlagWindow))
	if err != nil {
		return false, Score{}, err
	}
	score := ScoreAccount(fs)
	return PassesFloor(fs, score), score, nil
}

// RunWavePass is Layer 3: execute any wave that is due. In observe mode
// the identical code path runs but suspensions are recorded as
// would_suspend log rows instead of executed.
func (e *Engine) RunWavePass(ctx context.Context) (int, error) {
	waveID, caseIDs, err := e.d.Store.DueWave(ctx, e.d.Now())
	if err != nil {
		return 0, err
	}
	if waveID == "" {
		return 0, nil
	}

	banned := 0
	spared := 0
	sparedReasons := map[string]int{}
	memberSet := map[string]bool{}
	memberCase := map[string]string{}
	var order []string
	for _, cid := range caseIDs {
		members, err := e.d.Store.CaseMembers(ctx, cid)
		if err != nil {
			return banned, err
		}
		for _, m := range members {
			if !memberSet[m] {
				memberSet[m] = true
				memberCase[m] = cid
				order = append(order, m)
			}
		}
	}
	visited := map[string]bool{}
	suspended, err := e.d.Store.SuspendedAccounts(ctx, order)
	if err != nil {
		e.d.Log.Warn("enforcement: suspended lookup failed; proceeding without skip list",
			"err", err)
		suspended = map[string]bool{}
	}

	// Index loop, not range: the execution sweep appends late-linked
	// accounts to order while iterating, and range would snapshot the
	// slice header and never visit them.
	for i := 0; i < len(order); i++ {
		uid := order[i]
		if i >= MaxPerRun {
			e.d.Log.Warn("enforcement: run cap hit; wave partially executed",
				"wave", waveID, "executed", i)
			break
		}
		visited[uid] = true
		// Already dead: re-banning duplicates review snapshots and
		// buries the reviewer queue in re-receipts. Count as visited
		// (their case may close) but touch nothing.
		if suspended[uid] {
			_ = e.d.Store.LogEnforcement(ctx, &waveID, &uid, "already_suspended", map[string]any{})
			continue
		}
		// LinkedAccounts sweep at execution: catch accounts created on
		// shared hashes between case-open and wave-fire. Late joiners
		// get the same honest join (linkage flag + scored membership)
		// as score-pass joiners, then face the same fire-time review
		// below -- never a direct append-to-ban.
		if e.d.Device != nil {
			hashes, err := e.d.Device.DeviceHashesForUser(ctx, uid)
			if err == nil {
				linked, err := e.d.Device.LinkedAccounts(ctx, hashes)
				if err == nil {
					for _, l := range linked {
						if !memberSet[l] {
							memberSet[l] = true
							memberCase[l] = memberCase[uid]
							order = append(order, l)
							if aerr := e.addLinked(ctx, memberCase[uid], uid, l, hashes); aerr != nil {
								e.d.Log.Warn("enforcement: execution link join failed",
									"user", l, "err", aerr)
							} else if sl, serr := e.d.Store.SuspendedAccounts(ctx, []string{l}); serr == nil && sl[l] {
								suspended[l] = true
							} else {
								_ = e.d.Store.LogEnforcement(ctx, &waveID, &l, "linked_sweep", map[string]any{
									"via_member": uid, "at": "execution",
								})
							}
						}
					}
				}
			}
		}

		// Fire-time review: linkage alone never bans. A member whose
		// own window flags miss the floor is spared (and counted),
		// whether in observe or enforce mode -- observe measures what
		// WOULD happen, so it must apply the same rule.
		pass, score, rerr := e.reviewMember(ctx, uid)
		if rerr != nil {
			e.d.Log.Warn("enforcement: review lookup failed; sparing safe",
				"user", uid, "err", rerr)
		}
		if !pass {
			spared++
			// Per-case audit bump (resets when the case closes).
			if cid := memberCase[uid]; cid != "" {
				_, _ = e.d.Store.BumpSpared(ctx, cid, uid)
			}
			// Cross-wave streak drives the escalation: cases open and
			// close, but repeat spares with live linkage accumulate.
			streak := 0
			if n, berr := e.d.Store.BumpSparedStreak(ctx, uid); berr == nil {
				streak = n
			}
			_ = e.d.Store.LogEnforcement(ctx, &waveID, &uid, "spared_floor", map[string]any{
				"score": score.Total, "families": score.Families(), "streak": streak,
			})
			sparedReasons["below_floor"]++
			// Aggressive tracking for repeat spares with still-active
			// linkage: a corroborating flag, still needing a second
			// family to schedule anything. Attention, not a ban.
			if streak >= PersistentSpareStreak {
				_ = e.d.Flags.RecordFlag(ctx, flags.Flag{
					UserID: uid, Family: flags.FamilyDevice,
					Kind:   "persistent_linkage",
					Weight: PersistentLinkageWeight,
					Evidence: map[string]any{
						"spared_streak": streak, "wave": waveID,
					},
					ObservedAt: e.d.Now().UTC(),
				})
			}
			continue
		}

		if e.effMode() == ModeObserve {
			_ = e.d.Store.LogEnforcement(ctx, &waveID, &uid, "would_suspend", map[string]any{
				"mode": string(ModeObserve),
			})
			continue
		}
		reason := "enforcement_wave:" + waveID
		if err := e.d.Ban(ctx, uid, "", reason, memberCase[uid]); err != nil {
			e.d.Log.Error("enforcement: suspend failed", "user", uid, "err", err)
			continue
		}
		// Banned accounts leave the spare pool: a future return starts
		// over rather than inheriting a stale streak.
		_ = e.d.Store.ResetSparedStreak(ctx, uid)
		banned++
		_ = e.d.Store.LogEnforcement(ctx, &waveID, &uid, "suspended", map[string]any{
			"mode":  string(ModeEnforce),
			"score": score.Total, "families": score.Families(),
			"case": memberCase[uid],
		})
	}

	// Only fully-processed cases close. When the cap leaves a tail
	// unvisited, those cases stay scheduled and ride the next due wave
	// instead of being silently dropped as executed-but-unbanned.
	processed := map[string]bool{}
	for _, cid := range caseIDs {
		members, err := e.d.Store.CaseMembers(ctx, cid)
		if err != nil {
			return banned, err
		}
		done := true
		for _, m := range members {
			if !visited[m] {
				done = false
				break
			}
		}
		if done {
			processed[cid] = true
		}
	}
	processedIDs := make([]string, 0, len(processed))
	for cid := range processed {
		processedIDs = append(processedIDs, cid)
	}
	if err := e.d.Store.CompleteWave(ctx, waveID, banned, processedIDs); err != nil {
		return banned, err
	}
	e.d.Log.Info("enforcement: wave executed",
		"wave", waveID, "roster", len(order), "banned", banned, "spared", spared,
		"mode", string(e.effMode()))
	_ = e.d.Store.LogEnforcement(ctx, &waveID, nil, "wave_report", map[string]any{
		"roster": len(order), "banned": banned, "spared": spared,
		"spared_reasons": sparedReasons, "mode": string(e.effMode()),
	})
	if e.d.WaveExecuted != nil {
		e.d.WaveExecuted(ctx, waveID, banned)
	}
	return banned, nil
}
