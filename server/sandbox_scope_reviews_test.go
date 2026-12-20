package server

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/telagod/safeguard/db"
)

// Simulate the paired rows produced by a legacy restore. Merely inserting
// an unapproved expansion must never manufacture a historical grant.
func seedScopeReview(t *testing.T, pg *db.DB, task, scope int64) {
	t.Helper()
	if _, err := pg.Exec(`INSERT INTO sandbox_scope_reviews(task_id,scope_id,hint,original)
 SELECT task_id,id,'legacy_archive',to_jsonb(s)||'{"approved_by_operator":true,"expanded":false}'::jsonb
 FROM task_scope s WHERE task_id=$1 AND id=$2`, task, scope); err != nil {
		t.Fatal(err)
	}
}

func TestSandboxScopeReviewHTTPRequiresExactVersion(t *testing.T) {
	g := newGateServer(t)
	session, err := g.s.issueSession(httptest.NewRequest("POST", "/api/auth/login", nil), g.s.pwdVersion.Load())
	if err != nil {
		t.Fatal(err)
	}
	g.token = session
	task := g.newTask(t, db.TaskCreateOptions{})
	tid := taskRef(t, task).TaskID
	pg := g.m.pg
	var scope int64
	if err := pg.QueryRow(`INSERT INTO task_scope(task_id,kind,domain,source,expanded)
	VALUES ($1,'subdomain','fixture.invalid','manual',true) RETURNING id`, tid).Scan(&scope); err != nil {
		t.Fatal(err)
	}
	seedScopeReview(t, pg, tid, scope)
	base := "/api/tasks/" + task.ID + "/scope"
	path := fmt.Sprintf("%s/%d/review", base, scope)
	code, detail := g.do(t, http.MethodGet, path, "")
	revision, ok := detail["review_revision"].(string)
	if code != 200 || !ok || revision == "" || detail["original"] == nil {
		t.Fatalf("detail=%v %d", detail, code)
	}
	if code, _ := g.do(t, http.MethodPost, base, `{"kind":"subdomain","value":"fixture.invalid"}`); code != 409 {
		t.Errorf("duplicate=%d", code)
	}
	if code, _ := g.do(t, http.MethodDelete, fmt.Sprintf("%s/%d", base, scope), ""); code != 409 {
		t.Errorf("delete=%d", code)
	}
	post := func(header, body string) int {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+g.token)
		if header != "" {
			req.Header.Set("If-Match", header)
		}
		rec := httptest.NewRecorder()
		g.s.Handler().ServeHTTP(rec, req)
		return rec.Code
	}
	const body = `{"decision":"approve","reason":"synthetic reviewer record"}`
	for _, tc := range []struct {
		header, body string
		code         int
	}{
		{"", body, 428}, {revision, body, 412}, {`"0"`, body, 412},
		{strconv.Quote(revision), `{"decision":"approve"}`, 400},
		{strconv.Quote(revision), body, 200}, {strconv.Quote(revision), body, 412},
	} {
		if code := post(tc.header, tc.body); code != tc.code {
			t.Fatalf("review %q status %d want %d", tc.header, code, tc.code)
		}
	}
	var audited bool
	if err := pg.QueryRow(`SELECT decided_at IS NOT NULL AND reviewer ? 'approver' AND reviewer ? 'approver_session'
	FROM sandbox_scope_reviews WHERE task_id=$1 AND scope_id=$2`, tid, scope).Scan(&audited); err != nil || !audited {
		t.Fatalf("audit %v %v", audited, err)
	}
}

func TestSandboxLeaseRejectsPausedArchiveAndMissingOwner(t *testing.T) {
	g := newGateServer(t)
	task := g.newTask(t, db.TaskCreateOptions{})
	tid := taskRef(t, task).TaskID
	pg := g.m.pg
	if err := pg.SetPaused(tid, true); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.SandboxDispatchRevision(t.Context(), tid, task.ID); !errors.Is(err, db.ErrSandboxRevocationPending) {
		t.Fatalf("paused archive source granted a revision: %v", err)
	}
	if err := pg.CheckSandboxLease(t.Context(), "synthetic-unregistered", 1); !errors.Is(err, db.ErrSandboxRevocationPending) {
		t.Fatalf("unregistered worker can renew: %v", err)
	}
}

