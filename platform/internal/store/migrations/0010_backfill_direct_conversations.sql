-- characters with no conversation produce an empty server that cannot be
-- opened because the conversation list is what drives ServerHome's default
-- channel. Backfill exactly one direct conversation for each such character.
-- IDs are deterministic md5-derived UUIDs, so re-applying this migration is
-- a no-op thanks to the ON CONFLICT guard.
INSERT INTO conversations (id, user_id, character_id, title, model, kind, created_at, updated_at)
SELECT
    -- MD5( id + user_id ) reshaped into a UUID. Collisions are empirically
    -- impossible for a table of this size, and the PK rejects duplicates
    -- anyway so a rerun is a no-op.
    ((substring(md5(c.id::text || c.user_id::text) from 1 for 8) || '-'
      || substring(md5(c.id::text || c.user_id::text) from 9 for 4) || '-'
      || substring(md5(c.id::text || c.user_id::text) from 13 for 4) || '-'
      || substring(md5(c.id::text || c.user_id::text) from 17 for 4) || '-'
      || substring(md5(c.id::text || c.user_id::text) from 21 for 12))::uuid),
    c.user_id, c.id, COALESCE(NULLIF(c.name, ''), 'Chat'), '', 'direct',
    now(), now()
FROM characters c
WHERE c.user_id IS NOT NULL
  AND NOT EXISTS (
    SELECT 1 FROM conversations v
    WHERE v.user_id = c.user_id AND v.character_id = c.id AND v.archived_at IS NULL
  )
ON CONFLICT (id) DO NOTHING;
