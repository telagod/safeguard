package skillsvc

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAdaptMainSkillStripsGatedToolsAndAddsBanner(t *testing.T) {
	raw := []byte("---\nname: demo\ndescription: Demo skill\ntools: [traffic_search, report_finding]\ngated-tools: [js_harvest]\n---\n\n# Demo\n\nCall report_finding.\n")
	out := string(AdaptMainSkill(raw, "demo"))
	if strings.Contains(out, "gated-tools:") || strings.Contains(out, "tools: [traffic_search") {
		t.Fatalf("frontmatter tools not stripped:\n%s", out[:200])
	}
	if !strings.Contains(out, "name: demo") || !strings.Contains(out, "运行环境说明（safeguard-next 沙箱）") {
		t.Fatalf("missing description or runtime banner:\n%s", out[:300])
	}
}

func TestLibraryInitAndDisabledFiltering(t *testing.T) {
	builtin := t.TempDir()
	libDir := filepath.Join(t.TempDir(), "skills")
	if err := os.MkdirAll(filepath.Join(builtin, "demo-a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(builtin, "demo-a", "SKILL.md"), []byte("---\nname: demo-a\ndescription: A\ntools: [x]\n---\n# A"), 0o644); err != nil {
		t.Fatal(err)
	}
	l := New(libDir, builtin)
	if err := l.Init(); err != nil {
		t.Fatal(err)
	}
	if err := l.SetEnabled("demo-a", false); err != nil {
		t.Fatal(err)
	}
	enabled, err := ListEnabledSummaries(libDir)
	if err != nil || len(enabled) != 0 {
		t.Fatalf("disabled skill must not be listed in enabled summaries: %+v err=%v", enabled, err)
	}
	// Operator custom edit must survive re-init.
	_ = l.WriteFile("demo-a", "custom.md", []byte("custom"))
	if err := l.Init(); err != nil {
		t.Fatal(err)
	}
	if got, err := l.ReadFile("demo-a", "custom.md"); err != nil || got != "custom" {
		t.Fatalf("operator file lost on re-init: %q %v", got, err)
	}
}

func TestUploadZipTraversalRejected(t *testing.T) {
	l := New(filepath.Join(t.TempDir(), "skills"), "")
	_ = l.Init()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("../evil/SKILL.md")
	_, _ = w.Write([]byte("---\nname: evil\ndescription: bad\n---\nbad"))
	w2, _ := zw.Create("good-skill/SKILL.md")
	_, _ = w2.Write([]byte("---\nname: good-skill\ndescription: good\n---\nok"))
	_ = zw.Close()
	// Leading traversal entry must not escape rootPrefix computation.
	_, err := l.UploadZip(buf.Bytes(), false)
	_ = err // either rejected or only good-skill extracted; assert no escape
	if _, serr := os.Stat(filepath.Join(filepath.Dir(l.Dir), "evil")); serr == nil {
		t.Fatal("zip slip escape succeeded!")
	}
}
