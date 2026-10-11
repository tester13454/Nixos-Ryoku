package flags

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Emitter deps shared by all concrete emitters. DeviceLookup resolves
// the opaque account ids sharing a hash — provided by devices.Store.
type DeviceLookup interface {
	LinkedAccounts(ctx context.Context, hashes []string) ([]string, error)
}

// DeviceEmitter watches the devices store: when a hash gets banned, the
// accounts observed on it are evasion-linked. Wired to run after each
// BanDevice call.
type DeviceEmitter struct {
	Base   *Emitter
	Lookup DeviceLookup
}

// FlagHashBanned flags every account observed on a hash at the moment
// it is banned. Called by moderation right after BanDevice succeeds.
func (d *DeviceEmitter) FlagHashBanned(ctx context.Context, hash, reason string, accounts []string) error {
	for _, uid := range accounts {
		// Strongest single signal: the account's device is now banned.
		w := 40
		if strings.Contains(reason, "evasion") {
			w = 45
		}
		if err := d.Base.Record(ctx, uid, FamilyDevice, "hash_banned:"+hash, w, map[string]any{
			"hash": hash, "reason": reason,
		}); err != nil {
			return err
		}
	}
	return nil
}

// AttestationEmitter converts onboarding attestation outcomes into
// flags. Called from the registration/attestation handler.
type AttestationEmitter struct {
	Base *Emitter
}

// FlagAttestation records a band-based weight. Checks already computed
// by the attest package are passed through by name.
func (a *AttestationEmitter) FlagAttestation(ctx context.Context, userID string, riskScore int, failedChecks []string, canvasBanned bool) error {
	w := 0
	switch {
	case riskScore >= 80:
		w = 25
	case riskScore >= 50:
		w = 15
	case riskScore >= 30:
		w = 8
	}
	if canvasBanned {
		w += 20
	}
	if w == 0 {
		return nil
	}
	return a.Base.Record(ctx, userID, FamilyAttestation, "risk_band", w, map[string]any{
		"risk_score": riskScore, "failed_checks": failedChecks, "canvas_banned": canvasBanned,
	})
}

// VelocityEmitter flags registration bursts. Called from registration
// with the account's own daily IP hash (never cross-day: the salt
// rotation is a privacy feature we do not break).
type VelocityEmitter struct {
	Base *Emitter
}

// FlagVelocity is invoked with the count of registrations sharing this
// account's daily salted IP hash today.
func (v *VelocityEmitter) FlagVelocity(ctx context.Context, userID string, sameDayRegistrations int, disposableEmail bool) error {
	w := 0
	switch {
	case sameDayRegistrations >= 8:
		w = 20
	case sameDayRegistrations >= 5:
		w = 12
	case sameDayRegistrations >= 3:
		w = 6
	}
	if disposableEmail {
		w += 10
	}
	if w == 0 {
		return nil
	}
	return v.Base.Record(ctx, userID, FamilyVelocity, "registration_burst", w, map[string]any{
		"same_day_registrations": sameDayRegistrations, "disposable_email": disposableEmail,
	})
}

// EconomicEmitter converts earn-flow abuse events (single-strike PoW
// burns, premature submits) into flags. Called from the Linkvertise
// handlers.
type EconomicEmitter struct {
	Base *Emitter
}

// FlagEconomic records one abusive earn-flow event. Macro-pattern kinds
// (claim_cadence_outlier et al.) are emitted by the claimdetect worker;
// single-event kinds are emitted inline by the claim handlers.
func (e *EconomicEmitter) FlagEconomic(ctx context.Context, userID, kind string, detail map[string]any) error {
	weights := map[string]int{
		"pow_session_burned":      8,
		"premature_submit":        6,
		"dwell_exploit":           10,
		"reward_ratio_outlier":    12,
		"claim_cadence_outlier":   12,
		"burn_rate_outlier":       12,
		"fast_landing_repeated":   8,
		"referrer_fail_repeated":  8,
		"budget_velocity_outlier": 10,
		"checkpoint_retry_abuse":  8,
	}
	w, ok := weights[kind]
	if !ok {
		return fmt.Errorf("economic: unknown kind %q", kind)
	}
	if detail == nil {
		detail = map[string]any{}
	}
	detail["at"] = time.Now().UTC().Format(time.RFC3339)
	return e.Base.Record(ctx, userID, FamilyEconomic, kind, w, detail)
}

