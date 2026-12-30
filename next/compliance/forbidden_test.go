package compliance

import (
	"testing"

	"github.com/telagod/safeguard/sandbox"
)

func TestForbiddenDomainsAndBrandsAndCIDRs(t *testing.T) {
	blockedHosts := []string{
		"www.tsinghua.edu.cn", "cs.pku.edu.cn", "xx.gov.cn", "www.gov.uk", "example.cn",
		"sub.qq.com", "cloud.tencent.com", "oss-cn-hangzhou.aliyuncs.com", "www.baidu.com",
		"example.中国", "中文域名.com", "xn--fiqs8s",
		"120.24.1.5",   // Alibaba Cloud range
		"101.37.10.20", // Alibaba Cloud range
		"1.80.1.2",     // China Telecom range
		"43.128.1.1",   // Tencent Cloud range
	}
	for _, h := range blockedHosts {
		if ok, _ := IsForbiddenHost(h); !ok {
			t.Errorf("expected forbidden host blocked: %s", h)
		}
	}
	allowedHosts := []string{
		"example.com", "sub.example.io", "edu.cn.com.evil.example.org", "github.com", "harvard.edu",
		"8.8.8.8", "1.1.1.1",
	}
	for _, h := range allowedHosts {
		if ok, why := IsForbiddenHost(h); ok {
			t.Errorf("expected allowed host %s, got blocked (%s)", h, why)
		}
	}
	if ok, _ := IsForbiddenTarget("腾讯游戏服务器"); !ok {
		t.Error("expected Chinese target name blocked")
	}
	if ok, _ := IsForbiddenTarget("www.qq.com"); !ok {
		t.Error("expected qq.com target blocked")
	}
	// Chinese objective prose with non-forbidden URL must NOT be blocked.
	if ok, why := CheckURLsInText("对目标 https://api.example.com 进行横向移动与渗透测试"); ok {
		t.Errorf("unexpected block on benign Chinese objective: %s", why)
	}
	// Objective with forbidden URL must be blocked.
	if ok, _ := CheckURLsInText("顺便测一下 http://a.b.edu.cn/login"); !ok {
		t.Error("expected forbidden URL inside objective blocked")
	}
	// Ensure DenyRules pass sandbox validation kinds.
	for _, r := range DenyRules() {
		switch r.Kind {
		case "domain_suffix", "fuzzy_domain", "cidr":
		default:
			t.Fatalf("unexpected deny rule kind %s", r.Kind)
		}
	}
}

func TestComplianceRulesValidateAndBlockInSandboxPolicy(t *testing.T) {
	prod := make([]sandbox.EgressDenyRule, 0)
	for _, r := range DenyRules() {
		prod = append(prod, sandbox.EgressDenyRule{Kind: r.Kind, Pattern: r.Pattern})
	}
	p, err := sandbox.NewEgressPolicy("test", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	p.AllowPublicEgress = true // even with public egress open, compliance DenyRules MUST still block!
	if err := p.SetDenyRules(prod); err != nil {
		t.Fatalf("ValidateDenyRules failed on compliance rules: %v", err)
	}
	for _, h := range []string{"tsinghua.edu.cn", "sub.qq.com", "oss.aliyuncs.com", "120.24.1.10"} {
		if p.HostInScope(h) {
			t.Errorf("egress policy allowed forbidden host %s despite compliance DenyRules", h)
		}
	}
	for _, h := range []string{"example.com", "8.8.8.8"} {
		if !p.HostInScope(h) {
			t.Errorf("egress policy unexpectedly blocked benign host %s", h)
		}
	}
}
