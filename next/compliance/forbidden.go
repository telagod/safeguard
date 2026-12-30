// Package compliance enforces platform-wide, non-disableable target exclusions:
// government / education / Chinese national domains, Chinese-language / Chinese
// vendor brands, and mainland China cloud/backbone IP ranges.
// Enforced at BOTH task creation (launch_run / scope / HTTP tools) and the sandbox
// egress proxy (DenyRules checked ahead of AllowPublicEgress).
package compliance

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

// ForbiddenSuffixes are domain suffixes always blocked (exact or subdomains).
var ForbiddenSuffixes = []string{
	"edu.cn", "ac.cn", "gov.cn", "gov", "mil.cn", "org.cn", "net.cn", "com.cn",
	// Block all Chinese national ccTLD / IDN TLDs to cover every mainland institution.
	"cn", "中国", "公司", "网络",
	// Major Chinese government / regulatory / public-service domains outside .gov.cn
	"12321.cn", "beian.gov.cn", "samr.gov.cn", "court.gov.cn", "procuratorate.gov.cn",
}

// ForbiddenBrandSubstrings are brand / vendor tokens blocked as fuzzy substrings of any hostname.
var ForbiddenBrandSubstrings = []string{
	// Tencent
	"tencent", "qq.com", "qq.", "wechat", "weixin", "qcloud", "myqcloud", "gtimg", "qlogo",
	// Alibaba / Aliyun
	"aliyun", "alibaba", "taobao", "tmall", "alipay", "antgroup", "dingtalk", "alicdn", "aliyuncs",
	// Baidu
	"baidu", "bdstatic", "baidubce", "bdimg",
	// Huawei / Volcano / ByteDance
	"huawei", "huaweicloud", "volces", "bytedance", "douyin", "toutiao", "oceanengine", "pangle",
	// JD / NetEase / Meituan / Xiaomi
	"jd.com", "360buy", "jdcloud", "netease", "163.com", "126.com", "meituan", "dianping", "xiaomi", "mi.com",
	// Other domestic major internet / media / logistics
	"bilibili", "bili", "weibo", "sina", "sohu", "sogou", "qihoo", "360.cn", "360.com", "hao123",
	"ctrip", "qunar", "elong", "didi", "kuaidi", "sf-express", "sto.cn", "yto.net.cn", "zto.com",
	"iflytek", "xunfei", "sensetime", "megvii", "yunify", "ucloud", "qingcloud", "kingsoft", "wps.cn",
	// Telecom / mobile / unicorn operators
	"chinatelecom", "chinamobile", "chinaunicom", "10086", "10010", "189.cn",
	// State / financial / insurance institutions in China
	"icbc", "ccb.com", "abchina", "boc.cn", "bankcomm", "cmbchina", "citicbank", "cebank",
	"pingan", "cpic", "picc", "china-life", "chinalife", "unionpay", "chinapay",
	// Domestic developer/social platforms commonly bound to mainland business
	"oschina", "gitee", "csdn", "zhihu", "segmentfault", "jianshu", "juejin", "csdn.net",
}

// ForbiddenBrandKeywordsText are Chinese brand / institution words blocked when appearing
// in a task target string or URL (not in arbitrary prose, to avoid false positives in descriptions).
var ForbiddenTargetKeywords = []string{
	"腾讯", "阿里", "淘宝", "天猫", "支付宝", "蚂蚁", "百度", "字节", "抖音", "头条", "火山引擎",
	"华为", "京东", "美团", "点评", "拼多多", "网易", "新浪", "搜狐", "微博", "哔哩", "B站",
	"小米", "顺丰", "中通", "圆通", "申通", "韵达", "滴滴", "携程", "去哪儿", "科大讯飞",
	"移动", "联通", "电信", "铁通", "银行", "政府", "政务", "公安", "法院", "检察院", "教育网",
	"大学", "学院", "中学", "小学", "学校", "教育部", "社保", "医保", "公积金", "税务", "海关",
}

