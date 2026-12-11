package db

import "testing"

func TestCollectionsScopeAndFrozenEgress(t *testing.T) {
	dsn := scratchDSN(t, "collections_scope_egress")
	d, err := Open(dsn)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()

	as := d.Assets()
	subID, err := as.UpsertSubdomain(UpsertSubdomainReq{Domain: "api.fofa-example.com"})
	if err != nil {
		t.Fatalf("UpsertSubdomain: %v", err)
	}
	ipID, err := as.UpsertIP(UpsertIPReq{IP: "203.0.113.42", BoundDomains: []string{"api.fofa-example.com"}})
	if err != nil {
		t.Fatalf("UpsertIP: %v", err)
	}

	colID, err := d.UpsertCollection("FOFA Corp Net", `domain="fofa-example.com"`, "fofa")
	if err != nil {
		t.Fatalf("UpsertCollection: %v", err)
	}
	if err := d.AddCollectionMembers(colID, []int64{subID, ipID}); err != nil {
		t.Fatalf("AddCollectionMembers: %v", err)
	}

	task, err := d.CreateTaskWithOptions("Col Task", "test collection scope", TaskCreateOptions{
		CollectionIDs: []int64{colID},
	})
	if err != nil {
		t.Fatalf("CreateTaskWithOptions: %v", err)
	}
	if len(task.CollectionIDs) != 1 || task.CollectionIDs[0] != colID {
		t.Fatalf("task.CollectionIDs = %v, want [%d]", task.CollectionIDs, colID)
	}

	egress, err := d.CollectionEgressForTask(task.ID, colID)
	if err != nil {
		t.Fatalf("CollectionEgressForTask: %v", err)
	}
	if len(egress) == 0 {
		t.Fatal("expected frozen collection egress entries")
	}

	// Late member addition must NOT widen frozen task egress.
	lateID, err := as.UpsertSubdomain(UpsertSubdomainReq{Domain: "late.widened.test"})
	if err != nil {
		t.Fatalf("UpsertSubdomain late: %v", err)
	}
	if err := d.AddCollectionMembers(colID, []int64{lateID}); err != nil {
		t.Fatalf("AddCollectionMembers late: %v", err)
	}
	grants, err := d.TaskEgressGrants(task.ID)
	if err != nil {
		t.Fatalf("TaskEgressGrants: %v", err)
	}
	for _, g := range grants {
		if g.Value == "late.widened.test" {
			t.Fatal("late collection member silently widened frozen egress")
		}
	}

	scopes, err := as.ListTaskScope(task.ID)
	if err != nil {
		t.Fatalf("ListTaskScope: %v", err)
	}
	if len(scopes) != 1 || scopes[0].Kind != "collection" || scopes[0].CollectionID == nil || *scopes[0].CollectionID != colID {
		t.Fatalf("unexpected task scopes: %+v", scopes)
	}

	// Deleting scope row revokes collection egress grant.
	deleted, err := as.DeleteTaskScope(task.ID, scopes[0].ID)
	if err != nil || !deleted {
		t.Fatalf("DeleteTaskScope=%v err=%v", deleted, err)
	}
	after, err := d.CollectionEgressForTask(task.ID, colID)
	if err != nil {
		t.Fatalf("CollectionEgressForTask after delete: %v", err)
	}
	if len(after) != 0 {
		t.Fatalf("expected 0 remaining egress entries after scope delete, got %+v", after)
	}
}
