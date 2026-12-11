package db

import (
	"fmt"
	"strings"

	"github.com/telagod/safeguard/lang"
)

type actionReportDict struct {
	// Single-finding POE action report
	FindingFallbackTitle string // "Finding #%d"
	FindingSummaryH3     string // "### Summary\n\n"
	RawEvidenceH3        string // "### Raw Evidence\n\n"
	AutoVerifH3          string // "### Automated Verification (V2 Funnel)\n\n"
	AutoVerifLineFmt     string // "- **Verifier**: `%s` (`stage=%d`, `verdict=%s`, `liveness=%s`, `tier=%s`)\n- **Request**: `%s`\n- **Response Status**: `%d`\n- **Outcome**: %s\n\n"
	POESnapshotsH3       string // "### Proof-of-Execution (POE) Traffic Snapshots\n\n"
	SnapshotStatusLabel  string // "HTTP %d"
	ExecImpactFmt        string // "Severity **%s** (CVSS %.1f, Tier %s)..."
	BlueImpactFmt        string // "SOC/Blue-Team triage priority **%s** (CVSS `%s`, %.1f)..."
	BountyImpactFmt      string // "**Severity**: %s (`%s`, score %.1f) · **PoE Level**: %d\n\n%s"
	RemediationBaseFmt   string // ".../api/findings/%d/verify..."
	RemediationBlueExtra string
	FindingDocFmt        string // "# %s\n\n- **Audience**: %s\n- **Severity**: %s (%.1f `%s`)\n- **Funnel Verdict**: %s\n\n## Reproduction & POE\n\n%s## Impact\n\n%s\n\n## Remediation\n\n%s\n"
	SingleChangeSummary  string // "v1 · Generated from single-finding POE evidence"

	// Living Action Briefing titles & narrative
	TaskBriefingTitleFmt    string // "%s · Loot & Action Briefing"
	CompanyBriefingTitleFmt string // "Company #%d Attack-Surface Briefing"
	GlobalBriefingTitle     string // "Global Usable Loot & Action Briefing"
	WhatIsItActiveFmt       string // active findings/assets/loot summary
	WhatIsItEmptyFmt        string // empty findings summary
	WhatCanItDoDefault      string
	WhatCanItDoHigh         string
	HowToUseDefault         string
	HowToUseCmdFmt          string // "...\n```bash\n%s\n```"
	NextStepsDefault        string
	NextStepsBugBounty      string

	// Living Action Briefing Markdown renderer
	BriefingHeaderFmt     string // "# %s (Risk: %s · v%d)\n\n"
	ChangeSummaryQuoteFmt string // "> Change summary: %s\n\n"
	LootSectionH2         string // "## Usable Loot (Plaintext)\n\n"
	LootTargetLineFmt     string // "- **Target**: `%s`\n"
	LootQuotaLineFmt      string // "- **Quota / Value**: %s\n"
	LootSecretLineFmt     string // "- **Plaintext Credential**:\n```text\n%s\n```\n"
	LootCapabilityLineFmt string // "- **Capability & Notes**: %s\n"
	LootProofLineFmt      string // "- **Verified Proof**: %s\n"
	LootVerifyCmdLineFmt  string // "- **Verify Command**:\n```bash\n%s\n```\n"
	WhatIsItH2            string // "What Is It"
	WhatCanItDoH2         string // "What Can It Do"
	HowToUseH2            string // "How to Verify & Use"
	NextStepsH2           string // "Next Steps"

	// Revision summaries
	DeltaZeroLabel     string
	VNChangeSummaryFmt string // "v%d · %d loot item(s) (%s vs previous), %d active finding(s)"
	V1ChangeSummaryFmt string // "v1 · Initial briefing (%d loot item(s), %d active finding(s))"

	// Deterministic loot proof & status labels
	NoProofTrafficBound string
	LiveKeyConfirmedFmt string
	VerifyStatusLabels  map[string]string
	AudienceLabels      map[string]string
}

