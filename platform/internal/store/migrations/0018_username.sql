-- The name the character calls the reader (plan WS12 / card macros).
--
-- Separate from display_name on purpose. display_name is what the account is
-- called in the interface and doubles as a fallback for the prompt; it was also
-- being defaulted to the email address at registration, which meant `{{user}}`
-- could expand to somebody's email and be sent to the model on every turn.
--
-- Deliberately not unique. This is a prompt-facing name, not an identity: making
-- it unique would turn "set your username" into an account-existence oracle for
-- the value, which is the same enumeration problem the register route used to
-- have.
ALTER TABLE users
    ADD COLUMN IF NOT EXISTS username TEXT;

-- A stored name has to survive being written into a prompt verbatim.
-- Re-runnable: a previous attempt that got this far has no way for the next run
-- to know the constraint already exists, so drop-then-add.
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_username_shape;
ALTER TABLE users
    ADD CONSTRAINT users_username_shape
    CHECK (
        username IS NULL
        OR (
            char_length(username) BETWEEN 1 AND 40
            AND username !~ '[[:cntrl:]]'
        )
    ) NOT VALID;
