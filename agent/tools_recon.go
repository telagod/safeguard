package agent

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	acperm "github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/telagod/safeguard/verifier"
)

const (
	maxReconFileBytes  = 2 << 20 // 2 MiB max text/JS inspection per call
	maxReconBodyBytes  = 512 << 10
	maxReconSpiderPage = 30
)

var (
	reReconURL       = regexp.MustCompile(`https?://[^\s'"\x60<>()\]\}]+`)
	reReconWS        = regexp.MustCompile(`wss?://[^\s'"\x60<>()\]\}]+`)
	reReconAPIPath   = regexp.MustCompile(`['"\x60](/(?:api|v\d+|graphql|gql|oauth|auth|admin|internal|actuator|swagger|openapi)[A-Za-z0-9_./:?=&%-]*)['"\x60]`)
	reReconBucket    = regexp.MustCompile(`(?i)(?:[a-z0-9.-]+\.s3(?:[.-][a-z0-9-]+)?\.amazonaws\.com|storage\.googleapis\.com/[a-z0-9._-]+|[a-z0-9.-]+\.oss-[a-z0-9-]+\.aliyuncs\.com|s3://[a-z0-9.-]+|gs://[a-z0-9._-]+)`)
	reReconScriptSrc = regexp.MustCompile(`(?is)<script[^>]+src=["']([^"']+)["']`)
	reReconSourceMap = regexp.MustCompile(`(?m)//[#@]\s*sourceMappingURL=([^\s'"]+)`)
	reReconHref      = regexp.MustCompile(`(?is)<a[^>]+href=["']([^"'#]+)["']`)
	reReconForm      = regexp.MustCompile(`(?is)<form[^>]+action=["']([^"']+)["']`)
	reReconTitle     = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	reReconSecrets   = []struct {
		kind string
		re   *regexp.Regexp
	}{
		{"anthropic", regexp.MustCompile(`sk-ant-[A-Za-z0-9_\-]{20,}`)},
		{"openrouter", regexp.MustCompile(`sk-or-v1-[A-Za-z0-9]{20,}`)},
		{"openai", regexp.MustCompile(`sk-(?:proj-|svcacct-)?[A-Za-z0-9_\-]{20,}`)},
		{"groq", regexp.MustCompile(`gsk_[A-Za-z0-9]{24,}`)},
		{"gemini", regexp.MustCompile(`AIzaSy[A-Za-z0-9_\-]{25,}`)},
		{"github_pat", regexp.MustCompile(`(?:ghp_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,}|gho_[A-Za-z0-9]{30,})`)},
		{"gitlab_pat", regexp.MustCompile(`glpat-[A-Za-z0-9_\-]{18,}`)},
		{"slack_token", regexp.MustCompile(`xox[baprs]-[0-9A-Za-z\-]{16,}`)},
		{"stripe_key", regexp.MustCompile(`(?:sk_live|rk_live)_[0-9A-Za-z]{20,}`)},
		{"aws_access_key", regexp.MustCompile(`(?:AKIA|ASIA)[0-9A-Z]{16}`)},
	}
)

func readToolTC(name, desc string, schema map[string]any, run func(context.Context, json.RawMessage, *actool.ToolContext) (actool.Result, error)) actool.CoreTool {
	return actool.Build(actool.Spec{
		Name: name, Description: desc, Schema: schema,
		ReadOnly:    func(json.RawMessage) bool { return true },
		Concurrent:  func(json.RawMessage) bool { return true },
		Permissions: func(context.Context, json.RawMessage, acperm.Context) acperm.Decision { return acperm.Allowed() },
		Run:         run,
	})
}

func (t *ToolSet) readReconText(ctx context.Context, tc *actool.ToolContext, inlineText, relPath string) (string, string, error) {
	if strings.TrimSpace(inlineText) != "" {
		return inlineText, "inline", nil
	}
	p := strings.TrimSpace(relPath)
	if p == "" {
		return "", "", fmt.Errorf("either text or path is required")
	}
	if strings.ContainsRune(p, '\x00') || len(p) > 4096 {
		return "", "", fmt.Errorf("invalid path")
	}
	root := ""
	if tc != nil {
		root = tc.WorkingDir
	}
	if err := t.checkImportRoot(ctx, root); err != nil {
		return "", "", err
	}
	f, err := openScanOutputInBase(t.workBase, root, p)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxReconFileBytes))
	if err != nil {
		return "", "", err
	}
	return string(b), p, nil
}