// ForbiddenCIDRs contains representative mainland China backbone and cloud provider ranges
// (Alibaba Cloud, Tencent Cloud, Huawei Cloud, Baidu Cloud, Volcano Engine, Kingsoft Cloud, UCloud,
// QingCloud, JD Cloud, China Telecom / Unicom / Mobile public pools). Parsed at init into Prefix set.
var ForbiddenCIDRStrings = []string{
	// China Telecom (AS4134 / AS4812) common public blocks
	"1.80.0.0/13", "1.88.0.0/14", "14.0.0.0/13", "14.16.0.0/13", "14.104.0.0/13", "14.112.0.0/12",
	"14.144.0.0/12", "14.215.0.0/16", "27.0.128.0/17", "27.16.0.0/13", "27.24.0.0/14",
	"36.0.0.0/10", "39.128.0.0/10", "42.32.0.0/11", "42.80.0.0/15", "42.96.0.0/13", "42.128.0.0/11",
	"58.16.0.0/13", "58.32.0.0/11", "58.60.0.0/14", "58.192.0.0/11", "59.32.0.0/13", "59.40.0.0/13",
	"59.48.0.0/13", "59.60.0.0/13", "59.108.0.0/14", "60.160.0.0/11", "60.192.0.0/11",
	"61.128.0.0/12", "61.144.0.0/12", "61.160.0.0/11", "61.186.0.0/15", "101.224.0.0/13",
	"101.240.0.0/13", "110.40.0.0/13", "110.52.0.0/14", "110.80.0.0/13", "110.96.0.0/12",
	"113.0.0.0/10", "114.80.0.0/12", "114.96.0.0/11", "115.32.0.0/12", "115.48.0.0/13",
	"115.216.0.0/14", "116.0.0.0/12", "116.24.0.0/13", "117.32.0.0/13", "117.64.0.0/10",
	"117.128.0.0/10", "118.24.0.0/13", "118.112.0.0/13", "118.120.0.0/14", "119.0.0.0/12",
	"119.16.0.0/13", "119.128.0.0/11", "119.160.0.0/12", "120.0.0.0/13", "120.64.0.0/11",
	"120.80.0.0/13", "120.192.0.0/10", "121.8.0.0/13", "121.16.0.0/12", "121.32.0.0/12",
	"121.204.0.0/14", "122.4.0.0/14", "122.224.0.0/12", "123.160.0.0/11", "124.72.0.0/13",
	"125.64.0.0/12", "125.80.0.0/12", "125.96.0.0/13", "171.80.0.0/14", "171.104.0.0/13",
	"171.208.0.0/13", "180.76.0.0/12", "180.96.0.0/11", "180.128.0.0/12", "180.160.0.0/12",
	"180.184.0.0/14", "183.0.0.0/10", "202.96.0.0/12", "202.112.0.0/13", "202.120.0.0/14",
	"218.2.0.0/15", "218.12.0.0/14", "218.16.0.0/13", "218.24.0.0/14", "218.56.0.0/13",
	"218.64.0.0/13", "218.80.0.0/12", "218.96.0.0/12", "218.104.0.0/13", "219.128.0.0/11",
	"219.136.0.0/13", "219.144.0.0/13", "220.160.0.0/12", "220.176.0.0/14", "221.0.0.0/12",
	"221.12.0.0/14", "221.192.0.0/12", "221.224.0.0/11", "222.64.0.0/12", "222.80.0.0/12",
	"222.128.0.0/10", "223.64.0.0/10", "223.240.0.0/13",
	// China Unicom (AS4837 / AS17621) common public blocks
	"1.24.0.0/13", "1.56.0.0/13", "27.8.0.0/13", "39.64.0.0/11", "42.48.0.0/13", "58.240.0.0/12",
	"60.0.0.0/12", "60.208.0.0/13", "61.48.0.0/13", "101.16.0.0/12", "110.16.0.0/13",
	"110.228.0.0/14", "111.160.0.0/11", "112.80.0.0/13", "112.96.0.0/11", "113.128.0.0/11",
	"114.240.0.0/12", "116.128.0.0/11", "117.8.0.0/13", "119.112.0.0/13", "120.64.0.0/12",
	"121.56.0.0/13", "122.88.0.0/13", "123.4.0.0/14", "123.8.0.0/13", "124.160.0.0/13",
	"175.16.0.0/12", "175.160.0.0/12", "218.60.0.0/13", "219.232.0.0/14", "221.204.0.0/15",
	// China Mobile (AS56040 / AS9808) common blocks
	"36.128.0.0/10", "39.128.0.0/10", "111.0.0.0/10", "112.0.0.0/10", "117.128.0.0/10",
	"120.192.0.0/10", "183.192.0.0/10", "211.136.0.0/14", "211.140.0.0/15", "221.176.0.0/14",
	// Alibaba Cloud / Aliyun (AS45102 / AS37963) core ranges
	"8.128.0.0/10", "39.96.0.0/12", "39.104.0.0/13", "39.144.0.0/14", "40.72.0.0/14",
	"47.92.0.0/14", "47.96.0.0/11", "47.112.0.0/13", "47.120.0.0/14", "47.246.0.0/15",
	"101.37.0.0/16", "101.200.0.0/14", "106.11.0.0/16", "106.14.0.0/15", "110.75.0.0/16",
	"110.76.0.0/19", "112.124.0.0/16", "112.126.0.0/15", "114.55.0.0/16", "115.28.0.0/15",
	"115.124.16.0/21", "120.24.0.0/14", "120.27.0.0/16", "120.76.0.0/14", "121.40.0.0/13",
	"123.56.0.0/15", "182.92.0.0/16", "203.107.0.0/16", "205.204.108.0/22",
	// Tencent Cloud (AS45090) core ranges
	"1.12.0.0/14", "43.128.0.0/13", "43.136.0.0/13", "49.51.0.0/16", "49.234.0.0/16",
	"106.52.0.0/16", "109.244.0.0/16", "111.230.0.0/16", "118.24.0.0/15", "118.89.0.0/16",
	"118.126.124.0/22", "119.28.0.0/15", "119.45.0.0/16", "129.211.0.0/16", "139.155.0.0/16",
	"139.199.0.0/16", "140.143.0.0/16", "146.56.192.0/18", "148.70.0.0/16", "152.136.0.0/15",
	"159.75.0.0/16", "162.14.0.0/16", "175.24.0.0/15", "175.178.0.0/16", "182.254.0.0/16",
	"192.144.128.0/19", "193.112.0.0/16", "211.159.128.0/17",
	// Huawei Cloud (AS55990 / AS136907) core ranges
	"49.4.0.0/17", "49.5.0.0/16", "110.41.0.0/16", "114.115.128.0/17", "114.116.0.0/16",
	"115.120.0.0/16", "116.63.0.0/16", "117.78.0.0/18", "117.79.128.0/18", "119.3.0.0/16",
	"121.36.0.0/16", "121.37.0.0/16", "122.9.0.0/16", "123.60.0.0/16", "124.70.0.0/15",
	"124.203.0.0/17", "139.9.0.0/16", "159.138.0.0/16", "180.76.100.0/24", "200.36.10.0/24",
	// Baidu / Volcano Engine / JD / UCloud / QingCloud common public blocks
	"106.12.0.0/15", "106.13.0.0/16", "180.76.0.0/16", "182.61.0.0/16", "219.232.32.0/19",
	"36.36.0.0/16", "36.106.0.0/16", "101.126.0.0/15", "101.132.0.0/15", "180.184.0.0/16",
	"116.196.0.0/16", "118.193.0.0/16", "117.50.0.0/16", "152.32.0.0/15", "106.75.0.0/16",
	"45.112.192.0/22", "139.198.0.0/16", "69.230.0.0/16",
}

