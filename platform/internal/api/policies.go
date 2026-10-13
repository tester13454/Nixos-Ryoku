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

const policyTerms = `Terms of Service (v2026.12)

These Terms of Service ("Terms") govern your access to and use of the
Dramatis character-conversation service, including its web application,
application programming interfaces, compatibility endpoints, and any
related features, tools, or documentation (collectively, the "Service").
The Service is operated by the Dramatis project operator ("Dramatis",
"we", "us", or "our"). By creating an account, accessing, or using the
Service, you agree to be bound by these Terms and by the policies
expressly incorporated into them: the Privacy Policy and the Acceptable
Use Policy, each published at the same version alongside these Terms.

Please read these Terms carefully. The sections governing eligibility,
enforcement, virtual currency, and limitation of liability are
particularly important.

1. Definitions. "Account" means a single registration on the Service.
"Content" means the material you submit to or generate through the
Service, including text, character definitions, conversation
transcripts, memory cards, ratings, feedback, and profile fields.
"Coins" means the virtual unit described in section 13. "Policies"
means the Privacy Policy, the Acceptable Use Policy, and any additional
operational policy we publish at the current version.
2. Eligibility and age. You must be at least 18 years old to create or
use an Account. Age is confirmed once at registration, and that
confirmation cannot be withdrawn: there is no state in which a
confirmed adult account becomes unverified again. Accounts found to
belong to minors are suspended, with appeal. Where automated signals
indicate an Account may belong to a minor but do not yet confirm it,
the Account is placed on an escalated age hold instead of being
suspended: coin earning and creating new bots are frozen, while
reading, chatting, and appeals stay open. A held Account is placed
under heavier monitoring — larger samples of its activity are scored
every pass for age and authorship signals — and its case joins the
human review queue. A reviewer either releases the hold (restrictions
lifted) or converts it to a suspension, which carries the normal
appeal. A hold no reviewer reaches within 7 days suspends
automatically, and that suspension is appealable like any other.
Statements declaring that
the owner of an Account is under 18, made on account-level surfaces
such as usernames or display names, are treated as self-declarations
under the Acceptable Use Policy. You may not misrepresent your age or
use any technique to circumvent the age requirement. This is a hard
boundary that extends to roleplay: an adult must not adopt a minor
persona in conversation, and roleplaying as a person under 18 is a
violation regardless of framing. Statements in conversation that
declare the speaker is under 18, made in the speaker's own voice,
trigger the same age-hold regime described above as account-surface
declarations do.
3. Accounts and registration. You must provide a reachable email
address when registering; it is the address to which we send
notifications about data requests, enforcement reviews, and appeals.
You are responsible for all activity that occurs under your Account,
for keeping your credentials confidential, and for choosing a secure
password. One person owns one Account: you may not share, sell, rent,
or otherwise transfer your Account to another person. We may refuse or
revoke a registration that violates these Terms.
4. Accepting these terms. Registration requires expressly checking the
acceptance box; doing so records the version of these Terms that was
shown to you and the exact time of acceptance. Accounts that predate a
policy version may record their agreement to the current version from
the Legal tab in Settings, which records the same version and time.
That agreement record is the authoritative evidence of acceptance.
The current version of every Policy is always readable in Settings
under Legal, without charge and without an Account being required to
read it beyond authentication.
5. Nature of the Service; generated content. Conversations on the
Service are produced by artificial intelligence models in response to
your prompts. Characters are fictional; their utterances are generated
statistically and may be inaccurate, inconsistent, offensive, or
unsuitable for any particular purpose. Nothing generated by the
Service constitutes professional medical, legal, financial, or other
licensed advice, and you should not rely on it as such. You are solely
responsible for how you use generated content. The ordinary handling
of your conversations, including any use for model improvement, is
described in the Privacy Policy and controlled by your consent
choices there.
6. Your content. You retain ownership of your Content. You grant us a
limited, non-exclusive license to store, reproduce, and process your
Content as technically necessary to operate, secure, and back up the
Service, and — solely where you have enabled model-improvement
consent — to use de-identified copies of it to train and evaluate our
models as described in the Privacy Policy. You represent that your
Content does not infringe the rights of any person and does not
violate the Acceptable Use Policy. We may remove Content that
breaches those rules.
7. License to you. We grant you a personal, non-exclusive,
non-transferable, revocable license to access and use the Service for
your own personal, non-commercial purposes, in accordance with these
Terms. You may not resell access, scrape the Service, build a
competing dataset from it, or use the Service on behalf of a
commercial offering without our prior written permission.
Compatibility clients that interact through the published API within
its limits are permitted.
8. Acceptable use. The Acceptable Use Policy at the current version
forms part of these Terms. Automated abuse — mass account creation,
credential stuffing, rate-limit evasion, ad-reward fraud, and
scraping — breaches these Terms, as does using the Service to break
the law, harass others, misrepresent your age, probe other users'
accounts, or create new accounts to evade an enforcement action.
9. Enforcement, strikes, and suspension. We apply enforcement
graduated to the seriousness and persistence of a breach: feature
limits, suspended earning, suspended Accounts, and terminated
Accounts. Strikes accumulate per Account, and suspension follows
corroborated repeat breaches — strikes must span more than one signal
before suspension, so a single misfiring check repeated three times is
treated as one mistake, not three. When an Account is suspended, its
sessions are revoked, earning is blocked, and device and network
identifiers may be retained to prevent re-registration abuse.
Automated systems may take preliminary action, including temporary
suspension; final decisions and every appeal are reviewed by a
person.
10. Appeals. You may file an appeal from your Account at any time
while it exists. Appeals are reviewed by a person, not by automated
systems, and an appeal may lead to reinstatement in whole or in part.
We will communicate the outcome to the verified email address on the Account.
Unverified addresses receive the outcome in the Service interface only.
If an appeal is denied, the decision of that review is final under
this process; the avenue that remains is the dispute mechanism in
section 25.
11. Evasion of enforcement. Creating new accounts, using new devices or
network positions, or applying other techniques to dodge an active
enforcement action is itself a breach of these Terms and extends the
original enforcement. Detection of evasion may use the retained
device and network identifiers described in the Privacy Policy.
12. Account security and password step-up. Do not share your password
with anyone; we will never ask for it outside the Service's own
sign-in and step-up prompts. Destructive actions — including
requesting erasure of your data — ask you to re-confirm your password
first, and that check answers only whether the password matches your
Account. If you believe your Account has been compromised, change
your password and contact us through the channels in section 28.
13. Coins. Coins are a virtual unit that pay for premium models, group
chats, turns past your daily allowance, and premium features offered
in the Premium settings — currently steering style packs that shape
how characters write (scene detail, stakes, register) on top of each
character's own card. Coins have no cash value,
are non-transferable, and never expire — but coins granted by abuse
can be removed. The coin ledger is append-only: corrections are
recorded as new rows rather than edits, so the balance shown in the
Service, together with its ledger, is the authoritative record of
your balance.
14. Paid tiers and purchases. Paid tiers and coin purchases, where
offered, are billed by the payment provider under the provider's
terms, and their processing of payment information is governed by the
provider's privacy terms. Tier benefits, pricing, and limits may
change as described in section 19. Purchases are final except where
refund is required by applicable law.
15. Sponsor-linked rewards. Free coins are granted for completing a
sponsor flow fairly: one genuine visit, one impression, no blockers
and no automation. Tools or configurations that skip, simulate, or
interfere with the flow forfeit the reward and may draw strikes under
the Acceptable Use Policy. The sponsor provider sees the standard
connection metadata that any visited site sees, as described in the
Privacy Policy.
16. Model improvement participation. Outside the European Union and
the United Kingdom, de-identified copies of conversations and ratings
may be used to train and evaluate our models unless you turn the
collection off in Privacy settings; in the European Union and the
United Kingdom it stays off unless you turn it on. Participation is
optional, is never a condition of access, takes effect and withdraws
immediately, and never limits what your Account can do. Under-18
Accounts are never used for training under any setting. The Privacy
Policy governs the details.
17. Your data rights. You can download everything we hold about your
Account, or ask us to erase it, from Privacy settings at any time.
Erasure covers conversations, memories, ledger history, telemetry
tied to the Account, and training copies, including copies in rotated
pseudonym windows. Some operational records are retained where
legally required; the Privacy Policy lists them.
18. Third-party services. The Service routes free-coin rewards through
a sponsor link provider and, where offered, payments through a
payment provider. Those parties operate under their own terms and
privacy policies. We are not responsible for third-party practices
outside the Service.
19. Availability and changes to the Service. The Service is provided
as-is, without uptime or performance guarantees. We may add, modify,
limit, or discontinue features, limits, pricing, and tiers. Material
reductions affecting paid tiers will be communicated through the
Service or the email on your Account.
20. Disclaimers. The Service is provided "as is" and "as available",
without warranties of any kind, express or implied, including
warranties of merchantability, fitness for a particular purpose,
non-infringement, and accuracy of generated output. We do not
warrant that the Service will be uninterrupted, timely, secure, or
error-free, or that generated content will be appropriate for any
purpose.
21. Limitation of liability. To the maximum extent permitted by law,
neither Dramatis nor its operators will be liable for any indirect,
incidental, special, consequential, or punitive damages, or for lost
profits, lost data, or emotional distress arising from fictional
generated content, even if advised of the possibility. Our aggregate
liability for all claims relating to the Service is limited to the
amounts you actually paid to us in the twelve months preceding the
claim. Nothing in these Terms excludes liability that cannot be
excluded by law.
22. Indemnification. You agree to indemnify and hold harmless Dramatis
and its operators from claims, damages, and reasonable costs arising
from your Content, your breach of these Terms or of the Policies, or
your violation of any law or the rights of another person.
23. Suspension and termination. You may stop using the Service at any
time and may request erasure of your data under section 17. We may
suspend or terminate an Account for breach as described in section 9.
Sections 13, 17, and 20 through 27 survive suspension, termination,
and the end of your use of the Service.
24. Changes to these terms. Material changes to these Terms are
published as a new version in the Service and are readable in
Settings under Legal. Continued use after a new version is published
constitutes acceptance of that version; if you disagree, stop using
the Service and exercise your data rights under section 17.
25. Governing law and disputes. These Terms are governed by the laws
of the jurisdiction in which the Service operator is established,
without regard to conflict-of-laws rules. Before any formal
proceeding, you agree to contact us first and attempt good-faith
resolution for thirty days; nothing here prevents either party from
seeking urgent injunctive relief, or you from using a small-claims
forum where applicable.
26. Severability and waiver. If a provision of these Terms is held
unenforceable, it is severed and the remainder continues in force.
Our failure to enforce a provision is not a waiver of it, and any
waiver must be express to be effective.
27. Assignment. You may not assign these Terms or your Account. We may
assign or transfer them as part of a reorganization, acquisition, or
transfer of the Service, with notice to the email on your Account.
28. Contact. Questions about these Terms can be raised through the
Service's support and appeal channels or the contact address shown in
the Legal tab. Privacy questions are answered in the Privacy Policy.
29. Service features. The Service offers character conversations,
memory cards, character import, group chats, subscription tiers, and
free-coin rewards. Feature-specific rules — what the memory worker
extracts, what import accepts, how group chats are metered — are
described in the Service's interface and, where they involve data,
in the Privacy Policy. Feature descriptions in the interface are
informative; where they conflict with these Terms or the Policies,
the Terms and Policies govern.
30. Fair use and technical limits. Rate limits, daily turn
allowances, prompt-window ceilings, and model-availability windows
exist so that one Account cannot degrade the Service for everyone.
Working around them — by automation, by distributing activity across
Accounts, or by otherwise disguising the source of traffic — is a
breach of section 8 and of the Acceptable Use Policy.
31. Errors and corrections. The coin ledger, moderation records, and
policy agreement trails are append-only: when an entry is wrong, the
Service corrects it by recording a new entry rather than rewriting
history. If you believe a record about your Account is mistaken, you
can contest it through the support channels, and the correction, not
the erasure, of the record is what will happen.
32. Fees and taxes. Where you purchase a tier or coins, you are
responsible for any taxes or charges applicable to the transaction
in your jurisdiction, other than taxes on our income. Payment
disputes should be raised with the payment provider first; we may
suspend earning or billing-dependent features while a chargeback is
open.
33. Force majeure. We are not liable for delays or failures in the
Service caused by events beyond our reasonable control —
infrastructure outages, network failures, legal orders, or similar
events — provided we act with reasonable diligence to resume
service.
34. Notices. We communicate with you through the Service's interface
and through the email address on your Account. Keeping that address
reachable is your responsibility, as stated in section 3, and
notices sent to it are considered received when sent. Legal notices
from you to us go through the channels in section 28.
35. Language. These Terms and the Policies are written in English.
Any translated version the Service may offer is provided for
convenience only, and the English text at the current version is
the authoritative one in any conflict.
36. Export controls. You represent that you are not barred from
using the Service under the laws of your jurisdiction, and you will
comply with any applicable export or sanctions rules when using the
Service from abroad.
37. Feedback. If you send us suggestions or feedback, you grant us a
perpetual, royalty-free license to use them to improve the Service
without obligation or attribution. Feedback is not Content, and
submitting it does not create a confidential relationship.
38. Acknowledgment of independence. The Service is an independent
work. Nothing in these Terms creates a partnership, employment, or
agency relationship between you and the Service operator.
39. BYOK unlock. You may supply your own OpenAI-compatible inference
endpoint and API key ("BYOK"). Unlocking BYOK costs 50 coins per
30-day window; the window is extended, not restarted, when you repay
before expiry. Your key is stored encrypted at rest, is never
displayed after you save it, and is validated against your endpoint
before storage; you can delete it at any time, which erases it
immediately. While BYOK is active and your key is present, your
conversation turns are processed by your endpoint and are NOT stored
by us: no transcript, no memory cards, no model-training capture.
The unlock debit itself remains in the coin ledger, because payment
requires an auditable trail. BYOK does not exempt you from any other
term: the Acceptable Use Policy, enforcement, strikes, and this
agreement apply to BYOK usage exactly as they apply to
server-model usage. We do not access your endpoint except to route
the turns you send and to validate the key when you save it.
40. Memory metering. The memory cards you keep are byte-metered per
Account; the current meter is readable from your settings at any
time. Metering records the size of stored memory, not its contents,
and exists to keep storage fair across accounts. The first 50MB per
Account is free; past that, each started 50MB block costs 15 coins
per 30 days, debited automatically with a ledger row you can
inspect, and renewed the same way while you stay over quota.
Partial payment is honored: if your balance covers some but not
all of the blocks you owe, the coins on hand are taken, those
blocks stay covered, and only the uncovered remainder is at risk.
If a renewal finds too few coins, you enter a 72-hour grace:
earning and bot creation keep working, but only your covered
amount (free quota plus paid blocks) is readable, and your
settings show the countdown with a way to earn the coins — which
are taken the moment your balance covers them. Unpaid past 72
hours, memory is trimmed back to your covered amount, oldest
re-derivable summaries first and hand-kept or pinned cards last,
until the meter fits; trimming removes cards and is irreversible,
which is why the grace, the countdown, and the earn prompt come
first. Writes your balance cannot cover are deferred until you top
up — never dropped and never partially stored. This section is the
section 19 notice for that pricing: it takes effect with this
version.
`