var actionReportDicts = map[string]actionReportDict{
	lang.EN: {
		FindingFallbackTitle:    "Finding #%d",
		FindingSummaryH3:        "### Summary\n\n",
		RawEvidenceH3:           "### Raw Evidence\n\n",
		AutoVerifH3:             "### Automated Verification (V2 Funnel)\n\n",
		AutoVerifLineFmt:        "- **Verifier**: `%s` (`stage=%d`, `verdict=%s`, `liveness=%s`, `tier=%s`)\n- **Request**: `%s`\n- **Response Status**: `%d`\n- **Outcome**: %s\n\n",
		POESnapshotsH3:          "### Proof-of-Execution (POE) Traffic Snapshots\n\n",
		SnapshotStatusLabel:     "HTTP %d",
		ExecImpactFmt:           "Severity **%s** (CVSS %.1f, Tier %s). Confirmed exposure risks direct unauthorized access, credential/quota abuse, or data exfiltration across internet-facing infrastructure.",
		BlueImpactFmt:           "SOC/Blue-Team triage priority **%s** (CVSS `%s`, %.1f). Search WAF, API gateway, and provider audit logs for anomalous calls matching the bound POE endpoints above and rotate impacted secrets immediately.",
		BountyImpactFmt:         "**Severity**: %s (`%s`, score %.1f) · **PoE Level**: %d\n\n%s",
		RemediationBaseFmt:      "- Restrict network access / enforce strong authentication and authorization checks at the boundary.\n- Rotate and revoke any exposed credentials or tokens immediately and audit downstream provider logs.\n- Re-run verification via the SAFEGUARD V2 Funnel (`POST /api/findings/%d/verify`) to confirm remediation.",
		RemediationBlueExtra:    "\n- Add SIEM detection rules for the offending request signatures and verify no persistence backdoors remain.",
		FindingDocFmt:           "# %s\n\n- **Audience**: %s\n- **Severity**: %s (%.1f `%s`)\n- **Funnel Verdict**: %s\n\n## Reproduction & POE\n\n%s## Impact\n\n%s\n\n## Remediation\n\n%s\n",
		SingleChangeSummary:     "v1 · Generated from single-finding POE evidence",
		TaskBriefingTitleFmt:    "%s · Loot & Action Briefing",
		CompanyBriefingTitleFmt: "Company #%d Attack-Surface Briefing",
		GlobalBriefingTitle:     "Global Usable Loot & Action Briefing",
		WhatIsItActiveFmt:       "Analyzed **%d** active finding(s) across **%d** asset(s) (**%d** high-risk attack-surface assets), extracting **%d** high-value loot item(s) (**%d** retest-verified live, **%d** quota-limited, **%d** observed/pending verification).",
		WhatIsItEmptyFmt:        "Tracking **%d** asset(s) in scope (**%d** high-priority); no active findings or verified usable loot items have been produced yet.",
		WhatCanItDoDefault:      "Stored plaintext credentials, admin entry points, or exposed interfaces can be used directly to verify privilege boundaries and downstream access scope; review P0/P1 live items first.",
		WhatCanItDoHigh:         "High-risk directly exploitable items are present, exposing unauthorized administrative access, cloud/LLM API quota abuse, or sensitive business data reads.",
		HowToUseDefault:         "Run the verification/retest command shown on each loot card above to reproduce immediately, or open the linked finding detail page to re-run V2 Funnel verification.",
		HowToUseCmdFmt:          "Run the highest-priority verification command first to confirm live status, then remediate each bound POE snapshot:\n```bash\n%s\n```",
		NextStepsDefault:        "1. Immediately revoke and rotate all live / retest_verified keys, tokens, and weak credentials.\n2. Triage and restrict public exposure for P0/P1 high-priority assets (AI/admin panels/data stores/identity portals) under Assets -> Attack surface.\n3. After remediation, click \"Verify now\" on each finding or refresh the briefing revision to verify fixes.",
		NextStepsBugBounty:      "1. Submit the report with the full plaintext PoC commands and POE snapshots from each loot card.\n2. To deepen lateral verification or retest, trigger the V2 Funnel or spawn a targeted verification task from Finding Details.",
		BriefingHeaderFmt:       "# %s (Risk: %s · v%d)\n\n",
		ChangeSummaryQuoteFmt:   "> Change summary: %s\n\n",
		LootSectionH2:           "## Usable Loot (Plaintext)\n\n",
		LootTargetLineFmt:       "- **Target**: `%s`\n",
		LootQuotaLineFmt:        "- **Quota / Value**: %s\n",
		LootSecretLineFmt:       "- **Plaintext Credential**:\n```text\n%s\n```\n",
		LootCapabilityLineFmt:   "- **Capability & Notes**: %s\n",
		LootProofLineFmt:        "- **Verified Proof**: %s\n",
		LootVerifyCmdLineFmt:    "- **Verify Command**:\n```bash\n%s\n```\n",
		WhatIsItH2:              "What Is It",
		WhatCanItDoH2:           "What Can It Do",
		HowToUseH2:              "How to Verify & Use",
		NextStepsH2:             "Next Steps",
		DeltaZeroLabel:          "no change",
		VNChangeSummaryFmt:      "v%d · %d loot item(s) (%s vs previous), %d active finding(s)",
		V1ChangeSummaryFmt:      "v1 · Initial briefing (%d loot item(s), %d active finding(s))",
		NoProofTrafficBound:     "no proof traffic bound",
		LiveKeyConfirmedFmt:     "",
		VerifyStatusLabels:      map[string]string{"retest_verified": "retest_verified", "limited_usable": "limited_usable", "observed_usable": "observed_usable", "unverified": "unverified", "invalid": "invalid"},
		AudienceLabels:          map[string]string{"bug_bounty": "bug_bounty", "blue_team": "blue_team", "executive": "executive"},
	},
	lang.ZhCN: {
		FindingFallbackTitle:    "漏洞 #%d",
		FindingSummaryH3:        "### 摘要\n\n",
		RawEvidenceH3:           "### 原始证据\n\n",
		AutoVerifH3:             "### 自动化验证（V2 漏斗）\n\n",
		AutoVerifLineFmt:        "- **验证器**: `%s` (`stage=%d`, `verdict=%s`, `liveness=%s`, `tier=%s`)\n- **请求摘要**: `%s`\n- **响应状态**: `%d`\n- **判定结果**: %s\n\n",
		POESnapshotsH3:          "### 执行证明（POE）流量快照\n\n",
		SnapshotStatusLabel:     "HTTP %d",
		ExecImpactFmt:           "风险等级 **%s**（CVSS %.1f，价值分级 %s）。已确认的暴露面可能直接导致面向公网基础设施的未授权访问、凭据/配额滥用或数据泄露。",
		BlueImpactFmt:           "SOC/蓝队分诊优先级 **%s**（CVSS `%s`，%.1f）。请立即检索 WAF、API 网关及上游服务商审计日志中匹配上述 POE 端点的异常调用，并轮换受影响凭据。",
		BountyImpactFmt:         "**严重程度**: %s（`%s`，评分 %.1f）· **PoE 等级**: %d\n\n%s",
		RemediationBaseFmt:      "- 收敛网络访问边界，强制执行强身份认证与细粒度授权校验。\n- 立即吊销并轮换所有暴露的密钥或令牌，并审计下游服务调用日志。\n- 修复后通过 SAFEGUARD V2 漏斗（`POST /api/findings/%d/verify`）重新验证整改效果。",
		RemediationBlueExtra:    "\n- 在 SIEM 中为相关异常请求特征补充告警规则，并排查是否存在持久化后门。",
		FindingDocFmt:           "# %s\n\n- **受众视角**: %s\n- **严重程度**: %s (%.1f `%s`)\n- **漏斗结论**: %s\n\n## 复现步骤与 POE 证据\n\n%s## 危害影响\n\n%s\n\n## 修复建议\n\n%s\n",
		SingleChangeSummary:     "v1 · 基于单漏洞 POE 证据生成",
		TaskBriefingTitleFmt:    "%s · 战利品与行动简报",
		CompanyBriefingTitleFmt: "公司 #%d 攻击面战果简报",
		GlobalBriefingTitle:     "全局可用战利品与实战简报",
		WhatIsItActiveFmt:       "本次共分析 **%d** 项活跃安全发现（覆盖 **%d** 个资产，其中高危攻击面资产 **%d** 个），共沉淀 **%d** 条高价值可利用战利品（已实测活性可用 **%d** 条、配额受限 **%d** 条、待复测/观察可用 **%d** 条）。",
		WhatIsItEmptyFmt:        "当前范围内共追踪 **%d** 个资产（高优先级 **%d** 个），暂未产生待汇报的活跃漏洞或已验证可用战利品。",
		WhatCanItDoDefault:      "已沉淀的明文凭证、管理入口或接口暴露可直接用于验证权限边界与下游依赖访问范围；请优先核对 P0/P1 实测活体条目。",
		WhatCanItDoHigh:         "存在高风险可直接利用条目，可能造成未授权后台访问、云/模型 API 配额滥用或核心业务数据读取。",
		HowToUseDefault:         "可直接使用上方每条战利品卡片中的「验证/复测命令」进行一键复现，或点击关联漏洞跳转详情页触发 V2 漏斗重新验活。",
		HowToUseCmdFmt:          "优先执行最高优先级验证命令确认当前可用性，随后按 POE 抓包快照逐项加固：\n```bash\n%s\n```",
		NextStepsDefault:        "1. 对实测可用（live / retest_verified）的 Key、Token 与弱口令立即执行吊销与轮换。\n2. 针对 P0/P1 高优先暴露面资产（AI/运维后台/数据存储/认证入口）在「资产 -> 攻击面分类」中逐项排查并关闭公网暴露。\n3. 加固后点击单漏洞「Verify now」或「刷新简报版本」对比整改成效。",
		NextStepsBugBounty:      "1. 使用各战利品卡片中的完整明文 PoC 命令附带 POE 快照提交报告。\n2. 若需进一步深化横向利用或复验，可在「漏洞详情」直接触发 V2 漏斗验活或派生专项核验任务。",
		BriefingHeaderFmt:       "# %s（风险：%s · v%d）\n\n",
		ChangeSummaryQuoteFmt:   "> 变更摘要：%s\n\n",
		LootSectionH2:           "## 可用战利品（明文直出）\n\n",
		LootTargetLineFmt:       "- **目标**: `%s`\n",
		LootQuotaLineFmt:        "- **配额/价值**: %s\n",
		LootSecretLineFmt:       "- **明文凭据**:\n```text\n%s\n```\n",
		LootCapabilityLineFmt:   "- **能力与说明**: %s\n",
		LootProofLineFmt:        "- **实测证据**: %s\n",
		LootVerifyCmdLineFmt:    "- **验证命令**:\n```bash\n%s\n```\n",
		WhatIsItH2:              "这是什么",
		WhatCanItDoH2:           "能做什么",
		HowToUseH2:              "怎么验证与使用",
		NextStepsH2:             "下一步建议",
		DeltaZeroLabel:          "无增减",
		VNChangeSummaryFmt:      "v%d · 战利品 %d 项（较上版 %s），活跃发现 %d 项",
		V1ChangeSummaryFmt:      "v1 · 首次生成简报（战利品 %d 项，活跃发现 %d 项）",
		NoProofTrafficBound:     "未绑定流量证据",
		LiveKeyConfirmedFmt:     "已实测确认有效：%s",
		VerifyStatusLabels:      map[string]string{"retest_verified": "已复测可用", "limited_usable": "配额受限", "observed_usable": "观察可用", "unverified": "待验证", "invalid": "已失效"},
		AudienceLabels:          map[string]string{"bug_bounty": "漏洞赏金", "blue_team": "蓝队防守", "executive": "管理层摘要"},
	},
	lang.ZhTW: {
		FindingFallbackTitle:    "弱點 #%d",
		FindingSummaryH3:        "### 摘要\n\n",
		RawEvidenceH3:           "### 原始證據\n\n",
		AutoVerifH3:             "### 自動化驗證（V2 漏斗）\n\n",
		AutoVerifLineFmt:        "- **驗證器**: `%s` (`stage=%d`, `verdict=%s`, `liveness=%s`, `tier=%s`)\n- **請求摘要**: `%s`\n- **回應狀態**: `%d`\n- **判定結果**: %s\n\n",
		POESnapshotsH3:          "### 執行證明（POE）流量快照\n\n",
		SnapshotStatusLabel:     "HTTP %d",
		ExecImpactFmt:           "風險等級 **%s**（CVSS %.1f，價值分級 %s）。已確認的暴露面可能直接導致對外基礎設施遭未授權存取、憑證/配額濫用或資料外洩。",
		BlueImpactFmt:           "SOC/藍隊分診優先級 **%s**（CVSS `%s`，%.1f）。請立即檢索 WAF、API 閘道與供應商稽核日誌中符合上述 POE 端點的異常呼叫，並輪換受影響憑證。",
		BountyImpactFmt:         "**嚴重程度**: %s（`%s`，評分 %.1f）· **PoE 等級**: %d\n\n%s",
		RemediationBaseFmt:      "- 限縮網路存取邊界，強制執行強身份驗證與授權檢查。\n- 立即撤銷並輪換所有暴露的金鑰或權杖，並稽核下游服務日誌。\n- 修復後透過 SAFEGUARD V2 漏斗（`POST /api/findings/%d/verify`）重新驗證修復結果。",
		RemediationBlueExtra:    "\n- 在 SIEM 中為相關異常請求特徵建立偵測規則，並確認未遺留持久化後門。",
		FindingDocFmt:           "# %s\n\n- **受眾視角**: %s\n- **嚴重程度**: %s (%.1f `%s`)\n- **漏斗結論**: %s\n\n## 重現步驟與 POE 證據\n\n%s## 危害影響\n\n%s\n\n## 修復建議\n\n%s\n",
		SingleChangeSummary:     "v1 · 基於單一弱點 POE 證據產生",
		TaskBriefingTitleFmt:    "%s · 戰利品與行動簡報",
		CompanyBriefingTitleFmt: "公司 #%d 攻擊面戰果簡報",
		GlobalBriefingTitle:     "全域可用戰利品與實戰簡報",
		WhatIsItActiveFmt:       "本次共分析 **%d** 項活躍安全發現（涵蓋 **%d** 項資產，其中高風險攻擊面資產 **%d** 項），共沉澱 **%d** 條高價值可利用戰利品（已實測可用 **%d** 條、配額受限 **%d** 條、待複測/觀察可用 **%d** 條）。",
		WhatIsItEmptyFmt:        "目前範圍內共追蹤 **%d** 項資產（高優先級 **%d** 項），暫無待回報的活躍弱點或已驗證可用戰利品。",
		WhatCanItDoDefault:      "已沉澱的明文憑證、管理入口或介面暴露可直接用於驗證權限邊界與下游依賴存取範圍；請優先核對 P0/P1 實測活體項目。",
		WhatCanItDoHigh:         "存在高風險可直接利用項目，可能造成未授權後台存取、雲端/模型 API 配額濫用或核心業務資料讀取。",
		HowToUseDefault:         "可直接使用上方每張戰利品卡片中的「驗證/複測指令」一鍵重現，或點擊關聯弱點跳轉詳情頁觸發 V2 漏斗重新驗活。",
		HowToUseCmdFmt:          "優先執行最高優先級驗證指令確認目前可用性，隨後依 POE 封包快照逐項加固：\n```bash\n%s\n```",
		NextStepsDefault:        "1. 對實測可用（live / retest_verified）的 Key、Token 與弱口令立即撤銷與輪換。\n2. 針對 P0/P1 高優先暴露面資產在「資產 -> 攻擊面分類」中逐項排查並關閉公網暴露。\n3. 加固後點擊單一弱點「Verify now」或「重新整理簡報版本」對比修復成效。",
		NextStepsBugBounty:      "1. 使用各戰利品卡片中的完整明文 PoC 指令搭配 POE 快照提交報告。\n2. 如需進一步深化橫向利用或複驗，可在「弱點詳情」觸發 V2 漏斗驗活或建立專項核驗任務。",
		BriefingHeaderFmt:       "# %s（風險：%s · v%d）\n\n",
		ChangeSummaryQuoteFmt:   "> 變更摘要：%s\n\n",
		LootSectionH2:           "## 可用戰利品（明文直出）\n\n",
		LootTargetLineFmt:       "- **目標**: `%s`\n",
		LootQuotaLineFmt:        "- **配額/價值**: %s\n",
		LootSecretLineFmt:       "- **明文憑證**:\n```text\n%s\n```\n",
		LootCapabilityLineFmt:   "- **能力與說明**: %s\n",
		LootProofLineFmt:        "- **實測證據**: %s\n",
		LootVerifyCmdLineFmt:    "- **驗證指令**:\n```bash\n%s\n```\n",
		WhatIsItH2:              "這是什麼",
		WhatCanItDoH2:           "能做什麼",
		HowToUseH2:              "如何驗證與使用",
		NextStepsH2:             "下一步建議",
		DeltaZeroLabel:          "無增減",
		VNChangeSummaryFmt:      "v%d · 戰利品 %d 項（較前版 %s），活躍發現 %d 項",
		V1ChangeSummaryFmt:      "v1 · 首次產生簡報（戰利品 %d 項，活躍發現 %d 項）",
		NoProofTrafficBound:     "未綁定流量證據",
		LiveKeyConfirmedFmt:     "已實測確認有效：%s",
		VerifyStatusLabels:      map[string]string{"retest_verified": "已複測可用", "limited_usable": "配額受限", "observed_usable": "觀察可用", "unverified": "待驗證", "invalid": "已失效"},
		AudienceLabels:          map[string]string{"bug_bounty": "漏洞賞金", "blue_team": "藍隊防守", "executive": "管理層摘要"},
	},
	lang.JA: {
		FindingFallbackTitle:    "検出事項 #%d",
		FindingSummaryH3:        "### 概要\n\n",
		RawEvidenceH3:           "### 生の証跡\n\n",
		AutoVerifH3:             "### 自動検証（V2 ファネル）\n\n",
		AutoVerifLineFmt:        "- **検証器**: `%s` (`stage=%d`, `verdict=%s`, `liveness=%s`, `tier=%s`)\n- **リクエスト**: `%s`\n- **レスポンスコード**: `%d`\n- **結果**: %s\n\n",
		POESnapshotsH3:          "### 実行証明（POE）トラフィックスナップショット\n\n",
		SnapshotStatusLabel:     "HTTP %d",
		ExecImpactFmt:           "深刻度 **%s**（CVSS %.1f、Tier %s）。外部公開資産における不正アクセス、認証情報・クォータの悪用、情報漏洩リスクが確認されました。",
		BlueImpactFmt:           "SOC/ブルーチーム対応優先度 **%s**（CVSS `%s`、%.1f）。上記 POE エンドポイントへの異常呼び出しを WAF・API ゲートウェイ・監査ログで調査し、該当シークレットを直ちにローテーションしてください。",
		BountyImpactFmt:         "**深刻度**: %s（`%s`、スコア %.1f）· **PoE レベル**: %d\n\n%s",
		RemediationBaseFmt:      "- 境界でのネットワークアクセス制御、強固な認証および認可チェックを徹底してください。\n- 露出した認証情報やトークンを直ちに失効・更新し、下流プロバイダの監査ログを確認してください。\n- 修正後に SAFEGUARD V2 ファネル（`POST /api/findings/%d/verify`）で再検証してください。",
		RemediationBlueExtra:    "\n- 該当リクエストシグネチャに対する SIEM 検知ルールを追加し、永続化バックドアがないか確認してください。",
		FindingDocFmt:           "# %s\n\n- **対象読者**: %s\n- **深刻度**: %s (%.1f `%s`)\n- **ファネル判定**: %s\n\n## 再現手順と POE\n\n%s## 影響\n\n%s\n\n## 対策\n\n%s\n",
		SingleChangeSummary:     "v1 · 単一検出事項の POE 証跡から生成",
		TaskBriefingTitleFmt:    "%s · 獲得成果・行動ブリーフィング",
		CompanyBriefingTitleFmt: "企業 #%d 攻撃面ブリーフィング",
		GlobalBriefingTitle:     "全体 有効成果・実戦ブリーフィング",
		WhatIsItActiveFmt:       "**%d** 件の有効な検出事項（**%d** 件の資産、うち高リスク攻撃面資産 **%d** 件）を分析し、**%d** 件の高価値成果物（再検証済み有効 **%d** 件、クォータ制限 **%d** 件、未再検証/観測済み **%d** 件）を抽出しました。",
		WhatIsItEmptyFmt:        "対象範囲内で **%d** 件の資産（高優先度 **%d** 件）を追跡中ですが、報告対象の有効な検出事項や検証済み成果物はまだありません。",
		WhatCanItDoDefault:      "取得した平文認証情報や管理入口・公開 API により権限境界や下流アクセス範囲を直接検証できます。P0/P1 の有効項目から優先して確認してください。",
		WhatCanItDoHigh:         "直接悪用可能な高リスク項目が存在し、管理画面への不正アクセス、クラウド/LLM API クォータ悪用、機微データ読み取りにつながる恐れがあります。",
		HowToUseDefault:         "各成果カードの「検証コマンド」を実行して再現するか、関連検出事項の詳細ページから V2 ファネル検証を再実行してください。",
		HowToUseCmdFmt:          "最優先の検証コマンドを実行して現在の有効性を確認し、POE スナップショット単位で対策を進めてください：\n```bash\n%s\n```",
		NextStepsDefault:        "1. 有効確認済み（live / retest_verified）のキー、トークン、脆弱な認証情報を直ちに失効・更新する。\n2. 資産 -> 攻撃面分類で P0/P1 高優先資産の外部公開を順次確認・制限する。\n3. 対策後、各検出事項の「Verify now」またはブリーフィング更新で改善を確認する。",
		NextStepsBugBounty:      "1. 各成果カードの平文 PoC コマンドと POE スナップショットを添えてレポートを提出する。\n2. さらなる横展開検証や再テストには、検出詳細から V2 ファネルまたは個別検証タスクを実行する。",
		BriefingHeaderFmt:       "# %s（リスク: %s · v%d）\n\n",
		ChangeSummaryQuoteFmt:   "> 変更概要: %s\n\n",
		LootSectionH2:           "## 有効な成果物（平文）\n\n",
		LootTargetLineFmt:       "- **対象**: `%s`\n",
		LootQuotaLineFmt:        "- **クォータ/価値**: %s\n",
		LootSecretLineFmt:       "- **平文認証情報**:\n```text\n%s\n```\n",
		LootCapabilityLineFmt:   "- **能力・説明**: %s\n",
		LootProofLineFmt:        "- **実測証跡**: %s\n",
		LootVerifyCmdLineFmt:    "- **検証コマンド**:\n```bash\n%s\n```\n",
		WhatIsItH2:              "概要（これは何か）",
		WhatCanItDoH2:           "影響（何ができるか）",
		HowToUseH2:              "検証と利用方法",
		NextStepsH2:             "次のアクション",
		DeltaZeroLabel:          "増減なし",
		VNChangeSummaryFmt:      "v%d · 成果物 %d 件（前回比 %s）、有効検出 %d 件",
		V1ChangeSummaryFmt:      "v1 · 初回ブリーフィング（成果物 %d 件、有効検出 %d 件）",
		NoProofTrafficBound:     "証跡トラフィック未紐付け",
		LiveKeyConfirmedFmt:     "実測により有効性を確認：%s",
		VerifyStatusLabels:      map[string]string{"retest_verified": "再検証済み有効", "limited_usable": "クォータ制限", "observed_usable": "観測済み有効", "unverified": "未検証", "invalid": "無効"},
		AudienceLabels:          map[string]string{"bug_bounty": "バグバウンティ", "blue_team": "ブルーチーム", "executive": "経営層向け"},
	},
	lang.KO: {
		FindingFallbackTitle:    "취약점 #%d",
		FindingSummaryH3:        "### 요약\n\n",
		RawEvidenceH3:           "### 원본 증거\n\n",
		AutoVerifH3:             "### 자동 검증 (V2 퍼널)\n\n",
		AutoVerifLineFmt:        "- **검증기**: `%s` (`stage=%d`, `verdict=%s`, `liveness=%s`, `tier=%s`)\n- **요청**: `%s`\n- **응답 상태**: `%d`\n- **결과**: %s\n\n",
		POESnapshotsH3:          "### 실행 증명 (POE) 트래픽 스냅샷\n\n",
		SnapshotStatusLabel:     "HTTP %d",
		ExecImpactFmt:           "심각도 **%s** (CVSS %.1f, 등급 %s). 확인된 노출로 인해 외부 노출 인프라에 대한 무단 접근, 자격 증명/할당량 남용 또는 데이터 유출 위험이 존재합니다.",
		BlueImpactFmt:           "SOC/블루팀 트리아지 우선순위 **%s** (CVSS `%s`, %.1f). 위 POE 엔드포인트와 일치하는 비정상 호출을 WAF, API 게이트웨이 및 공급자 감사 로그에서 조회하고 노출된 시크릿을 즉시 교체하세요.",
		BountyImpactFmt:         "**심각도**: %s (`%s`, 점수 %.1f) · **PoE 등급**: %d\n\n%s",
		RemediationBaseFmt:      "- 경계에서 네트워크 접근을 제한하고 강력한 인증 및 권한 부여 검사를 적용하세요.\n- 노출된 모든 자격 증명이나 토큰을 즉시 폐기·교체하고 하위 공급자 로그를 감사하세요.\n- 조치 후 SAFEGUARD V2 퍼널(`POST /api/findings/%d/verify`)로 재검증하세요.",
		RemediationBlueExtra:    "\n- 해당 요청 시그니처에 대한 SIEM 탐지 규칙을 추가하고 지속성 백도어 여부를 확인하세요.",
		FindingDocFmt:           "# %s\n\n- **대상 독자**: %s\n- **심각도**: %s (%.1f `%s`)\n- **퍼널 판정**: %s\n\n## 재현 및 POE\n\n%s## 영향\n\n%s\n\n## 조치 방안\n\n%s\n",
		SingleChangeSummary:     "v1 · 단일 취약점 POE 증거 기반 생성",
		TaskBriefingTitleFmt:    "%s · 확보 자산 및 조치 브리핑",
		CompanyBriefingTitleFmt: "회사 #%d 공격 표면 브리핑",
		GlobalBriefingTitle:     "전체 유효 전리품 및 실전 브리핑",
		WhatIsItActiveFmt:       "**%d**개 활성 취약점(**%d**개 자산, 고위험 공격 표면 자산 **%d**개)을 분석하여 **%d**개 고가치 전리품(재검증 활성 **%d**개, 할당량 제한 **%d**개, 관찰/검증 대기 **%d**개)을 도출했습니다.",
		WhatIsItEmptyFmt:        "범위 내 **%d**개 자산(고우선순위 **%d**개)을 추적 중이며 아직 보고할 활성 취약점이나 검증된 전리품이 없습니다.",
		WhatCanItDoDefault:      "확보된 평문 자격 증명, 관리자 진입점 또는 노출 인터페이스를 통해 권한 경계와 하위 접근 범위를 직접 검증할 수 있습니다. P0/P1 활성 항목부터 확인하세요.",
		WhatCanItDoHigh:         "직접 악용 가능한 고위험 항목이 존재하여 무단 관리자 접근, 클라우드/LLM API 할당량 남용 또는 핵심 데이터 조회로 이어질 수 있습니다.",
		HowToUseDefault:         "위 각 전리품 카드의 검증/재테스트 명령을 실행해 즉시 재현하거나, 연결된 취약점 상세 페이지에서 V2 퍼널 검증을 다시 실행하세요.",
		HowToUseCmdFmt:          "최우선 검증 명령을 먼저 실행해 현재 유효성을 확인한 뒤 POE 스냅샷별로 조치를 진행하세요:\n```bash\n%s\n```",
		NextStepsDefault:        "1. 실측 활성(live / retest_verified) 키, 토큰 및 취약한 비밀번호를 즉시 폐기하고 교체하세요.\n2. 자산 -> 공격 표면 분류에서 P0/P1 고우선 노출 자산을 점검하고 외부 노출을 차단하세요.\n3. 조치 후 각 취약점의 'Verify now' 또는 브리핑 새로고침으로 개선 결과를 확인하세요.",
		NextStepsBugBounty:      "1. 각 전리품 카드의 전체 평문 PoC 명령과 POE 스냅샷을 첨부해 보고서를 제출하세요.\n2. 추가 횡적 검증이나 재테스트가 필요하면 취약점 상세에서 V2 퍼널을 실행하거나 전용 검증 작업을 생성하세요.",
		BriefingHeaderFmt:       "# %s (위험도: %s · v%d)\n\n",
		ChangeSummaryQuoteFmt:   "> 변경 요약: %s\n\n",
		LootSectionH2:           "## 확보된 전리품 (평문)\n\n",
		LootTargetLineFmt:       "- **대상**: `%s`\n",
		LootQuotaLineFmt:        "- **할당량/가치**: %s\n",
		LootSecretLineFmt:       "- **평문 자격 증명**:\n```text\n%s\n```\n",
		LootCapabilityLineFmt:   "- **기능 및 설명**: %s\n",
		LootProofLineFmt:        "- **검증 증거**: %s\n",
		LootVerifyCmdLineFmt:    "- **검증 명령**:\n```bash\n%s\n```\n",
		WhatIsItH2:              "무엇인가",
		WhatCanItDoH2:           "무엇을 할 수 있는가",
		HowToUseH2:              "검증 및 활용 방법",
		NextStepsH2:             "다음 단계",
		DeltaZeroLabel:          "변동 없음",
		VNChangeSummaryFmt:      "v%d · 전리품 %d건(이전 대비 %s), 활성 취약점 %d건",
		V1ChangeSummaryFmt:      "v1 · 최초 브리핑 생성(전리품 %d건, 활성 취약점 %d건)",
		NoProofTrafficBound:     "바인딩된 증적 트래픽 없음",
		LiveKeyConfirmedFmt:     "실측을 통해 유효성 확인: %s",
		VerifyStatusLabels:      map[string]string{"retest_verified": "재검증 활성", "limited_usable": "할당량 제한", "observed_usable": "관찰됨(유효)", "unverified": "미검증", "invalid": "무효"},
		AudienceLabels:          map[string]string{"bug_bounty": "버그 바운티", "blue_team": "블루팀", "executive": "경영진 요약"},
	},
	lang.TR: {
		FindingFallbackTitle:    "Bulgu #%d",
		FindingSummaryH3:        "### Özet\n\n",
		RawEvidenceH3:           "### Ham Kanıt\n\n",
		AutoVerifH3:             "### Otomatik Doğrulama (V2 Hunisi)\n\n",
		AutoVerifLineFmt:        "- **Doğrulayıcı**: `%s` (`stage=%d`, `verdict=%s`, `liveness=%s`, `tier=%s`)\n- **İstek**: `%s`\n- **Yanıt Kodu**: `%d`\n- **Sonuç**: %s\n\n",
		POESnapshotsH3:          "### Yürütme Kanıtı (POE) Trafik Anlık Görüntüleri\n\n",
		SnapshotStatusLabel:     "HTTP %d",
		ExecImpactFmt:           "Önem **%s** (CVSS %.1f, Seviye %s). Doğrulanan maruziyet, internete açık altyapıda doğrudan yetkisiz erişim, kimlik bilgisi/kota suistimali veya veri sızıntısı riski oluşturmaktadır.",
		BlueImpactFmt:           "SOC/Mavi Takım önceliği **%s** (CVSS `%s`, %.1f). Yukarıdaki bağlı POE uç noktalarıyla eşleşen olağandışı çağrılar için WAF, API ağ geçidi ve sağlayıcı denetim günlüklerini tarayın ve etkilenen gizli bilgileri hemen yenileyin.",
		BountyImpactFmt:         "**Önem**: %s (`%s`, puan %.1f) · **PoE Seviyesi**: %d\n\n%s",
		RemediationBaseFmt:      "- Ağ erişimini kısıtlayın ve sınırda güçlü kimlik doğrulama ile yetkilendirme denetimleri uygulayın.\n- Açığa çıkan tüm kimlik bilgilerini veya belirteçleri derhal iptal edip yenileyin ve alt sağlayıcı günlüklerini denetleyin.\n- Düzeltmeyi doğrulamak için SAFEGUARD V2 Hunisi (`POST /api/findings/%d/verify`) ile yeniden doğrulama çalıştırın.",
		RemediationBlueExtra:    "\n- İlgili istek imzaları için SIEM algılama kuralları ekleyin ve kalıcı arka kapı kalmadığını doğrulayın.",
		FindingDocFmt:           "# %s\n\n- **Hedef Kitle**: %s\n- **Önem**: %s (%.1f `%s`)\n- **Huni Kararı**: %s\n\n## Yeniden Üretme ve POE\n\n%s## Etki\n\n%s\n\n## Düzeltme\n\n%s\n",
		SingleChangeSummary:     "v1 · Tek bulgu POE kanıtlarından oluşturuldu",
		TaskBriefingTitleFmt:    "%s · Ganimet ve Eylem Özeti",
		CompanyBriefingTitleFmt: "Şirket #%d Saldırı Yüzeyi Özeti",
		GlobalBriefingTitle:     "Genel Kullanılabilir Ganimet ve Eylem Özeti",
		WhatIsItActiveFmt:       "**%d** varlık (**%d** yüksek riskli saldırı yüzeyi varlığı) genelinde **%d** etkin bulgu analiz edildi; **%d** yüksek değerli ganimet öğesi çıkarıldı (**%d** yeniden testle canlı doğrulandı, **%d** kota sınırlı, **%d** gözlemlendi/doğrulama bekliyor).",
		WhatIsItEmptyFmt:        "Kapsamda **%d** varlık (**%d** yüksek öncelikli) izleniyor; henüz raporlanacak etkin bulgu veya doğrulanmış ganimet yok.",
		WhatCanItDoDefault:      "Elde edilen düz metin kimlik bilgileri, yönetici girişleri veya açık arayüzler yetki sınırlarını doğrulamak için doğrudan kullanılabilir; önce P0/P1 canlı öğeleri inceleyin.",
		WhatCanItDoHigh:         "Yetkisiz yönetici erişimi, bulut/LLM API kota suistimali veya kritik iş verisi okumasına yol açabilecek doğrudan sömürülebilir yüksek riskli öğeler mevcut.",
		HowToUseDefault:         "Doğrudan yeniden üretmek için yukarıdaki her ganimet kartındaki doğrulama komutunu çalıştırın veya bağlı bulgu ayrıntısından V2 Hunisi doğrulamasını tetikleyin.",
		HowToUseCmdFmt:          "Canlı durumu onaylamak için önce en yüksek öncelikli doğrulama komutunu çalıştırın, ardından bağlı her POE görüntüsünü iyileştirin:\n```bash\n%s\n```",
		NextStepsDefault:        "1. Tüm canlı (live / retest_verified) anahtarları, belirteçleri ve zayıf parolaları derhal iptal edip yenileyin.\n2. Varlıklar -> Saldırı yüzeyi altında P0/P1 yüksek öncelikli varlıkların genel erişimini kısıtlayın.\n3. İyileştirme sonrası her bulguda 'Verify now' ile doğrulayın veya özeti yenileyin.",
		NextStepsBugBounty:      "1. Her ganimet kartındaki tam düz metin PoC komutları ve POE görüntüleriyle raporu gönderin.\n2. İleri doğrulama için Bulgu Ayrıntılarından V2 Hunisini çalıştırın veya hedefli doğrulama görevi başlatın.",
		BriefingHeaderFmt:       "# %s (Risk: %s · v%d)\n\n",
		ChangeSummaryQuoteFmt:   "> Değişiklik özeti: %s\n\n",
		LootSectionH2:           "## Kullanılabilir Ganimet (Düz Metin)\n\n",
		LootTargetLineFmt:       "- **Hedef**: `%s`\n",
		LootQuotaLineFmt:        "- **Kota / Değer**: %s\n",
		LootSecretLineFmt:       "- **Düz Metin Kimlik Bilgisi**:\n```text\n%s\n```\n",
		LootCapabilityLineFmt:   "- **Yetenek ve Açıklama**: %s\n",
		LootProofLineFmt:        "- **Doğrulanan Kanıt**: %s\n",
		LootVerifyCmdLineFmt:    "- **Doğrulama Komutu**:\n```bash\n%s\n```\n",
		WhatIsItH2:              "Nedir",
		WhatCanItDoH2:           "Ne Yapabilir",
		HowToUseH2:              "Nasıl Doğrulanır ve Kullanılır",
		NextStepsH2:             "Sonraki Adımlar",
		DeltaZeroLabel:          "değişiklik yok",
		VNChangeSummaryFmt:      "v%d · %d ganimet öğesi (öncekine göre %s), %d etkin bulgu",
		V1ChangeSummaryFmt:      "v1 · İlk özet (%d ganimet öğesi, %d etkin bulgu)",
		NoProofTrafficBound:     "bağlı kanıt trafiği yok",
		LiveKeyConfirmedFmt:     "Canlı olarak doğrulandı: %s",
		VerifyStatusLabels:      map[string]string{"retest_verified": "yeniden doğrulandı", "limited_usable": "kota sınırlı", "observed_usable": "gözlemlenen kullanılabilir", "unverified": "doğrulanmadı", "invalid": "geçersiz"},
		AudienceLabels:          map[string]string{"bug_bounty": "Bug Bounty", "blue_team": "Mavi Takım", "executive": "Yönetici Özeti"},
	},
	lang.FR: {
		FindingFallbackTitle:    "Constat #%d",
		FindingSummaryH3:        "### Résumé\n\n",
		RawEvidenceH3:           "### Preuve brute\n\n",
		AutoVerifH3:             "### Vérification automatisée (Entonnoir V2)\n\n",
		AutoVerifLineFmt:        "- **Vérificateur**: `%s` (`stage=%d`, `verdict=%s`, `liveness=%s`, `tier=%s`)\n- **Requête**: `%s`\n- **Code de réponse**: `%d`\n- **Résultat**: %s\n\n",
		POESnapshotsH3:          "### Captures réseau de preuve d'exécution (POE)\n\n",
		SnapshotStatusLabel:     "HTTP %d",
		ExecImpactFmt:           "Gravité **%s** (CVSS %.1f, Niveau %s). L'exposition confirmée présente un risque direct d'accès non autorisé, d'abus d'identifiants/quotas ou d'exfiltration de données sur l'infrastructure exposée.",
		BlueImpactFmt:           "Priorité de tri SOC/Blue-Team **%s** (CVSS `%s`, %.1f). Recherchez dans les journaux WAF, passerelle API et fournisseur les appels anormaux correspondant aux points POE ci-dessus et renouvelez immédiatement les secrets exposés.",
		BountyImpactFmt:         "**Gravité**: %s (`%s`, score %.1f) · **Niveau PoE**: %d\n\n%s",
		RemediationBaseFmt:      "- Restreignez l'accès réseau et appliquez une authentification ainsi qu'un contrôle d'autorisation stricts.\n- Révoquez et renouvelez immédiatement les secrets ou jetons exposés et auditez les journaux des fournisseurs en aval.\n- Relancez la vérification via l'entonnoir SAFEGUARD V2 (`POST /api/findings/%d/verify`) pour confirmer la correction.",
		RemediationBlueExtra:    "\n- Ajoutez des règles de détection SIEM pour ces signatures de requête et vérifiez l'absence de porte dérobée persistante.",
		FindingDocFmt:           "# %s\n\n- **Public**: %s\n- **Gravité**: %s (%.1f `%s`)\n- **Verdict entonnoir**: %s\n\n## Reproduction & POE\n\n%s## Impact\n\n%s\n\n## Remédiation\n\n%s\n",
		SingleChangeSummary:     "v1 · Généré à partir des preuves POE d'un constat unique",
		TaskBriefingTitleFmt:    "%s · Synthèse butin & actions",
		CompanyBriefingTitleFmt: "Entreprise #%d · Synthèse de surface d'attaque",
		GlobalBriefingTitle:     "Synthèse globale du butin exploitable",
		WhatIsItActiveFmt:       "**%d** constats actifs analysés sur **%d** actifs (**%d** à haut risque), extrayant **%d** éléments de butin à forte valeur (**%d** actifs revérifiés, **%d** limités en quota, **%d** observés/en attente).",
		WhatIsItEmptyFmt:        "**%d** actifs suivis dans le périmètre (**%d** haute priorité) ; aucun constat actif ni butin vérifié pour le moment.",
		WhatCanItDoDefault:      "Les identifiants en clair, portails d'administration ou interfaces exposées peuvent servir directement à valider les frontières de privilèges ; examinez d'abord les éléments actifs P0/P1.",
		WhatCanItDoHigh:         "Des éléments critiques directement exploitables exposent à un accès administratif non autorisé, un abus de quota cloud/LLM ou la lecture de données sensibles.",
		HowToUseDefault:         "Exécutez la commande de vérification affichée sur chaque carte de butin ci-dessus ou relancez la vérification V2 depuis la fiche du constat.",
		HowToUseCmdFmt:          "Exécutez d'abord la commande de vérification la plus prioritaire pour confirmer la validité actuelle, puis corrigez chaque capture POE :\n```bash\n%s\n```",
		NextStepsDefault:        "1. Révoquez et renouvelez immédiatement toutes les clés, jetons et identifiants faibles actifs (live / retest_verified).\n2. Triez et restreignez l'exposition publique des actifs P0/P1 dans Actifs -> Surface d'attaque.\n3. Après correction, cliquez sur « Verify now » ou actualisez la révision de synthèse.",
		NextStepsBugBounty:      "1. Soumettez le rapport avec les commandes PoC en clair complètes et les captures POE de chaque carte.\n2. Pour approfondir ou retester, déclenchez l'entonnoir V2 ou lancez une tâche ciblée depuis les détails du constat.",
		BriefingHeaderFmt:       "# %s (Risque : %s · v%d)\n\n",
		ChangeSummaryQuoteFmt:   "> Résumé des modifications : %s\n\n",
		LootSectionH2:           "## Butin exploitable (en clair)\n\n",
		LootTargetLineFmt:       "- **Cible**: `%s`\n",
		LootQuotaLineFmt:        "- **Quota / Valeur**: %s\n",
		LootSecretLineFmt:       "- **Identifiant en clair**:\n```text\n%s\n```\n",
		LootCapabilityLineFmt:   "- **Capacité & notes**: %s\n",
		LootProofLineFmt:        "- **Preuve vérifiée**: %s\n",
		LootVerifyCmdLineFmt:    "- **Commande de vérification**:\n```bash\n%s\n```\n",
		WhatIsItH2:              "Ce que c'est",
		WhatCanItDoH2:           "Ce que cela permet",
		HowToUseH2:              "Comment vérifier et utiliser",
		NextStepsH2:             "Prochaines étapes",
		DeltaZeroLabel:          "aucun changement",
		VNChangeSummaryFmt:      "v%d · %d élément(s) de butin (%s vs précédent), %d constat(s) actif(s)",
		V1ChangeSummaryFmt:      "v1 · Synthèse initiale (%d élément(s) de butin, %d constat(s) actif(s))",
		NoProofTrafficBound:     "aucun trafic de preuve lié",
		LiveKeyConfirmedFmt:     "Confirmé actif en direct : %s",
		VerifyStatusLabels:      map[string]string{"retest_verified": "revérifié actif", "limited_usable": "quota limité", "observed_usable": "observé utilisable", "unverified": "non vérifié", "invalid": "invalide"},
		AudienceLabels:          map[string]string{"bug_bounty": "Bug Bounty", "blue_team": "Blue Team", "executive": "Direction"},
	},
	lang.PtBR: {
		FindingFallbackTitle:    "Achado #%d",
		FindingSummaryH3:        "### Resumo\n\n",
		RawEvidenceH3:           "### Evidência Bruta\n\n",
		AutoVerifH3:             "### Verificação Automatizada (Funil V2)\n\n",
		AutoVerifLineFmt:        "- **Verificador**: `%s` (`stage=%d`, `verdict=%s`, `liveness=%s`, `tier=%s`)\n- **Requisição**: `%s`\n- **Status da Resposta**: `%d`\n- **Resultado**: %s\n\n",
		POESnapshotsH3:          "### Capturas de Tráfego Prova de Execução (POE)\n\n",
		SnapshotStatusLabel:     "HTTP %d",
		ExecImpactFmt:           "Severidade **%s** (CVSS %.1f, Nível %s). A exposição confirmada traz risco direto de acesso não autorizado, abuso de credenciais/cotas ou exfiltração de dados em infraestrutura exposta.",
		BlueImpactFmt:           "Prioridade de triagem SOC/Blue-Team **%s** (CVSS `%s`, %.1f). Busque nos logs de WAF, API gateway e provedores por chamadas anômalas correspondentes aos endpoints POE acima e rotacione os segredos afetados imediatamente.",
		BountyImpactFmt:         "**Severidade**: %s (`%s`, pontuação %.1f) · **Nível PoE**: %d\n\n%s",
		RemediationBaseFmt:      "- Restrinja o acesso de rede e aplique autenticação forte e verificações de autorização no perímetro.\n- Revogue e rotacione imediatamente quaisquer credenciais ou tokens expostos e audite logs de provedores.\n- Execute novamente a verificação via Funil SAFEGUARD V2 (`POST /api/findings/%d/verify`) para confirmar a correção.",
		RemediationBlueExtra:    "\n- Adicione regras de detecção no SIEM para as assinaturas de requisição ofensivas e verifique se não há backdoors persistentes.",
		FindingDocFmt:           "# %s\n\n- **Público**: %s\n- **Severidade**: %s (%.1f `%s`)\n- **Veredicto do Funil**: %s\n\n## Reprodução e POE\n\n%s## Impacto\n\n%s\n\n## Remediação\n\n%s\n",
		SingleChangeSummary:     "v1 · Gerado a partir de evidências POE do achado",
		TaskBriefingTitleFmt:    "%s · Resumo de Espólios e Ação",
		CompanyBriefingTitleFmt: "Empresa #%d · Resumo da Superfície de Ataque",
		GlobalBriefingTitle:     "Resumo Global de Espólios Utilizáveis",
		WhatIsItActiveFmt:       "Analisados **%d** achados ativos em **%d** ativos (**%d** de alto risco), extraindo **%d** itens de alto valor (**%d** verificados ativos, **%d** com cota limitada, **%d** observados/pendentes).",
		WhatIsItEmptyFmt:        "Monitorando **%d** ativos no escopo (**%d** alta prioridade); nenhum achado ativo ou espólio verificado foi produzido ainda.",
		WhatCanItDoDefault:      "Credenciais em texto claro, entradas administrativas ou interfaces expostas podem ser usadas para validar limites de privilégio; revise primeiro os itens ativos P0/P1.",
		WhatCanItDoHigh:         "Há itens de alto risco diretamente exploráveis, podendo causar acesso administrativo não autorizado, abuso de cota cloud/LLM ou leitura de dados sensíveis.",
		HowToUseDefault:         "Execute o comando de verificação exibido em cada cartão de espólio acima ou abra os detalhes do achado para acionar o Funil V2.",
		HowToUseCmdFmt:          "Execute primeiro o comando de verificação mais prioritário para confirmar o status ativo e corrija cada captura POE vinculada:\n```bash\n%s\n```",
		NextStepsDefault:        "1. Revogue e rotacione imediatamente todas as chaves, tokens e credenciais fracas ativos (live / retest_verified).\n2. Avalie e restrinja a exposição pública de ativos P0/P1 em Ativos -> Superfície de ataque.\n3. Após a correção, clique em \"Verify now\" no achado ou atualize o resumo.",
		NextStepsBugBounty:      "1. Envie o relatório com os comandos PoC em texto claro completos e capturas POE de cada cartão.\n2. Para aprofundar a validação lateral ou retestar, execute o Funil V2 nos detalhes do achado.",
		BriefingHeaderFmt:       "# %s (Risco: %s · v%d)\n\n",
		ChangeSummaryQuoteFmt:   "> Resumo de alterações: %s\n\n",
		LootSectionH2:           "## Espólios Utilizáveis (Texto Claro)\n\n",
		LootTargetLineFmt:       "- **Alvo**: `%s`\n",
		LootQuotaLineFmt:        "- **Cota / Valor**: %s\n",
		LootSecretLineFmt:       "- **Credencial em Texto Claro**:\n```text\n%s\n```\n",
		LootCapabilityLineFmt:   "- **Capacidade e Notas**: %s\n",
		LootProofLineFmt:        "- **Prova Verificada**: %s\n",
		LootVerifyCmdLineFmt:    "- **Comando de Verificação**:\n```bash\n%s\n```\n",
		WhatIsItH2:              "O Que É",
		WhatCanItDoH2:           "O Que Pode Fazer",
		HowToUseH2:              "Como Verificar e Usar",
		NextStepsH2:             "Próximos Passos",
		DeltaZeroLabel:          "sem alterações",
		VNChangeSummaryFmt:      "v%d · %d espólio(s) (%s vs anterior), %d achado(s) ativo(s)",
		V1ChangeSummaryFmt:      "v1 · Resumo inicial (%d espólio(s), %d achado(s) ativo(s))",
		NoProofTrafficBound:     "nenhum tráfego de prova vinculado",
		LiveKeyConfirmedFmt:     "Confirmado ativo ao vivo: %s",
		VerifyStatusLabels:      map[string]string{"retest_verified": "reverificado ativo", "limited_usable": "cota limitada", "observed_usable": "observado utilizável", "unverified": "não verificado", "invalid": "inválido"},
		AudienceLabels:          map[string]string{"bug_bounty": "Bug Bounty", "blue_team": "Blue Team", "executive": "Executivo"},
	},
	lang.VI: {
		FindingFallbackTitle:    "Phát hiện #%d",
		FindingSummaryH3:        "### Tóm tắt\n\n",
		RawEvidenceH3:           "### Bằng chứng thô\n\n",
		AutoVerifH3:             "### Xác minh tự động (Phễu V2)\n\n",
		AutoVerifLineFmt:        "- **Bộ xác minh**: `%s` (`stage=%d`, `verdict=%s`, `liveness=%s`, `tier=%s`)\n- **Yêu cầu**: `%s`\n- **Mã phản hồi**: `%d`\n- **Kết quả**: %s\n\n",
		POESnapshotsH3:          "### Ảnh chụp lưu lượng Bằng chứng Thực thi (POE)\n\n",
		SnapshotStatusLabel:     "HTTP %d",
		ExecImpactFmt:           "Mức độ **%s** (CVSS %.1f, Cấp %s). Điểm lộ lọt đã xác nhận gây nguy cơ truy cập trái phép trực tiếp, lạm dụng thông tin xác thực/hạn mức hoặc rò rỉ dữ liệu trên hạ tầng hướng Internet.",
		BlueImpactFmt:           "Ưu tiên phân loại SOC/Blue-Team **%s** (CVSS `%s`, %.1f). Kiểm tra nhật ký WAF, API gateway và nhà cung cấp đối với các lời gọi bất thường khớp với điểm cuối POE trên và xoay vòng bí mật bị ảnh hưởng ngay lập tức.",
		BountyImpactFmt:         "**Mức độ**: %s (`%s`, điểm %.1f) · **Mức PoE**: %d\n\n%s",
		RemediationBaseFmt:      "- Hạn chế truy cập mạng và áp dụng xác thực mạnh cùng kiểm tra phân quyền ở ranh giới.\n- Thu hồi và xoay vòng ngay mọi thông tin xác thực hoặc token bị lộ và kiểm toán nhật ký nhà cung cấp.\n- Chạy lại xác minh qua Phễu SAFEGUARD V2 (`POST /api/findings/%d/verify`) để xác nhận khắc phục.",
		RemediationBlueExtra:    "\n- Thêm quy tắc phát hiện SIEM cho các dấu hiệu yêu cầu vi phạm và xác minh không còn backdoor tồn tại lâu dài.",
		FindingDocFmt:           "# %s\n\n- **Đối tượng**: %s\n- **Mức độ**: %s (%.1f `%s`)\n- **Kết luận phễu**: %s\n\n## Tái hiện & POE\n\n%s## Tác động\n\n%s\n\n## Khắc phục\n\n%s\n",
		SingleChangeSummary:     "v1 · Tạo từ bằng chứng POE của phát hiện đơn lẻ",
		TaskBriefingTitleFmt:    "%s · Bản tin chiến lợi phẩm & hành động",
		CompanyBriefingTitleFmt: "Công ty #%d · Bản tin bề mặt tấn công",
		GlobalBriefingTitle:     "Bản tin chiến lợi phẩm khả dụng toàn cục",
		WhatIsItActiveFmt:       "Đã phân tích **%d** phát hiện đang hoạt động trên **%d** tài sản (**%d** tài sản bề mặt tấn công rủi ro cao), trích xuất **%d** chiến lợi phẩm giá trị cao (**%d** đã kiểm thử lại còn sống, **%d** giới hạn hạn mức, **%d** đã quan sát/chờ kiểm thử).",
		WhatIsItEmptyFmt:        "Đang theo dõi **%d** tài sản trong phạm vi (**%d** ưu tiên cao); chưa có phát hiện hoạt động hoặc chiến lợi phẩm đã xác minh.",
		WhatCanItDoDefault:      "Thông tin xác thực rõ, cổng quản trị hoặc giao diện lộ lọt có thể dùng trực tiếp để kiểm tra ranh giới quyền; hãy ưu tiên rà soát các mục P0/P1 còn sống.",
		WhatCanItDoHigh:         "Có các mục rủi ro cao khai thác trực tiếp, có thể dẫn đến truy cập quản trị trái phép, lạm dụng hạn mức API đám mây/LLM hoặc đọc dữ liệu nhạy cảm.",
		HowToUseDefault:         "Chạy lệnh xác minh hiển thị trên từng thẻ chiến lợi phẩm ở trên để tái hiện ngay, hoặc mở chi tiết phát hiện để chạy lại Phễu V2.",
		HowToUseCmdFmt:          "Chạy lệnh xác minh ưu tiên cao nhất trước để xác nhận tình trạng còn sống, sau đó khắc phục từng ảnh chụp POE:\n```bash\n%s\n```",
		NextStepsDefault:        "1. Thu hồi và xoay vòng ngay mọi khóa, token và mật khẩu yếu đang hoạt động (live / retest_verified).\n2. Rà soát và đóng phơi nhiễm công khai cho tài sản P0/P1 trong Tài sản -> Bề mặt tấn công.\n3. Sau khi khắc phục, bấm \"Verify now\" ở phát hiện hoặc làm mới phiên bản bản tin.",
		NextStepsBugBounty:      "1. Nộp báo cáo kèm lệnh PoC rõ ràng đầy đủ và ảnh chụp POE từ mỗi thẻ chiến lợi phẩm.\n2. Để kiểm thử sâu hơn hoặc kiểm thử lại, kích hoạt Phễu V2 từ Chi tiết phát hiện.",
		BriefingHeaderFmt:       "# %s (Rủi ro: %s · v%d)\n\n",
		ChangeSummaryQuoteFmt:   "> Tóm tắt thay đổi: %s\n\n",
		LootSectionH2:           "## Chiến lợi phẩm khả dụng (Rõ văn bản)\n\n",
		LootTargetLineFmt:       "- **Mục tiêu**: `%s`\n",
		LootQuotaLineFmt:        "- **Hạn mức / Giá trị**: %s\n",
		LootSecretLineFmt:       "- **Thông tin xác thực rõ**:\n```text\n%s\n```\n",
		LootCapabilityLineFmt:   "- **Khả năng & ghi chú**: %s\n",
		LootProofLineFmt:        "- **Bằng chứng xác minh**: %s\n",
		LootVerifyCmdLineFmt:    "- **Lệnh xác minh**:\n```bash\n%s\n```\n",
		WhatIsItH2:              "Đây là gì",
		WhatCanItDoH2:           "Có thể làm gì",
		HowToUseH2:              "Cách xác minh & sử dụng",
		NextStepsH2:             "Bước tiếp theo",
		DeltaZeroLabel:          "không đổi",
		VNChangeSummaryFmt:      "v%d · %d chiến lợi phẩm (%s so với trước), %d phát hiện hoạt động",
		V1ChangeSummaryFmt:      "v1 · Bản tin đầu tiên (%d chiến lợi phẩm, %d phát hiện hoạt động)",
		NoProofTrafficBound:     "chưa gắn lưu lượng bằng chứng",
		LiveKeyConfirmedFmt:     "Đã xác nhận hoạt động trực tiếp: %s",
		VerifyStatusLabels:      map[string]string{"retest_verified": "đã kiểm thử lại khả dụng", "limited_usable": "giới hạn hạn mức", "observed_usable": "quan sát khả dụng", "unverified": "chưa xác minh", "invalid": "không hợp lệ"},
		AudienceLabels:          map[string]string{"bug_bounty": "Bug Bounty", "blue_team": "Blue Team", "executive": "Ban điều hành"},
	},
}