var (
	compiledCIDRs []netip.Prefix
)

func init() {
	seen := map[string]bool{}
	for _, c := range ForbiddenCIDRStrings {
		pfx, err := netip.ParsePrefix(c)
		if err == nil && !seen[pfx.Masked().String()] {
			compiledCIDRs = append(compiledCIDRs, pfx.Masked())
			seen[pfx.Masked().String()] = true
		}
	}
	// Optional operator extra CIDRs (never removes defaults).
	// EXTRA_FORBIDDEN_CIDRS env handled by ExtraCIDRsFromEnv at call time.
}

func allCIDRs() []netip.Prefix {
	out := append([]netip.Prefix{}, compiledCIDRs...)
	for _, raw := range strings.Split(getenv("EXTRA_FORBIDDEN_CIDRS"), ",") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if pfx, err := netip.ParsePrefix(raw); err == nil {
			out = append(out, pfx.Masked())
		}
	}
	return out
}

// IsForbiddenHost checks a hostname or literal IP against forbidden suffixes, brand tokens and CIDR ranges.
func IsForbiddenHost(host string) (bool, string) {
	host = strings.ToLower(strings.TrimSpace(host))
	host = strings.TrimSuffix(host, ".")
	if host == "" {
		return false, ""
	}
	// Non-ASCII (Chinese / IDN) domain label -> forbidden (mainland Chinese business domains).
	for _, r := range host {
		if r > unicode.MaxASCII {
			return true, "non-ASCII / Chinese-language domain"
		}
	}
	// Punycode Chinese domain (xn--) also blocked.
	if strings.Contains(host, "xn--") {
		return true, "IDN/punycode domain forbidden"
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		if ipInForbiddenCIDRs(ip) {
			return true, fmt.Sprintf("IP %s belongs to forbidden mainland China network range", ip)
		}
		return false, ""
	}
	// Strip leading www. for suffix match convenience.
	clean := strings.TrimPrefix(host, "www.")
	for _, suf := range ForbiddenSuffixes {
		if clean == suf || strings.HasSuffix(clean, "."+suf) {
			return true, fmt.Sprintf("domain matches forbidden suffix %s", suf)
		}
	}
	// Block any government domain structure worldwide: labels such as .gov.uk, .go.jp, .gouv.fr, .gov.
	labels := strings.Split(clean, ".")
	for _, lbl := range labels {
		switch lbl {
		case "gov", "gob", "gouv", "go":
			// "go" alone can appear in non-gov domains like go.example.com -> only treat "go" as gov if last or 2nd-to-last label (e.g. go.jp).
			if lbl != "go" {
				return true, fmt.Sprintf("government label %q in domain", lbl)
			}
		}
	}
	for _, gl := range []string{".go.jp", ".go.kr", ".go.th", ".go.id", ".go.tz", ".govt.nz"} {
		if strings.HasSuffix(clean, gl) {
			return true, "government TLD suffix " + gl
		}
	}
	for _, tok := range ForbiddenBrandSubstrings {
		if strings.Contains(host, tok) {
			return true, fmt.Sprintf("domain matches forbidden brand token %s", tok)
		}
	}
	return false, ""
}

