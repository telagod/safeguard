package db

import (
	"fmt"
	"testing"
	"time"
)

func TestTaskMemoryScopeSearchAndUpsert(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	defer d.Close()

	stamp := time.Now().UnixNano()
	coA, _, _, _, _, err := d.Companies().CreateCompanyWithScope(fmt.Sprintf("mem-a-%d", stamp), "", []ScopeInput{{Kind: "domain", Value: fmt.Sprintf("a-%d.example.test", stamp)}}, "test", true)
	if err != nil {
		t.Fatal(err)
	}
	coB, _, _, _, _, err := d.Companies().CreateCompanyWithScope(fmt.Sprintf("mem-b-%d", stamp), "", []ScopeInput{{Kind: "domain", Value: fmt.Sprintf("b-%d.example.test", stamp)}}, "test", true)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = d.Exec(`DELETE FROM task_memories WHERE company_id IN ($1,$2) OR title LIKE $3`, coA, coB, "memtest-%")
		_, _ = d.Exec(`DELETE FROM companies WHERE id IN ($1,$2)`, coA, coB)
	}()
	tk, err := d.CreateTaskWithOptions("memory test", "test memory", TaskCreateOptions{CompanyIDs: []int64{coA}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.DeleteTask(tk.ID) }()

	generic, err := d.UpsertTaskMemory(TaskMemoryInput{
		Title: "memtest-generic", Content: "generic technique for SSRF metadata",
		Category: "technique", Confidence: "observed",
	})
	if err != nil {
		t.Fatal(err)
	}
	if generic.CompanyID != nil {
		t.Fatalf("generic company_id = %v", generic.CompanyID)
	}
	scoped, err := d.UpsertTaskMemory(TaskMemoryInput{
		CompanyID: &coA, Title: "memtest-scoped", Content: "company A target note about GraphQL",
		Category: "target", Confidence: "inferred", SourceTaskID: &tk.ID,
		EvidenceRefs: []string{"fact:1", "traffic:1700000000-0001"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if scoped.CompanyID == nil || *scoped.CompanyID != coA || len(scoped.EvidenceRefs) != 2 {
		t.Fatalf("scoped memory = %+v", scoped)
	}
	if _, err := d.UpsertTaskMemory(TaskMemoryInput{
		CompanyID: &coB, Title: "memtest-other", Content: "company B secret note",
	}); err != nil {
		t.Fatal(err)
	}

	// Company A sees generic + A, never B.
	got, err := d.SearchTaskMemories([]int64{coA}, "metadata", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Title != "memtest-generic" {
		t.Fatalf("search metadata for A = %+v", got)
	}
	got, err = d.SearchTaskMemories([]int64{coA}, "GraphQL", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Title != "memtest-scoped" {
		t.Fatalf("search GraphQL for A = %+v", got)
	}
	got, err = d.SearchTaskMemories([]int64{coB}, "GraphQL", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("company B saw company A memory: %+v", got)
	}
	// No company scope sees generic only.
	got, err = d.SearchTaskMemories(nil, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range got {
		if m.Title == "memtest-scoped" || m.Title == "memtest-other" {
			t.Fatalf("global search leaked scoped memory: %+v", m)
		}
	}

	// Upsert same (company, title) updates content and keeps one row.
	updated, err := d.UpsertTaskMemory(TaskMemoryInput{
		CompanyID: &coA, Title: "memtest-scoped", Content: "updated GraphQL note",
		Category: "target", Confidence: "observed",
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.ID != scoped.ID || updated.Content != "updated GraphQL note" {
		t.Fatalf("upsert did not update: %+v", updated)
	}
	var count int
	if err := d.QueryRow(`SELECT count(*) FROM task_memories WHERE company_id=$1 AND title='memtest-scoped'`, coA).Scan(&count); err != nil || count != 1 {
		t.Fatalf("row count = %d err=%v", count, err)
	}
	if err := d.RetireTaskMemory(updated.ID); err != nil {
		t.Fatal(err)
	}
	got, err = d.SearchTaskMemories([]int64{coA}, "GraphQL", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("retired memory still returned: %+v", got)
	}
}
