package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// StrikesToSuspend is the corroborated-strike count that suspends an
// account. Corroborated means spread across separate signals or days —
// never three hits from one heuristic in one burst, which is how a
// single misfiring probe would auto-ban someone.
const StrikesToSuspend = 3

// RecordStrike appends one strike and returns the account's total.
func (s *Store) RecordStrike(ctx context.Context, userID, reason string) (int, error) {
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO account_strikes (user_id, reason) VALUES ($1,$2)`,
		userID, reason); err != nil {
		return 0, fmt.Errorf("record strike: %w", err)
	}
	var n int
	if err := s.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM account_strikes WHERE user_id = $1`, userID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count strikes: %w", err)
	}
	return n, nil
}

// StrikeCount reads an account's total without writing.
func (s *Store) StrikeCount(ctx context.Context, userID string) (int, error) {
	var n int
	if err := s.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM account_strikes WHERE user_id = $1`, userID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count strikes: %w", err)
	}
	return n, nil
}

// SetSuspended flags or clears a suspension.
func (s *Store) SetSuspended(ctx context.Context, userID string, suspended bool) error {
	if _, err := s.pool.Exec(ctx,
		`UPDATE users SET suspended = $2 WHERE id = $1`, userID, suspended); err != nil {
		return fmt.Errorf("set suspended: %w", err)
	}
	return nil
}

// SetSuspendedIP records the peer IP hash a suspension banned, so a
// later grant can unban exactly what the suspend banned. Empty clears.
func (s *Store) SetSuspendedIP(ctx context.Context, userID, ipHash string) error {
	if _, err := s.pool.Exec(ctx,
		`UPDATE users SET suspended_ip_hash = $2 WHERE id = $1`, userID, ipHash); err != nil {
		return fmt.Errorf("set suspended ip: %w", err)
	}
	return nil
}

// SuspendedIP reads the recorded suspend-time IP hash ("" when none).
func (s *Store) SuspendedIP(ctx context.Context, userID string) (string, error) {
	var h string
	err := s.pool.QueryRow(ctx,
		`SELECT COALESCE(suspended_ip_hash, '') FROM users WHERE id = $1`, userID).Scan(&h)
	if err != nil {
		return "", fmt.Errorf("suspended ip: %w", err)
	}
	return h, nil
}

// DeleteSessionsForUser revokes every live token for an account.
func (s *Store) DeleteSessionsForUser(ctx context.Context, userID string) (int64, error) {
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM sessions WHERE user_id = $1`, userID)
	if err != nil {
		return 0, fmt.Errorf("revoke sessions: %w", err)
	}
	return tag.RowsAffected(), nil
}

// RecordAppeal files an appeal against a suspension. One open appeal at a
// time: re-filing while one is open is a no-op returning the existing id,
// so the queue cannot be flooded. A newly created row inherits the
// account's current ban code (if any) with freshly classified flow, so
// user-filed receipts route exactly like auto-filed ones.
func (s *Store) RecordAppeal(ctx context.Context, userID string) (string, error) {
	code, _ := s.BanReason(ctx, userID)
	flow := "human"
	if n, err := s.PriorDecidedAppeals(ctx, userID, code); err == nil && ExpressEligible(code, n) {
		flow = "express"
	}
	return s.RecordAppealWithRef(ctx, userID, nil, nil, code, flow)
}

// RecordAppealWithRef files an appeal tied to the wave/case that caused
// it, so a grant knows what to undo. Wave and case ids are optional: the
// legacy immediate lane has neither. reasonCode/flow route the appeal;
// empty code means "unclassified, human lane".
func (s *Store) RecordAppealWithRef(ctx context.Context, userID string, waveID, caseID *string, reasonCode, flow string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx,
		`SELECT id::text FROM account_appeals WHERE user_id = $1 AND status = 'open'
		 ORDER BY created_at DESC LIMIT 1`, userID).Scan(&id)
	if err == nil {
		return id, nil
	}
	if flow != "express" {
		flow = "human"
	}
	err = s.pool.QueryRow(ctx,
		`INSERT INTO account_appeals (user_id, wave_id, case_id, reason_code, flow)
		 VALUES ($1,$2,$3,NULLIF($4,''),$5) RETURNING id::text`,
		userID, waveID, caseID, reasonCode, flow).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("record appeal: %w", err)
	}
	return id, nil
}

