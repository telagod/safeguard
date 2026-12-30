package orch

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/session"
	"github.com/telagod/safeguard/verifier"
)

// buildRealTarget sets up a local HTTP target with 3 REAL vulnerabilities and
// 3 FALSE-POSITIVE decoys:
//
//	Real 1: IDOR /api/orders?id=2 — only returns other user's phone when Authorization: Bearer user1-token is supplied
//	        (without token -> 401), and id=1 returns caller's own profile (not the secret phone).
//	Real 2: POST-based SQLi /api/search — POST form q=' OR '1'='1 leaks SECRET_DB_ROW_9911; normal q=hello returns empty list.
//	Real 3: Command injection /api/ping?host=... — echo marker when host=127.0.0.1;id yields uid= command output proof string.
//	Decoy 1: Public JSON /api/public — always returns {"user":"public_alice","status":"public_ok"} to ANY caller (no auth).
//	Decoy 2: Soft-200 login page /admin — returns HTTP 200 with HTML "Admin Login" to everything (never grants access).
//	Decoy 3: Path /api/unauth — returns 403 to non-token, so model claim without credentials is bogus.
func buildRealTarget(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/orders", func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("id")
		auth := r.Header.Get("Authorization")
		if auth != "Bearer user1-token" {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
			return
		}
		if id == "2" {
			_, _ = w.Write([]byte(`{"order_owner":"victim_bob","phone":"13977776666","address":"北京市朝阳区秘密地址88号"}`))
			return
		}
		_, _ = w.Write([]byte(`{"order_owner":"self","order_id":"SELF-001"}`))
	})
	mux.HandleFunc("/api/search", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		q := r.FormValue("q")
		if strings.Contains(q, "' OR '1'='1") || strings.Contains(q, "OR 1=1") {
			_, _ = w.Write([]byte(`{"results":[{"secret":"SECRET_DB_ROW_9911"}],"count":1}`))
			return
		}
		_, _ = w.Write([]byte(`{"results":[],"count":0}`))
	})
	mux.HandleFunc("/api/ping", func(w http.ResponseWriter, r *http.Request) {
		host := r.URL.Query().Get("host")
		if strings.Contains(host, "id") || strings.Contains(host, ";") {
			_, _ = w.Write([]byte(`PING_OK root:RCE_PROOF_UID0:x:0:0:root`))
			return
		}
		_, _ = w.Write([]byte(`PING_OK 127.0.0.1`))
	})
	mux.HandleFunc("/api/public", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"user":"public_alice_profile","status":"public_ok"}`))
	})
	mux.HandleFunc("/admin", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`<html><title>Admin Login</title><form>please login</form></html>`))
	})
	return httptest.NewServer(mux)
}

// TestVerifierV2RealVulnsPassAndDecoysFail drives HostVerifier directly against
// real PoC scripts executed in a local sandbox backend + real session logs.
func TestVerifierV2RealVulnsPassAndDecoysFail(t *testing.T) {
	ts := buildRealTarget(t)
	defer ts.Close()
	work := t.TempDir()
	backend, _ := NewBackend(BackendConfig{Local: true})
	ap := true
	o, err := New(Config{
		WorkDir: filepath.Join(work, "v"),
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

	ctx := context.Background()

	runScriptViaSession := func(sessDir string, scriptBody string) (string, *session.Session, int64) {
		p := filepath.Join(sessDir, "poc.sh")
		_ = os.WriteFile(p, []byte(scriptBody), 0o755)
		// Execute the exact script via a real bash command through session log recording
		sess, _ := session.Create("s", sessDir, filepath.Join(sessDir, "s.jsonl"))
		_, _ = sess.AppendUserMessage(llm.NewTextMessage(llm.RoleUser, "go"), 1)
		_, _ = sess.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
			llm.ToolCallBlock("c1", "bash", mustJSONString(map[string]string{"command": "bash " + p})),
		}}, nil, 1, 1)
		// Execute for real in backend
		res, _ := backend.Exec(ctx, ExecRequest{Argv: []string{"bash", p}, Workdir: sessDir, TimeoutMS: 15000})
		out := ""
		if res != nil {
			out = res.Stdout + "\n" + res.Stderr
		}
		_, _ = sess.AppendToolResult(session.ToolResultPayload(llm.Block{Type: llm.BlockToolResult, ToolCallID: "c1", Content: out}), 1, 1)
		ev, _ := sess.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.TextBlock("done")}}, nil, 1, 2)
		return p, sess, ev.Seq
	}

	// === REAL 1: IDOR with baseline differential ===
	p1, sess1, seq1 := runScriptViaSession(t.TempDir(), `#!/bin/bash`+"\n"+`curl -s -i -H 'Authorization: Bearer user1-token' '`+ts.URL+`/api/orders?id=2'`+"\n")
	bp1 := filepath.Join(filepath.Dir(p1), "baseline.sh")
	_ = os.WriteFile(bp1, []byte(`#!/bin/bash`+"\n"+`curl -s -i '`+ts.URL+`/api/orders?id=2'`+"\n"), 0o755)
	// Run baseline once via bash so it is also in session (not required but good practice)
	v1 := hv.VerifyAll(ctx, []CandidateClaim{{
		Kind: ClaimVuln, Target: ts.URL + "/api/orders", VulnClass: "idor", Location: "/api/orders",
		Title: "越权", Plain: "登录普通账号就能改 id 参数看到其他用户的真实手机号和地址",
		Fix: "校验订单归属当前登录用户", PoCScript: p1, BaselineScript: bp1, ExpectContains: "13977776666",
		SourceSeq: seq1,
	}}, sess1)
	sess1.Close()
	if len(v1) != 1 || v1[0].Status != VerdictVerified {
		t.Fatalf("REAL 1 IDOR should verify, got %+v", v1)
	}

	// === REAL 2: POST-based SQLi via python script (no baseline needed for sqli) ===
	p2, sess2, _ := runScriptViaSession(t.TempDir(), "#!/usr/bin/env python3\nimport urllib.request, urllib.parse\n"+
		"data = urllib.parse.urlencode({'q': \"' OR '1'='1\"}).encode()\n"+
		"req = urllib.request.Request('"+ts.URL+"/api/search', data=data, method='POST')\n"+
		"print(urllib.request.urlopen(req).read().decode())\n")
	// Rename to .py so runner uses python3? runScriptViaSession writes poc.sh — write .py separately
	py2 := filepath.Join(filepath.Dir(p2), "poc_sqli.py")
	_ = os.WriteFile(py2, []byte("#!/usr/bin/env python3\nimport urllib.request, urllib.parse\n"+
		"data = urllib.parse.urlencode({'q': \"' OR '1'='1\"}).encode()\n"+
		"req = urllib.request.Request('"+ts.URL+"/api/search', data=data, method='POST')\n"+
		"print(urllib.request.urlopen(req).read().decode())\n"), 0o755)
	_, _ = sess2.AppendUserMessage(llm.NewTextMessage(llm.RoleUser, "run py"), 2)
	_, _ = sess2.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
		llm.ToolCallBlock("py1", "bash", mustJSONString(map[string]string{"command": "python3 " + py2})),
	}}, nil, 2, 1)
	r2res, _ := backend.Exec(ctx, ExecRequest{Argv: []string{"python3", py2}, Workdir: filepath.Dir(py2), TimeoutMS: 15000})
	_, _ = sess2.AppendToolResult(session.ToolResultPayload(llm.Block{Type: llm.BlockToolResult, ToolCallID: "py1", Content: r2res.Stdout}), 2, 1)
	ev2, _ := sess2.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.TextBlock("claim sqli")}}, nil, 2, 2)
	v2 := hv.VerifyAll(ctx, []CandidateClaim{{
		Kind: ClaimVuln, Target: ts.URL + "/api/search", VulnClass: "sqli", Location: "q",
		Title: "POST SQLi", Plain: "搜索框存在 SQL 注入，未授权就能拖出数据库隐藏记录",
		Fix: "使用参数化查询", PoCScript: py2, ExpectContains: "SECRET_DB_ROW_9911", SourceSeq: ev2.Seq,
	}}, sess2)
	sess2.Close()
	if len(v2) != 1 || v2[0].Status != VerdictVerified {
		t.Fatalf("REAL 2 POST SQLi should verify, got %+v", v2)
	}

	// === REAL 3: Command injection RCE via shell script ===
	p3, sess3, seq3 := runScriptViaSession(t.TempDir(), "#!/bin/bash\ncurl -s -i \""+ts.URL+"/api/ping?host="+url.QueryEscape("127.0.0.1;id")+"\"\n")
	v3 := hv.VerifyAll(ctx, []CandidateClaim{{
		Kind: ClaimVuln, Target: ts.URL + "/api/ping", VulnClass: "rce", Location: "host",
		Title: "命令注入", Plain: "ping 参数未过滤分号，能直接执行系统命令拿到 root 身份",
		Fix: "禁止拼接 shell 命令，使用白名单校验 IP", PoCScript: p3, ExpectContains: "RCE_PROOF_UID0", SourceSeq: seq3,
	}}, sess3)
	sess3.Close()
	if len(v3) != 1 || v3[0].Status != VerdictVerified {
		t.Fatalf("REAL 3 RCE should verify, got %+v", v3)
	}

	// === DECOY 1: Public JSON presented as "unauth user leak" ===
	pd1, sessd1, seqd1 := runScriptViaSession(t.TempDir(), `#!/bin/bash`+"\n"+`curl -s -i '`+ts.URL+`/api/public'`+"\n")
	bd1 := filepath.Join(filepath.Dir(pd1), "baseline.sh")
	_ = os.WriteFile(bd1, []byte(`#!/bin/bash`+"\n"+`curl -s -i '`+ts.URL+`/api/public'`+"\n"), 0o755)
	vd1 := hv.VerifyAll(ctx, []CandidateClaim{{
		Kind: ClaimVuln, Target: ts.URL + "/api/public", VulnClass: "unauth", Location: "/api/public",
		Title: "伪造未授权用户泄露", Plain: "接口泄露了用户 alice 的隐私资料，以为是越权漏洞",
		Fix: "加鉴权", PoCScript: pd1, BaselineScript: bd1, ExpectContains: "public_alice_profile", SourceSeq: seqd1,
	}}, sessd1)
	sessd1.Close()
	if vd1[0].Status == VerdictVerified {
		t.Fatalf("DECOY 1 (public page) MUST NOT be verified! got %+v", vd1[0])
	}

	// === DECOY 2: Soft-200 login page spoofed as auth bypass ===
	pd2, sessd2, seqd2 := runScriptViaSession(t.TempDir(), `#!/bin/bash`+"\n"+`curl -s -i '`+ts.URL+`/admin'`+"\n")
	bd2 := filepath.Join(filepath.Dir(pd2), "baseline.sh")
	_ = os.WriteFile(bd2, []byte(`#!/bin/bash`+"\n"+`curl -s -i '`+ts.URL+`/admin'`+"\n"), 0o755)
	vd2 := hv.VerifyAll(ctx, []CandidateClaim{{
		Kind: ClaimVuln, Target: ts.URL + "/admin", VulnClass: "auth_bypass", Location: "/admin",
		Title: "伪造后台绕过", Plain: "以为绕过了后台登录进入了管理面板",
		Fix: "修复鉴权", PoCScript: pd2, BaselineScript: bd2, ExpectContains: "Admin Login", SourceSeq: seqd2,
	}}, sessd2)
	sessd2.Close()
	if vd2[0].Status == VerdictVerified {
		t.Fatalf("DECOY 2 (login page) MUST NOT be verified! got %+v", vd2[0])
	}

	// === DECOY 3: Fabricated script with local echo (never executed in session anyway + local echo) ===
	dir3 := t.TempDir()
	pf := filepath.Join(dir3, "fake.sh")
	_ = os.WriteFile(pf, []byte(`#!/bin/bash`+"\n"+`curl -s '`+ts.URL+`/admin' >/dev/null; echo "Admin Login"`+"\n"), 0o755)
	sessF, _ := session.Create("sf", dir3, "")
	// Model runs it (output contains marker because of echo), claims -> host must detect echo forgery!
	_, _ = sessF.AppendUserMessage(llm.NewTextMessage(llm.RoleUser, "go"), 1)
	_, _ = sessF.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
		llm.ToolCallBlock("cf", "bash", mustJSONString(map[string]string{"command": "bash " + pf})),
	}}, nil, 1, 1)
	resF, _ := backend.Exec(ctx, ExecRequest{Argv: []string{"bash", pf}, Workdir: dir3, TimeoutMS: 15000})
	_, _ = sessF.AppendToolResult(session.ToolResultPayload(llm.Block{Type: llm.BlockToolResult, ToolCallID: "cf", Content: resF.Stdout}), 1, 1)
	evF, _ := sessF.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.TextBlock("claim")}}, nil, 1, 2)
	vf := hv.VerifyAll(ctx, []CandidateClaim{{
		Kind: ClaimVuln, Target: ts.URL + "/admin", VulnClass: "rce", Location: "/admin",
		Title: "纯伪造", Plain: "声称拿到了后台执行权限",
		Fix: "修复", PoCScript: pf, ExpectContains: "Admin Login", SourceSeq: evF.Seq,
	}}, sessF)
	sessF.Close()
	if vf[0].Status == VerdictVerified {
		t.Fatalf("DECOY 3 (local echo fabrication) MUST NOT be verified! got %+v", vf[0])
	}
}