// RouteExtractResult is the structured output of route_extract and JS harvesting.
type RouteExtractResult struct {
	Source       string             `json:"source,omitempty"`
	Routes       []string           `json:"routes"`
	URLs         []string           `json:"urls"`
	WebSockets   []string           `json:"websockets"`
	CloudBuckets []string           `json:"cloud_buckets"`
	TokenMatches []SecretProvenance `json:"token_matches"`
	TotalMatches int                `json:"total_matches"`
}

// SecretProvenance identifies a detected credential prefix and context line.
type SecretProvenance struct {
	Kind        string `json:"kind"`
	Masked      string `json:"masked"`
	Placeholder bool   `json:"placeholder"`
	Line        int    `json:"line,omitempty"`
	Context     string `json:"context,omitempty"`
}

func dedupSortedCap(in []string, capN int) []string {
	if len(in) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(strings.TrimRight(s, ".,;"))
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	slices.Sort(out)
	if capN > 0 && len(out) > capN {
		out = out[:capN]
	}
	return out
}

func maskSecret(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= 10 {
		return "****"
	}
	return s[:6] + "..." + s[len(s)-4:]
}

// ExtractRoutesAndSecrets statically extracts API routes, URLs, WebSockets, cloud buckets,
// and secret patterns from JS/HTML/config text.
func ExtractRoutesAndSecrets(text, source string) RouteExtractResult {
	var routes, urls, wss, buckets []string
	for _, m := range reReconAPIPath.FindAllStringSubmatch(text, -1) {
		if len(m) > 1 {
			routes = append(routes, m[1])
		}
	}
	urls = append(urls, reReconURL.FindAllString(text, -1)...)
	wss = append(wss, reReconWS.FindAllString(text, -1)...)
	buckets = append(buckets, reReconBucket.FindAllString(text, -1)...)

	var tokens []SecretProvenance
	seenTok := map[string]struct{}{}
	lines := strings.Split(text, "\n")
	for idx, line := range lines {
		for _, pat := range reReconSecrets {
			for _, m := range pat.re.FindAllString(line, -1) {
				if _, ok := seenTok[m]; ok {
					continue
				}
				seenTok[m] = struct{}{}
				excerpt := strings.TrimSpace(line)
				if len(excerpt) > 160 {
					excerpt = excerpt[:160] + "..."
				}
				// Redact raw secret payload inside context excerpt.
				excerpt = strings.ReplaceAll(excerpt, m, maskSecret(m))
				tokens = append(tokens, SecretProvenance{
					Kind:        pat.kind,
					Masked:      maskSecret(m),
					Placeholder: verifier.IsPlaceholderSecret(m),
					Line:        idx + 1,
					Context:     excerpt,
				})
				if len(tokens) >= 50 {
					break
				}
			}
			if len(tokens) >= 50 {
				break
			}
		}
		if len(tokens) >= 50 {
			break
		}
	}
	if tokens == nil {
		tokens = []SecretProvenance{}
	}

	res := RouteExtractResult{
		Source:       source,
		Routes:       dedupSortedCap(routes, 200),
		URLs:         dedupSortedCap(urls, 200),
		WebSockets:   dedupSortedCap(wss, 50),
		CloudBuckets: dedupSortedCap(buckets, 50),
		TokenMatches: tokens,
	}
	res.TotalMatches = len(res.Routes) + len(res.URLs) + len(res.WebSockets) + len(res.CloudBuckets) + len(res.TokenMatches)
	return res
}

