"""Canonical relation slots for fact supersession.

The problem: a plain (subject, predicate) key cannot detect contradictions
when the same slot is phrased differently. "alex lives in Lisbon" and
"alex moved to Berlin" share a subject but not a predicate, so both stay
active and the store serves a stale answer.

The wrong fix is embedding similarity. Measured on a calibrated set,
cosine similarity separates a contradiction from a restatement at AUROC
0.59 (near chance): contradictions are on average *more* similar to the
original than genuine paraphrases are, because a value flip is a minimal
edit. No threshold separates them.

The right fix is deterministic and structural: collapse the free-text
predicate onto a canonical slot, then enforce at most one active value per
(subject, slot). Two different values in one slot are a contradiction by
construction -- no model call, no threshold.

Two refinements matter for correctness:

* Stopword/content-token canonicalisation handles unlisted phrasings of the
  same relation ("the author of" vs "is associated with the sport of")
  without needing every variant in the table.
* MULTI_VALUED relations must never supersede. "alex studies dolphins" and
  "alex studies whales" are both true, so retiring either one is a bug.
"""

import re

# Copulas, prepositions, articles and auxiliaries carry no slot identity.
STOPWORDS = {
    "is", "was", "were", "are", "be", "been", "being", "am",
    "the", "a", "an", "of", "in", "to", "for", "by", "with", "at",
    "on", "and", "or", "as", "that", "which", "who", "where", "whose",
    "has", "have", "had", "s", "currently", "now", "still",
}

# Split on underscores/hyphens too: extractors emit "personal_best_time".
TOKEN_RE = re.compile(r"[^\W_]+", re.UNICODE)

# Free-text predicate -> canonical slot. The first entry of each tuple is
# the canonical name; the rest are surface variants seen in the wild.
#
# SINGLE_VALUED slots (default): a new value retires the old one.
CANONICAL_RELATIONS = {
    # --- location: the Lisbon/Berlin case that motivated this module ---
    "location": (
        "lives", "live", "lived", "living", "lives_in", "moved",
        "moved_to", "relocated", "relocated_to", "resides", "residing",
        "residence", "based", "based_in", "hometown", "home", "lives_at",
        "located", "living_in", "now_lives", "is_in", "is_at",
    ),
    # --- identity / demographics ---
    "age": ("age", "aged", "years_old", "is_age"),
    "name": ("name", "named", "called", "first_name", "full_name"),
    "gender": ("gender", "is_a_gender", "sex"),
    "occupation": (
        "occupation", "works_as", "job", "profession", "employed_as",
        "is_a_job", "work_as", "job_title", "role", "works",
    ),
    # --- relationships ---
    "sibling_of": ("sibling", "sibling_of", "brother_of", "sister_of", "sibs"),
    "parent_of": ("parent", "parent_of", "mother_of", "father_of"),
    "married_to": ("married", "married_to", "spouse", "spouse_of", "wedded_to"),
    "partner_of": ("partner", "partner_of", "dating", "together_with"),
    "friend_of": ("friend", "friend_of", "best_friend_of", "close_friend_of"),
    "works_at": ("works_at", "employed_at", "company", "employer", "works_for"),
    # --- health ---
    "allergic_to": ("allergic_to", "allergy", "allergic", "allergies"),
    "has_condition": (
        "has_condition", "diagnosed_with", "condition", "suffers_from",
        "has_illness", "disease",
    ),
    # --- assets / prefs ---
    "uses": ("uses", "using", "uses_tool", "tool", "software"),
    "prefers": ("prefers", "prefer", "likes", "enjoys", "favourite", "favorite"),
}

# Surface form -> canonical slot, built once.
_SURFACE_TO_SLOT = {}
for _slot, _variants in CANONICAL_RELATIONS.items():
    for _v in _variants:
        _SURFACE_TO_SLOT[_v.replace("_", " ")] = _slot
        _SURFACE_TO_SLOT[_v] = _slot

# Head verb -> canonical slot, so verb phrases resolve ("resides in" ->
# "resides" -> location) without enumerating every phrasal variant.
#
# The key must be the stopword-stripped head, not the raw first token. Taking
# the raw first token turns the variant "is_age" into a mapping for "is", which
# then captures every predicate headed by the copula -- "alex is in Portugal"
# and "alex is 30" would share the age slot and retire each other.
def _first_content_token(text):
    """First non-stopword token, or the first raw token if all are stopwords."""
    tokens = [t for t in TOKEN_RE.findall(text or "") if t not in STOPWORDS]
    if not tokens:
        tokens = TOKEN_RE.findall(text or "")
    return tokens[0] if tokens else ""


