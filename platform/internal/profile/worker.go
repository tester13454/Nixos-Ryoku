package profile

import (
	"context"
	"log/slog"
	"time"

	"github.com/mst/charplatform/internal/flags"
	"github.com/mst/charplatform/internal/retrieval"
	"github.com/mst/charplatform/internal/store"
)

// Interval paces profiler passes. Hourly like the other detection jobs;
// profiles are baselines, not alarms, so pickup speed does not matter.
const Interval = time.Hour

// SampleWindow is how far back chat samples reach per pass.
const SampleWindow = 30 * 24 * time.Hour

// SampleCap bounds embedding spend per account per pass.
const SampleCap = 50

// MaxAccountsPerPass bounds one pass.
const MaxAccountsPerPass = 200

// AuthorCacheTTL: cached pairwise scores older than this are recomputed.
const AuthorCacheTTL = 30 * 24 * time.Hour

// Devices resolves device hashes and linked accounts for the
// same-author corroboration. Satisfied by internal/devices.
type Devices interface {
	DeviceHashesForUser(ctx context.Context, userID string) ([]string, error)
	LinkedAccounts(ctx context.Context, hashes []string) ([]string, error)
}

// Engine drives profiler passes until ctx is cancelled.
type Engine struct {
	st      *store.Store
	devices Devices
	embed   *retrieval.Embedder
	// shadow is the laya-age classifier. Nil/disabled runs the
	// heuristic profiler alone. ageModelEnforce=false keeps verdicts
	// log-only (no emitter handle in the shadow path); =true releases
	// the model per Privacy v2026.8 §44: high-confidence verdicts
	// drive the reversible hold, the mid band emits age-family flags.
	shadow *retrieval.AgeClassifier
	// ageModelEnforce releases the classifier from shadow (§44).
	ageModelEnforce bool
	log             *slog.Logger
	// OnHoldPlaced fires after store-level hold placement so the API
	// layer can write the age_hold review copy (needs the review store
	// and device hashes, which this package does not own).
	OnHoldPlaced func(ctx context.Context, userID string, score int, kinds []string)
	// Ban suspends an account (the auto-ban clock's hammer). Nil
	// disables the clock: overdue holds are logged, never banned.
	Ban func(ctx context.Context, userID, ipHash, reason, caseID string) error
	// SLA is the reviewer clock: unreviewed holds older than this are
	// banned with reason age_hold_expired. Zero disables the clock.
	SLA time.Duration
}

// ShadowSampleCap bounds one shadow pass.
const ShadowSampleCap = 50

// New builds the engine. A nil embedder disables model-backed heads
// (same-author cosine); the heuristic profiler keeps running.
func New(st *store.Store, devices Devices, embed *retrieval.Embedder, log *slog.Logger) *Engine {
	return &Engine{st: st, devices: devices, embed: embed, log: log}
}

// SetShadow attaches the classifier (injection after New so main.go
// can build it from config without a constructor break).
func (e *Engine) SetShadow(ac *retrieval.AgeClassifier) { e.shadow = ac }

// SetAgeModelEnforce releases the classifier from shadow mode (§44).
func (e *Engine) SetAgeModelEnforce(on bool) { e.ageModelEnforce = on }

