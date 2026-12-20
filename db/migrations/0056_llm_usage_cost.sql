-- EnsureLLMUsageTable replays this file with 0002 under the same schema
-- lock. Only a recreated or pre-upgrade table needs DDL.
DO $repair$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid='llm_usage'::regclass
        AND attname='cost_micros' AND NOT attisdropped) THEN
        ALTER TABLE llm_usage ADD COLUMN cost_micros bigint CHECK (cost_micros >= 0);
    END IF;
    -- A legacy install may create its usage table before applying any
    -- migrations. In that case 0048 installs the function and trigger.
    IF to_regclass('task_run_budgets') IS NOT NULL
       AND NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid='llm_usage'::regclass
        AND tgname='task_run_usage_detail') THEN
        CREATE TRIGGER task_run_usage_detail BEFORE INSERT ON llm_usage
        FOR EACH ROW WHEN (NEW.worker IN ('planner','worker','judge','compactor'))
        EXECUTE FUNCTION record_task_run_detail();
    END IF;
END
$repair$;