func TestSandboxLeaseCheckNeverReactivatesGrant(t *testing.T) {
	g := newGateServer(t)
	task := g.newTask(t, db.TaskCreateOptions{})
	tid := taskRef(t, task).TaskID
	pg := g.m.pg
	id := task.ID
	ctx := t.Context()
	check := func(revision int64, want bool) {
		t.Helper()
		err := pg.CheckSandboxLease(ctx, id, revision)
		if want && err != nil || !want && !errors.Is(err, db.ErrSandboxRevocationPending) {
			t.Fatalf("valid=%t err=%v", want, err)
		}
	}
	check(1, false)
	rev, err := pg.SandboxDispatchRevision(ctx, tid, id)
	if err != nil {
		t.Fatal(err)
	}
	check(rev, true)
	check(rev+1, false)
	if _, err := pg.BeginSandboxStop(ctx, tid, false); err != nil {
		t.Fatal(err)
	}
	check(rev, false)
	entries, err := pg.PendingSandboxRevocations(ctx, tid)
	if err != nil || len(entries) != 1 {
		t.Fatalf("pending %+v %v", entries, err)
	}
	check(entries[0].Revision, false)
	if err := pg.ConfirmSandboxRevocation(ctx, entries[0]); err != nil {
		t.Fatal(err)
	}
	check(entries[0].Revision, false)
	next, err := pg.SandboxDispatchRevision(ctx, tid, id)
	if err != nil {
		t.Fatal(err)
	}
	check(rev, false)
	check(next, true)
	if _, err := pg.BeginSandboxStop(ctx, tid, true); err != nil {
		t.Fatal(err)
	}
	check(next, false)
}

func TestSandboxScopeReviewRejectedRowRequiresExplicitNewGrant(t *testing.T) {
	g := newGateServer(t)
	task := g.newTask(t, db.TaskCreateOptions{})
	tid := taskRef(t, task).TaskID
	pg := g.m.pg
	var scope int64
	if err := pg.QueryRow(`INSERT INTO task_scope(task_id,kind,net,source,expanded) VALUES($1,'ip','192.0.2.9/32','manual',true) RETURNING id`, tid).Scan(&scope); err != nil {
		t.Fatal(err)
	}
	seedScopeReview(t, pg, tid, scope)
	detail, err := pg.ScopeReview(t.Context(), tid, scope)
	if err != nil {
		t.Fatal(err)
	}
	rev, _ := strconv.ParseInt(detail.Revision, 10, 64)
	if err := pg.DecideScopeReview(t.Context(), tid, scope, rev, "reject", "fixture", db.ApprovalActor{Subject: "fixture"}); err != nil {
		t.Fatal(err)
	}
	rows, err := pg.Assets().ListTaskScopeWithSources(tid)
	if err != nil || len(rows) != 1 || !rows[0].ReviewRejected || rows[0].PendingOperatorReview || rows[0].ReviewRevision != detail.Revision {
		t.Fatalf("rejected state %+v %v", rows, err)
	}
	base := "/api/tasks/" + task.ID + "/scope"
	rowPath := fmt.Sprintf("%s/%d", base, scope)
	if status, _ := g.do(t, http.MethodDelete, rowPath, ""); status != http.StatusConflict {
		t.Fatalf("ordinary delete detached rejected scope: %d", status)
	}
	for _, kind := range []string{"ip", "cidr"} {
		if status, _ := g.do(t, "POST", base, fmt.Sprintf(`{"kind":%q,"value":"192.0.2.9/32"}`, kind)); status != 409 {
			t.Fatalf("ordinary activation %s: %d", kind, status)
		}
	}
	post := func(header, value string) int {
		req := httptest.NewRequest(http.MethodPost, base, strings.NewReader(fmt.Sprintf(`{"kind":"ip","value":%q,"reason":"replacement","grant_after_rejection":true}`, value)))
		req.Header.Set("Authorization", "Bearer "+g.token)
		if header != "" {
			req.Header.Set("If-Match", header)
		}
		rec := httptest.NewRecorder()
		g.s.Handler().ServeHTTP(rec, req)
		return rec.Code
	}
	header := strconv.Quote(detail.Revision)
	for _, tc := range []struct {
		header, value string
		status        int
	}{
		{"", "192.0.2.9/32", 428}, {header, "192.0.2.10/32", 412}, {header, "192.0.2.9/32", 200}, {header, "192.0.2.9/32", 412},
	} {
		if code := post(tc.header, tc.value); code != tc.status {
			t.Fatalf("grant status=%d want=%d", code, tc.status)
		}
	}
	rows, err = pg.Assets().ListTaskScope(tid)
	if err != nil || len(rows) != 1 || !rows[0].ApprovedByOperator || rows[0].ReviewRejected || rows[0].PendingOperatorReview {
		t.Fatalf("new grant %+v %v", rows, err)
	}
	var audited bool
	if err := pg.QueryRow(`SELECT decision='reject' AND reason='fixture' AND regranted_at IS NOT NULL AND regrant_reason='replacement'
	 FROM sandbox_scope_reviews WHERE task_id=$1 AND scope_id=$2`, tid, scope).Scan(&audited); err != nil || !audited {
		t.Fatalf("lost rejection %v %v", audited, err)
	}
	if status, _ := g.do(t, http.MethodDelete, rowPath, ""); status != http.StatusOK {
		t.Fatalf("revoking an explicitly regranted scope failed: %d", status)
	}
}
