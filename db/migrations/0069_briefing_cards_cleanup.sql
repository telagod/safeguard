-- Retire the legacy AI-curated briefing_cards table. Preserve the display
-- target/provider it carried on findings.result_meta before dropping it.

UPDATE findings f
SET result_meta = jsonb_set(COALESCE(f.result_meta, '{}'::jsonb), '{target}', to_jsonb(b.target), true)
FROM (
    SELECT DISTINCT ON (finding_id) finding_id, target
    FROM briefing_cards
    WHERE target <> ''
    ORDER BY finding_id, CASE WHEN verdict IN ('confirmed', 'limited') THEN 0 ELSE 1 END, id
) b
WHERE f.id = b.finding_id
  AND COALESCE(f.result_meta->>'target', '') = '';

UPDATE findings f
SET result_meta = jsonb_set(COALESCE(f.result_meta, '{}'::jsonb), '{provider}', to_jsonb(b.provider), true)
FROM (
    SELECT DISTINCT ON (finding_id) finding_id, provider
    FROM briefing_cards
    WHERE provider <> ''
    ORDER BY finding_id, CASE WHEN verdict IN ('confirmed', 'limited') THEN 0 ELSE 1 END, id
) b
WHERE f.id = b.finding_id
  AND COALESCE(f.result_meta->>'provider', '') = '';

DROP TABLE IF EXISTS briefing_cards;
