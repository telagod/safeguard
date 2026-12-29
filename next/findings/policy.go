// Package findings defines the operator-configurable vulnerability severity
// and category policy, deterministic auto-classification rules, and the prompt
// block injected into task agents and Bots so both use the SAME standards.
package findings

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/telagod/safeguard/next/store"
)

const SettingKey = "findings_severity_policy_v1"

// Levels in descending order of severity.
var SeverityOrder = []string{"critical", "high", "medium", "low", "info"}

var validSeverities = map[string]bool{"critical": true, "high": true, "medium": true, "low": true, "info": true}

type LevelSpec struct {
	Key      string  `json:"key"` // critical | high | medium | low | info
	Label    string  `json:"label"`
	Criteria string  `json:"criteria"` // operator-editable rubric text
	CVSSMin  float64 `json:"cvss_min"`
	CVSSMax  float64 `json:"cvss_max"`
}

type CategorySpec struct {
	Key             string   `json:"key"` // stable id e.g. rce, sqli, unauth, credential_leak
	Label           string   `json:"label"`
	Group           string   `json:"group"` // e.g. 远程代码执行, 注入, 身份与访问控制
	VulnClasses     []string `json:"vuln_classes"`
	DefaultSeverity string   `json:"default_severity"`
	Enabled         bool     `json:"enabled"`
}

type Policy struct {
	Preset     string         `json:"preset"` // cvss | src (informational; rules always explicit)
	Levels     []LevelSpec    `json:"levels"`
	Categories []CategorySpec `json:"categories"`
}

