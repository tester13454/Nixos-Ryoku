"""Unit tests for the pins toolkit internals.

Run from anywhere:
    python3 pkgs/pins/test_pins.py
    python3 -m pytest pkgs/pins/test_pins.py -q

Covers the areas that broke in review:
  * spec grammar: EXACT (3+ components) vs PREFIX (1-2 components) vs
    FLOATING vs BOUNDS vs passthrough
  * spec matching for every kind
  * migrate's marker matching (unmatched pairs are reported, not dropped)
  * migrate's string/comment-aware brace counting
"""
import os
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import resolve  # noqa: E402
import migrate  # noqa: E402


class ParseSpecTests(unittest.TestCase):
    def test_exact_three_components(self):
        c = resolve.parse_spec("mesa-26.2.3")
        self.assertEqual(c["kind"], "exact")
        self.assertEqual(c["name"], "mesa")
        self.assertEqual(c["ver"], "26.2.3")
        self.assertFalse(c["float"])

    def test_exact_four_components(self):
        c = resolve.parse_spec("mesa-26.2.3.1")
        self.assertEqual(c["kind"], "exact")

    def test_prefix_two_components(self):
        c = resolve.parse_spec("mesa-26.2")
        self.assertEqual(c["kind"], "prefix")
        self.assertEqual(c["ver"], "26.2")
        self.assertFalse(c["float"])

    def test_prefix_one_component(self):
        c = resolve.parse_spec("mesa-26")
        self.assertEqual(c["kind"], "prefix")
        self.assertEqual(c["ver"], "26")

    def test_sugar_glued_digits(self):
        c = resolve.parse_spec("mesa26")
        self.assertEqual(c["kind"], "prefix")
        self.assertEqual(c["ver"], "26")

    def test_floating_prefix(self):
        c = resolve.parse_spec("mesa-26.2*")
        self.assertEqual(c["kind"], "prefix")
        self.assertTrue(c["float"])

    def test_floating_exact_line(self):
        c = resolve.parse_spec("mesa-26.2.3*")
        self.assertEqual(c["kind"], "exact")
        self.assertTrue(c["float"])

    def test_latest(self):
        c = resolve.parse_spec("mesa")
        self.assertEqual(c["kind"], "latest")
        self.assertIsNone(c["ver"])

    def test_latest_floating(self):
        c = resolve.parse_spec("mesa*")
        self.assertEqual(c["kind"], "latest")
        self.assertTrue(c["float"])

    def test_bounds_ge(self):
        c = resolve.parse_spec("mesa->=26.2")
        self.assertEqual(c["kind"], "bounds")
        self.assertEqual(c["ge"], "26.2")
        self.assertIsNone(c["lt"])

    def test_bounds_lt(self):
        c = resolve.parse_spec("mesa-<27")
        self.assertEqual(c["kind"], "bounds")
        self.assertEqual(c["lt"], "27")
        self.assertIsNone(c["ge"])

    def test_bounds_range(self):
        c = resolve.parse_spec("mesa->=26.2-<26.3")
        self.assertEqual(c["kind"], "bounds")
        self.assertEqual(c["ge"], "26.2")
        self.assertEqual(c["lt"], "26.3")

    def test_bad_bounds_die(self):
        with self.assertRaises(SystemExit):
            resolve.parse_spec("mesa->26.2")

    def test_date_passthrough(self):
        c = resolve.parse_spec("nixpkgs@2026-09-19")
        self.assertEqual(c["kind"], "date")
        self.assertEqual(c["date"], "2026-09-19")

    def test_rev_passthrough(self):
        c = resolve.parse_spec("nixpkgs/abcdef123")
        self.assertEqual(c["kind"], "rev")
        self.assertEqual(c["rev"], "abcdef123")

    def test_url_passthrough(self):
        c = resolve.parse_spec("https://example.com/tarball.tar.gz")
        self.assertEqual(c["kind"], "url")

    def test_garbage_dies(self):
        with self.assertRaises(SystemExit):
            resolve.parse_spec("!!!")


