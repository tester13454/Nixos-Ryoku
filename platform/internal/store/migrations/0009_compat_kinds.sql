-- Widen the compat_ids kind gate for the two late additions: catalog handles
-- (public-catalog rows) and session handles (login session ids). The Go
-- allowlist in Store.CompatID changed first and production inserts started
-- failing closed at this CHECK, which is the layered validation working as
-- designed. Dropping and re-adding keeps the statement re-runnable: every
-- migration applies on every boot.
ALTER TABLE compat_ids DROP CONSTRAINT IF EXISTS compat_ids_kind_check;
ALTER TABLE compat_ids ADD CONSTRAINT compat_ids_kind_check
    CHECK (kind IN ('user', 'character-user', 'server', 'channel', 'message', 'catalog', 'session'));
