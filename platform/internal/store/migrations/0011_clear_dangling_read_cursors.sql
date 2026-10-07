-- Clear read cursors that point at messages the reader can no longer see.
--
-- `MessageForUser` filters soft-deleted messages out, so a cursor left behind
-- by a deleted message made the unreads sync fail for that user, which failed
-- their WebSocket Ready, which left the client on "Connecting" forever. One
-- unresolvable cursor must never cost someone their whole session.
--
-- The column is nullable and the read path already treats a missing cursor as
-- "nothing read yet", so clearing is the correct end state: the next Ready
-- reports the conversation as unread and the client re-acknowledges.
--
-- Re-runnable: every migration is applied on every boot.
UPDATE channel_reads cr
   SET last_message_id = NULL,
       updated_at      = now()
 WHERE cr.last_message_id IS NOT NULL
   AND NOT EXISTS (
       SELECT 1
         FROM messages m
        WHERE m.id = cr.last_message_id
          AND m.deleted_at IS NULL
   );