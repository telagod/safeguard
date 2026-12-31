package cve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/telagod/safeguard/next/netguard"
	"github.com/telagod/safeguard/next/proxyhttp"
	"github.com/telagod/safeguard/next/store"
)

// ProductAlias maps common product names to OSV package coordinates and
// advisory search keywords (all matched case-insensitively).
type ProductAlias struct {
	Canonical    string       `json:"canonical"`
	OSVPackages  []OSVPackage `json:"osv_packages,omitempty"`
	Keywords     []string     `json:"keywords"`
	VendorTokens []string     `json:"vendor_tokens,omitempty"` // for nuclei path/vendor search
}

// BuiltinAliases covers high-yield AI/infra/open-source CVE targets plus major enterprise stacks.
var BuiltinAliases = []ProductAlias{
	{Canonical: "litellm", OSVPackages: []OSVPackage{{Name: "litellm", Ecosystem: "PyPI"}}, Keywords: []string{"litellm"}},
	{Canonical: "open-webui", OSVPackages: []OSVPackage{{Name: "open-webui", Ecosystem: "PyPI"}}, Keywords: []string{"open-webui", "openwebui"}},
	{Canonical: "vllm", OSVPackages: []OSVPackage{{Name: "vllm", Ecosystem: "PyPI"}}, Keywords: []string{"vllm"}},
	{Canonical: "gradio", OSVPackages: []OSVPackage{{Name: "gradio", Ecosystem: "PyPI"}}, Keywords: []string{"gradio"}},
	{Canonical: "comfyui", OSVPackages: []OSVPackage{{Name: "comfyui", Ecosystem: "PyPI"}}, Keywords: []string{"comfyui"}},
	{Canonical: "dify", OSVPackages: []OSVPackage{{Name: "dify", Ecosystem: "PyPI"}, {Name: "dify", Ecosystem: "npm"}}, Keywords: []string{"dify"}},
	{Canonical: "flowise", OSVPackages: []OSVPackage{{Name: "flowise", Ecosystem: "npm"}}, Keywords: []string{"flowise"}},
	{Canonical: "langflow", OSVPackages: []OSVPackage{{Name: "langflow", Ecosystem: "PyPI"}}, Keywords: []string{"langflow"}},
	{Canonical: "langchain", OSVPackages: []OSVPackage{{Name: "langchain", Ecosystem: "PyPI"}}, Keywords: []string{"langchain"}},
	{Canonical: "ray", OSVPackages: []OSVPackage{{Name: "ray", Ecosystem: "PyPI"}}, Keywords: []string{"anyscale ray", "ray dashboard"}},
	{Canonical: "ollama", Keywords: []string{"ollama"}},
	{Canonical: "llama.cpp", Keywords: []string{"llama.cpp", "llama-server"}},
	{Canonical: "fastchat", OSVPackages: []OSVPackage{{Name: "fschat", Ecosystem: "PyPI"}}, Keywords: []string{"fastchat", "vicuna"}},
	{Canonical: "jupyter", OSVPackages: []OSVPackage{{Name: "jupyter-server", Ecosystem: "PyPI"}, {Name: "notebook", Ecosystem: "PyPI"}}, Keywords: []string{"jupyter server", "jupyter notebook"}},
	{Canonical: "jupyterhub", OSVPackages: []OSVPackage{{Name: "jupyterhub", Ecosystem: "PyPI"}}, Keywords: []string{"jupyterhub"}},
	{Canonical: "mlflow", OSVPackages: []OSVPackage{{Name: "mlflow", Ecosystem: "PyPI"}}, Keywords: []string{"mlflow"}},
	{Canonical: "airflow", OSVPackages: []OSVPackage{{Name: "apache-airflow", Ecosystem: "PyPI"}}, Keywords: []string{"apache airflow", "airflow"}},
	{Canonical: "n8n", OSVPackages: []OSVPackage{{Name: "n8n", Ecosystem: "npm"}}, Keywords: []string{"n8n"}},
	{Canonical: "grafana", Keywords: []string{"grafana"}},
	{Canonical: "kibana", Keywords: []string{"kibana"}},
	{Canonical: "elastic", Keywords: []string{"elasticsearch"}},
	{Canonical: "jenkins", Keywords: []string{"jenkins"}},
	{Canonical: "gitlab", Keywords: []string{"gitlab"}},
	{Canonical: "gitea", Keywords: []string{"gitea"}},
	{Canonical: "harbor", Keywords: []string{"harbor"}},
	{Canonical: "rancher", Keywords: []string{"rancher"}},
	{Canonical: "minio", OSVPackages: []OSVPackage{{Name: "github.com/minio/minio", Ecosystem: "Go"}}, Keywords: []string{"minio"}},
	{Canonical: "nextcloud", Keywords: []string{"nextcloud"}},
	{Canonical: "tomcat", Keywords: []string{"apache tomcat", "tomcat"}},
	{Canonical: "struts2", Keywords: []string{"apache struts", "struts2", "struts 2"}},
	{Canonical: "shiro", OSVPackages: []OSVPackage{{Name: "org.apache.shiro:shiro-core", Ecosystem: "Maven"}}, Keywords: []string{"apache shiro", "shiro"}},
	{Canonical: "fastjson", OSVPackages: []OSVPackage{{Name: "com.alibaba:fastjson", Ecosystem: "Maven"}}, Keywords: []string{"fastjson"}},
	{Canonical: "log4j", OSVPackages: []OSVPackage{{Name: "org.apache.logging.log4j:log4j-core", Ecosystem: "Maven"}}, Keywords: []string{"log4j"}},
	{Canonical: "spring", OSVPackages: []OSVPackage{{Name: "org.springframework:spring-core", Ecosystem: "Maven"}}, Keywords: []string{"spring framework", "spring cloud"}},
	{Canonical: "nginx", Keywords: []string{"nginx"}},
	{Canonical: "apache", Keywords: []string{"apache http server", "httpd"}},
	{Canonical: "wordpress", Keywords: []string{"wordpress"}},
	{Canonical: "thinkphp", Keywords: []string{"thinkphp"}},
	{Canonical: "redis", Keywords: []string{"redis"}},
	{Canonical: "mongodb", Keywords: []string{"mongodb"}},
}