class SpecMatchTests(unittest.TestCase):
    def clause(self, spec):
        return resolve.parse_spec(spec)

    def test_exact_does_not_prefix_match(self):
        """The bug this guards: mesa-26.2.3 must NOT match 26.2.3.1."""
        c = self.clause("mesa-26.2.3")
        self.assertTrue(resolve.spec_matches(c, "26.2.3"))
        self.assertFalse(resolve.spec_matches(c, "26.2.3.1"))
        self.assertFalse(resolve.spec_matches(c, "26.2.4"))
        self.assertFalse(resolve.spec_matches(c, "26.2"))

    def test_prefix_matches_line(self):
        c = self.clause("mesa-26.2")
        self.assertTrue(resolve.spec_matches(c, "26.2"))
        self.assertTrue(resolve.spec_matches(c, "26.2.7"))
        self.assertTrue(resolve.spec_matches(c, "26.2.7.1"))
        self.assertFalse(resolve.spec_matches(c, "26.3"))
        self.assertFalse(resolve.spec_matches(c, "27"))

    def test_prefix_major_only(self):
        c = self.clause("mesa-26")
        self.assertTrue(resolve.spec_matches(c, "26"))
        self.assertTrue(resolve.spec_matches(c, "26.9.1"))
        self.assertFalse(resolve.spec_matches(c, "25.9"))
        self.assertFalse(resolve.spec_matches(c, "27"))

    def test_latest_matches_everything(self):
        c = self.clause("mesa")
        self.assertTrue(resolve.spec_matches(c, "1.2.3"))
        self.assertTrue(resolve.spec_matches(c, "99.99"))

    def test_bounds_ge(self):
        c = self.clause("mesa->=26.2")
        self.assertTrue(resolve.spec_matches(c, "26.2"))
        self.assertTrue(resolve.spec_matches(c, "27.0"))
        self.assertFalse(resolve.spec_matches(c, "26.1.9"))

    def test_bounds_lt(self):
        c = self.clause("mesa-<27")
        self.assertTrue(resolve.spec_matches(c, "26.9"))
        self.assertFalse(resolve.spec_matches(c, "27"))
        self.assertFalse(resolve.spec_matches(c, "27.0.1"))

    def test_bounds_range(self):
        c = self.clause("mesa->=26.2-<26.3")
        self.assertTrue(resolve.spec_matches(c, "26.2.9"))
        self.assertFalse(resolve.spec_matches(c, "26.1"))
        self.assertFalse(resolve.spec_matches(c, "26.3"))

    def test_select_bump_prefers_highest(self):
        timeline = [
            {"version": "26.2.3", "rev": "c", "date": "2026"},
            {"version": "26.2.9", "rev": "a", "date": "2026"},
            {"version": "26.3.1", "rev": "b", "date": "2026"},
        ]
        bump = resolve.select_bump(self.clause("mesa-26.2"), timeline)
        self.assertEqual(bump["version"], "26.2.9")
        exact = resolve.select_bump(self.clause("mesa-26.2.3"), timeline)
        self.assertEqual(exact["version"], "26.2.3")

    def test_select_bump_no_match_dies(self):
        timeline = [{"version": "26.2.3", "rev": "c", "date": "2026"}]
        with self.assertRaises(SystemExit):
            resolve.select_bump(self.clause("mesa-26.2.4"), timeline)


class MigrateMarkerTests(unittest.TestCase):
    def test_paired_ranges(self):
        text = "\n".join([
            "# pin: alpha begin",
            "alpha body",
            "# pin: alpha end",
            "# pin: beta begin",
            "beta body",
            "# pin: beta end",
        ])
        ranges, unmatched = migrate.find_ranges(text)
        self.assertEqual([(n, s, e) for n, s, e in ranges],
                         [("alpha", 0, 2), ("beta", 3, 5)])
        self.assertEqual(unmatched, [])

    def test_end_without_begin_is_reported(self):
        text = "# pin: alpha end"
        ranges, unmatched = migrate.find_ranges(text)
        self.assertEqual(ranges, [])
        self.assertEqual(len(unmatched), 1)
        self.assertIn("no begin", unmatched[0])

    def test_unclosed_begin_is_reported(self):
        text = "# pin: alpha begin\nbody"
        ranges, unmatched = migrate.find_ranges(text)
        self.assertEqual(ranges, [])
        self.assertEqual(len(unmatched), 1)
        self.assertIn("never closed", unmatched[0])

    def test_multiple_ranges_same_pin(self):
        text = "\n".join([
            "# pin: alpha begin",
            "one",
            "# pin: alpha end",
            "unrelated",
            "# pin: alpha begin",
            "two",
            "# pin: alpha end",
        ])
        ranges, _ = migrate.find_ranges(text)
        self.assertEqual([(n, s, e) for n, s, e in ranges],
                         [("alpha", 0, 2), ("alpha", 4, 6)])


class MigrateAttrsetTests(unittest.TestCase):
    def test_plain_attrset(self):
        lines = ["alpha-pin = {", "  enable = true;", "};"]
        body = migrate.capture_attrset(lines, "alpha-pin")
        self.assertEqual(body, ["  enable = true;"])

    def test_brace_inside_string(self):
        lines = ["alpha-pin = {", '  description = "keeps { braces } inside";', "};"]
        body = migrate.capture_attrset(lines, "alpha-pin")
        self.assertEqual(len(body), 1)

    def test_brace_inside_comment(self):
        lines = ["alpha-pin = {", "  enable = true; # unbalanced } in comment", "};"]
        body = migrate.capture_attrset(lines, "alpha-pin")
        self.assertEqual(len(body), 1)

    def test_nested_attrset(self):
        lines = [
            "alpha-pin = {",
            "  condition = {",
            '    type = "glibc-compat";',
            "  };",
            "};",
        ]
        body = migrate.capture_attrset(lines, "alpha-pin")
        self.assertEqual(len(body), 3)

    def test_absent_key(self):
        self.assertIsNone(migrate.capture_attrset(["other = {"], "alpha-pin"))


if __name__ == "__main__":
    unittest.main(verbosity=2)
