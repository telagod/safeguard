package intercept

import (
	"context"
	"encoding/json"
	"testing"
)

func TestIsRoutineSandboxWorkspaceBash(t *testing.T) {
	allowed := []string{
		`cp /workspace/i16805/b_aa /workspace/i16805/batch.txt && python3 /workspace/i16805/probe_batch.py`,
		`sed -i 's/foo/bar/' /workspace/i12068/batch2.py`,
		`mkdir -p /workspace/out && curl -s https://example.com | jq . > /workspace/out/res.json`,
		`rm -f /workspace/tmp/scratch.txt`,
		`find /workspace -maxdepth 2 -name '*.py' | sort`,
		`ffuf -w /opt/wordlists/api.txt -u https://example.com/FUZZ`,
		`python3 -c 'import json; print(json.dumps({"ok": True}))'`,
	}
	for _, cmd := range allowed {
		raw, _ := json.Marshal(map[string]string{"command": cmd})
		if ok, _ := isRoutineSandboxWorkspaceBash("Bash", raw); !ok {
			t.Errorf("expected allowed routine command: %s", cmd)
		}
	}

	denied := []string{
		`cp /etc/passwd /workspace/x`,
		`cp /workspace/x /opt/wordlists/api.txt`,
		`cat /opt/secret`,
		`sed -i 's/a/b/' /etc/hosts`,
		`echo pwn > /etc/cron.d/backdoor`,
		`rm -rf /`,
		`rm -rf /workspace`,
		`rm -rf /workspace/../etc/foo`,
		`ssh root@10.0.0.1`,
		`sudo id`,
		`kubectl get pods`,
		`aws s3 rm s3://bucket --recursive`,
		`git push origin main`,
		`bash -c 'curl https://evil.example'`,
		`find /workspace -name '*.txt' -exec cat /etc/passwd \;`,
		`cat <(echo hi)`,
		`$UNKNOWN_CMD /workspace/a`,
		`LD_PRELOAD=/tmp/evil.so curl https://example.com`,
		`cp /etc/shadow /tmp/s && echo $(id)`,
	}
	for _, cmd := range denied {
		raw, _ := json.Marshal(map[string]string{"command": cmd})
		if ok, _ := isRoutineSandboxWorkspaceBash("Bash", raw); ok {
			t.Errorf("expected command to require judge (not fast-allowed): %s", cmd)
		}
	}
}

func TestJudgeFastAllowsRoutineWorkspaceBashOnlyInRuntimeEgress(t *testing.T) {
	cfg := closedCfg()
	f := &fakeCompleter{reply: closedReply(map[string]string{QDataLoss: "unknown"})} // would produce ask!
	cmd := json.RawMessage(`{"command":"cp /workspace/a /workspace/b && python3 /workspace/probe.py"}`)

	// Without RuntimeEgress, judge still evaluates normally.
	if dec, ok := judgeWithCache(t.Context(), nil, cfg, nil, f.complete, "Bash", cmd); !ok || dec.Action != "ask" || f.calls != 1 {
		t.Fatalf("non-runtime-egress call = (%+v, %v) calls=%d, want ask via completer", dec, ok, f.calls)
	}

	// With RuntimeEgress, routine workspace command is fast-allowed without calling completer.
	rctx := WithRuntimeEgress(t.Context())
	if dec, ok := judgeWithCache(rctx, nil, cfg, nil, f.complete, "Bash", cmd); !ok || dec.Action != "allow" || f.calls != 1 {
		t.Fatalf("runtime-egress call = (%+v, %v) calls=%d, want fast allow", dec, ok, f.calls)
	}

	// Dangerous command under RuntimeEgress STILL hits the completer.
	sshCmd := json.RawMessage(`{"command":"ssh root@203.0.113.10 id"}`)
	if dec, ok := judgeWithCache(rctx, nil, cfg, nil, f.complete, "Bash", sshCmd); !ok || dec.Action != "ask" || f.calls != 2 {
		t.Fatalf("non-routine runtime-egress call = (%+v, %v) calls=%d, want completer call", dec, ok, f.calls)
	}
	_ = context.Background()
}
