-- Unified Results model: one result record is one findings row.
-- Classification (kind, dedup key, kind-specific metadata, operator note/tags)
-- lives on the finding itself; the AI briefing curator is no longer the source
-- of truth for kind. Existing status/report_state semantics are untouched.

ALTER TABLE findings ADD COLUMN IF NOT EXISTS result_kind TEXT NOT NULL DEFAULT '';
ALTER TABLE findings ADD COLUMN IF NOT EXISTS result_key TEXT NOT NULL DEFAULT '';
ALTER TABLE findings ADD COLUMN IF NOT EXISTS result_meta JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE findings ADD COLUMN IF NOT EXISTS result_note TEXT NOT NULL DEFAULT '';
ALTER TABLE findings ADD COLUMN IF NOT EXISTS result_tags JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE findings ADD COLUMN IF NOT EXISTS result_marked_by TEXT NOT NULL DEFAULT '';
ALTER TABLE findings ADD COLUMN IF NOT EXISTS result_marked_at TIMESTAMPTZ;

-- Backfill kind from the legacy briefing cards, preferring confirmed/limited
-- cards and otherwise taking the best available card for the finding.
UPDATE findings f
SET result_kind = m.result_kind
FROM (
    SELECT DISTINCT ON (c.finding_id)
        c.finding_id,
        CASE c.kind
            WHEN 'credential' THEN 'credential'
            WHEN 'api_key' THEN 'credential'
            WHEN 'token' THEN 'credential'
            WHEN 'admin_access' THEN 'access'
            WHEN 'service_exposure' THEN 'access'
            WHEN 'exposed_data' THEN 'data'
            WHEN 'info_leak' THEN 'data'
            WHEN 'vulnerability' THEN 'vulnerability'
            ELSE ''
        END AS result_kind
    FROM briefing_cards c
    ORDER BY c.finding_id,
             CASE WHEN c.verdict IN ('confirmed', 'limited') THEN 0 ELSE 1 END,
             c.id
) m
WHERE f.id = m.finding_id
  AND f.result_kind = ''
  AND m.result_kind <> '';

-- Fallback for findings with no card: derive from the mechanical taxonomy.
-- The token sets below mirror db.DeriveResultKind.
UPDATE findings f
SET result_kind = CASE
    WHEN LOWER(COALESCE(f.vulnclass, '')) IN
             ('credential_exposure', 'ai_key_leak', 'secrets_config_leak', 'ai_llm_keys')
      OR LOWER(COALESCE(f.finding_category, '')) IN
             ('credential_exposure', 'ai_key_leak', 'secrets_config_leak', 'ai_llm_keys')
        THEN 'credential'
    WHEN LOWER(COALESCE(f.vulnclass, '')) IN
             ('rce', 'idor', 'ssrf', 'sqli', 'xss', 'path_traversal', 'file_upload', 'xxe',
              'open_redirect', 'rate_limit_dos', 'csrf', 'cors')
      OR LOWER(COALESCE(f.finding_category, '')) IN
             ('rce', 'idor', 'ssrf', 'sqli', 'xss', 'path_traversal', 'file_upload', 'xxe',
              'open_redirect', 'rate_limit_dos', 'csrf', 'cors')
        THEN 'vulnerability'
    WHEN LOWER(COALESCE(f.vulnclass, '')) IN ('storage_misconfig', 'info_disclosure')
      OR LOWER(COALESCE(f.finding_category, '')) IN ('storage_misconfig', 'info_disclosure')
        THEN 'data'
    WHEN LOWER(COALESCE(f.vulnclass, '')) IN
             ('data_infra_unauth', 'ai_llm_endpoints', 'ai_endpoint_exposure', 'cloud_iam_vcs',
              'cloud_iam_leak', 'misconfiguration', 'unauth_access', 'auth_bypass',
              'broken_access_control', 'network_other')
      OR LOWER(COALESCE(f.finding_category, '')) IN
             ('data_infra_unauth', 'ai_llm_endpoints', 'ai_endpoint_exposure', 'cloud_iam_vcs',
              'cloud_iam_leak', 'misconfiguration', 'unauth_access', 'auth_bypass',
              'broken_access_control', 'network_other')
        THEN 'access'
    ELSE f.result_kind
END
WHERE f.result_kind = ''
  AND NOT EXISTS (SELECT 1 FROM briefing_cards c WHERE c.finding_id = f.id);

-- Backfill dedup keys: a credential card with a stable secret fingerprint gives
-- a cross-finding credential key; everything else falls back to its own row id.
UPDATE findings f
SET result_key = 'cred:' || c.secret_sha16
FROM (
    SELECT DISTINCT ON (b.finding_id)
        b.finding_id,
        b.secret_sha16
    FROM briefing_cards b
    WHERE b.kind IN ('credential', 'api_key', 'token')
      AND b.secret_sha16 <> ''
    ORDER BY b.finding_id,
             CASE WHEN b.verdict IN ('confirmed', 'limited') THEN 0 ELSE 1 END,
             b.id
) c
WHERE f.id = c.finding_id
  AND f.result_key = ''
  AND c.secret_sha16 <> '';

UPDATE findings
SET result_key = 'finding:' || id
WHERE result_key = '';

CREATE INDEX IF NOT EXISTS idx_findings_result_kind ON findings(result_kind)
    WHERE result_kind <> '';
CREATE INDEX IF NOT EXISTS idx_findings_result_key ON findings(result_key)
    WHERE result_key <> '';
