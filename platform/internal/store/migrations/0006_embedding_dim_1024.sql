-- Move memory embeddings from nomic (768) to Qwen3-Embedding (1024).
--
-- WHY: nomic-embed-text is the weaker of the two retrievers available here, and
-- it is only reachable through Ollama, which cannot serve a reranker at all.
-- Qwen3-Embedding-0.6B runs in the llama.cpp sidecar alongside
-- bge-reranker-v2-m3, so both halves of retrieval come from one backend.
--
-- EVERYTHING HERE IS CONDITIONAL, AND THAT IS THE WHOLE POINT.
--
-- Store.Migrate re-applies every embedded migration on every boot, on the
-- assumption that migrations are idempotent (IF NOT EXISTS). An earlier draft of
-- this file was not: it ran `UPDATE memory_embeddings SET embedding = NULL`
-- unconditionally, so every deployment silently wiped every vector in the table
-- and recall quietly degraded to "no memory" until someone noticed. The width
-- check below makes the destructive step happen exactly once.
--
-- Order inside the guarded block:
--   1. drop the HNSW index -- it is built over the old dimension and blocks the
--      ALTER outright;
--   2. null the column, because pgvector cannot cast vector(768) to vector(1024)
--      and will not invent values for a USING clause;
--   3. alter the type;
--   4. recreate the index.
--
-- Cards left with NULL vectors are simply not recalled: RecallMemoryCards inner
-- joins memory_embeddings and filters `embedding IS NOT NULL`, so recall degrades
-- to "no memory for that card" rather than returning nonsense. That is the right
-- failure direction -- a wrong vector is worse than a missing one.
--
-- Re-embed afterwards with scripts/memory-reembed.py.
--
-- NOTE ON A PARTIAL INDEX: `WHERE is_active` is not expressible here. is_active
-- lives on memory_cards, and a partial index predicate may only reference columns
-- of its own table. Denormalising is_active onto memory_embeddings would allow it
-- and is worth doing once the table is big enough for the filtered seq scan to
-- matter; at the current row count it would be pure ceremony.

DO $$
DECLARE
    current_dims integer;
BEGIN
    -- For pgvector, atttypmod is the dimension count.
    SELECT atttypmod INTO current_dims
      FROM pg_attribute
     WHERE attrelid = 'memory_embeddings'::regclass
       AND attname = 'embedding'
       AND NOT attisdropped;

    IF current_dims IS NOT NULL AND current_dims <> 1024 THEN
        RAISE NOTICE 'memory_embeddings.embedding is %-dim; widening to 1024 and '
                      'clearing vectors -- run scripts/memory-reembed.py afterwards',
                      current_dims;

        EXECUTE 'DROP INDEX IF EXISTS memory_embeddings_hnsw';
        EXECUTE 'UPDATE memory_embeddings SET embedding = NULL';
        EXECUTE 'ALTER TABLE memory_embeddings ALTER COLUMN embedding TYPE vector(1024)';
        EXECUTE 'CREATE INDEX IF NOT EXISTS memory_embeddings_hnsw '
                'ON memory_embeddings USING hnsw (embedding vector_cosine_ops)';
    ELSE
        RAISE NOTICE 'memory_embeddings.embedding already %-dim; nothing to do',
                      current_dims;
    END IF;
END
$$;

CREATE INDEX IF NOT EXISTS memory_embeddings_user_idx
    ON memory_embeddings (user_id);

COMMENT ON COLUMN memory_embeddings.embedding IS
  'Qwen3-Embedding-0.6B via the llama.cpp sidecar (1024 dims). Re-embed with scripts/memory-reembed.py after widening.';
