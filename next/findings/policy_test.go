package findings

import "testing"

func TestPolicyClassifyAndRubric(t *testing.T) {
	p := Default()
	cases := []struct {
		kind, vc, plain, claimed string
		wantCat, wantSev         string
	}{
		{"vuln", "rce", "在 /cgi 执行了 id 命令拿到 root", "", "rce", "critical"},
		{"vuln", "sqli", "SQL注入可读取 users 表全部数据", "", "sqli", "high"},
		{"vuln", "unauth", "未授权访问管理接口泄露用户手机号", "", "unauth", "high"},
		{"vuln", "xss_reflected", "URL 参数触发弹窗", "high", "xss", "high"}, // one-band upgrade
		{"vuln", "xss_reflected", "URL 参数触发弹窗", "low", "xss", "low"},
		{"credential", "credential", "发现泄露的阿里云 AccessKey", "", "credential", "high"},
		{"vuln", "custom_unknown_class", "发现安全响应头缺失 X-Frame-Options", "", "misconfig", "low"},
	}
	for _, tc := range cases {
		cat, sev := p.Classify(tc.kind, tc.vc, "", tc.plain, tc.claimed)
		if cat != tc.wantCat || sev != tc.wantSev {
			t.Errorf("Classify(%s,%s,%s) = (%s,%s), want (%s,%s)", tc.vc, tc.plain, tc.claimed, cat, sev, tc.wantCat, tc.wantSev)
		}
	}
	if len(p.PromptBlock()) < 200 {
		t.Fatal("PromptBlock too short")
	}
	// Custom category with custom default severity
	p.Categories = append([]CategorySpec{{
		Key: "graphql_exposure", Label: "GraphQL 暴露", Group: "自定义", VulnClasses: []string{"graphql_introspection"},
		DefaultSeverity: "medium", Enabled: true,
	}}, p.Categories...)
	if err := p.Normalize(); err != nil {
		t.Fatal(err)
	}
	cat, sev := p.Classify("vuln", "graphql_introspection", "", "", "")
	if cat != "graphql_exposure" || sev != "medium" {
		t.Fatalf("custom category not applied: %s %s", cat, sev)
	}
}
