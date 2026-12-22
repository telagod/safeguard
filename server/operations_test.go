package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/telagod/safeguard/db"
)

func TestConversationOperationArchiveAndUndo(t *testing.T) {
	s, _ := newRetestServer(t)
	suffix := time.Now().UnixNano()
	c, err := s.m.pg.CreateConversation("auto", fmt.Sprintf("op-conv-%d", suffix), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.m.pg.DeleteConversation(c.ID) })

	req := operationRequest{
		Entity: "conversations",
		Action: "archive",
		Scope:  operationScope{Mode: "ids", IDs: []string{strconv.FormatInt(c.ID, 10)}},
	}
	preview, err := s.buildOperationPreview(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Matched != 1 || preview.Eligible != 1 {
		t.Fatalf("preview = %+v", preview)
	}
	op, err := s.createOperation(context.Background(), "test", req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = s.m.pg.Exec(`DELETE FROM batch_operations WHERE id=$1`, op.ID) })
	deadline := time.Now().Add(5 * time.Second)
	for {
		cur, err := s.m.pg.GetBatchOperation(op.ID)
		if err != nil {
			t.Fatal(err)
		}
		if cur != nil && cur.Status != "queued" && cur.Status != "running" {
			if cur.Status != "completed" || cur.Succeeded != 1 {
				t.Fatalf("operation = %+v", cur)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("operation did not finish: %+v", cur)
		}
		time.Sleep(20 * time.Millisecond)
	}
	got, _ := s.m.pg.GetConversation(c.ID)
	if got == nil || got.ArchivedAt == nil {
		t.Fatalf("conversation not archived: %+v", got)
	}

	undoReq := httptest.NewRequest(http.MethodPost, "/api/operations/"+strconv.FormatInt(op.ID, 10)+"/undo", nil)
	undoReq.SetPathValue("id", strconv.FormatInt(op.ID, 10))
	rec := httptest.NewRecorder()
	s.operationUndo(rec, undoReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("undo status=%d body=%s", rec.Code, rec.Body.String())
	}
	got, _ = s.m.pg.GetConversation(c.ID)
	if got == nil || got.ArchivedAt != nil {
		t.Fatalf("conversation still archived after undo: %+v", got)
	}
}

func TestFindingsNoiseHiddenByDefault(t *testing.T) {
	s, _ := newRetestServer(t)
	suffix := time.Now().UnixNano()
	name := fmt.Sprintf("noise-test-%d", suffix)
	pendingID, err := s.m.pg.AddFinding(0, 0, name+"-pending", "test", "high", "summary", "evidence", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	fpID, err := s.m.pg.AddFinding(0, 0, name+"-fp", "test", "high", "summary", "evidence", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.m.pg.DeleteFinding(pendingID)
		_, _ = s.m.pg.DeleteFinding(fpID)
	})
	if _, err := s.m.pg.SetFindingStatus(fpID, db.FindingFalsePositive); err != nil {
		t.Fatal(err)
	}

	list := func(query string) []FindingDTO {
		req := httptest.NewRequest(http.MethodGet, "/api/exploration/findings?page=1&limit=50&q="+query, nil)
		rec := httptest.NewRecorder()
		s.findings(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("findings status=%d body=%s", rec.Code, rec.Body.String())
		}
		var body struct {
			Items []FindingDTO `json:"items"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Items
	}
	seen := func(items []FindingDTO, id int64) bool {
		for _, it := range items {
			if it.FindingID == strconv.FormatInt(id, 10) {
				return true
			}
		}
		return false
	}
	normal := list(name)
	if !seen(normal, pendingID) {
		t.Fatalf("pending finding missing from default list: %+v", normal)
	}
	if seen(normal, fpID) {
		t.Fatalf("false positive finding appeared in default list")
	}
	withNoise := list(name + "&include_noise=1")
	if !seen(withNoise, pendingID) || !seen(withNoise, fpID) {
		t.Fatalf("include_noise list = %+v", withNoise)
	}
}

func TestNavigationSearchIncludesConversations(t *testing.T) {
	s, _ := newRetestServer(t)
	suffix := time.Now().UnixNano()
	title := fmt.Sprintf("navconv-%d", suffix)
	c, err := s.m.pg.CreateConversation("auto", title, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.m.pg.DeleteConversation(c.ID) })
	req := httptest.NewRequest(http.MethodGet, "/api/navigation/search?q="+title, nil)
	rec := httptest.NewRecorder()
	s.navigationSearch(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("search status=%d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Items []navigationHit `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, hit := range body.Items {
		if hit.Kind == "conversation" && hit.ID == strconv.FormatInt(c.ID, 10) {
			found = true
		}
	}
	if !found {
		t.Fatalf("conversation missing from navigation search: %+v", body.Items)
	}
}

func TestConversationBatchTrashAndRestore(t *testing.T) {
	s, _ := newRetestServer(t)
	suffix := time.Now().UnixNano()
	c, err := s.m.pg.CreateConversation("auto", fmt.Sprintf("batch-conv-%d", suffix), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.m.pg.DeleteConversation(c.ID) })

	call := func(action string) {
		body, _ := json.Marshal(map[string]any{"action": action, "ids": []int64{c.ID}})
		req := httptest.NewRequest(http.MethodPost, "/api/conversations/batch", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		s.pgConversationBatch(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", action, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"ok":true`) {
			t.Fatalf("%s body=%s", action, rec.Body.String())
		}
	}
	call("trash")
	got, _ := s.m.pg.GetConversation(c.ID)
	if got == nil || got.DeletedAt == nil {
		t.Fatalf("conversation not trashed: %+v", got)
	}
	call("restore")
	got, _ = s.m.pg.GetConversation(c.ID)
	if got == nil || got.DeletedAt != nil {
		t.Fatalf("conversation not restored: %+v", got)
	}
}
