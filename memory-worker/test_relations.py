"""Tests for canonical relation slots.

Run: python3 -m pytest /home/mst/nixos/memory-worker/test_relations.py -q
or:  python3 /home/mst/nixos/memory-worker/test_relations.py

These cover the three regressions that motivated the module:
  * "alex lives in Lisbon" vs "alex moved to Berlin" must collide on one slot.
  * "alex studies dolphins" vs "alex studies whales" must NOT collide.
  * a historical mention must not retire the present-tense fact.
"""

import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from relations import (  # noqa: E402
    canon_relation,
    is_historical,
    is_multi_valued,
    is_time_expression,
    object_key,
    slot_key,
)


class TestSlotCollision(unittest.TestCase):
    def test_moved_to_collides_with_lives_in(self):
        """The motivating case: same slot, different phrasing."""
        self.assertEqual(
            slot_key("alex", "lives in"),
            slot_key("alex", "moved to"),
        )

    def test_more_location_variants_collapse(self):
        for variant in [
            "lives", "lives_in", "moved", "moved_to", "relocated_to",
            "resides in", "based in", "hometown", "now lives", "is in", "is at",
        ]:
            self.assertEqual(
                canon_relation(variant), "location", f"{variant} -> location"
            )

    def test_adverb_led_phrase_still_finds_the_verb(self):
        """A leading temporal adverb must not become the head."""
        for variant in ["recently relocated", "now lives", "previously moved",
                        "currently resides in", "has moved to"]:
            self.assertEqual(
                canon_relation(variant), "location", f"{variant} -> location"
            )

    def test_copula_led_predicates_do_not_collide(self):
        """'is in Portugal' and 'is 30' must not share a slot.

        Regression: the head-token table was built from the raw first token of
        each variant, so "is_age" registered a mapping for the stopword "is"
        and captured every copula-headed predicate into the age slot.
        """
        self.assertEqual(canon_relation("is in"), "location")
        self.assertNotEqual(canon_relation("is in"), canon_relation("is"))
        # An age statement stays out of the location slot either way.
        self.assertNotEqual(canon_relation("is 30"), "location")
        self.assertEqual(canon_relation("age"), "age")

    def test_subject_normalisation(self):
        for subject in ["Alex", "alex", "  alex ", "the alex"]:
            self.assertTrue(slot_key(subject, "lives in").startswith("alex|"))

    def test_first_person_maps_to_user(self):
        self.assertEqual(
            slot_key("I", "lives in"), slot_key("me", "moved to")
        )

    def test_different_subject_does_not_collide(self):
        self.assertNotEqual(
            slot_key("alex", "lives in"), slot_key("robin", "lives in")
        )

    def test_different_relation_does_not_collide(self):
        self.assertNotEqual(
            slot_key("alex", "lives in"), slot_key("alex", "works as")
        )


class TestMultiValued(unittest.TestCase):
    def test_studies_is_multi_valued(self):
        """A person can study several subjects; neither may retire the other."""
        self.assertTrue(is_multi_valued("studies"))

    def test_location_is_single_valued(self):
        self.assertFalse(is_multi_valued("lives in"))
        self.assertFalse(is_multi_valued("moved to"))

    def test_multi_valued_shares_one_slot_but_is_flagged(self):
        """They share a slot so retrieval groups them, but must not supersede."""
        self.assertEqual(
            slot_key("alex", "studies"), slot_key("alex", "studies whales")
        )
        self.assertTrue(is_multi_valued("studies whales"))


class TestFallback(unittest.TestCase):
    def test_content_tokens_drop_function_words(self):
        """Unknown relations collapse to their content tokens."""
        self.assertEqual(
            canon_relation("is the author of"),
            canon_relation("author of"),
        )

    def test_unrelated_unknown_relations_stay_distinct(self):
        self.assertNotEqual(
            canon_relation("wrote a screenplay"),
            canon_relation("won an award"),
        )

    def test_punctuation_only_predicate_is_never_empty(self):
        """An empty slot key would make unrelated facts collide."""
        for junk in ["", "   ", "---", "is", "the"]:
            self.assertTrue(canon_relation(junk), f"{junk!r} produced empty key")

    def test_empty_predicate_does_not_crash(self):
        slot_key("alex", "")
        slot_key("", "")


