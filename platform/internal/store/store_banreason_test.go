package store

import (
	"context"
	"testing"
)

func TestBanReasonCodeFor(t *testing.T) {
	cases := []struct{ reason, want string }{
		{"underage_self_report", BanMinor},
		{"underage_self_report:signup", BanMinor},
		{"age_hold_expired", BanMinor},
		{"age_hold_upheld:reviewer-1", BanMinor},
		{"enforcement_wave:550e8400-e29b-11d4-a716-446655440000", BanOther},
		{"ban_evasion_linked", BanEvasion},
		{"payment_fraud_ring", BanFraud},
		{"coin_farm_cluster", BanFraud},
		{"chat_spam_burst", BanSpam},
		{"harassment_targeted", BanHarassment},
		{"automation_machine_cadence", BanAutomation},
		{"", BanOther},
		{"something entirely new", BanOther},
	}
	for _, c := range cases {
		if got := BanReasonCodeFor(c.reason); got != c.want {
			t.Errorf("BanReasonCodeFor(%q) = %q, want %q", c.reason, got, c.want)
		}
	}
}

func TestExpressEligible(t *testing.T) {
	if !ExpressEligible(BanMinor, 0) {
		t.Error("first minor must express")
	}
	if ExpressEligible(BanMinor, 1) {
		t.Error("repeat minor must not express")
	}
	if !ExpressEligible(BanSpam, 0) || !ExpressEligible(BanAutomation, 0) {
		t.Error("first spam/automation must express")
	}
	if ExpressEligible(BanSpam, 2) {
		t.Error("repeat spam must not express")
	}
	for _, code := range []string{BanFraud, BanEvasion, BanHarassment, BanOther, ""} {
		if ExpressEligible(code, 0) {
			t.Errorf("code %q must never express", code)
		}
	}
}

func TestBanReasonLifecycle(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	u := seedUser(t, s)

	if code, err := s.BanReason(ctx, u); err != nil || code != "" {
		t.Fatalf("fresh user ban code = %q, %v; want empty", code, err)
	}
	if err := s.SetBanReason(ctx, u, BanMinor, map[string]any{"reason": "age_hold_expired"}); err != nil {
		t.Fatalf("set ban reason: %v", err)
	}
	if code, err := s.BanReason(ctx, u); err != nil || code != BanMinor {
		t.Fatalf("ban code = %q, %v; want minor", code, err)
	}

	id, err := s.RecordAppealWithRef(ctx, u, nil, nil, BanMinor, "express")
	if err != nil {
		t.Fatalf("record appeal: %v", err)
	}
	a, err := s.AppealByID(ctx, id)
	if err != nil {
		t.Fatalf("appeal by id: %v", err)
	}
	if a.ReasonCode != BanMinor || a.Flow != "express" {
		t.Fatalf("appeal routing = %q/%q, want minor/express", a.ReasonCode, a.Flow)
	}

	// One decided appeal under the same code kills express eligibility.
	rev := seedUser(t, s)
	if err := s.UpdateAppealStatus(ctx, id, "denied", rev, "review"); err != nil {
		t.Fatalf("deny: %v", err)
	}
	if n, err := s.PriorDecidedAppeals(ctx, u, BanMinor); err != nil || n != 1 {
		t.Fatalf("priors = %d, %v; want 1", n, err)
	}
	if code, flow := s.ClassifySuspension(ctx, u, "age_hold_expired", ""); code != BanMinor || flow != "human" {
		t.Fatalf("repeat minor classifies %q/%q, want minor/human", code, flow)
	}

	if err := s.ClearBanReason(ctx, u); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if code, _ := s.BanReason(ctx, u); code != "" {
		t.Fatalf("code after clear = %q, want empty", code)
	}
	// History rows keep their codes.
	a2, _ := s.AppealByID(ctx, id)
	if a2.ReasonCode != BanMinor {
		t.Fatalf("history code = %q, want minor", a2.ReasonCode)
	}
}

func TestClassifySuspensionWaveRefinement(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	u := seedUser(t, s)

	// First-offense underage reason: minor + express, no case needed.
	if code, flow := s.ClassifySuspension(ctx, u, "underage_self_report:signup", ""); code != BanMinor || flow != "express" {
		t.Fatalf("got %q/%q, want minor/express", code, flow)
	}

	// Wave reason alone: other + human.
	wave := "enforcement_wave:550e8400-e29b-11d4-a716-446655440000"
	if code, flow := s.ClassifySuspension(ctx, u, wave, ""); code != BanOther || flow != "human" {
		t.Fatalf("got %q/%q, want other/human", code, flow)
	}

	// Same wave reason with an age-family case membership refines to minor.
	caseID, err := s.OpenCase(ctx, u, 70, []string{"age"})
	if err != nil {
		t.Fatalf("open case: %v", err)
	}
	if err := s.AddCaseMember(ctx, caseID, u, 70, []string{"age"}); err != nil {
		t.Fatalf("add member: %v", err)
	}
	if code, flow := s.ClassifySuspension(ctx, u, wave, caseID); code != BanMinor || flow != "express" {
		t.Fatalf("got %q/%q, want minor/express", code, flow)
	}

	// Device-only families stay human-lane: linkage is evidence, not offense.
	u2 := seedUser(t, s)
	case2, _ := s.OpenCase(ctx, u2, 70, []string{"device"})
	_ = s.AddCaseMember(ctx, case2, u2, 70, []string{"device", "velocity"})
	if code, flow := s.ClassifySuspension(ctx, u2, wave, case2); code != BanOther || flow != "human" {
		t.Fatalf("got %q/%q, want other/human", code, flow)
	}
}