// BehavioralEmitter flags bot-like conversational cadence. Weighted low
// by design: it can only matter in corroboration.
type BehavioralEmitter struct {
	Base *Emitter
}

// FlagBehavioral records one behavioral observation.
func (b *BehavioralEmitter) FlagBehavioral(ctx context.Context, userID, kind string, detail map[string]any) error {
	w := 6
	if kind == "identical_skeletons" {
		w = 10
	}
	if detail == nil {
		detail = map[string]any{}
	}
	detail["at"] = time.Now().UTC().Format(time.RFC3339)
	return b.Base.Record(ctx, userID, FamilyBehavioral, kind, w, detail)
}

// ContentEmitter wraps the existing age self-report / AUP checks so
// they produce flags instead of (only) strikes. Minor-safety still goes
// through the immediate lane in parallel.
type ContentEmitter struct {
	Base *Emitter
}

// FlagContent records an account-surface content hit.
func (c *ContentEmitter) FlagContent(ctx context.Context, userID, kind, source string) error {
	w := 15
	if strings.HasPrefix(kind, "underage") {
		w = 30
	}
	return c.Base.Record(ctx, userID, FamilyContent, kind+":"+source, w, nil)
}

// AgeEmitter records minor-likelihood observations from the profiling
// engine. Scores are 0-100; weights stay low by design (an age flag can
// only matter in corroboration, and restriction -- not suspension -- is
// the automated response).
type AgeEmitter struct {
	Base *Emitter
}

// FlagAge records one age-signal observation. kind names the signal
// (surface_self_report, text_minor_markers, behavioral_minor_pattern,
// authorship_handoff); score is the 0-100 minor-likelihood behind it.
func (a *AgeEmitter) FlagAge(ctx context.Context, userID, kind string, score int, detail map[string]any) error {
	w := 0
	switch {
	case score >= 85:
		w = 25
	case score >= 65:
		w = 15
	case score >= 45:
		w = 8
	}
	if w == 0 {
		return nil
	}
	if detail == nil {
		detail = map[string]any{}
	}
	detail["score"] = score
	detail["at"] = time.Now().UTC().Format(time.RFC3339)
	return a.Base.Record(ctx, userID, FamilyAge, kind, w, detail)
}

// AuthorshipEmitter records same-author observations for the relinking
// engine. High similarity corroborates device linkage; a changed author
// on a long-lived account is handoff/sale evidence. Emitted into the
// device family because that is what it corroborates, capped there.
type AuthorshipEmitter struct {
	Base *Emitter
}

// FlagSameAuthor records that two accounts look operated by one human
// (similarity 0-1). other is the opaque counterpart id.
func (a *AuthorshipEmitter) FlagSameAuthor(ctx context.Context, userID, other string, similarity float64) error {
	w := 0
	switch {
	case similarity >= 0.90:
		w = 25
	case similarity >= 0.80:
		w = 15
	case similarity >= 0.70:
		w = 8
	}
	if w == 0 {
		return nil
	}
	return a.Base.Record(ctx, userID, FamilyDevice, "same_author:"+other, w, map[string]any{
		"other": other, "similarity": similarity,
		"at": time.Now().UTC().Format(time.RFC3339),
	})
}

// FlagAuthorHandoff records that a long-lived account's recent author
// voice no longer matches its own history -- the sale/handoff shape.
// Weight stays moderate: handoff needs device or velocity company.
func (a *AuthorshipEmitter) FlagAuthorHandoff(ctx context.Context, userID string, similarity float64) error {
	return a.Base.Record(ctx, userID, FamilyDevice, "author_handoff", 15, map[string]any{
		"self_similarity": similarity,
		"at":              time.Now().UTC().Format(time.RFC3339),
	})
}
