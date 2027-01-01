// Package credvault manages plaintext-displayed credentials encrypted at rest
// with the platform master key (models.SecretBox), auto-harvested from claims,
// sandbox .secrets files, NOTES.md and verified loot, with automatic probing.
package credvault

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/telagod/safeguard/kernel/orch"
	"github.com/telagod/safeguard/next/compliance"
	"github.com/telagod/safeguard/next/models"
	"github.com/telagod/safeguard/next/proxyhttp"
	"github.com/telagod/safeguard/next/store"
	"github.com/telagod/safeguard/verifier"
)

// Service wraps Store + SecretBox + DefaultCredentialVerifier.
type Service struct {
	st       *store.Store
	box      *models.SecretBox
	verifier *orch.DefaultCredentialVerifier

	mu      sync.Mutex
	probing map[string]bool
}

func New(st *store.Store, box *models.SecretBox) *Service {
	// All credential probes must traverse the platform egress proxy sandbox,
	// never the host's direct IP (which also avoids host-IP geo-restriction false negatives).
	hc, err := proxyhttp.ClientTLS(25*time.Second, false)
	if err != nil {
		hc = nil // NewDefaultCredentialVerifier will use its own; on prod proxyhttp works.
	}
	if hc != nil {
		// Vendor probes must not follow redirects into arbitrary hosts with auth headers.
		hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}
	return &Service{
		st: st, box: box, verifier: orch.NewDefaultCredentialVerifier(hc),
		probing: map[string]bool{},
	}
}

func (s *Service) encrypt(plain string) string {
	enc, err := s.box.Encrypt(plain)
	if err != nil {
		return ""
	}
	return enc
}

func (s *Service) decrypt(enc string) string {
	if enc == "" {
		return ""
	}
	// Values stored via SecretBox.Encrypt are base64 url strings with prefix; use its Decrypt.
	plain, err := s.box.Decrypt(enc)
	if err != nil {
		return ""
	}
	return plain
}

// DecryptLootSecret decrypts Loot.SecretEnc for API response.
func (s *Service) DecryptLootSecret(l *store.Loot) {
	if l != nil && l.SecretEnc != "" {
		l.Secret = s.decrypt(l.SecretEnc)
		l.SecretEnc = ""
	}
}

