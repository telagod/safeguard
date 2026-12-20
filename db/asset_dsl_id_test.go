package db

import "testing"

func TestAssetDSLID(t *testing.T) {
	node, err := ParseDSL("asset_id=123")
	if err != nil {
		t.Fatal(err)
	}
	where, args, err := buildDSLWhereBase(node, 1)
	if err != nil || where != "id = $2" || len(args) != 1 || args[0] != 123 {
		t.Fatalf("unexpected exact match: %q %v %v", where, args, err)
	}
	if err := ValidateDSL("asset_id=invalid"); err == nil {
		t.Fatal("asset ID must be numeric")
	}
}