func actionReportDictFor(code string) actionReportDict {
	resolved := lang.ResolveOverride(code, lang.CurrentReport())
	if d, ok := actionReportDicts[resolved]; ok {
		return d
	}
	return actionReportDicts[lang.EN]
}

func (d actionReportDict) verifyStatusLabel(st string) string {
	key := strings.ToLower(strings.TrimSpace(st))
	if lbl, ok := d.VerifyStatusLabels[key]; ok && lbl != "" {
		return lbl
	}
	if key == "" {
		return d.VerifyStatusLabels["unverified"]
	}
	return st
}

func (d actionReportDict) audienceLabel(aud string) string {
	key := strings.ToLower(strings.TrimSpace(aud))
	if lbl, ok := d.AudienceLabels[key]; ok && lbl != "" {
		return lbl
	}
	return aud
}

// FormatFindingActionReportDocLang renders the top-level Markdown document for a single-finding POE Action Report in langCode.
func FormatFindingActionReportDocLang(title, audience, severity string, cvssScore float64, cvssVec, funnelVerdict, reproMD, impactMD, remediationMD, langCode string) string {
	d := actionReportDictFor(langCode)
	return fmt.Sprintf(d.FindingDocFmt,
		title, d.audienceLabel(audience), strings.ToUpper(strings.TrimSpace(severity)), cvssScore, cvssVec, funnelVerdict, reproMD, impactMD, remediationMD)
}