// Appeal is one row of the appeal queue.
type Appeal struct {
	ID           string  `json:"id"`
	UserID       string  `json:"user_id"`
	Status       string  `json:"status"`
	ReviewedBy   *string `json:"reviewed_by"`
	ReviewReason string  `json:"review_reason"`
	WaveID       *string `json:"wave_id"`
	CaseID       *string `json:"case_id"`
	ReasonCode   string  `json:"reason_code"`
	Flow         string  `json:"flow"`
	FlowState    string  `json:"flow_state"`
	AutoVerdict  *string `json:"auto_verdict"`
	CreatedAt    string  `json:"created_at"`
	ReviewedAt   *string `json:"reviewed_at"`
}

// scanAppeal reads one appeal row in Appeal field order.
func scanAppeal(id, userID, status string, reviewedBy *string, reviewReason string,
	waveID, caseID *string, reasonCode, flow, flowState string, autoVerdict *string,
	created, reviewed *string) Appeal {
	return Appeal{
		ID: id, UserID: userID, Status: status, ReviewedBy: reviewedBy,
		ReviewReason: reviewReason, WaveID: waveID, CaseID: caseID,
		ReasonCode: reasonCode, Flow: flow, FlowState: flowState,
		AutoVerdict: autoVerdict,
		CreatedAt:   derefStr(created), ReviewedAt: reviewed,
	}
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// AppealByID loads one appeal by id.
func (s *Store) AppealByID(ctx context.Context, appealID string) (*Appeal, error) {
	var a Appeal
	var reviewedBy *string
	var created, reviewed *string
	err := s.pool.QueryRow(ctx, `
SELECT id::text, user_id::text, status, reviewed_by::text, review_reason,
       wave_id::text, case_id::text,
       COALESCE(reason_code,''), flow, COALESCE(flow_state::text,'{}'), auto_verdict::text,
       created_at::text, reviewed_at::text
  FROM account_appeals WHERE id = $1`, appealID).Scan(
		&a.ID, &a.UserID, &a.Status, &reviewedBy, &a.ReviewReason,
		&a.WaveID, &a.CaseID, &a.ReasonCode, &a.Flow, &a.FlowState,
		&a.AutoVerdict, &created, &reviewed)
	if err != nil {
		return nil, fmt.Errorf("appeal by id: %w", err)
	}
	out := scanAppeal(a.ID, a.UserID, a.Status, reviewedBy, a.ReviewReason, a.WaveID, a.CaseID,
		a.ReasonCode, a.Flow, a.FlowState, a.AutoVerdict, created, reviewed)
	return &out, nil
}

// AppealsForUser lists an account's own appeals, newest first. The owner
// sees receipts and outcomes; reviewer identity stays server-side.
func (s *Store) AppealsForUser(ctx context.Context, userID string, limit int) ([]Appeal, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	rows, err := s.pool.Query(ctx, `
SELECT id::text, user_id::text, status, reviewed_by::text, review_reason,
       wave_id::text, case_id::text,
       COALESCE(reason_code,''), flow, COALESCE(flow_state::text,'{}'), auto_verdict::text,
       created_at::text, reviewed_at::text
  FROM account_appeals WHERE user_id = $1
 ORDER BY created_at DESC LIMIT $2`, userID, limit)
	if err != nil {
		return nil, fmt.Errorf("appeals for user: %w", err)
	}
	defer rows.Close()
	var out []Appeal
	for rows.Next() {
		var id, uid, status, reviewReason string
		var reviewedBy *string
		var waveID, caseID *string
		var reasonCode, flow, flowState string
		var autoVerdict *string
		var created, reviewed *string
		if err := rows.Scan(&id, &uid, &status, &reviewedBy, &reviewReason,
			&waveID, &caseID, &reasonCode, &flow, &flowState, &autoVerdict,
			&created, &reviewed); err != nil {
			return nil, fmt.Errorf("appeal scan: %w", err)
		}
		out = append(out, scanAppeal(id, uid, status, reviewedBy, reviewReason, waveID, caseID,
			reasonCode, flow, flowState, autoVerdict, created, reviewed))
	}
	return out, rows.Err()
}

// UpdateAppealStatus moves an appeal to its terminal state exactly once,
// recording who decided and why. An open appeal moves to granted or
// denied; anything else is a no-op miss, so two reviewers cannot
// overwrite each other's verdicts.
func (s *Store) UpdateAppealStatus(ctx context.Context, appealID, status, reviewerID, reason string) error {
	if status != "granted" && status != "denied" {
		return fmt.Errorf("appeal status must be granted or denied")
	}
	tag, err := s.pool.Exec(ctx, `
UPDATE account_appeals
   SET status = $2, reviewed_by = NULLIF($3,'')::uuid, review_reason = $4, reviewed_at = now()
 WHERE id = $1 AND status = 'open'`, appealID, status, reviewerID, reason)
	if err != nil {
		return fmt.Errorf("update appeal: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// StrikeRef is one strike row for review snapshots.
type StrikeRef struct {
	Reason    string `json:"reason"`
	CreatedAt string `json:"created_at"`
}

// StrikesForUser lists an account's strike reasons, oldest first.
func (s *Store) StrikesForUser(ctx context.Context, userID string) ([]StrikeRef, error) {
	rows, err := s.pool.Query(ctx, `
SELECT reason, created_at::text FROM account_strikes
 WHERE user_id = $1 ORDER BY created_at`, userID)
	if err != nil {
		return nil, fmt.Errorf("strikes for user: %w", err)
	}
	defer rows.Close()
	var out []StrikeRef
	for rows.Next() {
		var r StrikeRef
		if err := rows.Scan(&r.Reason, &r.CreatedAt); err != nil {
			return nil, fmt.Errorf("strike scan: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Ban reason codes: the machine-readable suspension taxonomy that
// routes appeals. Free-text reasons stay everywhere they are; the
// code is the router, not a replacement.
const (
	BanMinor      = "minor"
	BanSpam       = "spam"
	BanFraud      = "fraud"
	BanEvasion    = "evasion"
	BanHarassment = "harassment"
	BanAutomation = "automation"
	BanOther      = "other"
)

// BanReasonCodeFor maps a free-text suspend reason to a routing code.
// Reasons are a controlled vocabulary (underage_self_report*,
// enforcement_wave:<uuid>, age_hold_expired, age_hold_upheld:*), so
// substring matching is exact in practice; unknown reasons land on
// "other" (human lane), never on an automated flow.
func BanReasonCodeFor(reason string) string {
	r := strings.ToLower(reason)
	switch {
	case strings.Contains(r, "underage"),
		strings.Contains(r, "age_hold"),
		strings.Contains(r, "minor"):
		return BanMinor
	case strings.Contains(r, "evasion"):
		return BanEvasion
	case strings.Contains(r, "fraud"),
		strings.Contains(r, "farm"),
		strings.Contains(r, "chargeback"),
		strings.Contains(r, "payment_abuse"):
		return BanFraud
	case strings.Contains(r, "spam"):
		return BanSpam
	case strings.Contains(r, "harass"),
		strings.Contains(r, "explicit_content"):
		return BanHarassment
	case strings.Contains(r, "automat"),
		strings.Contains(r, "machine_cadence"),
		strings.Contains(r, "bot_abuse"):
		return BanAutomation
	default:
		return BanOther
	}
}

// BanReasonCodeForFamilies refines an "other" code from the wave case's
// signal families. Conservative on purpose: only families that name an
// offense map anywhere; linkage/signal families (device, attestation,
// velocity, behavioral) stay "other" because they describe evidence,
// not the offense.
func BanReasonCodeForFamilies(families []string) string {
	for _, f := range families {
		switch strings.ToLower(f) {
		case "age":
			return BanMinor
		case "economic":
			return BanFraud
		case "content":
			return BanHarassment
		}
	}
	return BanOther
}

// ExpressEligible reports whether a ban code may take the automated
// express flow: minor and first-offense spam/automation only, and
// never with a prior decided appeal under the same code.
func ExpressEligible(code string, priors int) bool {
	switch code {
	case BanMinor, BanSpam, BanAutomation:
		return priors == 0
	default:
		return false
	}
}

// SetBanReason stamps the machine-readable ban code plus detail JSON
// at suspension time. Cleared by ClearBanReason on grant.
func (s *Store) SetBanReason(ctx context.Context, userID, code string, detail any) error {
	raw, err := json.Marshal(detail)
	if err != nil {
		return fmt.Errorf("ban reason detail: %w", err)
	}
	if _, err := s.pool.Exec(ctx,
		`UPDATE users SET ban_reason_code = $2, ban_reason_detail = $3 WHERE id = $1`,
		userID, code, string(raw)); err != nil {
		return fmt.Errorf("set ban reason: %w", err)
	}
	return nil
}

// ClearBanReason drops the ban tag on release/grant. The appeal rows
// keep their codes forever: history must not be rewritten.
func (s *Store) ClearBanReason(ctx context.Context, userID string) error {
	if _, err := s.pool.Exec(ctx,
		`UPDATE users SET ban_reason_code = NULL, ban_reason_detail = '{}' WHERE id = $1`,
		userID); err != nil {
		return fmt.Errorf("clear ban reason: %w", err)
	}
	return nil
}

// BanReason reads the account's current ban code ("" when not banned
// or untagged).
func (s *Store) BanReason(ctx context.Context, userID string) (string, error) {
	var code *string
	err := s.pool.QueryRow(ctx,
		`SELECT ban_reason_code FROM users WHERE id = $1`, userID).Scan(&code)
	if err != nil {
		return "", fmt.Errorf("ban reason: %w", err)
	}
	if code == nil {
		return "", nil
	}
	return *code, nil
}

// CaseMemberFamilies returns the signal families a user joined a wave
// case with. Used to refine wave-ban codes past "other".
func (s *Store) CaseMemberFamilies(ctx context.Context, caseID, userID string) ([]string, error) {
	var fams []string
	err := s.pool.QueryRow(ctx,
		`SELECT families FROM enforcement_case_members WHERE case_id = $1 AND user_id = $2`,
		caseID, userID).Scan(&fams)
	if err != nil {
		return nil, fmt.Errorf("case member families: %w", err)
	}
	if fams == nil {
		fams = []string{}
	}
	return fams, nil
}

// PriorDecidedAppeals counts terminal (granted/denied) appeals under
// one reason code. Repeat offenders lose express eligibility.
func (s *Store) PriorDecidedAppeals(ctx context.Context, userID, code string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM account_appeals
		  WHERE user_id = $1 AND reason_code = $2 AND status IN ('granted','denied')`,
		userID, code).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("prior decided appeals: %w", err)
	}
	return n, nil
}

// ClassifySuspension maps a suspension to (reason code, flow) in one
// call so both suspend lanes stay identical. Unknown reasons and all
// refinement misses land on ("other", "human"): automation is opt-in
// per code, never the default.
func (s *Store) ClassifySuspension(ctx context.Context, userID, reason, caseID string) (string, string) {
	code := BanReasonCodeFor(reason)
	if code == BanOther && strings.TrimSpace(caseID) != "" {
		if fams, err := s.CaseMemberFamilies(ctx, caseID, userID); err == nil {
			code = BanReasonCodeForFamilies(fams)
		}
	}
	flow := "human"
	if n, err := s.PriorDecidedAppeals(ctx, userID, code); err == nil && ExpressEligible(code, n) {
		flow = "express"
	}
	return code, flow
}

// SetAppealFlow moves an appeal between lanes and records step state
// (express flows track their progress here as JSON).
func (s *Store) SetAppealFlow(ctx context.Context, appealID, flow string, state any) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return fmt.Errorf("appeal flow state: %w", err)
	}
	if flow != "express" {
		flow = "human"
	}
	if _, err := s.pool.Exec(ctx,
		`UPDATE account_appeals SET flow = $2, flow_state = $3 WHERE id = $1`,
		appealID, flow, string(raw)); err != nil {
		return fmt.Errorf("set appeal flow: %w", err)
	}
	return nil
}

// SetAppealVerdict records an automated verdict (model scores, margins,
// thresholds) for audit. Human verdicts keep using UpdateAppealStatus.
func (s *Store) SetAppealVerdict(ctx context.Context, appealID string, verdict any) error {
	raw, err := json.Marshal(verdict)
	if err != nil {
		return fmt.Errorf("appeal verdict: %w", err)
	}
	if _, err := s.pool.Exec(ctx,
		`UPDATE account_appeals SET auto_verdict = $2 WHERE id = $1`,
		appealID, string(raw)); err != nil {
		return fmt.Errorf("set appeal verdict: %w", err)
	}
	return nil
}

// AppealCooldownDone reports whether an appeal receipt is at least
// cooldownHours old. Express spam release requires the account to sit
// out a full day first; the receipt is filed at suspend time, so its
// age is the ban's age.
func (s *Store) AppealCooldownDone(ctx context.Context, appealID string, cooldownHours int) (bool, error) {
	var done bool
	err := s.pool.QueryRow(ctx,
		`SELECT created_at < now() - make_interval(hours => $2)
		   FROM account_appeals WHERE id = $1`, appealID, cooldownHours).Scan(&done)
	if err != nil {
		return false, fmt.Errorf("appeal cooldown: %w", err)
	}
	return done, nil
}

// AutoGrantedSince counts automated grants in the trailing window.
// The express tripwire freezes automation when the rate spikes.
func (s *Store) AutoGrantedSince(ctx context.Context, hours int) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM account_appeals
		  WHERE status = 'granted' AND reviewed_by IS NULL
		    AND reviewed_at > now() - make_interval(hours => $1)`, hours).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("auto granted since: %w", err)
	}
	return n, nil
}
