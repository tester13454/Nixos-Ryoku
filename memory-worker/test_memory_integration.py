"""Integration tests for memory upsert and the extraction watermark.

These run the real worker functions against a real Postgres, because the bugs
worth catching here live in the interaction between the Python slot logic and
the SQL invariants (the partial unique index in particular). relations.py is
unit-tested separately; this file covers what only a database can show.

Runs against a scratch database that is created and dropped automatically.
Requires psycopg3. The `vector` extension is skipped if pgvector is not yet
installed on the cluster, since activation installs it.
"""

import os
import sys
import unittest
from datetime import datetime, timezone
import uuid
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

import psycopg  # noqa: E402

import worker  # noqa: E402
from relations import slot_key  # noqa: E402

MIGRATIONS = Path(__file__).resolve().parent.parent / "platform" / "internal" / "store" / "migrations"
ADMIN_DSN = os.environ.get(
    "MEM_ADMIN_DSN", "postgres:///postgres?host=/run/postgresql&user=postgres"
)
SCRATCH = "memworker_test"


def dsn_for(db):
    return f"postgres:///{db}?host=/run/postgresql&user=platform"


def admin_dsn_for(db):
    return f"postgres:///{db}?host=/run/postgresql&user=postgres"


def ensure_vector():
    """Install pgvector as the superuser, the way production does.

    pgvector is not a `trusted` extension, so the `platform` role cannot
    create it. Production installs it via the platform-pgvector-init oneshot
    (running as postgres) before platform.service applies migrations. The test
    reproduces that exact ordering rather than working around it, so it keeps
    exercising the real privilege split.

    `pg_available_extensions` is the wrong signal here: it reports available
    extensions to every role, so it cannot distinguish "absent from the
    cluster" from "present but not creatable by this role".
    """
    try:
        with psycopg.connect(admin_dsn_for(SCRATCH), autocommit=True) as c:
            with c.cursor() as cur:
                cur.execute("CREATE EXTENSION IF NOT EXISTS vector")
    except psycopg.Error as e:
        raise unittest.SkipTest(f"pgvector unavailable: {e}")


def apply_migrations(conn):
    """Apply every embedded migration as the application role."""
    for f in sorted(MIGRATIONS.glob("*.sql")):
        with conn.cursor() as cur:
            cur.execute(f.read_text())
    conn.commit()


def drop_scratch():
    with psycopg.connect(ADMIN_DSN, autocommit=True) as c:
        with c.cursor() as cur:
            # Terminate stragglers: a failed setUpClass leaves its connection
            # open, and DROP DATABASE refuses while one is attached.
            cur.execute(
                "SELECT pg_terminate_backend(pid) FROM pg_stat_activity "
                "WHERE datname=%s AND pid <> pg_backend_pid()",
                (SCRATCH,),
            )
            cur.execute(f"DROP DATABASE IF EXISTS {SCRATCH}")
            cur.execute(f"CREATE DATABASE {SCRATCH} OWNER platform")


