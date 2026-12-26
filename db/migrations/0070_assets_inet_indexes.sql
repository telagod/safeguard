-- Coverage / scope joins match an asset's IP against task_scope.net with
-- try_inet(a.ip) or try_inet(a.domain) (IP-literal host rows). Without an index
-- the planner can only nest-loop every asset row against every ip/cidr scope
-- row (hundreds of millions of comparisons for a task with ~1,100 IP scopes).
-- Both are partial GiST indexes over the inet cast, so ordinary DNS names and
-- rows without an IP never enter the index.
--
-- Plain (non-concurrent) CREATE INDEX: migrations run in a transaction where
-- CONCURRENTLY is not allowed. For a very large asset table build the same
-- indexes online first:
--   CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_av2_try_inet_ip ON assets USING gist (try_inet(ip) inet_ops) WHERE ip IS NOT NULL;
--   CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_av2_try_inet_domain ON assets USING gist (try_inet(domain) inet_ops) WHERE domain IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_av2_try_inet_ip
    ON assets USING gist (try_inet(ip) inet_ops) WHERE ip IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_av2_try_inet_domain
    ON assets USING gist (try_inet(domain) inet_ops) WHERE domain IS NOT NULL;
