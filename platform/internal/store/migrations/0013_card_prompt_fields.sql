-- The rest of the character card.
--
-- The prompt builder already had name, personality and scenario. These are the
-- fields that were being dropped on the floor, and each one costs real quality:
--
--   * description is where most cards put the character. A card whose whole
--     personality lives there was reaching the model as a name and nothing else.
--   * mes_example is the author's own demonstration of the character's voice.
--     Models imitate demonstrated style far more reliably than instructed style.
--   * first_mes was already stored but never read; it is what establishes the
--     opening scene and, by example, the expected reply length.
--   * alternate_greetings are alternative openers, so a new chat can start a
--     different way without a second card.
--   * system_prompt and post_history_instructions are the card author's own
--     instructions, and the spec gives them precedence over ours: the trailing
--     one lands after the transcript, where research says models weight it most.
--
-- All are nullable/with defaults so existing cards keep working untouched.
ALTER TABLE characters
    ADD COLUMN IF NOT EXISTS description TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS mes_example TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS alternate_greetings TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS system_prompt TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS post_history_instructions TEXT NOT NULL DEFAULT '';