// VulnRecord is a normalized CVE intelligence entry.
type VulnRecord struct {
	CVEID         string         `json:"cve_id"`
	GHSAID        string         `json:"ghsa_id,omitempty"`
	Title         string         `json:"title"`
	Summary       string         `json:"summary,omitempty"`
	Severity      string         `json:"severity"`
	CVSSScore     float64        `json:"cvss_score"`
	EPSSScore     float64        `json:"epss_score,omitempty"`
	KEV           bool           `json:"kev"` // in-the-wild exploitation (CISA KEV)
	KEVDetail     map[string]any `json:"kev_detail,omitempty"`
	Published     string         `json:"published,omitempty"`
	Products      []string       `json:"products,omitempty"`
	Ecosystems    []string       `json:"ecosystems,omitempty"`
	Ranges        []VersionRange `json:"ranges,omitempty"`
	FixedVersions []string       `json:"fixed_versions,omitempty"`
	SpecRanges    []string       `json:"spec_ranges,omitempty"` // raw >=x,<y specs when non-ECOSYSTEM
	// Match result when caller asked with a specific target version:
	Affected      *bool  `json:"affected,omitempty"`
	VersionTested string `json:"version_tested,omitempty"`
	MatchedBy     string `json:"matched_by,omitempty"`

	HasNucleiTemplate bool             `json:"has_nuclei_template"`
	NucleiTemplate    string           `json:"nuclei_template,omitempty"` // relative template path e.g. http/cves/2024/...
	NucleiSeverity    string           `json:"nuclei_severity,omitempty"`
	ExploitDB         []ExploitDBEntry `json:"exploitdb,omitempty"`
	PoCLinks          []string         `json:"poc_links,omitempty"`
	References        []string         `json:"references,omitempty"`
	PriorityScore     int              `json:"priority_score"` // host-computed ranking (higher = higher priority)
}

// PoCFile is a downloadable PoC script or template returned to callers (worker writes it to disk).
type PoCFile struct {
	Filename string `json:"filename"`
	Source   string `json:"source"` // exploitdb | nuclei | reference
	URL      string `json:"url,omitempty"`
	Content  string `json:"content"`
}

// Engine orchestrates OSV, GitHub Advisories, CISA KEV, FIRST EPSS, Exploit-DB,
// and nuclei-templates index without NVD (all sources public, API-key free).
type Engine struct {
	guard         *netguard.Guard
	store         *store.Store
	cache         *CacheStore
	http          *http.Client
	osv           *OSVSource
	kev           *KEVCatalog
	edb           *ExploitDBIndex
	cveBase       string
	ghsaBase      string
	nucleiRawBase string

	mu           sync.RWMutex
	nucleiIndex  map[string]NucleiTemplateEntry // CVE -> entry
	nucleiByProd map[string][]NucleiTemplateEntry
	nucleiLoaded time.Time
	nucleiCommit string
	warmOnce     sync.Once
}