// Default returns the built-in CVSS-aligned classification & severity policy.
func Default() Policy {
	return Policy{
		Preset: "cvss",
		Levels: []LevelSpec{
			{Key: "critical", Label: "严重", Criteria: "可直接控制服务器/执行任意命令（RCE、命令注入、反序列化 RCE）、任意文件写入 webshell、认证完全绕过获取管理员权限、大规模核心数据泄露（全库拖库）。", CVSSMin: 9.0, CVSSMax: 10.0},
			{Key: "high", Label: "高危", Criteria: "可读取敏感数据或突破权限边界：SQL 注入（可读取真实数据）、未授权访问管理接口/敏感数据、IDOR 越权读写他人核心数据、任意文件读取、SSRF 可打内网服务或云元数据、存储型 XSS 影响后台、有效高权限凭据泄露、高危组件漏洞可验证利用。", CVSSMin: 7.0, CVSSMax: 8.9},
			{Key: "medium", Label: "中危", Criteria: "利用条件受限或影响局部：普通反射型/DOM XSS、CSRF 修改敏感状态、受限越权（低敏感字段）、路径遍历读取非核心文件、信息泄露含内部路径/版本/调试栈、JWT/会话配置缺陷、弱口令需额外条件。", CVSSMin: 4.0, CVSSMax: 6.9},
			{Key: "low", Label: "低危", Criteria: "轻微安全暴露或防御缺失：安全响应头缺失、轻微信息泄露（版本号/Banner）、可点击劫持但无敏感操作、非敏感接口枚举、低影响配置不当。", CVSSMin: 0.1, CVSSMax: 3.9},
			{Key: "info", Label: "提示", Criteria: "仅情报参考、无法证明直接安全影响或攻击面线索（开放端口、技术栈指纹、无敏感性的目录名）。", CVSSMin: 0.0, CVSSMax: 0.0},
		},
		Categories: []CategorySpec{
			{Key: "rce", Label: "远程代码执行", Group: "代码执行", VulnClasses: []string{"rce", "command_injection", "cmdi", "os_command", "deserialization", "反序列化", "命令执行", "ssti_rce", "template_injection_rce"}, DefaultSeverity: "critical", Enabled: true},
			{Key: "sqli", Label: "SQL 注入", Group: "注入攻击", VulnClasses: []string{"sqli", "sql_injection", "sql注入", "sql_i"}, DefaultSeverity: "high", Enabled: true},
			{Key: "xxe", Label: "XXE 注入", Group: "注入攻击", VulnClasses: []string{"xxe", "xml_external_entity"}, DefaultSeverity: "high", Enabled: true},
			{Key: "ssti", Label: "模板注入", Group: "注入攻击", VulnClasses: []string{"ssti", "template_injection"}, DefaultSeverity: "high", Enabled: true},
			{Key: "nosqli", Label: "NoSQL 注入", Group: "注入攻击", VulnClasses: []string{"nosqli", "nosql_injection"}, DefaultSeverity: "high", Enabled: true},
			{Key: "cmd_inject", Label: "命令注入", Group: "注入攻击", VulnClasses: []string{"command_inject", "shell_injection", "shell_inject"}, DefaultSeverity: "critical", Enabled: true},
			{Key: "unauth", Label: "未授权访问", Group: "身份与访问控制", VulnClasses: []string{"unauth", "unauthorized", "unauth_access", "no_auth", "未授权访问", "unauthenticated", "unprotected_api"}, DefaultSeverity: "high", Enabled: true},
			{Key: "auth_bypass", Label: "认证绕过", Group: "身份与访问控制", VulnClasses: []string{"auth_bypass", "authentication_bypass", "login_bypass", "authz_bypass", "认证绕过"}, DefaultSeverity: "critical", Enabled: true},
			{Key: "idor", Label: "越权访问 / IDOR", Group: "身份与访问控制", VulnClasses: []string{"idor", "bola", "broken_access_control", "access_control", "privilege_escalation", "privilege_escalation_vertical", "privilege_escalation_horizontal", "越权"}, DefaultSeverity: "high", Enabled: true},
			{Key: "ssrf", Label: "SSRF 服务端请求伪造", Group: "服务端缺陷", VulnClasses: []string{"ssrf", "server_side_request_forgery", "ssrf_internal"}, DefaultSeverity: "high", Enabled: true},
			{Key: "file_read", Label: "任意文件读取 / 路径穿越", Group: "服务端缺陷", VulnClasses: []string{"file_read", "lfi", "path_traversal", "arbitrary_file_read", "directory_traversal", "文件读取"}, DefaultSeverity: "high", Enabled: true},
			{Key: "file_upload", Label: "任意文件上传", Group: "服务端缺陷", VulnClasses: []string{"file_upload", "arbitrary_upload", "upload_bypass", "webshell_upload"}, DefaultSeverity: "critical", Enabled: true},
			{Key: "xss_stored", Label: "存储型 XSS", Group: "跨站脚本", VulnClasses: []string{"stored_xss", "xss_stored", "xss_persistent"}, DefaultSeverity: "high", Enabled: true},
			{Key: "xss", Label: "反射/DOM XSS", Group: "跨站脚本", VulnClasses: []string{"xss", "reflected_xss", "dom_xss", "xss_reflected"}, DefaultSeverity: "medium", Enabled: true},
			{Key: "csrf", Label: "CSRF 跨站请求伪造", Group: "跨站脚本", VulnClasses: []string{"csrf", "cross_site_request_forgery"}, DefaultSeverity: "medium", Enabled: true},
			{Key: "credential", Label: "凭据/密钥泄露", Group: "凭据与敏感信息", VulnClasses: []string{"credential", "secret", "api_key", "token_leak", "password_leak", "凭据泄露", "泄露凭据", "hardcoded_secret"}, DefaultSeverity: "high", Enabled: true},
			{Key: "info_disclosure", Label: "敏感信息泄露", Group: "凭据与敏感信息", VulnClasses: []string{"info_disclosure", "information_disclosure", "sensitive_data", "sensitive_info", "信息泄露", "敏感信息", "泄露敏感", "leak", "pii_leak", "debug_exposure"}, DefaultSeverity: "medium", Enabled: true},
			{Key: "misconfig", Label: "配置不当 / 安全加固缺失", Group: "配置与暴露", VulnClasses: []string{"misconfig", "misconfiguration", "security_headers", "安全响应头", "cors", "跨域配置", "clickjacking", "点击劫持", "header_missing", "响应头缺失", "tls_config", "配置不当", "安全头缺失"}, DefaultSeverity: "low", Enabled: true},
			{Key: "exposure", Label: "危险服务/端口暴露", Group: "配置与暴露", VulnClasses: []string{"exposure", "exposed_service", "open_port", "actuator_exposed", "exposed_panel", "目录遍历暴露", "exposed_directory"}, DefaultSeverity: "medium", Enabled: true},
			{Key: "vuln_component", Label: "脆弱组件 / 已知 CVE", Group: "组件与供应链", VulnClasses: []string{"vuln_component", "cve", "outdated_component", "known_vuln", "component_vuln", "供应链漏洞"}, DefaultSeverity: "high", Enabled: true},
			{Key: "logic", Label: "业务逻辑缺陷", Group: "业务逻辑", VulnClasses: []string{"logic", "business_logic", "business_logic_flaw", "price_tampering", "race_condition", "replay", "逻辑漏洞"}, DefaultSeverity: "high", Enabled: true},
			{Key: "other", Label: "其他漏洞", Group: "其他", VulnClasses: []string{}, DefaultSeverity: "medium", Enabled: true},
		},
	}
}

