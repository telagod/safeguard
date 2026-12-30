package agents

import "testing"

func TestPlatformToolsExcludeDirectTargetHTTPRequest(t *testing.T) {
	svc := &Service{}
	for _, tl := range svc.buildPlatformTools() {
		if tl.Name == "http_request" {
			t.Fatal("http_request must NOT be exposed to Bots — Bots manage & message runs, runs probe targets")
		}
	}
}
