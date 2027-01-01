package agents

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	kernelTool "github.com/telagod/safeguard/kernel/tool"
	"github.com/telagod/safeguard/next/credvault"
	"github.com/telagod/safeguard/next/store"
)

// buildCredentialTools gives every Bot direct access to the credential vault:
// search with full plaintext + liveness status, and host-side single-key
// liveness re-probe (through the platform egress proxy + compliance gate).
// This exists so Bots never have to launch a Docker verification worker just
// to read or re-check a stored key.
func (s *Service) buildCredentialTools() []*kernelTool.Tool {
	vault := func() *credvault.Service {
		if s.mgr == nil {
			return nil
		}
		return s.mgr.CredVault()
	}
	return []*kernelTool.Tool{
		{
			Name:        "search_credentials",
			Description: "Search the platform credential vault and return FULL PLAINTEXT secrets plus liveness status (available/pending/dead group, status_class, provider, kind, identity hint, source run/task). Filter by keyword q (matches secret plaintext, provider, kind, identity hint, source path/url), group, status_class, category, provider. Read-only; never probes. Use this instead of launching a worker just to see or copy a stored credential.",
			Parameters: objSchema(map[string]any{
				"q":            strProp("keyword: secret plaintext substring, provider, kind, identity hint, source URL/path"),
				"group":        strProp("optional group filter: available | pending | dead"),
				"status_class": strProp("optional fine-grained status class, e.g. live_callable, live, revoked, oauth_revoked, unverified"),
				"category":     strProp("optional category filter: llm_key | cloud_iam | oauth_identity | dev_platform | app_saas | other"),
				"provider":     strProp("optional provider filter, e.g. aistudio, openai, anthropic, github, google_oauth, gcp_iam"),
				"limit":        intProp("max rows to return (default 20, max 100)"),
			}),
			ConcurrencySafe: true,
			Timeout:         20 * time.Second,
			Execute: func(c context.Context, args json.RawMessage) (string, error) {
				v := vault()
				if v == nil {
					return "credential vault is not initialized", nil
				}
				var in struct {
					Q           string `json:"q"`
					Group       string `json:"group"`
					StatusClass string `json:"status_class"`
					Category    string `json:"category"`
					Provider    string `json:"provider"`
					Limit       int    `json:"limit"`
				}
				if err := decodeArgs(args, &in); err != nil {
					return "", err
				}
				limit := in.Limit
				if limit <= 0 {
					limit = 20
				}
				if limit > 100 {
					limit = 100
				}
				f := store.CredentialFilter{
					Search:      strings.TrimSpace(in.Q),
					Group:       strings.TrimSpace(in.Group),
					StatusClass: strings.TrimSpace(in.StatusClass),
					Category:    strings.TrimSpace(in.Category),
					Provider:    strings.TrimSpace(in.Provider),
					Limit:       limit,
				}
				if f.Group == "all" {
					f.Group = ""
				}
				if f.StatusClass == "all" {
					f.StatusClass = ""
				}
				if f.Category == "all" {
					f.Category = ""
				}
				items, total, err := v.SearchPlaintext(c, f)
				if err != nil {
					return "", err
				}
				out := make([]map[string]any, 0, len(items))
				for _, it := range items {
					if it == nil {
						continue
					}
					out = append(out, credentialToolRow(it))
				}
				return nonceEnvelope(map[string]any{
					"total": total, "returned": len(out), "items": out,
					"note": "secret 为完整明文（主人要求凭据明文可读）。若需重新判活单个凭据请用 probe_credential，不要为此启动 worker。",
				}), nil
			},
		},
		{
			Name:        "probe_credential",
			Description: "Re-run host-side liveness verification for ONE stored credential (or a plaintext secret not yet in the vault). Runs through the platform egress proxy with compliance gate, takes a few seconds, returns updated status_class/detail. Does NOT use the Docker worker queue. Use this to verify a key instead of launching a worker.",
			Parameters: objSchema(map[string]any{
				"id":       intProp("credential id in vault (preferred)"),
				"secret":   strProp("plaintext secret if you do not know the id (will be stored in vault first if new)"),
				"provider": strProp("optional provider hint when using secret"),
				"base_url": strProp("optional custom gateway/base URL when using secret"),
			}),
			Timeout: 55 * time.Second,
			Execute: func(c context.Context, args json.RawMessage) (string, error) {
				v := vault()
				if v == nil {
					return "credential vault is not initialized", nil
				}
				var in struct {
					ID       int64  `json:"id"`
					Secret   string `json:"secret"`
					Provider string `json:"provider"`
					BaseURL  string `json:"base_url"`
				}
				if err := decodeArgs(args, &in); err != nil {
					return "", err
				}
				in.Secret = strings.TrimSpace(in.Secret)
				if in.ID <= 0 && in.Secret == "" {
					return "", errors.New("id or secret is required")
				}
				var cred *store.Credential
				var err error
				if in.ID > 0 {
					cred, err = v.ProbeByID(c, in.ID)
				} else {
					// Find existing by plaintext or ingest it first (manual source bypasses auto-harvest noise filter).
					existing, gerr := v.GetBySecret(c, in.Secret)
					if gerr == nil && existing != nil {
						cred, err = v.ProbeByID(c, existing.ID)
					} else {
						ing, ierr := v.Ingest(c, &store.Credential{
							Secret: in.Secret, Provider: in.Provider, BaseURL: in.BaseURL,
							Kind: "credential", SourceKind: "manual", Status: "unverified",
						})
						if ierr != nil {
							return "", ierr
						}
						cred, err = v.ProbeByID(c, ing.ID)
					}
				}
				if err != nil {
					return "", err
				}
				return nonceEnvelope(map[string]any{
					"item": credentialToolRow(cred),
					"note": "已完成宿主侧判活（经代理沙箱，不走 Docker 队列）。",
				}), nil
			},
		},
	}
}

func credentialToolRow(c *store.Credential) map[string]any {
	if c == nil {
		return nil
	}
	row := map[string]any{
		"id": c.ID, "secret": c.Secret, "provider": c.Provider, "kind": c.Kind,
		"status": c.Status, "status_class": c.StatusClass, "status_detail": c.StatusDetail,
		"group": store.GroupForClass(c.StatusClass), "http_status": c.HTTPStatus,
		"category": c.Category, "identity_hint": c.IdentityHint,
		"base_url": c.BaseURL, "source_url": c.SourceURL, "source_path": c.SourcePath,
		"run_id": c.RunID, "item_id": c.ItemID, "bot_id": c.BotID, "source_kind": c.SourceKind,
		"model_callable": c.ModelCallable, "spend_usd": c.SpendUSD,
	}
	if c.LastCheckedAt != nil {
		row["last_checked_at"] = c.LastCheckedAt.UTC().Format(time.RFC3339)
	}
	return row
}
