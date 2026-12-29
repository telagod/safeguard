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
	banner := fmt.Sprintf("> **运行环境说明（safeguard-next 沙箱）**：本指南源自 main 平台的 %s Skill，已适配当前沙箱环境。原文中提及的 host 平台工具（如 report_finding、record_fact、emit_lead、traffic_search、traffic_get、js_harvest、insert_assets、save_task_credential、update_finding_intel 等）在本沙箱中不存在——请用 bash 直接运行 curl / python3 / node / nmap 等命令行工具完成等价操作；本 Skill 自带脚本位于 `../skills-ro/%s/scripts/` 下可直接执行。已验证的漏洞通过在你的助手回复中输出 `CLAIM: {...}` 文本块（或 ```json claim 代码块）上报给宿主验证器；严禁编造 host 工具返回值或假装调用了不存在的工具。\n\n", skillName, skillName)
	return []byte(fmOut + banner + body)
}