// Presets provides one-click templates for the settings UI.
func Presets() map[string]Policy {
	src := Default()
	src.Preset = "src"
	for i, lv := range src.Levels {
		switch lv.Key {
		case "critical":
			src.Levels[i].Label = "严重"
			src.Levels[i].Criteria = "SRC 核心标准：直接获取核心系统服务器权限、直接获取核心数据库权限（SQLi 直接读核心库）、直接导致严重资损的支付/订单逻辑漏洞、大量敏感用户数据（≥10万条可证实）泄露。"
		case "high":
			src.Levels[i].Label = "高危"
			src.Levels[i].Criteria = "SRC 高危标准：非核心系统 RCE、普通 SQLi、需交互获取敏感权限的存储型 XSS、越权查看/修改用户敏感信息、影响核心业务逻辑（订单/优惠券/账户接管）、可读取内网敏感接口的 SSRF。"
		case "medium":
			src.Levels[i].Label = "中危"
			src.Levels[i].Criteria = "SRC 中危标准：普通反射 XSS、非核心 CSRF、有限越权（低敏感数据）、普通信息泄露（内部 IP/目录/日志/配置片段）、普通 URL 跳转配合利用。"
		case "low":
			src.Levels[i].Label = "低危"
			src.Levels[i].Criteria = "SRC 低危标准：轻微信息泄露（路径/Banner/版本）、安全头配置建议、Self-XSS、无敏感操作的点击劫持、边缘资产弱配置。"
		case "info":
			src.Levels[i].Label = "忽略/情报"
			src.Levels[i].Criteria = "仅攻击面记录、无实际安全危害的信息或无法利用的理论问题。"
		}
	}
	return map[string]Policy{"cvss": Default(), "src": src}
}

func (p Policy) LevelLabel(key string) string {
	for _, l := range p.Levels {
		if l.Key == key {
			return l.Label
		}
	}
	return key
}

// Validate checks policy integrity and normalizes it.
func (p *Policy) Normalize() error {
	if len(p.Levels) == 0 {
		return fmt.Errorf("levels must not be empty")
	}
	seenLevel := map[string]bool{}
	for i := range p.Levels {
		l := &p.Levels[i]
		l.Key = strings.ToLower(strings.TrimSpace(l.Key))
		if !validSeverities[l.Key] {
			return fmt.Errorf("invalid level key %q (must be critical|high|medium|low|info)", l.Key)
		}
		if seenLevel[l.Key] {
			return fmt.Errorf("duplicate level %s", l.Key)
		}
		seenLevel[l.Key] = true
		if strings.TrimSpace(l.Label) == "" {
			return fmt.Errorf("level %s label is required", l.Key)
		}
		if len([]rune(l.Criteria)) > 4000 {
			return fmt.Errorf("level %s criteria too long", l.Key)
		}
	}
	// Ensure all 5 standard levels exist for UI consistency.
	for _, k := range SeverityOrder {
		if !seenLevel[k] {
			return fmt.Errorf("level %s is required", k)
		}
	}
	seenCat := map[string]bool{}
	for i := range p.Categories {
		c := &p.Categories[i]
		c.Key = strings.ToLower(strings.TrimSpace(c.Key))
		if c.Key == "" || len(c.Key) > 64 {
			return fmt.Errorf("category key must be 1..64 chars")
		}
		if seenCat[c.Key] {
			return fmt.Errorf("duplicate category key %s", c.Key)
		}
		seenCat[c.Key] = true
		if strings.TrimSpace(c.Label) == "" {
			return fmt.Errorf("category %s label is required", c.Key)
		}
		if !validSeverities[c.DefaultSeverity] {
			return fmt.Errorf("category %s default_severity invalid", c.Key)
		}
		clean := make([]string, 0, len(c.VulnClasses))
		for _, vc := range c.VulnClasses {
			vc = strings.ToLower(strings.TrimSpace(vc))
			if vc != "" {
				clean = append(clean, vc)
			}
		}
		c.VulnClasses = clean
	}
	if len(p.Categories) == 0 {
		return fmt.Errorf("categories must not be empty")
	}
	return nil
}

func rank(s string) int {
	switch s {
	case "critical":
		return 0
	case "high":
		return 1
	case "medium":
		return 2
	case "low":
		return 3
	default:
		return 4
	}
}

// HigherOrEqual returns true if severity a is at least as severe as b.
func HigherOrEqual(a, b string) bool { return rank(a) <= rank(b) }