func (t *ToolSet) routeExtract() actool.CoreTool {
	return readToolTC(
		"route_extract",
		"Statically extract API routes, GraphQL/Swagger paths, full URLs, WebSocket endpoints, cloud storage buckets (S3/GCS/OSS), and masked API credential candidates from inline text or a file relative to your working directory.",
		obj(map[string]any{
			"text": str("Inline JS/HTML/OpenAPI/text content to scan (optional if path is given)"),
			"path": str("Path to text/JS/HTML file relative to your working directory (optional if text is given)"),
		}),
		func(ctx context.Context, raw json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
			var in struct {
				Text string `json:"text"`
				Path string `json:"path"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return actool.Errorf("invalid input: " + err.Error()), nil
			}
			content, src, err := t.readReconText(ctx, tc, in.Text, in.Path)
			if err != nil {
				return actool.Errorf("route_extract: " + err.Error()), nil
			}
			return jsonResult(ExtractRoutesAndSecrets(content, src))
		},
	)
}

// ComputeTOTP generates an RFC 6238 TOTP code from a base32 secret.
func ComputeTOTP(secret string, at time.Time, period, digits int, algo string) (string, int, error) {
	clean := strings.ToUpper(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(secret), " ", ""), "-", ""))
	if clean == "" {
		return "", 0, fmt.Errorf("secret is required")
	}
	if pad := len(clean) % 8; pad != 0 {
		clean += strings.Repeat("=", 8-pad)
	}
	key, err := base32.StdEncoding.DecodeString(clean)
	if err != nil || len(key) == 0 {
		return "", 0, fmt.Errorf("invalid base32 secret: %w", err)
	}
	if period <= 0 {
		period = 30
	}
	if digits < 6 || digits > 8 {
		digits = 6
	}
	if at.IsZero() {
		at = time.Now().UTC()
	}

	var hfn func() hash.Hash
	switch strings.ToUpper(strings.TrimSpace(algo)) {
	case "", "SHA1":
		hfn = sha1.New
	case "SHA256":
		hfn = sha256.New
	case "SHA512":
		hfn = sha512.New
	default:
		return "", 0, fmt.Errorf("unsupported algorithm %q (expected SHA1, SHA256, SHA512)", algo)
	}

	unixSec := at.Unix()
	counter := uint64(unixSec / int64(period))
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	mac := hmac.New(hfn, key)
	mac.Write(msg[:])
	sum := mac.Sum(nil)

	offset := sum[len(sum)-1] & 0x0f
	codeInt := (int(sum[offset]&0x7f) << 24) |
		(int(sum[offset+1]&0xff) << 16) |
		(int(sum[offset+2]&0xff) << 8) |
		int(sum[offset+3]&0xff)

	mod := 1
	for i := 0; i < digits; i++ {
		mod *= 10
	}
	remaining := period - int(unixSec%int64(period))
	return fmt.Sprintf("%0*d", digits, codeInt%mod), remaining, nil
}

func (t *ToolSet) computeTOTP() actool.CoreTool {
	return readTool(
		"compute_totp",
		"Compute an RFC 6238 time-based one-time password (TOTP) code from a base32 MFA secret without shelling out to python/oathtool.",
		obj(map[string]any{
			"secret":    str("Base32 TOTP shared secret (spaces allowed)"),
			"digits":    intp("OTP digits (6-8, default 6)"),
			"period":    intp("Time step in seconds (default 30)"),
			"algorithm": str("Hash algorithm: SHA1 (default), SHA256, or SHA512"),
			"timestamp": intp("Optional Unix timestamp in seconds (defaults to now)"),
		}, "secret"),
		func(ctx context.Context, raw json.RawMessage) (actool.Result, error) {
			var in struct {
				Secret    string `json:"secret"`
				Digits    int    `json:"digits"`
				Period    int    `json:"period"`
				Algorithm string `json:"algorithm"`
				Timestamp int64  `json:"timestamp"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return actool.Errorf("invalid input: " + err.Error()), nil
			}
			ts := time.Now().UTC()
			if in.Timestamp > 0 {
				ts = time.Unix(in.Timestamp, 0).UTC()
			}
			if in.Period <= 0 {
				in.Period = 30
			}
			if in.Digits == 0 {
				in.Digits = 6
			}
			code, rem, err := ComputeTOTP(in.Secret, ts, in.Period, in.Digits, in.Algorithm)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return jsonResult(map[string]any{
				"code":              code,
				"digits":            in.Digits,
				"period":            in.Period,
				"valid_for_seconds": rem,
				"timestamp":         ts.Unix(),
			})
		},
	)
}

