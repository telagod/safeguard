package orch

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"path"
	"strconv"
	"strings"
	"time"
)

//go:embed helpers/orch-payload.py
var helperPayloadPy string

//go:embed helpers/orch-diff.py
var helperDiffPy string

//go:embed helpers/orch-state.py
var helperStatePy string

//go:embed helpers/orch-check.py
var helperCheckPy string

// helperBinSubdir is the directory inside the agent's working directory where
// deterministic helper scripts are installed (accessible via bash as ./.orch-bin/...).
const helperBinSubdir = ".orch-bin"

// deploySandboxHelpers installs the built-in helper scripts into
// <sandboxWorkdir>/.orch-bin/ (0755) and syncs a compact ledger copy to
// <sandboxWorkdir>/.orch_ledger.json so `orch-state summary` shows live state.
// Zero extra model tools: all helpers run inside bash via Python3.
func (o *Orch) deploySandboxHelpers(ctx context.Context, sandboxWorkdir string) error {
	binDir := path.Join(sandboxWorkdir, helperBinSubdir)
	files := map[string]string{
		"orch-payload": helperPayloadPy,
		"orch-diff":    helperDiffPy,
		"orch-state":   helperStatePy,
		"orch-check":   helperCheckPy,
	}
	payload := map[string]string{}
	for name, content := range o.cfg.ExtraHelpers {
		// Only safe plain names (letters, digits, dash, underscore) and non-empty content.
		if !isValidHelperName(name) || strings.TrimSpace(content) == "" {
			continue
		}
		if _, exists := files[name]; exists {
			continue // never override built-in deterministic helpers
		}
		files[name] = content
	}
	for name, content := range files {
		payload[name] = base64.StdEncoding.EncodeToString([]byte(content))
	}
	meta, _ := json.Marshal(payload)
	// Pass metadata base64 in env chunks to avoid argv length limits
	env := map[string]string{}
	b64Meta := base64.StdEncoding.EncodeToString(meta)
	const chunk = 4096
	parts := (len(b64Meta) + chunk - 1) / chunk
	env["M_N"] = strconv.Itoa(parts)
	for i := 0; i < parts; i++ {
		s, e := i*chunk, (i+1)*chunk
		if e > len(b64Meta) {
			e = len(b64Meta)
		}
		env["M_"+strconv.Itoa(i)] = b64Meta[s:e]
	}
	py := "import os, json, base64\n" +
		"d = " + strconv.Quote(binDir) + "\n" +
		"os.makedirs(d, exist_ok=True)\n" +
		"n = int(os.environ.get('M_N', '0'))\n" +
		"raw = json.loads(base64.b64decode(''.join(os.environ.get('M_' + str(i), '') for i in range(n))).decode('utf-8'))\n" +
		"for name, b64 in raw.items():\n" +
		"    p = os.path.join(d, name)\n" +
		"    f = open(p, 'wb')\n" +
		"    f.write(base64.b64decode(b64))\n" +
		"    f.close()\n" +
		"    os.chmod(p, 0o755)\n" +
		"print('HELPERS_OK:' + str(len(raw)))\n"
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := o.backend.Exec(cctx, ExecRequest{
		Argv:      []string{"python3", "-c", py},
		Env:       env,
		Workdir:   sandboxWorkdir,
		TimeoutMS: 15_000,
	})
	if err != nil {
		return err
	}
	expectedMsg := "HELPERS_OK:" + strconv.Itoa(len(files))
	if res == nil || !strings.Contains(res.Stdout, expectedMsg) {
		return &helperDeployError{detail: stdoutOrEmpty(res)}
	}
	o.syncLedgerToSandbox(ctx, sandboxWorkdir)
	return nil
}

func isValidHelperName(name string) bool {
	if name == "" || len(name) > 64 || strings.HasPrefix(name, ".") {
		return false
	}
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

type helperDeployError struct{ detail string }

func (e *helperDeployError) Error() string { return "deploy helpers failed: " + e.detail }

func stdoutOrEmpty(r *ExecResponse) string {
	if r == nil {
		return "nil response"
	}
	return r.Stdout + r.Stderr
}

// syncLedgerToSandbox writes a compact JSON copy of the host ledger into
// <sandboxWorkdir>/.orch_ledger.json so orch-state summary reflects current host state.
func (o *Orch) syncLedgerToSandbox(ctx context.Context, sandboxWorkdir string) {
	if o.ledger == nil {
		return
	}
	hyps, dead := o.ledger.Snapshot()
	compact := map[string]any{
		"hypotheses": hyps,
		"dead_ends":  dead,
	}
	b, err := json.Marshal(compact)
	if err != nil {
		return
	}
	// Prefer direct host write onto shared bind mount (saves docker exec + python3 spawn per segment).
	if o.cfg.HostSyncLedger != nil {
		rel := path.Join(o.backend.RunDir(), "work", ".orch_ledger.json")
		if o.cfg.HostSyncLedger(rel, b) {
			return
		}
	}
	env := map[string]string{}
	b64 := base64.StdEncoding.EncodeToString(b)
	const chunk = 4096
	parts := (len(b64) + chunk - 1) / chunk
	env["L_N"] = strconv.Itoa(parts)
	for i := 0; i < parts; i++ {
		s, e := i*chunk, (i+1)*chunk
		if e > len(b64) {
			e = len(b64)
		}
		env["L_"+strconv.Itoa(i)] = b64[s:e]
	}
	py := "import os, base64\n" +
		"p = " + strconv.Quote(path.Join(sandboxWorkdir, ".orch_ledger.json")) + "\n" +
		"n = int(os.environ.get('L_N', '0'))\n" +
		"data = base64.b64decode(''.join(os.environ.get('L_' + str(i), '') for i in range(n)))\n" +
		"open(p, 'wb').write(data)\n"
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, _ = o.backend.Exec(cctx, ExecRequest{
		Argv:      []string{"python3", "-c", py},
		Env:       env,
		Workdir:   sandboxWorkdir,
		TimeoutMS: 8_000,
	})
}
