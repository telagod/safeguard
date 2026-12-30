package orch

import "testing"

func TestParseBotMessagesFromText(t *testing.T) {
	txt := `我做了一些测试。
REPLY_TO_BOT: 已用 orch-cve poc 拉取 CVE-2024-1234 并验证 188.1.2.3:4000 存在 RCE，回显 uid=0
下一步建议换个端口继续。
ASK_BOT: {"question":"是否扩展到同网段其它 3 台 LiteLLM？","options":["扩展","不扩展"]}`
	msgs := parseBotMessagesFromText(txt)
	if len(msgs) != 2 || msgs[0].Kind != "reply" || msgs[1].Kind != "question" {
		t.Fatalf("expected 1 reply and 1 question, got %+v", msgs)
	}
	if msgs[0].Body != "已用 orch-cve poc 拉取 CVE-2024-1234 并验证 188.1.2.3:4000 存在 RCE，回显 uid=0" {
		t.Fatalf("reply body wrong: %q", msgs[0].Body)
	}
}