// Ingest stores a credential (deduplicated by fingerprint) and returns it with plaintext.
func (s *Service) Ingest(ctx context.Context, c *store.Credential) (*store.Credential, error) {
	if strings.TrimSpace(c.Secret) == "" {
		return nil, fmt.Errorf("empty secret")
	}
	NormalizeCredentialIdentity(c)
	// Noise gate: ephemeral Google OAuth access tokens (ya29.*, expire ~1h) are
	// never worth storing even from explicit claims; other low-value shapes are
	// filtered only for automatic harvesting so deliberate claims are preserved.
	if IsEphemeralGoogleAccessToken(c.Secret) {
		return nil, fmt.Errorf("skipped ephemeral Google OAuth access token (ya29.* expires within ~1h)")
	}
	if IsAutoSource(c.SourceKind) && ShouldSkipAutoIngest(c) {
		return nil, fmt.Errorf("skipped low-value auto-harvested credential")
	}
	out, err := s.st.UpsertCredential(ctx, c, s.encrypt)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Probe runs credential verification (liveness + safe read-only checks) and updates DB.
func (s *Service) Probe(ctx context.Context, id int64) (*store.Credential, error) {
	c, err := s.st.GetCredential(ctx, id, s.decrypt)
	if err != nil {
		return nil, err
	}
	return s.ProbeValue(ctx, c)
}

func (s *Service) ProbeValue(ctx context.Context, c *store.Credential) (*store.Credential, error) {
	if c == nil || strings.TrimSpace(c.Secret) == "" {
		return nil, fmt.Errorf("credential has no secret")
	}
	// Compliance hard gate: never send credentials to mainland China forbidden URLs/hosts.
	probeTarget := strings.TrimSpace(c.BaseURL)
	if probeTarget == "" {
		probeTarget = strings.TrimSpace(c.SourceURL)
	}
	if probeTarget != "" {
		if ok, why := compliance.IsForbiddenURL(probeTarget); ok {
			detail := "已跳过外网判活（目标属于强制合规封禁域名）: " + why
			_ = s.st.SetCredentialClassAndStatus(ctx, c.ID, "unverified", store.ClassProxyBlocked, 0, detail, false, 0, false)
			return s.st.GetCredential(ctx, c.ID, s.decrypt)
		}
	}

	claim := orch.CandidateClaim{
		Kind:       orch.ClaimCredential,
		Target:     firstNonEmptyStr(c.SourceURL, probeTarget, c.Provider, "credential"),
		Provider:   c.Provider,
		Secret:     c.Secret,
		SecretKind: c.Kind,
		BaseURL:    c.BaseURL,
		Title:      c.Kind,
		Plain:      "凭据判活",
		Location:   c.SourcePath,
	}
	cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	out := s.verifier.VerifyCredential(cctx, claim)

	status := "unverified"
	liv := strings.ToLower(string(out.Liveness))
	switch {
	case out.Verdict == verifier.VerdictConfirmed || liv == string(verifier.LivenessLive) || liv == string(verifier.LivenessLimited):
		status = "live"
	case out.Verdict == verifier.VerdictRejected || liv == "revoked" || liv == "exhausted" || liv == "dead":
		status = "invalid"
	case liv == "unreachable" || liv == "error":
		status = "error"
	}
	// Capture raw builtin model_callable evidence BEFORE ApplyQualificationMetadata,
	// which overwrites metadata["model_callable"] with qualification heuristics
	// (setting true="not required" for non-AI keys and even rejected outcomes).
	rawModelCallable := false
	if out.Metadata != nil {
		rawModelCallable, _ = out.Metadata["model_callable"].(bool)
	}
	qual := verifier.ApplyQualificationMetadata(&out, firstNonEmptyStr(c.Kind, ""))
	detail := strings.TrimSpace(out.Summary)
	if detail == "" {
		if v, ok := out.Metadata["summary"].(string); ok {
			detail = strings.TrimSpace(v)
		}
	}
	if out.ResponseStatus > 0 {
		detail = fmt.Sprintf("HTTP %d · %s", out.ResponseStatus, detail)
	}
	if liv != "" {
		detail = detail + fmt.Sprintf(" · liveness=%s", liv)
	}
	mc := rawModelCallable && out.Liveness == verifier.LivenessLive
	if len([]rune(detail)) > 500 {
		detail = string([]rune(detail)[:500]) + "…"
	}
	// If adaptive verification determined the real provider (e.g. AQ. key bound
	// to AI Studio vs Vertex Express), correct the stored classification.
	if prov := strings.TrimSpace(out.Provider); prov != "" && prov != c.Provider {
		_ = s.st.UpdateCredentialProvider(ctx, c.ID, prov, "")
	}
	cls := store.ClassifyByFields(status, liv, out.ResponseStatus, out.Summary, out.ResponseExcerpt)
	// If probe was healthy with models accessible, check summary for model-call evidence.
	if cls == store.ClassLive && mc {
		cls = store.ClassLiveCallable
	}
	coarse, ok := store.CoarseFromClass(cls)
	if ok {
		status = coarse
	}
	_ = s.st.SetCredentialClassAndStatus(ctx, c.ID, status, cls, out.ResponseStatus, detail, cls == store.ClassLiveCallable, qual.SpendCapacityUSD, qual.SpendCapacityKnown)
	hintCat := store.DeriveCredentialCategory(c.Provider, c.Kind)
	if prov := strings.TrimSpace(out.Provider); prov != "" {
		hintCat = store.DeriveCredentialCategory(prov, c.Kind)
	}
	hintText := store.CredentialIdentityHint(c.Secret, c.Provider, c.Kind)
	_ = s.st.UpdateCredentialHints(ctx, c.ID, hintCat, hintText)
	updated, err := s.st.GetCredential(ctx, c.ID, s.decrypt)
	if err == nil && updated != nil {
		s.tryClaimCredentialLoot(ctx, updated)
	}
	return updated, nil
}

// ProbeAsync runs a background single-flight probe for a credential id.
func (s *Service) ProbeAsync(id int64) {
	s.mu.Lock()
	if s.probing["id:"+itoa64(id)] {
		s.mu.Unlock()
		return
	}
	s.probing["id:"+itoa64(id)] = true
	s.mu.Unlock()
	go func() {
		defer func() {
			s.mu.Lock()
			delete(s.probing, "id:"+itoa64(id))
			s.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		_, _ = s.Probe(ctx, id)
	}()
}

// tryClaimCredentialLoot mirrors the credential plaintext into v2_loot so findings pages show it too.
func (s *Service) tryClaimCredentialLoot(ctx context.Context, c *store.Credential) {
	if c == nil || c.Status != "live" {
		return
	}
	enc := s.encrypt(c.Secret)
	plain := "确认可用凭据：" + c.Provider + "（详见凭据库）"
	_ = plain
	// Store directly via loot if we have run_id; otherwise standalone credential vault holds it.
	if c.RunID != "" {
		_ = s.st.UpsertLoot(ctx, &store.Loot{
			RunID: c.RunID, DedupKey: "cred:" + c.Provider + ":" + itoa64(c.ID) + ":vault",
			Kind: "credential", Target: firstNonEmptyStr(c.BaseURL, c.SourceURL, c.Provider), VulnClass: "credential",
			Title: "可用明文凭据 (" + c.Provider + ")", Category: "credential", Severity: "high", SeveritySource: "auto",
			Plain: "在目标上提取到的凭据已通过存活验证（完整明文已入库凭据库）",
			Fix:   "立即吊销并轮换该凭据，封堵泄露源头", Verdict: "verified", Qualification: "qualified",
			SpendUSD: c.SpendUSD, SpendKnown: c.SpendKnown,
			SecretEnc: enc,
		})
	}
}

// IngestClaimFromVerdict records a credential claim verdict (plaintext preserved).
func (s *Service) IngestClaimFromVerdict(ctx context.Context, runID string, v orch.Verdict) {
	if strings.TrimSpace(v.Secret) == "" {
		return
	}
	c := &store.Credential{
		Secret: v.Secret, Kind: v.VulnClass, Provider: providerFromTarget(v.Target),
		SourceURL: v.Target, RunID: runID, SourceKind: "claim", Status: "unverified",
	}
	// Try parse provider from reason text if c.Provider is a URL.
	if strings.Contains(c.Provider, "://") || c.Provider == "" {
		c.Provider = ""
	}
	st, err := s.Ingest(ctx, c)
	if err == nil && st != nil {
		// Auto-probe unverified claims asynchronously in background.
		if st.Status == "unverified" {
			s.ProbeAsync(st.ID)
		}
	}
}

// RunJanitorLoop periodically scans task workspace .secrets/ + NOTES.md + facts.log
// for raw credentials missed by model claims, plus probes unverified credentials.
func (s *Service) RunJanitorLoop(ctx context.Context, workspaceRoot string) {
	t := time.NewTicker(45 * time.Second)
	defer t.Stop()
	// Initial sweep after 20s so app startup is fast.
	initT := time.NewTimer(20 * time.Second)
	defer initT.Stop()
	select {
	case <-ctx.Done():
		return
	case <-initT.C:
		go s.st.BackfillStatusClasses(context.Background())
		go s.RunTaxonomyBackfillIfNeeded(context.Background())
		s.RunNoisePruneIfNeeded(ctx)
		s.fixMisclassifiedGoogleKeys(ctx)
		s.harvestWorkspaceFiles(ctx, workspaceRoot)
		s.probeBatch(ctx)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.harvestWorkspaceFiles(ctx, workspaceRoot)
			s.probeBatch(ctx)
		}
	}
}

var reAIZA = regexp.MustCompile(`AIza[0-9A-Za-z_\-]{35}`)
var reSK = regexp.MustCompile(`\bsk-[A-Za-z0-9_\-]{20,}\b`)
var reGH = regexp.MustCompile(`\b(?:ghp_|gho_|github_pat_)[A-Za-z0-9_]{20,}\b`)
var reAQ = regexp.MustCompile(`\bAQ\.[A-Za-z0-9_\-]{20,}\b`)
var reSAEmail = regexp.MustCompile(`[a-z0-9\-]+@[a-z0-9\-]+\.iam\.gserviceaccount\.com`)

// extractKeysFromText pulls credential strings without rejecting plaintext-like tokens.
func extractKeysFromText(text string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(k string) {
		k = strings.TrimSpace(k)
		if len(k) < 18 || len(k) > 600 || seen[k] || strings.Contains(k, "...") || strings.Contains(k, "***") || strings.Contains(k, " ") {
			return
		}
		// Skip pure placeholders and ephemeral Google OAuth access tokens (expire ~1h).
		if IsEphemeralGoogleAccessToken(k) {
			return
		}
		low := strings.ToLower(k)
		if strings.Contains(low, "your_") || strings.Contains(low, "example") || strings.Contains(low, "redacted") {
			return
		}
		seen[k] = true
		out = append(out, k)
	}
	for _, re := range []*regexp.Regexp{reAIZA, reSK, reGH, reAQ} {
		for _, m := range re.FindAllString(text, -1) {
			add(m)
		}
	}
	// Also use verifier's broader extractor for JWT / cloud / HF tokens.
	for _, ex := range verifier.ExtractAllSecrets(text) {
		add(ex.Secret)
	}
	return out
}

func (s *Service) harvestWorkspaceFiles(ctx context.Context, workspaceRoot string) {
	if strings.TrimSpace(workspaceRoot) == "" {
		return
	}
	// Scan /data/tasks/<run_id>/<leaf>/work/.secrets/* and top-level .txt notes
	entries, err := os.ReadDir(workspaceRoot)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "r") {
			continue
		}
		runID := e.Name()
		// Cap depth scanning so janitor is O(few hundred files) at most per tick.
		leaves, lerr := os.ReadDir(filepath.Join(workspaceRoot, runID))
		if lerr != nil {
			continue
		}
		for _, lv := range leaves {
			if !lv.IsDir() || !strings.HasPrefix(lv.Name(), "i") {
				continue
			}
			work := filepath.Join(workspaceRoot, runID, lv.Name(), "work")
			s.harvestOneWorkDir(ctx, runID, work)
		}
	}
}

