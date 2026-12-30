package manager

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/telagod/safeguard/kernel/orch"
	"github.com/telagod/safeguard/next/cve"
	"github.com/telagod/safeguard/next/store"
)

// startCVEBroker registers ./.orch-bin/orch-cve and runs a file-bridge broker that
// queries the host CVE engine (OSV + GHSA + KEV + EPSS + Exploit-DB + Nuclei) and,
// for `poc` requests, writes returned PoC scripts / nuclei YAMLs into <work>/pocs/<CVE>/
// so sandbox workers can read and adapt them directly.
func (m *Manager) startCVEBroker(ctx context.Context, r *store.Run) func(*orch.Config) {
	return func(cfg *orch.Config) {
		if cfg.ExtraHelpers == nil {
			cfg.ExtraHelpers = map[string]string{}
		}
		cfg.ExtraHelpers["orch-cve"] = orchCVEHelper
		cfg.ExtraPromptTail = strings.TrimSpace(cfg.ExtraPromptTail + "\n\n" + cvePromptTail)
		if m.cfg.WorkspaceRoot == "" {
			return
		}
		leaf := filepath.Join(m.cfg.WorkspaceRoot, r.ID, "i"+itoa(r.RunSeq), "work")
		cveDir := filepath.Join(leaf, ".cve-bridge")
		for _, d := range []string{cveDir, filepath.Join(cveDir, "req"), filepath.Join(cveDir, "res")} {
			_ = os.MkdirAll(d, 0o1777)
			_ = os.Chmod(d, 0o1777)
		}
		go m.runCVEBroker(ctx, leaf)
	}
}

func itoa(n int64) string {
	return strconv.FormatInt(n, 10)
}
const cvePromptTail = `## CVE 情报与 PoC 武器库（主战场，优先于公开泄露捡垃圾）
沙箱内置 ./.orch-bin/orch-cve（由宿主侧连接免 Key 公开权威源 OSV.dev、GitHub Security Advisories、CVE.org List V5、CISA KEV、FIRST EPSS、Exploit-DB 与 nuclei-templates 模板库）：
- ./.orch-bin/orch-cve search "<产品>" --version <精确版本> [--eco PyPI|npm|Maven|Go]  — 精确匹配该产品+版本命中的 CVE（自动代码级区间比对，按 KEV 在野利用 / PoC 可用性 / EPSS 排序）
- ./.orch-bin/orch-cve detail <CVE-ID> --version <版本>  — 查看单个 CVE 详情与是否受影响
- ./.orch-bin/orch-cve poc <CVE-ID>    — 自动拉取公开 Exploit-DB PoC 源码和对应 nuclei YAML 模板，并直接保存到当前工作目录 pocs/<CVE-ID>/ 下（先读源码理解请求结构、审计无恶意反连后再改造复测目标）
- ./.orch-bin/orch-cve poc_search "<关键词>" — 按产品/软件名在 Exploit-DB 检索 PoC 并保存到 pocs/
纪律：公开面盲搜 HF/GitHub/Gist 泄露 Key 产出极低且蜜罐多，只作顺带补充；主线必须走「精确组件版本指纹 → orch-cve 匹配 CVE → 精确 PoC 复测与链式深挖」。`

func (m *Manager) runCVEBroker(ctx context.Context, leafWork string) {
	cveRoot := filepath.Join(leafWork, ".cve-bridge")
	reqDir := filepath.Join(cveRoot, "req")
	resDir := filepath.Join(cveRoot, "res")
	pocsDir := filepath.Join(leafWork, "pocs")
	for _, d := range []string{reqDir, resDir, pocsDir} {
		_ = os.MkdirAll(d, 0o1777)
		_ = os.Chmod(d, 0o1777)
	}
	t := time.NewTicker(300 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		entries, err := os.ReadDir(reqDir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			reqPath := filepath.Join(reqDir, e.Name())
			raw, rerr := os.ReadFile(reqPath)
			if rerr != nil {
				continue
			}
			_ = os.Remove(reqPath) // claim
			id := strings.TrimSuffix(e.Name(), ".json")
			if !isSafeBridgeID(id) {
				continue
			}
			var req struct {
				ID  string `json:"id"`
				Cmd string `json:"cmd"`
			}
			_ = json.Unmarshal(raw, &req)
			resp := map[string]any{"id": id, "ok": false}
			cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			out, savedFiles, xerr := m.executeCVEBridge(cctx, req.Cmd, pocsDir)
			cancel()
			if xerr != nil {
				resp["error"] = xerr.Error()
			} else {
				resp["ok"] = true
				resp["output"] = out
				if len(savedFiles) > 0 {
					resp["saved_files"] = savedFiles
				}
			}
			b, _ := json.Marshal(resp)
			tmp := filepath.Join(resDir, id+".json.tmp")
			if os.WriteFile(tmp, b, 0o666) == nil {
				_ = os.Chmod(tmp, 0o666)
				_ = os.Rename(tmp, filepath.Join(resDir, id+".json"))
			}
		}
	}
}

