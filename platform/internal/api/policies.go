package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/store"
)

// Legal policies: Terms of Service, Privacy Policy, Acceptable Use Policy.
//
// Canonical texts live here, served to every client, because the version a
// user agrees to must be byte-identical to what they were shown. No
// per-render paraphrasing, no client-side copies: a "summary" that differs
// per visit cannot be evidence of anything. The typewriter reveal in the
// Legal tab animates over exactly these strings.

// CurrentPolicyVersion names the text set below. Single source of truth
// is store.PolicyVersion (the facade cannot import this package back);
// the alias keeps call sites readable.
const CurrentPolicyVersion = store.PolicyVersion

const policyTerms = `Terms of Service (v2026.2)

1. Eligibility. You must be 18 or older to use this service. You confirm
your age when you create your account, and that confirmation cannot be
withdrawn. Accounts found to belong to minors are suspended, with appeal.
2. Your account. You are responsible for activity on your account. Do not
share credentials. Keep the email address on your account reachable: it
is how we contact you about data requests and enforcement reviews.
3. Accepting these terms. Creating an account requires checking the
acceptance box, which records the version shown here and the time. The
current version is always readable in Settings under Legal.
4. Acceptable use. Automated abuse — mass account creation, rate-limit
evasion, ad-reward fraud, scraping — breaches these terms, as does using
the service to break the law, harass others, misrepresent your age, or
create new accounts to evade an enforcement action.
5. Enforcement. Breaches may lead to limited features, suspended earning,
or suspended or terminated accounts. Strikes accumulate per account, and
corroborated repeat breaches suspend it: sessions are revoked and
device and network identifiers may be retained to prevent
re-registration abuse. Automated systems may take preliminary action
(including temporary suspension); final decisions and appeals are
reviewed by a person. Appeals can be filed from your account at any time.
6. Password step-up. Destructive actions such as data deletion ask you
to re-confirm your password first.
7. Coins and tiers. Coins pay for premium models, group chats, and
turns past your daily allowance. They have no cash value, are
non-transferable, and never expire — but coins granted by abuse can be
removed. Paid tiers and coin purchases, where offered, are billed by the
payment provider under their terms.
8. Availability. The service is provided as-is, without uptime or
performance guarantees. Features, limits, and pricing may change.
9. Changes. Material changes to these terms are versioned here. Continued
use after a new version is published constitutes acceptance.`

const policyPrivacy = `Privacy Policy (v2026.2)

1. What we hold. Your account (email, display name, preferences, policy
and consent choices with their versions and timestamps), your
conversations and messages, memory cards you keep, your coin ledger, and
support and moderation records (risk scores, strikes, appeals, device
and network abuse signals).
2. Device and safety telemetry. To keep the service fast, prevent fraud,
and enforce the age and abuse rules above, we process technical device
metrics: hardware class, browser environment, screen class, timezone,
language, and salted, rotating network identifiers. Raw network addresses
are never stored; salted hashes rotate daily. New accounts additionally
pass a one-time automated device check before coin earning unlocks.
3. Model improvement. Outside the EU and UK, de-identified copies of
conversations and ratings may be used to train and evaluate our models
unless you turn this off in Privacy settings. In the EU and the UK it
stays off unless you turn it on. Personal details are stripped first,
and memory cards are never included. Turning it off takes effect
immediately and never limits features. Under-18 accounts are never used
for training under any setting.
4. Your rights. Download everything we hold about you, or ask us to erase
it, from Privacy settings at any time. Erasure covers conversations,
memories, ledger history, telemetry tied to the account, and training
copies including rotated windows. We reply to the email address on the
account when a queued request completes.
5. Retention. Operational records (ledger, moderation, appeal and consent
trails) are kept while the account exists and as required by law; erased
on verified deletion request except where retention is legally required.
Abuse-prevention identifiers for suspended accounts may be retained to
prevent re-registration abuse.
6. Infrastructure. Traffic is served over private networking and public
tunnels operated for this service; free-coin rewards route through the
sponsor link provider, which sees the standard connection metadata any
visited site sees.`

const policyAUP = `Acceptable Use Policy (v2026.2)

1. Do not automate abuse: no mass account creation, no credential
stuffing, no rate-limit evasion, no ad-reward or coin fraud, no scraping
other users' content, no tools that skip sponsor or verification steps.
2. Do not misrepresent your age. Under-18 use is not permitted; accounts
found to belong to minors are suspended, with appeal. Claiming to be a
minor in your username, display name, or profile counts as a
self-declaration.
3. Do not use the service for unlawful activity, harassment, hate,
impersonation, spam, or content that exploits others. Do not probe other
users' accounts, sessions, or private content, including through
identifier guessing.
4. Strikes and suspension. Confirmed breaches add strikes to an account.
Three corroborated strikes suspend it: login refused, sessions revoked,
earning blocked, and device and network identifiers retained to prevent
re-registration abuse. Suspended users may appeal from their account;
appeals are reviewed by a person. While enforcement tooling improves,
preliminary automated actions are logged and reversible.
5. Evasion — new accounts to dodge a suspension or blacklist — is itself a
breach and extends the original enforcement.
6. Free-coin rewards require completing the sponsor flow fairly: blockers
or automation that skip it forfeit the reward and may draw strikes.`

type policiesResponse struct {
	Version string `json:"version"`
	Terms   string `json:"terms"`
	Privacy string `json:"privacy"`
	AUP     string `json:"aup"`
	// Agreed reports this account's own audit trail: when it agreed and
	// to which version. Nulls mean the account predates the gate.
	AgreedAt *string `json:"agreed_at,omitempty"`
	AgreedV  *string `json:"agreed_version,omitempty"`
}

// handleGetPolicies serves the canonical legal texts. Clients must render
// these verbatim: any summary shown alongside must be labeled as such and
// must never substitute for the text in an agreement record.
func (s *Server) handleGetPolicies(w http.ResponseWriter, r *http.Request, u *domain.User) {
	resp := policiesResponse{
		Version: CurrentPolicyVersion,
		Terms:   policyTerms,
		Privacy: policyPrivacy,
		AUP:     policyAUP,
	}
	if u.TosAgreedAt != nil {
		t := u.TosAgreedAt.UTC().Format(time.RFC3339)
		resp.AgreedAt = &t
	}
	resp.AgreedV = u.PolicyVersion
	writeJSON(w, http.StatusOK, resp)
}

// handleAcknowledgePolicies stamps the agreement for accounts that predate
// the signup gate (or any account missing it). One-way and idempotent:
// re-acknowledging refreshes nothing, and there is no endpoint that
// clears it.
func (s *Server) handleAcknowledgePolicies(w http.ResponseWriter, r *http.Request, u *domain.User) {
	if err := s.store.SetPolicyAgreed(r.Context(), u.ID, CurrentPolicyVersion, time.Now().UTC()); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			openAIErr(w, http.StatusNotFound, "no such account", "invalid_request_error")
			return
		}
		s.log.Error("policy acknowledge", "err", err)
		openAIErr(w, http.StatusInternalServerError, "could not record agreement", "server_error")
		return
	}
	fresh, err := s.store.UserByID(r.Context(), u.ID)
	if err != nil {
		openAIErr(w, http.StatusInternalServerError, "could not reload account", "server_error")
		return
	}
	s.handleGetPolicies(w, r, fresh)
}
