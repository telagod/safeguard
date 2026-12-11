package agent

import (
	"strings"
	"testing"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/lang"
)

func TestOutputLanguageBlockUnconfiguredAndRoleRouting(t *testing.T) {
	t.Cleanup(lang.Reset)
	lang.Reset()

	for _, role := range []string{"goals", "planner", "worker", "mainagent", "auto", "pentest", "reporter", db.FindingRetestAgentKey, "compactor", "custom-assistant"} {
		if got := outputLanguageBlock(role); got != "" {
			t.Fatalf("unconfigured outputLanguageBlock(%q) = %q, want empty", role, got)
		}
	}

	lang.Set(lang.ZhCN, lang.Follow)
	if block := outputLanguageBlock("worker"); !strings.Contains(block, outputLanguageHeader+"Simplified Chinese (简体中文)") {
		t.Fatalf("worker block missing zh-CN header: %q", block)
	}
	if block := outputLanguageBlock("reporter"); !strings.Contains(block, "## 漏洞概述") || !strings.Contains(block, "## 修复建议") {
		t.Fatalf("reporter zh-CN block missing localized headings: %q", block)
	}
	if block := outputLanguageBlock(db.FindingRetestAgentKey); !strings.Contains(block, "Simplified Chinese (简体中文)") || !strings.Contains(block, `"reproduced"`) {
		t.Fatalf("retester zh-CN block unexpected: %q", block)
	}

	// Report language overridden independently of process language.
	lang.Set(lang.ZhCN, lang.JA)
	if block := outputLanguageBlock("planner"); !strings.Contains(block, "Simplified Chinese (简体中文)") {
		t.Fatalf("planner should follow process language zh-CN: %q", block)
	}
	if block := outputLanguageBlock("compactor"); !strings.Contains(block, "Simplified Chinese (简体中文)") {
		t.Fatalf("compactor should follow process language zh-CN: %q", block)
	}
	if block := outputLanguageBlock("reporter"); !strings.Contains(block, "Japanese (日本語)") || !strings.Contains(block, "Translate the 9 standard Markdown section headings") {
		t.Fatalf("reporter should follow report language ja: %q", block)
	}
	if block := outputLanguageBlock(db.FindingRetestAgentKey); !strings.Contains(block, "Japanese (日本語)") {
		t.Fatalf("retester should follow report language ja: %q", block)
	}
}

func TestOutputLanguagePromptIntegrationAndWorkerStaticPrefix(t *testing.T) {
	t.Cleanup(lang.Reset)
	prevOverride := PromptOverride()
	t.Cleanup(func() { SetPromptOverride(prevOverride) })
	SetPromptOverride(nil)

	lang.Set(lang.ZhCN, lang.FR)

	plannerSys := plannerSystem("Test goal", "/data", "/data/tasks/1")
	if !strings.Contains(plannerSys, "Simplified Chinese (简体中文)") {
		t.Fatalf("plannerSystem missing process language block: %q", plannerSys)
	}
	mainSys := mainAgentSystem("Test goal", "/data", "/data/tasks/1")
	if !strings.Contains(mainSys, "Simplified Chinese (简体中文)") {
		t.Fatalf("mainAgentSystem missing process language block: %q", mainSys)
	}
	autoSys := chatSystem("auto", "/data", "/data/tasks/1")
	if !strings.Contains(autoSys, "Simplified Chinese (简体中文)") {
		t.Fatalf("auto chatSystem missing process language block: %q", autoSys)
	}
	reporterSys := chatSystem("reporter", "/data", "/data/tasks/1")
	if !strings.Contains(reporterSys, "French (Français)") {
		t.Fatalf("reporter chatSystem missing report language block: %q", reporterSys)
	}

	// Sibling workers must keep byte-identical static prefix when language is configured.
	s1, d1 := workerSystemParts("127.0.0.1:8788", "", "/data", "/data/tasks/1/i1")
	s2, d2 := workerSystemParts("127.0.0.1:8788", "", "/data", "/data/tasks/1/i2")
	sys1, bound1 := assembleWorkerSystem(s1, d1, DeferredInfo{}, true)
	sys2, bound2 := assembleWorkerSystem(s2, d2, DeferredInfo{}, true)
	if bound1 != 1 || bound2 != 1 || len(sys1) != 2 || len(sys2) != 2 {
		t.Fatalf("unexpected split worker system shape: (%d,%d) (%d,%d)", bound1, len(sys1), bound2, len(sys2))
	}
	if sys1[0] != sys2[0] {
		t.Fatal("worker static prefix diverged between sibling workers")
	}
	if !strings.Contains(sys1[0], "Simplified Chinese (简体中文)") {
		t.Fatalf("worker static prefix missing output language block: %q", sys1[0])
	}
	if strings.Contains(sys1[1], outputLanguageHeader) {
		t.Fatalf("worker dynamic segment should not contain output language block: %q", sys1[1])
	}
}

func TestWrapupLanguageSuffix(t *testing.T) {
	t.Cleanup(lang.Reset)
	lang.Reset()

	if got := resolveWrapup("worker"); got != WrapupDefault("worker") {
		t.Fatalf("unconfigured worker wrapup changed: %q", got)
	}

	lang.Set(lang.EN, lang.Follow)
	if got := resolveWrapup("worker"); got != WrapupDefault("worker") {
		t.Fatalf("English worker wrapup should remain unchanged: %q", got)
	}

	lang.Set(lang.ZhCN, lang.KO)
	if got := resolveWrapup("planner"); got != WrapupDefault("planner") {
		t.Fatalf("planner wrapup should remain unchanged: %q", got)
	}
	if got := resolveWrapup("worker"); !strings.Contains(got, "Simplified Chinese (简体中文)") {
		t.Fatalf("worker wrapup missing process language directive: %q", got)
	}
	if got := resolveTaskTimeoutWrapup("worker"); !strings.Contains(got, "Simplified Chinese (简体中文)") {
		t.Fatalf("worker timeout wrapup missing process language directive: %q", got)
	}
	if got := resolveWrapup("reporter"); !strings.Contains(got, "Korean (한국어)") {
		t.Fatalf("reporter wrapup missing report language directive: %q", got)
	}
}
