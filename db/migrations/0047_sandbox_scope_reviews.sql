-- The release which introduced policy leases (0044) removed automatic
-- writers of operator grants. Earlier reason strings were caller supplied
-- and an upsert could retain a different original reason. They are hints,
-- never proof. Preserve the old row and its exact frozen entries separately
-- from the live decisions. Keep this history for the life of the task.
CREATE TABLE IF NOT EXISTS sandbox_scope_reviews (
  revision BIGSERIAL PRIMARY KEY,
  task_id BIGINT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  scope_id BIGINT NOT NULL,
  hint TEXT NOT NULL,
  original JSONB NOT NULL,
  frozen JSONB NOT NULL DEFAULT '[]',
  opened_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  decision TEXT CHECK (decision IN ('approve','reject','removed')),
  decided_at TIMESTAMPTZ,
  reviewer JSONB,
  reason TEXT,
  granted JSONB,
  regranted_at TIMESTAMPTZ,
  regranted_by JSONB,
  regrant_reason TEXT
);
CREATE UNIQUE INDEX IF NOT EXISTS sandbox_scope_review_pending
 ON sandbox_scope_reviews(task_id,scope_id) WHERE decision IS NULL OR (decision='reject' AND regranted_at IS NULL);
CREATE INDEX IF NOT EXISTS sandbox_scope_review_history
 ON sandbox_scope_reviews(task_id,scope_id,revision);

-- Never reconsider completed decisions on a repeated migration. A freshly
-- opened database has no rows to quarantine. Do not infer authorization
-- from an archived task, a derived source, or a legacy manual flag.
DROP TRIGGER IF EXISTS trg_sandbox_guard_review ON task_scope;
INSERT INTO sandbox_scope_reviews(task_id,scope_id,hint,original,frozen)
SELECT s.task_id,s.id,
  CASE
    WHEN s.reason LIKE 'Public egress auto-approved:%' THEN 'legacy_public'
    WHEN s.reason LIKE 'Network access approved by AI judge:%'
      OR s.reason LIKE 'Task scope approved by AI judge:%' THEN 'legacy_model'
    WHEN s.source <> 'manual' OR s.reason LIKE 'deep-dive finding #%' THEN 'legacy_derived'
    ELSE 'legacy_unverified'
  END,
  to_jsonb(s),
  CASE WHEN s.kind IN ('company','collection') THEN COALESCE((
    SELECT jsonb_agg(to_jsonb(e) ORDER BY e.kind,e.value) FROM task_scope_egress e
    WHERE e.task_id=s.task_id AND
        ((s.kind='company' AND e.company_id=s.company_id)
         OR (s.kind='collection' AND e.collection_id=s.collection_id))
  ),'[]'::jsonb) ELSE '[]'::jsonb END
FROM task_scope s
WHERE s.approved_by_operator AND s.kind IN ('root_domain','subdomain','ip','cidr','company','collection')
  AND (s.source<>'manual' OR s.expanded OR s.created_at<=COALESCE(
       (SELECT applied_at FROM schema_migrations WHERE version=44),'infinity'::timestamptz))
  AND NOT EXISTS (SELECT 1 FROM sandbox_scope_reviews r WHERE r.task_id=s.task_id AND r.scope_id=s.id);

-- This offline migration restricts many rows for the same task. Acquire
-- both table locks and the global policy lock, then replace the per-row
-- revocations with one revision per affected consumer. The trigger state,
-- new revisions and quarantine changes commit or roll back together.
ALTER TABLE task_scope DISABLE TRIGGER trg_scope_sandbox_revoke;
ALTER TABLE task_scope_egress DISABLE TRIGGER trg_frozen_sandbox_revoke;
SELECT lock_sandbox_policy(NULL,true);
UPDATE sandbox_policy_leases p SET revoked_at=clock_timestamp(),confirmed_at=NULL,
  revision=nextval('sandbox_revision_seq')
 WHERE p.active AND EXISTS (
   SELECT 1 FROM sandbox_scope_reviews r JOIN task_scope s ON s.task_id=r.task_id AND s.id=r.scope_id
    WHERE r.task_id=p.task_id AND r.decision IS NULL AND s.approved_by_operator);
UPDATE task_scope s SET approved_by_operator=false, expanded=true
FROM sandbox_scope_reviews r
WHERE r.task_id=s.task_id AND r.scope_id=s.id AND r.decision IS NULL AND s.approved_by_operator;
DELETE FROM task_scope_egress e USING task_scope s, sandbox_scope_reviews r
WHERE r.task_id=s.task_id AND r.scope_id=s.id AND r.decision IS NULL
  AND e.task_id=s.task_id AND
    ((s.kind='company' AND e.company_id=s.company_id)
     OR (s.kind='collection' AND e.collection_id=s.collection_id));
ALTER TABLE task_scope_egress ENABLE TRIGGER trg_frozen_sandbox_revoke;
ALTER TABLE task_scope ENABLE TRIGGER trg_scope_sandbox_revoke;

