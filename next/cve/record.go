package cve

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

var reCVEID = regexp.MustCompile(`(?i)^CVE-\d{4}-\d{4,}$`)

func isCVEID(s string) bool { return reCVEID.MatchString(strings.TrimSpace(s)) }

func isVersionLike(s string) bool {
	s = strings.TrimSpace(s)
	return s != "" && s != "*" && s != "-" && (s[0] >= '0' && s[0] <= '9' || strings.HasPrefix(strings.ToLower(s), "v"))
}

func normalizeSeverity(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "critical", "high", "medium", "low":
		return s
	case "moderate":
		return "medium"
	default:
		if s == "unknown" || s == "none" {
			return "info"
		}
		return "medium"
	}
}

func severityFromCVSS(score float64) string {
	switch {
	case score >= 9.0:
		return "critical"
	case score >= 7.0:
		return "high"
	case score >= 4.0:
		return "medium"
	case score > 0:
		return "low"
	}
	return "medium"
}

func parseFloatSafe(s string) float64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		// handle strings like "9.8" or "CVSS:3.1/...9.8" fallback via regex
		if m := regexp.MustCompile(`\d+\.\d+`).FindString(s); m != "" {
			f, _ = strconv.ParseFloat(m, 64)
		}
	}
	return f
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func appendUniqueStrings(dst []string, vals ...string) []string {
	seen := map[string]bool{}
	for _, d := range dst {
		seen[d] = true
	}
	for _, v := range vals {
		v = strings.TrimSpace(v)
		if v != "" && !seen[v] {
			seen[v] = true
			dst = append(dst, v)
		}
	}
	return dst
}

func appendUniqueOSV(dst []OSVPackage, vals ...OSVPackage) []OSVPackage {
	seen := map[string]bool{}
	for _, d := range dst {
		seen[strings.ToLower(d.Ecosystem+":"+d.Name)] = true
	}
	for _, v := range vals {
		k := strings.ToLower(v.Ecosystem + ":" + v.Name)
		if !seen[k] {
			seen[k] = true
			dst = append(dst, v)
		}
	}
	return dst
}

func clipBytes(s string, n int) string {
	if n <= 0 || len(s) <= n {
		return s
	}
	for n > 0 && !utf8.ValidString(s[:n]) {
		n--
	}
	return s[:n] + "\n# ... [truncated]\n"
}

func filepathExt(f string) string {
	idx := strings.LastIndexByte(f, '.')
	if idx < 0 || len(f)-idx > 6 {
		return ".txt"
	}
	return f[idx:]
}

func recordFromOSV(v *OSVVuln) *VulnRecord {
	cid := v.CVEID()
	r := &VulnRecord{
		CVEID: cid, GHSAID: v.GHSAID(), Title: firstNonEmptyStr(v.Summary, v.ID),
		Summary: clipText(v.Details, 1200), Published: v.Published,
	}
	if r.CVEID == "" {
		// Non-CVE advisory: keep GHSA ID in CVEID slot if that's all we have, or skip CVE-only merge.
		if strings.HasPrefix(strings.ToUpper(v.ID), "GHSA-") {
			r.GHSAID = strings.ToUpper(v.ID)
			r.CVEID = r.GHSAID
		}
	}
	for _, sev := range v.Severity {
		if strings.HasPrefix(sev.Score, "CVSS:") {
			// Vector present; score computed below from database_specific or CVSS base approximation.
			continue
		}
	}
	if v.DatabaseSpecific.CVSS.Score > 0 {
		r.CVSSScore = v.DatabaseSpecific.CVSS.Score
	}
	switch strings.ToUpper(v.DatabaseSpecific.Severity) {
	case "CRITICAL", "HIGH", "MODERATE", "LOW":
		r.Severity = normalizeSeverity(v.DatabaseSpecific.Severity)
	}
	for _, a := range v.Affected {
		pkgLabel := a.Package.Name
		if a.Package.Ecosystem != "" {
			pkgLabel = a.Package.Ecosystem + ":" + a.Package.Name
			r.Ecosystems = appendUniqueStrings(r.Ecosystems, a.Package.Ecosystem)
		}
		r.Products = appendUniqueStrings(r.Products, pkgLabel)
		for _, rg := range a.Ranges {
			if rg.Type == "ECOSYSTEM" || rg.Type == "SEMVER" || rg.Type == "" {
				rr := eventsToRanges(rg.Events)
				r.Ranges = append(r.Ranges, rr...)
				for _, x := range rr {
					if x.Fixed != "" {
						r.FixedVersions = appendUniqueStrings(r.FixedVersions, x.Fixed)
					}
				}
			}
		}
	}
	for _, ref := range v.References {
		r.References = appendUniqueStrings(r.References, ref.URL)
		if ref.Type == "ADVISORY" || ref.Type == "ARTICLE" || ref.Type == "WEB" {
			low := strings.ToLower(ref.URL)
			if strings.Contains(low, "packetstorm") || strings.Contains(low, "exploit-db") || strings.Contains(low, "huntr.com") || strings.Contains(low, "github.com") {
				r.PoCLinks = appendUniqueStrings(r.PoCLinks, ref.URL)
			}
		}
	}
	r.Ranges = dedupRanges(r.Ranges)
	r.Summary = clipText(firstNonEmptyStr(v.Summary, r.Summary), 400)
	return r
}