_TOKEN_TO_SLOT = {}
for _slot, _variants in CANONICAL_RELATIONS.items():
    for _v in _variants:
        _head = _first_content_token(_v.replace("_", " "))
        # A copula carries no relation identity, so it must never become a head
        # key -- otherwise "is_in" registers a mapping for "is" and swallows
        # every copula-headed predicate. Relations spelled with a leading copula
        # still resolve, by exact phrase match in canon_relation.
        if _head and _head not in STOPWORDS:
            _TOKEN_TO_SLOT.setdefault(_head, _slot)

# Relations where several values are simultaneously true. A new value NEVER
# retires an existing one here.
MULTI_VALUED = {
    "studies", "knows", "likes", "enjoys", "can_speak", "speaks",
    "hobbies", "owns", "has", "supports", "watches", "plays", "reads",
    "travelled_to", "visited", "worked_on", "contributes_to", "is_friends_with",
}

# A few multi-valued ones also appear in the canonical table; make sure the
# multi-valued set wins so a new value never retires an old one.
for _slot, _variants in CANONICAL_RELATIONS.items():
    if _slot in MULTI_VALUED:
        for _v in _variants:
            _SURFACE_TO_SLOT[_v] = None

# Past-tense heads that pin a fact to a past interval. "moved" is
# deliberately absent: "alex moved to Berlin" is a recent event and must
# supersede, even though the state it produces is present-tense.
_PAST_TENSE_HEADS = {"lived", "worked", "studied", "attended", "was", "went"}


def canon_subject(subject: str) -> str:
    """Normalise a subject: lowercase, strip articles, collapse first-person."""
    s = (subject or "").strip().lower()
    s = re.sub(r"^(the|a|an)\s+", "", s)
    if s in _FIRST_PERSON:
        return "user"
    return s


def slot_key(subject: str, relation: str) -> str:
    """The deterministic key that identifies a fact's slot."""
    return f"{canon_subject(subject)}|{canon_relation(relation)}"


_FIRST_PERSON = {"i", "me", "my", "mine", "myself", "we", "us", "our", "ours"}


def _head_token(relation):
    """Identify the verb that names a predicate's relation.

    Extractors emit verb phrases, not bare verbs: "lives in", "resides in",
    "recently relocated", "studies whales". Function words are dropped, and
    then the head is the first token that actually names a known relation
    rather than the first token of any kind -- otherwise an adverb-led phrase
    resolves on its adverb ("recently relocated" -> tok:recently+relocated)
    and never reaches the location slot it belongs to.

    Falls back to the first content token when nothing is recognised, which is
    what lets unknown relations keep their own distinct slot.
    """
    tokens = [t for t in TOKEN_RE.findall(relation or "") if t not in STOPWORDS]
    if not tokens:
        tokens = TOKEN_RE.findall(relation or "")
        if not tokens:
            return ""
    for t in tokens:
        if t in _TOKEN_TO_SLOT or t in MULTI_VALUED:
            return t
    return tokens[0]


def canon_relation(relation: str) -> str:
    """Map a free-text predicate onto a canonical slot.

    Resolution order: exact phrase, then head content token against the
    variant table, then a fallback of sorted content tokens so unlisted
    phrasings of one relation still collapse together.
    """
    r = (relation or "").strip().lower().replace("_", " ")
    r = re.sub(r"\s+", " ", r)
    if not r:
        return "relation"

    # 1. Exact phrase in the table.
    if r in _SURFACE_TO_SLOT:
        canonical = _SURFACE_TO_SLOT[r]
        return f"multi:{r}" if canonical is None else canonical

    head = _head_token(r)
    if head:
        # 2. Multi-valued head: the slot is the relation itself and the
        #    object varies, so "studies dolphins" and "studies whales" land
        #    in one slot and are flagged non-superseding.
        if head in MULTI_VALUED:
            return f"multi:{head}"
        # 3. Head verb names a known single-valued relation.
        if head in _TOKEN_TO_SLOT:
            return _TOKEN_TO_SLOT[head]

    # 4. Fallback: sorted content tokens. An empty result is never returned;
    #    an empty slot key would make unrelated facts collide.
    tokens = [t for t in TOKEN_RE.findall(r) if t not in STOPWORDS]
    if not tokens:
        tokens = TOKEN_RE.findall(r)
        if not tokens:
            return "relation"
    return "tok:" + "+".join(sorted(set(tokens)))