func NewEngine(guard *netguard.Guard, st *store.Store) *Engine {
	if guard == nil {
		guard = netguard.New()
	}
	var pool *pgxpool.Pool
	if st != nil {
		pool = st.Pool()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cs := NewCacheStore(pool)
	_ = cs.EnsureSchema(ctx)
	hc := proxyhttp.MustClient(25 * time.Second)
	return &Engine{
		guard:         guard,
		store:         st,
		cache:         cs,
		http:          hc,
		osv:           NewOSVSource(hc),
		kev:           NewKEVCatalog(hc),
		edb:           NewExploitDBIndex(hc),
		cveBase:       "https://cveawg.mitre.org/api/cve/",
		ghsaBase:      "https://api.github.com",
		nucleiRawBase: "https://raw.githubusercontent.com/projectdiscovery/nuclei-templates",
		nucleiCommit:  "79fb682760ab3d5b0e22afbb44709353cbebf023",
	}
}

// OverrideHTTPClient replaces outbound HTTP client (for tests and proxy use).
func (e *Engine) OverrideHTTPClient(hc *http.Client) {
	if hc == nil {
		return
	}
	e.http = hc
	e.osv.Client = hc
	e.kev.client = hc
	e.edb.client = hc
}

// ResolveAliases finds matching product aliases for a free-form product string.
func ResolveAliases(product string) []ProductAlias {
	p := strings.ToLower(strings.TrimSpace(product))
	if p == "" {
		return nil
	}
	var out []ProductAlias
	for _, a := range BuiltinAliases {
		if strings.Contains(p, strings.ToLower(a.Canonical)) {
			out = append(out, a)
			continue
		}
		for _, k := range a.Keywords {
			if strings.Contains(p, strings.ToLower(k)) || strings.Contains(strings.ToLower(k), p) {
				out = append(out, a)
				break
			}
		}
	}
	return out
}

func (e *Engine) searchGHSA(ctx context.Context, q string) ([]GitHubAdvisory, error) {
	key := "ghsa:q:" + strings.ToLower(strings.TrimSpace(q))
	var cached []GitHubAdvisory
	if e.cache.Get(ctx, key, &cached) {
		return cached, nil
	}
	res, err := FetchGHSAAt(ctx, e.http, e.ghsaBase, q, "", 30)
	if err == nil {
		e.cache.Put(ctx, key, res, 6*time.Hour)
	}
	return res, err
}

func (e *Engine) queryOSVPackage(ctx context.Context, pkg OSVPackage) ([]OSVVuln, error) {
	key := "osv:pkg:" + pkg.Ecosystem + ":" + strings.ToLower(pkg.Name)
	var cached []OSVVuln
	if e.cache.Get(ctx, key, &cached) {
		return cached, nil
	}
	res, err := e.osv.QueryPackageAll(ctx, pkg)
	if err == nil {
		e.cache.Put(ctx, key, res, 12*time.Hour)
	}
	return res, err
}

// Search finds CVEs for a product and optional precise version, ranked by
// KEV > verified PoC availability > EPSS > CVSS.
func (e *Engine) Search(ctx context.Context, product, version, ecosystem string, limit int) ([]VulnRecord, error) {
	product = strings.TrimSpace(product)
	version = NormalizeVersion(version)
	if limit <= 0 || limit > 50 {
		limit = 15
	}
	if product == "" {
		return nil, errors.New("product is required (e.g. litellm, open-webui, grafana, apache http server)")
	}
	// If input looks like a direct CVE ID, return detail directly.
	if isCVEID(product) {
		rec, err := e.Detail(ctx, product)
		if err != nil {
			return nil, err
		}
		if version != "" {
			rec.enrich(version)
		}
		return []VulnRecord{*rec}, nil
	}

	aliases := ResolveAliases(product)
	byKey := map[string]*VulnRecord{}
	var errs []string

	// 1. OSV structured package queries (exact ecosystem version ranges).
	osvPkgs := []OSVPackage{}
	for _, a := range aliases {
		for _, p := range a.OSVPackages {
			if ecosystem == "" || strings.EqualFold(ecosystem, p.Ecosystem) {
				osvPkgs = appendUniqueOSV(osvPkgs, p)
			}
		}
	}
	if len(osvPkgs) == 0 {
		// Heuristic ecosystem guesses if caller supplied explicit ecosystem or generic package name.
		ecos := []string{}
		if ecosystem != "" {
			ecos = []string{ecosystem}
		} else {
			ecos = []string{"PyPI", "npm", "Maven", "Go", "crates.io"}
		}
		for _, ec := range ecos {
			osvPkgs = appendUniqueOSV(osvPkgs, OSVPackage{Name: strings.ToLower(product), Ecosystem: ec})
		}
	}
	// Cap parallel OSV queries to 4 most relevant packages.
	if len(osvPkgs) > 4 {
		osvPkgs = osvPkgs[:4]
	}
	var osvMu sync.Mutex
	var wg sync.WaitGroup
	for _, pkg := range osvPkgs {
		wg.Add(1)
		go func(p OSVPackage) {
			defer wg.Done()
			octx, oc := context.WithTimeout(ctx, 12*time.Second)
			defer oc()
			vulns, err := e.queryOSVPackage(octx, p)
			if err != nil {
				osvMu.Lock()
				errs = append(errs, err.Error())
				osvMu.Unlock()
				return
			}
			for _, v := range vulns {
				rec := recordFromOSV(&v)
				mergeRecord(byKey, rec)
			}
		}(pkg)
	}
	wg.Wait()

	// 2. GitHub Security Advisories search (catches non-package-manager web products like ollama, dify, grafana).
	ghsaQ := product
	if len(aliases) > 0 && len(aliases[0].Keywords) > 0 {
		ghsaQ = aliases[0].Keywords[0]
	}
	advisories, gerr := e.searchGHSA(ctx, ghsaQ)
	if gerr == nil {
		for _, a := range advisories {
			rec := recordFromGHSA(a)
			// Filter unrelated keyword noise: require product/keyword token in title or summary or affected package.
			if !ghsaRelevant(rec, product, aliases) {
				continue
			}
			mergeRecord(byKey, &rec)
		}
	} else {
		errs = append(errs, gerr.Error())
	}

	// 3. Local Nuclei templates matching by product/vendor keyword (fills PoC availability info and 1day coverage).
	templates, _ := e.nucleiIndexMap(ctx)
	var matchedTemplates []NucleiTemplateEntry
	for _, kw := range productKeywords(product, aliases) {
		matchedTemplates = append(matchedTemplates, templatesSearch(templates, kw)...)
	}
	seenNT := map[string]bool{}
	for _, nt := range matchedTemplates {
		if seenNT[nt.CVEID] {
			continue
		}
		seenNT[nt.CVEID] = true
		k := "cve:" + nt.CVEID
		if r, ok := byKey[k]; ok {
			r.HasNucleiTemplate = true
			r.NucleiTemplate = nt.FilePath
			r.NucleiSeverity = nt.Severity
			if r.CVSSScore == 0 {
				r.CVSSScore = parseFloatSafe(nt.CVSS)
			}
		} else {
			rec := VulnRecord{
				CVEID: nt.CVEID, Title: firstNonEmptyStr(nt.Name, nt.CVEID), Summary: nt.Name,
				Severity: normalizeSeverity(nt.Severity), CVSSScore: parseFloatSafe(nt.CVSS),
				Products: []string{product}, HasNucleiTemplate: true, NucleiTemplate: nt.FilePath, NucleiSeverity: nt.Severity,
			}
			byKey[k] = &rec
		}
	}

	out := make([]VulnRecord, 0, len(byKey))
	for _, r := range byKey {
		if len(r.Ranges) == 0 && len(r.SpecRanges) == 0 {
			// Enrich from nuclei description not enough; keep for version-less searches.
		}
		if version != "" {
			r.enrich(version)
			// Strict mode: if we have known ranges for this product and version does NOT match, exclude.
			if r.Affected != nil && !*r.Affected && len(r.Ranges)+len(r.SpecRanges) > 0 {
				continue
			}
		}
		out = append(out, *r)
	}
	computePriorities(out)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Affected != nil && out[j].Affected != nil {
			if *out[i].Affected != *out[j].Affected {
				return *out[i].Affected
			}
		}
		if out[i].PriorityScore != out[j].PriorityScore {
			return out[i].PriorityScore > out[j].PriorityScore
		}
		return out[i].Published > out[j].Published
	})
	// Truncate to limit BEFORE expensive external EPSS batch enrichment.
	if len(out) > limit {
		out = out[:limit]
	}
	e.enrichRecordsBatch(ctx, derefSlice(out))
	sort.SliceStable(out, func(i, j int) bool { return out[i].PriorityScore > out[j].PriorityScore })
	if len(out) == 0 && len(errs) > 0 {
		return nil, fmt.Errorf("no matching CVEs (source errors: %s)", strings.Join(errs, "; "))
	}
	return out, nil
}

