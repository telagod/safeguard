-- An unpriced checkpoint has never enabled a cost cap. Import historical
-- charges once on first admission. Old usage remains readable without a rewrite.
ALTER TABLE task_run_budgets
    ADD COLUMN IF NOT EXISTS spent_cost_micros bigint CHECK (spent_cost_micros >= 0),
    ADD COLUMN IF NOT EXISTS reserved_cost_micros bigint NOT NULL DEFAULT 0 CHECK (reserved_cost_micros >= 0),
    ADD COLUMN IF NOT EXISTS detail_cost_micros bigint NOT NULL DEFAULT 0 CHECK (detail_cost_micros >= 0),
    ADD COLUMN IF NOT EXISTS excess_cost_micros bigint NOT NULL DEFAULT 0 CHECK (excess_cost_micros >= 0);
ALTER TABLE task_run_budget_reviews
    ADD COLUMN IF NOT EXISTS prior_spent_cost_micros bigint,
    ADD COLUMN IF NOT EXISTS prior_reserved_cost_micros bigint,
    ADD COLUMN IF NOT EXISTS prior_detail_cost_micros bigint,
    ADD COLUMN IF NOT EXISTS reviewed_cost_micros bigint;

-- Only the four numeric rates are needed. Use the first matching profile
-- consistently with the historical spend query. NULL denotes missing prices.
CREATE OR REPLACE FUNCTION run_usage_cost_micros(
    profile text, input_count bigint, output_count bigint, cached_read bigint, cached_write bigint
) RETURNS bigint LANGUAGE sql STABLE AS $$
    SELECT LEAST(9223372036854775807::numeric, round(
        greatest(input_count::numeric-greatest(cached_read,0)-greatest(cached_write,0),0) * greatest(price_input_per_m,0)
      + greatest(output_count,0)::numeric * greatest(price_output_per_m,0)
      + greatest(cached_read,0)::numeric * greatest(price_cache_read_per_m,0)
      + greatest(cached_write,0)::numeric * greatest(price_cache_write_per_m,0)
    ))::bigint
    FROM (SELECT NULLIF(price_input_per_m,'NaN'::numeric) AS price_input_per_m,
                 NULLIF(price_output_per_m,'NaN'::numeric) AS price_output_per_m,
                 NULLIF(price_cache_read_per_m,'NaN'::numeric) AS price_cache_read_per_m,
                 NULLIF(price_cache_write_per_m,'NaN'::numeric) AS price_cache_write_per_m
          FROM llm_profiles WHERE name=profile ORDER BY id LIMIT 1) rates
    WHERE greatest(price_input_per_m,price_output_per_m,price_cache_read_per_m,price_cache_write_per_m) > 0
$$;

-- Retain the task lock, archive-replay exclusion and receipt matching from 0048.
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
    -- Active calls supply the price used by their meter. Account for other
    -- direct inserts to a priced task even when no runtime meter is attached.
    IF NEW.cost_micros IS NULL AND EXISTS (
        SELECT 1 FROM task_run_budgets WHERE task_id=owner_id AND spent_cost_micros IS NOT NULL
    ) THEN
        NEW.cost_micros:=coalesce(run_usage_cost_micros(NEW.profile_name,NEW.input_tokens,
            NEW.output_tokens,NEW.cache_read,NEW.cache_write),0);
    END IF;
    -- A meter will report exactly which of its calls were stored. Keep
    -- those receipts apart from prior charges until that meter settles.
    UPDATE task_run_budgets SET
      detail_cost_micros=detail_cost_micros+CASE WHEN in_flight>0 THEN coalesce(NEW.cost_micros,0) ELSE 0 END,
      spent_cost_micros=spent_cost_micros+CASE WHEN in_flight=0 THEN coalesce(NEW.cost_micros,0) ELSE 0 END,
      detail_tokens=detail_tokens+CASE WHEN in_flight>0 THEN tokens ELSE 0 END,
      detail_turns=detail_turns+CASE WHEN in_flight>0 THEN 1 ELSE 0 END,
      spent_tokens=spent_tokens+CASE WHEN in_flight=0 THEN tokens ELSE 0 END,
      spent_turns=spent_turns+CASE WHEN in_flight=0 THEN 1 ELSE 0 END,
      revision=revision+CASE WHEN in_flight=0 THEN 1 ELSE 0 END,updated_at=now()
    WHERE task_id=owner_id;
    IF NOT FOUND THEN
        -- First live detail for a legacy task without a meter. The BEFORE
        -- trigger sees preceding detail only. Import that history once.
        INSERT INTO task_run_budgets (task_id,revision,in_flight,reserved_tokens,reserved_turns,
             spent_tokens,spent_turns,final_pending)
        SELECT owner_id,1,0,0,0,
            COALESCE(SUM(GREATEST(0,u.input_tokens)::bigint+GREATEST(0,u.output_tokens)::bigint),0)+tokens,
            COUNT(*)+1,false
          FROM llm_usage u WHERE u.task_id=NEW.task_id
           AND u.worker IN ('planner','worker','judge','compactor');
    END IF;
    RETURN NEW;
