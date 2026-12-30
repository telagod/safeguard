package orch

import (
	"net/http"
	"net/http/httptest"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/session"
)

func TestExpectRegexVerifier(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	mux := http.NewServeMux()
	mux.HandleFunc("/cmd", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("HTTP/1.1 200 OK\n\nuid=0(root) gid=0(root) groups=0(root)\n"))
	})
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	backend, err := NewBackend(BackendConfig{Local: true})
	if err != nil {
		t.Fatal(err)
	}
	ap := true
	o, err := New(Config{
		WorkDir: filepath.Join(t.TempDir(), "v"),
		Provider: &scriptProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason, error) {
			return textMsg("ok"), llm.StopEndTurn, nil
		}},
		Model: "m", Backend: backend, DisableForks: true,
	}, Brief{Target: ts.URL, AllowPublicEgress: &ap})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	hv := o.verifier

	runAndClaim := func(name, scriptBody string, claim CandidateClaim) Verdict {
		dir := t.TempDir()
		p := filepath.Join(dir, "poc.sh")
		_ = os.WriteFile(p, []byte(scriptBody), 0o755)
		sess, _ := session.Create(name, dir, filepath.Join(dir, name+".jsonl"))
		defer sess.Close()
		_, _ = sess.AppendUserMessage(llm.NewTextMessage(llm.RoleUser, "verify"), 1)
		_, _ = sess.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
			llm.ToolCallBlock("c1", "bash", mustJSONString(map[string]string{"command": "bash " + p})),
		}}, nil, 1, 1)
		res, _ := backend.Exec(ctx, ExecRequest{Argv: []string{"bash", p}, Workdir: dir, TimeoutMS: 10000})
		out := ""
		if res != nil {
			out = res.Stdout + "\n" + res.Stderr
		}
		_, _ = sess.AppendToolResult(session.ToolResultPayload(llm.Block{Type: llm.BlockToolResult, ToolCallID: "c1", Content: out}), 1, 1)
		ev, _ := sess.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.TextBlock("claim")}}, nil, 1, 2)

		claim.Kind = ClaimVuln
		claim.Target = ts.URL
		claim.PoCScript = p
		claim.SourceSeq = ev.Seq
		vs := hv.VerifyAll(ctx, []CandidateClaim{claim}, sess)
		return vs[0]
	}

	// 1. Dynamic command output (uid=0(root) gid=0(root)) matched by regex, with baseline differential -> verified.
	v1 := runAndClaim("re-rce",
		"#!/bin/bash\ncurl -s '"+ts.URL+"/cmd?x=id'\n",
		CandidateClaim{VulnClass: "cve_rce", Title: "命令执行", Plain: "通过命令注入执行 id 命令成功拿到 root 身份回显",
			ExpectRegex: `uid=0\(root\) gid=0\(root\)`})
	if v1.Status != VerdictVerified {
		t.Fatalf("regex RCE claim should verify, got %+v", v1)
	}
	// VulnClass cve_rce must classify into high value tier (verified, not low-value).
	if v1.Status == VerdictLowValue {
		t.Fatalf("cve_rce must not be low-value: %+v", v1)
	}

	// 2. Too-generic regex .*foo.* -> unverified.
	v2 := runAndClaim("re-bad",
		"#!/bin/bash\ncurl -s '"+ts.URL+"/cmd?x=id'\n",
		CandidateClaim{VulnClass: "rce", Plain: "通过命令注入执行 id 命令成功拿到 root 身份回显", ExpectRegex: ".*"})
	if v2.Status != VerdictUnverified {
		t.Fatalf("generic .* regex must be unverified, got %+v", v2)
	}

	// 3. Script echoing the regex string itself is rejected.
	v3 := runAndClaim("re-echo",
		"#!/bin/bash\ncurl -s '"+ts.URL+"/ok'\necho 'uid=[0-9]+(root)'\n",
		CandidateClaim{VulnClass: "rce", Plain: "通过命令注入执行 id 命令成功拿到 root 身份回显", ExpectRegex: `uid=[0-9]+\(root\)`})
	if v3.Status != VerdictRejected && v3.Status != VerdictUnverified {
		t.Fatalf("echo of regex should not verify, got %+v", v3)
	}

	// 4. Ledger cve priority and classify.
	if got := priorityForKind("cve"); got < 100 {
		t.Fatalf("cve priority should be >=100, got %d", got)
	}
	if got := classifyKindFromText("Apache Struts2 CVE-2024-53677 RCE"); got != "cve" && got != "rce" {
		t.Fatalf("unexpected kind %s", got)
	}
}