func (r *VulnRecord) enrich(version string) {
	r.VersionTested = version
	r.Affected = nil
	if len(r.Ranges) > 0 {
		aff := VersionAffectedInAny(version, r.Ranges)
		r.Affected = &aff
		r.MatchedBy = "range"
		return
	}
	if len(r.SpecRanges) > 0 {
		for _, spec := range r.SpecRanges {
			if MatchVersionSpec(version, spec) {
				t := true
				r.Affected = &t
				r.MatchedBy = "spec"
				return
			}
		}
		f := false
		r.Affected = &f
		r.MatchedBy = "spec"
	}
}

func (e *Engine) enrichOneSync(ctx context.Context, r *VulnRecord) {
	if r.CVEID == "" {
		return
	}
	// Non-blocking lookups only; large feeds warm in background.
	e.warmIndexes()
	if k := e.kev.Peek(r.CVEID); k != nil {
		r.KEV = true
		r.KEVDetail = k
	}
	if edb := e.edb.PeekForCVE(r.CVEID); len(edb) > 0 {
		r.ExploitDB = edb
	}
	e.attachNuclei(ctx, r)
	computePriority(r)
}

func (e *Engine) enrichRecordsBatch(ctx context.Context, recs []*VulnRecord) {
	e.warmIndexes()
	for _, r := range recs {
		e.enrichOneSync(ctx, r)
	}
	// Batch EPSS lookups for uncached CVE IDs (max 40 per HTTP call).
	var need []string
	seen := map[string]bool{}
	var cachedEPSS = map[string]float64{}
	epssCacheMu.Lock()
	_ = e.cache.Get(ctx, "epss:last", &cachedEPSS)
	for _, r := range recs {
		if r.EPSSScore == 0 && r.CVEID != "" {
			if v, ok := cachedEPSS[r.CVEID]; ok {
				r.EPSSScore = v
			} else if !seen[r.CVEID] {
				seen[r.CVEID] = true
				need = append(need, r.CVEID)
			}
		}
	}
	epssCacheMu.Unlock()
	for i := 0; i < len(need); i += 40 {
		end := i + 40
		if end > len(need) {
			end = len(need)
		}
		ectx, cancel := context.WithTimeout(ctx, 6*time.Second)
		m := EPSSMap(ectx, e.http, need[i:end])
		cancel()
		for k, v := range m {
			cachedEPSS[k] = v
		}
	}
	if len(need) > 0 {
		epssCacheMu.Lock()
		e.cache.Put(ctx, "epss:last", cachedEPSS, 24*time.Hour)
		epssCacheMu.Unlock()
	}
	for _, r := range recs {
		if v, ok := cachedEPSS[r.CVEID]; ok {
			r.EPSSScore = v
		}
		computePriority(r)
	}
}

func (e *Engine) warmIndexes() {
	e.warmOnce.Do(func() {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			_ = e.kev.Refresh(ctx, false)
		}()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
			defer cancel()
			_ = e.edb.Refresh(ctx, false)
		}()
	})
}

