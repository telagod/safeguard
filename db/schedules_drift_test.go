package db

import (
	"testing"
	"time"
)

func TestAssetTriageDriftTriggersAndSchedules(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { d.Close() })

	var assetID, t1ID, t2ID, jobID int64
	t.Cleanup(func() {
		if jobID > 0 {
			_, _ = d.Exec(`DELETE FROM scheduled_jobs WHERE id=$1`, jobID)
		}
		_, _ = d.Exec(`DELETE FROM findings WHERE name LIKE 't-sched-diff-%'`)
		if t1ID > 0 {
			_ = d.DeleteTask(t1ID)
		}
		if t2ID > 0 {
			_ = d.DeleteTask(t2ID)
		}
		if assetID > 0 {
			_, _ = d.Exec(`DELETE FROM asset_drift_events WHERE asset_id=$1`, assetID)
			_, _ = d.Exec(`DELETE FROM assets WHERE id=$1`, assetID)
		}
	})

	// 1. Insert service asset -> trg_assets_drift inserts a 'new_asset' drift event.
	if err := d.QueryRow(`
		INSERT INTO assets(type, url, domain, port, page_title, status_code, technologies)
		VALUES ('service', 'https://ollama-drift-test.example:11434', 'ollama-drift-test.example', 11434, 'Ollama is running', 403, ARRAY['ollama'])
		RETURNING id`,
	).Scan(&assetID); err != nil {
		t.Fatal(err)
	}

	// Update status_code 403 -> 200 and open_ports -> fires status_change (high) + port_change (medium).
	if _, err := d.Exec(`UPDATE assets SET status_code=200, open_ports=ARRAY['{"port":11434,"service":"ollama"}'::jsonb] WHERE id=$1`, assetID); err != nil {
		t.Fatal(err)
	}

	driftEvs, err := d.ListAssetDriftEvents(0, false, 20)
	if err != nil {
		t.Fatal(err)
	}
	seenNew, seenStatusHigh, seenPort := false, false, false
	var statusEvID int64
	for _, ev := range driftEvs {
		if ev.AssetID != assetID {
			continue
		}
		switch ev.DriftKind {
		case "new_asset":
			seenNew = true
		case "status_change":
			if ev.Severity == "high" && ev.OldValue == "403" && ev.NewValue == "200" {
				seenStatusHigh = true
				statusEvID = ev.ID
			}
		case "port_change":
			seenPort = true
		}
	}
	if !seenNew || !seenStatusHigh || !seenPort {
		t.Fatalf("missing drift trigger events: new=%v statusHigh=%v port=%v events=%+v", seenNew, seenStatusHigh, seenPort, driftEvs)
	}
	if err := d.AckAssetDriftEvent(statusEvID); err != nil {
		t.Fatal(err)
	}

	// 2. Auto-triage classifies Ollama asset as ai_llm (score 95), and respects manual override.
	if n, err := d.BatchTriageAssets(0, false, 500); err != nil || n == 0 {
		t.Fatalf("BatchTriageAssets: n=%d err=%v", n, err)
	}
	list, err := d.Assets().GetByIDs([]int64{assetID})
	if err != nil || len(list) != 1 {
		t.Fatal(err)
	}
	if err := d.Assets().PopulateAssetTriage(list); err != nil {
		t.Fatal(err)
	}
	if list[0].TriageCategory != TriageAILLM || list[0].TriageScore != 95 {
		t.Fatalf("expected ai_llm / 95, got %+v", list[0])
	}
	if err := d.SetAssetTriageOverride(assetID, TriageAdminControl, 99, "operator manual bump"); err != nil {
		t.Fatal(err)
	}
	// Running BatchTriageAssets with includeOverridden=false preserves operator override!
	if _, err := d.BatchTriageAssets(0, false, 500); err != nil {
		t.Fatal(err)
	}
	_ = d.Assets().PopulateAssetTriage(list)
	if list[0].TriageCategory != TriageAdminControl || list[0].TriageScore != 99 || !list[0].TriageOverride {
		t.Fatalf("manual override overwritten unexpectedly: %+v", list[0])
	}

	// 3. Scheduled job claim + FindingDiff computation across two runs.
	past := time.Now().UTC().Add(-2 * time.Minute)
	job, err := d.CreateScheduledJob(&ScheduledJob{
		Name:            "t-nightly-sweep",
		Enabled:         true,
		CronExpr:        "*/15 * * * *",
		CollectionID:    nil,
		GoalTemplate:    "Re-audit target surface",
		VerifyFunnel:    true,
		NextRunAt:       &past,
	})
	if err != nil {
		t.Fatal(err)
	}
	jobID = job.ID
	if job.IntervalMinutes != 15 {
		t.Fatalf("expected interval 15 from cron */15, got %d", job.IntervalMinutes)
	}

	claimed, err := d.ClaimDueScheduledJobs(10)
	if err != nil || len(claimed) == 0 {
		t.Fatalf("expected claimed job, got len=%d err=%v", len(claimed), err)
	}

	t1, err := d.CreateTask("t-sched-1", "g1", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t1ID = t1.ID
	t2, err := d.CreateTask("t-sched-2", "g2", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t2ID = t2.ID

	_, _ = d.Exec(`INSERT INTO findings(task_id, vulnclass, name, severity) VALUES ($1,'sqli','t-sched-diff-resolved','high'),($1,'xss','t-sched-diff-persisting','medium')`, t1ID)
	_, _ = d.Exec(`INSERT INTO findings(task_id, vulnclass, name, severity) VALUES ($1,'xss','t-sched-diff-persisting','medium'),($1,'ssrf','t-sched-diff-new','critical')`, t2ID)

	diff, err := d.ComputeFindingDiff(&t1ID, t2ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(diff.New) != 1 || len(diff.Resolved) != 1 || len(diff.Persisting) != 1 {
		t.Fatalf("FindingDiff mismatch: %+v", diff)
	}
	run, err := d.RecordScheduledJobRun(&ScheduledJobRun{
		JobID:              jobID,
		TaskID:             &t2ID,
		Status:             "completed",
		NewFindings:        len(diff.New),
		ResolvedFindings:   len(diff.Resolved),
		PersistingFindings: len(diff.Persisting),
		FindingDiff:        &diff,
	})
	if err != nil || run.ID <= 0 || run.NewFindings != 1 {
		t.Fatalf("RecordScheduledJobRun: %+v err=%v", run, err)
	}

	// EnsureAssetsTriaged backfill + AssetCategorySummaries + QueryAssetsBySurface + UpdateAssetTriage
	_, _ = d.Exec(`UPDATE assets SET triage_category='', triage_score=0, triage_override=false WHERE id=$1`, assetID)
	if bf, err := d.EnsureAssetsTriaged(); err != nil || bf < 1 {
		t.Fatalf("EnsureAssetsTriaged failed: bf=%d err=%v", bf, err)
	}
	ov, err := d.AssetCategorySummaries(0, 0)
	if err != nil || ov.TotalAll == 0 || len(ov.Categories) != 9 {
		t.Fatalf("AssetCategorySummaries unexpected: %+v err=%v", ov, err)
	}
	surfAssets, surfTotal, err := d.QueryAssetsBySurface(SurfaceAssetFilter{Priority: "high", Limit: 20})
	if err != nil || surfTotal == 0 || len(surfAssets) == 0 {
		t.Fatalf("QueryAssetsBySurface high failed: total=%d len=%d err=%v", surfTotal, len(surfAssets), err)
	}
	doneStatus := "done"
	if err := d.UpdateAssetTriage(assetID, nil, nil, nil, &doneStatus); err != nil {
		t.Fatalf("UpdateAssetTriage status failed: %v", err)
	}
	updatedAsset, _, err := d.QueryAssetsBySurface(SurfaceAssetFilter{TriageStatus: "done", Query: "ollama-drift-test.example", Limit: 10})
	if err != nil || len(updatedAsset) == 0 || updatedAsset[0].TriageStatus != "done" {
		t.Fatalf("expected asset marked done: %+v err=%v", updatedAsset, err)
	}
}