func recordFromGHSA(a GitHubAdvisory) VulnRecord {
	r := VulnRecord{
		CVEID: strings.ToUpper(strings.TrimSpace(a.CVEID)), GHSAID: strings.ToUpper(a.GHSAID),
		Title: firstNonEmptyStr(a.Summary, a.GHSAID), Summary: clipText(a.Summary, 400),
		Severity: normalizeSeverity(a.Severity), Published: a.PublishedAt,
		CVSSScore: a.CVSS.Score,
	}
	if r.CVSSScore == 0 && a.CVSS.Score == 0 {
		r.CVSSScore = 0
	}
	if r.Severity == "" {
		r.Severity = severityFromCVSS(r.CVSSScore)
	}
	if r.CVEID == "" {
		r.CVEID = r.GHSAID
	}
	for _, v := range a.RawVulnerabilities {
		pkgLabel := v.Package.Name
		if v.Package.Ecosystem != "" {
			pkgLabel = v.Package.Ecosystem + ":" + v.Package.Name
			r.Ecosystems = appendUniqueStrings(r.Ecosystems, v.Package.Ecosystem)
		}
		r.Products = appendUniqueStrings(r.Products, pkgLabel)
		if v.VulnerableVersionRange != "" {
			r.SpecRanges = appendUniqueStrings(r.SpecRanges, v.VulnerableVersionRange)
			// Also convert common ">=x, <y" specs to VersionRange for range math.
			if vr, ok := specToRange(v.VulnerableVersionRange); ok {
				r.Ranges = append(r.Ranges, vr)
			}
		}
		if v.FirstPatchedVersion != nil && *v.FirstPatchedVersion != "" {
			r.FixedVersions = appendUniqueStrings(r.FixedVersions, *v.FirstPatchedVersion)
		}
	}
	r.Ranges = dedupRanges(r.Ranges)
	for _, ref := range a.References {
		r.References = appendUniqueStrings(r.References, ref)
		low := strings.ToLower(ref)
		if strings.Contains(low, "poc") || strings.Contains(low, "exploit") || strings.Contains(low, "packetstorm") || strings.Contains(low, "huntr") {
			r.PoCLinks = appendUniqueStrings(r.PoCLinks, ref)
		}
	}
	if a.HTMLURL != "" {
		r.References = appendUniqueStrings([]string{a.HTMLURL}, r.References...)
	}
	return r
}

func specToRange(spec string) (VersionRange, bool) {
	// Parse ">= 1.2.3, < 1.4.0" into VersionRange (only strict comparison operators).
	var vr VersionRange
	terms := strings.Split(spec, ",")
	count := 0
	for _, t := range terms {
		t = strings.TrimSpace(t)
		switch {
		case strings.HasPrefix(t, ">="):
			vr.Introduced = strings.TrimSpace(strings.TrimPrefix(t, ">="))
			count++
		case strings.HasPrefix(t, ">"):
			sv := strings.TrimSpace(strings.TrimPrefix(t, ">"))
			// exclusive lower bound approximated
			vr.Introduced = sv + ".0.1"
			count++
		case strings.HasPrefix(t, "<="):
			vr.LastAffected = strings.TrimSpace(strings.TrimPrefix(t, "<="))
			count++
		case strings.HasPrefix(t, "<"):
			vr.Fixed = strings.TrimSpace(strings.TrimPrefix(t, "<"))
			count++
		}
	}
	return vr, count > 0
}

