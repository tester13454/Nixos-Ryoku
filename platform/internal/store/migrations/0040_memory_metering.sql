-- Memory metering (WS-C): per-user byte accounting, maintained
-- incrementally -- no full-table scans on the hot path.
--
-- The meter counts stored embedding rows only (L2 summaries, L3
-- triples, L1 facts that made it to cards): each row is the JSONB
-- content plus a flat 4KB embedding allowance (1024 dims x 4 bytes).
-- The SQL function is the single owner of the math so the Go writer
-- and the Python worker cannot drift.
CREATE TABLE IF NOT EXISTS user_memory_bytes (
    user_id    UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    bytes      BIGINT NOT NULL DEFAULT 0 CHECK (bytes >= 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- The one owner of meter math. card_bytes is pg_column_size(content)
-- plus the embedding allowance; NULL vectors (failed embeds) count
-- the row only. content is TEXT (0001 schema), accepted as anyexpr.
CREATE OR REPLACE FUNCTION memory_card_bytes(p_content TEXT, p_has_vector BOOLEAN)
RETURNS BIGINT LANGUAGE sql IMMUTABLE AS $$
  SELECT COALESCE(pg_column_size(p_content), 0)
       + CASE WHEN p_has_vector THEN 4096 ELSE 64 END
$$;

-- Delta helper: called inside the writer's transaction.
CREATE OR REPLACE FUNCTION bump_memory_bytes(p_user UUID, p_delta BIGINT)
RETURNS VOID LANGUAGE sql AS $$
  INSERT INTO user_memory_bytes (user_id, bytes, updated_at)
  VALUES (p_user, GREATEST(0, p_delta), now())
  ON CONFLICT (user_id) DO UPDATE
    SET bytes = GREATEST(0, user_memory_bytes.bytes + p_delta),
        updated_at = now()
$$;
