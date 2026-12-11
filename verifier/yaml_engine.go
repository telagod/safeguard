package verifier

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

const maxProbeBodyBytes = 256 * 1024

// StringOrSlice accepts either a YAML string list or a comma/pipe-delimited scalar string.
type StringOrSlice []string

func (s *StringOrSlice) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.SequenceNode:
		var raw []string
		if err := node.Decode(&raw); err != nil {
			return err
		}
		for _, item := range raw {
			if t := strings.TrimSpace(item); t != "" {
				*s = append(*s, t)
			}
		}
		return nil
	case yaml.ScalarNode:
		t := strings.TrimSpace(node.Value)
		if t == "" {
			return nil
		}
		sep := ""
		if strings.Contains(t, "|") {
			sep = "|"
		} else if strings.Contains(t, ",") {
			sep = ","
		}
		if sep == "" {
			*s = []string{t}
			return nil
		}
		for part := range strings.SplitSeq(t, sep) {
			if p := strings.TrimSpace(part); p != "" {
				*s = append(*s, p)
			}
		}
		return nil
	default:
		return nil
	}
}

type YAMLMatcher struct {
	SecretRegex     string        `yaml:"secret_regex"`
	TargetRegex     string        `yaml:"target_regex"`
	VulnTypes       StringOrSlice `yaml:"vuln_types"`
	Keywords        StringOrSlice `yaml:"keywords"`
	RequiresSecret  bool          `yaml:"requires_secret"`
	RequiresBaseURL bool          `yaml:"requires_base_url"`
}

type YAMLExtractRule struct {
	JSON   string `yaml:"json"`
	Regex  string `yaml:"regex"`
	Header string `yaml:"header"`
}

type YAMLProbeStep struct {
	ID          string                     `yaml:"id"`
	Method      string                     `yaml:"method"`
	URL         string                     `yaml:"url"`
	Headers     map[string]string          `yaml:"headers"`
	JSON        any                        `yaml:"json"`
	Body        string                     `yaml:"body"`
	TimeoutSecs int                        `yaml:"timeout_secs"`
	Extract     map[string]YAMLExtractRule `yaml:"extract"`
}

type YAMLClassifyRule struct {
	When      string `yaml:"when"`
	Liveness  string `yaml:"liveness"`
	ValueTier string `yaml:"value_tier"`
	Provider  string `yaml:"provider"`
	Summary   string `yaml:"summary"`
}

type YAMLVerifierSpec struct {
	ID          string               `yaml:"id"`
	Name        string               `yaml:"name"`
	Domain      string               `yaml:"domain"`
	Description string               `yaml:"description"`
	Match       YAMLMatcher          `yaml:"match"`
	Steps       []YAMLProbeStep      `yaml:"steps"`
	Classify    []YAMLClassifyRule   `yaml:"classify"`
}

