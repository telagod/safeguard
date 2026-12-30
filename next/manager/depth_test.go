package manager

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/telagod/safeguard/kernel/orch"
	"github.com/telagod/safeguard/next/store"
)

func TestIsCVEFocusedRun(t *testing.T) {
	cases := []struct {
		target, obj string
		want        bool
	}{
		{"188.245.25.159:4000", "对 LiteLLM 暴露面打通真实可复现 CVE", true},
		{"apkpure.com", "Android APK 硬编码 Gemini/Vertex 凭据狩猎", false},
		{"vertex-sa-json-hunt-v2", "搞到一份真实可用的 GCP service account JSON", false},
		{"grafana.example.com", "版本指纹与组件漏洞验证", true},
	}
	for _, c := range cases {
		got := IsCVEFocusedRun(&store.Run{Target: c.target, Objective: c.obj})
		if got != c.want {
			t.Errorf("IsCVEFocusedRun(%q,%q)=%v want %v", c.target, c.obj, got, c.want)
		}
	}
}

func TestLoadLedgerAndLiveDepthEvents(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "ledger.json")
	hyps := []map[string]any{
		{"id": "h001", "title": "CVE-2024-1111 RCE", "target": "http://t.local", "kind": "cve", "status": "active", "attempts": 2, "priority_score": 105, "best_signal": "成功执行 id 命令 uid=0", "updated_at": time.Now(), "created_at": time.Now()},
		{"id": "h002", "title": "配置泄露", "target": "http://t.local", "kind": "info", "status": "refuted", "attempts": 1, "priority_score": 40, "last_error": "公开目录非敏感", "updated_at": time.Now(), "created_at": time.Now()},
	}
	b, _ := json.Marshal(map[string]any{"hypotheses": hyps, "dead_ends": []string{"配置泄露: 公开目录非敏感"}})
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	m := &Manager{cfg: Config{DataDir: dir}}
	// Simulate nested artifacts/runs layout used by cmd/safeguard-next
	nested := filepath.Join(dir, "runs", "r-test")
	_ = os.MkdirAll(nested, 0o755)
	_ = os.WriteFile(filepath.Join(nested, "ledger.json"), b, 0o644)
	got, dead := m.readLedgerDisk("r-test")
	if len(got) != 2 || got[0].ID != "h001" || got[0].BestSignal != "成功执行 id 命令 uid=0" || len(dead) != 1 {
		t.Fatalf("readLedgerDisk got %+v dead=%v", got, dead)
	}

	dl := &runDepthLive{forks: map[int]*forkLive{}}
	dl.onEvent(orch.Event{Kind: "deep_cycle", Data: map[string]any{"cycle": 3}})
	dl.onEvent(orch.Event{Kind: "hypothesis", Data: map[string]any{"hypothesis_id": "h001"}})
	dl.onEvent(orch.Event{Kind: "fork_start", Message: "扫子域", Data: map[string]any{"fork_id": 7}})
	if dl.expansionCycle != 3 || dl.activeHypID != "h001" || !dl.forks[7].running {
		t.Fatalf("live tracker state wrong: cycle=%d active=%s fork=%+v", dl.expansionCycle, dl.activeHypID, dl.forks[7])
	}
	dl.onEvent(orch.Event{Kind: "fork_end", Message: "发现 3 个子域", Data: map[string]any{"fork_id": 7}})
	dl.onEvent(orch.Event{Kind: "hypothesis_done", Data: map[string]any{"hypothesis_id": "h001"}})
	if dl.forks[7].running || dl.forks[7].summary != "发现 3 个子域" || dl.activeHypID != "" {
		t.Fatalf("live tracker close state wrong")
	}
}