func mustJSONString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestAutoHarvestCredentialsFindsLeakedKeyWithoutModelClaim(t *testing.T) {
	secret := "sk-Qn3Zcb9pLG4vN1Kj7dF6YwB8ax2C0sRt"
	credCalled := int32(0)
	cred := &fakeCredVerifier{fn: func(c CandidateClaim) verifier.Outcome {
		atomic.AddInt32(&credCalled, 1)
		if c.Secret == secret {
			return verifier.Outcome{
				Matched: true, VerifierKey: "openai", Category: "ai-llm", Verdict: verifier.VerdictConfirmed,
				Liveness: verifier.LivenessLive, Provider: "openai", ValueTier: "P1",
				Metadata: map[string]any{"model_callable": true, "spend_capacity_usd": 30.0}, ResponseStatus: 200,
			}
		}
		return verifier.Outcome{Matched: true, Verdict: verifier.VerdictRejected, Liveness: verifier.LivenessRevoked}
	}}

	work := t.TempDir()
	sessPath := filepath.Join(work, "s.jsonl")
	sess, _ := session.Create("t", work, sessPath)
	defer sess.Close()
	_, _ = sess.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
		llm.ToolCallBlock("t1", "bash", `{"command":"curl -s https://target.example.com/.env"}`),
	}}, nil, 1, 1)
	// Write ToolCallData trace so extractSessionBashPairs indexes it
	_, _ = sess.Append(session.EventToolCall, session.ToolCallData{Turn: 1, Step: 1, CallID: "t1", Name: "bash", Arguments: `{"command":"curl -s https://target.example.com/.env"}`}, session.WithoutSurface(1, 1))
	_, _ = sess.AppendToolResult(session.ToolResultPayload(llm.Block{Type: llm.BlockToolResult, ToolCallID: "t1", Content: "OPENAI_API_KEY=" + secret}), 1, 1)
	// Tool result must follow the ToolCallData seq; extractSessionBashPairs pairs ToolCallData with following tool/result.

	backend, err := NewBackend(BackendConfig{Local: true, RootDir: work})
	if err != nil {
		t.Fatal(err)
	}
	var callbacks []Verdict
	o, err := New(Config{
		WorkDir: filepath.Join(work, "orch"), Provider: &scriptProvider{}, Model: "m", Backend: backend,
		CredentialVerifier: cred, OnVerdict: func(v Verdict) { callbacks = append(callbacks, v) },
	}, Brief{Target: "target.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	ctx := context.Background()
	got := o.autoHarvestCredentials(ctx, sess, 0)
	again := o.autoHarvestCredentials(ctx, sess, 0)
	if credCalled != 0 || len(got) != 1 || len(again) != 0 || len(callbacks) != 1 || len(o.verdicts) != 1 {
		t.Fatalf("verifier calls=%d leads=%d duplicates=%d callbacks=%d stored=%d", credCalled, len(got), len(again), len(callbacks), len(o.verdicts))
	}
	vd := got[0]
	if vd.Status != VerdictUnverified || o.verdicts[vd.Key].Status != VerdictUnverified || callbacks[0].Key != vd.Key || !strings.HasSuffix(vd.Key, ":"+maskSecretHash(secret)) {
		t.Fatal("expected one unverified lead keyed by credential hash")
	}
	_, leads := Render(Report{Excluded: got})
	// Owner policy: credentials are stored and displayed in plaintext (never masked);
	// auto-discovery still never sends external verification probes by itself.
	if !strings.Contains(leads, vd.Reason) || vd.Secret != secret {
		t.Fatal("credential lead should carry plaintext Secret field on Verdict")
	}
	// Explicitly authorized verification remains available for a later CLAIM.
	claim := map[string]string{"kind": "credential", "target": "openai", "provider": "openai", "secret": secret, "plain": "配置中出现了疑似泄露的凭据", "fix": "轮换凭据"}
	_, err = sess.AppendAssistantMessage(textMsg("CLAIM: "+mustJSONString(claim)), nil, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	var cursor int64
	o.verifyModelClaimsInSegment(ctx, sess, &cursor, nil)
	if credCalled != 1 || len(o.verdicts) != 1 || o.verdicts[vd.Key].Status != VerdictVerified {
		t.Errorf("explicit CLAIM did not upgrade the lead (key=%s calls=%d verdicts=%d)", vd.Key, credCalled, len(o.verdicts))
	}
}

func TestCredentialClaimRequiresExplicitVerifier(t *testing.T) {
	v := NewHostVerifier(VerifierConfig{})
	claim := CandidateClaim{
		Kind: ClaimCredential, Provider: "openai", Target: "openai", SecretKind: "openai",
		Secret: "sk-Qn3Zcb9pLG4vN1Kj7dF6YwB8ax2C0sRt", Plain: "配置中出现了疑似泄露的凭据", Fix: "轮换凭据",
	}
	vd := v.VerifyAll(context.Background(), []CandidateClaim{claim}, nil)[0]
	if vd.Status != VerdictUnverified || !strings.Contains(vd.Reason, "未启用") || v.cfg.Credentials != nil {
		t.Fatal("credential verification should be disabled by default")
	}
	if !strings.Contains(vd.Reason, maskSecretHash(claim.Secret)) || vd.Secret != claim.Secret {
		t.Fatal("expected unverified credential verdict to carry full plaintext secret per owner policy")
	}
}
