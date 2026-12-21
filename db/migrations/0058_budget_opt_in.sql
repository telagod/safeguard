-- Ordinary usage remains in llm_usage. Only an explicit budget reservation
-- creates a checkpoint; the engine imports retained usage at first admission.
-- Existing checkpoints still retain every charge across policy changes.
CREATE OR REPLACE FUNCTION record_task_run_detail() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    owner_id bigint;
    tokens bigint;
BEGIN
    IF NEW.task_id IS NULL OR NEW.task_id !~ '^[1-9][0-9]{0,18}$' THEN RETURN NEW; END IF;
    IF NEW.task_id::numeric > 9223372036854775807 THEN RETURN NEW; END IF;
    owner_id:=NEW.task_id::bigint;
    PERFORM id FROM tasks WHERE id=owner_id AND deleted_at IS NULL FOR NO KEY UPDATE;
    IF NOT FOUND THEN RETURN NEW; END IF;
    IF EXISTS (SELECT 1 FROM task_archives a WHERE a.task_id=owner_id AND a.state='restoring'
               AND a.phase<>'database_restored') THEN RETURN NEW; END IF;
    tokens:=GREATEST(0,NEW.input_tokens)::bigint+GREATEST(0,NEW.output_tokens)::bigint;
    IF NEW.cost_micros IS NULL AND EXISTS (
        SELECT 1 FROM task_run_budgets WHERE task_id=owner_id AND spent_cost_micros IS NOT NULL
    ) THEN
        NEW.cost_micros:=coalesce(run_usage_cost_micros(NEW.profile_name,NEW.input_tokens,
            NEW.output_tokens,NEW.cache_read,NEW.cache_write),0);
    END IF;
    UPDATE task_run_budgets SET
      detail_cost_micros=detail_cost_micros+CASE WHEN in_flight>0 THEN coalesce(NEW.cost_micros,0) ELSE 0 END,
      spent_cost_micros=spent_cost_micros+CASE WHEN in_flight=0 THEN coalesce(NEW.cost_micros,0) ELSE 0 END,
      detail_tokens=detail_tokens+CASE WHEN in_flight>0 THEN tokens ELSE 0 END,
      detail_turns=detail_turns+CASE WHEN in_flight>0 THEN 1 ELSE 0 END,
      spent_tokens=spent_tokens+CASE WHEN in_flight=0 THEN tokens ELSE 0 END,
      spent_turns=spent_turns+CASE WHEN in_flight=0 THEN 1 ELSE 0 END,
      revision=revision+CASE WHEN in_flight=0 THEN 1 ELSE 0 END,updated_at=now()
    WHERE task_id=owner_id;
    RETURN NEW;
END
$$;
