-- Observed-at: when the fact became true, as opposed to when we extracted it.
--
-- Supersession used to order candidates by created_at, which is the extraction
-- timestamp. That is wrong the moment anything other than live conversation
-- writes memory, because it makes the *last writer win* rather than the *most
-- recent fact*:
--
--   conversation A (older)  "I live in Lisbon"
--   conversation B (newer)  "Recently I moved to Berlin"
--
-- Backfilling A after B retires Berlin and reinstates Lisbon, so the store ends
-- up asserting the opposite of what the user last said. observed_at carries the
-- timestamp of the newest source message a card was folded from, and the
-- retirement ordering in worker.upsert_facts uses it.
--
-- Bi-temporal note: observed_at is *when the world was*, valid_from/valid_to are
-- *when we believed it*. That distinction is the whole reason this column
-- exists -- conflating them is what produced the inverted location above.

-- Added nullable first, deliberately. With `DEFAULT now()` the new column is
-- populated with the *migration* timestamp for every existing row, which then
-- defeats any backfill guarded by "observed_at is still the old value" -- the
-- guard matches nothing and the column silently keeps migration time forever.
-- Order matters: add -> backfill -> default -> NOT NULL.
ALTER TABLE memory_cards
    ADD COLUMN IF NOT EXISTS observed_at TIMESTAMPTZ;

-- Backfill from the source conversation where we still have it. Rows whose
-- conversation is gone keep created_at, which is the best available guess and is
-- strictly no worse than the previous behaviour of always using created_at.
--
-- This uses the newest message in the conversation, not the exact message a
-- given fact came from: message-level provenance is not tracked, so a fact from
-- turn 2 is stamped with turn 8's time. Within a conversation that is almost
-- always harmless -- people do not usually retract a fact they just stated --
-- and it is still far better than extraction time, which moves wholesale
-- whenever a backfill runs.
UPDATE memory_cards c
   SET observed_at = COALESCE(
       (SELECT max(m.created_at) FROM messages m WHERE m.conversation_id = c.conversation_id),
       c.created_at)
 WHERE observed_at IS NULL;

ALTER TABLE memory_cards
    ALTER COLUMN observed_at SET DEFAULT now(),
    ALTER COLUMN observed_at SET NOT NULL;

-- Slot arbitration reads active rows for one (user, character, slot) and picks
-- the newest observed fact. Without this the sort falls back to a seq scan on a
-- table that is small now and will not stay small.
CREATE INDEX IF NOT EXISTS memory_cards_slot_observed_idx
    ON memory_cards (user_id, COALESCE(character_id, ''), slot_key, observed_at DESC)
    WHERE is_active AND slot_key <> '';