// Classify maps a loot record onto operator policy (category + severity).
// claimedSeverity (model-reported severity in CLAIM) is honored only if it is
// not weaker than the category's baseline rule AND appears after the policy default
// by less than one band — this prevents over-hyping while keeping sensible nuance.
func (p Policy) Classify(kind, vulnClass, title, plain, claimedSeverity string) (categoryKey, severity string) {
	if kind == "credential" {
		claimedSeverity = ""
	}
	cls := strings.ToLower(strings.TrimSpace(vulnClass))
	text := strings.ToLower(title + " " + plain + " " + vulnClass)
	var matched *CategorySpec
	for i := range p.Categories {
		c := &p.Categories[i]
		if !c.Enabled {
			continue
		}
		for _, alias := range c.VulnClasses {
			if alias == cls && alias != "" {
				matched = c
				break
			}
		}
		if matched != nil {
			break
		}
	}
	if matched == nil {
		// Substring fallback for free-form classes like "xss_dom", "ssrf_gopher".
		for i := range p.Categories {
			c := &p.Categories[i]
			if !c.Enabled || c.Key == "other" {
				continue
			}
			for _, alias := range c.VulnClasses {
				if len(alias) >= 3 && strings.Contains(cls, alias) {
					matched = c
					break
				}
			}
			if matched != nil {
				break
			}
		}
	}
	if matched == nil {
		// Keyword scan over category + vuln_class aliases; prioritize Chinese-specific phrases (longer match wins).
		bestLen := 0
		for i := range p.Categories {
			c := &p.Categories[i]
			if !c.Enabled {
				continue
			}
			for _, alias := range c.VulnClasses {
				alen := len([]rune(alias))
				if alen < 3 || alen <= bestLen {
					continue
				}
				if strings.Contains(text, alias) {
					matched = c
					bestLen = alen
				}
			}
		}
	}
	categoryKey = "other"
	severity = "medium"
	if matched != nil {
		categoryKey = matched.Key
		severity = matched.DefaultSeverity
	}
	// Allow model's claimed severity to upgrade/downgrade by at most one band if valid
	// and not contradicting a critical hard rule.
	claimedSeverity = strings.ToLower(strings.TrimSpace(claimedSeverity))
	if validSeverities[claimedSeverity] && claimedSeverity != "info" {
		dr := rank(severity) - rank(claimedSeverity)
		if dr == 1 || dr == -1 {
			// Only upgrade within non-critical baseline or by model high->critical if text supports RCE/auth_bypass
			if claimedSeverity == "critical" && severity == "high" {
				for _, sig := range []string{"rce", "命令执行", "sql 注入", "认证绕过", "auth bypass", "command injection"} {
					if strings.Contains(text, sig) {
						severity = claimedSeverity
						break
					}
				}
			} else {
				severity = claimedSeverity
			}
		}
	}
	return categoryKey, severity
}

// PromptBlock renders the rubric and categories for LLM system prompts.
func (p Policy) PromptBlock() string {
	var b strings.Builder
	b.WriteString("## 平台漏洞评级与分类标准（由主人配置，上报与汇报必须遵守）\n")
	b.WriteString("评级等级定义：\n")
	for _, l := range p.Levels {
		fmt.Fprintf(&b, "- %s（%s）: %s\n", l.Key, l.Label, l.Criteria)
	}
	b.WriteString("分类标准（vuln_class 映射到 category）：\n")
	for _, c := range p.Categories {
		if !c.Enabled {
			continue
		}
		aliases := ""
		if len(c.VulnClasses) > 0 {
			aliases = "，别名: " + strings.Join(c.VulnClasses, ", ")
		}
		fmt.Fprintf(&b, "- category=%s（%s，默认严重度 %s%s）\n", c.Key, c.Label, c.DefaultSeverity, aliases)
	}
	b.WriteString("上报战果时在 CLAIM JSON 中附带 severity（critical|high|medium|low|info）和 vuln_class（用上面分类的 key 或常见英文名），并写清 title（简短漏洞标题）与 location（受影响路径/参数）。\n")
	return b.String()
}

// LoadPolicy reads the operator's policy from v2_settings, falling back to Default.
func LoadPolicy(ctx context.Context, st *store.Store) Policy {
	p := Default()
	raw, _, found, err := st.GetSetting(ctx, SettingKey)
	if err == nil && found && len(raw) > 0 {
		var saved Policy
		if json.Unmarshal(raw, &saved) == nil && saved.Normalize() == nil {
			return saved
		}
	}
	return p
}