func (t *ToolSet) lookupSecretProvenance() actool.CoreTool {
	return readToolTC(
		"lookup_secret_provenance",
		"Classify a candidate API key or token using Gate-1 placeholder filtering and optionally correlate where it appeared inside inline text or a working-directory file.",
		obj(map[string]any{
			"secret": str("Candidate secret or API key string to classify"),
			"text":   str("Optional captured response/JS text to locate surrounding provenance context"),
			"path":   str("Optional relative file path under your working directory to search for provenance"),
		}, "secret"),
		func(ctx context.Context, raw json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
			var in struct {
				Secret string `json:"secret"`
				Text   string `json:"text"`
				Path   string `json:"path"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return actool.Errorf("invalid input: " + err.Error()), nil
			}
			dec := verifier.EvaluateGate1(0, 0, 0, "secret", "Provenance check", in.Secret, in.Secret, "")
			out := map[string]any{
				"masked":       maskSecret(in.Secret),
				"gate1_pass":   dec.Pass,
				"gate1_code":   dec.Code,
				"gate1_reason": dec.Reason,
				"secret_kind":  dec.Context.SecretKind,
				"category":     dec.Context.Domain,
				"placeholder":  verifier.IsPlaceholderSecret(in.Secret),
			}
			if strings.TrimSpace(in.Text) != "" || strings.TrimSpace(in.Path) != "" {
				txt, src, err := t.readReconText(ctx, tc, in.Text, in.Path)
				if err != nil {
					out["context_error"] = err.Error()
				} else {
					var hits []map[string]any
					for idx, line := range strings.Split(txt, "\n") {
						if strings.Contains(line, in.Secret) {
							ex := strings.ReplaceAll(strings.TrimSpace(line), in.Secret, maskSecret(in.Secret))
							if len(ex) > 180 {
								ex = ex[:180] + "..."
							}
							hits = append(hits, map[string]any{"source": src, "line": idx + 1, "excerpt": ex})
							if len(hits) >= 20 {
								break
							}
						}
					}
					out["occurrences"] = hits
				}
			}
			return jsonResult(out)
		},
	)
}

func fetchReconBody(ctx context.Context, client *http.Client, rawURL string) (string, string, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", "", 0, err
	}
	req.Header.Set("User-Agent", "safeguard-recon/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return "", "", 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxReconBodyBytes))
	if err != nil {
		return "", resp.Header.Get("Content-Type"), resp.StatusCode, err
	}
	return string(b), resp.Header.Get("Content-Type"), resp.StatusCode, nil
}

func resolveRelativeURL(base *url.URL, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.HasPrefix(ref, "javascript:") || strings.HasPrefix(ref, "data:") || strings.HasPrefix(ref, "mailto:") {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	resolved := base.ResolveReference(u)
	if resolved.Scheme != "http" && resolved.Scheme != "https" {
		return ""
	}
	resolved.Fragment = ""
	return resolved.String()
}

// HarvestJS fetches targetURL (HTML or JS) and up to maxScripts referenced script bundles,
// extracting API routes, URLs, WebSockets, cloud buckets, sourcemaps, and secret patterns.
func HarvestJS(ctx context.Context, client *http.Client, targetURL string, maxScripts int) (map[string]any, error) {
	if client == nil {
		return nil, fmt.Errorf("http client is required")
	}
	base, err := url.Parse(strings.TrimSpace(targetURL))
	if err != nil || base.Host == "" {
		return nil, fmt.Errorf("invalid target_url")
	}
	if maxScripts <= 0 {
		maxScripts = 10
	} else if maxScripts > 25 {
		maxScripts = 25
	}

	rootBody, ct, status, err := fetchReconBody(ctx, client, base.String())
	if err != nil {
		return nil, err
	}

	var combined strings.Builder
	combined.WriteString(rootBody)
	combined.WriteByte('\n')

	var scriptURLs []string
	if strings.Contains(strings.ToLower(ct), "html") || strings.Contains(strings.ToLower(rootBody), "<script") {
		for _, m := range reReconScriptSrc.FindAllStringSubmatch(rootBody, -1) {
			if len(m) > 1 {
				if u := resolveRelativeURL(base, m[1]); u != "" {
					scriptURLs = append(scriptURLs, u)
				}
			}
		}
	}
	scriptURLs = dedupSortedCap(scriptURLs, maxScripts)

	var sourceMaps []string
	for _, sm := range reReconSourceMap.FindAllStringSubmatch(rootBody, -1) {
		if len(sm) > 1 {
			if u := resolveRelativeURL(base, sm[1]); u != "" {
				sourceMaps = append(sourceMaps, u)
			}
		}
	}

	fetchedScripts := 0
	for _, su := range scriptURLs {
		jsBody, _, code, jerr := fetchReconBody(ctx, client, su)
		if jerr != nil || code >= 400 {
			continue
		}
		fetchedScripts++
		combined.WriteString("\n// FILE: " + su + "\n")
		combined.WriteString(jsBody)
		for _, sm := range reReconSourceMap.FindAllStringSubmatch(jsBody, -1) {
			if len(sm) > 1 {
				if suParsed, perr := url.Parse(su); perr == nil {
					if u := resolveRelativeURL(suParsed, sm[1]); u != "" {
						sourceMaps = append(sourceMaps, u)
					}
				}
			}
		}
	}

	extracted := ExtractRoutesAndSecrets(combined.String(), base.String())
	return map[string]any{
		"target_url":      base.String(),
		"status":          status,
		"scripts_found":   scriptURLs,
		"scripts_fetched": fetchedScripts,
		"sourcemaps":      dedupSortedCap(sourceMaps, 25),
		"routes":          extracted.Routes,
		"urls":            extracted.URLs,
		"websockets":      extracted.WebSockets,
		"cloud_buckets":   extracted.CloudBuckets,
		"token_matches":   extracted.TokenMatches,
	}, nil
}

// CrawledPage summarizes one HTML/API page visited by SpiderMPA.
type CrawledPage struct {
	URL         string   `json:"url"`
	Status      int      `json:"status"`
	ContentType string   `json:"content_type"`
	Title       string   `json:"title,omitempty"`
	Forms       []string `json:"forms,omitempty"`
	LinksCount  int      `json:"links_count"`
}

// SpiderMPA performs a bounded same-host BFS crawl across startURL.
func SpiderMPA(ctx context.Context, client *http.Client, startURL string, maxPages, maxDepth int) (map[string]any, error) {
	if client == nil {
		return nil, fmt.Errorf("http client is required")
	}
	root, err := url.Parse(strings.TrimSpace(startURL))
	if err != nil || root.Host == "" {
		return nil, fmt.Errorf("invalid start_url")
	}
	if maxPages <= 0 {
		maxPages = 15
	} else if maxPages > maxReconSpiderPage {
		maxPages = maxReconSpiderPage
	}
	if maxDepth <= 0 {
		maxDepth = 2
	} else if maxDepth > 3 {
		maxDepth = 3
	}

	type node struct {
		url   string
		depth int
	}
	queue := []node{{url: root.String(), depth: 0}}
	visited := map[string]bool{root.String(): true}
	var pages []CrawledPage
	var allForms, allRoutes []string

	for len(queue) > 0 && len(pages) < maxPages {
		cur := queue[0]
		queue = queue[1:]

		body, ct, status, ferr := fetchReconBody(ctx, client, cur.url)
		if ferr != nil {
			continue
		}
		curParsed, perr := url.Parse(cur.url)
		if perr != nil {
			continue
		}
		title := ""
		if tm := reReconTitle.FindStringSubmatch(body); len(tm) > 1 {
			title = strings.Join(strings.Fields(strings.TrimSpace(tm[1])), " ")
			if len(title) > 120 {
				title = title[:120]
			}
		}

		var pageLinks, pageForms []string
		for _, m := range reReconHref.FindAllStringSubmatch(body, -1) {
			if len(m) > 1 {
				if next := resolveRelativeURL(curParsed, m[1]); next != "" {
					pageLinks = append(pageLinks, next)
				}
			}
		}
		for _, m := range reReconForm.FindAllStringSubmatch(body, -1) {
			if len(m) > 1 {
				if act := resolveRelativeURL(curParsed, m[1]); act != "" {
					pageForms = append(pageForms, act)
				}
			}
		}
		pageForms = dedupSortedCap(pageForms, 25)
		allForms = append(allForms, pageForms...)
		ext := ExtractRoutesAndSecrets(body, cur.url)
		allRoutes = append(allRoutes, ext.Routes...)

		pages = append(pages, CrawledPage{
			URL:         cur.url,
			Status:      status,
			ContentType: ct,
			Title:       title,
			Forms:       pageForms,
			LinksCount:  len(pageLinks),
		})

		if cur.depth < maxDepth {
			for _, nxt := range dedupSortedCap(pageLinks, 50) {
				if visited[nxt] {
					continue
				}
				np, nerr := url.Parse(nxt)
				if nerr != nil || !strings.EqualFold(np.Hostname(), root.Hostname()) {
					continue
				}
				visited[nxt] = true
				queue = append(queue, node{url: nxt, depth: cur.depth + 1})
			}
		}
	}

	return map[string]any{
		"start_url":     root.String(),
		"pages_crawled": len(pages),
		"pages":         pages,
		"forms":         dedupSortedCap(allForms, 50),
		"api_routes":    dedupSortedCap(allRoutes, 100),
	}, nil
}

// QueryWaybackCDX queries the Internet Archive CDX API for historical URLs matching target.
func QueryWaybackCDX(ctx context.Context, client *http.Client, cdxEndpoint, target string, limit int) (map[string]any, error) {
	if client == nil {
		return nil, fmt.Errorf("http client is required")
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, fmt.Errorf("target is required")
	}
	if strings.TrimSpace(cdxEndpoint) == "" {
		cdxEndpoint = "https://web.archive.org/cdx/search/cdx"
	}
	if limit <= 0 {
		limit = 50
	} else if limit > 200 {
		limit = 200
	}
	u, err := url.Parse(cdxEndpoint)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	pattern := target
	if !strings.HasSuffix(pattern, "*") {
		pattern += "/*"
	}
	q.Set("url", pattern)
	q.Set("output", "json")
	q.Set("fl", "original,statuscode,mimetype,timestamp")
	q.Set("collapse", "urlkey")
	q.Set("limit", strconv.Itoa(limit))
	u.RawQuery = q.Encode()

	body, _, status, err := fetchReconBody(ctx, client, u.String())
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("wayback cdx returned HTTP %d", status)
	}
	var rows [][]string
	if err := json.Unmarshal([]byte(body), &rows); err != nil {
		return nil, fmt.Errorf("decode cdx response: %w", err)
	}
	type record struct {
		URL       string `json:"url"`
		Status    string `json:"status,omitempty"`
		MimeType  string `json:"mimetype,omitempty"`
		Timestamp string `json:"timestamp,omitempty"`
	}
	var results []record
	for i, row := range rows {
		if i == 0 && len(row) > 0 && row[0] == "original" {
			continue
		}
		if len(row) == 0 {
			continue
		}
		rec := record{URL: row[0]}
		if len(row) > 1 {
			rec.Status = row[1]
		}
		if len(row) > 2 {
			rec.MimeType = row[2]
		}
		if len(row) > 3 {
			rec.Timestamp = row[3]
		}
		results = append(results, rec)
	}
	if results == nil {
		results = []record{}
	}
	return map[string]any{
		"target":  target,
		"count":   len(results),
		"records": results,
	}, nil
}