class Base(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        drop_scratch()
        # Superuser installs the extension first, then the application role
        # migrates -- the same order as platform-pgvector-init.service followed
        # by platform.service on a real boot.
        ensure_vector()
        cls.conn = psycopg.connect(dsn_for(SCRATCH))
        apply_migrations(cls.conn)
        with cls.conn.cursor() as cur:
            cur.execute(
                "INSERT INTO users (id,email,display_name,password_hash) "
                "VALUES (%s,%s,%s,'x')",
                (str(uuid.uuid4()), f"{uuid.uuid4()}@t.test", "tester"),
            )
            cur.execute("SELECT id FROM users LIMIT 1")
            cls.user_id = cur.fetchone()[0]
        cls.conn.commit()

    @classmethod
    def tearDownClass(cls):
        cls.conn.close()
        drop_scratch()

    def setUp(self):
        # Each test needs a clean slate: setUpClass runs once per class, so
        # without this the facts from one test leak into the next.
        self.conn.rollback()
        with self.conn.cursor() as cur:
            cur.execute(
                "TRUNCATE memory_embeddings, memory_cards, memory_state, "
                "messages, conversations, characters RESTART IDENTITY CASCADE"
            )
        self.conn.commit()

    def active_triples(self, subject=None):
        with self.conn.cursor() as cur:
            if subject:
                cur.execute(
                    "SELECT subject,predicate,object FROM memory_cards "
                    "WHERE user_id=%s AND layer='L3' AND is_active "
                    "AND subject=%s ORDER BY object",
                    (self.user_id, subject),
                )
            else:
                cur.execute(
                    "SELECT subject,predicate,object FROM memory_cards "
                    "WHERE user_id=%s AND layer='L3' AND is_active "
                    "ORDER BY subject,object",
                    (self.user_id,),
                )
            return cur.fetchall()

    def upsert(self, triples, character_id=None, observed_at=None):
        return worker.upsert_facts(
            self.conn, self.user_id, character_id, None, triples, observed_at
        )


class TestGap1Supersession(Base):
    """Contradictions retire the prior value instead of coexisting."""

    def test_location_contradiction_supersedes(self):
        w1, s1, r1, _cards, _rej = self.upsert([("alex", "lives in", "Lisbon")])
        self.assertEqual((w1, s1, r1), (1, 0, 0))

        w2, s2, r2, _c2, _rej = self.upsert([("alex", "moved to", "Berlin")])
        self.assertEqual(r2, 1, "prior location should be retired")
        self.assertEqual(
            self.active_triples("alex"), [("alex", "moved to", "Berlin")]
        )

    def test_repetition_is_not_a_contradiction(self):
        """Re-stating the same value must not create a second card."""
        self.upsert([("alex", "lives in", "Lisbon")])
        w, s, r, _c, _rej = self.upsert([("alex", "lives in", "Lisbon")])
        self.assertEqual((w, s, r), (0, 1, 0))
        self.assertEqual(len(self.active_triples("alex")), 1)

    def test_retired_row_records_lineage(self):
        """History stays auditable: valid_to and superseded_by are set."""
        self.upsert([("alex", "lives in", "Lisbon")])
        self.upsert([("alex", "moved to", "Berlin")])
        with self.conn.cursor() as cur:
            cur.execute(
                "SELECT is_active, valid_to IS NOT NULL, superseded_by IS NOT NULL "
                "FROM memory_cards WHERE object='Lisbon'"
            )
            row = cur.fetchone()
        self.assertEqual(row[0], False)
        self.assertTrue(row[1], "valid_to must be stamped on retirement")
        self.assertTrue(row[2], "superseded_by must link to the replacement")

    def test_multi_valued_relations_coexist(self):
        """A person can study several things; neither retires the other."""
        self.upsert([("alex", "studies", "dolphins")])
        w, s, r, _c, _rej = self.upsert([("alex", "studies", "whales")])
        self.assertEqual(r, 0, "multi-valued facts must not retire each other")
        self.assertEqual(w, 1)
        self.assertEqual(len(self.active_triples("alex")), 2)

    def test_historical_fact_does_not_retire_present_tense(self):
        """'lived in Boston' is true without displacing 'lives in Berlin'."""
        self.upsert([("alex", "lives in", "Berlin")])
        w, s, r, _c, _rej = self.upsert([("alex", "lived in", "Boston")])
        self.assertEqual(r, 0, "a past-tense mention is not a contradiction")
        objects = {o for _su, _p, o in self.active_triples("alex")}
        self.assertIn("Berlin", objects)
        self.assertNotIn(
            "Boston", objects,
            "the historical fact is stored, but not as current state",
        )

    def test_historical_fact_is_retained_for_as_of_queries(self):
        self.upsert([("alex", "lives in", "Berlin")])
        self.upsert([("alex", "lived in", "Boston")])
        with self.conn.cursor() as cur:
            cur.execute(
                "SELECT count(*) FROM memory_cards WHERE object='Boston'"
            )
            self.assertEqual(cur.fetchone()[0], 1, "row is kept, just not active")

    def test_distinct_subjects_do_not_interfere(self):
        self.upsert([("alex", "lives in", "Lisbon")])
        self.upsert([("robin", "lives in", "Berlin")])
        self.assertEqual(len(self.active_triples()), 2)

    def test_two_characters_keep_separate_slots(self):
        """The unique index scope includes character_id."""
        with self.conn.cursor() as cur:
            cur.execute("INSERT INTO characters (id,name) VALUES ('c1','A')")
            cur.execute("INSERT INTO characters (id,name) VALUES ('c2','B')")
        self.conn.commit()
        self.upsert([("alex", "lives in", "Lisbon")], character_id="c1")
        w, s, r, _c, _rej = self.upsert([("alex", "moved to", "Berlin")], character_id="c2")
        self.assertEqual(r, 0, "different characters must not contradict")
        self.assertEqual(w, 1)


class TestGap3Watermark(Base):
    """Extraction advances a watermark instead of firing exactly once."""

    def make_conv(self, n_messages):
        with self.conn.cursor() as cur:
            cur.execute(
                "INSERT INTO conversations (id,user_id,title) VALUES (%s,%s,'t') "
                "RETURNING id",
                (str(uuid.uuid4()), self.user_id),
            )
            cid = cur.fetchone()[0]
            for i in range(n_messages):
                cur.execute(
                    "INSERT INTO messages (id,conversation_id,role,content) "
                    "VALUES (%s,%s,'user',%s)",
                    (str(uuid.uuid4()), cid, f"message body number {i} here"),
                )
        self.conn.commit()
        return cid

    def test_conversation_is_due_until_watermark_advances(self):
        cid = self.make_conv(worker.TRIGGER_EVERY + 1)
        due = [r[0] for r in worker.conversations_needing_work(self.conn)]
        self.assertIn(str(cid), due, "first pass must run")

        with self.conn.cursor() as cur:
            cur.execute(
                "SELECT id FROM messages WHERE conversation_id=%s "
                "ORDER BY created_at DESC LIMIT 1",
                (cid,),
            )
            newest = cur.fetchone()[0]
        worker.advance_watermark(
            self.conn, cid, worker.TRIGGER_EVERY + 1, newest
        )

        due = [r[0] for r in worker.conversations_needing_work(self.conn)]
        self.assertNotIn(
            str(cid), due,
            "must not re-run without new messages (the old permanent skip)",
        )

    def test_new_messages_make_it_due_again(self):
        cid = self.make_conv(worker.TRIGGER_EVERY + 1)
        with self.conn.cursor() as cur:
            cur.execute(
                "SELECT id FROM messages WHERE conversation_id=%s "
                "ORDER BY created_at DESC LIMIT 1",
                (cid,),
            )
            newest = cur.fetchone()[0]
        worker.advance_watermark(
            self.conn, cid, worker.TRIGGER_EVERY + 1, newest
        )
        for i in range(worker.TRIGGER_EVERY):
            with self.conn.cursor() as cur:
                cur.execute(
                    "INSERT INTO messages (id,conversation_id,role,content) "
                    "VALUES (%s,%s,'user',%s)",
                    (str(uuid.uuid4()), cid, f"follow up turn {i} padding text"),
                )
        self.conn.commit()
        due = [r[0] for r in worker.conversations_needing_work(self.conn)]
        self.assertIn(str(cid), due, "new turns must re-trigger extraction")

    def test_watermark_only_reads_the_new_tail(self):
        cid = self.make_conv(4)
        with self.conn.cursor() as cur:
            cur.execute(
                "SELECT id FROM messages WHERE conversation_id=%s "
                "ORDER BY created_at ASC LIMIT 1",
                (cid,),
            )
            first = cur.fetchone()[0]
        for i in range(3):
            with self.conn.cursor() as cur:
                cur.execute(
                    "INSERT INTO messages (id,conversation_id,role,content) "
                    "VALUES (%s,%s,'user',%s)",
                    (str(uuid.uuid4()), cid, f"later turn {i} more text"),
                )
        self.conn.commit()
        lines, observed_at = worker.fetch_transcript_after(self.conn, cid, first)
        self.assertEqual(len(lines), 3, "only messages after the watermark")
        self.assertTrue(all("later turn" in ln for ln in lines))


class TestObservedAt(Base):
    """Supersession must follow when a fact was said, not when we extracted it.

    Ordering by extraction time makes the last writer win, so replaying an old
    conversation retires the user's current fact. That produced a store
    asserting "alex lives in Lisbon" after the user had said they moved to
    Berlin, purely because the older conversation was processed second.
    """

    def test_older_observation_does_not_retire_newer(self):
        new_fact = datetime(2026, 10, 2, 11, 7, tzinfo=timezone.utc)
        old_fact = datetime(2026, 10, 2, 11, 0, tzinfo=timezone.utc)

        # The current fact is written first, as a backfill would.
        self.upsert([("alex", "moved to", "Berlin")], observed_at=new_fact)
        # An older conversation is replayed afterwards.
        self.upsert([("alex", "lives in", "Lisbon")], observed_at=old_fact)

        active = [
            (pred, obj) for _subj, pred, obj in self.active_triples("alex")
            if obj in ("Berlin", "Lisbon")
        ]
        self.assertEqual(
            active, [("moved to", "Berlin")],
            "the older observation must not supersede the newer one",
        )

    def test_newer_observation_does_supersede(self):
        old_fact = datetime(2026, 10, 2, 11, 0, tzinfo=timezone.utc)
        new_fact = datetime(2026, 10, 2, 11, 7, tzinfo=timezone.utc)
        self.upsert([("alex", "lives in", "Lisbon")], observed_at=old_fact)
        self.upsert([("alex", "moved to", "Berlin")], observed_at=new_fact)
        active = [
            (pred, obj) for _subj, pred, obj in self.active_triples("alex")
            if obj in ("Berlin", "Lisbon")
        ]
        self.assertEqual(active, [("moved to", "Berlin")])

    def test_observed_at_is_recorded(self):
        when = datetime(2026, 10, 2, 11, 7, tzinfo=timezone.utc)
        self.upsert([("alex", "works as", "nurse")], observed_at=when)
        with self.conn.cursor() as cur:
            cur.execute(
                "SELECT observed_at FROM memory_cards "
                "WHERE user_id=%s AND object='nurse'",
                (self.user_id,),
            )
            got = cur.fetchone()[0]
        self.assertEqual(got, when)


class TestTimeObjectRejection(Base):
    """A bare time expression is not a fact and must never be stored."""

    def test_time_expression_objects_are_rejected(self):
        for obj in ("last week", "next month", "yesterday", "tonight"):
            with self.subTest(obj=obj):
                w, _s, _r, _c, rejected = self.upsert(
                    [("alex", "has a new job", obj)]
                )
                self.assertEqual(w, 0, f"{obj!r} should not be stored")
                self.assertEqual(rejected, 1, f"{obj!r} should be counted as rejected")

    def test_real_objects_are_still_accepted(self):
        for obj in ("Berlin", "St Brigids Hospital", "penicillin"):
            with self.subTest(obj=obj):
                w, _s, _r, _c, rejected = self.upsert([("alex", "lives in", obj)])
                self.assertEqual(w, 1, f"{obj!r} is a thing and must be stored")
                self.assertEqual(rejected, 0)


if __name__ == "__main__":
    unittest.main(verbosity=2)