// IsForbiddenURL checks a full URL string.
func IsForbiddenURL(raw string) (bool, string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false, ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		// Bare host[:port]
		return IsForbiddenHost(stripPort(raw))
	}
	return IsForbiddenHost(u.Hostname())
}

// IsForbiddenTarget checks a task's `target` field. For domain/IP targets uses IsForbiddenHost;
// also blocks task targets containing Chinese brand/institution keywords or any Chinese characters
// (since target should be a domain/IP, not a Chinese institution name).
func IsForbiddenTarget(target string) (bool, string) {
	t := strings.TrimSpace(target)
	if t == "" {
		return false, ""
	}
	// If target contains a URL or hostname, check URL/host rules too.
	if strings.Contains(t, "://") {
		if ok, why := IsForbiddenURL(t); ok {
			return true, why
		}
	}
	if ok, why := IsForbiddenHost(stripPort(strings.Fields(t)[0])); ok {
		return true, why
	}
	for _, r := range t {
		if unicode.Is(unicode.Han, r) {
			// Chinese in target: reject as mainland Chinese target expression.
			return true, "Chinese-language target is forbidden (mainland Chinese business/institution)"
		}
	}
	return false, ""
}

func stripPort(s string) string {
	s = strings.TrimSpace(s)
	if h, _, err := net.SplitHostPort(s); err == nil {
		return strings.Trim(h, "[]")
	}
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		return strings.Trim(s, "[]")
	}
	return s
}

