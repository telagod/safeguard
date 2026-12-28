package workspace

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestPrepareTaskRunAndSkillsPermissions(t *testing.T) {
	base := t.TempDir() // owned by current euid; PrepareTaskRun chowns children to uid 0
	ws := filepath.Join(base, "tasks")
	au := filepath.Join(base, "audit")
	skillsSrc := t.TempDir()
	_ = os.MkdirAll(filepath.Join(skillsSrc, "api-security"), 0o755)
	_ = os.WriteFile(filepath.Join(skillsSrc, "api-security", "SKILL.md"), []byte("# API skill"), 0o644)

	// Only chown to uid 0 works when running tests as root (CI/prod). Skip permission assertions when non-root.
	if os.Geteuid() != 0 {
		t.Skip("requires root for uid=0 chown")
	}
	if err := PrepareTaskRun(ws, au, "run_abc-1", "i7"); err != nil {
		t.Fatalf("PrepareTaskRun failed: %v", err)
	}
	leaf := filepath.Join(ws, "run_abc-1", "i7")
	fi, _ := os.Stat(leaf)
	st := fi.Sys().(*syscall.Stat_t)
	if st.Uid != 0 || st.Gid != 10001 || fi.Mode()&(os.ModeSetgid|0o777) != (os.ModeSetgid|0o770) {
		t.Fatalf("leaf mode/owner wrong: uid=%d gid=%d mode=%v", st.Uid, st.Gid, fi.Mode())
	}

	n, err := EnsureSkills(leaf, skillsSrc)
	if err != nil || n != 1 {
		t.Fatalf("EnsureSkills failed: n=%d err=%v", n, err)
	}
	if err := PrepareTaskRun(ws, au, "bad task id!", "i7"); err == nil {
		t.Fatal("expected invalid taskID to be rejected")
	}
	if err := PrepareTaskRun(ws, au, "run2", "fork-1"); err == nil {
		t.Fatal("expected invalid leaf fork-1 to be rejected")
	}
}

func TestValidRunLeaf(t *testing.T) {
	if !ValidRunLeaf("main") || !ValidRunLeaf("i1") || !ValidRunLeaf("i999") {
		t.Fatal("valid leaves rejected")
	}
	for _, bad := range []string{"", "i0", "i-1", "fork", "i01", "main/x", "../i2"} {
		if ValidRunLeaf(bad) {
			t.Errorf("bad leaf accepted: %q", bad)
		}
	}
}
