package agents

import (
	"context"

	"encoding/json"
	"github.com/telagod/safeguard/next/intel"
	"strings"
	"time"

	kernelTool "github.com/telagod/safeguard/kernel/tool"
	"github.com/telagod/safeguard/next/platformtools"
	"github.com/telagod/safeguard/next/store"
)

// buildPlatformTools adds native asset-inventory and traffic-recording tools to Bots.
func (s *Service) buildPlatformTools() []*kernelTool.Tool {
	pt := platformtools.New(s.st)
	out := s.buildIntelTools()
	return append(out, []*kernelTool.Tool{
		{
			Name: "list_assets", Description: "Query the shared Asset Inventory (subdomains, root domains, IPs, services, endpoints, apps) accumulated across runs and Bots. Read-only.",
			Parameters: objSchema(map[string]any{
				"type": strProp("optional: root_domain|subdomain|ip|service|endpoint|app"), "q": strProp("keyword search (domain/ip/url/title)"),
				"min_score": intProp("minimum triage score"), "limit": intProp("max items (default 30)"),
			}),
			ConcurrencySafe: true, Timeout: 15 * time.Second,
			Execute: func(c context.Context, args json.RawMessage) (string, error) {
				var b struct {
					Type, Q  string
					MinScore int
					Limit    int
				}
				// decode via map for typed fields
				var raw map[string]any
				_ = json.Unmarshal(args, &raw)
				b.Type, _ = raw["type"].(string)
				b.Q, _ = raw["q"].(string)
				b.MinScore = int(numField(raw, "min_score"))
				b.Limit = int(numField(raw, "limit"))
				items, total, err := s.st.QueryAssets(c, store.AssetFilter{Type: b.Type, Q: b.Q, MinScore: b.MinScore, Limit: b.Limit})
				if err != nil {
					return "", err
				}
				return nonceEnvelope(map[string]any{"total": total, "items": items}), nil
			},
		},
		{
			Name: "record_assets", Description: "Save discovered assets (domains, IPs, services, endpoints) into the shared Asset Inventory so other Bots can find and target them.",
			Parameters: objSchema(map[string]any{
				"assets": map[string]any{"type": "array", "items": map[string]any{
					"type": "object", "properties": map[string]any{
						"type": strProp("subdomain|root_domain|ip|service|endpoint|app"), "domain": strProp("domain"),
						"ip": strProp("ip"), "port": intProp("port"), "url": strProp("url"),
						"status_code": intProp("http status"), "page_title": strProp("title"), "service_name": strProp("service"),
					}, "required": []string{},
				}},
			}, "assets"),
			Timeout: 20 * time.Second,
			Execute: func(c context.Context, args json.RawMessage) (string, error) {
				var body struct {
					Assets []platformtools.AssetInput `json:"assets"`
				}
				if err := decodeArgs(args, &body); err != nil {
					return "", err
				}
				items, err := pt.RecordAssets(c, body.Assets, "", "bot")
				if err != nil {
					return "", err
				}
				return nonceEnvelope(map[string]any{"saved": len(items)}), nil
			},
		},
		{
			Name: "traffic_search", Description: "Search recorded HTTP request/response exchanges from runs and platform http_request calls. Read-only.",
			Parameters: objSchema(map[string]any{
				"q": strProp("search string in URL or body"), "host": strProp("host filter"), "method": strProp("HTTP method"),
				"status": intProp("exact HTTP status"), "limit": intProp("max results (default 15)"),
			}),
			ConcurrencySafe: true, Timeout: 15 * time.Second,
			Execute: func(c context.Context, args json.RawMessage) (string, error) {
				var raw map[string]any
				_ = json.Unmarshal(args, &raw)
				items, err := pt.TrafficSearch(c, strField(raw, "q"), strField(raw, "host"), strField(raw, "method"), int(numField(raw, "status")), int(numField(raw, "limit")))
				if err != nil {
					return "", err
				}
				return nonceEnvelope(map[string]any{"count": len(items), "items": items}), nil
			},
		},
		{
			Name: "traffic_get", Description: "Get the full request/response headers and body of one recorded HTTP exchange by record ID. Read-only.",
			Parameters:      objSchema(map[string]any{"id": intProp("traffic record id")}, "id"),
			ConcurrencySafe: true, Timeout: 15 * time.Second,
			Execute: func(c context.Context, args json.RawMessage) (string, error) {
				var raw map[string]any
				_ = json.Unmarshal(args, &raw)
				rec, err := pt.TrafficGet(c, int64(numField(raw, "id")))
				if err != nil {
					return "", err
				}
				return nonceEnvelope(map[string]any{"record": rec}), nil
			},
		},
		{
			Name: "http_request", Description: "Send an HTTP request from the host (subject to scope & SSRF checks) and record full headers/body into Traffic so it can be retrieved later with traffic_get. For heavy probing prefer launch_run in the sandbox.",
			Parameters: objSchema(map[string]any{
				"method": strProp("GET|POST|PUT|DELETE|OPTIONS|HEAD"), "url": strProp("full http(s) URL"),
				"body": strProp("request body (optional)"), "headers": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
			}, "method", "url"),
			Timeout: 45 * time.Second,
			Execute: func(c context.Context, args json.RawMessage) (string, error) {
				var b struct {
					Method  string            `json:"method"`
					URL     string            `json:"url"`
					Body    string            `json:"body"`
					Headers map[string]string `json:"headers"`
				}
				if err := decodeArgs(args, &b); err != nil {
					return "", err
				}
				rec, err := pt.ExecuteHTTPRequest(c, nil, b.Method, b.URL, b.Body, b.Headers, 25)
				if err != nil {
					return nonceEnvelope(map[string]any{"error": err.Error(), "record_id": recID(rec), "status": statusOf(rec)}), nil
				}
				return nonceEnvelope(map[string]any{"record_id": rec.ID, "status": rec.StatusCode, "duration_ms": rec.DurationMS, "body": truncRunes(rec.RespBody, 6000)}), nil
			},
		},
	}...)
}

