package db

import (
	"strings"
	"testing"
)

func TestRestoreMaskedSecretsOnceRewritesLegacyAbbreviations(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { d.Close() })

	flag := restoreMaskedSecretsFlag
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM settings WHERE key=$1`, flag) })
	_, _ = d.Exec(`DELETE FROM settings WHERE key=$1`, flag)

	tk, err := d.CreateTaskWithOptions("secrets restore test", "restore masked secrets", TaskCreateOptions{
		EngagementMode: ModeHunt,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM capability_handles WHERE task_id=$1`, tk.ID)
		_, _ = d.DeleteFindingsByTask(tk.ID)
		_ = d.DeleteTask(tk.ID)
	})

	openaiKey := "sk-proj-TestRestoreOpenAIKey1234567890"
	azureKey := "0123456a7819abcdef0123456789cdef"
	fid, err := d.AddFinding(tk.ID, 0, "secret_leak", "Masked key", "high",
		"OpenAI key sk-proj-…7890 and Azure key 0123456a…cdef", "evidence: "+openaiKey+" and "+azureKey, "w-test", nil)
	if err != nil {
		t.Fatal(err)
	}
	h, err := d.UpsertCapabilityHandle(CapabilityHandleInput{
		TaskID:          &tk.ID,
		SourceFindingID: &fid,
		Kind:            "api_key",
		Label:           "OpenAI key sk-proj-…7890",
		SecretPlain:     openaiKey,
		Capabilities:    map[string]any{"verify_cmd": `curl -H "Authorization: Bearer <sk-proj-…7890>"`},
	})
	if err != nil {
		t.Fatal(err)
	}

	updated, err := d.RestoreMaskedSecretsOnce()
	if err != nil {
		t.Fatalf("RestoreMaskedSecretsOnce: %v", err)
	}
	if updated == 0 {
		t.Fatal("expected restored rows")
	}

	f, err := d.GetFinding(fid)
	if err != nil || f == nil {
		t.Fatalf("GetFinding: %v", err)
	}
	if !strings.Contains(f.Summary, openaiKey) || !strings.Contains(f.Summary, azureKey) || strings.Contains(f.Summary, "…") {
		t.Errorf("finding summary not restored: %q", f.Summary)
	}
	if !strings.Contains(f.Evidence, openaiKey) || !strings.Contains(f.Evidence, azureKey) {
		t.Errorf("finding evidence lost plaintext: %q", f.Evidence)
	}
	got, err := d.ListCapabilityHandles(tk.ID, false)
	if err != nil || len(got) == 0 {
		t.Fatalf("ListCapabilityHandles: %v", err)
	}
	if got[0].ID != h.ID || strings.Contains(got[0].Label, "…") || !strings.Contains(got[0].Label, openaiKey) {
		t.Errorf("handle label not restored: %q", got[0].Label)
	}
	if cmd, _ := got[0].Capabilities["verify_cmd"].(string); !strings.Contains(cmd, openaiKey) || strings.Contains(cmd, "…") {
		t.Errorf("handle capabilities not restored: %q", cmd)
	}

	if again, err := d.RestoreMaskedSecretsOnce(); err != nil || again != 0 {
		t.Errorf("second run = (%d, %v), want (0, nil)", again, err)
	}
	if v, _, _ := d.GetSetting(flag); v != "true" {
		t.Errorf("flag = %q, want true", v)
	}
}

func TestRestoreMaskedSecretsOnceRecoversFullKeyFromActivity(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { d.Close() })

	flag := restoreMaskedSecretsFlag
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM settings WHERE key=$1`, flag) })
	_, _ = d.Exec(`DELETE FROM settings WHERE key=$1`, flag)

	tk, err := d.CreateTaskWithOptions("secrets restore logs", "restore logs", TaskCreateOptions{EngagementMode: ModeHunt})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.DeleteFindingsByTask(tk.ID)
		_ = d.DeleteTask(tk.ID)
	})
	fullKey := "sk-proj-TestRestoreFromLogsKey1234567890"
	fid, err := d.AddFinding(tk.ID, 0, "secret_leak", "From logs", "high",
		"key sk-proj-TestRest…7890", "no full key here", "w-test", nil)
	if err != nil {
		t.Fatal(err)
	}
	var logID int64
	if err := d.QueryRow(`INSERT INTO server_logs(level, tag, text) VALUES ('info', 'test', $1) RETURNING id`, "[tool] output = "+fullKey).Scan(&logID); err != nil {
		t.Fatalf("insert server_log: %v", err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM server_logs WHERE id=$1`, logID) })

	if _, err := d.RestoreMaskedSecretsOnce(); err != nil {
		t.Fatalf("RestoreMaskedSecretsOnce: %v", err)
	}
	f, err := d.GetFinding(fid)
	if err != nil || f == nil {
		t.Fatalf("GetFinding: %v", err)
	}
	if !strings.Contains(f.Summary, fullKey) || strings.Contains(f.Summary, "…") {
		t.Errorf("summary not restored from logs: %q", f.Summary)
	}
}

