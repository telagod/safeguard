package db

import (
	"database/sql"
	"fmt"
	"log"
	"regexp"
	"strings"
)

// restoreMaskedSecretsFlag guards the one-time startup pass. The version is
// bumped when the abbreviation patterns gain coverage.
const restoreMaskedSecretsFlag = "secret_plaintext_restore_v4"

// RestoreMaskedSecretsOnce rewrites legacy masked credential abbreviations
// ("<fe4893…fa09>", "sk-proj-…EgQA", "sk-proj-****…ilYA", "fe48932c...")
// back to the full plaintext values present elsewhere in the database. Output
// masking was disabled, so historical reports and findings should read as
// plaintext too. It runs once per flag version.
func (d *DB) RestoreMaskedSecretsOnce() (int, error) {
	if d == nil || d.DB == nil {
		return 0, nil
	}
	if v, _, _ := d.GetSetting(restoreMaskedSecretsFlag); v == "true" {
		return 0, nil
	}
	updated, err := d.RestoreMaskedSecrets()
	if err != nil {
		return updated, err
	}
	if err := d.SetSetting(restoreMaskedSecretsFlag, "true"); err != nil {
		return updated, err
	}
	return updated, nil
}

// RestoreMaskedSecrets rewrites masked credential abbreviations across the
// display tables without a one-time flag. New findings keep arriving with
// abbreviated keys, so the maintenance loop runs this periodically.
func (d *DB) RestoreMaskedSecrets() (int, error) {
	if d == nil || d.DB == nil {
		return 0, nil
	}
	rows, err := d.loadRestoreRows()
	if err != nil {
		return 0, err
	}
	res := newMaskResolver()
	texts := make([]string, 0, len(rows)*4)
	for _, r := range rows {
		for _, c := range r.cols {
			texts = append(texts, c.val)
			res.addPoolText(c.val)
		}
	}
	prunePoolFragments(res.pool)
	// Keys that only ever reached the database through agent logs need their
	// full form recovered before the display tables can be restored.
	if prefixes := res.unresolvedPrefixes(texts); len(prefixes) > 0 {
		d.lookupLogSecrets(res, prefixes)
	}

	updated := 0
	for _, r := range rows {
		if r.poolOnly {
			continue
		}
		rowRes := res.forRow(r.cols)
		changed := false
		for i := range r.cols {
			c := &r.cols[i]
			next := rowRes.restore(c.val)
			if next != c.val {
				c.val = next
				changed = true
			}
		}
		if !changed {
			continue
		}
		changed, err := d.updateRestoreRow(r)
		if err != nil {
			return updated, err
		}
		if changed {
			updated++
		}
	}
	if updated > 0 {
		log.Printf("[secrets] restored plaintext credentials in %d row(s)", updated)
	}
	return updated, nil
}

type restoreCol struct {
	name string
	orig string
	val  string
	json bool
}

type restoreRow struct {
	table    string
	id       int64
	cols     []restoreCol
	poolOnly bool
}