var reValidVerifierID = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,95}$`)

// ParseAndValidateYAMLVerifier parses and validates a YAML verifier pack before saving or execution.
func ParseAndValidateYAMLVerifier(rawYAML string) (*YAMLVerifierSpec, error) {
	var spec YAMLVerifierSpec
	if err := yaml.Unmarshal([]byte(rawYAML), &spec); err != nil {
		return nil, fmt.Errorf("YAML parse error: %w", err)
	}
	spec.ID = strings.ToLower(strings.TrimSpace(spec.ID))
	if !reValidVerifierID.MatchString(spec.ID) {
		return nil, errors.New("verifier `id` must be 1..96 chars of [a-z0-9_.-]")
	}
	spec.Name = strings.TrimSpace(spec.Name)
	if spec.Name == "" {
		spec.Name = spec.ID
	}
	spec.Domain = strings.ToLower(strings.TrimSpace(spec.Domain))
	if spec.Domain == "" {
		spec.Domain = "general"
	}
	if len(spec.Steps) == 0 || len(spec.Steps) > 8 {
		return nil, errors.New("verifier must define 1..8 steps")
	}
	if len(spec.Classify) == 0 {
		return nil, errors.New("verifier must define at least 1 classify rule")
	}
	if spec.Match.SecretRegex != "" {
		if _, err := regexp.Compile(spec.Match.SecretRegex); err != nil {
			return nil, fmt.Errorf("invalid match.secret_regex: %w", err)
		}
	}
	if spec.Match.TargetRegex != "" {
		if _, err := regexp.Compile(spec.Match.TargetRegex); err != nil {
			return nil, fmt.Errorf("invalid match.target_regex: %w", err)
		}
	}
	for i := range spec.Steps {
		step := &spec.Steps[i]
		step.ID = strings.TrimSpace(step.ID)
		if step.ID == "" {
			return nil, errors.New("step id cannot be empty")
		}
		if step.Method == "" {
			step.Method = http.MethodGet
		} else {
			step.Method = strings.ToUpper(strings.TrimSpace(step.Method))
		}
		switch step.Method {
		case http.MethodGet, http.MethodPost, http.MethodHead, http.MethodOptions:
		default:
			return nil, fmt.Errorf("step %q uses disallowed method %q (GET/POST/HEAD/OPTIONS only)", step.ID, step.Method)
		}
		u := strings.TrimSpace(step.URL)
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "{{base_url}}") {
			return nil, fmt.Errorf("step %q url must start with http://, https://, or {{base_url}}", step.ID)
		}
		if step.TimeoutSecs <= 0 {
			step.TimeoutSecs = 8
		}
		for ek, er := range step.Extract {
			if er.Regex != "" {
				if _, err := regexp.Compile(er.Regex); err != nil {
					return nil, fmt.Errorf("step %q extract %q invalid regex: %w", step.ID, ek, err)
				}
			}
		}
	}
	for i := range spec.Classify {
		r := &spec.Classify[i]
		lv := strings.ToLower(strings.TrimSpace(r.Liveness))
		switch Liveness(lv) {
		case LivenessLive, LivenessLimited, LivenessExhausted, LivenessRevoked, LivenessUnreachable, LivenessUnverified:
			r.Liveness = lv
		default:
			return nil, fmt.Errorf("classify rule has invalid liveness %q", r.Liveness)
		}
		if strings.TrimSpace(r.ValueTier) == "" {
			r.ValueTier = "P2"
		}
	}
	return &spec, nil
}

// MatchesCandidate reports whether this YAML verifier applies to cand.
func (s *YAMLVerifierSpec) MatchesCandidate(cand CandidateContext) bool {
	if s.Match.RequiresSecret && strings.TrimSpace(cand.Secret) == "" {
		return false
	}
	if s.Match.RequiresBaseURL && strings.TrimSpace(cand.BaseURL) == "" {
		return false
	}
	if s.Match.SecretRegex != "" {
		if strings.TrimSpace(cand.Secret) == "" {
			return false
		}
		re, err := regexp.Compile(s.Match.SecretRegex)
		if err != nil || !re.MatchString(cand.Secret) {
			return false
		}
	}
	if s.Match.TargetRegex != "" {
		tgt := cand.BaseURL
		if tgt == "" {
			tgt = cand.TargetHost
		}
		re, err := regexp.Compile(s.Match.TargetRegex)
		if err != nil || !re.MatchString(tgt) {
			return false
		}
	}
	if len(s.Match.VulnTypes) > 0 {
		vt := strings.ToLower(cand.VulnType)
		matchedVT := false
		for _, want := range s.Match.VulnTypes {
			if strings.Contains(vt, strings.ToLower(want)) {
				matchedVT = true
				break
			}
		}
		if !matchedVT && len(s.Match.Keywords) == 0 {
			return false
		}
	}
	if len(s.Match.Keywords) > 0 {
		hay := strings.ToLower(cand.RawText)
		matchedKW := false
		for _, kw := range s.Match.Keywords {
			if strings.Contains(hay, strings.ToLower(kw)) {
				matchedKW = true
				break
			}
		}
		if !matchedKW {
			return false
		}
	}
	return true
}

type stepExecResult struct {
	Status       int
	Body         string
	Headers      map[string]string
	NetworkError bool
}

// Execute runs all YAML steps safely and classifies the verification outcome.
func (s *YAMLVerifierSpec) Execute(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	vars := map[string]string{
		"base_url": strings.TrimRight(cand.BaseURL, "/"),
		"target":   strings.TrimRight(cand.BaseURL, "/"),
		"secret":   cand.Secret,
		"token":    cand.Secret,
		"host":     cand.TargetHost,
	}
	stepsRes := map[string]stepExecResult{}
	extracted := map[string]any{}
	var lastProof *ProofCapture
	var lastStatus int
	var lastReqSummary, lastExcerpt string

	for _, step := range s.Steps {
		targetURL := renderStringVars(step.URL, vars)
		headers := make(map[string]string, len(step.Headers))
		for hk, hv := range step.Headers {
			headers[hk] = renderStringVars(hv, vars)
		}
		var bodyBytes []byte
		var ct string
		if step.JSON != nil {
			rendered := renderAnyVars(step.JSON, vars)
			if b, err := json.Marshal(rendered); err == nil {
				bodyBytes = b
				ct = "application/json"
			}
		} else if step.Body != "" {
			bodyBytes = []byte(renderStringVars(step.Body, vars))
		}
		timeoutMS := step.TimeoutSecs * 1000
		if timeoutMS <= 0 {
			timeoutMS = 8000
		}
		st, body, hdrs, proof, err := executeHTTPProbe(ctx, clientFn, step.Method, targetURL, headers, bodyBytes, ct, timeoutMS, allowLoopback)
		if err != nil {
			stepsRes[step.ID] = stepExecResult{NetworkError: true, Body: err.Error(), Headers: map[string]string{}}
			lastReqSummary = redactSecretsInText(step.Method+" "+targetURL, cand.Secret, cand.Secondary)
			lastExcerpt = redactSecretsInText(err.Error(), cand.Secret, cand.Secondary)
			continue
		}
		stepsRes[step.ID] = stepExecResult{Status: st, Body: body, Headers: hdrs}
		lastStatus = st
		lastReqSummary = redactSecretsInText(step.Method+" "+targetURL, cand.Secret, cand.Secondary)
		lastExcerpt = redactSecretsInText(truncateExcerpt(body, 400), cand.Secret, cand.Secondary)
		if proof != nil {
			lastProof = proof
		}
		if challenge := DetectCaptchaOrWAF(st, body, hdrs); challenge != "" {
			return Outcome{
				Matched:         true,
				VerifierKey:     s.ID,
				Category:        s.Domain,
				GateStage:       2,
				Verdict:         VerdictInconclusive,
				Liveness:        LivenessUnverified,
				ValueTier:       "P2",
				Summary:         "Blocked by anti-bot/WAF challenge (" + challenge + "); manual inspection required",
				RequestSummary:  lastReqSummary,
				ResponseStatus:  st,
				ResponseExcerpt: lastExcerpt,
				DurationMS:      time.Since(started).Milliseconds(),
				Metadata:        map[string]any{"challenge": challenge},
			}
		}
		// Extract variables.
		var parsedJSON any
		if len(body) > 0 && strings.HasPrefix(strings.TrimSpace(body), "{") {
			_ = json.Unmarshal([]byte(body), &parsedJSON)
		} else if len(body) > 0 && strings.HasPrefix(strings.TrimSpace(body), "[") {
			_ = json.Unmarshal([]byte(body), &parsedJSON)
		}
		for ek, er := range step.Extract {
			if er.JSON != "" && parsedJSON != nil {
				if val, ok := jsonDotLookup(parsedJSON, er.JSON); ok {
					extracted[ek] = val
					vars[ek] = fmtAny(val)
				}
			} else if er.Regex != "" {
				if re, rerr := regexp.Compile(er.Regex); rerr == nil {
					if m := re.FindStringSubmatch(body); len(m) > 1 {
						extracted[ek] = m[1]
						vars[ek] = m[1]
					} else if len(m) == 1 {
						extracted[ek] = m[0]
						vars[ek] = m[0]
					}
				}
			} else if er.Header != "" {
				if hv, ok := hdrs[strings.ToLower(er.Header)]; ok {
					extracted[ek] = hv
					vars[ek] = hv
				}
			}
		}
	}

	for _, rule := range s.Classify {
		if evalClassifyExpr(rule.When, stepsRes, extracted) {
			lv := Liveness(rule.Liveness)
			verdict := outcomeVerdict(lv)
			var proofOut *ProofCapture
			if verdict == VerdictConfirmed {
				proofOut = lastProof
			}
			return Outcome{
				Matched:         true,
				VerifierKey:     s.ID,
				Category:        s.Domain,
				GateStage:       2,
				Verdict:         verdict,
				Liveness:        lv,
				ValueTier:       rule.ValueTier,
				Provider:        rule.Provider,
				Summary:         firstNonEmpty(rule.Summary, fmt.Sprintf("%s classified %s", s.Name, lv)),
				RequestSummary:  lastReqSummary,
				ResponseStatus:  lastStatus,
				ResponseExcerpt: lastExcerpt,
				DurationMS:      time.Since(started).Milliseconds(),
				Metadata:        map[string]any{"extracted": extracted},
				Proof:           proofOut,
			}
		}
	}

	anyNetErr := false
	for _, r := range stepsRes {
		if r.NetworkError {
			anyNetErr = true
			break
		}
	}
	if anyNetErr && lastStatus == 0 {
		return Outcome{
			Matched:         true,
			VerifierKey:     s.ID,
			Category:        s.Domain,
			GateStage:       2,
			Verdict:         VerdictError,
			Liveness:        LivenessUnreachable,
			ValueTier:       "P2",
			Summary:         lastExcerpt,
			RequestSummary:  lastReqSummary,
			DurationMS:      time.Since(started).Milliseconds(),
		}
	}
	return Outcome{
		Matched:         true,
		VerifierKey:     s.ID,
		Category:        s.Domain,
		GateStage:       2,
		Verdict:         VerdictInconclusive,
		Liveness:        LivenessUnverified,
		ValueTier:       "P2",
		Summary:         fmt.Sprintf("Probe completed (HTTP %d), did not match any deterministic classify rule", lastStatus),
		RequestSummary:  lastReqSummary,
		ResponseStatus:  lastStatus,
		ResponseExcerpt: lastExcerpt,
		DurationMS:      time.Since(started).Milliseconds(),
		Metadata:        map[string]any{"extracted": extracted},
	}
}

// DetectCaptchaOrWAF detects Cloudflare/AWS WAF/reCAPTCHA/hCaptcha human-verification
// challenges without ever trying to bypass them.
func DetectCaptchaOrWAF(status int, body string, headers map[string]string) string {
	switch status {
	case 202, 403, 405, 429, 503:
	default:
		return ""
	}
	if act := strings.ToLower(headers["x-amzn-waf-action"]); strings.Contains(act, "captcha") || strings.Contains(act, "challenge") {
		return "aws_waf_captcha"
	}
	if cf := strings.ToLower(headers["cf-mitigated"]); strings.Contains(cf, "challenge") {
		return "cloudflare_turnstile_challenge"
	}
	low := strings.ToLower(body)
	if strings.Contains(low, "awswaf-captcha") || strings.Contains(low, "captcha.awswaf.com") {
		return "aws_waf_captcha"
	}
	if strings.Contains(low, "challenges.cloudflare.com/turnstile") ||
		(strings.Contains(low, "just a moment") && (strings.Contains(low, "cf-chl") || strings.Contains(low, "cloudflare"))) {
		return "cloudflare_turnstile_challenge"
	}
	if strings.Contains(low, "g-recaptcha") || strings.Contains(low, "google.com/recaptcha") {
		return "recaptcha_challenge"
	}
	if strings.Contains(low, "hcaptcha.com/1/api.js") {
		return "hcaptcha_challenge"
	}
	return ""
}

func checkAllowedTargetURL(rawURL string, allowLoopback bool) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("invalid url: %w", err)
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", errors.New("missing host in url")
	}
	if !allowLoopback {
		if host == "localhost" || host == "metadata.google.internal" {
			return "", fmt.Errorf("loopback/metadata host %q blocked", host)
		}
		if ip := net.ParseIP(host); ip != nil {
			if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
				return "", fmt.Errorf("loopback/link-local IP %q blocked", host)
			}
		}
	}
	return host, nil
}

// ExecuteHTTPProbe runs a single SSRF-guarded HTTP probe via clientFn (or default client).
func ExecuteHTTPProbe(
	ctx context.Context,
	clientFn HTTPClientProvider,
	method, rawURL string,
	headers map[string]string,
	body []byte,
	contentType string,
	timeoutMS int,
	allowLoopback bool,
) (status int, respBody string, respHeaders map[string]string, proof *ProofCapture, err error) {
	return executeHTTPProbe(ctx, clientFn, method, rawURL, headers, body, contentType, timeoutMS, allowLoopback)
}

func executeHTTPProbe(
	ctx context.Context,
	clientFn HTTPClientProvider,
	method, rawURL string,
	headers map[string]string,
	body []byte,
	contentType string,
	timeoutMS int,
	allowLoopback bool,
) (status int, respBody string, respHeaders map[string]string, proof *ProofCapture, err error) {
	if _, err := checkAllowedTargetURL(rawURL, allowLoopback); err != nil {
		return 0, "", nil, nil, err
	}
	var cl *http.Client
	if clientFn != nil {
		cl, err = clientFn(timeoutMS)
		if err != nil {
			return 0, "", nil, nil, err
		}
	} else {
		if timeoutMS <= 0 {
			timeoutMS = 10000
		}
		cl = &http.Client{Timeout: time.Duration(timeoutMS) * time.Millisecond}
	}

	var bodyReader io.Reader
	if len(body) > 0 {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, bodyReader)
	if err != nil {
		return 0, "", nil, nil, err
	}
	req.Header.Set("User-Agent", "Safeguard-Verifier/2.0")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	resp, err := cl.Do(req)
	if err != nil {
		return 0, "", nil, nil, err
	}
	defer resp.Body.Close()

	rawResp, rerr := io.ReadAll(io.LimitReader(resp.Body, maxProbeBodyBytes))
	if rerr != nil {
		return resp.StatusCode, "", nil, nil, rerr
	}

	hdrs := make(map[string]string, len(resp.Header))
	var respHeadLines []string
	respHeadLines = append(respHeadLines, "HTTP/1.1 "+resp.Status)
	for k, vs := range resp.Header {
		val := strings.Join(vs, ", ")
		hdrs[strings.ToLower(k)] = val
		respHeadLines = append(respHeadLines, k+": "+val)
	}

	proof = &ProofCapture{
		URL:         rawURL,
		Method:      method,
		Status:      resp.StatusCode,
		ContentType: resp.Header.Get("Content-Type"),
		ReqHead:     formatRedactedReqHead(headers, contentType),
		RespHead:    strings.Join(respHeadLines, "\r\n"),
		ReqBody:     body,
		RespBody:    rawResp,
	}
	return resp.StatusCode, string(rawResp), hdrs, proof, nil
}

func formatRedactedReqHead(headers map[string]string, ct string) string {
	var lines []string
	for k, v := range headers {
		low := strings.ToLower(k)
		if low == "authorization" || low == "api-key" || low == "x-api-key" || low == "x-goog-api-key" || low == "private-token" {
			lines = append(lines, k+": "+MaskSecret(v))
		} else {
			lines = append(lines, k+": "+v)
		}
	}
	if ct != "" {
		lines = append(lines, "Content-Type: "+ct)
	}
	return strings.Join(lines, "\r\n")
}

// MaskSecret masks sensitive token strings using rune-safe prefix/suffix slices.
func MaskSecret(v string) string {
	runes := []rune(v)
	if len(runes) > 14 {
		return string(runes[:10]) + "..." + string(runes[len(runes)-4:])
	}
	return "***"
}

func redactSecretsInText(s string, secrets ...string) string {
	out := s
	for _, sec := range secrets {
		sec = strings.TrimSpace(sec)
		if sec != "" {
			out = strings.ReplaceAll(out, sec, MaskSecret(sec))
		}
	}
	return out
}

func truncateExcerpt(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	return string(r[:maxRunes]) + "..."
}

func renderStringVars(tpl string, vars map[string]string) string {
	out := tpl
	for k, v := range vars {
		needle := "{{" + k + "}}"
		if strings.Contains(out, needle) {
			out = strings.ReplaceAll(out, needle, v)
		}
	}
	return out
}

func renderAnyVars(val any, vars map[string]string) any {
	switch x := val.(type) {
	case string:
		return renderStringVars(x, vars)
	case []any:
		arr := make([]any, len(x))
		for i := range x {
			arr[i] = renderAnyVars(x[i], vars)
		}
		return arr
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, v := range x {
			m[k] = renderAnyVars(v, vars)
		}
		return m
	case map[any]any:
		m := make(map[string]any, len(x))
		for k, v := range x {
			m[fmt.Sprint(k)] = renderAnyVars(v, vars)
		}
		return m
	default:
		return val
	}
}

func jsonDotLookup(val any, path string) (any, bool) {
	cur := val
	for seg := range strings.SplitSeq(path, ".") {
		if seg == "" {
			continue
		}
		switch node := cur.(type) {
		case map[string]any:
			next, ok := node[seg]
			if !ok {
				return nil, false
			}
			cur = next
		case []any:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(node) {
				return nil, false
			}
			cur = node[idx]
		default:
			return nil, false
		}
	}
	return cur, cur != nil
}

func fmtAny(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

// --- Boolean Classify Expression Evaluator ---

func evalClassifyExpr(expr string, steps map[string]stepExecResult, extracted map[string]any) bool {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return false
	}
	orParts := splitTopLevel(expr, "||")
	if len(orParts) > 1 {
		for _, p := range orParts {
			if evalClassifyExpr(p, steps, extracted) {
				return true
			}
		}
		return false
	}
	andParts := splitTopLevel(expr, "&&")
	if len(andParts) > 1 {
		for _, p := range andParts {
			if !evalClassifyExpr(p, steps, extracted) {
				return false
			}
		}
		return true
	}
	if strings.HasPrefix(expr, "(") && strings.HasSuffix(expr, ")") && parensWrapWhole(expr) {
		return evalClassifyExpr(expr[1:len(expr)-1], steps, extracted)
	}
	if strings.HasPrefix(expr, "!") && !strings.HasPrefix(expr, "!=") {
		return !evalClassifyExpr(strings.TrimSpace(expr[1:]), steps, extracted)
	}
	if strings.HasPrefix(expr, "contains(") && strings.HasSuffix(expr, ")") {
		inner := expr[len("contains(") : len(expr)-1]
		args := splitTopLevel(inner, ",")
		if len(args) != 2 {
			return false
		}
		hay := resolveExprStr(args[0], steps, extracted)
		needle := resolveExprStr(args[1], steps, extracted)
		return needle != "" && strings.Contains(hay, needle)
	}
	if strings.HasPrefix(expr, "exists(") && strings.HasSuffix(expr, ")") {
		inner := strings.TrimSpace(expr[len("exists(") : len(expr)-1])
		v, ok := resolveExprVal(inner, steps, extracted)
		if !ok || v == nil {
			return false
		}
		return strings.TrimSpace(fmt.Sprint(v)) != ""
	}

	for _, op := range []string{"==", "!=", ">=", "<=", ">", "<"} {
		parts := splitTopLevel(expr, op)
		if len(parts) == 2 {
			lhs, _ := resolveExprVal(parts[0], steps, extracted)
			rhs, _ := resolveExprVal(parts[1], steps, extracted)
			return compareVals(lhs, rhs, op)
		}
	}
	v, ok := resolveExprVal(expr, steps, extracted)
	if !ok {
		return false
	}
	b, isBool := v.(bool)
	return isBool && b
}

func splitTopLevel(expr, sep string) []string {
	var out []string
	depth := 0
	var quote byte
	esc := false
	start := 0
	for i := 0; i < len(expr); i++ {
		ch := expr[i]
		if esc {
			esc = false
			continue
		}
		if quote != 0 {
			if ch == '\\' {
				esc = true
			} else if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 && strings.HasPrefix(expr[i:], sep) {
				out = append(out, strings.TrimSpace(expr[start:i]))
				start = i + len(sep)
				i += len(sep) - 1
			}
		}
	}
	out = append(out, strings.TrimSpace(expr[start:]))
	return out
}

func parensWrapWhole(expr string) bool {
	depth := 0
	var quote byte
	esc := false
	for i := 0; i < len(expr); i++ {
		ch := expr[i]
		if esc {
			esc = false
			continue
		}
		if quote != 0 {
			if ch == '\\' {
				esc = true
			} else if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
		} else if ch == '(' {
			depth++
		} else if ch == ')' {
			depth--
			if depth == 0 && i < len(expr)-1 {
				return false
			}
		}
	}
	return depth == 0
}

func resolveExprStr(tok string, steps map[string]stepExecResult, extracted map[string]any) string {
	v, ok := resolveExprVal(tok, steps, extracted)
	if !ok || v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

func resolveExprVal(tok string, steps map[string]stepExecResult, extracted map[string]any) (any, bool) {
	tok = strings.TrimSpace(tok)
	if len(tok) >= 2 && ((tok[0] == '\'' && tok[len(tok)-1] == '\'') || (tok[0] == '"' && tok[len(tok)-1] == '"')) {
		inner := tok[1 : len(tok)-1]
		inner = strings.ReplaceAll(inner, `\"`, `"`)
		inner = strings.ReplaceAll(inner, `\'`, `'`)
		return inner, true
	}
	if tok == "true" {
		return true, true
	}
	if tok == "false" {
		return false, true
	}
	if f, err := strconv.ParseFloat(tok, 64); err == nil {
		return f, true
	}
	if after, ok := strings.CutPrefix(tok, "extracted."); ok {
		v, ok2 := extracted[after]
		return v, ok2
	}
	if after, ok := strings.CutPrefix(tok, "steps."); ok {
		stepID, rest, okDot := strings.Cut(after, ".")
		if !okDot {
			return nil, false
		}
		sr, exists := steps[stepID]
		if !exists {
			return nil, false
		}
		if rest == "status" {
			return float64(sr.Status), true
		}
		if rest == "body" {
			return sr.Body, true
		}
		if hname, okH := strings.CutPrefix(rest, "headers."); okH {
			hv, ok2 := sr.Headers[strings.ToLower(hname)]
			return hv, ok2
		}
	}
	return nil, false
}

func compareVals(lhs, rhs any, op string) bool {
	lf, lok := toFloat(lhs)
	rf, rok := toFloat(rhs)
	if lok && rok {
		switch op {
		case "==":
			return lf == rf
		case "!=":
			return lf != rf
		case ">":
			return lf > rf
		case ">=":
			return lf >= rf
		case "<":
			return lf < rf
		case "<=":
			return lf <= rf
		}
	}
	ls := fmtAny(lhs)
	rs := fmtAny(rhs)
	switch op {
	case "==":
		return ls == rs
	case "!=":
		return ls != rs
	}
	return false
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
