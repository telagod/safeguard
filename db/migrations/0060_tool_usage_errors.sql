-- Tool call ledger error flag: lets tool-design audits report error rates per
-- tool/agent without storing arguments or results.
ALTER TABLE tool_usage ADD COLUMN IF NOT EXISTS is_error BOOLEAN NOT NULL DEFAULT false;
