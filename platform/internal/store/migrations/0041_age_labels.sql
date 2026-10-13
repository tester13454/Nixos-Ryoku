-- Shadow-label join view (promotion dossier).
--
-- Joins shadow verdicts with the main-DB outcomes that become labels:
-- the account's current hold/suspension/earning state. Reviewer
-- verdicts live in the SEPARATE review database (no cross-DB join is
-- possible by design), so the Go dossier job joins those in
-- application-side; this view holds the main-DB half.
CREATE OR REPLACE VIEW age_shadow_labels AS
SELECT
    v.user_id,
    v.verdict              AS model_verdict,
    v.p_speaker_role,
    v.p_states_own_age,
    v.p_adult_evidence,
    v.reasons,
    v.rung0_score,
    v.model,
    v.classified_at,
    u.age_hold,
    u.suspended,
    u.coin_earning_blocked,
    -- Crude agreement signal for the dossier: model BAN + account
    -- later suspended/held corroborates; model SAFE + hold contradicts;
    -- HOLD abstains. Reviewer verdicts join in app-side (review DB).
    CASE
      WHEN v.verdict = 'BAN'  AND (u.suspended OR u.age_hold) THEN 'corroborated'
      WHEN v.verdict = 'SAFE' AND (u.suspended OR u.age_hold) THEN 'contradicted'
      WHEN v.verdict = 'HOLD' THEN 'abstained'
      ELSE 'pending_outcome'
    END AS agreement
FROM age_shadow_verdicts v
JOIN users u ON u.id = v.user_id;