func computePriority(r *VulnRecord) {
	s := 0.0
	if r.KEV {
		s += 500
	}
	if len(r.ExploitDB) > 0 {
		s += 120
	}
	if r.HasNucleiTemplate {
		s += 100
	}
	for _, l := range r.PoCLinks {
		low := strings.ToLower(l)
		if strings.Contains(low, "poc") || strings.Contains(low, "exploit") || strings.Contains(low, "packetstorm") || strings.Contains(low, "huntr.com") {
			s += 30
			break
		}
	}
	if r.Affected != nil && *r.Affected {
		s += 200
	}
	s += r.CVSSScore * 10
	s += r.EPSSScore * 150
	r.PriorityScore = int(s)
}

// Detail returns full intel on one CVE ID (OSV + GitHub Advisory + CISA KEV + EPSS + EDB + Nuclei + CVE.org).
func (e *Engine) Detail(ctx context.Context, cveID string) (*VulnRecord, error) {
	cveID = strings.ToUpper(strings.TrimSpace(cveID))
	if !isCVEID(cveID) {
		return nil, fmt.Errorf("invalid CVE ID %q (expected CVE-YYYY-NNNN)", cveID)
	}
	key := "cve:detail:" + cveID
	var cached VulnRecord
	if e.cache.Get(ctx, key, &cached) && (cached.Title != "" || cached.Summary != "" || len(cached.Ranges) > 0) {
		e.enrichRecordsBatch(ctx, []*VulnRecord{&cached})
		return &cached, nil
	}

	dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var (
		mu       sync.Mutex
		rec      *VulnRecord
		clRanges []VersionRange
		clProd   []string
		clSum    string
		clRefs   []string
		wg       sync.WaitGroup
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		gctx, gc := context.WithTimeout(dctx, 12*time.Second)
		defer gc()
		ov, err := e.osv.GetVuln(gctx, cveID)
		if err == nil && ov != nil {
			mu.Lock()
			r := recordFromOSV(ov)
			rec = r
			mu.Unlock()
		}
	}()
	go func() {
		defer wg.Done()
		gctx, gc := context.WithTimeout(dctx, 12*time.Second)
		defer gc()
		ghs, err := FetchGHSAAt(gctx, e.http, e.ghsaBase, "", cveID, 5)
		if err == nil && len(ghs) > 0 {
			gr := recordFromGHSA(ghs[0])
			mu.Lock()
			if rec == nil {
				rec = &gr
			} else {
				mergeRecordFields(rec, gr)
			}
			mu.Unlock()
		}
	}()
	go func() {
		defer wg.Done()
		gctx, gc := context.WithTimeout(dctx, 12*time.Second)
		defer gc()
		rg, pr, sm, rf := e.fetchCVEOrg(gctx, cveID)
		mu.Lock()
		clRanges, clProd, clSum, clRefs = rg, pr, sm, rf
		mu.Unlock()
	}()
	wg.Wait()

	mu.Lock()
	if rec == nil {
		rec = &VulnRecord{CVEID: cveID, Title: firstNonEmptyStr(clSum, cveID)}
	}
	if clSum != "" && (rec.Summary == "" || len(rec.Summary) < len(clSum)) {
		if rec.Summary == "" {
			rec.Summary = clSum
		}
	}
	if rec.Title == "" || rec.Title == rec.CVEID {
		rec.Title = firstNonEmptyStr(clSum, rec.GHSAID, cveID)
	}
	if len(rec.Ranges) == 0 && len(clRanges) > 0 {
		rec.Ranges = clRanges
	}
	if len(rec.Products) == 0 && len(clProd) > 0 {
		rec.Products = clProd
	}
	rec.References = appendUniqueStrings(rec.References, clRefs...)
	if rec.Severity == "" || rec.CVSSScore > 0 {
		rsev := severityFromCVSS(rec.CVSSScore)
		if rec.Severity == "" {
			rec.Severity = rsev
		}
	}
	mu.Unlock()

	// Only cache successful, non-empty records.
	if rec.Summary != "" || len(rec.Ranges) > 0 || len(rec.SpecRanges) > 0 || rec.Title != cveID {
		vt := rec.VersionTested
		e.enrichRecordsBatch(dctx, []*VulnRecord{rec})
		rec.VersionTested = vt
		computePriority(rec)
		e.cache.Put(ctx, key, *rec, 12*time.Hour)
		return rec, nil
	}
	// Even partial record gets non-blocking enrichment.
	e.enrichRecordsBatch(dctx, []*VulnRecord{rec})
	computePriority(rec)
	return rec, nil
}

func derefSlice(in []VulnRecord) []*VulnRecord {
	out := make([]*VulnRecord, len(in))
	for i := range in {
		out[i] = &in[i]
	}
	return out
}

func computePriorities(in []VulnRecord) {
	for i := range in {
		computePriority(&in[i])
	}
}

func (e *Engine) fetchEPSSBatch(ctx context.Context, recs []*VulnRecord) {
	ids := make([]string, 0, len(recs))
	for _, r := range recs {
		if r.CVEID != "" && r.EPSSScore == 0 {
			ids = append(ids, r.CVEID)
		}
	}
	if len(ids) == 0 {
		return
	}
	m := EPSSMap(ctx, e.http, ids)
	for _, r := range recs {
		if v, ok := m[r.CVEID]; ok {
			r.EPSSScore = v
		}
	}
}

