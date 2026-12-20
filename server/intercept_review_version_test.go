package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/intercept"
)

func TestInterceptReviewedDecisionHTTP(t *testing.T) {
	dsn, _, err := db.DSN()
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	d, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	s := &Server{m: &Manager{pg: d, interceptor: intercept.New(d)}}
	pending := func(deadline time.Time) *db.InterceptPending {
		t.Helper()
		enabled := true
		id, err := d.CreateInterceptPending(0, 0, "review-test", "fixture", "example", []byte(`{"item":"sample"}`), "request",
			&db.InterceptAudit{InitialAction: "ask", ExecutionStatus: "not_started", TimeoutEnabled: &enabled, ExpiresAt: &deadline, TimeoutAction: "deny", UserMessage: "private fixture"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM intercept_pending WHERE id=$1`, id) })
		p, err := d.GetInterceptPending(id)
		if err != nil || p == nil || p.ReviewRevision == "" {
			t.Fatal("missing row version", err)
		}
		return p
	}
	claims := &sessionClaims{}
	claims.ID = "synthetic-session-a"
	claims.Subject = safeguardUsername
	post := func(p *db.InterceptPending, handler http.HandlerFunc, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req = req.WithContext(context.WithValue(req.Context(), sessionClaimsKey{}, claims))
		req.Header.Set("X-Approver-Session", "ignored client value")
		req.SetPathValue("id", fmt.Sprint(p.ID))
		req.Header.Set("If-Match", fmt.Sprintf("%q", p.ReviewRevision))
		rr := httptest.NewRecorder()
		handler(rr, req)
		return rr
	}
	old := pending(time.Now().UTC().Add(-time.Minute))
	current := pending(time.Now().UTC().Add(time.Minute))
	changed := pending(time.Now().UTC().Add(time.Minute))
	if _, err = d.Exec(`UPDATE intercept_pending SET reason='changed' WHERE id=$1`, changed.ID); err != nil {
		t.Fatal(err)
	}
	for _, p := range []*db.InterceptPending{old, changed} {
		body := fmt.Sprintf(`{"decision":"allowed","review_revision":%q}`, p.ReviewRevision)
		if got := post(p, s.interceptDecide, body).Code; got != http.StatusConflict {
			t.Fatalf("single status %d", got)
		}
		if got := post(p, s.interceptAlwaysAllow, "").Code; got != http.StatusConflict {
			t.Fatalf("rule status %d", got)
		}
		if _, err := d.CreateReviewedAllowRule(p.ID, p.ReviewRevision, "fixture", `["example"]`, 0); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal("rule created for expired or changed request", err)
		}
		if ok, err := d.ResolveReviewedIntercept(p.ID, "allowed", "allow", "fixture", "human", "", "", p.ReviewRevision); err != nil || ok {
			t.Fatal("late direct resolution", err)
		}
	}
	batch := fmt.Sprintf(`{"decision":"denied","ids":[%d,%d],"review_revisions":{"%d":%q,"%d":%q}}`, changed.ID, current.ID, changed.ID, changed.ReviewRevision, current.ID, current.ReviewRevision)
	res := post(current, s.interceptBatchDecide, batch)
	var reply struct {
		Results []batchDecideResult `json:"results"`
	}
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &reply) != nil || len(reply.Results) != 2 || reply.Results[0].OK || !reply.Results[1].OK {
		t.Fatalf("mixed batch status %d", res.Code)
	}
	if got := post(changed, s.interceptBatchDecide, fmt.Sprintf(`{"decision":"denied","ids":[%d],"review_revisions":{}}`, changed.ID)).Code; got != 400 {
		t.Fatalf("incomplete review map status %d", got)
	}
	stored, err := d.GetInterceptPending(current.ID)
	if err != nil || stored.Status != "denied" || stored.EffectiveAction != "deny" || stored.ExecutionStatus != "not_executed" {
		t.Fatal("missing effective action", err)
	}
	actorTag := func(id int64) string {
		t.Helper()
		item, err := d.GetInterceptDetail(id)
		if err != nil || item == nil || item.Audit == nil || item.Audit.Approver != safeguardUsername {
			t.Fatal("missing authenticated actor", err)
		}
		tag := item.Audit.ApproverSession
		raw, err := json.Marshal(item.Audit)
		if err != nil || len(tag) != 24 || strings.Contains(string(raw), "synthetic-session") || strings.Contains(string(raw), "ignored client") {
			t.Fatal("missing or unsafe session tag")
		}
		return tag
	}
	first := actorTag(current.ID)
	for j := 0; j < 2; j++ {
		p := pending(time.Now().UTC().Add(time.Minute))
		if j == 1 {
			claims.ID = "synthetic-session-b"
		}
		body := fmt.Sprintf(`{"decision":"denied","review_revision":%q}`, p.ReviewRevision)
		if got := post(p, s.interceptDecide, body).Code; got != 200 {
			t.Fatalf("decision status %d", got)
		}
		if (actorTag(p.ID) == first) != (j == 0) {
			t.Fatal("wrong session attribution")
		}
	}
	list, err := d.ListTaskIntercepts("review-test")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(list)
	if err != nil || !strings.Contains(string(raw), `"expires_at"`) || !strings.Contains(string(raw), `"effective_action":"deny"`) ||
		strings.Contains(string(raw), "private fixture") || strings.Contains(string(raw), `"audit"`) {
		t.Fatal("invalid summary projection", err)
	}
}
