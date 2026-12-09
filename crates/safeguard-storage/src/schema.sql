-- Safeguard unified SQLite schema (WAL + incremental auto_vacuum)
-- Cleanly normalized into 18 compact tables with minimal indexes.

CREATE TABLE IF NOT EXISTS settings (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS companies (
    id         INTEGER PRIMARY KEY,
    name       TEXT NOT NULL,
    nkey       TEXT NOT NULL UNIQUE,
    created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS company_scopes (
    id         INTEGER PRIMARY KEY,
    company_id INTEGER NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    kind       TEXT NOT NULL CHECK (kind IN ('domain','ip','cidr','icp','keyword')),
    value      TEXT NOT NULL,
    UNIQUE(company_id, kind, value)
);
CREATE INDEX IF NOT EXISTS idx_company_scopes_cid ON company_scopes(company_id);

CREATE TABLE IF NOT EXISTS assets (
    id              INTEGER PRIMARY KEY,
    kind            INTEGER NOT NULL CHECK (kind BETWEEN 1 AND 6),
    dedup_hash      BLOB NOT NULL,
    company_id      INTEGER REFERENCES companies(id) ON DELETE SET NULL,
    company_src     INTEGER NOT NULL DEFAULT 0, -- 0=scope, 1=explicit
    parent_id       INTEGER REFERENCES assets(id) ON DELETE SET NULL,
    host            TEXT NOT NULL DEFAULT '',
    ip_bytes        BLOB,
    port            INTEGER NOT NULL DEFAULT 0,
    proto_or_method TEXT NOT NULL DEFAULT '',
    path            TEXT NOT NULL DEFAULT '',
    status_code     INTEGER NOT NULL DEFAULT 0,
    title           TEXT NOT NULL DEFAULT '',
    props_zstd      BLOB,
    category        TEXT NOT NULL DEFAULT '',
    category_locked INTEGER NOT NULL DEFAULT 0,
    triage_status       TEXT NOT NULL DEFAULT 'unprocessed',
    tags_json           TEXT NOT NULL DEFAULT '[]',
    verified_tier       TEXT NOT NULL DEFAULT '',
    live_findings_count INTEGER NOT NULL DEFAULT 0,
    dead_findings_count INTEGER NOT NULL DEFAULT 0,
    last_verified_at    INTEGER,
    first_seen          INTEGER NOT NULL,
    last_seen           INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_assets_dedup ON assets(kind, dedup_hash);
CREATE INDEX IF NOT EXISTS idx_assets_company ON assets(company_id, kind) WHERE company_id IS NOT NULL;
DROP INDEX IF EXISTS idx_assets_kind_seen;
CREATE INDEX IF NOT EXISTS idx_assets_kind_id ON assets(kind, id DESC);
CREATE INDEX IF NOT EXISTS idx_assets_host ON assets(host) WHERE host != '';

CREATE TABLE IF NOT EXISTS collections (
    id         INTEGER PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,
    source     TEXT NOT NULL DEFAULT '',
    query      TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS collection_assets (
    collection_id INTEGER NOT NULL REFERENCES collections(id) ON DELETE CASCADE,
    asset_id      INTEGER NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
    PRIMARY KEY(collection_id, asset_id)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_collection_assets_aid ON collection_assets(asset_id);

CREATE TABLE IF NOT EXISTS tasks (
    id              INTEGER PRIMARY KEY,
    title           TEXT NOT NULL,
    goal            TEXT NOT NULL,
    description     TEXT NOT NULL DEFAULT '',
    status          TEXT NOT NULL DEFAULT 'running'
                    CHECK (status IN ('queued','running','paused','settling','completed','stopped','failed','timeout')),
    round_no        INTEGER NOT NULL DEFAULT 0,
    max_workers     INTEGER NOT NULL DEFAULT 3,
    timeout_seconds INTEGER NOT NULL DEFAULT 0,
    deadline_at     INTEGER,
    category_id     INTEGER,
    llm_profile_id  INTEGER,
    token_budget    INTEGER NOT NULL DEFAULT 0,
    agent_key       TEXT NOT NULL DEFAULT 'worker',
    archived        INTEGER NOT NULL DEFAULT 0,
    archived_at     INTEGER,
    last_active_at  INTEGER NOT NULL DEFAULT 0,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS task_scopes (
    id      INTEGER PRIMARY KEY,
    task_id INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    kind    TEXT NOT NULL CHECK (kind IN ('domain','ip','cidr','collection','asset')),
    value   TEXT NOT NULL,
    UNIQUE(task_id, kind, value)
);
CREATE INDEX IF NOT EXISTS idx_task_scopes_tid ON task_scopes(task_id);

CREATE TABLE IF NOT EXISTS task_assets (
    task_id        INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    asset_id       INTEGER NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
    source_node_id INTEGER,
    PRIMARY KEY(task_id, asset_id)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_task_assets_aid ON task_assets(asset_id);

CREATE TABLE IF NOT EXISTS task_constraints (
    id         INTEGER PRIMARY KEY,
    task_id    INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    kind       TEXT NOT NULL CHECK (kind IN ('allow','deny')),
    text       TEXT NOT NULL,
    created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_task_constraints_tid ON task_constraints(task_id);

CREATE TABLE IF NOT EXISTS exploration_nodes (
    id               INTEGER PRIMARY KEY,
    task_id          INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    kind             TEXT NOT NULL CHECK (kind IN ('begin','goal','intent','fact','finding','hint','digest')),
    state            TEXT NOT NULL,
    priority         INTEGER NOT NULL DEFAULT 0,
    summary          TEXT NOT NULL DEFAULT '',
    payload_zstd     BLOB,
    owner            TEXT NOT NULL DEFAULT '',
    delete_reason    TEXT NOT NULL DEFAULT '',
    cold_since_round INTEGER,
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_exp_nodes_task_kind ON exploration_nodes(task_id, kind, state);
CREATE INDEX IF NOT EXISTS idx_exp_nodes_frontier ON exploration_nodes(task_id, priority DESC, id ASC)
    WHERE kind = 'intent' AND state = 'open';

CREATE TABLE IF NOT EXISTS exploration_edges (
    task_id INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    src_id  INTEGER NOT NULL REFERENCES exploration_nodes(id) ON DELETE CASCADE,
    dst_id  INTEGER NOT NULL REFERENCES exploration_nodes(id) ON DELETE CASCADE,
    rel     TEXT NOT NULL CHECK (rel IN ('spawns','derived_from','yields','proves','covers')),
    PRIMARY KEY(task_id, src_id, rel, dst_id)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_exp_edges_dst ON exploration_edges(task_id, dst_id, rel);

CREATE TABLE IF NOT EXISTS exploration_anchors (
    node_id  INTEGER NOT NULL REFERENCES exploration_nodes(id) ON DELETE CASCADE,
    asset_id INTEGER NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
    PRIMARY KEY(node_id, asset_id)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_exp_anchors_asset ON exploration_anchors(asset_id);

CREATE TABLE IF NOT EXISTS activity (
    id                INTEGER PRIMARY KEY,
    task_id           INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    node_id           INTEGER REFERENCES exploration_nodes(id) ON DELETE SET NULL,
    worker            TEXT NOT NULL DEFAULT '',
    kind              TEXT NOT NULL,
    tool              TEXT NOT NULL DEFAULT '',
    is_error          INTEGER NOT NULL DEFAULT 0,
    summary           TEXT NOT NULL DEFAULT '',
    detail_inline     TEXT,
    detail_blob       BLOB,
    input_tokens      INTEGER NOT NULL DEFAULT 0,
    output_tokens     INTEGER NOT NULL DEFAULT 0,
    cache_read_tokens INTEGER NOT NULL DEFAULT 0,
    span_id           TEXT NOT NULL DEFAULT '',
    parent_span_id    TEXT NOT NULL DEFAULT '',
    agent_key         TEXT NOT NULL DEFAULT '',
    duration_ms       INTEGER NOT NULL DEFAULT 0,
    meta_json         TEXT NOT NULL DEFAULT '{}',
    created_at        INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_activity_task ON activity(task_id, id DESC);
CREATE INDEX IF NOT EXISTS idx_activity_node ON activity(task_id, node_id, id ASC);

CREATE TABLE IF NOT EXISTS findings (
    id            INTEGER PRIMARY KEY,
    task_id       INTEGER REFERENCES tasks(id) ON DELETE SET NULL,
    node_id       INTEGER REFERENCES exploration_nodes(id) ON DELETE SET NULL,
    asset_id      INTEGER REFERENCES assets(id) ON DELETE SET NULL,
    title         TEXT NOT NULL,
    severity      TEXT NOT NULL CHECK (severity IN ('critical','high','medium','low','info')),
    vuln_type     TEXT NOT NULL DEFAULT '',
    status        TEXT NOT NULL DEFAULT 'open'
                  CHECK (status IN ('open','confirmed','fixed','false_positive','ignored')),
    summary       TEXT NOT NULL DEFAULT '',
    evidence_zstd    BLOB,
    report_md        TEXT NOT NULL DEFAULT '',
    dedup_hash       BLOB,
    stage            TEXT NOT NULL DEFAULT 'candidate',
    liveness         TEXT NOT NULL DEFAULT 'unverified',
    value_tier       TEXT NOT NULL DEFAULT 'P2',
    domain           TEXT NOT NULL DEFAULT 'general',
    verifier_id      TEXT NOT NULL DEFAULT '',
    proof_traffic_id INTEGER,
    valuation_json   TEXT NOT NULL DEFAULT '{}',
    lineage_json     TEXT NOT NULL DEFAULT '{}',
    verified_at      INTEGER,
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_findings_task ON findings(task_id, severity, id DESC);

CREATE TABLE IF NOT EXISTS llm_profiles (
    id                 INTEGER PRIMARY KEY,
    name               TEXT NOT NULL UNIQUE,
    format             TEXT NOT NULL CHECK (format IN ('openai','anthropic','openai-responses')),
    base_url           TEXT NOT NULL DEFAULT '',
    proxy              TEXT NOT NULL DEFAULT '',
    model              TEXT NOT NULL,
    api_key            TEXT NOT NULL DEFAULT '',
    rate_per_second    REAL NOT NULL DEFAULT 0,
    rate_per_minute    REAL NOT NULL DEFAULT 0,
    context_window_k   INTEGER NOT NULL DEFAULT 128,
    max_tokens         INTEGER NOT NULL DEFAULT 0,
    max_tokens_field   TEXT NOT NULL DEFAULT '',
    session_header_key TEXT NOT NULL DEFAULT '',
    priority           INTEGER NOT NULL DEFAULT 0,
    pool_exclude       INTEGER NOT NULL DEFAULT 0,
    is_default         INTEGER NOT NULL DEFAULT 0,
    streaming          INTEGER NOT NULL DEFAULT 1,
    error_rules_json   TEXT NOT NULL DEFAULT '[]',
    timeout_secs       INTEGER NOT NULL DEFAULT 180,
    temperature        REAL,
    reasoning_effort   TEXT NOT NULL DEFAULT '',
    prompt_cache_mode  TEXT NOT NULL DEFAULT 'auto',
    extra_headers_json     TEXT NOT NULL DEFAULT '{}',
    extra_body_json        TEXT NOT NULL DEFAULT '{}',
    input_modalities_json  TEXT NOT NULL DEFAULT '["text"]',
    reasoning_efforts_json TEXT NOT NULL DEFAULT '',
    updated_at             INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS llm_profile_health (
    profile_id INTEGER PRIMARY KEY REFERENCES llm_profiles(id) ON DELETE CASCADE,
    fails      INTEGER NOT NULL DEFAULT 0,
    trips      INTEGER NOT NULL DEFAULT 0,
    open_until INTEGER NOT NULL DEFAULT 0,
    last_error TEXT NOT NULL DEFAULT '',
    last_at    INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS intercept_rules (
    id              INTEGER PRIMARY KEY,
    name            TEXT NOT NULL UNIQUE,
    enabled         INTEGER NOT NULL DEFAULT 1,
    priority        INTEGER NOT NULL DEFAULT 0,
    match_target    TEXT NOT NULL CHECK (match_target IN ('tool_name','tool_input','shell_command')),
    match_type      TEXT NOT NULL CHECK (match_type IN ('string','regex')),
    pattern         TEXT NOT NULL,
    action          TEXT NOT NULL CHECK (action IN ('allow','deny','ask')),
    message         TEXT NOT NULL DEFAULT '',
    timeout_enabled INTEGER NOT NULL DEFAULT 1,
    timeout_seconds INTEGER NOT NULL DEFAULT 60,
    timeout_action  TEXT NOT NULL DEFAULT 'deny',
    updated_at      INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS intercept_approvals (
    id              INTEGER PRIMARY KEY,
    rule_id         INTEGER REFERENCES intercept_rules(id) ON DELETE SET NULL,
    task_id         INTEGER REFERENCES tasks(id) ON DELETE SET NULL,
    agent_name      TEXT NOT NULL DEFAULT '',
    tool_name       TEXT NOT NULL,
    tool_input_zstd BLOB,
    status          TEXT NOT NULL CHECK (status IN ('pending','allowed','denied','timeout')),
    decision_source TEXT NOT NULL DEFAULT 'rule',
    reason          TEXT NOT NULL DEFAULT '',
    created_at      INTEGER NOT NULL,
    decided_at      INTEGER
);
CREATE INDEX IF NOT EXISTS idx_intercept_approvals_status ON intercept_approvals(status, created_at DESC);

CREATE TABLE IF NOT EXISTS blob_objects (
    hash        BLOB PRIMARY KEY,
    raw_len     INTEGER NOT NULL,
    stored_len  INTEGER NOT NULL,
    ref_count   INTEGER NOT NULL DEFAULT 1,
    last_access INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS traffic_exchanges (
    id               INTEGER PRIMARY KEY,
    ts               INTEGER NOT NULL,
    host             TEXT NOT NULL,
    method           TEXT NOT NULL,
    url              TEXT NOT NULL,
    status           INTEGER NOT NULL DEFAULT 0,
    content_type     TEXT NOT NULL DEFAULT '',
    req_len          INTEGER NOT NULL DEFAULT 0,
    resp_len         INTEGER NOT NULL DEFAULT 0,
    req_head         TEXT NOT NULL DEFAULT '',
    req_body_inline  BLOB,
    req_body_blob    BLOB,
    resp_head        TEXT NOT NULL DEFAULT '',
    resp_body_inline BLOB,
    resp_body_blob   BLOB
);
CREATE INDEX IF NOT EXISTS idx_traffic_ts ON traffic_exchanges(ts DESC);
CREATE INDEX IF NOT EXISTS idx_traffic_host_ts ON traffic_exchanges(host, ts DESC);
CREATE INDEX IF NOT EXISTS idx_traffic_status ON traffic_exchanges(status);

CREATE TABLE IF NOT EXISTS finding_retests (
    id            INTEGER PRIMARY KEY,
    finding_id    INTEGER NOT NULL REFERENCES findings(id) ON DELETE CASCADE,
    status        TEXT NOT NULL CHECK (status IN ('running','completed','failed')),
    verdict       TEXT NOT NULL DEFAULT '' CHECK (verdict IN ('','reproducible','fixed','inconclusive')),
    note          TEXT NOT NULL DEFAULT '',
    summary       TEXT NOT NULL DEFAULT '',
    evidence_zstd BLOB,
    created_at    INTEGER NOT NULL,
    completed_at  INTEGER
);
CREATE INDEX IF NOT EXISTS idx_finding_retests_fid ON finding_retests(finding_id, id DESC);

CREATE TABLE IF NOT EXISTS finding_traffic_links (
    finding_id INTEGER NOT NULL REFERENCES findings(id) ON DELETE CASCADE,
    traffic_id INTEGER NOT NULL REFERENCES traffic_exchanges(id) ON DELETE CASCADE,
    note       TEXT NOT NULL DEFAULT '',
    sort_order INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY(finding_id, traffic_id)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_finding_traffic_tid ON finding_traffic_links(traffic_id);

CREATE TABLE IF NOT EXISTS mcp_servers (
    id           INTEGER PRIMARY KEY,
    name         TEXT NOT NULL UNIQUE,
    transport    TEXT NOT NULL CHECK (transport IN ('http','sse')),
    url          TEXT NOT NULL,
    headers_json TEXT NOT NULL DEFAULT '{}',
    enabled      INTEGER NOT NULL DEFAULT 1,
    updated_at   INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS mcp_tools_cache (
    server_id   INTEGER NOT NULL REFERENCES mcp_servers(id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    schema_json TEXT NOT NULL DEFAULT '{}',
    PRIMARY KEY(server_id, name)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS task_intercept_rules (
    id           INTEGER PRIMARY KEY,
    task_id      INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    enabled      INTEGER NOT NULL DEFAULT 1,
    priority     INTEGER NOT NULL DEFAULT 0,
    match_target TEXT NOT NULL CHECK (match_target IN ('tool_name','tool_input','shell_command')),
    match_type   TEXT NOT NULL CHECK (match_type IN ('string','regex')),
    pattern      TEXT NOT NULL,
    action       TEXT NOT NULL CHECK (action IN ('allow','deny','ask')),
    message      TEXT NOT NULL DEFAULT '',
    updated_at   INTEGER NOT NULL,
    UNIQUE(task_id, name)
);
CREATE INDEX IF NOT EXISTS idx_task_intercept_rules_tid ON task_intercept_rules(task_id, enabled);

CREATE TABLE IF NOT EXISTS notification_channels (
    id               INTEGER PRIMARY KEY,
    name             TEXT NOT NULL UNIQUE,
    kind             TEXT NOT NULL CHECK (kind IN ('dingtalk','feishu','wecom','telegram','webhook','email')),
    enabled          INTEGER NOT NULL DEFAULT 1,
    mode             TEXT NOT NULL DEFAULT 'realtime' CHECK (mode IN ('realtime','digest')),
    min_severity     TEXT NOT NULL DEFAULT 'medium' CHECK (min_severity IN ('critical','high','medium','low','info')),
    rate_per_min     INTEGER NOT NULL DEFAULT 20,
    include_kw       TEXT NOT NULL DEFAULT '',
    exclude_kw       TEXT NOT NULL DEFAULT '',
    on_status_change INTEGER NOT NULL DEFAULT 0,
    config_json      TEXT NOT NULL DEFAULT '{}',
    updated_at       INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS notification_events (
    id           INTEGER PRIMARY KEY,
    finding_id   INTEGER REFERENCES findings(id) ON DELETE SET NULL,
    event_type   TEXT NOT NULL,
    payload_json TEXT NOT NULL,
    created_at   INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS notification_deliveries (
    id              INTEGER PRIMARY KEY,
    event_id        INTEGER NOT NULL REFERENCES notification_events(id) ON DELETE CASCADE,
    channel_id      INTEGER NOT NULL REFERENCES notification_channels(id) ON DELETE CASCADE,
    status          TEXT NOT NULL CHECK (status IN ('pending','sending','sent','failed')),
    attempts        INTEGER NOT NULL DEFAULT 0,
    next_attempt_at INTEGER NOT NULL,
    last_error      TEXT NOT NULL DEFAULT '',
    created_at      INTEGER NOT NULL,
    sent_at         INTEGER,
    UNIQUE(event_id, channel_id)
);
CREATE INDEX IF NOT EXISTS idx_notify_deliv_due ON notification_deliveries(status, next_attempt_at ASC);

CREATE TABLE IF NOT EXISTS asset_intercept_rules (
    id         INTEGER PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,
    enabled    INTEGER NOT NULL DEFAULT 1,
    kind       TEXT NOT NULL CHECK (kind IN ('domain','ip','cidr','url')),
    pattern    TEXT NOT NULL,
    reason     TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS llm_call_records (
    id                INTEGER PRIMARY KEY,
    task_id           INTEGER,
    session_id        TEXT NOT NULL DEFAULT '',
    profile_id        INTEGER,
    profile_name      TEXT NOT NULL DEFAULT '',
    model             TEXT NOT NULL DEFAULT '',
    input_tokens      INTEGER NOT NULL DEFAULT 0,
    output_tokens     INTEGER NOT NULL DEFAULT 0,
    cache_read_tokens INTEGER NOT NULL DEFAULT 0,
    latency_ms        INTEGER NOT NULL DEFAULT 0,
    status            TEXT NOT NULL DEFAULT 'ok',
    error             TEXT NOT NULL DEFAULT '',
    req_zstd          BLOB,
    resp_zstd         BLOB,
    created_at        INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_llm_call_records_ts ON llm_call_records(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_llm_call_records_task ON llm_call_records(task_id, id DESC);

CREATE TABLE IF NOT EXISTS task_categories (
    id         INTEGER PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,
    sort_order INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS task_templates (
    id              INTEGER PRIMARY KEY,
    name            TEXT NOT NULL UNIQUE,
    title           TEXT NOT NULL DEFAULT '',
    goal            TEXT NOT NULL DEFAULT '',
    description     TEXT NOT NULL DEFAULT '',
    max_workers     INTEGER NOT NULL DEFAULT 3,
    timeout_seconds INTEGER NOT NULL DEFAULT 0,
    token_budget    INTEGER NOT NULL DEFAULT 0,
    updated_at      INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS task_archives (
    id           INTEGER PRIMARY KEY,
    task_id      INTEGER,
    title        TEXT NOT NULL DEFAULT '',
    goal         TEXT NOT NULL DEFAULT '',
    size_bytes   INTEGER NOT NULL DEFAULT 0,
    archive_zstd BLOB NOT NULL,
    created_at   INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS scheduled_jobs (
    id               INTEGER PRIMARY KEY,
    name             TEXT NOT NULL UNIQUE,
    enabled          INTEGER NOT NULL DEFAULT 1,
    interval_minutes INTEGER NOT NULL DEFAULT 60,
    collection_id    INTEGER,
    title            TEXT NOT NULL DEFAULT '',
    goal             TEXT NOT NULL DEFAULT '',
    description      TEXT NOT NULL DEFAULT '',
    max_workers      INTEGER NOT NULL DEFAULT 3,
    timeout_seconds  INTEGER NOT NULL DEFAULT 0,
    last_task_id     INTEGER,
    last_run_at      INTEGER,
    next_run_at      INTEGER NOT NULL,
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS conversations (
    id                       INTEGER PRIMARY KEY,
    title                    TEXT NOT NULL DEFAULT '新对话',
    profile_id               INTEGER,
    task_id                  INTEGER,
    source_report_id         INTEGER,
    agent_key                TEXT NOT NULL DEFAULT 'dispatcher',
    context_finding_ids_json TEXT NOT NULL DEFAULT '[]',
    archived                 INTEGER NOT NULL DEFAULT 0,
    archived_at              INTEGER,
    created_at               INTEGER NOT NULL,
    updated_at               INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS conversation_messages (
    id              INTEGER PRIMARY KEY,
    conversation_id INTEGER NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    role            TEXT NOT NULL CHECK (role IN ('user','assistant','system')),
    content         TEXT NOT NULL DEFAULT '',
    tool_calls_json TEXT NOT NULL DEFAULT '[]',
    created_at      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_conv_msgs_cid ON conversation_messages(conversation_id, id ASC);

CREATE TABLE IF NOT EXISTS agents (
    key              TEXT PRIMARY KEY,
    name             TEXT NOT NULL,
    role             TEXT NOT NULL DEFAULT 'specialist',
    description      TEXT NOT NULL DEFAULT '',
    avatar           TEXT NOT NULL DEFAULT 'bot',
    color            TEXT NOT NULL DEFAULT 'cyan',
    is_builtin       INTEGER NOT NULL DEFAULT 0,
    enabled          INTEGER NOT NULL DEFAULT 1,
    system_prompt    TEXT NOT NULL DEFAULT '',
    wrapup_prompt    TEXT NOT NULL DEFAULT '',
    tool_groups_json TEXT NOT NULL DEFAULT '[]',
    tools_json       TEXT NOT NULL DEFAULT '[]',
    scripts_json     TEXT NOT NULL DEFAULT '[]',
    skills_json      TEXT NOT NULL DEFAULT '[]',
    mcp_servers_json TEXT NOT NULL DEFAULT '[]',
    llm_profile_id   INTEGER,
    max_turns        INTEGER NOT NULL DEFAULT 20,
    timeout_seconds  INTEGER NOT NULL DEFAULT 300,
    config_json      TEXT NOT NULL DEFAULT '{}',
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS action_reports (
    id             INTEGER PRIMARY KEY,
    task_id        INTEGER REFERENCES tasks(id) ON DELETE SET NULL,
    title          TEXT NOT NULL,
    risk_level     TEXT NOT NULL DEFAULT 'info' CHECK (risk_level IN ('critical','high','medium','low','info')),
    status         TEXT NOT NULL DEFAULT 'unread' CHECK (status IN ('unread','read','archived')),
    asset_count    INTEGER NOT NULL DEFAULT 0,
    finding_count  INTEGER NOT NULL DEFAULT 0,
    asset_ids_json TEXT NOT NULL DEFAULT '[]',
    what_is_it     TEXT NOT NULL DEFAULT '',
    what_can_it_do TEXT NOT NULL DEFAULT '',
    how_to_use     TEXT NOT NULL DEFAULT '',
    next_steps     TEXT NOT NULL DEFAULT '',
    markdown        TEXT NOT NULL DEFAULT '',
    generated_by    TEXT NOT NULL DEFAULT 'reporter',
    loot_items_json TEXT NOT NULL DEFAULT '[]',
    scope_key       TEXT NOT NULL DEFAULT '',
    revision        INTEGER NOT NULL DEFAULT 1,
    change_summary  TEXT NOT NULL DEFAULT '',
    history_json    TEXT NOT NULL DEFAULT '[]',
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_action_reports_ts ON action_reports(id DESC);
CREATE INDEX IF NOT EXISTS idx_action_reports_task ON action_reports(task_id, id DESC);

CREATE TABLE IF NOT EXISTS evolution_proposals (
    id             INTEGER PRIMARY KEY,
    kind           TEXT NOT NULL CHECK (kind IN ('prompt_improve','script_create','script_improve','script_prune','skill_create','skill_improve','skill_prune','workflow_tune','verifier_create','verifier_improve')),
    target_key     TEXT NOT NULL DEFAULT '',
    title          TEXT NOT NULL,
    rationale      TEXT NOT NULL DEFAULT '',
    evidence_json  TEXT NOT NULL DEFAULT '{}',
    before_text    TEXT NOT NULL DEFAULT '',
    after_text     TEXT NOT NULL DEFAULT '',
    payload_json   TEXT NOT NULL DEFAULT '{}',
    status         TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','applied','rejected')),
    source_task_id INTEGER,
    created_at     INTEGER NOT NULL,
    applied_at     INTEGER
);
CREATE INDEX IF NOT EXISTS idx_evolution_status ON evolution_proposals(status, id DESC);

CREATE TABLE IF NOT EXISTS agent_configs (
    agent_key     TEXT PRIMARY KEY,
    system_prompt TEXT NOT NULL DEFAULT '',
    wrapup_prompt TEXT NOT NULL DEFAULT '',
    updated_at    INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS agent_prompt_versions (
    id            INTEGER PRIMARY KEY,
    agent_key     TEXT NOT NULL,
    system_prompt TEXT NOT NULL DEFAULT '',
    wrapup_prompt TEXT NOT NULL DEFAULT '',
    note          TEXT NOT NULL DEFAULT '',
    created_at    INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_prompt_ver_key ON agent_prompt_versions(agent_key, id DESC);

CREATE TABLE IF NOT EXISTS custom_tools (
    key                TEXT PRIMARY KEY,
    name               TEXT NOT NULL DEFAULT '',
    description        TEXT NOT NULL DEFAULT '',
    command_template   TEXT NOT NULL DEFAULT '',
    params_schema_json TEXT NOT NULL DEFAULT '{}',
    enabled            INTEGER NOT NULL DEFAULT 1,
    timeout_seconds    INTEGER NOT NULL DEFAULT 30,
    category           TEXT NOT NULL DEFAULT 'general',
    language           TEXT NOT NULL DEFAULT 'bash',
    script_body        TEXT NOT NULL DEFAULT '',
    tags_json          TEXT NOT NULL DEFAULT '[]',
    use_count          INTEGER NOT NULL DEFAULT 0,
    success_count      INTEGER NOT NULL DEFAULT 0,
    avg_duration_ms    INTEGER NOT NULL DEFAULT 0,
    last_used_at       INTEGER NOT NULL DEFAULT 0,
    source             TEXT NOT NULL DEFAULT 'manual',
    updated_at         INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS skill_missing_counts (
    name      TEXT PRIMARY KEY,
    hit_count INTEGER NOT NULL DEFAULT 1,
    last_seen INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS asset_drift_events (
    id         INTEGER PRIMARY KEY,
    asset_id   INTEGER NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
    host       TEXT NOT NULL,
    kind       TEXT NOT NULL,
    old_val    TEXT NOT NULL DEFAULT '',
    new_val    TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_asset_drift_ts ON asset_drift_events(id DESC);

CREATE TRIGGER IF NOT EXISTS trg_assets_status_drift
AFTER UPDATE ON assets
WHEN OLD.status_code > 0 AND NEW.status_code > 0 AND OLD.status_code != NEW.status_code
BEGIN
    INSERT INTO asset_drift_events(asset_id, host, kind, old_val, new_val, created_at)
    VALUES (NEW.id, NEW.host, 'status', CAST(OLD.status_code AS TEXT), CAST(NEW.status_code AS TEXT), NEW.last_seen);
END;

CREATE TRIGGER IF NOT EXISTS trg_assets_title_drift
AFTER UPDATE ON assets
WHEN OLD.title != '' AND NEW.title != '' AND OLD.title != NEW.title
BEGIN
    INSERT INTO asset_drift_events(asset_id, host, kind, old_val, new_val, created_at)
    VALUES (NEW.id, NEW.host, 'title', OLD.title, NEW.title, NEW.last_seen);
END;

CREATE TABLE IF NOT EXISTS verifiers (
    id              TEXT PRIMARY KEY,
    name            TEXT NOT NULL,
    domain          TEXT NOT NULL DEFAULT 'general',
    description     TEXT NOT NULL DEFAULT '',
    kind            TEXT NOT NULL DEFAULT 'yaml' CHECK (kind IN ('builtin','yaml')),
    enabled         INTEGER NOT NULL DEFAULT 1,
    yaml_body       TEXT NOT NULL DEFAULT '',
    source          TEXT NOT NULL DEFAULT 'builtin',
    run_count       INTEGER NOT NULL DEFAULT 0,
    live_count      INTEGER NOT NULL DEFAULT 0,
    dead_count      INTEGER NOT NULL DEFAULT 0,
    avg_latency_ms  INTEGER NOT NULL DEFAULT 0,
    last_run_at     INTEGER NOT NULL DEFAULT 0,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_verifiers_domain ON verifiers(domain, enabled);

CREATE TABLE IF NOT EXISTS evolution_signals (
    id                  INTEGER PRIMARY KEY,
    domain              TEXT NOT NULL DEFAULT 'general',
    signal_kind         TEXT NOT NULL CHECK (signal_kind IN (
                            'unmatched_verifier',
                            'retest_to_verifier',
                            'agent_capability_gap',
                            'repeated_manual_probe',
                            'high_noise_detector'
                        )),
    signature           TEXT NOT NULL,
    title               TEXT NOT NULL,
    detail              TEXT NOT NULL DEFAULT '',
    suggested_direction TEXT NOT NULL DEFAULT '',
    sample_task_id      INTEGER,
    sample_finding_id   INTEGER,
    evidence_json       TEXT NOT NULL DEFAULT '{}',
    hit_count           INTEGER NOT NULL DEFAULT 1,
    est_tokens_savable  INTEGER NOT NULL DEFAULT 0,
    status              TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open','proposed','resolved','dismissed')),
    linked_proposal_id  INTEGER,
    first_seen          INTEGER NOT NULL,
    last_seen           INTEGER NOT NULL,
    UNIQUE(domain, signal_kind, signature)
);
CREATE INDEX IF NOT EXISTS idx_evo_signals_rank ON evolution_signals(status, hit_count DESC, last_seen DESC);