def is_multi_valued(relation: str) -> bool:
    """True when a new value must not retire the existing one."""
    r = (relation or "").strip().lower().replace("_", " ")
    if r in MULTI_VALUED:
        return True
    head = _head_token(r)
    if head in MULTI_VALUED:
        return True
    canon = canon_relation(relation)
    if canon.startswith("multi:"):
        return True
    # An unrecognised relation is additive, and this is the one place where
    # guessing wrong destroys data rather than merely degrading recall.
    #
    # A `tok:` slot means canon_relation could not name the relation, so the
    # slot is "one active value per (subject, this exact predicate)". That is
    # only safe when the predicate genuinely names one replaceable property.
    # For an arbitrary attribute it is actively wrong: "alex is marine
    # biologist" and "alex is 34" both resolve to `tok:is`, so learning the
    # user's age would retire their occupation. Same for "is learning cello"
    # versus "is learning piano", or "drinks tea" versus "drinks coffee".
    #
    # We cannot tell those apart without understanding the predicate, and not
    # understanding it is exactly the condition under which supersession should
    # not be attempted. Known relations (location, occupation, allergic_to, ...)
    # are unaffected and still supersede, which is the behaviour that matters:
    # "lives in Lisbon" then "moved to Berlin" still retires the first.
    if canon.startswith("tok:"):
        return True
    return False


def object_key(obj: str) -> str:
    """Normalise an object so a re-stated value is seen as a duplicate."""
    s = (obj or "").strip().lower()
    s = re.sub(r"^(the|a|an)\s+", "", s)
    s = re.sub(r"\s+", " ", s)
    return s.rstrip(".")


# Markers that pin a fact to a past interval rather than to now.
_HISTORICAL_MARKERS = re.compile(
    r"\b(used to|formerly|previously|before|back when|at the time|"
    r"no longer|not any ?more|in \d{4}|since \d{4}|when .{0,20}\bwas|"
    r"originally|earlier|once|later moved)\b",
    re.IGNORECASE,
)


# Bare time expressions that must never be stored as a fact's object.
#
# The prompt forbids this ("The object is a thing or a place, never a time
# expression") but a 0.6B model produces them anyway, and the damage is not
# cosmetic: "for a new job | last week" is a fact about nothing. It occupies a
# slot, it gets embedded, and it can be recalled as if the user had said it.
# Rejecting at write time is the only place this is cheap to fix.
_TIME_OBJECTS = {
    "now", "then", "today", "tonight", "yesterday", "tomorrow", "soon",
    "later", "recently", "currently", "already", "still", "always", "never",
    "before", "after", "during", "while", "since", "until", "next", "last",
    "this", "past", "future", "earlier", "once", "week", "weeks", "day", "days",
    "month", "months", "year", "years", "hour", "hours", "minute", "minutes",
    "morning", "afternoon", "evening", "night", "time", "times", "moment",
    "weekend", "summer", "winter", "spring", "autumn", "fall", "christmas",
    "birthday", "anniversary", "someday", "maybe", "later_today",
    # Articles and prepositions, so "the weekend" and "in 2019" reduce to the
    # time word underneath. Safe because the test is that *every* token
    # qualifies: "a hospital" still fails on "hospital".
    "the", "a", "an", "in", "on", "at", "of", "every", "each", "any",
}

# A bare year is a time expression: "in 2019" names no thing.
_YEAR_RE = re.compile(r"\d{4}")


def is_time_expression(obj: str) -> bool:
    """True when the object is a bare time expression rather than a thing.

    Only bare time words count. "Berlin" is a place; "Berlin in 2019" contains a
    year but names a place, and rejecting it would throw away a usable fact. The
    test is therefore that *every* token is a time word.
    """
    tokens = TOKEN_RE.findall((obj or "").lower())
    if not tokens:
        return True
    return all(t in _TIME_OBJECTS or _YEAR_RE.fullmatch(t) for t in tokens)


def is_historical(predicate: str, obj: str = "") -> bool:
    """True when a fact is scoped to a past interval.

    "lived in Boston in 2019" and "lives in Austin" are both true; retiring
    the latter because a historical mention surfaced would corrupt the
    present-tense state. Supersession is a *belief* change, so it is keyed
    on what we believe now, not on the order events happened.
    """
    if _HISTORICAL_MARKERS.search(predicate or "") or _HISTORICAL_MARKERS.search(obj or ""):
        return True
    # A past-tense head verb is historical however it is phrased, so
    # "lived" and "lived in Boston" both qualify. The head test (rather than a
    # marker list) is what keeps "lives in Lisbon" present-tense.
    return _head_token(predicate or "") in _PAST_TENSE_HEADS
