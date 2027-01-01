package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// LootQueryFilter describes server-side filters, pagination and sorting for
// the Findings page. Zero/empty fields mean "no constraint" except where noted.
type LootQueryFilter struct {
	Scope       string // "vuln" (default non-credential), "credential", "all", "" (respect Verdict only)
	Verdict     string // comma-separated verdicts; "" means default verified; "all" or "*" means all
	Severity    string // comma-separated severities (critical,high,medium,low,info)
	Category    string // comma-separated categories
	Kind        string // comma-separated kinds (vuln_kind or vuln_class or category)
	VulnClass   string // comma-separated vuln_class values
	Disposition string // comma-separated dispositions ("open" matches '' or 'open')
	Target      string // substring match on target
	Q           string // substring match on title/plain/vuln_class/target/secret (decrypted fallback skipped for perf; matches text cols)
	ManualOnly  bool   // severity_source='manual'
	HasPoC      string // "true" | "false" | ""
	HasSecret   string // "true" | "false" | ""
	UpdatedFrom time.Time
	UpdatedTo   time.Time
	Sort        string // "default" | "recent" | "severity" | "target"
	Limit       int
	Offset      int
}

// LootSummary is a lightweight list-item projection of v2_loot that NEVER ships
// the potentially 100KB+ PoC / baseline / full evidence payloads.
type LootSummary struct {
	ID             int64     `json:"id"`
	RunID          string    `json:"run_id"`
	Kind           string    `json:"kind"`
	Target         string    `json:"target"`
	VulnClass      string    `json:"vuln_class,omitempty"`
	Title          string    `json:"title,omitempty"`
	Category       string    `json:"category,omitempty"`
	Severity       string    `json:"severity"`
	SeveritySource string    `json:"severity_source"`
	Plain          string    `json:"plain"`         // clamped to 600 runes in summary mode
	Fix            string    `json:"fix,omitempty"` // clamped to 300 runes
	Verdict        string    `json:"verdict"`
	Disposition    string    `json:"disposition,omitempty"`
	Note           string    `json:"note,omitempty"`
	Tags           []string  `json:"tags,omitempty"`
	Occurrences    int       `json:"occurrences"`
	UpdatedAt      time.Time `json:"updated_at"`
	HasPoC         bool      `json:"has_poc"`
	HasBaseline    bool      `json:"has_baseline"`
	HasEvidence    bool      `json:"has_evidence"`
	HasSecret      bool      `json:"has_secret"`
	Secret         string    `json:"secret,omitempty"` // plaintext for L0 convenience (short string), kept inline
}

