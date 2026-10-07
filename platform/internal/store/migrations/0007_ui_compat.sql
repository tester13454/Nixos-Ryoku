-- Group rooms, speaker attribution, message state, compatibility identity, and
-- sync cursors.
--
-- Conversations already supported one assistant, and the group-chat billing
-- flag existed before the product did. These additions close that gap without
-- touching the legacy direct-conversation happy path:
--
-- * `conversations.kind` distinguishes `direct` (at most one character, the
--   pre-existing shape) from `group` (an explicit participant list).
-- * `group_conversation_characters` is the source of truth for group membership.
--   The Stoat `Group` recipients are a projection of this table, not a copy.
-- * Messages carry their own speaker. Existing one-character conversations keep
--   working because readers fall back to the conversation-level character when
--   a legacy assistant row predates per-message attribution.
-- * `pinned_at` supports Stoat message pins. Soft deletion keeps tombstoned
--   transcripts readable by the owner without leaking removed rows to readers.
-- * `compat_ids` are Stoat-visible 26-character IDs. Platform internals stay out
--   of URLs and realtime payloads, and one mapping row makes lookup reversible.
-- * `compat_settings` carries only the four settings keys the fork syncs. It is
--   not a general key-value store.
-- * `channel_reads` are the only server-side read state, keyed by platform
--   conversation; Stoat channel IDs are resolved before reads/writes.
ALTER TABLE conversations
    ADD COLUMN IF NOT EXISTS kind TEXT NOT NULL DEFAULT 'direct'
        CHECK (kind IN ('direct', 'group'));

-- Compatibility deletion archives rather than purges. History stays auditable
-- and downstream memory rows keep their conversation link, while read paths
-- exclude archived rooms from navigation, recall, and search.
ALTER TABLE conversations
    ADD COLUMN IF NOT EXISTS archived_at TIMESTAMPTZ;
CREATE INDEX IF NOT EXISTS conversations_user_archived_idx
    ON conversations (user_id, archived_at, updated_at DESC);

ALTER TABLE messages
    ADD COLUMN IF NOT EXISTS author_user_id UUID REFERENCES users(id) ON DELETE CASCADE,
    ADD COLUMN IF NOT EXISTS character_id TEXT REFERENCES characters(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS reply_to_message_id UUID REFERENCES messages(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS client_nonce TEXT,
    ADD COLUMN IF NOT EXISTS edited_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS pinned_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS deleted_at TIMESTAMPTZ;

-- Existing user-authored turns belong to each conversation's owner, and existing
-- assistant turns belong to that conversation's character. Message authors were
-- previously implicit in (conversation, role); making that explicit keeps old
-- transcripts readable by the compatibility layer without changing their text.
UPDATE messages m
   SET author_user_id = c.user_id
  FROM conversations c
 WHERE m.conversation_id = c.id
   AND m.role = 'user'
   AND m.author_user_id IS NULL;

UPDATE messages m
   SET character_id = c.character_id
  FROM conversations c
 WHERE m.conversation_id = c.id
   AND m.role = 'assistant'
   AND m.character_id IS NULL
   AND c.character_id IS NOT NULL;

-- A nonce replays the same platform write instead of storing another turn. It
-- is scoped to a conversation because two rooms may independently repeat the
-- same short draft.
CREATE UNIQUE INDEX IF NOT EXISTS messages_conversation_nonce_uniq
    ON messages (conversation_id, client_nonce)
    WHERE client_nonce IS NOT NULL;

CREATE TABLE IF NOT EXISTS group_conversation_characters (
    conversation_id UUID NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    character_id    TEXT NOT NULL REFERENCES characters(id) ON DELETE CASCADE,
    position        INTEGER NOT NULL DEFAULT 0 CHECK (position >= 0),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (conversation_id, character_id)
);
CREATE INDEX IF NOT EXISTS group_conversation_characters_character_idx
    ON group_conversation_characters (character_id);

CREATE TABLE IF NOT EXISTS message_reply_links (
    message_id        UUID NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
    target_message_id UUID NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
    position          INTEGER NOT NULL DEFAULT 0 CHECK (position >= 0),
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (message_id, target_message_id),
    CHECK (message_id <> target_message_id)
);
CREATE INDEX IF NOT EXISTS message_reply_links_message_idx
    ON message_reply_links (message_id, position);

CREATE TABLE IF NOT EXISTS message_reactions (
    message_id UUID NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    emoji      TEXT NOT NULL CHECK (char_length(emoji) BETWEEN 1 AND 64),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (message_id, user_id, emoji)
);
CREATE INDEX IF NOT EXISTS message_reactions_message_idx
    ON message_reactions (message_id);

CREATE TABLE IF NOT EXISTS channel_reads (
    user_id         UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    conversation_id UUID NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    last_message_id UUID REFERENCES messages(id) ON DELETE SET NULL,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, conversation_id)
);

CREATE TABLE IF NOT EXISTS compat_ids (
    kind        TEXT NOT NULL CHECK (kind IN ('user', 'character-user', 'server', 'channel', 'message')),
    platform_id TEXT NOT NULL,
    compat_id   TEXT NOT NULL CHECK (compat_id ~ '^[0-9A-HJKMNP-TV-Z]{26}$'),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (kind, platform_id),
    UNIQUE (compat_id)
);

-- Only the four local Stoat stores that sync are persisted. This table is not a
-- generic settings backend: unrecognised keys are rejected by the API.
CREATE TABLE IF NOT EXISTS compat_settings (
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    key        TEXT NOT NULL CHECK (key IN ('ordering', 'notifications', 'release-notes', 'server-folders')),
    revision   BIGINT NOT NULL CHECK (revision >= 0),
    value      TEXT NOT NULL CHECK (char_length(value) <= 65536),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, key)
);
