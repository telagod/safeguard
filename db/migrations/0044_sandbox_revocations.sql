-- One lease per actual consumer, including temporary sandboxes derived from
-- the same task. Only a dispatch registers a lease, never a scope preview.
CREATE SEQUENCE IF NOT EXISTS sandbox_revision_seq;
CREATE TABLE IF NOT EXISTS sandbox_policy_leases (
  sandbox_id TEXT PRIMARY KEY,
  task_id BIGINT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  revision BIGINT NOT NULL DEFAULT nextval('sandbox_revision_seq'),
  active BOOLEAN NOT NULL DEFAULT true,
  revoked_at TIMESTAMPTZ,
  confirmed_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS sandbox_policy_leases_task ON sandbox_policy_leases(task_id);
CREATE INDEX IF NOT EXISTS sandbox_policy_leases_pending ON sandbox_policy_leases(task_id)
  WHERE revoked_at IS NOT NULL AND confirmed_at IS NULL;

-- Each delete/archive attempt has its own hold. A failed attempt may release
-- only its own hold. If the panel crashes, dispatch stays fenced until a
-- successful retry removes the task (FK cascade) or marks it archived.
CREATE TABLE IF NOT EXISTS sandbox_teardowns (
  id BIGINT PRIMARY KEY DEFAULT nextval('sandbox_revision_seq'),
  task_id BIGINT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS sandbox_teardowns_task ON sandbox_teardowns(task_id);
CREATE OR REPLACE FUNCTION finish_sandbox_archive() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  DELETE FROM sandbox_teardowns WHERE task_id=NEW.id;
  RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS trg_finish_sandbox_archive ON tasks;
CREATE TRIGGER trg_finish_sandbox_archive AFTER UPDATE OF deleted_at ON tasks
 FOR EACH ROW WHEN (OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL)
 EXECUTE FUNCTION finish_sandbox_archive();

-- Locking only existing leases misses first use and reactivation. Dispatches
-- share a global lock (only global edits take it exclusively) and a task lock.
-- Local edits and stops take just their task lock exclusively.
-- VOLATILE functions issue a separate statement *after* the lock wait for a
-- fresh READ COMMITTED snapshot. Keep task FK locks before the advisory lock.
CREATE OR REPLACE FUNCTION lock_sandbox_policy(source_id BIGINT, writing BOOLEAN)
RETURNS VOID LANGUAGE plpgsql VOLATILE AS $$
BEGIN
  IF source_id IS NULL THEN
    PERFORM pg_advisory_xact_lock(hashtextextended('sandbox_policy_leases',0));
    RETURN;
  END IF;
  PERFORM pg_advisory_xact_lock_shared(hashtextextended('sandbox_policy_leases',0));
  IF writing THEN
    PERFORM pg_advisory_xact_lock(hashtextextended('sandbox_policy_leases:' || source_id::text,0));
  ELSE
    PERFORM pg_advisory_xact_lock_shared(hashtextextended('sandbox_policy_leases:' || source_id::text,0));
  END IF;
END $$;

CREATE OR REPLACE FUNCTION sandbox_dispatch_revision(source_id BIGINT, consumer TEXT)
RETURNS SETOF BIGINT LANGUAGE plpgsql VOLATILE AS $$
BEGIN
  PERFORM id FROM tasks WHERE id=source_id AND deleted_at IS NULL FOR KEY SHARE;
  IF NOT FOUND THEN RETURN; END IF;
  PERFORM lock_sandbox_policy(source_id,false);
  RETURN QUERY
    INSERT INTO sandbox_policy_leases(task_id,sandbox_id)
    SELECT id,consumer FROM tasks WHERE id=source_id AND deleted_at IS NULL
      AND (id::text<>consumer OR (NOT paused AND NOT queued))
      AND NOT EXISTS (SELECT 1 FROM sandbox_teardowns WHERE task_id=source_id)
      AND NOT EXISTS (SELECT 1 FROM sandbox_policy_leases p WHERE p.task_id=source_id
        AND p.revoked_at IS NOT NULL AND p.confirmed_at IS NULL)
    ON CONFLICT(sandbox_id) DO UPDATE SET active=true
    WHERE sandbox_policy_leases.task_id=EXCLUDED.task_id AND
      (sandbox_policy_leases.revoked_at IS NULL OR sandbox_policy_leases.confirmed_at IS NOT NULL)
    RETURNING revision;
END $$;

-- Pause retires only the task's own registered consumer. Teardown additionally
-- fences all future consumers and retires every derived sandbox. Retries reuse
-- pending revisions so that a lost response can be acknowledged idempotently.
CREATE OR REPLACE FUNCTION begin_sandbox_stop(source_id BIGINT, teardown BOOLEAN)
RETURNS BIGINT LANGUAGE plpgsql VOLATILE AS $$
DECLARE hold_id BIGINT := 0;
BEGIN
  PERFORM id FROM tasks WHERE id=source_id AND deleted_at IS NULL FOR KEY SHARE;
  IF NOT FOUND THEN RETURN 0; END IF;
  PERFORM lock_sandbox_policy(source_id,true);
  IF teardown THEN
    INSERT INTO sandbox_teardowns(task_id) VALUES (source_id) RETURNING id INTO hold_id;
  END IF;
  UPDATE sandbox_policy_leases SET revoked_at=clock_timestamp(), confirmed_at=NULL,
    revision=nextval('sandbox_revision_seq')
   WHERE task_id=source_id AND active AND (teardown OR sandbox_id=source_id::text)
     AND (revoked_at IS NULL OR confirmed_at IS NOT NULL);
  RETURN hold_id;
END $$;

-- A narrowing edit and its revocation must commit together. Pure additions of
-- allowed scope and removal of a block do not interrupt the task. Repeated
-- narrowing while a receipt is in flight invalidates the old receipt.
CREATE OR REPLACE FUNCTION revoke_sandbox_policy() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE source_id BIGINT;
BEGIN
  IF TG_TABLE_NAME='task_scope' THEN
    IF OLD.approved_by_operator IS NOT TRUE OR COALESCE(OLD.expanded,false) THEN RETURN NULL; END IF;
    IF TG_OP='UPDATE' THEN
      IF NEW.approved_by_operator AND NOT COALESCE(NEW.expanded,false) AND
        ROW(OLD.kind,OLD.company_id,OLD.collection_id,OLD.domain,OLD.net,OLD.value,OLD.task_id)
         IS NOT DISTINCT FROM ROW(NEW.kind,NEW.company_id,NEW.collection_id,NEW.domain,NEW.net,NEW.value,NEW.task_id) THEN RETURN NULL; END IF;
    END IF;
    source_id:=OLD.task_id;
  ELSIF TG_TABLE_NAME='task_scope_egress' THEN
    IF TG_OP='UPDATE' AND OLD IS NOT DISTINCT FROM NEW THEN RETURN NULL; END IF;
    source_id:=OLD.task_id;
  ELSIF TG_TABLE_NAME='task_intercept_rules' THEN
    IF TG_OP='UPDATE' AND ROW(OLD.action,OLD.enabled,OLD.kind,OLD.pattern,OLD.task_id)
      IS NOT DISTINCT FROM ROW(NEW.action,NEW.enabled,NEW.kind,NEW.pattern,NEW.task_id) THEN RETURN NULL; END IF;
    IF TG_OP<>'INSERT' AND OLD.enabled AND OLD.action='allow' THEN source_id:=OLD.task_id;
    ELSIF TG_OP<>'DELETE' AND NEW.enabled AND NEW.action='block' THEN source_id:=NEW.task_id;
    ELSE RETURN NULL; END IF;
  ELSIF TG_TABLE_NAME='asset_intercept_rules' THEN
    IF NOT NEW.enabled THEN RETURN NULL; END IF;
    IF TG_OP='UPDATE' AND OLD.enabled AND OLD.kind=NEW.kind AND OLD.pattern=NEW.pattern THEN RETURN NULL; END IF;
  ELSIF TG_TABLE_NAME='settings' THEN
    IF OLD.key<>'worker_public_egress_no_approval' OR OLD.value NOT IN ('1','true') THEN RETURN NULL; END IF;
    IF TG_OP='UPDATE' AND NEW.key=OLD.key AND NEW.value IN ('1','true') THEN RETURN NULL; END IF;
  ELSE RETURN NULL; END IF;
  PERFORM lock_sandbox_policy(source_id,true);
  UPDATE sandbox_policy_leases SET revoked_at=clock_timestamp(), confirmed_at=NULL,
     revision=nextval('sandbox_revision_seq')
   WHERE active AND (source_id IS NULL OR task_id=source_id);
  RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS trg_scope_sandbox_revoke ON task_scope;
CREATE TRIGGER trg_scope_sandbox_revoke AFTER UPDATE OR DELETE ON task_scope
 FOR EACH ROW EXECUTE FUNCTION revoke_sandbox_policy();
DROP TRIGGER IF EXISTS trg_frozen_sandbox_revoke ON task_scope_egress;
CREATE TRIGGER trg_frozen_sandbox_revoke AFTER UPDATE OR DELETE ON task_scope_egress
 FOR EACH ROW EXECUTE FUNCTION revoke_sandbox_policy();
DROP TRIGGER IF EXISTS trg_rule_sandbox_revoke ON task_intercept_rules;
CREATE TRIGGER trg_rule_sandbox_revoke AFTER INSERT OR UPDATE OR DELETE ON task_intercept_rules
 FOR EACH ROW EXECUTE FUNCTION revoke_sandbox_policy();
DROP TRIGGER IF EXISTS trg_global_sandbox_revoke ON asset_intercept_rules;
CREATE TRIGGER trg_global_sandbox_revoke AFTER INSERT OR UPDATE ON asset_intercept_rules
 FOR EACH ROW EXECUTE FUNCTION revoke_sandbox_policy();
DROP TRIGGER IF EXISTS trg_public_sandbox_revoke ON settings;
CREATE TRIGGER trg_public_sandbox_revoke AFTER UPDATE OR DELETE ON settings
 FOR EACH ROW EXECUTE FUNCTION revoke_sandbox_policy();