const policyPrivacy = `Privacy Policy (v2026.12)

This Privacy Policy describes how Dramatis ("we", "us", "our")
collects, uses, shares, and retains information in connection with the
Dramatis character-conversation service, including its web
application, APIs, and compatibility endpoints (collectively, the
"Service"). It is published at the same version as the Terms of
Service and the Acceptable Use Policy, which incorporate it. The
plain-language summaries shown in the Legal tab of Settings are
presentation only: this text is the agreement that consent and policy
records refer to.

1. Controller and contact. The Service is operated by the Dramatis
project operator, which determines the purposes and means of
processing described here. You can reach us for any privacy matter —
access requests, corrections, complaints, or questions — through the
channels listed in section 24, and we respond to the email address on
your Account.
2. Definitions. "Personal data" means information relating to an
identified or identifiable natural person. "Processing" means any
operation performed on information, including storage, analysis, and
deletion. "De-identification" means removing or transforming personal
details so that the remaining data cannot reasonably be attributed
to you. "Telemetry" means the technical device and network
measurements described in sections 14 and 15.
3. Information you provide to us. When you register and use the
Service we process the information you give us: your email address;
your display name; your country, which is used to place your Account
in the correct geo tier and consent regime; your preferences; your
one-time age confirmation; your policy agreements, recorded with the
version you saw and the time you agreed; your consent choices with
the same versioning; and your Content — conversations, messages,
character definitions, memory cards, ratings, and feedback. If you
contact support or file an appeal, we process what you send us as
part of handling it.
4. Information generated through your use. Using the Service produces
operational records: coin ledger entries (change, resulting balance,
reason, source, and geo tier at the time), subscription state, ad
reward records (reward, completion state, viewable ratio, viewable
seconds, network, and creative identifiers), session records, and
limited request logs kept for security. These records exist so the
Service can function, so rewards and purchases can be honored, and so
abuse can be evidenced rather than alleged.
5. How we use information. We process the information above to:
operate the Service — authentication, conversations, memory
extraction, ledgering, and reward fulfillment; keep it safe — fraud
prevention, device attestation, moderation, strikes, and enforcement
of the age requirement; communicate with you — data requests,
enforcement reviews, and appeal outcomes; comply with legal
obligations; and, only where your consent permits, improve our
models as described in section 8. We do not sell personal data, and
we do not run cross-context behavioral advertising.
6. Legal bases. Where the GDPR or the UK GDPR applies, we process
personal data on the following bases: performance of the contract
between you and us for operating the Service and your Account;
legitimate interests for security, fraud and abuse prevention, and
service improvement, balanced against your rights and expectations;
consent for model improvement and for any optional processing where
consent is required; and compliance with legal obligations. You may
object to processing based on legitimate interests as described in
section 11.
7. Consent architecture. Consent on the Service is unbundled: free
access never depends on granting any optional consent, and no other
action is treated as implying one. Granting and withdrawing are
symmetric in effort, and withdrawal takes effect immediately and
never limits what your Account can do. Every consent and policy
agreement is stored with the version of the text you were shown,
because a choice is only provable if the exact words it responded to
are recorded too.
8. Model improvement and your consent. Outside the European Union and
the United Kingdom, de-identified copies of conversations and ratings
may be used to train and evaluate our models unless you turn the
collection off in Privacy settings; in the European Union and the
United Kingdom it stays off unless you turn it on. Personal details
are stripped before use, memory cards are never included, and
under-18 Accounts are never used for training under any setting.
An eligibility snapshot is recorded in the training store whenever
your consent changes, so the training side can account for its
dataset without ever being able to read the Account database.
Erasure of training copies covers the current and the previous
pseudonym rotation windows, so deleting "my data" cannot silently
leave last month's rows behind.
9. How we share information. We share personal data only with:
infrastructure operators who host and transport the Service under our
instructions; the sponsor link provider, which sees the standard
connection metadata any visited site sees when you choose to pursue a
reward; payment providers, where you make a purchase, who process
payment data under their own terms; and competent authorities where
the law requires or where necessary to protect the rights, property,
or safety of people. We do not sell personal data and we do not
share it for third-party advertising.
10. Data security. We protect the Service with defense in depth:
passwords are stored only as modern password hashes; sessions are
revocable; destructive actions require a password step-up; network
identifiers are stored only as salted hashes with rotating salts; and
device fingerprints live in a separate database keyed by opaque,
one-directional identifiers, with no foreign keys back to Accounts,
so a compromise of one store cannot enumerate the people in the
other. No method of transmission or storage is perfectly secure, and
we make no absolute guarantee, but the design goal is that every
stored identifier is weaker than the data it protects.
11. Your rights and choices. Wherever you live, you can: access and
download your data; ask us to erase it; correct your account
information; withdraw any consent you have granted; and object to
processing based on legitimate interests. Exercising these rights is
free of charge, never requires more than the steps in section 12,
and never limits the features of your Account — electing out of any
optional processing is guaranteed to cost you nothing.
12. Access, export, and erasure. From Privacy settings you can
download everything we hold about your Account as a single JSON
export, or ask us to erase it. Erasure and export are recorded as
queued requests — the record is the receipt — rather than performed
silently, and we reply to the email address on the Account when a
queued request completes. A completed erasure covers conversations,
memories, ledger history, telemetry tied to the Account, and training
copies, including the rotated windows described in section 8. Memory
cards that were retired before the request are erased with the rest.
13. Retention. Account information, Content, and consent and policy
agreement trails are kept while the Account exists. Operational
records — ledger, moderation, strike, and appeal trails — are kept
while the Account exists and for as long as legally required
afterwards. Retired memory cards are kept in retired form for audit
until an erasure request is completed. Abuse-prevention identifiers
bound to suspended Accounts may be retained after suspension so that
suspension cannot be dodged with a fresh registration; this is the
deliberate exception to erasure, and it is limited to the opaque
identifiers described in sections 14, 15, and 38. Section 40
publishes the concrete retention period for each category rather
than leaving "as long as necessary" to be guessed at.
14. Device and safety telemetry. To keep the Service fast, prevent
fraud, and enforce the age and abuse rules, we process technical
device measurements: hardware class and capability estimates, browser
environment characteristics, screen class, timezone, language,
touch capability, and salted, rotating network identifiers. Raw
network addresses are never stored; salted hashes rotate daily, so
nothing long-lived on our side can be replayed into an address.
Device fingerprints are stored in a separate database under opaque,
one-directional identifiers with no join key back to Accounts. The
purpose is narrow: distinguishing a farm of scripted signups from
genuine new players, enforcing the age requirement, and blocking
device-level abuse. Adversarial browser privacy features that
randomize these signals are read as "unknown", never as a violation.
15. Logs, diagnostics, and abuse prevention. New Accounts pass a
one-time automated device check before coin earning unlocks. That
check scores advisory client signals — a timed computational puzzle,
hardware consistency, and comparisons of rendered-canvas output
against fingerprints already banned for abuse — together with
server-computed signals such as signup velocity per salted network
hash. Scores and the names of fired checks are stored with the
verdict (allow, monitor, or soft-ban earning). Blocking always
requires corroboration from hardware-anchored signals, so shared-IP
populations — VPNs, Tor exits, campuses — are not auto-banned by
velocity or uniform fingerprints alone. Moderation observes
account-level surfaces such as usernames and display names for
self-declared minor status; in-character conversation content is
deliberately out of scope for that check, because a regex cannot
tell the player from the part. Strike and appeal records are kept
with reasons so that any suspension can be explained.
16. Cookies and similar technologies. The Service uses only
functionally necessary browser storage: a session token to keep you
signed in, security tokens, and your local interface preferences.
We do not set third-party advertising cookies, we do not participate
in cross-site tracking, and we do not embed third-party analytics
scripts. Clearing site data signs you out and resets preferences;
it does not otherwise affect your Account.
17. Advertising, sponsor attribution, and reward integrity. Free-coin
rewards route through a sponsor flow. The ad slot in the Service is
honest by construction: presence is measured locally and reported
as-is — elapsed time, the share of it the tab spent focused, and
whether the tab is visible now — with no quiz, no score, and no
fabricated engagement events, because inflating eCPM would be fraud
against the sponsor. Reward records retain the reward, completion
state, viewable ratio, viewable seconds, network, and creative
identifiers so that rewards can be honored and fraud can be
evidenced. The sponsor provider sees the standard connection
metadata that any visited site sees; what it does with that data is
governed by its own privacy terms.
18. Third-party services and links. Where the Service links out — to
a sponsor page, a payment provider, or documentation — the destination
party's privacy practices govern once you leave the Service. We
deliberately do not sign in to, scrape, or relay third-party
services on your behalf, and the import feature works only on files
you already possess.
19. International data transfers. The Service is operated on
infrastructure in regions chosen by the operator, and your
information may be processed in countries other than your own. Where
information crosses borders, we apply appropriate safeguards and
limit what is transferred to what the purpose requires. Residents of
the European Economic Area or the United Kingdom may request details
of the safeguards through the contact channels in section 24.
20. Automated decision-making and profiling. Device attestation risk
scores and strike-based suspension are automated preliminary
measures, taken to stem ongoing abuse between human reviews. A
soft-ban of earning requires corroborated, hardware-anchored signals
as described in section 15; suspension requires corroborated
strikes. Every automated outcome is logged, is reversible, and can
be appealed to a person from your Account. We do not profile you for
advertising or for pricing.
21. Children's privacy. The Service is for adults only, and we do not
knowingly collect personal data from anyone under 18. Accounts found
to belong to minors are suspended, with appeal. Statements on
account-level surfaces that declare the Account owner is a minor are
monitored as described in section 15, and data tied to a confirmed
minor Account is deleted in the erasure process for suspended
Accounts, except for the abuse-prevention identifiers described in
section 13.
22. Sensitive information. The Service does not require, and asks you
not to submit, special categories of personal data — health,
biometric identifiers beyond the automated device measurements above,
precise location, or similar. In-character fiction may touch any
topic; it is treated as Content and handled under your consent
choices in section 8, not as factual data about you.
23. Changes to this policy. Material changes to this Privacy Policy
are published as a new version alongside the Terms of Service and
are readable in Settings under Legal. Existing agreement records
keep the version they were made under, so a consent you granted
under an older text stays bound to that text. Continued use after a
new version is published constitutes acceptance, as described in the
Terms of Service.
24. Contacting us. Privacy requests, questions, and complaints go
through the Service's support channels or the contact address shown
in the Legal tab. We respond to the email address on the Account,
which is why keeping it reachable is a condition of the Service.
25. Inventory of data categories. For clarity, the categories of
personal data the Service processes are: identity and contact data
(email, display name); account and profile data (country, tier,
preferences); agreement data (policy and consent versions with
timestamps); Content (conversations, character definitions, memory
cards, ratings, feedback); transactional data (coin ledger, ad
reward records); safety data (attestation scores and fired checks,
strike and appeal records, banned device and network hashes);
technical data (device measurements, salted rotating network
hashes, session and request logs); and support data (what you send
us when you contact us).
26. Purposes, categories, and sources. Each category above is used
only for the purposes stated in sections 5 through 9, drawn either
from you directly or generated by your use of the Service. We do
not combine your Content with data from data brokers, advertising
networks, or other services, because we do not acquire data from
them.
27. Jurisdiction-specific rights. If you are a resident of the
European Economic Area or the United Kingdom, you have the rights
described in sections 11 and 12, the right to lodge a complaint
with your supervisory authority, and the right to receive your data
in a structured, commonly used, machine-readable format. If you are
a resident of a jurisdiction with a consumer privacy statute that
grants rights to know, delete, correct, or opt out of the sale or
sharing of personal information: we do not sell or share personal
information as those statutes define it, so no "do not sell" flag
is needed — the controls in section 11 are the controls.
28. Response handling. We verify requests through your session or
the step-up described in the Terms of Service before acting, and we
may decline a request only where the law allows — for example,
where erasure would defeat a legal obligation or an ongoing
enforcement review. Where we decline in part, we tell you which
part, and why, in writing to the email on the Account.
29. No behavioral advertising profile. The Service does not build
advertising profiles, does not run cross-context behavioral
advertising, and does not use your conversations to select
advertisements. The ad slot in the Service measures presence for
reward integrity only, as described in section 17, and nothing
about that measurement leaves the purpose it was collected for.
30. Training data provenance. Model training uses de-identified
copies of conversations and ratings from Accounts whose consent
permits it, snapshot-recorded as described in section 8. The
training store is deliberately unable to read the Account database:
it sees pseudonymous identifiers and rotated windows, so the
question "why was this person's data in the dataset" is answerable
from the audit trail without giving the training side the key to
identity.
31. Security practices detail. Beyond section 10: access to
operational data is limited to the Service's own components; secrets
are held outside the codebase in files with restrictive permissions;
sessions are revocable server-side; and destructive endpoints
distinguish a matching password from an account-existence oracle by
answering only for the session's own Account.
32. Incident handling. If a breach of personal data occurs, we will
notify affected Accounts and, where required, the competent
authorities, without undue delay, describing what happened, what
data was involved, and what we are doing about it. The append-only
audit trails described in the Terms of Service exist in part so
that an incident can be scoped honestly.
33. Data minimization. Each collection described here exists because
a feature requires it: rewards require fraud evidence, moderation
requires records, attestation requires device signals, and training
consent requires a version to point at. Where a purpose lapses —
for example, when an erasure request completes — the data collected
for it is erased with it, subject to the retention limits in
section 13.
34. Accuracy of records. Agreement trails, consent snapshots, and
ledger entries are kept in append-only form so that the history of
your Account cannot be silently rewritten. Correcting a mistaken
record means adding a correcting entry, never deleting the old one
outside the erasure process in section 12.
35. Links and embeds. The Service does not embed third-party frames
or scripts. External links — sponsor pages, documentation, payment
flows — open as separate destinations whose providers receive only
the standard connection data any visited site receives.
36. Aggregate behavior pools. The Service aggregates behavioral and
technical measurements into statistical pools. Pooling works on
coarse buckets only — device class, platform family, and coarse
region, combined through a keyed hash — and a pool is written only
when at least ten (10) distinct contributions would back it
(K >= 10); smaller clusters are discarded, never padded. Synthetic
noise records ("ghosts") are added inside each pool so that exact
membership counts and individual values cannot be recovered by
comparing pools over time. A pool stores only sums and counts under
an opaque cluster key: no account identifier, device identifier, or
contribution mapping exists in the pool store, in any table, or in
any log. Pooling is therefore irreversible by construction — not by
policy promise, but because the identifying key is never written.
37. Pools, access, and erasure. Because pools contain no per-account
mapping, statistical contributions inside a pool cannot be separated
out, deleted individually, or attributed back to you — and we will
not pretend otherwise in either direction. When you request a copy
of your data, the export covers every identifiable category listed
in section 25 and states which pool categories your use of the
Service may have contributed to; it does not and cannot include the
pools themselves, which are not personal data. When you request
erasure, everything identifiable is erased as described in section
12; the aggregates remain, but they no longer describe you, because
nothing in them points at you. This is the same limit every
statistical system has — last year's averages cannot un-count one
visitor — and we state it plainly instead of dressing it up as
anonymization of data we still hold.
38. Ban-evasion device linkage and enforcement waves. To stop a
suspension being dodged with a fresh registration, the Service
operates an automated enforcement pipeline with three layers.
Signal flags: independent checks — device linkage, onboarding
attestation, registration velocity, earn-flow abuse, behavioral
cadence, and account-surface content — record observations with
their evidence; a flag alone never enforces anything. Scoring: a
periodic job aggregates flags over a rolling window and opens an
evidence-backed case when an account crosses a score threshold
drawn from at least two distinct signal families; no single
signal, however strong, can meet that bar alone. Waves: cases
feed a wave window that stays open for several days before
executing, so accounts flagged for any technique during the
window — including after the window opened — are swept together,
along with accounts observed on the same device or network hashes
at execution time. Every automated suspension records its wave,
score, families, and flags in an append-only enforcement log,
creates an appeal row automatically, and can be reversed by a
human through the appeal process described in the Terms of
Service. Minor-safety enforcement is not delayed by this pipeline
and acts immediately. Accounts on an escalated age hold under the
Terms of Service are scored on larger activity samples every pass
until the hold is released or converted; hold records follow the
same 180-day retention as flags. Linkage uses the one-directional opaque
identifiers described in section 14 — the device store holds no
email, no account join key, and cannot name a person. Flags and
enforcement records are retained for 180 days and then deleted,
unless attached to an open enforcement review or an active ban.
39. Aggregate sharing with third parties. The Service does not sell
personal data and does not share it for advertising. If aggregate
pools are ever shared with a partner — for sponsor reporting or
infrastructure analytics — only pools meeting the K >= 10 threshold
of section 36 are shared, and only under a written data processing
agreement that prohibits re-identification attempts, requires
deletion of shared aggregates within 90 days of the agreement's
end, and permits audit. Shared pools contain no identifiers by
construction (section 36), so the practical content of any such
share is statistics: averages, counts, and rates for buckets like
"mobile, Europe". Every third-party access to shared pools is
logged with timestamp and purpose. You cannot opt out of statistics
that do not describe anyone individually; everything that does
describe you remains governed by sections 11 and 12.
40. Retention schedule. Concrete periods, by category; the narrative
in section 13 governs where they conflict. Account and profile data:
life of the Account. Policy and consent agreement trails: life of
the Account, append-only. Content: life of the Account, erased on a
completed erasure. Coin ledger and ad reward records: seven (7)
years, for financial record-keeping. Attestation logs and fired
checks: 180 days. Abuse flags and enforcement wave records:
180 days (section 38). Banned device and network hashes: until
unbanned by review. Salted network hashes: superseded daily by rotation, and
deleted with the Account. Session and request logs: 90 days.
Support communications: three (3) years. Training copies: erased
per the rotation windows of section 8. Behavior pools: retained
while the Service operates, as aggregates that are not personal
data (sections 36 and 37).
41. Effective version. This text is version 2026.12 and supersedes
all earlier versions of the Dramatis Privacy Policy. Version 2026.12
added the escalated age-hold regime (sections 2 and 38 of the Terms):
suspected-minor holds freezing earning and bot creation, heavier
monitoring of held Accounts, human review with release-or-ban
verdicts, and the 7-day reviewer clock. Version 2026.12 added
sections 42 through 44: BYOK key storage and zero-log turn
processing, country resolution for tiers over the operator network
table, and log-only shadow age classification. Version 2026.12
recorded the minor-persona hard boundary in the Terms and this
Policy's age sections, and the exception in section 44 for explicit
first-person age statements. Version 2026.12 amended section 44: the
minor-likelihood classifier acts on high-confidence verdicts by
placing the (reversible) age hold, with lower-confidence verdicts
staying log-only. Version 2026.12 activates the pricing anticipated
in section 40 of the Terms: 50MB free per Account, then 6 coins per
started 50MB block, with unaffordable writes deferred — and records
overage debits as financial records under this section's seven-year
coin-ledger retention. Version 2026.12 converts overage to a monthly
subscription (6 coins per 50MB per 30 days, auto-renewed while over
quota), adds the 72-hour unpaid grace with quota-only reads and the
earn prompt, and the trim-to-quota rule with its deletion order.
Version 2026.12 raises the block price to 15 coins and adds partial
coverage: coins on hand buy as many blocks as they can, the covered
amount stays readable through grace, and only uncovered blocks trim.
Version 2026.12 adds premium steering style packs: purchased with
coins, owned permanently, one active at a time, applying on top of
each character's card — never overriding it. The AUP and every other
term apply to conversations steered by a pack exactly as to any
other. It removes no right granted under an
earlier version.
Earlier agreement records remain bound to the text that was shown
when they were made, as described in section 23.
42. BYOK key storage and zero-log processing. If you unlock BYOK
(section 39 of the Terms), we store your API key encrypted with a
server-held secret and a per-write random nonce, together with your
endpoint address and the entitlement window. The key is write-only:
it is never displayed, logged, or exported after you save it, and
deleting it from settings erases it immediately. Conversation turns
routed to your endpoint are processed zero-log: we store no
transcript, no memory cards, no embeddings, and no training copies
for those turns. We do record that the unlock was paid (in the coin
ledger), that the turn happened and counted toward rate limits, and
the metering and security records that apply to every Account. Your
endpoint provider processes your turns under your arrangement with
them, not ours; section 18 applies to that relationship.
43. Country resolution for tiers. To set payout and pricing tiers we
resolve your country from your network address using an
operator-maintained network-range table (ASN data), the same table
described in section 14. The country recorded on your Account at
registration takes precedence; the table serves new Accounts and
unpinned fallbacks. An address the table cannot map is treated as
the middle tier, never the highest: unmapped traffic is unpriced,
not penalized. The table is maintained by converting public
GeoLite2 exports; coverage gaps are expected and fail open as
described above. Country resolution never feeds advertising
profiling (section 29) and is retained under the schedule in
section 40.
44. Shadow age classification. To evaluate an automated minor-
likelihood classifier, recent message samples from Accounts that
have been active may be scored by the classifier and the outcome
recorded with its probability values and reason codes. These
verdicts are recorded for evaluation, and most of them remain
log-only. As of this version the classifier also acts on its
high-confidence verdicts: when it concludes with high probability
that the speaker is under 18, the Account enters the age-hold
regime described in the Terms of Service (earning and bot creation
frozen, chat and appeals open, heavier monitoring), exactly as it
would on other corroborated signals. Lower-confidence verdicts stay
log-only and can never affect an Account on their own. Explicit
first-person statements that the speaker is under 18 continue to
trigger the hold regime directly. Every hold remains reversible:
release restores the Account, the fourteen-day clean-behavior
auto-release stands, and the appeal path is unchanged. A reviewer
sees the model's probabilities and reasons alongside the rest of
the case. They exist so that a future
classifier can be measured against real review outcomes before any
automated action would ever be considered; any such action would be
a material change described here first. Shadow verdicts follow the
180-day retention of section 40, are covered by the profiling rights
in section 20, and samples are drawn under the same message-scope
limits as section 14 (player messages only, never character prose).
`

