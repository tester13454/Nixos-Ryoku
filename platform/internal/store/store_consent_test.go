package store

import (
	"context"
	"errors"
	"testing"

	"github.com/mst/charplatform/internal/domain"
)

// Consent must be recorded, never inferred. A new account has to be ineligible,
// because the alternative -- defaulting to "yes" and treating opt-out as the
// exceptional case -- is the arrangement the plan rejects.
func TestNewAccountHasNotConsented(t *testing.T) {
	s := testStore(t)
	uid := seedUser(t, s)
	u, err := s.UserByID(context.Background(), uid)
	if err != nil {
		t.Fatal(err)
	}
	if u.ConsentTraining {
		t.Fatal("a seeded account reported consent without agreeing")
	}
	if u.ConsentVersion != nil {
		t.Fatalf("consent version was set without agreement: %v", *u.ConsentVersion)
	}
	if ok, why := TrainingEligible(u); ok {
		t.Fatalf("a fresh account is training-eligible (%s)", why)
	}
}

// Granting records the version that was agreed to, and only the current one:
// consent to an unstated notice is not consent.
func TestSetConsentRecordsTheVersion(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	uid := seedUser(t, s)

	if err := s.SetConsent(ctx, uid, true, ""); err != nil {
		t.Fatalf("grant: %v", err)
	}
	u, err := s.UserByID(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	if !u.ConsentTraining {
		t.Fatal("consent did not persist")
	}
	if u.ConsentVersion == nil || *u.ConsentVersion != CurrentConsentVersion {
		t.Fatalf("consent version = %v, want %q", u.ConsentVersion, CurrentConsentVersion)
	}
	if u.ConsentAt == nil {
		t.Fatal("consent has no timestamp")
	}

	if err := s.SetConsent(ctx, uid, true, "some-older-notice"); !errors.Is(err, ErrUnknownConsentVersion) {
		t.Fatalf("an unknown notice version was accepted: %v", err)
	}
}

// Withdrawal has to clear the timestamp too. A consent_at left behind keeps
// implying a live agreement, which is precisely the record that becomes a
// compliance finding later.
func TestWithdrawingClearsTheTimestamp(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	uid := seedUser(t, s)

	if err := s.SetConsent(ctx, uid, true, CurrentConsentVersion); err != nil {
		t.Fatal(err)
	}
	if err := s.SetConsent(ctx, uid, false, ""); err != nil {
		t.Fatal(err)
	}
	u, err := s.UserByID(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	if u.ConsentTraining || u.ConsentVersion != nil || u.ConsentAt != nil {
		t.Fatalf("withdrawal left residue: training=%v version=%v at=%v",
			u.ConsentTraining, u.ConsentVersion, u.ConsentAt)
	}
}

// Eligibility is a conjunction, and each term has to be able to exclude on its
// own -- otherwise any one satisfied term can admit a row that should not be
// trained on.
func TestTrainingEligibilityRequiresEveryCondition(t *testing.T) {
	base := func() *domain.User {
		return &domain.User{
			ConsentTraining: true,
			ConsentVersion:  strPtr(CurrentConsentVersion),
			AgeVerified:     true,
			Tier:            domain.TierFree,
		}
	}
	if ok, why := TrainingEligible(base()); !ok {
		t.Fatalf("a fully consenting free account is ineligible: %s", why)
	}

	noConsent := base()
	noConsent.ConsentTraining = false
	if ok, _ := TrainingEligible(noConsent); ok {
		t.Error("an account without consent is eligible")
	}

	noAge := base()
	noAge.AgeVerified = false
	if ok, _ := TrainingEligible(noAge); ok {
		t.Error("an unverified-age account is eligible; the plan excludes them entirely")
	}

	for _, tier := range []domain.Tier{domain.TierPower, domain.TierTemporal} {
		paid := base()
		paid.Tier = tier
		if ok, _ := TrainingEligible(paid); ok {
			t.Errorf("tier %s is eligible; it promises its data is not used for training", tier)
		}
	}

	// A flag without a notice version is a half-written consent and must not pass.
	half := base()
	half.ConsentVersion = nil
	if ok, _ := TrainingEligible(half); ok {
		t.Error("consent without a recorded notice version was treated as valid")
	}
}

func TestRegionAndAgeAreRecorded(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	uid := seedUser(t, s)

	if err := s.SetRegion(ctx, uid, " gb "); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAgeVerified(ctx, uid, true); err != nil {
		t.Fatal(err)
	}
	u, err := s.UserByID(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	if u.Region != "GB" {
		t.Fatalf("region = %q, want normalised GB", u.Region)
	}
	if !u.AgeVerified {
		t.Fatal("age confirmation did not persist")
	}
}

// The consent columns must survive a round trip through every read path, not
// just the one that was written. They were added to the account after the fact
// and a column missing from the session lookup would read as "never consented"
// for a signed-in user who had agreed.
func TestConsentSurvivesEveryReadPath(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	uid := seedUser(t, s)
	if err := s.SetConsent(ctx, uid, true, CurrentConsentVersion); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAgeVerified(ctx, uid, true); err != nil {
		t.Fatal(err)
	}

	byID, err := s.UserByID(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	byEmail, err := s.UserByEmail(ctx, byID.Email)
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]*domain.User{"UserByID": byID, "UserByEmail": byEmail} {
		if !got.ConsentTraining || got.ConsentVersion == nil || !got.AgeVerified {
			t.Errorf("%s lost consent state: training=%v version=%v age=%v",
				name, got.ConsentTraining, got.ConsentVersion, got.AgeVerified)
		}
	}
}
