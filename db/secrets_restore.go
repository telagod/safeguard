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
const restoreMaskedSecretsFlag = "secret_plaintext_restore_v3"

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
		changed := false
		for i := range r.cols {
			c := &r.cols[i]
			next := res.restore(c.val)
			if next != c.val {
				c.val = next
				changed = true
			}
		}
		if !changed {
			continue
		}
		if err := d.updateRestoreRow(r); err != nil {
			return updated, err
		}
		updated++
	}
	if updated > 0 {
		log.Printf("[secrets] restored plaintext credentials in %d row(s)", updated)
	}
	return updated, nil
}

type restoreCol struct {
	name string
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

func (d *DB) updateRestoreRow(r restoreRow) error {
	if len(r.cols) == 0 {
		return nil
	}
	// poolOnly rows are never written back.
	sets := make([]string, 0, len(r.cols))
	args := make([]any, 0, len(r.cols)+1)
	args = append(args, r.id)
	for _, c := range r.cols {
		args = append(args, c.val)
		expr := fmt.Sprintf("$%d", len(args))
		if c.json {
			expr += "::jsonb"
		}
		sets = append(sets, fmt.Sprintf("%s=%s", c.name, expr))
	}
	if len(sets) == 0 {
		return nil
	}
	_, err := d.Exec(`UPDATE `+r.table+` SET `+strings.Join(sets, ", ")+` WHERE id=$1`, args...)
	return err
}

type maskResolver struct {
	pool map[string]int
}

func newMaskResolver() *maskResolver {
	return &maskResolver{pool: map[string]int{}}
}

var (
	restoreAngleRe      = regexp.MustCompile(`<([A-Za-z0-9_.-]+)…([A-Za-z0-9_.-]+)>`)
	restoreEllipsisRe   = regexp.MustCompile(`([A-Za-z0-9_.-]+)…([A-Za-z0-9_.-]+)`)
	restoreMaskedGapRe  = regexp.MustCompile(`(sk-[A-Za-z0-9_-]+)(?:\*{2,}|\.{3,}|…|[（(][^）)]{0,8}[）)])+([A-Za-z0-9]{2,})`)
	restoreDotsRe       = regexp.MustCompile(`([A-Za-z0-9_-]+)\.\.\.([A-Za-z0-9_-]+)`)
	restoreTailDotsRe   = regexp.MustCompile(`([A-Za-z0-9_-]{8,})\.\.\.`)
	restoreTailEllipRe  = regexp.MustCompile(`((?:sk-|ya29\.|SG\.|EAA)[A-Za-z0-9_.-]+|[A-Za-z0-9_-]{8,})…`)
	restoreHexTailRe    = regexp.MustCompile(`([0-9a-fA-F]{6,})…`)
	restoreBrokenHashRe = regexp.MustCompile(`([0-9a-fA-F]{16})[\x{FFFD}]+`)
	restoreFullSecretRe = regexp.MustCompile(`(?:sk-ant-[A-Za-z0-9_\-]{20,}|sk-(?:proj-|svcacct-)?[A-Za-z0-9_\-]{20,}|sk_[A-Za-z0-9]{20,}|gsk_[A-Za-z0-9]{24,}|glpat-[A-Za-z0-9_\-]{18,}|AIza[A-Za-z0-9_\-]{25,}|xox[baprs]-[0-9A-Za-z\-]{16,}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|AKIA[0-9A-Z]{16}|ya29\.[A-Za-z0-9_.\-]{20,}|SG\.[A-Za-z0-9_.\-]{20,}|EAA[A-Za-z0-9]{30,}|[A-Za-z0-9_-]{32,}|[0-9a-f]{64}|[0-9a-f]{40}|[0-9a-f]{32})`)
)

func (r *maskResolver) addPoolText(s string) {
	for _, m := range restoreFullSecretRe.FindAllString(s, -1) {
		r.pool[m]++
	}
}

// better reports whether candidate (n, length) beats the current best.
func better(n, l, bestN, bestL int) bool {
	return n > bestN || (n == bestN && l > bestL)
}

// resolve finds the full secret matching prefix and suffix, preferring the
// most frequently seen candidate (a synthetic key in prose is rarer than the
// real key) and then the longest when counts tie (bootleg truncated copies).
func (r *maskResolver) resolve(prefix, suffix string) string {
	if len(prefix) < 4 || len(suffix) < 3 {
		return ""
	}
	best, bestN, bestL, tie := "", 0, 0, false
	for full, n := range r.pool {
		if len(full) <= len(prefix)+len(suffix) {
			continue
		}
		if !strings.HasPrefix(full, prefix) || !strings.HasSuffix(full, suffix) {
			continue
		}
		if full == best {
			continue
		}
		switch {
		case n == bestN && len(full) == bestL:
			tie = true
		case better(n, len(full), bestN, bestL):
			best, bestN, bestL, tie = full, n, len(full), false
		}
	}
	if best != "" && !tie {
		return best
	}
	return ""
}

func (r *maskResolver) resolvePrefix(prefix string) string {
	minLen := 8
	if !isSecretPrefix(prefix) && isSecretLikePrefix(prefix) {
		minLen = 6
	}
	if len(prefix) < minLen {
		return ""
	}
	best, bestN, bestL, tie := "", 0, 0, false
	for full, n := range r.pool {
		if !strings.HasPrefix(full, prefix) {
			continue
		}
		if full == best {
			continue
		}
		switch {
		case n == bestN && len(full) == bestL:
			tie = true
		case better(n, len(full), bestN, bestL):
			best, bestN, bestL, tie = full, n, len(full), false
		}
	}
	if best != "" && !tie {
		return best
	}
	return ""
}

func (r *maskResolver) restore(s string) string {
	if s == "" || (!strings.Contains(s, "…") && !strings.Contains(s, "...") && !strings.Contains(s, "***") && !strings.Contains(s, "\uFFFD")) {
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
			return full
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
		if len(prefix) < minLen || !isSecretLikePrefix(prefix) || seen[prefix] {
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
	for _, pre := range []string{"sk-", "sk_", "gsk_", "glpat-", "AIza", "xox", "ghp_", "gho_", "github_pat_", "AKIA"} {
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
