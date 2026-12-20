package db

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"testing"
	"testing/fstest"
)

func scopeReviewUpgradeDB(t *testing.T) (string, *DB) {
	t.Helper()
	dsn := scratchDSN(t, "sandbox_scope_0047")
	src := migrationsFS()
	entries, err := fs.ReadDir(src, ".")
	if err != nil {
		t.Fatal(err)
	}
	prev := fstest.MapFS{}
	for _, e := range entries {
		if e.Name() >= "0047" {
			continue
		}
		data, err := fs.ReadFile(src, e.Name())
		if err != nil {
			t.Fatal(err)
		}
		prev[e.Name()] = &fstest.MapFile{Data: data}
	}
	d, err := openWithMigrations(dsn, prev)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return dsn, d
}

func TestSandboxScopeReviewUpgradePreservesEvidenceAndRejectsStaleChanges(t *testing.T) {
	dsn, old := scopeReviewUpgradeDB(t)
	task, err := old.CreateTaskWithOptions("fixture", "fixture", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	tid := task.ID
	for _, name := range []string{"legacy.invalid", "unmarked.invalid", "recent.invalid"} {
		reason := "Public egress auto-approved: synthetic"
		if name == "unmarked.invalid" {
			reason = "also seen earlier"
		}
		if _, err := old.Assets().AddOperatorScope(tid, "subdomain", name, reason); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := old.Exec(`UPDATE task_scope SET created_at=(SELECT applied_at-interval '1 day' FROM schema_migrations WHERE version=44) WHERE task_id=$1 AND domain<>'recent.invalid'`, tid); err != nil {
		t.Fatal(err)
	}
	id := strconv.FormatInt(tid, 10)
	rev, err := old.SandboxDispatchRevision(t.Context(), tid, id)
	if err != nil {
		t.Fatal(err)
	}
	old.Close()
	d, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.CheckSandboxLease(t.Context(), id, rev); !errors.Is(err, ErrSandboxRevocationPending) {
		t.Fatalf("old active policy survived: %v", err)
	}
	pending, err := d.PendingSandboxRevocations(t.Context(), tid)
	if err != nil || len(pending) != 1 || pending[0].Revision != rev+1 {
		t.Fatalf("migration did not coalesce old authorization edits: %+v %v", pending, err)
	}
	grants, err := d.TaskEgressGrants(tid)
	if err != nil || len(grants) != 1 || grants[0].Value != "recent.invalid" {
		t.Fatalf("grants=%+v %v", grants, err)
	}
	rows, err := d.Assets().ListTaskScopeWithSources(tid)
	if err != nil || len(rows) != 3 {
		t.Fatalf("rows=%+v %v", rows, err)
	}
	for _, r := range rows {
		if r.Domain == "recent.invalid" {
			if r.PendingOperatorReview || !r.ApprovedByOperator {
				t.Fatal("manual approval lost based on reason alone")
			}
			continue
		}
		if !r.PendingOperatorReview || r.ApprovedByOperator || !r.Expanded || r.ReviewRevision == "" {
			t.Fatalf("not quarantined: %+v", r)
		}
		rev, err := strconv.ParseInt(r.ReviewRevision, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		detail, err := d.ScopeReview(t.Context(), tid, r.ID)
		var orig TaskScope
		if err != nil || detail.Revision != r.ReviewRevision || json.Unmarshal(detail.Original, &orig) != nil ||
			!orig.ApprovedByOperator || orig.Reason != r.Reason || orig.Domain != r.Domain {
			t.Fatalf("missing old evidence: %+v %v", detail, err)
		}
		if _, err := d.Assets().AddOperatorScope(tid, r.Kind, r.Domain, "duplicate"); !IsPendingScopeReview(err) {
			t.Fatalf("duplicate grant %v", err)
		}
		if _, err := d.Assets().AddOperatorScope(tid, "root_domain", r.Domain, "alias"); !IsPendingScopeReview(err) {
			t.Fatalf("equivalent domain grant %v", err)
		}
		if _, err := d.Assets().DeleteTaskScope(tid, r.ID); !IsPendingScopeReview(err) {
			t.Fatalf("delete %v", err)
		}
		act := ApprovalActor{Subject: "fixture", Session: "synthetic"}
		if err := d.DecideScopeReview(t.Context(), tid, r.ID, rev+1, "approve", "fixture", act); !errors.Is(err, ErrScopeReviewChanged) {
			t.Fatalf("wrong version %v", err)
		}
		decision := "reject"
		if r.Domain == "unmarked.invalid" {
			decision = "approve"
		}
		if err := d.DecideScopeReview(t.Context(), tid, r.ID, rev, decision, "fixture", act); err != nil {
			t.Fatal(err)
		}
		if err := d.DecideScopeReview(t.Context(), tid, r.ID, rev, "approve", "repeat", act); !errors.Is(err, ErrScopeReviewChanged) {
			t.Fatalf("reused decision %v", err)
		}
	}
	var logged int
	if err := d.QueryRow(`SELECT count(*) FROM sandbox_scope_reviews WHERE task_id=$1 AND reviewer->>'approver_session'='synthetic'
	   AND reason='fixture' AND decision IS NOT NULL AND decided_at IS NOT NULL`, tid).Scan(&logged); err != nil || logged != 2 {
		t.Fatalf("audit=%d %v", logged, err)
	}
	d.Close()
	d2, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	grants, err = d2.TaskEgressGrants(tid)
	if err != nil || len(grants) != 2 {
		t.Fatalf("grants after restart=%+v %v", grants, err)
	}
	for _, e := range grants {
		if e.Value == "legacy.invalid" {
			t.Fatal("rejected scope reactivated")
		}
	}
}

func TestSandboxLeaseDispatchReusesUnchangedTuple(t *testing.T) {
	d, err := Open(scratchDSN(t, "lease_no_rewrite"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	task, err := d.CreateTaskWithOptions("fixture", "fixture", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	id := strconv.FormatInt(task.ID, 10)
	ctx := t.Context()
	rev, err := d.SandboxDispatchRevision(ctx, task.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	state := func() string {
		t.Helper()
		var out string
		if err := d.QueryRow(`SELECT xmin::text || '/' || ctid::text || '/' || (SELECT last_value FROM sandbox_revision_seq)::text
		 FROM sandbox_policy_leases WHERE sandbox_id=$1`, id).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := state()
	for range 64 {
		if next, err := d.SandboxDispatchRevision(ctx, task.ID, id); err != nil || next != rev {
			t.Fatalf("dispatch=%d %v", next, err)
		}
		if err := d.CheckSandboxLease(ctx, id, rev); err != nil {
			t.Fatal(err)
		}
	}
	if after := state(); after != before {
		t.Fatalf("lease changed under repeated dispatch: %q -> %q", before, after)
	}
}

func TestSandboxScopeReviewFrozenMembershipAndInheritance(t *testing.T) {
	dsn, old := scopeReviewUpgradeDB(t)
	co, _, _, _, _, err := old.Companies().CreateCompanyWithScope("Fixture 0047", "", []ScopeInput{
		{Kind: "domain", Value: "keep.invalid"}, {Kind: "domain", Value: "gone.invalid"},
	}, "fixture", true)
	if err != nil {
		t.Fatal(err)
	}
	var col int64
	if err := old.QueryRow(`INSERT INTO asset_collections(name,nkey) VALUES ('synthetic','synthetic') RETURNING id`).Scan(&col); err != nil {
		t.Fatal(err)
	}
	add := func(d *DB, member string) {
		t.Helper()
		if _, err := d.Exec(`WITH member AS (INSERT INTO assets(type,domain) VALUES('subdomain',$2) RETURNING id)
			INSERT INTO asset_collection_members(collection_id,asset_id) SELECT $1,id FROM member`, col, member); err != nil {
			t.Fatal(err)
		}
	}
	add(old, "keep-collection.invalid")
	add(old, "removed-collection.invalid")
	add(old, "changed-collection.invalid")
	opts := TaskCreateOptions{CompanyIDs: []int64{co}, CollectionIDs: []int64{col}}
	task, err := old.CreateTaskWithOptions("fixture", "fixture", opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`UPDATE task_scope SET created_at=(SELECT applied_at-interval '1 day' FROM schema_migrations WHERE version=44) WHERE task_id=$1`, task.ID); err != nil {
		t.Fatal(err)
	}
	old.Close()
	d, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	derived := opts
	derived.CompanyScopeByAgent, derived.CollectionScopeByAgent = true, true
	derived.CompanyScopeCallerID, derived.CollectionScopeCallerID = task.ID, task.ID
	check := func(tid int64, want int) {
		t.Helper()
		grants, err := d.TaskEgressGrants(tid)
		if err != nil || len(grants) != want {
			t.Fatalf("grants=%+v, want=%d %v", grants, want, err)
		}
		if want == 2 {
			for _, g := range grants {
				if g.Value != "keep.invalid" && g.Value != "keep-collection.invalid" {
					t.Fatalf("unexpected member %+v", g)
				}
			}
		}
	}
	check(task.ID, 0)
	child, err := d.CreateTaskWithOptions("child", "fixture", derived)
	if err != nil {
		t.Fatal(err)
	}
	check(child.ID, 0)
	if _, err := d.Exec(`DELETE FROM company_scope WHERE company_id=$1 AND domain='gone.invalid'`, co); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO company_scope(company_id,kind,domain,raw,approved_by_operator) VALUES($1,'domain','fresh.invalid','fixture',true)`, co); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`DELETE FROM asset_collection_members WHERE collection_id=$1 AND asset_id IN (SELECT id FROM assets WHERE domain='removed-collection.invalid')`, col); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE assets SET domain='new-name.invalid' WHERE domain='changed-collection.invalid'`); err != nil {
		t.Fatal(err)
	}
	add(d, "fresh-collection.invalid")
	rows, err := d.Assets().ListTaskScope(task.ID)
	if err != nil || len(rows) != 2 {
		t.Fatalf("scopes=%+v %v", rows, err)
	}
	for _, r := range rows {
		rev, err := strconv.ParseInt(r.ReviewRevision, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.DecideScopeReview(t.Context(), task.ID, r.ID, rev, "approve", "fixture", ApprovalActor{Subject: "fixture"}); err != nil {
			t.Fatal(err)
		}
	}
	check(task.ID, 2)
	child, err = d.CreateTaskWithOptions("child 2", "fixture", derived)
	if err != nil {
		t.Fatal(err)
	}
	check(child.ID, 2)
	manual, err := d.CreateTaskWithOptions("explicit", "fixture", opts)
	if err != nil {
		t.Fatal(err)
	}
	check(manual.ID, 5)
}

func TestSandboxScopeReviewLegacyArchiveRequiresFreshEvidence(t *testing.T) {
	d, task, _ := archiveHistoryTask(t)
	var col, scope int64
	if err := d.QueryRow(`INSERT INTO asset_collections(name,nkey) VALUES('fixture',$1) RETURNING id`, fmt.Sprintf("review-%d", task.ID)).Scan(&col); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM asset_collections WHERE id=$1`, col) })
	if err := d.QueryRow(`INSERT INTO task_scope(task_id,kind,collection_id,source,approved_by_operator)
	 VALUES ($1,'collection',$2,'manual',true) RETURNING id`, task.ID, col).Scan(&scope); err != nil {
		t.Fatal(err)
	}
	job := archiveHistoryClaim(t, d, task.ID)
	snapshot, err := d.SnapshotTaskArchive(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.CompleteTaskArchive(job, snapshot, "fixture", "fixture", 1, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`DELETE FROM task_scope WHERE id=$1`, scope); err != nil {
		t.Fatal(err)
	}
	snapshot.FormatVersion = 3
	archiveHistoryRestore(t, d, job, snapshot)
	detail, err := d.ScopeReview(t.Context(), task.ID, scope)
	if err != nil || detail.Hint != "legacy_archive" {
		t.Fatalf("missing review %+v %v", detail, err)
	}
	rev, _ := strconv.ParseInt(detail.Revision, 10, 64)
	if err := d.DecideScopeReview(t.Context(), task.ID, scope, rev, "approve", "fixture", ApprovalActor{Subject: "fixture"}); !errors.Is(err, ErrScopeReviewEmpty) {
		t.Fatalf("empty set %v", err)
	}
	if _, err := d.ScopeReview(t.Context(), task.ID, scope); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`DELETE FROM asset_collections WHERE id=$1`, col); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ScopeReview(t.Context(), task.ID, scope); !errors.Is(err, ErrScopeReviewChanged) {
		t.Fatalf("deleted owner still reviewable: %v", err)
	}
}

func TestSandboxScopeReviewArchiveSeparatesProposalsAndRevocations(t *testing.T) {
	for _, version := range []int{3, TaskArchiveFormatVersion} {
		t.Run(strconv.Itoa(version), func(t *testing.T) {
			d, task, _ := archiveHistoryTask(t)
			const originalText = "synthetic original\n审批依据"
			if _, err := d.Exec(`INSERT INTO task_scope
 (task_id,kind,domain,source,approved_by_operator,expanded,reason) VALUES
 ($1,'subdomain','proposed.invalid','agent',false,true,'Public egress auto-approved: ordinary proposal'),
 ($1,'subdomain','auto.invalid','auto',false,true,'ordinary expansion'),
 ($1,'subdomain','approved.invalid','agent',true,false,$2),
 ($1,'subdomain','early.invalid','manual',true,false,'prior to the approval field'),
 ($1,'subdomain','withdrawn.invalid','manual',false,true,'withdrawn before archive'),
 ($1,'subdomain','current.invalid','manual',true,false,'old reason'),
 ($1,'subdomain','retired.invalid','manual',true,false,'past decision')`, task.ID, originalText); err != nil {
				t.Fatal(err)
			}
			// The approval was reviewed and subsequently withdrawn by deletion.
			if _, err := d.Exec(`INSERT INTO sandbox_scope_reviews
 (task_id,scope_id,hint,original,decision,decided_at,reason)
 SELECT task_id,id,'legacy_unverified',to_jsonb(s),'approve',now(),'past review'
 FROM task_scope s WHERE task_id=$1 AND domain='retired.invalid'`, task.ID); err != nil {
				t.Fatal(err)
			}
			job := archiveHistoryClaim(t, d, task.ID)
			snapshot, err := d.SnapshotTaskArchive(task.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := d.CompleteTaskArchive(job, snapshot, "fixture", "fixture", 1, 1); err != nil {
				t.Fatal(err)
			}
			if _, err := d.Exec(`UPDATE task_scope SET approved_by_operator=false,expanded=true,reason='current withdrawal'
 WHERE task_id=$1 AND domain='current.invalid'`, task.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := d.Exec(`DELETE FROM task_scope WHERE task_id=$1 AND domain='retired.invalid'`, task.ID); err != nil {
				t.Fatal(err)
			}
			if version == 3 {
				// Simulate compaction before v4 and one pre-0023 source.
				if _, err := d.Exec(`DELETE FROM task_scope WHERE task_id=$1 AND domain<>'current.invalid'`, task.ID); err != nil {
					t.Fatal(err)
				}
				old, err := decodeArchiveRows(snapshot.Tables["task_scope"])
				if err != nil {
					t.Fatal(err)
				}
				for _, row := range old {
					if row["domain"] == "early.invalid" {
						delete(row, "approved_by_operator")
					}
				}
				snapshot.Tables["task_scope"], err = json.Marshal(old)
				if err != nil {
					t.Fatal(err)
				}
				snapshot.FormatVersion = version
			}
			archiveHistoryRestore(t, d, job, snapshot)
			rows, err := d.Assets().ListTaskScope(task.ID)
			if err != nil || len(rows) != 6 {
				t.Fatalf("scope count %d err=%v", len(rows), err)
			}
			for _, row := range rows {
				originalGrant := row.Domain == "approved.invalid" || row.Domain == "early.invalid"
				if row.Domain == "retired.invalid" || row.ApprovedByOperator != (version >= 4 && originalGrant) ||
					row.PendingOperatorReview != (version == 3 && originalGrant) || row.ReviewRejected {
					t.Fatalf("incorrect restore decision for %s", row.Domain)
				}
				switch row.Domain {
				case "proposed.invalid", "auto.invalid", "withdrawn.invalid":
					if !row.Expanded || row.ReviewRevision != "" {
						t.Fatal("ordinary coverage was manufactured into a review")
					}
					if removed, err := d.Assets().DeleteTaskScope(task.ID, row.ID); !removed || err != nil {
						t.Fatal("ordinary proposal cannot be removed", err)
					}
				case "approved.invalid":
					if row.Reason != originalText {
						t.Fatal("archive changed original text")
					}
					if version == 3 {
						detail, err := d.ScopeReview(t.Context(), task.ID, row.ID)
						var original map[string]any
						if err != nil || json.Unmarshal(detail.Original, &original) != nil ||
							original["approved_by_operator"] != true || original["expanded"] != false ||
							original["reason"] != originalText || string(detail.Frozen) != "[]" {
							t.Fatal("missing pre-strip approval evidence or unexpected frozen members", err)
						}
					}
				case "current.invalid":
					if row.Reason != "current withdrawal" {
						t.Fatal("archive replaced a newer withdrawal")
					}
				}
			}
			if grants, err := d.TaskEgressGrants(task.ID); err != nil || version == 3 && len(grants) != 0 {
				t.Fatal("legacy contents granted current authorization", err)
			}
			var past int
			if err := d.QueryRow(`SELECT count(*) FROM sandbox_scope_reviews
 WHERE task_id=$1 AND reason='past review' AND decision='approve'`, task.ID).Scan(&past); err != nil || past != 1 {
				t.Fatal("restore changed the prior decision", err)
			}
		})
	}
}

func TestSandboxScopeReviewRejectionSurvivesArchiveAndOwnerCascade(t *testing.T) {
	d, task, _ := archiveHistoryTask(t)
	var company, collection int64
	key := fmt.Sprintf("review-reject-%d", task.ID)
	if err := d.QueryRow(`INSERT INTO companies(name,nkey) VALUES('fixture',$1) RETURNING id`, key).Scan(&company); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM companies WHERE id=$1`, company) })
	if err := d.QueryRow(`INSERT INTO asset_collections(name,nkey) VALUES('fixture',$1) RETURNING id`, key).Scan(&collection); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM asset_collections WHERE id=$1`, collection) })
	if _, err := d.Exec(`WITH restored AS (
	 INSERT INTO task_scope(task_id,kind,company_id,collection_id,domain,source,expanded)
	 VALUES ($1,'company',$2,NULL,NULL,'manual',true),($1,'collection',NULL,$3,NULL,'manual',true),
	 ($1,'subdomain',NULL,NULL,'fixture.invalid','manual',true) RETURNING *)
	 INSERT INTO sandbox_scope_reviews(task_id,scope_id,hint,original)
	 SELECT task_id,id,'legacy_archive',to_jsonb(r)||'{"approved_by_operator":true,"expanded":false}'::jsonb
	 FROM restored r`, task.ID, company, collection); err != nil {
		t.Fatal(err)
	}
	rows, err := d.Assets().ListTaskScope(task.ID)
	if err != nil || len(rows) != 3 {
		t.Fatalf("historical scopes %d, %v", len(rows), err)
	}
	for _, row := range rows {
		rev, err := strconv.ParseInt(row.ReviewRevision, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.DecideScopeReview(t.Context(), task.ID, row.ID, rev, "reject", "fixture", ApprovalActor{Subject: "fixture"}); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Assets().DeleteTaskScope(task.ID, row.ID); !IsPendingScopeReview(err) {
			t.Fatalf("deleted rejected %s: %v", row.Kind, err)
		}
	}
	job := archiveHistoryClaim(t, d, task.ID)
	snapshot, err := d.SnapshotTaskArchive(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.CompleteTaskArchive(job, snapshot, "fixture", "fixture", 1, 1); err != nil {
		t.Fatal(err)
	}
	// Owner FK cascades remain legal on archived tasks. A current-format
	// restore must never replay the departed grants from the package.
	if _, err := d.Exec(`DELETE FROM companies WHERE id=$1`, company); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`DELETE FROM asset_collections WHERE id=$1`, collection); err != nil {
		t.Fatal(err)
	}
	archiveHistoryRestore(t, d, job, snapshot)
	if err := d.CompleteTaskArchiveRestore(job); err != nil {
		t.Fatal(err)
	}
	rows, err = d.Assets().ListTaskScope(task.ID)
	if err != nil || len(rows) != 1 || rows[0].Kind != "subdomain" || !rows[0].ReviewRejected || rows[0].ApprovedByOperator {
		t.Fatalf("restored scopes %+v, %v", rows, err)
	}
	if _, err := d.Assets().DeleteTaskScope(task.ID, rows[0].ID); !IsPendingScopeReview(err) {
		t.Fatal("restored rejection lost protection", err)
	}
	var count int
	if err := d.QueryRow(`SELECT count(*) FROM sandbox_scope_reviews WHERE task_id=$1
	 AND decision='reject' AND reason='fixture' AND reviewer IS NOT NULL AND regranted_at IS NULL`, task.ID).Scan(&count); err != nil || count != 3 {
		t.Fatalf("rejection audit changed: %d, %v", count, err)
	}
	if err := d.DeleteTask(task.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT count(*) FROM sandbox_scope_reviews WHERE task_id=$1`, task.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("task deletion retained review rows: %d, %v", count, err)
	}
}
