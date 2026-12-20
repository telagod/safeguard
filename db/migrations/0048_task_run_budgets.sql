-- One checkpoint per metered task, independent of usage-detail retention.
-- An archive keeps the task stub. Permanent deletion removes its checkpoint.
CREATE TABLE IF NOT EXISTS task_run_budgets (
    task_id bigint PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
    revision bigint NOT NULL CHECK (revision > 0),
    in_flight bigint NOT NULL CHECK (in_flight >= 0),
    reserved_tokens bigint NOT NULL CHECK (reserved_tokens >= 0),
    reserved_turns bigint NOT NULL CHECK (reserved_turns >= 0),
    spent_tokens bigint NOT NULL CHECK (spent_tokens >= 0),
    spent_turns bigint NOT NULL CHECK (spent_turns >= 0),
    detail_tokens bigint NOT NULL DEFAULT 0 CHECK (detail_tokens >= 0),
    detail_turns bigint NOT NULL DEFAULT 0 CHECK (detail_turns >= 0),
    excess_tokens bigint NOT NULL DEFAULT 0 CHECK (excess_tokens >= 0),
    excess_turns bigint NOT NULL DEFAULT 0 CHECK (excess_turns >= 0),
    excess_runs bigint NOT NULL DEFAULT 0 CHECK (excess_runs >= 0),
    final_pending boolean NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK (in_flight > 0 OR (reserved_tokens = 0 AND reserved_turns = 0 AND detail_tokens=0 AND detail_turns=0))
);

-- Account at write time. IDs can commit out of order, and retained records
-- can be pruned. Neither an ID cursor nor a fresh SUM can identify new spend
-- after an offline review. A live task and its checkpoint serialize in that
-- order. Archival restore replays old detail, never new provider work.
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
    -- A meter will report exactly which of its calls were stored. Keep
    -- those receipts apart from prior charges until that meter settles.
    UPDATE task_run_budgets SET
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
DROP TRIGGER IF EXISTS task_run_usage_detail ON llm_usage;
CREATE TRIGGER task_run_usage_detail BEFORE INSERT ON llm_usage
FOR EACH ROW WHEN (NEW.worker IN ('planner','worker','judge','compactor'))
EXECUTE FUNCTION record_task_run_detail();

-- A final round and the terminal task CAS are two separate writes. Keep a
-- durable review barrier across a crash or a failed CAS between those writes.
CREATE OR REPLACE FUNCTION acknowledge_task_budget_final() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    -- A normal worker may still own a hold. Acknowledge the terminal
    -- decision without changing that worker's CAS or releasing its hold.
    -- In-flight work by itself blocks readmission until fully accounted.
    UPDATE task_run_budgets
       SET final_pending=false, revision=revision+CASE WHEN in_flight=0 THEN 1 ELSE 0 END, updated_at=now()
     WHERE task_id=NEW.id AND final_pending;
    RETURN NEW;
END
$$;
DROP TRIGGER IF EXISTS task_budget_final_committed ON tasks;
CREATE TRIGGER task_budget_final_committed
AFTER UPDATE OF status ON tasks
FOR EACH ROW WHEN (NEW.status IN ('done','failed','timeout') AND NEW.status IS DISTINCT FROM OLD.status)
EXECUTE FUNCTION acknowledge_task_budget_final();

-- Manual reviews are exceptional. Keep an immutable-by-convention receipt of
-- each one, never payloads, provider credentials, or free-form notes.
CREATE TABLE IF NOT EXISTS task_run_budget_reviews (
    task_id bigint NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    prior_revision bigint NOT NULL,
    prior_in_flight bigint NOT NULL,
    prior_reserved_tokens bigint NOT NULL,
    prior_reserved_turns bigint NOT NULL,
    prior_spent_tokens bigint NOT NULL,
    prior_spent_turns bigint NOT NULL,
    prior_detail_tokens bigint NOT NULL,
    prior_detail_turns bigint NOT NULL,
    prior_final_pending boolean NOT NULL,
    reviewed_tokens bigint NOT NULL,
    reviewed_turns bigint NOT NULL,
    receipt_ref varchar(64) NOT NULL,
    reviewed_by name NOT NULL DEFAULT session_user,
    reviewed_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (task_id,prior_revision)
);

-- Explicit offline review only. This function has no additional privileges,
-- cannot lower a balance, and never changes task lifecycle or budget policy.
CREATE OR REPLACE FUNCTION review_task_run_budget(
    task bigint, expected_revision bigint, lifetime_tokens bigint,
    lifetime_turns bigint, receipt text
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
         prior_final_pending,reviewed_tokens,reviewed_turns,receipt_ref)
        VALUES (task,b.revision,b.in_flight,b.reserved_tokens,b.reserved_turns,
                b.spent_tokens,b.spent_turns,b.detail_tokens,b.detail_turns,
                b.final_pending,lifetime_tokens,lifetime_turns,receipt);
    UPDATE task_run_budgets
       SET revision=revision+1, in_flight=0, reserved_tokens=0, reserved_turns=0,
           spent_tokens=lifetime_tokens, spent_turns=lifetime_turns,detail_tokens=0,detail_turns=0,
           final_pending=false,updated_at=now()
     WHERE task_id=task;
    RETURN b.revision+1;
END
$$;
REVOKE EXECUTE ON FUNCTION review_task_run_budget(bigint,bigint,bigint,bigint,text) FROM PUBLIC;