// Run loops passes until ctx is cancelled. Fail-open throughout.
func (e *Engine) Run(ctx context.Context) {
	run := func() { e.pass(ctx) }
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

func (e *Engine) pass(ctx context.Context) {
	since := time.Now().UTC().Add(-SampleWindow)
	users, err := e.st.ChatUsersSince(ctx, since, MaxAccountsPerPass)
	if err != nil {
		e.log.Warn("profile: chatter listing failed", "error", err)
		return
	}
	beh := &flags.BehavioralEmitter{Base: flags.New(e.st)}
	age := &flags.AgeEmitter{Base: flags.New(e.st)}
	auth := &flags.AuthorshipEmitter{Base: flags.New(e.st)}
	profiled, flagged := 0, 0
	for _, uid := range users {
		rows, err := e.st.UserChatSample(ctx, uid, since, SampleCap)
		if err != nil {
			continue
		}
		samples := make([]Sample, 0, len(rows))
		for _, r := range rows {
			samples = append(samples, Sample{Body: r.Body, At: r.At})
		}
		f := Extract(samples)
		prof, err := e.st.GetProfile(ctx, uid)
		if err != nil {
			continue
		}
		prof["messages"] = f.Messages
		prof["avg_len"] = f.AvgLen
		prof["short_ratio"] = f.ShortRatio
		prof["unique_ratio"] = f.UniqueRatio
		prof["night_ratio"] = f.NightRatio
		prof["median_gap_secs"] = f.MedianGapSecs
		prof["school_per_1k"] = f.SchoolPer1k
		prof["birthday_hits"] = f.BirthdayHits
		prof["heads"] = HeadsVersion
		if err := e.st.SetProfile(ctx, uid, prof); err != nil {
			continue
		}
		profiled++
		// Behavioral: the first real callers of the dormant emitter.
		// Corroboration-only weights by design.
		if MachineCadence(f) {
			if err := beh.FlagBehavioral(ctx, uid, "machine_cadence", map[string]any{
				"median_gap_secs": f.MedianGapSecs, "messages": f.Messages,
				"heads": HeadsVersion,
			}); err == nil {
				flagged++
			}
		}
		if CopyPaste(f) {
			if err := beh.FlagBehavioral(ctx, uid, "copy_paste", map[string]any{
				"dup_ratio": f.DupRatio, "messages": f.Messages,
				"heads": HeadsVersion,
			}); err == nil {
				flagged++
			}
		}
		e.agePass(ctx, uid, f, prof, age)
	}
	e.authorPass(ctx, users, auth)
	e.watchPass(ctx, age, auth)
	e.clockPass(ctx)
	shadowed := e.shadowPass(ctx, users)
	e.log.Info("profile: window processed", "profiled", profiled, "flagged", flagged,
		"shadowed", shadowed)
}

// Model-enforce thresholds (measured, corpus v5 eval: clean + typo'd
// unseen recall 100%/100%, false-ban 0/600 at every cut; separation
// minors >=0.82 vs adults <=0.03). Holds fire at HighCut — 0 measured
// false holds; the mid band emits age-family flags only (wave
// pipeline's 2-family rule still gates anything heavier).
//
// ModelName MUST name the checkpoint actually served on :8095
// (modules/age-serve.nix). A stale label misattributes every verdict
// row; TestShadowVerdictModelLabel pins the two together via the
// shared constant (bump both in the same commit).
const (
	ModelHoldCut   = 0.80
	ModelFlagCut   = 0.30
	ModelName      = "laya-age-v6"
	ModelFlagScore = 85 // evidence score for a >=HighCut model vote
)

// shadowPass scores a bounded sample of recent chatters and either
// logs verdicts (shadow mode) or enforces them (AgeModelEnforce):
// >=HighCut places the reversible age hold (identical lifecycle to
// rung0 holds — review copy, watchlist, 14-day clean auto-release,
// appeal), mid-band emits age-family flags, everything else logs.
// Returns the count classified. Fail-open throughout.
func (e *Engine) shadowPass(ctx context.Context, users []string) int {
	if e.shadow == nil || !e.shadow.Enabled() {
		return 0
	}
	if len(users) > ShadowSampleCap {
		users = users[:ShadowSampleCap]
	}
	since := time.Now().UTC().Add(-SampleWindow)
	age := &flags.AgeEmitter{Base: flags.New(e.st)}
	n := 0
	for _, uid := range users {
		rows, err := e.st.UserChatSample(ctx, uid, since, 12)
		if err != nil || len(rows) < 3 {
			continue
		}
		turns := make([]string, 0, len(rows))
		for _, r := range rows {
			turns = append(turns, r.Body)
		}
		state := BuildState(turns)
		ans, err := e.shadow.Predict(ctx, state, ShadowQuestions())
		if err != nil {
			continue
		}
		verdict, reasons := shadowVerdictFrom(state, ans)
		pSR := ans["speaker_role"].Confidence
		pSA := ans["states_own_age"].Confidence
		pAE := ans["adult_evidence"].Confidence
		// pMinor is minor-CLASS-gated: only the confidence of a won
		// minor/under_18 option counts. Raw max-confidence (of
		// whatever won, e.g. adult@0.95) must never read as a minor
		// signal — that bug emitted spurious model_minor_vote flags
		// on confident-adult accounts (2026-10-11/12 window).
		pMinor := minorClassP(ans)
		prof, _ := e.st.GetProfile(ctx, uid)
		rung0 := 0
		if v, ok := prof["age_score"].(float64); ok {
			rung0 = int(v)
		}
		if err := e.st.RecordShadowVerdict(ctx, store.ShadowVerdict{
			UserID: uid, Verdict: string(verdict),
			PSpeaker: pSR, PAge: pSA, PAdult: pAE,
			Reasons: reasons, Model: ModelName, Rung0: rung0,
		}); err != nil {
			continue
		}
		n++
		if !e.ageModelEnforce {
			continue
		}
		// Enforcement lane (Privacy v2026.8 §44): high-confidence
		// model verdicts place the reversible hold; the mid band
		// feeds the wave pipeline as a normal age-family flag.
		prof["age_model_p"] = pMinor
		// Fresh-hold path: a high-confidence minor vote holds ANY
		// account, restricted or not. (The old `ver(prof)` gate
		// accidentally limited model holds to already-held accounts.)
		if pMinor >= ModelHoldCut {
			prof["age_model_hold"] = true
			prof["age_score"] = ModelFlagScore
			if restrictedAt, ok := prof["age_restricted_at"].(string); !ok || restrictedAt == "" {
				prof["age_restricted_at"] = time.Now().UTC().Format(time.RFC3339)
				if err := e.st.SetProfile(ctx, uid, prof); err == nil {
					if err := e.st.SetAgeHold(ctx, uid, true); err == nil {
						_ = e.st.WatchlistAdd(ctx, uid, "model_minor_vote", 1)
						if e.OnHoldPlaced != nil {
							e.OnHoldPlaced(ctx, uid, ModelFlagScore, append(reasons, "model_minor_vote"))
						}
						e.log.Info("profile: model age hold", "user", uid, "p", pMinor)
					}
				}
			} else if err := e.st.SetProfile(ctx, uid, prof); err != nil {
				continue
			}
			_ = age.FlagAge(ctx, uid, "model_minor_vote", ModelFlagScore, map[string]any{
				"p_minor": pMinor, "model": ModelName,
			})
		} else if pMinor >= ModelFlagCut {
			_ = e.st.SetProfile(ctx, uid, prof)
			_ = age.FlagAge(ctx, uid, "model_minor_vote", int(pMinor*100), map[string]any{
				"p_minor": pMinor, "model": ModelName,
			})
		} else {
			_ = e.st.SetProfile(ctx, uid, prof)
		}
	}
	return n
}

// minorClassP returns the minor-class probability: the confidence of
// a won minor/under_18 option, else 0. Mirrors shadowVerdictFrom's
// minorSig gating in continuous form for the enforce branch.
func minorClassP(ans map[string]retrieval.Answer) float64 {
	p := 0.0
	if a, ok := ans["speaker_role"]; ok && a.Choice == "minor" && a.Confidence > p {
		p = a.Confidence
	}
	if a, ok := ans["states_own_age"]; ok && a.Choice == "under_18" && a.Confidence > p {
		p = a.Confidence
	}
	return p
}

func max2(a, b float64) float64 {
	if b > a {
		return b
	}
	return a
}

// agePass scores minor-likelihood and manages the restrict-first
// lifecycle, now as a full age hold: at threshold the account is held
// (earning AND bot creation frozen, chat open), watchlisted for heavy
// monitoring, and queued for human review. Auto-release after
// ReleaseDays of sub-threshold scores. Suspension is never decided
// here -- that stays with reviewers and the SLA clock below.
func (e *Engine) agePass(ctx context.Context, uid string, f Features, prof map[string]any, age *flags.AgeEmitter) {
	score := AgeScore(f)
	kinds := AgeKinds(f)
	restrictedAt, _ := prof["age_restricted_at"].(string)
	if score >= AgeRestrictAt {
		if err := age.FlagAge(ctx, uid, "behavioral_minor_pattern", score, map[string]any{
			"kinds": kinds, "heads": HeadsVersion,
		}); err != nil {
			return
		}
		if restrictedAt == "" {
			now := time.Now().UTC().Format(time.RFC3339)
			prof["age_restricted_at"] = now
			prof["age_score"] = score
			if err := e.st.SetProfile(ctx, uid, prof); err != nil {
				return
			}
			// Full hold: earning + bot creation frozen, sessions/chat/
			// appeals open so the monitor has behavior to judge.
			if err := e.st.SetAgeHold(ctx, uid, true); err != nil {
				e.log.Warn("profile: age hold failed", "error", err)
				return
			}
			if err := e.st.WatchlistAdd(ctx, uid, "behavioral_minor_pattern", 1); err != nil {
				e.log.Warn("profile: watchlist add failed", "error", err)
			}
			if e.OnHoldPlaced != nil {
				e.OnHoldPlaced(ctx, uid, score, kinds)
			}
			e.log.Info("profile: age hold placed", "user", uid, "score", score)
		}
		return
	}
	// Sub-threshold: track the clean streak for auto-release.
	if restrictedAt == "" {
		return
	}
	lastLow, _ := prof["age_clean_since"].(string)
	if score < AgeReleaseBelow {
		if lastLow == "" {
			prof["age_clean_since"] = time.Now().UTC().Format(time.RFC3339)
			_ = e.st.SetProfile(ctx, uid, prof)
			return
		}
		t, err := time.Parse(time.RFC3339, lastLow)
		if err != nil {
			return
		}
		if time.Since(t) >= ReleaseDays*24*time.Hour {
			delete(prof, "age_restricted_at")
			delete(prof, "age_clean_since")
			prof["age_score"] = score
			if err := e.st.SetProfile(ctx, uid, prof); err != nil {
				return
			}
			// Release restores the attestation-consistent earning state
			// and drops the roster row: the hold is over either way.
			if err := e.st.SetAgeHold(ctx, uid, false); err != nil {
				e.log.Warn("profile: age hold release failed", "error", err)
				return
			}
			_ = e.st.WatchlistRemove(ctx, uid)
			e.log.Info("profile: age hold released", "user", uid)
		}
		return
	}
	// Score between release and restrict: reset the clean streak.
	if lastLow != "" {
		delete(prof, "age_clean_since")
		_ = e.st.SetProfile(ctx, uid, prof)
	}
}

// authorPass computes same-author similarity for device-linked pairs.
func (e *Engine) authorPass(ctx context.Context, users []string, auth *flags.AuthorshipEmitter) {
	if e.embed == nil || e.devices == nil {
		return
	}
	seen := map[string]bool{}
	for _, uid := range users {
		hashes, err := e.devices.DeviceHashesForUser(ctx, uid)
		if err != nil || len(hashes) == 0 {
			continue
		}
		linked, err := e.devices.LinkedAccounts(ctx, hashes)
		if err != nil || len(linked) > 8 {
			continue // crowding: abstain, never accuse
		}
		for _, other := range linked {
			if other == uid {
				continue
			}
			a, b := uid, other
			if b < a {
				a, b = b, a
			}
			key := a + "\x00" + b
			if seen[key] {
				continue
			}
			seen[key] = true
			if score, at, ok, _ := e.st.AuthorScore(ctx, a, b); ok && time.Since(at) < AuthorCacheTTL {
				if score >= 0.70 {
					_ = auth.FlagSameAuthor(ctx, uid, other, score)
				}
				continue
			}
			sim, ok := e.similarity(ctx, uid, other)
			if !ok {
				continue
			}
			_ = e.st.SetAuthorScore(ctx, a, b, sim)
			if sim >= 0.70 {
				_ = auth.FlagSameAuthor(ctx, uid, other, sim)
			}
		}
		// Self-voice drift: recent sample vs older history = handoff.
		if sim, ok := e.selfDrift(ctx, uid); ok && sim < 0.55 {
			_ = auth.FlagAuthorHandoff(ctx, uid, sim)
		}
	}
}

// similarity embeds recent samples of two accounts and returns the
// cosine of their mean vectors. Fail-open: any error abstains.
func (e *Engine) similarity(ctx context.Context, a, b string) (float64, bool) {
	since := time.Now().UTC().Add(-SampleWindow)
	ra, err := e.st.UserChatSample(ctx, a, since, 20)
	if err != nil || len(ra) < 5 {
		return 0, false
	}
	rb, err := e.st.UserChatSample(ctx, b, since, 20)
	if err != nil || len(rb) < 5 {
		return 0, false
	}
	va, ok := e.meanVector(ctx, ra)
	if !ok {
		return 0, false
	}
	vb, ok := e.meanVector(ctx, rb)
	if !ok {
		return 0, false
	}
	return Cosine(va, vb), true
}

// selfDrift compares an account's last-7-day voice against its prior
// 30-day voice. Returns similarity and whether it measured anything.
func (e *Engine) selfDrift(ctx context.Context, uid string) (float64, bool) {
	now := time.Now().UTC()
	recent, err := e.st.UserChatSample(ctx, uid, now.Add(-7*24*time.Hour), 20)
	if err != nil || len(recent) < 5 {
		return 0, false
	}
	older, err := e.st.UserChatSample(ctx, uid, now.Add(-SampleWindow), 60)
	if err != nil {
		return 0, false
	}
	var past []store.UserChatRow
	for _, r := range older {
		if r.At.Before(now.Add(-7 * 24 * time.Hour)) {
			past = append(past, r)
		}
	}
	if len(past) < 5 {
		return 0, false
	}
	vr, ok := e.meanVector(ctx, recent)
	if !ok {
		return 0, false
	}
	vp, ok := e.meanVector(ctx, past)
	if !ok {
		return 0, false
	}
	return Cosine(vr, vp), true
}

func (e *Engine) meanVector(ctx context.Context, rows []store.UserChatRow) ([]float32, bool) {
	texts := make([]string, 0, len(rows))
	for _, r := range rows {
		if len(r.Body) >= 10 {
			texts = append(texts, r.Body)
		}
	}
	if len(texts) < 3 {
		return nil, false
	}
	vecs, err := e.embed.EmbedVectors(ctx, texts)
	if err != nil || len(vecs) == 0 {
		return nil, false
	}
	n := len(vecs[0])
	mean := make([]float32, n)
	m := 0
	for _, v := range vecs {
		if len(v) != n {
			continue
		}
		for i, x := range v {
			mean[i] += x
		}
		m++
	}
	if m == 0 {
		return nil, false
	}
	for i := range mean {
		mean[i] /= float32(m)
	}
	return mean, true
}

// WatchSampleCap/Window are the escalated monitoring budgets: held
// accounts get 4x the sample over 2x the window of a normal pass.
const (
	WatchSampleCap    = 200
	WatchSampleWindow = 60 * 24 * time.Hour
	// WatchFlagAt is the evidence bar under heavy monitoring. Lower
	// than AgeRestrictAt on purpose: the hold already exists, so these
	// flags are case-building evidence, and the 2-family wave rule
	// still gates any suspension.
	WatchFlagAt = 45
)

// watchPass is the heavy monitor: every watchlisted account is
// re-scored every pass on a bigger sample, checked for author drift,
// and watched for new device hashes (new hardware on a held account is
// itself evidence). All fail-open; all corroboration-gated downstream.
func (e *Engine) watchPass(ctx context.Context, age *flags.AgeEmitter, auth *flags.AuthorshipEmitter) {
	roster, err := e.st.Watchlist(ctx, MaxAccountsPerPass)
	if err != nil {
		e.log.Warn("profile: watchlist read failed", "error", err)
		return
	}
	since := time.Now().UTC().Add(-WatchSampleWindow)
	for _, w := range roster {
		rows, err := e.st.UserChatSample(ctx, w.UserID, since, WatchSampleCap)
		if err != nil {
			continue
		}
		samples := make([]Sample, 0, len(rows))
		for _, r := range rows {
			samples = append(samples, Sample{Body: r.Body, At: r.At})
		}
		f := Extract(samples)
		score := AgeScore(f)
		if score >= WatchFlagAt {
			_ = age.FlagAge(ctx, w.UserID, "watchlist_minor_pattern", score, map[string]any{
				"kinds": AgeKinds(f), "heads": HeadsVersion, "level": w.Level,
			})
		}
		if sim, ok := e.selfDrift(ctx, w.UserID); ok && sim < 0.55 {
			_ = auth.FlagAuthorHandoff(ctx, w.UserID, sim)
		}
		// New-hardware alert: compare live device hashes against the
		// profile's known set. A held account on a fresh device is
		// evasion-shaped until a reviewer says otherwise.
		if e.devices != nil {
			hashes, herr := e.devices.DeviceHashesForUser(ctx, w.UserID)
			if herr == nil && len(hashes) > 0 {
				prof, perr := e.st.GetProfile(ctx, w.UserID)
				if perr == nil {
					known := map[string]bool{}
					if ks, ok := prof["device_hashes"].([]any); ok {
						for _, k := range ks {
							if s, ok := k.(string); ok {
								known[s] = true
							}
						}
					}
					fresh := 0
					for _, h := range hashes {
						if !known[h] {
							fresh++
							known[h] = true
						}
					}
					if fresh > 0 {
						ks := make([]any, 0, len(known))
						for k := range known {
							ks = append(ks, k)
						}
						prof["device_hashes"] = ks
						_ = e.st.SetProfile(ctx, w.UserID, prof)
						_ = age.FlagAge(ctx, w.UserID, "watchlist_new_device", 50, map[string]any{
							"fresh": fresh, "heads": HeadsVersion,
						})
					}
				}
			}
		}
	}
	if len(roster) > 0 {
		e.log.Info("profile: watchlist swept", "watched", len(roster))
	}
}

// clockPass is the reviewer SLA: holds no reviewer touches within SLA
// suspend with reason age_hold_expired. Appealable through the normal
// lifecycle like every other suspension. Nil Ban disables the hammer:
// overdue holds are logged, never banned.
func (e *Engine) clockPass(ctx context.Context) {
	if e.Ban == nil || e.SLA <= 0 {
		return
	}
	overdue, err := e.st.AgeHoldOverdue(ctx, time.Now().UTC().Add(-e.SLA))
	if err != nil {
		e.log.Warn("profile: overdue listing failed", "error", err)
		return
	}
	for _, uid := range overdue {
		if err := e.Ban(ctx, uid, "", "age_hold_expired", ""); err != nil {
			e.log.Warn("profile: hold expiry ban failed", "user", uid, "error", err)
			continue
		}
		_ = e.st.WatchlistRemove(ctx, uid)
		e.log.Info("profile: hold expired to ban", "user", uid)
	}
}