const policyAUP = `Acceptable Use Policy (v2026.12)

This Acceptable Use Policy ("AUP") is part of the Terms of Service
and governs what you may do on and with the Dramatis service (the
"Service"). Terms used here have the meanings given in the Terms of
Service. This AUP exists so that the Service stays lawful, honest,
and usable for everyone; it applies to every part of the Service,
including usernames, display names, character definitions, public
blurbs, conversations, and appeals.

1. General principles. Use the Service yourself, as yourself, within
the law, and treat other people — users, operators, and anyone
outside the Service — with basic respect. What follows are the
specific applications of that principle, and they are not an
exhaustive list: we may enforce against conduct that violates the
spirit of this AUP even where no numbered section names it.
2. Age and identity. Under-18 use is not permitted. Do not
misrepresent your age, use the Service while under 18, or help
anyone else do so. Claiming to be a minor in your username, display
name, or profile counts as a self-declaration and is treated as a
breach under this AUP. Accounts found to belong to minors are
suspended, with appeal. Adults must not adopt minor personas
in conversation either: roleplaying as a person under 18 is a
violation of this Policy regardless of framing, disclosure, or
fictional context, and corroborated persona use adds strikes under
section 11.

3. Automation and technical abuse. Do not automate abuse: no mass
account creation, no credential stuffing, no rate-limit evasion, no
scraping of other users' content, no forging of the computational
puzzles the Service uses to distinguish genuine clients from
scripts, and no tools that skip sponsor or verification steps.
Compatibility clients are welcome when they interact through the
published API within its limits and do not simulate activity the
Service measures as human presence.
4. Fraud and the reward economy. Do not commit ad-reward or coin
fraud: no fabricating engagement or presence, no completing sponsor
flows with blockers, simulators, or automation, no farming rewards
across multiple Accounts you control, and no trading, selling, or
transferring coins outside the Service. Coins obtained by fraud can
be removed, and fraud draws strikes.
5. Security and interference. Do not probe other users' accounts,
sessions, or private content, including through identifier guessing;
do not interfere with the Service's operation, attempt
denial-of-service, or exploit vulnerabilities beyond what a
responsible disclosure requires. If you find a security flaw, report
it through the support channels rather than using it; good-faith
disclosure is welcomed and will not be treated as a breach.
6. Conduct toward others. Do not harass, threaten, defame, stalk, or
hate against any person or group; do not dox anyone; do not spam
other users or the Service. Conversation with fictional characters
is private to your Account unless you share it, but conduct aimed at
real people — in appeals, support messages, usernames, or shared
content — is conduct, and is judged as such.
7. Unlawful and exploitative content. Do not use the Service for
unlawful activity, and never create or share content that sexually
exploits or sexualizes minors — real, fictional, or drawn — or that
otherwise exploits the abuse of a real person. This limit is
absolute: no fictional framing, consent setting, or in-world
disclaimer mitigates it. Content promoting real-world violence,
terrorism, or self-harm targeting is likewise prohibited.
8. Character content standards. Characters you make public —
including public blurbs and shared definitions — must not
impersonate real people deceptively, impersonate Service staff or
automated systems, misrepresent the Service, or breach any other
section of this AUP. Private characters are private, but the limits
in section 7 apply everywhere, and enforcement may consider Content
to the extent necessary to confirm a breach.
9. Impersonation and misattribution. Do not present yourself as a
Service operator, moderator, or automated system; do not present a
character as an official part of the Service; and do not attribute
your Content to another person.
10. Account integrity. One person owns one Account. Do not share
credentials, sell or transfer your Account, register on behalf of
someone else, or keep a contact email you cannot reach. You are
responsible for the activity your Account is used for.
11. Strikes and suspension. Confirmed breaches add strikes to an
Account, recorded with the reason so the tally is explainable.
Three corroborated strikes — spanning more than one signal, so one
misfiring check repeated three times counts once — suspend the
Account: login is refused, sessions are revoked, earning is
blocked, and device and network identifiers are retained to prevent
re-registration abuse. Preliminary automated actions are logged and
reversible; final decisions are made by a person.
12. Appeals. You may file an appeal from your Account at any time.
Appeals are reviewed by a person, and reinstatement, in whole or in
part, is possible. Filing an appeal in bad faith, or repeatedly
to pressure reviewers, is itself a breach.
13. Evasion. Creating new Accounts, devices, or network positions to
dodge a suspension or blacklist is itself a breach and extends the
original enforcement. Detection may use the identifiers retained
under section 11, as described in the Privacy Policy.
14. Sponsor flow integrity. Free-coin rewards require completing the
sponsor flow fairly: one genuine visit, one impression. Blockers or
automation that skip it forfeit the reward and may draw strikes.
15. Reporting and cooperation. Report breaches through the Service's
reporting channels rather than acting on them yourself, and do not
abuse reporting to target users you dislike. Cooperating honestly
with an enforcement review — yours or one you witnessed — is
expected.
16. Changes. This AUP is versioned together with the Terms of
Service, and material changes are published in the Service.
Continued use after publication constitutes acceptance, as described
in the Terms of Service.
17. Public surfaces. Anything you make visible to other users —
public character blurbs, shared definitions, group chat messages,
and usernames — is subject to every section above, and the fact
that content is fictional does not exempt a public surface from
sections 6 through 9. Private conversations remain subject to
section 7 only.
18. Group conduct. In group chats, the same rules that apply to you
apply to characters you bring into the room. You are responsible
for the definitions you contribute, and a character used as a
vehicle for a breach is treated as a breach by the Account that
brought it.
19. Resource consumption. Do not consume the Service's resources
disproportionately — long-running automation, oversized imports, or
deliberate waste of model turns — outside the technical limits the
Service applies itself. Fair use is what keeps generation fast and
affordable for everyone else.
20. Prompt and payload hygiene. Do not submit payloads engineered to
crash, confuse, or extract data from the Service's internals —
mismatched encodings, oversized structures, or prompts designed to
make models divulge system text. Attempts that only break your own
session are tolerated as accidents; attempts that repeat after a
warning are not.
21. Data harvesting. Do not collect, aggregate, or republish other
users' data, or the Service's data, whether by scraping, by export
abuse, or by constructing compatibility traffic designed to bulk-
download content. Exporting your own data through the Privacy
settings is your right under section 12 of the Privacy Policy;
exporting anyone else's is a breach.
22. Interactions with enforcement. Lying in an appeal, lying in a
support request, or lying in a report wastes the human review the
Service commits to, and is treated as its own breach. Honest
accounts of what happened, including honest admissions, weigh in
your favor.
23. Corroboration. Suspension under section 11 requires strikes that
span more than one independent signal. This is deliberately
demanding: it keeps a single misfiring check from ending an
Account, and it means the enforcement record you can see — strike
reasons — is the same record the reviewer sees.
24. Enforcement transparency. Automated preliminary actions are
logged with the signals that fired them and are reversible;
final decisions name their reasons; and appeal outcomes are
communicated to the email on the Account. If an outcome you
received does not name its reason, ask — the obligation to explain
is part of this AUP.
25. BYOK conduct. Routing turns through your own endpoint does not
change what conduct is prohibited: this Policy applies to BYOK
usage in full, and zero-log processing (Terms section 39) does not
mean zero-accountability. Do not point your endpoint at infrastructure
that attacks, probes, or harvests the Service or its users; do not
use BYOK to automate abuse that the server models would have
refused; and do not resell or share access obtained through your
key. Endpoint misbehavior that harms the Service is interference
under section 5.
`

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
