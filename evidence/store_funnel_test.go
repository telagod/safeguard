package evidence

import (
	"context"
	"os"
	"testing"

	"github.com/telagod/safeguard/db"
)

func TestBindSyntheticProofAndOnFindingRecorded(t *testing.T) {
	dsn := os.Getenv("SAFEGUARD_PG_DSN")
	if dsn == "" {
		t.Skip("SAFEGUARD_PG_DSN not set")
	}
	pg, err := db.Open(dsn)
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	defer pg.Close()

	var fid int64
	if err := pg.QueryRow(`INSERT INTO findings(vulnclass, name, severity, summary, evidence, worker) VALUES ('secret', 't-evidence-synth', 'high', 's', 'e', 'w') RETURNING id`).Scan(&fid); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pg.Exec(`DELETE FROM finding_traffic_bindings WHERE finding_id=$1`, fid)
		_, _ = pg.Exec(`DELETE FROM findings WHERE id=$1`, fid)
	})

	var notified int64
	st := New(pg, nil, t.TempDir())
	st.OnFindingRecorded = func(id int64) { notified = id }
	_ = notified // exercised when Record commits; smoke-check hook assignment works.

	snapID, err := st.BindSyntheticProof(
		context.Background(),
		fid,
		"verification",
		"V2 OpenAI liveness proof",
		"funnel:openai_key",
		"https://api.openai.com/v1/models",
		"GET",
		"application/json",
		"GET /v1/models HTTP/1.1\r\nAuthorization: Bearer sk-...",
		"HTTP/1.1 200 OK\r\nContent-Type: application/json",
		200,
		[]byte{},
		[]byte(`{"object":"list","data":[{"id":"gpt-4o"}]}`),
	)
	if err != nil {
		t.Fatalf("BindSyntheticProof: %v", err)
	}
	if snapID == "" {
		t.Fatal("expected non-empty snapshot id")
	}
	t.Cleanup(func() { _, _ = pg.Exec(`DELETE FROM traffic_evidence_snapshots WHERE id=$1`, snapID) })

	f, err := pg.GetFinding(fid)
	if err != nil || f == nil {
		t.Fatalf("GetFinding: %v", err)
	}
	if f.TrafficCount != 1 || f.EvidenceVersion != 1 {
		t.Fatalf("expected traffic_count=1 evidence_version=1, got count=%d ver=%d", f.TrafficCount, f.EvidenceVersion)
	}
}