END
$$;

CREATE OR REPLACE FUNCTION review_task_run_budget(
    task bigint, expected_revision bigint, lifetime_tokens bigint,
    lifetime_turns bigint, receipt text, lifetime_cost_micros bigint
) RETURNS bigint LANGUAGE plpgsql SECURITY INVOKER AS $$
DECLARE
    b task_run_budgets%ROWTYPE;
    detail_tokens numeric;
    detail_turns bigint;
BEGIN
    IF receipt IS NULL OR receipt !~ '^[A-Za-z0-9][A-Za-z0-9._-]{2,63}$'
       OR lifetime_tokens IS NULL OR lifetime_turns IS NULL THEN
        RAISE EXCEPTION 'A review receipt reference and both cumulative charges are required';
    END IF;
    -- Same two-int key as DispatchLease. No live panel can race review.
    IF NOT pg_try_advisory_xact_lock(733774,81) THEN
        RAISE EXCEPTION 'Stop the panel before reviewing task accounting';
    END IF;
    PERFORM 1 FROM tasks t WHERE t.id=task AND t.deleted_at IS NULL AND NOT t.queued
        AND (t.paused OR t.status IN ('done','failed','timeout')) FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'Review requires a paused or terminal task outside the archive';
    END IF;
    SELECT * INTO b FROM task_run_budgets
        WHERE task_id=task AND revision=expected_revision
        AND (in_flight>0 OR final_pending) FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'No pending review at that revision';
    END IF;
    IF b.spent_cost_micros IS NOT NULL THEN
        IF lifetime_cost_micros IS NULL OR lifetime_cost_micros < b.spent_cost_micros::numeric
             + GREATEST(b.reserved_cost_micros,b.detail_cost_micros) THEN
            RAISE EXCEPTION 'Review requires a cumulative cost covering confirmed spend and pending holds';
        END IF;
    ELSIF lifetime_cost_micros IS NOT NULL THEN
        RAISE EXCEPTION 'This task has no cost checkpoint';
    END IF;
    SELECT COALESCE(SUM(GREATEST(0,input_tokens)::bigint+GREATEST(0,output_tokens)::bigint),0),COUNT(*)
        INTO detail_tokens,detail_turns FROM llm_usage
        WHERE task_id=task::text AND worker IN ('planner','worker','judge','compactor');
    IF lifetime_tokens < GREATEST(b.spent_tokens::numeric+GREATEST(b.reserved_tokens,b.detail_tokens),detail_tokens)
       OR lifetime_turns < GREATEST(b.spent_turns::numeric+GREATEST(b.reserved_turns,b.detail_turns),detail_turns) THEN
        RAISE EXCEPTION 'Review may not refund retained usage or outstanding holds';
    END IF;
    INSERT INTO task_run_budget_reviews
        (task_id,prior_revision,prior_in_flight,prior_reserved_tokens,prior_reserved_turns,
         prior_spent_tokens,prior_spent_turns,prior_detail_tokens,prior_detail_turns,
         prior_final_pending,reviewed_tokens,reviewed_turns,receipt_ref,
         prior_spent_cost_micros,prior_reserved_cost_micros,prior_detail_cost_micros,reviewed_cost_micros)
        VALUES (task,b.revision,b.in_flight,b.reserved_tokens,b.reserved_turns,
                b.spent_tokens,b.spent_turns,b.detail_tokens,b.detail_turns,
                b.final_pending,lifetime_tokens,lifetime_turns,receipt,
                b.spent_cost_micros,b.reserved_cost_micros,b.detail_cost_micros,lifetime_cost_micros);
    UPDATE task_run_budgets
       SET revision=revision+1, in_flight=0, reserved_tokens=0, reserved_turns=0,
           spent_cost_micros=lifetime_cost_micros,reserved_cost_micros=0,detail_cost_micros=0,
           spent_tokens=lifetime_tokens, spent_turns=lifetime_turns,detail_tokens=0,detail_turns=0,
           final_pending=false,updated_at=now()
     WHERE task_id=task;
    RETURN b.revision+1;
END
$$;
REVOKE EXECUTE ON FUNCTION review_task_run_budget(bigint,bigint,bigint,bigint,text,bigint) FROM PUBLIC;

-- Existing callers without a cost cap retain their original interface.
CREATE OR REPLACE FUNCTION review_task_run_budget(
    task bigint, expected_revision bigint, lifetime_tokens bigint,
    lifetime_turns bigint, receipt text
) RETURNS bigint LANGUAGE sql SECURITY INVOKER AS $$
    SELECT review_task_run_budget(task,expected_revision,lifetime_tokens,lifetime_turns,receipt,NULL::bigint)
$$;
REVOKE EXECUTE ON FUNCTION review_task_run_budget(bigint,bigint,bigint,bigint,text) FROM PUBLIC;
