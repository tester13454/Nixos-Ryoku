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

const policyTerms = `Terms of Service (v2026.1)

1. Eligibility. You must be 18 or older to use this service. You confirm
your age when you create your account.
2. Your account. You are responsible for activity on your account. Do not
share credentials. We may ask you to re-confirm your password before
destructive actions such as data deletion.
3. Acceptable use. Automated abuse — mass account creation, rate-limit
evasion, ad-reward fraud, scraping — breaches these terms, as does using
the service to break the law or to harm others.
4. Enforcement. Breaches may lead to limited features, suspended earning,
or suspended or terminated accounts. Automated systems may take
preliminary action (including temporary suspension); final decisions and
appeals are reviewed by a person. Appeals can be filed from your account
at any time.
5. Coins and tiers. Coins pay for premium inference and have no cash
value, are non-transferable, and expire never — but they can be removed
if granted by abuse. Paid tiers, where offered, are billed by the payment
provider under their terms.
6. Changes. Material changes to these terms are versioned here. Continued
use after a new version is published constitutes acceptance.`

const policyPrivacy = `Privacy Policy (v2026.1)

1. What we hold. Your account (email, display name, preferences), your
conversations and messages, memory cards you keep, your coin ledger, and
support and moderation records (consent choices, risk scores, strikes,
appeals).
2. Device and safety telemetry. To keep the service fast, prevent fraud,
and enforce the age and abuse rules above, we process technical device
metrics: hardware class, browser environment, screen class, timezone,
language, and salted, rotating network identifiers. Raw network addresses
are never stored; salted hashes rotate daily.
3. Model improvement. Outside the EU and UK, de-identified copies of
conversations and ratings may be used to improve models unless you turn
this off in Privacy settings. In the EU and UK it stays off unless you
turn it on. Personal details are stripped first; memory cards are never
included. Turning it off takes effect immediately and never limits features.
4. Your rights. Download everything we hold about you, or ask us to erase
it, from Privacy settings at any time. Erasure covers conversations,
memories, ledger history, and training copies including rotated windows.
5. Retention. Operational records (ledger, moderation and appeal trails)
are kept while the account exists and as required by law; erased on
verified deletion request except where retention is legally required.`

const policyAUP = `Acceptable Use Policy (v2026.1)

1. Do not automate abuse: no mass account creation, no credential
stuffing, no rate-limit evasion, no ad-reward or coin fraud, no scraping
other users' content.
2. Do not misrepresent your age. Under-18 use is not permitted; accounts
found to belong to minors are suspended, with appeal.
3. Do not use the service for unlawful activity, harassment, or content
that exploits others.
4. Strikes and suspension. Confirmed breaches add strikes to an account.
Three corroborated strikes suspend it: sessions revoked, earning blocked,
device and network identifiers retained to prevent re-registration abuse.
Suspended users may appeal from their account; appeals are reviewed by a
person. While enforcement tooling improves, preliminary automated actions
are logged and reversible.
5. Evasion — new accounts to dodge a suspension or blacklist — is itself a
breach and extends the original enforcement.`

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