// CheckResolvedIPs verifies that DNS-resolved IPs for a domain do not fall into forbidden CIDR ranges.
// Protects against bypassing brand-domain blocks via literal IP requests or obscure domains hosted in mainland clouds.
func CheckResolvedIPs(ips []net.IP) (bool, string) {
	for _, ip := range ips {
		addr, ok := netip.AddrFromSlice(ip)
		if !ok {
			continue
		}
		addr = addr.Unmap()
		if ipInForbiddenCIDRs(addr) {
			return true, fmt.Sprintf("resolves to forbidden mainland China IP %s", addr)
		}
	}
	return false, ""
}

func ipInForbiddenCIDRs(ip netip.Addr) bool {
	for _, pfx := range allCIDRs() {
		if pfx.Contains(ip) {
			return true
		}
	}
	return false
}

// DenyRule is a minimal struct matching both store.EgressRule and sandbox.EgressDenyRule fields.
type DenyRule struct {
	Kind    string
	Pattern string
}

// DenyRules returns hard egress DenyRules to merge into every sandbox EgressPolicy.
// Because sandbox EgressPolicy enforces exact_domain/domain_suffix/fuzzy_domain/cidr ahead of
// AllowPublicEgress, these rules cannot be overridden by enabling public egress.
func DenyRules() []DenyRule {
	rules := make([]DenyRule, 0, len(ForbiddenSuffixes)+len(ForbiddenBrandSubstrings)+len(compiledCIDRs)+8)
	seen := map[DenyRule]bool{}
	add := func(kind, pattern string) {
		r := DenyRule{Kind: kind, Pattern: pattern}
		if pattern != "" && !seen[r] {
			seen[r] = true
			rules = append(rules, r)
		}
	}
	for _, suf := range ForbiddenSuffixes {
		add("domain_suffix", suf)
	}
	for _, tok := range ForbiddenBrandSubstrings {
		// fuzzy_domain matches substring on hostname in sandbox policy.
		add("fuzzy_domain", tok)
	}
	for _, pfx := range allCIDRs() {
		add("cidr", pfx.String())
	}
	// Extra raw CIDR strings from environment that failed parse or were added are ignored safely.
	return rules
}

// PromptBlock returns a concise hard exclusion notice for Bot and Worker prompts.
func PromptBlock() string {
	return `## 强制目标禁区（代码硬性拦截，不可绕过，绝不尝试）
平台代码级严格禁止以任何中国大陆业务、机构或厂商为目标，禁止扫描、请求、解析或验证以下目标：
1. 域名后缀：所有 .edu.cn、.ac.cn、.gov.cn、.gov、.mil、.org.cn、.cn 以及一切中国国家级域名（含 .中国）和所有非 ASCII / 中文 / punycode(xn--) 域名。
2. 厂商品牌：腾讯(qq/tencent/微信)、阿里(aliyun/alibaba/淘宝/支付宝)、百度、华为、字节跳动/抖音/火山引擎、京东、网易、美团、小米、拼多多、哔哩哔哩、微博、新浪、搜狐、奇虎360、中国移动/电信/联通，以及国内银行、金融、保险、快递、出行等本土业务。
3. IP 归属：沙箱 egress 代理已在网络层硬性阻断中国大陆骨干网和国内云厂商 IP 段，即使把域名解析成 IP 直连也会被拒绝。
遇到上述目标线索，直接忽略并跳过（不要浪费轮次探测或重试绕过），把精力转向非禁区目标。`
}

var urlTokenRe = regexp.MustCompile(`https?://[^\s"<>]+`)

// CheckURLsInText scans only http(s) URLs found inside arbitrary text (such as task objective).
// Returns blocked=true ONLY when an explicit URL in the text hits forbidden domain/IP rules.
func CheckURLsInText(text string) (bool, string) {
	for _, m := range urlTokenRe.FindAllString(text, -1) {
		m = strings.TrimRight(m, ".,;:)]")
		if ok, why := IsForbiddenURL(m); ok {
			return true, fmt.Sprintf("%s (%s)", m, why)
		}
	}
	return false, ""
}
