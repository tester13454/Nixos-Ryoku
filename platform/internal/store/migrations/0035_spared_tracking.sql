-- Spare tracking on case rosters (linkage-floor follow-up).
--
-- Fire-time review spares roster members whose own flags miss the floor
-- instead of banning on membership. A spare is not an acquittal: the
-- member stays in its case and is re-scored every pass, and consecutive
-- spares count here so a persistently-linked account escalates to a
-- corroborating flag rather than vanishing from attention. The count
-- lives on the membership row (not the account) because a streak is a
-- property of one case's life, not of the person.
ALTER TABLE enforcement_case_members
    ADD COLUMN IF NOT EXISTS spared_count INT NOT NULL DEFAULT 0;