func (d *DB) loadRestoreRows() ([]restoreRow, error) {
	var out []restoreRow
	load := func(table, query string, cols []restoreCol) error {
		rs, err := d.Query(query)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			row := restoreRow{table: table, cols: make([]restoreCol, len(cols))}
			dest := make([]any, 0, len(cols)+1)
			dest = append(dest, &row.id)
			for i, c := range cols {
				row.cols[i] = restoreCol{name: c.name, json: c.json}
				dest = append(dest, &row.cols[i].val)
			}
			if err := rs.Scan(dest...); err != nil {
				return err
			}
			for i := range row.cols {
				row.cols[i].orig = row.cols[i].val
			}
			out = append(out, row)
		}
		return rs.Err()
	}

	if err := load("findings", `SELECT id, COALESCE(name,''), COALESCE(summary,''), COALESCE(evidence,''), COALESCE(report,''), COALESCE(intel_meta::text,'{}')
FROM findings`, []restoreCol{{name: "name"}, {name: "summary"}, {name: "evidence"}, {name: "report"}, {name: "intel_meta", json: true}}); err != nil {
		return nil, err
	}
	if err := load("action_reports", `SELECT id, COALESCE(title,''), COALESCE(body_md,''), COALESCE(loot_items::text,'[]'), COALESCE(reproduction_md,''), COALESCE(impact_md,''), COALESCE(remediation_md,''), COALESCE(what_is_it,''), COALESCE(what_can_it_do,''), COALESCE(how_to_use,''), COALESCE(next_steps,'')
FROM action_reports`, []restoreCol{{name: "title"}, {name: "body_md"}, {name: "loot_items", json: true}, {name: "reproduction_md"}, {name: "impact_md"}, {name: "remediation_md"}, {name: "what_is_it"}, {name: "what_can_it_do"}, {name: "how_to_use"}, {name: "next_steps"}}); err != nil {
		return nil, err
	}
	if err := load("capability_handles", `SELECT id, COALESCE(label,''), COALESCE(target_scope,''), COALESCE(capabilities::text,'{}')
FROM capability_handles`, []restoreCol{{name: "label"}, {name: "target_scope"}, {name: "capabilities", json: true}}); err != nil {
		return nil, err
	}
	// The decrypted secret_plain values are added to the resolver pool below;
	// they are not rewritten themselves (they stay sealed at rest).
	if err := load("verification_runs", `SELECT id, COALESCE(response_excerpt,''), COALESCE(metadata::text,'{}')
FROM verification_runs`, []restoreCol{{name: "response_excerpt"}, {name: "metadata", json: true}}); err != nil {
		return nil, err
	}
	if err := load("finding_traffic_bindings", `SELECT id, COALESCE(note,'')
FROM finding_traffic_bindings`, []restoreCol{{name: "note"}}); err != nil {
		return nil, err
	}
	// capability_handles.secret_plain is the authoritative plaintext pool for
	// keys that never appeared in finding prose.
	rs, err := d.Query(`SELECT id, COALESCE(secret_plain,'') FROM capability_handles`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	for rs.Next() {
		var id int64
		var sealed string
		if err := rs.Scan(&id, &sealed); err != nil {
			return nil, err
		}
		if strings.TrimSpace(sealed) == "" {
			continue
		}
		plain, err := openSecret(colCapHandleSecret, sealed)
		if err != nil {
			log.Printf("[secrets] restore pool: skip capability handle #%d: %v", id, err)
			continue
		}
		out = append(out, restoreRow{table: "capability_handles", id: id, poolOnly: true, cols: []restoreCol{{name: "secret_plain", val: plain}}})
	}
	return out, rs.Err()
}