func (m *Manager) executeCVEBridge(ctx context.Context, cmd, pocsDir string) (string, []string, error) {
	fields := strings.Fields(cmd)
	if len(fields) >= 1 && (fields[0] == "poc" || fields[0] == "poc_search") {
		var req cve.PoCRequest
		if fields[0] == "poc" {
			if len(fields) < 2 {
				return "", nil, nilErr("usage: poc <CVE-ID>")
			}
			req.CVEID = fields[1]
		} else {
			req.Keyword = strings.Join(fields[1:], " ")
		}
		files, rec, err := m.cveEng.FetchPoC(ctx, req)
		if err != nil {
			return "", nil, err
		}
		sub := req.CVEID
		if sub == "" {
			sub = "search"
		}
		dstDir := filepath.Join(pocsDir, sanitizeFilename(sub))
		_ = os.MkdirAll(dstDir, 0o777)
		_ = os.Chmod(dstDir, 0o777)
		var saved []string
		for _, f := range files {
			fn := sanitizeFilename(f.Filename)
			fp := filepath.Join(dstDir, fn)
			if os.WriteFile(fp, []byte(f.Content), 0o644) == nil {
				_ = os.Chmod(fp, 0o644)
				// Return sandbox-friendly relative path (work dir is cwd).
				saved = append(saved, "pocs/"+sanitizeFilename(sub)+"/"+fn)
			}
		}
		out := map[string]any{
			"saved_files": saved,
			"source_url_note": "PoC 代码来自公开 Exploit-DB / nuclei-templates；执行或改造前先阅读源码确认其目标参数指向当前授权目标，禁止把外带地址改写成第三方域名。",
		}
		if rec != nil {
			out["cve"] = rec.CVEID
			out["title"] = rec.Title
			out["kev"] = rec.KEV
			out["cvss"] = rec.CVSSScore
			out["nuclei_template"] = rec.NucleiTemplate
			out["nuclei_cmd"] = "nuclei -duc -ni -id " + rec.CVEID + " -u <TARGET_URL> -rl 20 -timeout 8 -jsonl -o " + sanitizeFilename(rec.CVEID) + "-nuclei.jsonl"
			if rec.NucleiTemplate == "" {
				out["nuclei_cmd"] = ""
			}
		}
		if len(files) == 0 {
			out["hint"] = "公开 Exploit-DB/nuclei 未收录该 CVE 现成脚本；参考 record.references / poc_links 中的 GitHub advisory 或补丁 commit 链接（用 curl 拉 patch diff）自行推导 PoC，或用 web_search 查 PoC。"
			out["references"] = recReferences(rec)
		}
		b, _ := json.Marshal(out)
		return string(b), saved, nil
	}
	out, err := m.cveEng.Execute(ctx, cmd)
	return out, nil, err
}

func recReferences(r *cve.VulnRecord) []string {
	if r == nil {
		return nil
	}
	return r.References
}

func nilErr(msg string) error { return errors.New(msg) }

func sanitizeFilename(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		}
	}
	s = b.String()
	if strings.HasPrefix(s, ".") || s == "" {
		return "poc"
	}
	return s
}

const orchCVEHelper = `#!/usr/bin/env python3
"""orch-cve: query host-side CVE intelligence and download public PoC files into pocs/.

Usage:
  orch-cve search "<product>" [--version <ver>] [--eco PyPI|npm|Maven|Go] [--limit N]
  orch-cve detail <CVE-ID> [--version <ver>]
  orch-cve match <CVE-ID> <version>
  orch-cve poc <CVE-ID>           # saves scripts under ./pocs/<CVE-ID>/
  orch-cve poc_search "<keyword>" # searches Exploit-DB and saves scripts
"""
import json, os, sys, time, uuid

_script_dir = os.path.dirname(os.path.abspath(__file__))
if os.path.basename(_script_dir) == '.orch-bin':
    WORK = os.path.dirname(_script_dir)
    BASE = os.path.join(WORK, '.cve-bridge')
else:
    WORK = os.getcwd()
    BASE = os.path.join(os.getcwd(), '.cve-bridge')
REQ = os.path.join(BASE, 'req')
RES = os.path.join(BASE, 'res')

def main():
    args = sys.argv[1:]
    if not args or args[0] in ('-h', '--help'):
        print(__doc__)
        return 0
    cmd = ' '.join(a for a in args).strip()
    os.makedirs(REQ, exist_ok=True)
    rid = uuid.uuid4().hex
    req_path = os.path.join(REQ, rid + '.json')
    tmp = req_path + '.tmp'
    with open(tmp, 'w', encoding='utf-8') as f:
        json.dump({'id': rid, 'cmd': cmd}, f)
    os.rename(tmp, req_path)
    res_path = os.path.join(RES, rid + '.json')
    deadline = time.time() + 36
    while time.time() < deadline:
        if os.path.exists(res_path):
            try:
                data = json.load(open(res_path, encoding='utf-8'))
            finally:
                try:
                    os.remove(res_path)
                except OSError:
                    pass
            if data.get('ok'):
                out = data.get('output', '')
                print(out)
                sf = data.get('saved_files') or []
                if sf:
                    sys.stderr.write('Saved PoC files in ./pocs/: ' + ', '.join(sf) + '\n')
                return 0
            print('ERROR: ' + str(data.get('error', 'unknown error')))
            return 1
        time.sleep(0.25)
    print('ERROR: host did not answer the cve request in time')
    return 2

if __name__ == '__main__':
    sys.exit(main())
`
