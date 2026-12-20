-- Nullable columns allow old archive records to round-trip unchanged.
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS initialization_pending BOOLEAN;
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS work_revision BIGINT;
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS initialization_attempt BIGINT;

-- A pause/resume cycle or a new run invalidates the previous settlement.
CREATE OR REPLACE FUNCTION advance_task_work_revision() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF ROW(NEW.paused,NEW.queued,NEW.status,NEW.goal,NEW.deleted_at,NEW.initialization_pending)
     IS DISTINCT FROM ROW(OLD.paused,OLD.queued,OLD.status,OLD.goal,OLD.deleted_at,OLD.initialization_pending) THEN
    NEW.work_revision := COALESCE(OLD.work_revision,0)+1;
  END IF;
  IF NEW.paused OR NEW.queued OR NEW.deleted_at IS NOT NULL OR NEW.status IN ('done','failed','timeout')
     OR NEW.initialization_pending IS FALSE THEN
    NEW.initialization_attempt := NULL;
  END IF;
  RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS trg_task_work_revision ON tasks;
CREATE TRIGGER trg_task_work_revision BEFORE UPDATE OF paused,queued,status,goal,deleted_at,initialization_pending
 ON tasks FOR EACH ROW EXECUTE FUNCTION advance_task_work_revision();

-- Serialize graph revisions with terminal writes. A planner may prove the
-- goals it read, but cannot settle a new/edited/reopened set, or new work.
CREATE OR REPLACE FUNCTION invalidate_task_settlement() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE exp BIGINT;
BEGIN
  IF TG_OP='DELETE' THEN
    IF OLD.kind NOT IN ('goal','intent') THEN RETURN NULL; END IF;
    exp:=OLD.exploration_id;
  ELSE
    IF NEW.kind NOT IN ('goal','intent') THEN RETURN NULL; END IF;
    IF TG_OP='UPDATE' AND NEW.kind=OLD.kind
       AND NOT (NEW.state='open' AND OLD.state<>'open')
       AND NEW.goal_revision IS NOT DISTINCT FROM OLD.goal_revision
       AND (NEW.kind<>'goal' OR NEW.payload=OLD.payload) THEN RETURN NULL; END IF;
    exp:=NEW.exploration_id;
  END IF;
  UPDATE tasks SET work_revision=COALESCE(work_revision,0)+1 WHERE exploration_id=exp AND deleted_at IS NULL;
  RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS trg_goal_settlement_revision ON exploration_nodes;
CREATE TRIGGER trg_goal_settlement_revision AFTER INSERT OR UPDATE OF kind,state,goal_revision,payload OR DELETE
 ON exploration_nodes FOR EACH ROW EXECUTE FUNCTION invalidate_task_settlement();