// updateRestoreRow writes only changed columns, guarded by compare-and-swap on
// the original value of each column so a concurrent agent write during the
// pass is never clobbered by a stale snapshot. It reports whether the row was
// written.
func (d *DB) updateRestoreRow(r restoreRow) (bool, error) {
	if len(r.cols) == 0 {
		return false, nil
	}
	// poolOnly rows are never written back.
	sets := make([]string, 0, len(r.cols))
	guards := make([]string, 0, len(r.cols))
	args := make([]any, 0, len(r.cols)*2+1)
	args = append(args, r.id)
	for _, c := range r.cols {
		if c.val == c.orig {
			continue
		}
		args = append(args, c.val)
		expr := fmt.Sprintf("$%d", len(args))
		if c.json {
			expr += "::jsonb"
		}
		sets = append(sets, fmt.Sprintf("%s=%s", c.name, expr))
		args = append(args, c.orig)
		guard := fmt.Sprintf("%s IS NOT DISTINCT FROM $%d", c.name, len(args))
		if c.json {
			guard = fmt.Sprintf("%s IS NOT DISTINCT FROM $%d::jsonb", c.name, len(args))
		}
		guards = append(guards, guard)
	}
	if len(sets) == 0 {
		return false, nil
	}
	query := `UPDATE ` + r.table + ` SET ` + strings.Join(sets, ", ") + ` WHERE id=$1 AND ` + strings.Join(guards, " AND ")
	res, err := d.Exec(query, args...)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

type maskResolver struct {
	pool map[string]int
	row  map[string]int
}

func newMaskResolver() *maskResolver {
	return &maskResolver{pool: map[string]int{}}
}

// forRow returns a resolver that prefers full tokens present in the same row.
// Prose mentions like "sk-proj-…T3BlbkFJ…" are ambiguous across the global
// pool; the key quoted in that very finding is the right answer.
func (r *maskResolver) forRow(cols []restoreCol) *maskResolver {
	row := &maskResolver{pool: r.pool, row: map[string]int{}}
	for _, c := range cols {
		for _, m := range restoreFullSecretRe.FindAllString(c.val, -1) {
			if isPlausiblePoolToken(m) {
				row.row[m]++
			}
		}
	}
	return row
}

var (
	restoreAngleRe      = regexp.MustCompile(`<([A-Za-z0-9_.-]+)…([A-Za-z0-9_.-]+)>`)
	restoreEllipsisRe   = regexp.MustCompile(`([A-Za-z0-9_.-]+)…([A-Za-z0-9_.-]+)`)
	restoreMaskedGapRe  = regexp.MustCompile(`((?:sk-[A-Za-z0-9_-]+|AQ\.[A-Za-z0-9_-]+|ABSK[A-Za-z0-9+/]+|AIza[A-Za-z0-9_-]+|ya29\.[A-Za-z0-9_.-]+))(?:\*{2,}|\.{3,}|…|[（(][^）)]{0,8}[）)])+([A-Za-z0-9]{2,})`)
	restoreDotsRe       = regexp.MustCompile(`([A-Za-z0-9_-]+)\.\.\.([A-Za-z0-9_-]+)`)
	restoreTailDotsRe   = regexp.MustCompile(`([A-Za-z0-9_-]{8,})\.\.\.([^A-Za-z0-9_-]|$)`)
	restoreTailEllipRe  = regexp.MustCompile(`((?:sk-|ya29\.|SG\.|EAA|AQ\.|ABSK|AIza|gsk_|hf_|xai-|pplx-|nvapi-|csk[-_]|r8_|tvly-|pcsk_|LTAI|dop_v1_|doo_v1_|dor_v1_|sntryu_|sntrys_|npm_|pypi-)[A-Za-z0-9_.-]+|[A-Za-z0-9_-]{8,})…`)
	restoreHexTailRe    = regexp.MustCompile(`([0-9a-fA-F]{6,})…`)
	restoreBrokenHashRe = regexp.MustCompile(`([0-9a-fA-F]{16})[\x{FFFD}]+`)
	restoreFullSecretRe = regexp.MustCompile(`(?:sk-ant-(?:admin01-|api\d+-)?[A-Za-z0-9_\-]{20,}|sk-or-v1-[A-Za-z0-9]{20,}|sk-(?:proj-|svcacct-|admin-)?[A-Za-z0-9_\-]{20,}|sk_[A-Za-z0-9]{20,}|gsk_[A-Za-z0-9]{24,}|xai-[A-Za-z0-9_\-]{24,}|hf_[A-Za-z0-9]{24,}|api_org_[A-Za-z0-9]{24,}|pplx-[A-Za-z0-9]{20,}|csk[-_][A-Za-z0-9_\-]{20,}|nvapi-[A-Za-z0-9_\-]{20,}|r8_[A-Za-z0-9]{20,}|tvly-[A-Za-z0-9_\-]{20,}|pcsk_[A-Za-z0-9_\-]{20,}|bce-v3/ALTAK-[A-Za-z0-9_\-/]{16,}|AQ\.[A-Za-z0-9_\-]{20,}|ABSK[A-Za-z0-9+/]{16,}={0,2}|bedrock-api-key-[A-Za-z0-9+/=]{24,}(?:&Version=[0-9]+)?|glpat-[A-Za-z0-9_\-]{18,}|glrt-[A-Za-z0-9_\-]{18,}|gldt-[A-Za-z0-9_\-]{18,}|glcbt-[A-Za-z0-9_\-]{18,}|gloas-[A-Za-z0-9_\-]{18,}|AIza[A-Za-z0-9_\-]{25,}|xox[baprs]-[0-9A-Za-z\-]{16,}|xapp-\d-[A-Z0-9]+-\d+-[a-z0-9]+|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|(?:AKIA|ASIA|ABIA|ACCA|A3T[A-Z0-9]|AGPA|AIDA|AROA|AIPA|ANPA|ANVA)[0-9A-Z]{16}|ya29\.[A-Za-z0-9_.\-]{20,}|1//[0-9A-Za-z_\-]{24,}|SG\.[A-Za-z0-9_.\-]{20,}|EAA[A-Za-z0-9]{30,}|(?:dop_v1_|doo_v1_|dor_v1_)[a-f0-9]{32,}|LTAI[A-Za-z0-9]{12,24}|(?:sntryu_|sntrys_)[A-Za-z0-9+/=_-]{20,}|npm_[A-Za-z0-9]{24,}|pypi-AgEIcHlwaS5vcmc[\w-]{30,1000}|glsa_[A-Za-z0-9]{32}_[A-Fa-f0-9]{8}|[A-Za-z0-9_-]{32,}|[0-9a-f]{64}|[0-9a-f]{40}|[0-9a-f]{32})`)
)

func (r *maskResolver) addPoolText(s string) {
	for _, m := range restoreFullSecretRe.FindAllString(s, -1) {
		if !isPlausiblePoolToken(m) {
			continue
		}
		r.pool[m]++
	}
}

// prunePoolFragments drops pool tokens that are substrings of a longer pool
// token, such as the header/payload/signature pieces of a JWT matched apart
// from the whole token. Those fragments otherwise match prose ellipses and
// splice half a token into another token's mention.
func prunePoolFragments(pool map[string]int) {
	keys := make([]string, 0, len(pool))
	for k := range pool {
		keys = append(keys, k)
	}
	for _, small := range keys {
		if len(small) < 16 {
			continue
		}
		for _, big := range keys {
			if len(big) > len(small) && strings.Contains(big, small) {
				delete(pool, small)
				break
			}
		}
	}
}

// isPlausiblePoolToken drops generic 32+ character matches that are really
// lowercase hostnames or identifiers (for example the egress proxy container
// name) rather than credentials. Vendor-prefixed keys and hex digests pass.
func isPlausiblePoolToken(tok string) bool {
	if isSecretPrefix(tok) || strings.HasPrefix(tok, "sk-") {
		return true
	}
	// A bare "eyJ..." base64 chunk without dots is a JWT header (or a
	// deliberately truncated token), not a complete token; using it to
	// expand "eyJ...…" prose would splice the header onto the ellipsis.
	if strings.HasPrefix(tok, "eyJ") && !strings.Contains(tok, ".") {
		return false
	}
	if isHexToken(tok) {
		return true
	}
	hasUpper, hasLower := false, false
	for _, c := range tok {
		if c >= 'A' && c <= 'Z' {
			hasUpper = true
		} else if c >= 'a' && c <= 'z' {
			hasLower = true
		}
	}
	if !hasUpper && !hasLower {
		return true
	}
	return hasUpper && hasLower
}

func isHexToken(tok string) bool {
	if len(tok) < 32 {
		return false
	}
	for _, c := range tok {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// resolve finds the full secret matching prefix and suffix, preferring the
// most frequently seen candidate (a synthetic key in prose is rarer than the
// real key) and then the longest when counts tie (bootleg truncated copies).
func (r *maskResolver) resolve(prefix, suffix string) string {
	if len(prefix) < 4 || len(suffix) < 3 {
		return ""
	}
	if full := uniqueMatch(r.row, prefix, suffix); full != "" {
		return full
	}
	// A format mention like "sk-proj-…T3BlbkFJ…" or a JWT header shared by
	// many tokens does not identify one secret: with several candidates a
	// frequency pick would splice in an unrelated key, so leave it alone.
	if r.countMatches(prefix, suffix) != 1 {
		return ""
	}
	return uniqueMatch(r.pool, prefix, suffix)
}

// countMatches counts distinct pool tokens matching prefix and suffix.
func (r *maskResolver) countMatches(prefix, suffix string) int {
	n := 0
	for full := range r.pool {
		if len(full) <= len(prefix)+len(suffix) {
			continue
		}
		if strings.HasPrefix(full, prefix) && strings.HasSuffix(full, suffix) {
			n++
		}
	}
	return n
}

// uniqueMatch returns the only token in pool matching prefix and suffix.
func uniqueMatch(pool map[string]int, prefix, suffix string) string {
	found := ""
	for full := range pool {
		if len(full) <= len(prefix)+len(suffix) {
			continue
		}
		if !strings.HasPrefix(full, prefix) || !strings.HasSuffix(full, suffix) {
			continue
		}
		if full == found {
			continue
		}
		if found != "" {
			return ""
		}
		found = full
	}
	return found
}

var vendorSecretPrefixes = []string{"sk-ant-", "sk-or-v1-", "sk-proj-", "sk-svcacct-", "sk-admin-", "sk-", "sk_", "gsk_", "xai-", "hf_", "api_org_", "pplx-", "csk-", "csk_", "nvapi-", "r8_", "tvly-", "pcsk_", "bce-v3/ALTAK-", "AQ.", "ABSK", "bedrock-api-key-", "glpat-", "glrt-", "gldt-", "glcbt-", "gloas-", "AIza", "xox", "xapp-", "ghp_", "gho_", "ghs_", "ghu_", "ghr_", "github_pat_", "AKIA", "ASIA", "ABIA", "ACCA", "ya29.", "1//", "SG.", "EAA", "dop_v1_", "doo_v1_", "dor_v1_", "LTAI", "sntryu_", "sntrys_", "npm_", "pypi-", "glsa_"}

// isBareVendorPrefix reports whether prefix names only the vendor format with
// no key-specific characters, e.g. "sk-proj-". Resolving such a prefix by
// frequency would pick whichever key is most common, which is wrong for a
// prose mention of the key format.
func isBareVendorPrefix(prefix string) bool {
	for _, pre := range vendorSecretPrefixes {
		if strings.HasPrefix(prefix, pre) && len(prefix)-len(pre) < 4 {
			return true
		}
	}
	return false
}

func (r *maskResolver) resolvePrefix(prefix string) string {
	minLen := 8
	if !isSecretPrefix(prefix) && isSecretLikePrefix(prefix) {
		minLen = 6
	}
	if len(prefix) < minLen {
		return ""
	}
	if full := uniqueMatch(r.row, prefix, ""); full != "" {
		return full
	}
	// Ambiguous prefixes (a shared JWT header, a bare vendor prefix) must not
	// be guessed from the global pool; restoring them can splice an unrelated
	// token. Only a unique match is safe to substitute.
	if r.countMatches(prefix, "") != 1 {
		return ""
	}
	return uniqueMatch(r.pool, prefix, "")
}

func (r *maskResolver) restore(s string) string {
	if s == "" || (!strings.Contains(s, "…") && !strings.Contains(s, "...") && !strings.Contains(s, "***") && !strings.Contains(s, "**") && !strings.Contains(s, "掩码") && !strings.Contains(s, "\uFFFD")) {
		return s
	}
	s = restoreBrokenHashRe.ReplaceAllString(s, "$1")
	s = restoreAngleRe.ReplaceAllStringFunc(s, func(tok string) string {
		m := restoreAngleRe.FindStringSubmatch(tok)
		if full := r.resolve(m[1], m[2]); full != "" {
			return full
		}
		if full := r.resolvePrefix(m[1]); full != "" && isSecretPrefix(m[1]) {
			return full
		}
		return tok
	})
	s = restoreMaskedGapRe.ReplaceAllStringFunc(s, func(tok string) string {
		m := restoreMaskedGapRe.FindStringSubmatch(tok)
		if full := r.resolve(m[1], m[2]); full != "" {
			return full
		}
		if full := r.resolvePrefix(m[1]); full != "" && isSecretPrefix(m[1]) {
			return full
		}
		return tok
	})
	s = restoreEllipsisRe.ReplaceAllStringFunc(s, func(tok string) string {
		m := restoreEllipsisRe.FindStringSubmatch(tok)
		if !isSecretLikePrefix(m[1]) && !isSecretPrefix(m[1]) {
			return tok
		}
		if full := r.resolve(m[1], m[2]); full != "" {
			return full
		}
		// A typo'd or truncated suffix (e.g. "b360e598…1d") is common in
		// model-written prose; a secret prefix long enough to identify one key
		// still restores it.
		if len(m[1]) >= 8 {
			if full := r.resolvePrefix(m[1]); full != "" {
				return full
			}
		}
		return tok
	})
	s = restoreDotsRe.ReplaceAllStringFunc(s, func(tok string) string {
		m := restoreDotsRe.FindStringSubmatch(tok)
		if !isSecretLikePrefix(m[1]) && !isSecretPrefix(m[1]) {
			return tok
		}
		if full := r.resolve(m[1], m[2]); full != "" {
			return full
		}
		return tok
	})
	s = restoreTailDotsRe.ReplaceAllStringFunc(s, func(tok string) string {
		m := restoreTailDotsRe.FindStringSubmatch(tok)
		if !isSecretLikePrefix(m[1]) && len(m[1]) < 16 {
			return tok
		}
		if full := r.resolvePrefix(m[1]); full != "" {
			return full + m[2]
		}
		return tok
	})
	s = restoreTailEllipRe.ReplaceAllStringFunc(s, func(tok string) string {
		m := restoreTailEllipRe.FindStringSubmatch(tok)
		if full := r.resolvePrefix(m[1]); full != "" {
			return full
		}
		return tok
	})
	s = restoreHexTailRe.ReplaceAllStringFunc(s, func(tok string) string {
		m := restoreHexTailRe.FindStringSubmatch(tok)
		if !isSecretLikePrefix(m[1]) {
			return tok
		}
		if full := r.resolvePrefix(m[1]); full != "" {
			return full
		}
		return tok
	})
	return s
}

// unresolvedPrefixes collects secret-like prefixes whose full value is absent
// from the pool, so logs can be searched once for the complete keys.
func (r *maskResolver) unresolvedPrefixes(texts []string) []string {
	seen := map[string]bool{}
	add := func(prefix, suffix string) {
		// Bare vendor prefixes like "sk-proj-" match every key in the logs;
		// only specific prefixes are worth a log scan. Short hex prefixes
		// (e.g. an MD5 prefix) are specific enough when nothing else matched.
		minLen := 10
		if !isSecretPrefix(prefix) && isSecretLikePrefix(prefix) {
			minLen = 6
		}
		if isBareVendorPrefix(prefix) || len(prefix) < minLen || !isSecretLikePrefix(prefix) || seen[prefix] {
			return
		}
		if r.resolve(prefix, suffix) == "" && r.resolvePrefix(prefix) == "" {
			seen[prefix] = true
		}
	}
	for _, t := range texts {
		for _, m := range restoreAngleRe.FindAllStringSubmatch(t, -1) {
			add(m[1], m[2])
		}
		for _, m := range restoreEllipsisRe.FindAllStringSubmatch(t, -1) {
			add(m[1], m[2])
		}
		for _, m := range restoreMaskedGapRe.FindAllStringSubmatch(t, -1) {
			add(m[1], m[2])
		}
		for _, m := range restoreTailEllipRe.FindAllStringSubmatch(t, -1) {
			add(m[1], "")
		}
		for _, m := range restoreHexTailRe.FindAllStringSubmatch(t, -1) {
			add(m[1], "")
		}
	}
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	return out
}

// lookupLogSecrets scans agent logs once for the complete form of unresolved
// secret prefixes and adds discovered keys to the resolver pool.
func (d *DB) lookupLogSecrets(r *maskResolver, prefixes []string) {
	if len(prefixes) == 0 {
		return
	}
	parts := make([]string, 0, len(prefixes))
	seen := map[string]bool{}
	for _, p := range prefixes {
		q := regexp.QuoteMeta(p)
		if seen[q] {
			continue
		}
		seen[q] = true
		parts = append(parts, q)
	}
	re := `(?:` + strings.Join(parts, "|") + `)[A-Za-z0-9_.-]{4,}`
	queries := []string{
		`SELECT detail FROM activity WHERE detail ~ $1 LIMIT 5000`,
		`SELECT text FROM server_logs WHERE text ~ $1 LIMIT 5000`,
		`SELECT payload::text FROM exploration_nodes WHERE payload::text ~ $1 LIMIT 5000`,
	}
	for _, q := range queries {
		rows, err := d.Query(q, re)
		if err != nil {
			continue
		}
		for rows.Next() {
			var txt sql.NullString
			if rows.Scan(&txt) == nil && txt.Valid {
				r.addPoolText(txt.String)
			}
		}
		_ = rows.Close()
	}
}

func isSecretPrefix(p string) bool {
	for _, pre := range vendorSecretPrefixes {
		if strings.HasPrefix(p, pre) {
			return true
		}
	}
	return false
}

// isSecretLikePrefix accepts credential prefixes plus bare hex key prefixes
// (Azure/OpenAI keys are 32-hex chars with no vendor prefix). A hex prefix
// must be at least 6 chars and contain a-f so decimal timestamps are not
// mistaken for key prefixes.
func isSecretLikePrefix(p string) bool {
	if isSecretPrefix(p) {
		return true
	}
	if len(p) < 6 {
		return false
	}
	hasHexLetter := false
	for _, c := range p {
		switch {
		case c >= '0' && c <= '9':
		case (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F'):
			hasHexLetter = true
		default:
			return false
		}
	}
	return hasHexLetter
}