func TestRestoreMaskedSecretsOnceStarsAndPrefixFallback(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { d.Close() })

	flag := restoreMaskedSecretsFlag
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM settings WHERE key=$1`, flag) })
	_, _ = d.Exec(`DELETE FROM settings WHERE key=$1`, flag)

	tk, err := d.CreateTaskWithOptions("secrets restore stars", "restore stars", TaskCreateOptions{EngagementMode: ModeHunt})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.DeleteFindingsByTask(tk.ID)
		_ = d.DeleteTask(tk.ID)
	})

	key := "sk-proj-TestRestoreStarsKey1234567890"
	fid, err := d.AddFinding(tk.ID, 0, "secret_leak", "Stars", "high",
		"stars sk-proj-****7890 and prefix sk-proj-TestRest…", "full: "+key, "w-test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.RestoreMaskedSecretsOnce(); err != nil {
		t.Fatalf("RestoreMaskedSecretsOnce: %v", err)
	}
	f, err := d.GetFinding(fid)
	if err != nil || f == nil {
		t.Fatalf("GetFinding: %v", err)
	}
	if strings.Contains(f.Summary, "…") || strings.Contains(f.Summary, "****") || strings.Count(f.Summary, key) != 2 {
		t.Errorf("stars/prefix fallback summary = %q", f.Summary)
	}
}

func TestRestoreMaskedSecretsNewFormats(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { d.Close() })

	flag := restoreMaskedSecretsFlag
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM settings WHERE key=$1`, flag) })
	_, _ = d.Exec(`DELETE FROM settings WHERE key=$1`, flag)

	tk, err := d.CreateTaskWithOptions("secrets restore new formats", "restore", TaskCreateOptions{EngagementMode: ModeHunt})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.DeleteFindingsByTask(tk.ID)
		_ = d.DeleteTask(tk.ID)
	})

	const key = "sk-proj-TestRestoreNewFormatsKey1234567890"
	const azure = "255a9247855a2ad9e337e7cf4951bf4d"
	const sha = "431b8d710eff6adb"
	fid, err := d.AddFinding(tk.ID, 0, "secret_leak", "Formats", "high",
		"key sk-proj-****(掩码)****7890, azure 255a9247…, hash "+sha+"\uFFFD\uFFFD", "full: "+key+" "+azure, "w-test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.RestoreMaskedSecrets(); err != nil {
		t.Fatalf("RestoreMaskedSecrets: %v", err)
	}
	f, err := d.GetFinding(fid)
	if err != nil || f == nil {
		t.Fatalf("GetFinding: %v", err)
	}
	if !strings.Contains(f.Summary, key) || strings.Contains(f.Summary, "****") || strings.Contains(f.Summary, "…") {
		t.Errorf("summary not restored: %q", f.Summary)
	}
	if !strings.Contains(f.Summary, azure) {
		t.Errorf("azure key not restored: %q", f.Summary)
	}
	if !strings.Contains(f.Summary, "hash "+sha) || strings.Contains(f.Summary, "\uFFFD") {
		t.Errorf("broken hash not repaired: %q", f.Summary)
	}
}

func TestRestoreMaskedSecretsPrefersRowKeyAndSkipsBareVendorPrefix(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { d.Close() })

	tk, err := d.CreateTaskWithOptions("secrets restore scope", "restore scope", TaskCreateOptions{EngagementMode: ModeHunt})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.DeleteFindingsByTask(tk.ID)
		_ = d.DeleteTask(tk.ID)
	})

	common := "sk-proj-CommonKeyAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAEndAA"
	own := "sk-proj-OwnRowKeyBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBEndBB"
	// Seed the pool with a more frequent unrelated key.
	for i := 0; i < 3; i++ {
		if _, err := d.AddFinding(tk.ID, 0, "secret_leak", "Seed", "high", "seed "+common, "full "+common, "w-test", nil); err != nil {
			t.Fatal(err)
		}
	}
	fid, err := d.AddFinding(tk.ID, 0, "secret_leak", "Own", "high",
		"格式 `sk-proj-…` 与 `sk-proj-…yEndBB`", "full: "+own+" 以及 `sk-proj-…`", "w-test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.RestoreMaskedSecrets(); err != nil {
		t.Fatalf("RestoreMaskedSecrets: %v", err)
	}
	f, err := d.GetFinding(fid)
	if err != nil || f == nil {
		t.Fatalf("GetFinding: %v", err)
	}
	if strings.Contains(f.Summary, common) {
		t.Errorf("bare vendor prefix resolved to unrelated global key: %q", f.Summary)
	}
	if strings.Contains(f.Summary, "…") {
		t.Errorf("row-specific format mention was not restored: %q", f.Summary)
	}
	if !strings.Contains(f.Summary, own) {
		t.Errorf("row-specific key not restored: %q", f.Summary)
	}
}
