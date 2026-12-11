-- Named asset collections (produced by FOFA / Shodan / ScopeSentry sync or manual
-- curation) and collection-scoped task target grants (kind='collection') with
-- materialized egress snapshots in task_scope_egress.

CREATE TABLE IF NOT EXISTS asset_collections (
    id         BIGSERIAL PRIMARY KEY,
    name       TEXT NOT NULL,
    nkey       TEXT NOT NULL UNIQUE,
    query      TEXT NOT NULL DEFAULT '',
    source     TEXT NOT NULL DEFAULT 'fofa',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS asset_collection_members (
    collection_id BIGINT NOT NULL REFERENCES asset_collections(id) ON DELETE CASCADE,
    asset_id      BIGINT NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
    added_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (collection_id, asset_id)
);
CREATE INDEX IF NOT EXISTS idx_acm_asset ON asset_collection_members(asset_id);

ALTER TABLE task_scope ADD COLUMN IF NOT EXISTS collection_id BIGINT REFERENCES asset_collections(id) ON DELETE CASCADE;
ALTER TABLE task_scope DROP CONSTRAINT IF EXISTS task_scope_kind_check;
ALTER TABLE task_scope ADD CONSTRAINT task_scope_kind_check
    CHECK (kind IN ('company','collection','root_domain','subdomain','ip','cidr','icp','keyword'));
DROP INDEX IF EXISTS uq_task_scope_v2;
CREATE UNIQUE INDEX IF NOT EXISTS uq_task_scope_v3 ON task_scope(
    task_id, kind, COALESCE(domain,''), COALESCE(net::text,''), COALESCE(company_id,0), COALESCE(value,''), COALESCE(collection_id,0));
CREATE INDEX IF NOT EXISTS idx_ts_collection ON task_scope(collection_id) WHERE kind = 'collection';

ALTER TABLE task_scope_egress ADD COLUMN IF NOT EXISTS collection_id BIGINT REFERENCES asset_collections(id) ON DELETE CASCADE;
CREATE INDEX IF NOT EXISTS idx_task_scope_egress_collection ON task_scope_egress(collection_id);