-- A duplicate add, sibling-IP promotion, retarget or ordinary delete cannot
-- substitute for a versioned review. FK cascades must still remove owners
-- and cannot grant rights. Review writes lock the original scope first.
CREATE OR REPLACE FUNCTION guard_sandbox_scope_review() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  -- The ordinary add route can spell one address using two kinds. Guard
  -- aliases before UPSERT as well as protecting the original row itself.
  IF TG_OP='INSERT' THEN
    IF NEW.approved_by_operator AND NEW.kind IN ('root_domain','subdomain','ip','cidr')
      AND EXISTS (SELECT 1 FROM sandbox_scope_reviews r
        JOIN task_scope s ON s.id=r.scope_id AND s.task_id=r.task_id
        WHERE r.task_id=NEW.task_id AND
          (r.decision IS NULL OR (r.decision='reject' AND r.regranted_at IS NULL))
          AND ((NEW.kind IN ('ip','cidr') AND s.kind IN ('ip','cidr') AND s.net=NEW.net)
            OR (NEW.kind IN ('root_domain','subdomain') AND s.kind IN ('root_domain','subdomain')
                AND lower(s.domain)=lower(NEW.domain)))) THEN
      RAISE EXCEPTION 'scope requires versioned operator review' USING ERRCODE='SG047';
    END IF;
    RETURN NEW;
  END IF;
  -- The live row anchors both review and explicit regrant to the original
  -- scope ID. Ordinary deletion cannot detach an unresolved rejection.
  IF NOT EXISTS (SELECT 1 FROM sandbox_scope_reviews r
          WHERE r.task_id=OLD.task_id AND r.scope_id=OLD.id
          AND (r.decision IS NULL OR (r.decision='reject' AND r.regranted_at IS NULL))) THEN
    IF TG_OP='DELETE' THEN RETURN OLD; END IF;
    RETURN NEW;
  END IF;
  IF TG_OP='DELETE' AND (
    NOT EXISTS (SELECT 1 FROM tasks WHERE id=OLD.task_id) OR
    (OLD.company_id IS NOT NULL AND NOT EXISTS(SELECT 1 FROM companies WHERE id=OLD.company_id)) OR
    (OLD.collection_id IS NOT NULL AND NOT EXISTS(SELECT 1 FROM asset_collections WHERE id=OLD.collection_id))
  ) THEN
    -- A real owner cascade can remove the live row. Never overwrite the
    -- original reviewer, decision or reason on an already rejected grant.
    UPDATE sandbox_scope_reviews SET decision='removed',decided_at=clock_timestamp(),
       reason='scope owner removed'
       WHERE task_id=OLD.task_id AND scope_id=OLD.id AND decision IS NULL;
    RETURN OLD;
  END IF;
  RAISE EXCEPTION 'scope requires versioned operator review' USING ERRCODE='SG047';
END $$;
CREATE TRIGGER trg_sandbox_guard_review BEFORE INSERT OR UPDATE OR DELETE ON task_scope
 FOR EACH ROW EXECUTE FUNCTION guard_sandbox_scope_review();

-- Only pre-v4 archive restore knows the original approval bit. It registers
-- the review alongside the stripped live row in the restore transaction.
-- An ordinary expansion on a retired task is insufficient evidence.

-- Repeated commands under one unchanged policy must not write a new tuple
-- or consume a sequence value. Preserve the lock order and first-dispatch
-- serialization from 0044. Never use this function for renewals.
CREATE OR REPLACE FUNCTION sandbox_dispatch_revision(source_id BIGINT, consumer TEXT)
RETURNS SETOF BIGINT LANGUAGE plpgsql VOLATILE AS $$
BEGIN
  PERFORM id FROM tasks WHERE id=source_id AND deleted_at IS NULL FOR KEY SHARE;
  IF NOT FOUND THEN RETURN; END IF;
  PERFORM lock_sandbox_policy(source_id,false);
  PERFORM id FROM tasks WHERE id=source_id AND deleted_at IS NULL
    AND (id::text<>consumer OR (NOT paused AND NOT queued))
    AND NOT EXISTS (SELECT 1 FROM sandbox_teardowns WHERE task_id=source_id)
    AND NOT EXISTS (SELECT 1 FROM sandbox_policy_leases p WHERE p.task_id=source_id
      AND p.revoked_at IS NOT NULL AND p.confirmed_at IS NULL);
  IF NOT FOUND THEN RETURN; END IF;
  RETURN QUERY SELECT p.revision FROM sandbox_policy_leases p
     WHERE p.sandbox_id=consumer AND p.task_id=source_id AND p.active;
  IF FOUND THEN RETURN; END IF;
  RETURN QUERY INSERT INTO sandbox_policy_leases(task_id,sandbox_id) VALUES(source_id,consumer)
    ON CONFLICT(sandbox_id) DO UPDATE SET active=true
    WHERE sandbox_policy_leases.task_id=EXCLUDED.task_id
      AND (sandbox_policy_leases.revoked_at IS NULL OR sandbox_policy_leases.confirmed_at IS NOT NULL)
    RETURNING revision;
END $$;
