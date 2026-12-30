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

func TestAdaptMainSkillStripsStaleBodyToolsAndSkipsNative(t *testing.T) {
	raw := []byte("---\nname: nuclei-scan\ntools: [ingest_scan_output]\n---\n\n调用 ingest_scan_output 与 `emit_lead` 和 report_finding 上报")
	out := string(AdaptMainSkill(raw, "nuclei-scan"))
	if strings.Contains(out, "ingest_scan_output") || strings.Contains(out, "emit_lead") {
		t.Fatalf("stale tool names leaked into adapted skill:\n%s", out)
	}
	if !strings.Contains(out, "CLAIM") {
		t.Fatalf("expected CLAIM guidance in body/banner")
	}
	native := []byte("---\nx-native-next: true\nname: nuclei-scan\n---\n# native")
	if got := string(AdaptMainSkill(native, "nuclei-scan")); got != string(native) {
		t.Fatalf("native next skill must not be modified by AdaptMainSkill")
	}
}

func TestLibraryUpgradesBuiltinWhenManifestMissingInImage(t *testing.T) {
	builtin := t.TempDir()
	libDir := filepath.Join(t.TempDir(), "skills")
	os.MkdirAll(filepath.Join(builtin, "skill-x"), 0o755)
	v1 := []byte("---\nname: skill-x\ndescription: A\ntools: [ingest_scan_output]\n---\n# v1 ingest_scan_output\n")
	os.WriteFile(filepath.Join(builtin, "skill-x", "SKILL.md"), v1, 0o644)
	l := New(libDir, builtin)
	if err := l.Init(); err != nil {
		t.Fatal(err)
	}
	// Second Init without manifest file in builtin: v2 must still upgrade untouched local skill.
	v2 := []byte("---\nname: skill-x\ndescription: A\n---\n# v2 upgraded body\n")
	os.WriteFile(filepath.Join(builtin, "skill-x", "SKILL.md"), v2, 0o644)
	// Simulate legacy manifestless state
	os.WriteFile(filepath.Join(libDir, ".builtin-manifest.json"), []byte("{}"), 0o644)
	l2 := New(libDir, builtin)
	if err := l2.Init(); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(libDir, "skill-x", "SKILL.md"))
	if !strings.Contains(string(got), "v2 upgraded body") {
		t.Fatalf("builtin update not propagated without image manifest:\n%s", got)
	}
}

func TestRefreshBannerAddsPlaintextPolicyOverride(t *testing.T) {
	oldDoc := []byte("---\nname: ai-key-valuation\ndescription: old\n---\n\n> **运行环境说明（safeguard-next 沙箱）**：本指南源自 main 平台的 ai-key-valuation Skill，已适配。\n\n# AI/LLM 凭据验活\n严格 $5 门槛\n")
	out := string(RefreshBanner(oldDoc))
	if !strings.Contains(out, "凭据资格与明文政策覆盖") || !strings.Contains(out, "# AI/LLM 凭据验活") || strings.Count(out, "运行环境说明") != 1 {
		t.Fatalf("RefreshBanner override failed:\n%s", out)
	}
}
