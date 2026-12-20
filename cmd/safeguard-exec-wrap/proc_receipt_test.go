//go:build unix

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIncompleteProcessEvidenceCannotConfirmStop(t *testing.T) {
	root := t.TempDir()
	check := func(want int) {
		t.Helper()
		list, err := findProcessesByUID(root, 12345, 16)
		if (want < 0) != (err != nil) || (want >= 0 && len(list) != want) {
			t.Fatalf("want %d, got %v %v", want, list, err)
		}
	}
	write := func(path, data string) {
		t.Helper()
		p := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check(-1)
	write("self/status", "self")
	check(0)
	write("17/stat", "incomplete")
	check(-1)
	write("17/stat", "17 (fixture) S 1")
	write("17/status", "missing")
	check(-1)
	write("17/status", "Uid:\t12345\t12345\t12345\t12345\n")
	check(1)
	write("17/stat", "17 (fixture) Z 1")
	check(0)
}
