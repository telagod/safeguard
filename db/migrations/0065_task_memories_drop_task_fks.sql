-- Cross-task memories keep provenance ids as historical references. They are
-- not task-owned archive rows, so a task/finding deletion or archive compaction
-- must not rewrite them through an FK action.
ALTER TABLE task_memories DROP CONSTRAINT IF EXISTS task_memories_source_task_id_fkey;
ALTER TABLE task_memories DROP CONSTRAINT IF EXISTS task_memories_source_finding_id_fkey;
