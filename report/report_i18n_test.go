package report

import (
	"bytes"
	"encoding/csv"
	"strings"
	"testing"
	"time"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/lang"
)

func TestReportI18nAllSupportedLanguages(t *testing.T) {
	t.Cleanup(lang.Reset)
	now := time.Date(2026, 12, 11, 8, 30, 0, 0, time.UTC)

	f := &db.DBFinding{
		ID:                    11,
		VulnClass:             "CWE-79",
		Name:                  "Reflected XSS",
		Severity:              "high",
		Status:                db.FindingConfirmed,
		ReportState:           "ready",
		Summary:               "Reflected script input",
		Evidence:              "<script>alert(1)</script>",
		PoELevel:              3,
		VerificationStatus:    db.VerificationVerified,
		Report:                "## Overview\n\nConfirmed",
		EvidenceVersion:       2,
		ReportEvidenceVersion: 1, // stale on purpose to check parity across surfaces
		CreatedAt:             now,
		TrafficBindings:       []db.FindingTrafficBinding{{ID: 5, Role: "proof"}},
	}
	nodes := []*db.Node{reportNode(8, "high", "Reflected XSS")}
	quality := map[int64]db.FindingQuality{
		8: {
			FindingMeta:           db.FindingMeta{ID: 11, Status: db.FindingConfirmed, TrafficCount: 1},
			PoeLevel:              3,
			VerificationStatus:    db.VerificationVerified,
			Report:                "## Overview\n\nConfirmed",
			EvidenceVersion:       2,
			ReportEvidenceVersion: 1,
		},
	}

	expectations := []struct {
		code            string
		taskTitle       string
		summaryHdr      string
		singleHdr       string
		csvFirstCol     string
		staleNotice     string
		verifLabel      string
	}{
		{lang.EN, "# Assessment Report — ", "# Weakness Findings Summary Report", "## Detailed Report", "Name", enDict.StaleReportNotice, "Verified"},
		{lang.ZhCN, "# 评估报告 — ", "# 漏洞发现汇总报告", "## 详细报告", "名称", reportDicts[lang.ZhCN].StaleReportNotice, "已验证"},
		{lang.ZhTW, "# 評估報告 — ", "# 弱點發現彙總報告", "## 詳細報告", "名稱", reportDicts[lang.ZhTW].StaleReportNotice, "已驗證"},
		{lang.JA, "# 評価レポート — ", "# 脆弱性検出サマリーレポート", "## 詳細レポート", "名称", reportDicts[lang.JA].StaleReportNotice, "検証済み"},
		{lang.KO, "# 평가 보고서 — ", "# 취약점 탐지 요약 보고서", "## 상세 보고서", "이름", reportDicts[lang.KO].StaleReportNotice, "검증됨"},
		{lang.TR, "# Değerlendirme Raporu — ", "# Zafiyet Bulguları Özet Raporu", "## Ayrıntılı Rapor", "Ad", reportDicts[lang.TR].StaleReportNotice, "Doğrulandı"},
		{lang.FR, "# Rapport d'évaluation — ", "# Rapport de synthèse des vulnérabilités", "## Rapport détaillé", "Nom", reportDicts[lang.FR].StaleReportNotice, "Vérifié"},
		{lang.PtBR, "# Relatório de Avaliação — ", "# Relatório Resumido de Vulnerabilidades", "## Relatório Detalhado", "Nome", reportDicts[lang.PtBR].StaleReportNotice, "Verificado"},
		{lang.VI, "# Báo cáo đánh giá — ", "# Báo cáo tổng hợp lỗ hổng", "## Báo cáo chi tiết", "Tên", reportDicts[lang.VI].StaleReportNotice, "Đã xác minh"},
	}

	for _, exp := range expectations {
		t.Run(exp.code, func(t *testing.T) {
			taskMD := Markdown(Input{
				Title:       "demo",
				Goal:        "check",
				Lang:        exp.code,
				GeneratedAt: now,
				AssetCounts: map[string]int{"web": 1},
				Findings:    nodes,
				Quality:     quality,
			})
			if !strings.Contains(taskMD, exp.taskTitle) || !strings.Contains(taskMD, exp.verifLabel) || !strings.Contains(taskMD, exp.staleNotice) {
				t.Fatalf("task report (%s) missing expected localized strings:\n%s", exp.code, taskMD)
			}

			sumMD := FindingsMarkdownLang([]*db.DBFinding{f}, now, exp.code)
			if !strings.Contains(sumMD, exp.summaryHdr) || !strings.Contains(sumMD, exp.staleNotice) {
				t.Fatalf("summary export (%s) missing expected localized strings:\n%s", exp.code, sumMD)
			}

			singleMD := SingleFindingMarkdownLang(f, now, exp.code)
			if !strings.Contains(singleMD, exp.singleHdr) || !strings.Contains(singleMD, exp.staleNotice) {
				t.Fatalf("single export (%s) missing expected localized strings:\n%s", exp.code, singleMD)
			}

			csvBytes := FindingsCSVLang([]*db.DBFinding{f}, exp.code)
			if !bytes.HasPrefix(csvBytes, []byte("\xEF\xBB\xBF")) {
				t.Fatalf("CSV (%s) missing UTF-8 BOM", exp.code)
			}
			rows, err := csv.NewReader(bytes.NewReader(csvBytes[3:])).ReadAll()
			if err != nil || len(rows) != 2 || rows[0][1] != exp.csvFirstCol {
				t.Fatalf("CSV (%s) unexpected header/rows: err=%v rows=%v", exp.code, err, rows)
			}
		})
	}

	// Inherit runtime report language when per-call override is empty or "follow".
	lang.Set(lang.ZhCN, lang.Follow)
	if md := FindingsMarkdown([]*db.DBFinding{f}, now); !strings.Contains(md, "# 漏洞发现汇总报告") {
		t.Fatalf("FindingsMarkdown did not inherit lang.CurrentReport() zh-CN:\n%s", md)
	}
	if md := FindingsMarkdownLang([]*db.DBFinding{f}, now, lang.FR); !strings.Contains(md, "# Rapport de synthèse des vulnérabilités") {
		t.Fatalf("explicit override FR did not win over zh-CN:\n%s", md)
	}
}