func (s *Service) harvestOneWorkDir(ctx context.Context, runID, work string) {
	// 1. .secrets files (full secret per line)
	secDir := filepath.Join(work, ".secrets")
	if entries, err := os.ReadDir(secDir); err == nil {
		count := 0
		for _, en := range entries {
			if en.IsDir() || count > 40 {
				continue
			}
			p := filepath.Join(secDir, en.Name())
			st, serr := en.Info()
			if serr != nil || st.Size() > 64*1024 || st.Size() == 0 {
				continue
			}
			b, rerr := os.ReadFile(p)
			if rerr != nil {
				continue
			}
			count++
			rel := ".secrets/" + en.Name()
			for _, k := range extractKeysFromText(string(b)) {
				// Store multiple keys from one file individually, keeping clean secret string.
				if _, err := s.Ingest(ctx, &store.Credential{
					Secret: k, Provider: guessProvider(k, string(b)), RunID: runID,
					SourcePath: rel, SourceKind: "sandbox_file", Status: "unverified",
				}); err != nil {
					// ignore invalid single line
				}
			}
		}
	}
	// 2. NOTES.md and facts.log (high-signal files only, small size)
	for _, fn := range []string{"NOTES.md", "facts.log"} {
		p := filepath.Join(work, fn)
		if st, err := os.Stat(p); err == nil && st.Size() < 512*1024 && st.Size() > 0 {
			if b, rerr := os.ReadFile(p); rerr == nil {
				for _, k := range extractKeysFromText(string(b)) {
					_, _ = s.Ingest(ctx, &store.Credential{
						Secret: k, Provider: guessProvider(k, string(b)), RunID: runID,
						SourcePath: fn, SourceKind: "notes", Status: "unverified",
					})
				}
			}
		}
	}
}