func MigrateLootAdvancedQueryIndexes(ctx context.Context, s *Store) error {
	stmts := []string{
		`CREATE INDEX IF NOT EXISTS v2_loot_verdict_updated_idx ON v2_loot(verdict, updated_at DESC)`,
		`CREATE INDEX IF NOT EXISTS v2_loot_kind_idx ON v2_loot(kind)`,
		`CREATE INDEX IF NOT EXISTS v2_loot_disposition_idx ON v2_loot(disposition)`,
		`CREATE INDEX IF NOT EXISTS v2_loot_updated_id_idx ON v2_loot(updated_at DESC, id DESC)`,
	}
	for _, q := range stmts {
		if _, err := s.pool.Exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

func buildLootWhere(f LootQueryFilter) (string, []any, error) {
	conds := []string{"1=1"}
	args := []any{}
	add := func(cond string, v ...any) {
		conds = append(conds, cond)
		args = append(args, v...)
	}
	switch strings.TrimSpace(f.Scope) {
	case "vuln":
		add(`NOT (kind = 'credential' OR category = 'credential')`)
	case "credential":
		add(`(kind='credential' OR category='credential')`)
	}

	verdict := strings.TrimSpace(f.Verdict)
	if verdict == "" {
		verdict = "verified"
	}
	if verdict != "all" && verdict != "*" {
		vals := splitCleanCSV(verdict)
		if len(vals) == 0 {
			return "", nil, errors.New("empty verdict filter")
		}
		add(`verdict = ANY($`+itoaLen(args)+`::text[])`, vals)
	}

	if vals := splitCleanCSV(f.Severity); len(vals) > 0 {
		add(`COALESCE(NULLIF(severity,''),'medium') = ANY($`+itoaLen(args)+`::text[])`, vals)
	}
	if vals := splitCleanCSV(f.Category); len(vals) > 0 {
		add(`category = ANY($`+itoaLen(args)+`::text[])`, vals)
	}
	if vals := splitCleanCSV(f.Kind); len(vals) > 0 {
		add(`kind = ANY($`+itoaLen(args)+`::text[])`, vals)
	}
	if vals := splitCleanCSV(f.VulnClass); len(vals) > 0 {
		add(`vuln_class = ANY($`+itoaLen(args)+`::text[])`, vals)
	}
	if vals := splitCleanCSV(f.Disposition); len(vals) > 0 {
		hasOpen := false
		nonOpen := []string{}
		for _, v := range vals {
			if v == "open" || v == "" {
				hasOpen = true
			} else {
				nonOpen = append(nonOpen, v)
			}
		}
		if hasOpen && len(nonOpen) > 0 {
			args = append(args, nonOpen)
			conds = append(conds, fmt.Sprintf(`(disposition = ANY($%d::text[]) OR disposition = '')`, len(args)))
		} else if hasOpen {
			conds = append(conds, `(disposition = 'open' OR disposition = '')`)
		} else {
			args = append(args, nonOpen)
			conds = append(conds, fmt.Sprintf(`disposition = ANY($%d::text[])`, len(args)))
		}
	}
	if s := strings.TrimSpace(f.Target); s != "" {
		args = append(args, s)
		conds = append(conds, fmt.Sprintf(`target ILIKE '%%'||$%d||'%%' ESCAPE '\'`, len(args)))
	}
	if q := strings.TrimSpace(f.Q); q != "" {
		esc := escapeLike(q)
		args = append(args, esc)
		ph := "$" + strconv.Itoa(len(args))
		conds = append(conds, fmt.Sprintf(`(title ILIKE '%%'||%s||'%%' ESCAPE '\' OR plain ILIKE '%%'||%s||'%%' ESCAPE '\' OR vuln_class ILIKE '%%'||%s||'%%' ESCAPE '\' OR target ILIKE '%%'||%s||'%%' ESCAPE '\' OR category ILIKE '%%'||%s||'%%' ESCAPE '\')`, ph, ph, ph, ph, ph))
	}
	if f.ManualOnly {
		conds = append(conds, `severity_source = 'manual'`)
	}
	if f.HasPoC == "true" {
		conds = append(conds, `coalesce(length(poc_content),0) > 0`)
	} else if f.HasPoC == "false" {
		conds = append(conds, `coalesce(length(poc_content),0) = 0`)
	}
	if f.HasSecret == "true" {
		conds = append(conds, `coalesce(secret_enc,'') <> ''`)
	} else if f.HasSecret == "false" {
		conds = append(conds, `coalesce(secret_enc,'') = ''`)
	}
	if !f.UpdatedFrom.IsZero() {
		args = append(args, f.UpdatedFrom)
		conds = append(conds, fmt.Sprintf(`updated_at >= $%d`, len(args)))
	}
	if !f.UpdatedTo.IsZero() {
		args = append(args, f.UpdatedTo)
		conds = append(conds, fmt.Sprintf(`updated_at <= $%d`, len(args)))
	}
	return strings.Join(conds, " AND "), args, nil
}

func splitCleanCSV(csv string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, part := range strings.Split(csv, ",") {
		p := strings.TrimSpace(part)
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

func itoaLen(args []any) string { return strconv.Itoa(len(args) + 1) }

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func clampRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

func lootOrderBy(sortMode string) string {
	switch sortMode {
	case "recent":
		return "updated_at DESC, id DESC"
	case "target":
		return "target ASC, updated_at DESC, id DESC"
	case "severity":
		return `CASE COALESCE(NULLIF(severity,''),'medium') WHEN 'critical' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 WHEN 'low' THEN 3 ELSE 4 END, updated_at DESC, id DESC`
	default: // default: verified first, then severity, then updated_at
		return `(verdict='verified') DESC, CASE COALESCE(NULLIF(severity,''),'medium') WHEN 'critical' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 WHEN 'low' THEN 3 ELSE 4 END, updated_at DESC, id DESC`
	}
}

// QueryLootSummaries runs a server-paginated lightweight list query and returns
// the filtered total count plus facet counts (scoped to current non-facet filters).
func (s *Store) QueryLootSummaries(ctx context.Context, f LootQueryFilter) ([]*LootSummary, int, error) {
	if f.Limit <= 0 {
		f.Limit = 50
	}
	if f.Limit > 200 {
		f.Limit = 200
	}
	if f.Offset < 0 {
		f.Offset = 0
	}
	where, args, err := buildLootWhere(f)
	if err != nil {
		return nil, 0, err
	}
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM v2_loot WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limitPos := len(args) + 1
	offsetPos := len(args) + 2
	queryArgs := append(append([]any{}, args...), f.Limit, f.Offset)
	rows, err := s.pool.Query(ctx, `SELECT
		id, run_id, kind, target, coalesce(vuln_class,''), coalesce(title,''), coalesce(category,''),
		COALESCE(NULLIF(severity,''),'medium'), coalesce(severity_source,'auto'), coalesce(plain,''), coalesce(fix,''),
		verdict, coalesce(disposition,''), coalesce(note,''), coalesce(tags,'[]'::jsonb), coalesce(occurrences,1), updated_at,
		coalesce(length(poc_content),0) > 0, coalesce(length(baseline_content),0) > 0, coalesce(length(evidence),0) > 0,
		coalesce(secret_enc,'') <> ''
		FROM v2_loot WHERE `+where+`
		ORDER BY `+lootOrderBy(f.Sort)+`
		LIMIT $`+strconv.Itoa(limitPos)+` OFFSET $`+strconv.Itoa(offsetPos), queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []*LootSummary{}
	for rows.Next() {
		var l LootSummary
		var tags []byte
		if err := rows.Scan(&l.ID, &l.RunID, &l.Kind, &l.Target, &l.VulnClass, &l.Title, &l.Category,
			&l.Severity, &l.SeveritySource, &l.Plain, &l.Fix, &l.Verdict, &l.Disposition, &l.Note,
			&tags, &l.Occurrences, &l.UpdatedAt, &l.HasPoC, &l.HasBaseline, &l.HasEvidence, &l.HasSecret); err != nil {
			return nil, 0, err
		}
		_ = json.Unmarshal(tags, &l.Tags)
		l.Plain = clampRunes(l.Plain, 600)
		l.Fix = clampRunes(l.Fix, 300)
		out = append(out, &l)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	// Fill Secret only for non-empty secret_enc on the page in one batched lookup
	// using GetLoot is avoided (would re-fetch full PoC); fetch secret_enc directly.
	if len(out) > 0 {
		ids := make([]int64, len(out))
		pos := map[int64]*LootSummary{}
		for i, l := range out {
			ids[i] = l.ID
			pos[l.ID] = l
		}
		srows, serr := s.pool.Query(ctx, `SELECT id, coalesce(secret_enc,'') FROM v2_loot WHERE id = ANY($1::bigint[])`, ids)
		if serr == nil {
			for srows.Next() {
				var id int64
				var enc string
				if srows.Scan(&id, &enc) == nil && enc != "" && lootDecryptFn != nil {
					if l := pos[id]; l != nil {
						l.Secret = lootDecryptFn(enc)
					}
				}
			}
			srows.Close()
		}
	}
	return out, total, nil
}

// LootFacetCounts holds counts across severities, categories and verdicts for
// the active scope (ignoring each facet's own selected values would be nice, but
// scoped-to-scope facet counts are fast and predictable).
type LootFacetCounts struct {
	Severity  map[string]int64 `json:"severity"`
	Category  map[string]int64 `json:"category"`
	Verdict   map[string]int64 `json:"verdict"`
	Total     int64            `json:"total"`
	CredTotal int64            `json:"credential_total"`
	VulnTotal int64            `json:"vuln_total"`
}

func (s *Store) LootFacetCounts(ctx context.Context, f LootQueryFilter) (*LootFacetCounts, error) {
	// Severity facet ignores f.Severity so cards remain clickable toggle counts.
	fSev := f
	fSev.Severity = ""
	where, args, err := buildLootWhere(fSev)
	if err != nil {
		return nil, err
	}
	res := &LootFacetCounts{
		Severity: map[string]int64{"critical": 0, "high": 0, "medium": 0, "low": 0, "info": 0},
		Category: map[string]int64{},
		Verdict:  map[string]int64{},
	}
	rows, err := s.pool.Query(ctx, `SELECT COALESCE(NULLIF(severity,''),'medium'), category, verdict, count(*) FROM v2_loot WHERE `+where+` GROUP BY 1,2,3`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var sev, cat, verd string
		var n int64
		if err := rows.Scan(&sev, &cat, &verd, &n); err != nil {
			return nil, err
		}
		res.Severity[sev] += n
		res.Category[cat] += n
		res.Verdict[verd] += n
		res.Total += n
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Scope totals (vuln vs credential across verdict=all for header scope pills).
	cw := `1=1`
	if s1 := strings.TrimSpace(f.Verdict); s1 != "" && s1 != "all" && s1 != "*" {
		vals := splitCleanCSV(s1)
		cw += fmt.Sprintf(` AND verdict = ANY($1::text[])`)
		vr, e := s.pool.Query(ctx, `SELECT (kind='credential' OR (category='credential' AND vuln_class='credential')) AS is_cred, count(*) FROM v2_loot WHERE `+cw+` GROUP BY 1`, vals)
		if e == nil {
			for vr.Next() {
				var ic bool
				var n int64
				if vr.Scan(&ic, &n) == nil {
					if ic {
						res.CredTotal = n
					} else {
						res.VulnTotal = n
					}
				}
			}
			vr.Close()
		}
	} else {
		vr, e := s.pool.Query(ctx, `SELECT (kind='credential' OR (category='credential' AND vuln_class='credential')) AS is_cred, count(*) FROM v2_loot WHERE `+cw+` GROUP BY 1`)
		if e == nil {
			for vr.Next() {
				var ic bool
				var n int64
				if vr.Scan(&ic, &n) == nil {
					if ic {
						res.CredTotal = n
					} else {
						res.VulnTotal = n
					}
				}
			}
			vr.Close()
		}
	}
	return res, nil
}

// QueryLootFilteredFull returns full rows (used by server-side Markdown export).
func (s *Store) QueryLootFilteredFull(ctx context.Context, f LootQueryFilter, maxRows int) ([]*Loot, error) {
	if maxRows <= 0 || maxRows > 10000 {
		maxRows = 5000
	}
	where, args, err := buildLootWhere(f)
	if err != nil {
		return nil, err
	}
	args = append(args, maxRows)
	rows, err := s.pool.Query(ctx, `SELECT `+lootCols+` FROM v2_loot WHERE `+where+` ORDER BY `+lootOrderBy(f.Sort)+` LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Loot{}
	for rows.Next() {
		l, err := scanLoot(rows)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// BatchUpdateLootDisposition applies disposition/note/tags to multiple rows and
// returns the number of matched rows.
func (s *Store) BatchUpdateLootDisposition(ctx context.Context, ids []int64, disposition, note string, tags []string) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	if !validDispositions[disposition] {
		return 0, errors.New("invalid disposition")
	}
	tag, err := s.pool.Exec(ctx, `UPDATE v2_loot SET
		disposition = CASE WHEN $2 <> '' THEN $2 ELSE disposition END,
		note = CASE WHEN $3 <> '' THEN $3 ELSE note END,
		tags = CASE WHEN $4::jsonb <> '[]'::jsonb THEN $4::jsonb ELSE tags END
		WHERE id = ANY($1::bigint[])`, ids, disposition, note, string(mustJSONTags(tags)))
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func mustJSONTags(tags []string) []byte {
	if tags == nil {
		return []byte("[]")
	}
	b, _ := json.Marshal(tags)
	return b
}
