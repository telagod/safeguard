package db

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestTaskArchiveMetadataCapSpansTables(t *testing.T) {
	b := &archiveRowBudget{left: 9}
	got, n, err := b.encode(&archiveJSONTestRows{values: [][]byte{[]byte("{}"), []byte("{}")}})
	if err != nil || n != 2 || string(got) != "[{},{}]" || b.left != 2 {
		t.Fatalf("first table: %d %s %d %v", n, got, b.left, err)
	}
	if _, _, err := b.encode(&archiveJSONTestRows{}); err != nil || b.left != 0 {
		t.Fatalf("exact budget: %d %v", b.left, err)
	}
	if _, _, err := b.encode(&archiveJSONTestRows{}); !errors.Is(err, ErrArchiveManifestSize) {
		t.Fatal("accepted another table", err)
	}
	if raw, _, err := (&archiveRowBudget{left: 6}).encode(&archiveJSONTestRows{values: [][]byte{[]byte("{}"), []byte("{}")}}); !errors.Is(err, ErrArchiveManifestSize) || raw != nil {
		t.Fatal("returned partial rows", err)
	}
}

func TestTaskArchiveLimitRejectsInvalidOverrides(t *testing.T) {
	for raw, want := range map[string]int64{"": 256 << 20, "20": 20 << 20, "-1": 0, "1.5": 0, "20MB": 0, "0": 0, "18446744073709551615": 0} {
		t.Setenv("SAFEGUARD_ARCHIVE_MANIFEST_MIB", raw)
		size, err := TaskArchiveManifestLimit()
		if size != want || (err == nil) != (want > 0) {
			t.Errorf("%q limit=%d err=%v", raw, size, err)
		}
	}
}

func TestTaskArchiveRowVerificationUsesExactIDsAndOrder(t *testing.T) {
	d, err := Open(scratchDSN(t, "manifest_rows"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	tx, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	const query = `SELECT n AS id, '<t>' AS text FROM generate_series(9007199254740992::bigint,9007199254740993::bigint) n ORDER BY n`
	const a = `{"id":9007199254740992,"text":"<t>"}`
	const b = `{"id":9007199254740993, "text":"\u003ct\u003e"}`
	for _, tc := range []struct {
		raw   string
		count int64
		ok    bool
	}{
		{"[" + a + "," + b + "]", 2, true}, {"[" + a + "," + a + "]", 2, false}, {"[" + b + "," + a + "]", 2, false},
		{"[" + a + "]", 2, false}, {"[" + a + "," + b + "]", 1, false}, {"[" + a + "," + b + "," + b + "]", 2, false},
		{"[" + a + "," + b + "]true", 2, false}, {"[" + a + "," + b, 2, false}, {"null", 0, false},
	} {
		err := matchArchiveRows(tx, json.RawMessage(tc.raw), tc.count, query)
		if (tc.ok && err != nil) || (!tc.ok && !errors.Is(err, ErrTaskArchiveState)) {
			t.Errorf("%q %d expected match=%t err=%v", tc.raw, tc.count, tc.ok, err)
		}
	}
}