func (s *Service) probeBatch(ctx context.Context) {
	// Probe unverified/error credentials in parallel batches (all HTTP probes go
	// through the platform egress proxy sandbox, never the host IP).
	cands, err := s.st.ListCredentialsNeedingProbe(ctx, 15, 24)
	if err != nil {
		return
	}
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, c := range cands {
		if ctx.Err() != nil {
			break
		}
		c := c
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			pctx, cancel := context.WithTimeout(ctx, 40*time.Second)
			defer cancel()
			_, _ = s.ProbeValue(pctx, c)
		}()
	}
	wg.Wait()
}

func guessProvider(secret, contextText string) string {
	cls := verifier.ClassifySecret(secret, "", "", contextText)
	if cls.Provider != "" {
		return cls.Provider
	}
	switch {
	case strings.HasPrefix(secret, "AIza") || strings.HasPrefix(secret, "AQ."):
		// AQ. is issued for both AI Studio auth keys and Vertex AI Express; the
		// verifier resolves the actual surface by probing both endpoints.
		return "aistudio"
	case strings.HasPrefix(secret, "sk-ant-"):
		return "anthropic"
	case strings.HasPrefix(secret, "ghp_") || strings.HasPrefix(secret, "github_pat_"):
		return "github"
	case strings.HasPrefix(secret, "sk-"):
		return "openai"
	}
	return "credential"
}

