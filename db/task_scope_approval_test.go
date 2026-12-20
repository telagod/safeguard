package db

import (
	"encoding/json"
	"testing"
	"time"
)

// TestTaskScopeOperatorApprovalBackfillMigration0023 verifies that migration
// 0023 backfills approved_by_operator=true ONLY for legacy source='manual'
// rows while leaving source='agent' and source='auto' rows false.
func TestTaskScopeOperatorApprovalBackfillMigration0023(t *testing.T) {
	dsn := scratchDSN(t, "ts_approval_0023")

	d, err := Open(dsn)
	if err != nil {
		t.Fatalf("initial Open: %v", err)
	}
	coID, _, _, _, _, err := d.Companies().CreateCompanyWithScope("Mig23 Corp", "", []ScopeInput{{Kind: "domain", Value: "mig23.test"}}, "test", true)
	if err != nil {
		t.Fatalf("CreateCompanyWithScope: %v", err)
	}
	task, err := d.CreateTaskWithOptions("mig23-task", "goal", TaskCreateOptions{})
	if err != nil {
		t.Fatalf("CreateTaskWithOptions: %v", err)
	}

	// Insert legacy pre-0023 rows directly with approved_by_operator=FALSE:
	// - manual domain, IP, and company rows -> MUST become TRUE
	// - agent domain and IP rows -> MUST stay FALSE
	// - auto domain and IP rows -> MUST stay FALSE
	stmts := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO task_scope(task_id, kind, domain, source, approved_by_operator) VALUES ($1, 'root_domain', 'manual-legacy.test', 'manual', FALSE)`, []any{task.ID}},
		{`INSERT INTO task_scope(task_id, kind, net, source, approved_by_operator) VALUES ($1, 'ip', '198.51.100.10/32'::cidr, 'manual', FALSE)`, []any{task.ID}},
		{`INSERT INTO task_scope(task_id, kind, company_id, source, approved_by_operator) VALUES ($1, 'company', $2, 'manual', FALSE)`, []any{task.ID, coID}},
		{`INSERT INTO task_scope(task_id, kind, domain, source, approved_by_operator) VALUES ($1, 'root_domain', 'agent-legacy.test', 'agent', FALSE)`, []any{task.ID}},
		{`INSERT INTO task_scope(task_id, kind, net, source, approved_by_operator) VALUES ($1, 'ip', '198.51.100.20/32'::cidr, 'agent', FALSE)`, []any{task.ID}},
		{`INSERT INTO task_scope(task_id, kind, domain, source, approved_by_operator) VALUES ($1, 'root_domain', 'auto-legacy.test', 'auto', FALSE)`, []any{task.ID}},
		{`INSERT INTO task_scope(task_id, kind, net, source, approved_by_operator) VALUES ($1, 'ip', '198.51.100.30/32'::cidr, 'auto', FALSE)`, []any{task.ID}},
	}
	for _, st := range stmts {
		if _, err := d.Exec(st.sql, st.args...); err != nil {
			t.Fatalf("seed legacy row: %v", err)
		}
	}
	if _, err := d.Exec(`DELETE FROM schema_migrations WHERE version >= 23`); err != nil {
		t.Fatalf("delete migration 23 marker: %v", err)
	}
	d.Close()

	// Re-open so migration 0023 executes against the legacy rows.
	d2, err := Open(dsn)
	if err != nil {
		t.Fatalf("re-Open with migration 0023: %v", err)
	}
	defer d2.Close()

	rows, err := d2.Assets().ListTaskScope(task.ID)
	if err != nil {
		t.Fatalf("ListTaskScope: %v", err)
	}
	if len(rows) != 7 {
		t.Fatalf("expected 7 task_scope rows, got %d", len(rows))
	}
	manualCount, agentCount, autoCount := 0, 0, 0
	for _, r := range rows {
		switch r.Source {
		case "manual":
			manualCount++
			// 0047 preserves the 0023 backfill in the review record. A
			// historical manual flag alone no longer suffices for egress.
			detail, err := d2.ScopeReview(t.Context(), task.ID, r.ID)
			var original TaskScope
			if err != nil || json.Unmarshal(detail.Original, &original) != nil || !original.ApprovedByOperator ||
				r.ApprovedByOperator || !r.PendingOperatorReview {
				t.Errorf("legacy manual backfill or quarantine incorrect for %+v: %v", r, err)
			}
		case "agent":
			agentCount++
			if r.ApprovedByOperator {
				t.Errorf("legacy agent row %+v was unexpectedly marked approved_by_operator=true", r)
			}
		case "auto":
			autoCount++
			if r.ApprovedByOperator {
				t.Errorf("legacy auto row %+v was unexpectedly marked approved_by_operator=true", r)
			}
		default:
			t.Errorf("unexpected source %q", r.Source)
		}
	}
	if manualCount != 3 || agentCount != 2 || autoCount != 2 {
		t.Fatalf("unexpected source counts manual=%d agent=%d auto=%d", manualCount, agentCount, autoCount)
	}
}

func TestTaskScopeHostCIDRPreservesIPAndPromotesSibling(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	defer d.Close()

	task, err := d.CreateTaskWithOptions("ip-host-cidr-promote", "goal", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	as := d.Assets()

	// 1. Agent inserts 82.70.72.49 -> stored as kind='ip', net='82.70.72.49/32', approved=false.
	ag, err := as.AddAgentScope(task.ID, "ip", "82.70.72.49", "found", "agent")
	if err != nil || ag.Kind != "ip" || ag.Net != "82.70.72.49/32" || ag.ApprovedByOperator {
		t.Fatalf("agent IP add = %+v, err=%v", ag, err)
	}

	// 2. UI sends kind='ip', value='82.70.72.49/32' (postgres cidr::text) -> stays kind='ip' and promotes in place!
	op, err := as.AddOperatorScope(task.ID, "ip", "82.70.72.49/32", "operator approve")
	if err != nil || op.Kind != "ip" || !op.ApprovedByOperator {
		t.Fatalf("operator IP approve with /32 = %+v, err=%v", op, err)
	}
	rows, err := as.ListTaskScope(task.ID)
	if err != nil || len(rows) != 1 || !rows[0].ApprovedByOperator {
		t.Fatalf("expected single promoted ip row, got %+v (err=%v)", rows, err)
	}

	// 3. Opposite-kind sibling promotion: unapproved 'ip' promoted when approved as 'cidr' (and IPv6 /128).
	if _, err := as.AddAgentScope(task.ID, "ip", "2001:db8::9", "v6 agent", "agent"); err != nil {
		t.Fatal(err)
	}
	if _, err := as.AddOperatorScope(task.ID, "cidr", "2001:db8::9/128", "v6 cidr approve"); err != nil {
		t.Fatal(err)
	}
	rows, err = as.ListTaskScope(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if !r.ApprovedByOperator {
			t.Fatalf("sibling row stayed unapproved: %+v", r)
		}
	}
}

func TestExpireStalePendingIntercepts(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	defer d.Close()

	oldID, err := d.CreateInterceptPending(0, 0, "1", "worker", "Bash", []byte(`{"command":"echo old"}`), "stale pending test")
	if err != nil {
		t.Fatal(err)
	}
	freshID, err := d.CreateInterceptPending(0, 0, "1", "worker", "Bash", []byte(`{"command":"echo fresh"}`), "fresh pending test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE intercept_pending SET created_at = NOW() - INTERVAL '2 hours' WHERE id=$1`, oldID); err != nil {
		t.Fatal(err)
	}
	n, err := d.ExpireStalePendingIntercepts(30 * time.Minute)
	if err != nil || n < 1 {
		t.Fatalf("ExpireStalePendingIntercepts = (%d, %v)", n, err)
	}
	oldRow, _ := d.GetInterceptPending(oldID)
	freshRow, _ := d.GetInterceptPending(freshID)
	if oldRow == nil || oldRow.Status != "timeout" || oldRow.DecidedBy != "system" {
		t.Fatalf("old row not expired: %+v", oldRow)
	}
	if freshRow == nil || freshRow.Status != "pending" {
		t.Fatalf("fresh row should stay pending: %+v", freshRow)
	}
	// Cleanup fresh row so subsequent tests see clean pending table.
	_, _ = d.Exec(`DELETE FROM intercept_pending WHERE id IN ($1,$2)`, oldID, freshID)
}
