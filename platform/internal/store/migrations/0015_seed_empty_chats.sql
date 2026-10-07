-- Open the chats that were created with nothing in them.
--
-- A direct conversation used to be created without seeding the character's
-- greeting, so a freshly cloned character looked like a blank slate: the reader
-- saw only the intro card and had to type before anything happened. Nothing was
-- wrong with the stored greeting, it was simply never turned into a message.
--
-- Only conversations that are still completely empty are touched. A chat with
-- any history is someone's story in progress, and prepending a scene to it would
-- rewrite something they already read. The NOT EXISTS guard also makes this
-- migration idempotent, so re-running it is a no-op.
--
-- first_mes is preferred, then the card's alternate greetings, because a card
-- that ships alternatives has already told us the default opener is not the only
-- way in. Cards with neither are skipped: an empty chat with no scene available
-- is better than one with an invented opening line.
--
-- The opening scene is then marked read for its owner. It is not news, and a
-- backfilled scene that raised an unread badge on every empty chat the reader
-- ever had would be a louder version of the bug this migration fixes.
WITH seeded AS (
    INSERT INTO messages (id, conversation_id, character_id, role, content, model)
    SELECT
        gen_random_uuid(),
        v.id,
        ch.id,
        'assistant',
        COALESCE(
            NULLIF(btrim(ch.first_mes), ''),
            NULLIF(btrim(coalesce(ch.alternate_greetings[1], '')), '')
        ),
        ''
    FROM conversations v
    JOIN characters ch ON ch.id = v.character_id
    WHERE v.kind = 'direct'
      AND v.archived_at IS NULL
      AND ch.user_id IS NOT NULL
      AND NOT EXISTS (
        SELECT 1 FROM messages m WHERE m.conversation_id = v.id
      )
      AND COALESCE(
            NULLIF(btrim(ch.first_mes), ''),
            NULLIF(btrim(coalesce(ch.alternate_greetings[1], '')), '')
          ) IS NOT NULL
    RETURNING id, conversation_id
)
INSERT INTO channel_reads (user_id, conversation_id, last_message_id, updated_at)
SELECT v.user_id, s.conversation_id, s.id, now()
FROM seeded s
JOIN conversations v ON v.id = s.conversation_id
ON CONFLICT (user_id, conversation_id)
DO UPDATE SET last_message_id = EXCLUDED.last_message_id, updated_at = now();