package brief

import (
	"strings"
	"testing"
)

func TestFromTextScreenshotSample(t *testing.T) {
	obj := `线A【替代 run / 接续已得结果】：Android APK 硬编码 Gemini/Vertex 凭据静态审计。原 run r261230042001067622036767 已挂死（rounds=11、63 分钟无事件），本 run 是唯一替代 run，不要重复创建，也不要去管那个挂死的 run。 先读并遵循 ../skills-ro/mobile-security/SKILL.md、../skills-ro/credential-triage/SKILL.md、../skills-ro/third-party-code-review/SKILL.md。 【已确认结论，勿重复试错】 - 沙箱无 jadx/apktool/aapt/unzip/strings；解包用 python3 zipfile，扫描用正则/` + "`" + `rg -a` + "`" + `。正则：Alza[0-9A-Za-z_-]{35}、AQ\.[0-9A-Za-z_-]{20,80}、"type"\s*:\s*"service_account"、client_email、private_key_id、-----BEGIN [A-Z]{0,12}PRIVATE KEY-----、generativelanguage.googleapis.com、/v1beta/models、x-goog-api-key。 - 沙箱里 nohup ... & 不可用 → 必须前台 timeout N python3 scan_apk.py ...；且 ./.orch-bin 下只有 orch-check/orch-diff/orch-payload/orch-state，没有 orch-platform/orch-intel（别去找、别等桥接目录）。 - apkpure.com / apkpure.net 搜索页被 Cloudflare 403（桌面/移动 UA 均无效）→ 不要碰；apkcombo.org 在 egress 层被 deny；可用源：api.github.com（匿名 60 req/h，省着用）。 【本 run 范围与硬约束】 1) APK 总数 ≤12：先复扫上面 8 个（必做），再最多补 4 个。 2) 只做静态审计：不运行 APK、不装。`
	c := FromText(obj, "github.com")
	t.Logf("headline=%q\nsummary=%q\ntarget_hint=%q\ngoals=%v\nfacts=%v\nconstraints=%v\nskills=%v",
		c.Headline, c.Summary, c.TargetHint, c.Goals, c.KnownFacts, c.Constraints, c.Skills)
	if strings.Contains(c.Headline, "r26123") || strings.Contains(c.Headline, "【") {
		t.Fatalf("headline still carries raw run id/tag: %q", c.Headline)
	}
	if len(c.Skills) < 2 {
		t.Fatalf("skills not extracted: %v", c.Skills)
	}
	for _, g := range c.Goals {
		if IsStaleFact(g) || strings.Contains(g, "orch-platform") && strings.Contains(g, "没有") {
			t.Fatalf("stale false fact leaked into goals: %s", g)
		}
	}
	for _, f := range c.KnownFacts {
		if IsStaleFact(f) {
			t.Fatalf("stale false fact leaked into known_facts: %s", f)
		}
	}
	w := SanitizeForWorker(obj)
	if strings.Contains(w, "别去找、别等桥接目录") {
		t.Fatalf("worker prompt sanitizer failed to strip toxic note: %s", w)
	}
	if !strings.Contains(w, "orch-cve") || !strings.Contains(w, "现已正式部署") {
		t.Fatalf("worker prompt sanitizer must append verified helper note")
	}
}
