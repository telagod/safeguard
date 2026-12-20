package traffic

import (
	"database/sql"
	"fmt"
	"testing"
)

func TestCoverageCitationsReadOnlyAndTaskScoped(t *testing.T) {
	index, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	if _, err = index.Exec(`CREATE TABLE exchanges(id TEXT PRIMARY KEY,task_id TEXT);
 INSERT INTO exchanges VALUES('a','2'),('b',''),('c','3'),('d','0'),('e',NULL)`); err != nil {
		t.Fatal(err)
	}
	tr := &Traffic{db: index}
	ids := []string{"a", "b", "c", "d", "e"}
	for i := range 1001 {
		ids = append(ids, fmt.Sprintf("missing%d", i))
	}
	found, err := tr.CoverageCitations(t.Context(), 2, ids)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 4 || !found["a"] || found["b"] || found["d"] || found["e"] {
		t.Fatalf("incorrect ownership: %+v", found)
	}
	if _, ok := found["c"]; ok {
		t.Fatal("foreign reference disclosed")
	}
	if _, err = tr.CoverageCitations(t.Context(), 0, ids); err == nil {
		t.Fatal("accepted unattributable task")
	}
	if _, err = index.Exec(`DROP TABLE exchanges`); err != nil {
		t.Fatal(err)
	}
	if found, err = tr.CoverageCitations(t.Context(), 2, ids); err == nil || found != nil {
		t.Fatal("failed lookup returned evidence")
	}
}
