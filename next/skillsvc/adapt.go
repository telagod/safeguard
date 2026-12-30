package skillsvc

import (
	"fmt"
	"strings"
)

// AdaptMainSkill converts a main-branch SKILL.md into a sandbox-ready SKILL.md
// for safeguard-next:
//   - removes tools / gated-tools / gated_tools / mcps frontmatter fields (norma host
//     tool gating does not exist in next sandboxes, and listing them invites the
//     model to hallucinate nonexistent tool calls);
//   - inserts an explicit runtime adaptation banner explaining how to translate
//     host-tool instructions into bash/curl/python3 and CLAIM reporting.
func AdaptMainSkill(data []byte, skillName string) []byte {
	s := string(data)
	// Native next skills are authored directly for this sandbox; never stamp them as legacy main skills.
	if strings.Contains(s, "x-native-next: true") {
		return data
	}
	// Already adapted: don't double-insert banner.
	if strings.Contains(s, "运行环境说明（safeguard-next 沙箱）") {
		return data
	}
	fmOut := ""
	body := s
	if strings.HasPrefix(s, "---") {
		rest := strings.TrimLeft(strings.TrimPrefix(s, "---"), "\r\n")
		idx := strings.Index(rest, "\n---")
		if idx >= 0 {
			fm := rest[:idx]
			body = strings.TrimLeft(rest[idx+4:], "\r\n")
			skipList := false
			kept := []string{}
			for _, line := range strings.Split(fm, "\n") {
				trimmed := strings.TrimSpace(line)
				if strings.HasPrefix(line, "  ") && skipList && (strings.HasPrefix(trimmed, "- ") || trimmed == "") {
					continue
				}
				skipList = false
				lower := strings.ToLower(trimmed)
				if strings.HasPrefix(lower, "tools:") || strings.HasPrefix(lower, "gated-tools:") ||
					strings.HasPrefix(lower, "gated_tools:") || strings.HasPrefix(lower, "mcps:") {
					if strings.HasSuffix(trimmed, "[") || strings.HasSuffix(trimmed, ":") {
						skipList = true
					}
					continue
				}
				kept = append(kept, line)
			}
			fmOut = "---\n" + strings.Join(kept, "\n") + "\n---\n\n"
		}
	}
	// Clean stale main-only tool names inside body prose so models don't try to call nonexistent tools.
	repl := strings.NewReplacer(
		"`ingest_scan_output`", "`./.orch-bin/orch-platform record_assets`（资产入库）与 `jq`/python 解析 jsonl（摘要进上下文）",
		"ingest_scan_output", "./.orch-bin/orch-platform record_assets / bash+jq 解析结果",
		"`emit_lead`", "`HYPOTHESIS: {...}` 文本块",
		"emit_lead", "HYPOTHESIS 文本块",
		"`report_finding`", "`CLAIM: {...}` 文本块（宿主独立重放验证）",
		"report_finding", "CLAIM 文本块（宿主独立重放验证）",
		"`bind_finding_traffic`", "`CLAIM.poc_script` 与基线差分验证",
		"bind_finding_traffic", "PoC 脚本与基线差分重放",
		"`update_finding_report`", "`CLAIM` 字段（plain/fix/evidence）",
		"update_finding_report", "CLAIM 字段",
		"`record_fact`", "`./.orch-bin/orch-state note`",
		"record_fact", "./.orch-bin/orch-state note",
		"`prove_goal`", "宿主自动汇总 verified CLAIM 战果",
		"prove_goal", "宿主 verified CLAIM 汇总",
		"`update_finding_report`", "`CLAIM`",
	)
	body = repl.Replace(body)
	banner := fmt.Sprintf("> **运行环境说明（safeguard-next 沙箱）**：本指南源自 main 平台的 %s Skill，已适配当前沙箱环境。宿主工具已提供等价的沙箱桥接命令（通过 bash 执行 `./.orch-bin/orch-platform ...`）：原文中的 `traffic_search` → `./.orch-bin/orch-platform traffic_search --q 关键词`、`traffic_get` → `./.orch-bin/orch-platform traffic_get <id>`、`insert_assets`/`record_assets` → `./.orch-bin/orch-platform record_assets <JSON数组>`（JSON 数组参数）、`list_assets` → `./.orch-bin/orch-platform list_assets --q 关键词`；发 HTTP 请求优先用 `./.orch-bin/orch-platform http <METHOD> <URL>`（自动录制完整报文到流量库）。其余旧平台专属动作（提交漏洞、保存线索、记录事实等）请直接用 bash + curl/python3 完成，漏洞统一用 `CLAIM: {...}` 文本块上报给宿主独立验证器。本 Skill 自带脚本位于 `../skills-ro/%s/scripts/` 下可直接执行。\n\n", skillName, skillName)
	return []byte(fmOut + banner + body)
}

// RefreshBanner upgrades an already-persisted skill document's runtime banner
// (without touching operator edits in the body) when banner format changes.
func RefreshBanner(data []byte) []byte {
	s := string(data)
	marker := "运行环境说明（safeguard-next 沙箱）"
	start := strings.Index(s, "> **"+marker+"**")
	if start < 0 {
		return data
	}
	end := strings.Index(s[start:], "\n\n")
	if end < 0 {
		return data
	}
	endAbs := start + end + 2
	oldBanner := s[start:endAbs]
	if strings.Contains(oldBanner, "orch-platform") && !strings.Contains(oldBanner, "平台的  Skill") {
		return data // already current and has skill name
	}
	fmName, _, _ := ParseFrontmatter(data)
	if fmName == "" {
		fmName = "custom"
	}
	fresh := AdaptMainSkill([]byte("---\nname: "+fmName+"\ndescription: tmp\n---\n"), fmName)
	freshBanner := strings.TrimPrefix(string(fresh), "---\nname: tmp\ndescription: tmp\n---\n\n")
	return []byte(s[:start] + freshBanner + s[endAbs:])
}