func providerFromTarget(t string) string {
	if strings.Contains(t, "://") {
		u, err := url.Parse(t)
		if err == nil && u.Hostname() != "" {
			return u.Hostname()
		}
	}
	return t
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func itoa64(n int64) string {
	return fmt.Sprint(n)
}

// Ensure unused imports referenced for build lint.
// DecryptString exposes SecretBox decryption for loot.secret_enc.
func (s *Service) DecryptString(enc string) string { return s.decrypt(enc) }

// GetBySecret returns the vault credential (decrypted) matching a secret string, or error if not found.
func (s *Service) GetBySecret(ctx context.Context, secret string) (*store.Credential, error) {
	secret = strings.TrimSpace(secret)
	list, err := s.st.ListCredentials(ctx, store.CredentialFilter{Limit: 500}, s.decrypt)
	if err != nil {
		return nil, err
	}
	for _, c := range list {
		if c.Secret == secret {
			return c, nil
		}
	}
	return nil, fmt.Errorf("credential not found")
}

// ProbeResultBySecret fetches a freshly decrypted credential by its plaintext value.
func (s *Service) ProbeResultBySecret(ctx context.Context, secret string) (*store.Credential, error) {
	return s.GetBySecret(ctx, secret)
}

// fixMisclassifiedGoogleKeys corrects legacy rows where AQ. / AIza keys were
// labeled provider=vertex_ai, resetting them to provider=aistudio kind=gemini and
// status=unverified so they are probed via AI Studio through the proxy sandbox.
func (s *Service) fixMisclassifiedGoogleKeys(ctx context.Context) {
	rows, err := s.st.Pool().Query(ctx, `SELECT id FROM v2_credentials WHERE provider IN ('vertex_ai','vertex_express')`)
	if err != nil {
		return
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		c, gerr := s.st.GetCredential(ctx, id, s.decrypt)
		if gerr != nil || c == nil {
			continue
		}
		sec := strings.TrimSpace(c.Secret)
		if strings.HasPrefix(sec, "AQ.") || strings.HasPrefix(sec, "AIza") {
			_ = s.st.UpdateCredentialProvider(ctx, c.ID, "aistudio", "gemini")
			_ = s.st.ResetCredentialStatusForReprobe(ctx, c.ID)
		}
	}
}

// NormalizeCredentialIdentity resolves generic placeholder kind/provider values
// (e.g. kind='credential' from CLAIM vuln_class) via verifier.ClassifySecret so
// rows display meaningful provider/kind/category labels immediately at ingest.
func NormalizeCredentialIdentity(c *store.Credential) {
	if c == nil {
		return
	}
	needKind := c.Kind == "" || strings.EqualFold(c.Kind, "credential") || strings.EqualFold(c.Kind, "claim")
	needProv := c.Provider == "" || strings.EqualFold(c.Provider, "credential") || strings.Contains(c.Provider, "://") || strings.Contains(c.Provider, ".")
	if !needKind && !needProv {
		return
	}
	ctxText := strings.Join([]string{c.SourcePath, c.SourceURL, c.BaseURL, c.Provider, c.Kind}, " ")
	cls := verifier.ClassifySecret(c.Secret, c.Kind, c.BaseURL, ctxText)
	if needKind && cls.Kind != "" {
		c.Kind = cls.Kind
	}
	if needProv && cls.Provider != "" {
		c.Provider = cls.Provider
	}
	// Hard invariant: AIza and AQ. keys belong exclusively to Google AI Studio.
	if strings.HasPrefix(c.Secret, "AIza") || strings.HasPrefix(c.Secret, "AQ.") {
		c.Provider = "aistudio"
		if c.Kind == "" || strings.EqualFold(c.Kind, "credential") {
			c.Kind = "gemini"
		}
	}
}

// SearchPlaintext returns decrypted credentials for the Bot/API credential
// lookup tools. It never probes; callers may separately call Probe(id).
func (s *Service) SearchPlaintext(ctx context.Context, f store.CredentialFilter) ([]*store.Credential, int, error) {
	if f.Limit <= 0 {
		f.Limit = 50
	}
	if f.Limit > 200 {
		f.Limit = 200
	}
	items, total, _, err := s.st.ListCredentialsFiltered(ctx, f, s.decrypt)
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// ProbeByID re-runs liveness verification on one stored credential and returns
// the updated plaintext record.
func (s *Service) ProbeByID(ctx context.Context, id int64) (*store.Credential, error) {
	return s.Probe(ctx, id)
}
