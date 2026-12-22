package db

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestConversationInboxLifecycleSearchAndFork(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { d.Close() })

	suffix := time.Now().UnixNano()
	titleA := fmt.Sprintf("inboxa-%d", suffix)
	titleB := fmt.Sprintf("inboxb-%d", suffix)
	c1, err := d.CreateConversation("auto", titleA, nil)
	if err != nil {
		t.Fatal(err)
	}
	c2, err := d.CreateConversation("auto", titleB, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.PurgeConversations([]int64{c1.ID, c2.ID})
		_ = d.DeleteConversation(c1.ID)
		_ = d.DeleteConversation(c2.ID)
	})

	if _, err := d.AppendConvActivity(c1.ID, Activity{Kind: "user", Summary: "check example.com", Detail: "check example.com"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.AppendConvActivity(c1.ID, Activity{Kind: "result", Summary: "found admin panel", Detail: "found admin panel at /admin", InputTokens: intp(100), OutputTokens: intp(50)}); err != nil {
		t.Fatal(err)
	}
	got, err := d.GetConversation(c1.ID)
	if err != nil || got == nil {
		t.Fatalf("get conversation: %v %v", got, err)
	}
	if got.TurnCount != 1 || got.TotalInputTokens != 100 || got.TotalOutputTokens != 50 || got.LastActivityID == 0 {
		t.Fatalf("stats not updated: %+v", got)
	}
	if got.LastMessagePreview != "found admin panel" {
		t.Fatalf("preview = %q", got.LastMessagePreview)
	}

	hits, err := d.SearchConversations("admin panel", "", nil, nil, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	foundHit := false
	for _, h := range hits {
		if h.ConversationID == c1.ID {
			foundHit = true
			if !strings.Contains(h.Snippet, "admin panel") {
				t.Fatalf("snippet = %q", h.Snippet)
			}
		}
	}
	if !foundHit {
		t.Fatalf("conversation search did not find %d", c1.ID)
	}

	page, err := d.ListConversationsPage(ConversationFilter{View: "active", Query: titleA, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != c1.ID {
		t.Fatalf("active page = %+v", page)
	}

	if _, err := d.ArchiveConversations([]int64{c1.ID}, true); err != nil {
		t.Fatal(err)
	}
	archived, err := d.ListConversationsPage(ConversationFilter{View: "archived", Query: titleA, Limit: 10})
	if err != nil || archived.Total != 1 {
		t.Fatalf("archived page = %+v err=%v", archived, err)
	}
	if _, err := d.ArchiveConversations([]int64{c1.ID}, false); err != nil {
		t.Fatal(err)
	}

	if _, err := d.SoftDeleteConversations([]int64{c1.ID}, "test", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	trash, err := d.ListConversationsPage(ConversationFilter{View: "trash", Query: titleA, Limit: 10})
	if err != nil || trash.Total != 1 {
		t.Fatalf("trash page = %+v err=%v", trash, err)
	}
	if _, err := d.RestoreConversations([]int64{c1.ID}); err != nil {
		t.Fatal(err)
	}
	restored, _ := d.GetConversation(c1.ID)
	if restored == nil || restored.DeletedAt != nil {
		t.Fatalf("restore failed: %+v", restored)
	}

	branch, err := d.ForkConversation(c1.ID, got.LastActivityID, "", "", "test-branch", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteConversation(branch.ID) })
	if branch.ParentConversationID == nil || *branch.ParentConversationID != c1.ID || branch.BranchLabel != "test-branch" {
		t.Fatalf("branch = %+v", branch)
	}
	acts, _, err := d.ConvActivityList(branch.ID, 0, 100)
	if err != nil || len(acts) != 2 {
		t.Fatalf("branch activities = %d err=%v", len(acts), err)
	}
	branches, err := d.ListConversationBranches(c1.ID)
	if err != nil || len(branches) < 2 {
		t.Fatalf("branches = %d err=%v", len(branches), err)
	}

	if _, err := d.SoftDeleteConversations([]int64{c1.ID}, "test", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if purged, err := d.PurgeConversations([]int64{c1.ID}); err != nil || len(purged) != 1 {
		t.Fatalf("purge = %v err=%v", purged, err)
	}
	if gone, _ := d.GetConversation(c1.ID); gone != nil {
		t.Fatalf("purged conversation still exists: %+v", gone)
	}
	_ = c2
}

func TestConversationResumeRecapAndTriage(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { d.Close() })

	suffix := time.Now().UnixNano()
	c, err := d.CreateConversation("auto", fmt.Sprintf("resume-%d", suffix), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteConversation(c.ID) })
	if _, err := d.AppendConvActivity(c.ID, Activity{Kind: "user", Summary: "continue investigating", Detail: "continue investigating"}); err != nil {
		t.Fatal(err)
	}
	candidates, err := d.ConversationResumeCandidates(100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range candidates {
		if item.ID == c.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("resume queue missing conversation %d", c.ID)
	}

	recap := &ConversationRecap{ConversationID: c.ID, ActivityCursor: 1, Summary: "summary", NextStep: "next", SuggestedPrompt: "continue", Model: "test"}
	if err := d.UpsertConversationRecap(recap); err != nil {
		t.Fatal(err)
	}
	gotRecap, err := d.GetConversationRecap(c.ID)
	if err != nil || gotRecap == nil || gotRecap.Summary != "summary" {
		t.Fatalf("recap = %+v err=%v", gotRecap, err)
	}

	run, err := d.CreateConversationTriageRun("test-model", nil, []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM conversation_triage_runs WHERE id=$1`, run.ID) })
	if err := d.AddConversationTriageItems(run.ID, []ConversationTriageItem{
		{ConversationID: c.ID, Action: "archive", Payload: []byte(`{}`), Reason: "stale", Confidence: "high"},
	}); err != nil {
		t.Fatal(err)
	}
	items, err := d.ListConversationTriageItems(run.ID)
	if err != nil || len(items) != 1 || items[0].Action != "archive" {
		t.Fatalf("triage items = %+v err=%v", items, err)
	}
}