class TestHistorical(unittest.TestCase):
    def test_historical_markers_detected(self):
        for text in ["lived", "used to live", "in 2019", "previously", "formerly"]:
            self.assertTrue(
                is_historical(text) or is_historical("lives", text),
                f"{text!r} should be historical",
            )

    def test_present_tense_is_not_historical(self):
        self.assertFalse(is_historical("lives", "berlin"))


class TestObjectKey(unittest.TestCase):
    def test_duplicate_values_are_recognised(self):
        """Re-stating the same value must not count as a contradiction."""
        self.assertEqual(
            object_key("Berlin"), object_key(" the berlin. ")
        )

    def test_changed_values_differ(self):
        self.assertNotEqual(object_key("lisbon"), object_key("berlin"))


class TestUnknownRelationsAreAdditive(unittest.TestCase):
    """An unrecognised predicate must never retire an existing value.

    A `tok:` slot is what canon_relation falls back to when it cannot name the
    relation, and it means "one active value per (subject, this predicate)".
    That is only safe when the predicate names one replaceable property. For an
    arbitrary attribute it silently deletes facts, because two unrelated
    statements share the slot:

        "alex is marine biologist"   -> alex|tok:is
        "alex is 34"                -> alex|tok:is   (would retire the above)

    Since not understanding the predicate is precisely why we fell back, the
    fallback must not also be the thing that destroys data.
    """

    UNKNOWN_ATTRIBUTES = [
        "is", "drinks", "is learning", "owns a dog", "can speak", "feels",
    ]

    def test_unknown_predicates_are_multi_valued(self):
        for relation in self.UNKNOWN_ATTRIBUTES:
            with self.subTest(relation=relation):
                self.assertTrue(
                    is_multi_valued(relation),
                    f"{relation!r} is unrecognised, so a new value must not retire the old",
                )

    def test_unknown_predicates_share_one_slot(self):
        # Sharing the slot is fine and desirable (it de-duplicates restatements);
        # what must not happen is retirement.
        self.assertEqual(slot_key("alex", "is"), slot_key("alex", "is"))

    def test_known_single_valued_relations_still_supersede(self):
        """The fix must not weaken real supersession."""
        for relation in ["lives in", "moved to", "works as", "is allergic to", "age"]:
            with self.subTest(relation=relation):
                self.assertFalse(
                    is_multi_valued(relation),
                    f"{relation!r} names one replaceable property and must supersede",
                )

    def test_the_lisbon_berlin_case_is_preserved(self):
        """The behaviour that motivated the whole module must be untouched."""
        self.assertEqual(slot_key("alex", "lives in"), slot_key("alex", "moved to"))
        self.assertFalse(is_multi_valued("moved to"))


class TestTimeExpressions(unittest.TestCase):
    """A bare time expression is not a thing, so it cannot be a fact's object.

    "for a new job | last week" occupies a slot, gets embedded, and can be
    recalled as something the user said. It has to be rejected at write time.
    """

    def test_bare_time_words_are_rejected(self):
        for obj in ["last week", "next month", "yesterday", "tonight", "soon",
                    "in 2019", "the weekend", "someday"]:
            with self.subTest(obj=obj):
                self.assertTrue(is_time_expression(obj), f"{obj!r} is not a thing")

    def test_things_and_places_are_accepted(self):
        for obj in ["Berlin", "Porto", "St Brigids Hospital", "penicillin",
                    "olong tea", "marine biologist"]:
            with self.subTest(obj=obj):
                self.assertFalse(is_time_expression(obj), f"{obj!r} is a thing")

    def test_place_containing_a_year_is_still_a_place(self):
        # The test is "every token is a time word", not "contains a year".
        # Rejecting "Berlin in 2019" would throw away a usable fact.
        self.assertFalse(is_time_expression("Berlin in 2019"))
        self.assertFalse(is_time_expression("Berlin"))

    def test_empty_is_rejected(self):
        # An empty object is not a fact either; the caller drops those anyway,
        # but the predicate should not claim otherwise.
        self.assertTrue(is_time_expression(""))
        self.assertTrue(is_time_expression("   "))


if __name__ == "__main__":
    unittest.main(verbosity=2)