func dedupRanges(in []VersionRange) []VersionRange {
	seen := map[VersionRange]bool{}
	var out []VersionRange
	for _, r := range in {
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	return out
}

// mergeRecord merges an incoming record into map by stable key (CVE ID preferred).
func mergeRecord(m map[string]*VulnRecord, rec *VulnRecord) {
	key := rec.CVEID
	if key == "" {
		key = rec.GHSAID
	}
	if key == "" {
		return
	}
	k := "cve:" + strings.ToUpper(key)
	existing, ok := m[k]
	if !ok {
		// Try matching by GHSA if an earlier OSV record used GHSA as its key.
		if rec.GHSAID != "" {
			for ek, ev := range m {
				if ev.GHSAID == rec.GHSAID {
					k = ek
					existing = ev
					ok = true
					break
				}
			}
		}
	}
	if !ok {
		cp := *rec
		m[k] = &cp
		return
	}
	mergeRecordFields(existing, *rec)
}

func mergeRecordFields(dst *VulnRecord, src VulnRecord) {
	if src.CVEID != "" && strings.HasPrefix(src.CVEID, "CVE-") {
		dst.CVEID = src.CVEID
	}
	if src.GHSAID != "" {
		dst.GHSAID = src.GHSAID
	}
	if src.Title != "" && len(src.Title) > len(dst.Title) && dst.Title == dst.CVEID {
		dst.Title = src.Title
	}
	if dst.Summary == "" && src.Summary != "" {
		dst.Summary = src.Summary
	}
	if src.CVSSScore > dst.CVSSScore {
		dst.CVSSScore = src.CVSSScore
	}
	if src.Severity != "" && dst.CVSSScore == 0 {
		dst.Severity = src.Severity
	}
	if dst.Published == "" {
		dst.Published = src.Published
	}
	if len(src.Ranges) > len(dst.Ranges) {
		dst.Ranges = src.Ranges
	}
	dst.SpecRanges = appendUniqueStrings(dst.SpecRanges, src.SpecRanges...)
	dst.FixedVersions = appendUniqueStrings(dst.FixedVersions, src.FixedVersions...)
	dst.Products = appendUniqueStrings(dst.Products, src.Products...)
	dst.Ecosystems = appendUniqueStrings(dst.Ecosystems, src.Ecosystems...)
	dst.References = appendUniqueStrings(dst.References, src.References...)
	dst.PoCLinks = appendUniqueStrings(dst.PoCLinks, src.PoCLinks...)
}

func ghsaRelevant(r VulnRecord, product string, aliases []ProductAlias) bool {
	hay := strings.ToLower(r.Title + " " + r.Summary + " " + strings.Join(r.Products, " "))
	p := strings.ToLower(product)
	if strings.Contains(hay, p) {
		return true
	}
	for _, a := range aliases {
		for _, kw := range a.Keywords {
			if strings.Contains(hay, strings.ToLower(kw)) {
				return true
			}
		}
		for _, pkg := range a.OSVPackages {
			if strings.Contains(hay, strings.ToLower(pkg.Name)) {
				return true
			}
		}
	}
	return false
}

func productKeywords(product string, aliases []ProductAlias) []string {
	out := []string{strings.ToLower(product)}
	for _, a := range aliases {
		out = append(out, strings.ToLower(a.Canonical))
		out = append(out, a.Keywords...)
	}
	return out
}

func templatesSearch(m map[string]NucleiTemplateEntry, keyword string) []NucleiTemplateEntry {
	keyword = strings.ToLower(strings.TrimSpace(keyword))
	if keyword == "" {
		return nil
	}
	var out []NucleiTemplateEntry
	for _, nt := range m {
		hay := strings.ToLower(nt.Name + " " + nt.FilePath)
		if strings.Contains(hay, keyword) {
			out = append(out, nt)
		}
	}
	return out
}

func sortEDBPoCs(in []ExploitDBEntry) []ExploitDBEntry {
	out := append([]ExploitDBEntry(nil), in...)
	// Copy then stable sort via simple insertion to avoid extra imports.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && edbRank(out[j]) > edbRank(out[j-1]); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func edbRank(e ExploitDBEntry) int {
	s := 0
	if e.Verified {
		s += 20
	}
	switch e.Type {
	case "webapps", "remote":
		s += 50
	case "local":
		s += 20
	case "dos":
		s -= 50
	}
	if strings.HasSuffix(e.File, ".py") || strings.HasSuffix(e.File, ".sh") || strings.HasSuffix(e.File, ".rb") {
		s += 15
	}
	return s
}

func jsonRaw(b []byte) json.RawMessage { return b }

func splitShellArgs(s string) []string {
	var out []string
	var cur strings.Builder
	inQ := rune(0)
	esc := false
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, r := range s {
		if esc {
			cur.WriteRune(r)
			esc = false
			continue
		}
		if r == '\\' {
			esc = true
			continue
		}
		if inQ != 0 {
			if r == inQ {
				inQ = 0
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		if r == '\'' || r == '"' {
			inQ = r
			continue
		}
		if r == ' ' || r == '\t' || r == '\n' {
			flush()
			continue
		}
		cur.WriteRune(r)
	}
	flush()
	return out
}

type options struct {
	positional []string
	kv         map[string]string
}

func (o options) get(k string) string {
	if o.kv == nil {
		return ""
	}
	return o.kv[k]
}

func parseOptions(args []string) options {
	o := options{kv: map[string]string{}}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "--") {
			key := strings.TrimPrefix(a, "--")
			if eq := strings.IndexByte(key, '='); eq >= 0 {
				o.kv[key[:eq]] = key[eq+1:]
				continue
			}
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") {
				o.kv[key] = args[i+1]
				i++
			} else {
				o.kv[key] = "true"
			}
			continue
		}
		o.positional = append(o.positional, a)
	}
	return o
}
