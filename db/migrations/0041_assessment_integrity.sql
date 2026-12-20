-- Keep revisions alongside their owners. Nullable additions also accept older
-- archive rows restored through json_populate_recordset (absent keys are NULL).
ALTER TABLE exploration_nodes ADD COLUMN IF NOT EXISTS goal_revision BIGINT;
ALTER TABLE exploration_nodes ADD COLUMN IF NOT EXISTS goal_history JSONB;
ALTER TABLE exploration_edges ADD COLUMN IF NOT EXISTS proof_goal_revision BIGINT;
ALTER TABLE exploration_edges ADD COLUMN IF NOT EXISTS proof_evidence_version BIGINT;
ALTER TABLE exploration_edges ADD COLUMN IF NOT EXISTS proof_reason TEXT;
ALTER TABLE exploration_edges ADD COLUMN IF NOT EXISTS proof_revoked_at TIMESTAMPTZ;
ALTER TABLE exploration_edges ADD COLUMN IF NOT EXISTS proof_traffic_ids JSONB;
ALTER TABLE findings ADD COLUMN IF NOT EXISTS verification_source TEXT;
ALTER TABLE findings ADD COLUMN IF NOT EXISTS verification_claim TEXT;
ALTER TABLE findings ADD COLUMN IF NOT EXISTS verification_evidence_version BIGINT;
ALTER TABLE findings ADD COLUMN IF NOT EXISTS verification_history JSONB;
ALTER TABLE findings ADD COLUMN IF NOT EXISTS verification_revision BIGINT;

-- The old key silently let one actor replace another actor's current result.
CREATE UNIQUE INDEX IF NOT EXISTS coverage_ledger_actor_cell_uidx
    ON coverage_ledger(task_id, surface, risk_area, actor, vector);
DROP INDEX IF EXISTS coverage_ledger_task_cell_uidx;

-- Recover only the missing actors for a cell that still exists. Never revive a
-- removed cell, replace a newer live result, or re-run a task.
INSERT INTO coverage_ledger(task_id, surface, risk_area, actor, vector, outcome,
                            evidence, reason, worker, intent_id, updated_at)
SELECT DISTINCT ON (h.task_id,h.surface,h.risk_area,h.actor,h.vector)
       h.task_id,h.surface,h.risk_area,h.actor,h.vector,h.outcome,
       h.evidence,h.reason,h.worker,h.intent_id,h.recorded_at
FROM coverage_ledger_history h
WHERE EXISTS (SELECT 1 FROM coverage_ledger c
              WHERE c.task_id=h.task_id AND c.surface=h.surface
                AND c.risk_area=h.risk_area AND c.vector=h.vector AND c.actor<>h.actor)
ORDER BY h.task_id,h.surface,h.risk_area,h.actor,h.vector,h.id DESC
ON CONFLICT (task_id,surface,risk_area,actor,vector) DO NOTHING;

ALTER TABLE coverage_frontier DROP CONSTRAINT IF EXISTS coverage_frontier_state_valid;
ALTER TABLE coverage_frontier ADD CONSTRAINT coverage_frontier_state_valid
    CHECK (state IN ('untested','running','reported_clean','verified_clean',
                     'vulnerable','waived','out_of_scope'));
-- Historically even a plain note was enough to set this state. It establishes
-- that a check was reported, without attesting an independent clean result.
UPDATE coverage_frontier SET state='reported_clean' WHERE state='verified_clean';
