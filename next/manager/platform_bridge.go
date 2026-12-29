package manager

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/telagod/safeguard/next/platformtools"
	"github.com/telagod/safeguard/next/store"
)

// startPlatformBridge configures ExtraHelpers and starts the broker goroutine.
func (m *Manager) startPlatformBridge(ctx context.Context, r *store.Run, workDir string) string {
	b := platformtools.New(m.store)
	bridgeDir := filepath.Join(workDir, ".platform-bridge")
	// Bridge dir must live INSIDE workDir (mounted into sandbox); chmod 0777 for uid 10001 access.
	_ = os.MkdirAll(filepath.Join(bridgeDir, "req"), 0o777)
	_ = os.MkdirAll(filepath.Join(bridgeDir, "res"), 0o777)
	_ = os.Chmod(bridgeDir, 0o1777)
	_ = os.Chmod(filepath.Join(bridgeDir, "req"), 0o1777)
	_ = os.Chmod(filepath.Join(bridgeDir, "res"), 0o1777)
	_ = os.Chmod(bridgeDir, 0o777)
	_ = os.Chmod(filepath.Join(bridgeDir, "req"), 0o777)
	_ = os.Chmod(filepath.Join(bridgeDir, "res"), 0o777)
	_ = os.MkdirAll(filepath.Join(bridgeDir, "res"), 0o777)
	go m.runPlatformBroker(ctx, r, bridgeDir, b)
	return bridgeDir
}

type bridgeRequest struct {
	ID      string            `json:"id"`
	Op      string            `json:"op"`
	Method  string            `json:"method"`
	URL     string            `json:"url"`
	Body    string            `json:"body"`
	Headers map[string]string `json:"headers"`
	Timeout int               `json:"timeout"`

	Assets []platformtools.AssetInput `json:"assets"`
	Q      string                     `json:"q"`
	Host   string                     `json:"host"`
	Status int                        `json:"status"`
	Limit  int                        `json:"limit"`
	IDNum  int64                      `json:"id_num"`
	Type   string                     `json:"type"`
}

func (m *Manager) runPlatformBroker(ctx context.Context, r *store.Run, bridgeDir string, b *platformtools.Service) {
	reqDir := filepath.Join(bridgeDir, "req")
	resDir := filepath.Join(bridgeDir, "res")
	// Keep broker alive for the whole run (no 30-min cap like OSINT quota) until run ctx ends.
	t := time.NewTicker(250 * time.Millisecond)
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
			_ = os.Remove(reqPath)
			var req bridgeRequest
			_ = json.Unmarshal(raw, &req)
			// Never trust JSON id for file paths: use the claimed filename stem only and validate hex/alnum.
			id := strings.TrimSuffix(e.Name(), ".json")
			if !isSafeBridgeID(id) {
				continue
			}
			resp := map[string]any{"id": id, "ok": false}
			cctx, cancel := context.WithTimeout(ctx, 100*time.Second)
			switch req.Op {
			case "http":
				rec, xerr := b.ExecuteHTTPRequest(cctx, r, req.Method, req.URL, req.Body, req.Headers, req.Timeout)
				if xerr != nil {
					resp["error"] = xerr.Error()
				} else {
					resp["ok"] = true
					resp["result"] = map[string]any{
						"status": rec.StatusCode, "headers": rec.RespHeaders,
						"body": rec.RespBody, "duration_ms": rec.DurationMS, "record_id": rec.ID,
					}
				}
			case "record_assets":
				assets, xerr := b.RecordAssets(cctx, req.Assets, r.ID, "sandbox_agent")
				if xerr != nil {
					resp["error"] = xerr.Error()
				} else {
					resp["ok"] = true
					resp["result"] = map[string]any{"saved": len(assets), "items": assets}
				}
			case "list_assets":
				items, total, xerr := m.store.QueryAssets(cctx, store.AssetFilter{Type: req.Type, Q: req.Q, Limit: req.Limit})
				if xerr != nil {
					resp["error"] = xerr.Error()
				} else {
					resp["ok"] = true
					resp["result"] = map[string]any{"total": total, "items": items}
				}
			case "traffic_search":
				items, xerr := b.TrafficSearch(cctx, req.Q, req.Host, req.Method, req.Status, req.Limit)
				if xerr != nil {
					resp["error"] = xerr.Error()
				} else {
					resp["ok"] = true
					resp["result"] = map[string]any{"count": len(items), "items": items}
				}
			case "traffic_get":
				rec, xerr := b.TrafficGet(cctx, req.IDNum)
				if xerr != nil {
					resp["error"] = xerr.Error()
				} else {
					resp["ok"] = true
					resp["result"] = rec
				}
			default:
				resp["error"] = "unknown op " + req.Op
			}
			cancel()
			out, _ := json.Marshal(resp)
			tmp := filepath.Join(resDir, id+".json.tmp")
			if os.WriteFile(tmp, out, 0o666) == nil {
				_ = os.Rename(tmp, filepath.Join(resDir, id+".json"))
			}
		}
	}
}

