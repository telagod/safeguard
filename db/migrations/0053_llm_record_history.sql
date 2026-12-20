-- The task picker, history and archive passes read task-owned records in
-- record order. Keep unassigned conversation logs and long imported labels
-- out of this narrow index. Lookups for long labels still use exact equality.
CREATE INDEX IF NOT EXISTS idx_llm_records_task_record
    ON llm_records (task_id, id) WHERE octet_length(task_id) <= 512;