func (e *Engine) cacheEPSS(ctx context.Context, ids []string) map[string]float64 {
	key := "epss:" + strings.Join(ids, ",")
	var m map[string]float64
	if e.cache.Get(ctx, key, &m) {
		return m
	}
	m = EPSSMap(ctx, e.http, ids)
	if len(m) > 0 {
		e.cache.Put(ctx, key, m, 24*time.Hour)
	}
	return m
}

func (e *Engine) attachNuclei(ctx context.Context, r *VulnRecord) {
	if r.CVEID == "" {
		return
	}
	m, err := e.nucleiIndexMap(ctx)
	if err != nil {
		return
	}
	if nt, ok := m[r.CVEID]; ok {
		r.HasNucleiTemplate = true
		r.NucleiTemplate = nt.FilePath
		r.NucleiSeverity = nt.Severity
	}
}

type cveOrgAffectedVersions struct {
	LessThan        string `json:"lessThan"`
	LessThanOrEqual string `json:"lessThanOrEqual"`
	Changes         []struct {
		At     string `json:"at"`
		Status string `json:"status"`
	} `json:"changes"`
}

func (e *Engine) fetchCVEOrg(ctx context.Context, cveID string) (ranges []VersionRange, products []string, summary string, refs []string) {
	var cached struct {
		Ranges   []VersionRange `json:"ranges"`
		Products []string       `json:"products"`
		Summary  string         `json:"summary"`
		Refs     []string       `json:"refs"`
	}
	key := "cveorg:" + cveID
	if e.cache.Get(ctx, key, &cached) {
		return cached.Ranges, cached.Products, cached.Summary, cached.Refs
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.cveBase+cveID, nil)
	if err != nil {
		return
	}
	req.Header.Set("User-Agent", "safeguard-next-cve")
	resp, err := e.http.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	data, _ := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes))
	var doc struct {
		Containers struct {
			CNA struct {
				Title        string `json:"title"`
				Descriptions []struct {
					Lang  string `json:"lang"`
					Value string `json:"value"`
				} `json:"descriptions"`
				Affected []struct {
					Vendor   string `json:"vendor"`
					Product  string `json:"product"`
					Versions []struct {
						Version         string `json:"version"`
						Status          string `json:"status"`
						LessThan        string `json:"lessThan"`
						LessThanOrEqual string `json:"lessThanOrEqual"`
						Changes         []struct {
							At     string `json:"at"`
							Status string `json:"status"`
						} `json:"changes"`
					} `json:"versions"`
				} `json:"affected"`
				References []struct {
					URL string `json:"url"`
				} `json:"references"`
			} `json:"cna"`
		} `json:"containers"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return
	}
	cna := doc.Containers.CNA
	summary = cna.Title
	if summary == "" {
		for _, d := range cna.Descriptions {
			if strings.HasPrefix(d.Lang, "en") {
				summary = clipText(d.Value, 400)
				break
			}
		}
	}
	for _, a := range cna.Affected {
		p := a.Product
		if p == "" || strings.EqualFold(p, "n/a") || strings.HasPrefix(p, "-") {
			continue
		}
		prodLabel := a.Vendor + "/" + p
		if a.Vendor == "" || strings.EqualFold(a.Vendor, "n/a") {
			prodLabel = p
		}
		products = appendUniqueStrings(products, prodLabel)
		for _, v := range a.Versions {
			if v.Status != "affected" {
				continue
			}
			if v.LessThan != "" || v.LessThanOrEqual != "" {
				ranges = append(ranges, VersionRange{Introduced: v.Version, Fixed: v.LessThan, LastAffected: v.LessThanOrEqual})
			} else if len(v.Changes) > 0 {
				curIntro := v.Version
				for _, ch := range v.Changes {
					if ch.Status == "unaffected" {
						ranges = append(ranges, VersionRange{Introduced: curIntro, Fixed: ch.At})
					} else if ch.Status == "affected" {
						curIntro = ch.At
					}
				}
			} else if isVersionLike(v.Version) {
				ranges = append(ranges, VersionRange{Introduced: v.Version, LastAffected: v.Version})
			}
		}
	}
	for _, r := range cna.References {
		if r.URL != "" {
			refs = appendUniqueStrings(refs, r.URL)
		}
	}
	cached = struct {
		Ranges   []VersionRange `json:"ranges"`
		Products []string       `json:"products"`
		Summary  string         `json:"summary"`
		Refs     []string       `json:"refs"`
	}{Ranges: ranges, Products: products, Summary: summary, Refs: refs}
	e.cache.Put(ctx, key, cached, 24*time.Hour)
	return
}

// DetailBatch enriches EPSS for multiple records in one HTTP call.
func (e *Engine) DetailBatch(ctx context.Context, cveIDs []string) []VulnRecord {
	out := make([]VulnRecord, 0, len(cveIDs))
	for _, id := range cveIDs {
		r, err := e.Detail(ctx, id)
		if err == nil {
			out = append(out, *r)
		}
	}
	return out
}

func (e *Engine) MatchVersion(cveID, version string) (*VulnRecord, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	r, err := e.Detail(ctx, cveID)
	if err != nil {
		return nil, err
	}
	r.enrich(version)
	return r, nil
}

// PoCRequest describes a PoC fetch operation.
type PoCRequest struct {
	CVEID    string `json:"cve_id"`
	Keyword  string `json:"keyword"`
	MaxFiles int    `json:"max_files"`
	MaxBytes int    `json:"max_bytes"`
}

// FetchPoC returns executable PoC scripts (Exploit-DB raw code + local/upstream nuclei template YAML).
func (e *Engine) FetchPoC(ctx context.Context, req PoCRequest) ([]PoCFile, *VulnRecord, error) {
	maxFiles := req.MaxFiles
	if maxFiles <= 0 || maxFiles > 8 {
		maxFiles = 4
	}
	maxBytes := req.MaxBytes
	if maxBytes <= 0 || maxBytes > 262144 {
		maxBytes = 131072
	}
	var files []PoCFile
	var rec *VulnRecord

	if strings.TrimSpace(req.CVEID) != "" {
		cid := strings.ToUpper(strings.TrimSpace(req.CVEID))
		rec, _ = e.Detail(ctx, cid)
		if rec == nil {
			rec = &VulnRecord{CVEID: cid}
		}
		e.attachNuclei(ctx, rec)
		// 1. Nuclei YAML template (fetch from raw.githubusercontent or read local template root if provided by caller via OS overlay).
		if rec.NucleiTemplate != "" {
			rawURL := strings.TrimRight(e.nucleiRawBase, "/") + "/" + e.nucleiCommit + "/" + rec.NucleiTemplate
			if body, err := e.fetchRawURLCached(ctx, rawURL); err == nil && len(body) > 0 {
				files = append(files, PoCFile{
					Filename: rec.CVEID + "-nuclei.yaml", Source: "nuclei", URL: rawURL, Content: clipBytes(string(body), maxBytes),
				})
			}
		}
		// 2. Exploit-DB PoC code files (ensure CSV index is downloaded first, own timeout budget).
		ectx, ecancel := context.WithTimeout(ctx, 15*time.Second)
		_ = e.edb.Refresh(ectx, false)
		ecancel()
		edb := e.edb.PeekForCVE(cid)
		edb = sortEDBPoCs(edb)
		for _, ent := range edb {
			if len(files) >= maxFiles {
				break
			}
			// Prefer non-dos entries when both exist, still allow dos if only thing available.
			if ent.Type == "dos" && len(edb) > 2 {
				continue
			}
			body, err := edbPoCFetchCached(e, ctx, ent.File)
			if err != nil || strings.TrimSpace(body) == "" {
				continue
			}
			ext := strings.ToLower(filepathExt(ent.File))
			name := fmt.Sprintf("%s-EDB-%s%s", cid, ent.ID, ext)
			files = append(files, PoCFile{
				Filename: name, Source: "exploitdb", URL: "https://www.exploit-db.com/exploits/" + ent.ID,
				Content: clipBytes(body, maxBytes),
			})
		}
		// 3. PoC-in-GitHub / huntr / packetstorm reference links for manual web fetch if code wasn't in EDB.
		return files, rec, nil
	}

	// Keyword search on Exploit-DB.
	edb := e.edb.Search(ctx, req.Keyword, 15)
	for _, ent := range edb {
		if len(files) >= maxFiles {
			break
		}
		body, err := edbPoCFetchCached(e, ctx, ent.File)
		if err != nil {
			continue
		}
		name := fmt.Sprintf("EDB-%s%s", ent.ID, strings.ToLower(filepathExt(ent.File)))
		files = append(files, PoCFile{Filename: name, Source: "exploitdb", URL: "https://www.exploit-db.com/exploits/" + ent.ID, Content: clipBytes(body, maxBytes)})
	}
	return files, nil, nil
}

func (e *Engine) fetchRawURL(ctx context.Context, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "safeguard-next-cve")
	resp, err := e.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 2<<20))
}

func (e *Engine) nucleiIndexMap(ctx context.Context) (map[string]NucleiTemplateEntry, error) {
	e.mu.RLock()
	if e.nucleiIndex != nil && time.Since(e.nucleiLoaded) < 12*time.Hour {
		m := e.nucleiIndex
		e.mu.RUnlock()
		return m, nil
	}
	e.mu.RUnlock()

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.nucleiIndex != nil && time.Since(e.nucleiLoaded) < 12*time.Hour {
		return e.nucleiIndex, nil
	}
	var list []NucleiTemplateEntry
	if e.cache.Get(ctx, "nuclei:cves-index", &list) && len(list) > 0 {
		m := make(map[string]NucleiTemplateEntry, len(list))
		for _, nt := range list {
			m[nt.CVEID] = nt
		}
		e.nucleiIndex = m
		e.nucleiLoaded = time.Now()
		return m, nil
	}
	list, err := FetchNucleiCVESIndexAt(ctx, e.http, e.nucleiRawBase, e.nucleiCommit)
	if err != nil {
		return nil, err
	}
	e.cache.Put(ctx, "nuclei:cves-index", list, 24*time.Hour)
	m := make(map[string]NucleiTemplateEntry, len(list))
	for _, nt := range list {
		m[nt.CVEID] = nt
	}
	e.nucleiIndex = m
	e.nucleiLoaded = time.Now()
	return m, nil
}

// Execute implements file-bridge command strings for sandbox ./.orch-bin/orch-cve.
// Supported:
//
//	search <product> [--version <ver>] [--eco <eco>] [--limit N]
//	detail <CVE-ID> [--version <ver>]
//	poc <CVE-ID>        (prints JSON with pocs + template_path so orch-cve script saves files locally)
//	poc_search <query>
func (e *Engine) Execute(ctx context.Context, cmd string) (string, error) {
	args := splitShellArgs(cmd)
	if len(args) == 0 {
		return "", errors.New("usage: search <product> [--version V] [--eco E] [--limit N] | detail <CVE-ID> [--version V] | poc <CVE-ID> | poc_search <query>")
	}
	opt := parseOptions(args[1:])
	switch args[0] {
	case "search":
		prod := opt.positional
		if len(prod) == 0 {
			return "", errors.New("usage: search <product> [--version V] [--eco E]")
		}
		limit := 12
		if l := opt.get("limit"); l != "" {
			_, _ = fmt.Sscan(l, &limit)
		}
		res, err := e.Search(ctx, strings.Join(prod, " "), opt.get("version"), opt.get("eco"), limit)
		if err != nil {
			return "", err
		}
		b, _ := json.Marshal(map[string]any{"count": len(res), "product": strings.Join(prod, " "), "version": NormalizeVersion(opt.get("version")), "results": res})
		return string(b), nil
	case "detail":
		if len(opt.positional) == 0 {
			return "", errors.New("usage: detail <CVE-ID> [--version V]")
		}
		r, err := e.Detail(ctx, opt.positional[0])
		if err != nil {
			return "", err
		}
		if v := opt.get("version"); v != "" {
			r.enrich(NormalizeVersion(v))
		}
		b, _ := json.Marshal(r)
		return string(b), nil
	case "match":
		if len(opt.positional) < 2 {
			return "", errors.New("usage: match <CVE-ID> <version>")
		}
		r, err := e.Detail(ctx, opt.positional[0])
		if err != nil {
			return "", err
		}
		r.enrich(NormalizeVersion(opt.positional[1]))
		b, _ := json.Marshal(r)
		return string(b), nil
	case "poc":
		if len(opt.positional) == 0 {
			return "", errors.New("usage: poc <CVE-ID>")
		}
		files, rec, err := e.FetchPoC(ctx, PoCRequest{CVEID: opt.positional[0]})
		if err != nil {
			return "", err
		}
		b, _ := json.Marshal(map[string]any{"cve_id": strings.ToUpper(opt.positional[0]), "record": rec, "files": files, "nuclei_cmd": recNucleiCmd(rec)})
		return string(b), nil
	case "poc_search":
		q := strings.Join(opt.positional, " ")
		if strings.TrimSpace(q) == "" {
			return "", errors.New("usage: poc_search <keyword>")
		}
		files, _, err := e.FetchPoC(ctx, PoCRequest{Keyword: q, MaxFiles: 4})
		if err != nil {
			return "", err
		}
		b, _ := json.Marshal(map[string]any{"query": q, "files": files})
		return string(b), nil
	}
	return "", fmt.Errorf("unknown orch-cve subcommand %q", args[0])
}

func recNucleiCmd(r *VulnRecord) string {
	if r == nil {
		return ""
	}
	if r.NucleiTemplate != "" {
		return "nuclei -duc -ni -t " + r.NucleiTemplate + " -u <TARGET_URL> -jsonl -o result.jsonl"
	}
	return "nuclei -duc -ni -tags cve -u <TARGET_URL> -jsonl -o result.jsonl"
}

// PreloadAsync warms KEV, Exploit-DB CSV and nuclei CVE index caches in background
// so the first user query is fast and never blocked on big CSV downloads.
func (e *Engine) PreloadAsync() {
	e.warmIndexes()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		_, _ = e.nucleiIndexMap(ctx)
	}()
}

var (
	epssCacheMu sync.Mutex
	rawCacheMu  sync.Mutex
	rawCache    = map[string]rawCacheEntry{}
)

type rawCacheEntry struct {
	data []byte
	exp  time.Time
}

func (e *Engine) fetchRawURLCached(ctx context.Context, u string) ([]byte, error) {
	rawCacheMu.Lock()
	if it, ok := rawCache[u]; ok && time.Now().Before(it.exp) {
		b := append([]byte(nil), it.data...)
		rawCacheMu.Unlock()
		return b, nil
	}
	rawCacheMu.Unlock()
	b, err := e.fetchRawURL(ctx, u)
	if err == nil && len(b) > 0 {
		rawCacheMu.Lock()
		if len(rawCache) > 1024 {
			rawCache = map[string]rawCacheEntry{}
		}
		rawCache[u] = rawCacheEntry{data: append([]byte(nil), b...), exp: time.Now().Add(7 * 24 * time.Hour)}
		rawCacheMu.Unlock()
	}
	return b, err
}

func edbPoCFetchCached(e *Engine, ctx context.Context, file string) (string, error) {
	rawCacheMu.Lock()
	if it, ok := rawCache["edb:"+file]; ok && time.Now().Before(it.exp) {
		s := string(it.data)
		rawCacheMu.Unlock()
		return s, nil
	}
	rawCacheMu.Unlock()
	s, err := e.edb.FetchPoC(ctx, file)
	if err == nil && strings.TrimSpace(s) != "" {
		rawCacheMu.Lock()
		rawCache["edb:"+file] = rawCacheEntry{data: []byte(s), exp: time.Now().Add(7 * 24 * time.Hour)}
		rawCacheMu.Unlock()
	}
	return s, err
}