const platformPromptTail = `Platform bridge tools available in sandbox (run via bash, PREFER ./.orch-bin/orch-platform http over bare curl so every request is recorded into the Traffic ledger and visible to Bots):
- ./.orch-bin/orch-platform http <METHOD> <URL> [-d '<body>'] [-H 'K: V']... — executes HTTP request on the host (respecting this run's scope), records full request/response into the Traffic ledger and returns status/headers/body JSON. Supports full HTTPS without proxy CA issues.
- ./.orch-bin/orch-platform traffic_search [--q 'text'] [--host 'domain'] [--limit 20] — search recorded HTTP requests/responses across runs.
- ./.orch-bin/orch-platform traffic_get <id> — read full request/response body of a recorded exchange.
- ./.orch-bin/orch-platform record_assets '<json array of asset objects>' — persist discovered assets (type: subdomain|root_domain|ip|service|endpoint|app, plus domain/ip/port/url/status_code/page_title/technologies) into the shared Asset Inventory so Bots can hand them off.
- ./.orch-bin/orch-platform list_assets [--type service] [--q 'keyword'] [--limit 30] — query the shared Asset Inventory.
Never invent a fictional tool named report_finding: report verified findings with the CLAIM text format, and call record_assets for discovered assets.`

const orchPlatformHelper = `#!/usr/bin/env python3
"""orch-platform: bridge sandbox agent to host platform capabilities (HTTP recorder, assets, traffic search)."""
import json, os, sys, time, uuid

BASE = '.platform-bridge'
REQ = os.path.join(BASE, 'req')
RES = os.path.join(BASE, 'res')

def call(payload, timeout=110):
    os.makedirs(REQ, exist_ok=True)
    rid = uuid.uuid4().hex
    tmp = os.path.join(REQ, rid + '.json.tmp')
    with open(tmp, 'w') as f:
        json.dump(payload, f)
    os.rename(tmp, os.path.join(REQ, rid + '.json'))
    out = os.path.join(RES, rid + '.json')
    deadline = time.time() + timeout
    while time.time() < deadline:
        if os.path.exists(out):
            try:
                with open(out) as f:
                    return json.load(f)
            except Exception:
                time.sleep(0.1)
        time.sleep(0.2)
    return {'ok': False, 'error': 'host bridge timeout'}

def main():
    args = sys.argv[1:]
    if not args or args[0] in ('-h', '--help'):
        print(__doc__)
        return 0
    op = args[0]
    if op == 'http':
        if len(args) < 3:
            print('usage: orch-platform http <METHOD> <URL> [-d body] [-H "K: V"]', file=sys.stderr)
            return 2
        method, url = args[1], args[2]
        body, headers = '', {}
        i = 3
        while i < len(args):
            a = args[i]
            if a in ('-d', '--data') and i + 1 < len(args):
                body = args[i + 1]
                i += 2
            elif a in ('-H', '--header') and i + 1 < len(args):
                kv = args[i + 1].split(':', 1)
                if len(kv) == 2:
                    headers[kv[0].strip()] = kv[1].strip()
                i += 2
            else:
                i += 1
        r = call({'id': uuid.uuid4().hex, 'op': 'http', 'method': method, 'url': url, 'body': body, 'headers': headers})
        print(json.dumps(r.get('result', r), ensure_ascii=False, indent=2))
        return 0 if r.get('ok') else 1
    elif op == 'traffic_search':
        payload = {'id': uuid.uuid4().hex, 'op': 'traffic_search', 'limit': 20}
        i = 1
        while i < len(args):
            k = args[i]
            v = args[i + 1] if i + 1 < len(args) else ''
            if k in ('--q', '-q'): payload['q'] = v
            elif k == '--host': payload['host'] = v
            elif k == '--limit':
                try: payload['limit'] = int(v)
                except Exception: pass
            i += 2
        r = call(payload)
        print(json.dumps(r.get('result', r), ensure_ascii=False, indent=2))
        return 0 if r.get('ok') else 1
    elif op == 'traffic_get':
        tid = int(args[1]) if len(args) > 1 else 0
        r = call({'id': uuid.uuid4().hex, 'op': 'traffic_get', 'id_num': tid})
        print(json.dumps(r.get('result', r), ensure_ascii=False, indent=2))
        return 0 if r.get('ok') else 1
    elif op == 'record_assets':
        raw = args[1] if len(args) > 1 else '[]'
        assets = json.loads(raw)
        if isinstance(assets, dict): assets = [assets]
        r = call({'id': uuid.uuid4().hex, 'op': 'record_assets', 'assets': assets})
        print(json.dumps(r.get('result', r), ensure_ascii=False, indent=2))
        return 0 if r.get('ok') else 1
    elif op == 'list_assets':
        payload = {'id': uuid.uuid4().hex, 'op': 'list_assets', 'limit': 30}
        i = 1
        while i < len(args):
            k = args[i]
            v = args[i + 1] if i + 1 < len(args) else ''
            if k == '--type': payload['type'] = v
            elif k in ('--q', '-q'): payload['q'] = v
            elif k == '--limit':
                try: payload['limit'] = int(v)
                except Exception: pass
            i += 2
        r = call(payload)
        print(json.dumps(r.get('result', r), ensure_ascii=False, indent=2))
        return 0 if r.get('ok') else 1
    print('unknown op: ' + op, file=sys.stderr)
    return 2

if __name__ == '__main__':
    sys.exit(main())
`

func isSafeBridgeID(s string) bool {
	if len(s) < 8 || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}