func numField(m map[string]any, k string) float64 {
	switch v := m[k].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case string:
		var f float64
		for _, ch := range v {
			if ch >= '0' && ch <= '9' {
				f = f*10 + float64(ch-'0')
			} else {
				break
			}
		}
		return f
	}
	return 0
}

func strField(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

func recID(r *store.HTTPRecord) int64 {
	if r == nil {
		return 0
	}
	return r.ID
}
func statusOf(r *store.HTTPRecord) int {
	if r == nil {
		return 0
	}
	return r.StatusCode
}

func (s *Service) buildAttachmentReadTool() *kernelTool.Tool {
	return &kernelTool.Tool{
		Name: "read_chat_attachment", Description: "Read a file/image attachment uploaded by the operator in chat. For images runs OCR text extraction (Chinese + English). Pass file_url (e.g. /api/uploads/xxx.png) or filename.",
		Parameters:      objSchema(map[string]any{"file": strProp("file_url like /api/uploads/name.ext or bare filename")}, "file"),
		ConcurrencySafe: true,
		Execute: func(ctx context.Context, args json.RawMessage) (string, error) {
			var in struct {
				File string `json:"file"`
			}
			_ = json.Unmarshal(args, &in)
			name := strings.TrimSpace(in.File)
			if idx := strings.LastIndex(name, "/"); idx >= 0 {
				name = name[idx+1:]
			}
			data, full, err := s.ReadUploadedFile(name)
			if err != nil {
				return "", err
			}
			ext := strings.ToLower(filepathExt(name))
			if ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".webp" || ext == ".gif" || ext == ".bmp" {
				txt := OCRImageFile(full)
				return jsonResult(map[string]any{"name": name, "type": "image", "size": len(data), "ocr_text": truncRunes(txt, 8000)}, nil)
			}
			if len(data) > 65536 {
				data = data[:65536]
			}
			return jsonResult(map[string]any{"name": name, "size": len(data), "content": string(data)}, nil)
		},
	}
}

func filepathExt(name string) string {
	for i := len(name) - 1; i >= 0; i-- {
		if name[i] == '.' {
			return name[i:]
		}
		if name[i] == '/' {
			break
		}
	}
	return ""
}

// buildIntelTools gives every Bot native internet search, Shodan and FOFA tools on the host side.
// API keys never leave the host; providers respect settings.Intel enabled flags and proxies.
func (s *Service) buildIntelTools() []*kernelTool.Tool {
	svc := func() *intel.Service { return s.mgr.Intel() }
	return []*kernelTool.Tool{
		{
			Name:        "web_search",
			Description: "Search the public internet (configured provider: Keenable / Brave / Tavily / DuckDuckGo) for vulnerability intel, CVE details, PoC references, product docs or news. Runs on the host, not inside sandbox. Use whenever you need up-to-date public information.",
			Parameters: objSchema(map[string]any{
				"query": strProp("search query, e.g. 'CVE-2025-xxxx poc' or product name vulnerability"),
				"limit": intProp("max results (default 8, max 20)"),
			}, "query"),
			ConcurrencySafe: true,
			Execute: func(ctx context.Context, args json.RawMessage) (string, error) {
				var in struct {
					Query string `json:"query"`
					Limit int    `json:"limit"`
				}
				_ = json.Unmarshal(args, &in)
				cctx, cancel := context.WithTimeout(ctx, 35*time.Second)
				defer cancel()
				res, err := svc().WebSearch(cctx, in.Query, in.Limit)
				return jsonResult(map[string]any{"provider": "web_search", "count": len(res), "results": res}, err)
			},
		},
		{
			Name:        "shodan_search",
			Description: "Search Shodan for internet-facing hosts, open ports, banners or services (e.g. product name, http.title, port). Requires Shodan enabled in settings.",
			Parameters: objSchema(map[string]any{
				"query": strProp("Shodan query syntax"),
				"page":  intProp("page number, default 1"),
			}, "query"),
			ConcurrencySafe: true,
			Execute: func(ctx context.Context, args json.RawMessage) (string, error) {
				var in struct {
					Query string `json:"query"`
					Page  int    `json:"page"`
				}
				_ = json.Unmarshal(args, &in)
				cctx, cancel := context.WithTimeout(ctx, 35*time.Second)
				defer cancel()
				res, err := svc().ShodanSearch(cctx, in.Query, in.Page)
				return jsonResult(map[string]any{"count": len(res), "results": res}, err)
			},
		},
		{
			Name:            "shodan_host",
			Description:     "Look up details (ports, services, banners, org, location) for a specific IP address on Shodan. Read-only passive lookup.",
			Parameters:      objSchema(map[string]any{"ip": strProp("IPv4 or IPv6 address")}, "ip"),
			ConcurrencySafe: true,
			Execute: func(ctx context.Context, args json.RawMessage) (string, error) {
				var in struct {
					IP string `json:"ip"`
				}
				_ = json.Unmarshal(args, &in)
				cctx, cancel := context.WithTimeout(ctx, 35*time.Second)
				defer cancel()
				res, err := svc().ShodanHost(cctx, in.IP)
				return jsonResult(map[string]any{"ip": in.IP, "results": res}, err)
			},
		},
		{
			Name:            "fofa_search",
			Description:     "Search FOFA for internet-exposed assets by query syntax (e.g. domain=\"example.com\" or app=\"nginx\"). Requires FOFA enabled in settings.",
			Parameters:      objSchema(map[string]any{"query": strProp("FOFA query syntax"), "size": intProp("max results (default 20, max 50)")}, "query"),
			ConcurrencySafe: true,
			Execute: func(ctx context.Context, args json.RawMessage) (string, error) {
				var in struct {
					Query string `json:"query"`
					Size  int    `json:"size"`
				}
				_ = json.Unmarshal(args, &in)
				if in.Size <= 0 || in.Size > 50 {
					in.Size = 20
				}
				cctx, cancel := context.WithTimeout(ctx, 35*time.Second)
				defer cancel()
				res, err := svc().FofaSearch(cctx, in.Query, in.Size)
				return jsonResult(map[string]any{"count": len(res), "results": res}, err)
			},
		},
	}
}
