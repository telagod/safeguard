package server

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type navigationHit struct {
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	Label     string `json:"label"`
	AssetType string `json:"asset_type,omitempty"`
}

// A single read of the named records, with an independent limit for each
// section. Never search task instructions, evidence, reports, URL paths or
// query strings. strpos treats every character, including % and _, literally.
// The company rules mirror TaskCompanyIDs, FindingFilter and the asset list.
// An unlinked finding can inherit its task's company only if no asset is live.
const navigationSQL = `
SELECT kind, id::text, label, asset_type FROM (
 (SELECT 'task' AS kind, t.id, left(t.name, 160) AS label, '' AS asset_type
  FROM tasks t
  WHERE t.deleted_at IS NULL AND t.archived_at IS NULL
    AND (t.id=$2 OR ($1<>'' AND strpos(lower(left(t.name, 160)), $1)>0))
    AND ($3::bigint=0 OR EXISTS (
      SELECT 1 FROM task_scope ts WHERE ts.task_id=t.id AND ts.kind='company'
        AND ts.company_id=$3 AND ts.approved_by_operator
    ))
  ORDER BY (t.id=$2) DESC, t.id DESC LIMIT 4)
 UNION ALL
 (SELECT 'finding', f.id, left(COALESCE(NULLIF(f.name,''), f.vulnclass), 160), ''
  FROM findings f
  WHERE f.deleted_at IS NULL AND (f.id=$2 OR ($1<>'' AND (
      strpos(lower(left(f.name, 160)), $1)>0 OR strpos(lower(left(f.vulnclass, 160)), $1)>0
    )))
    AND ($3=0 OR EXISTS (
      SELECT 1 FROM jsonb_array_elements_text(f.asset_ids) ref(id)
        JOIN assets a ON a.id=ref.id::bigint WHERE a.company_id=$3
    ) OR (NOT EXISTS (
      SELECT 1 FROM jsonb_array_elements_text(f.asset_ids) ref(id)
        JOIN assets a ON a.id=ref.id::bigint
    ) AND EXISTS (
      SELECT 1 FROM task_scope ts WHERE ts.task_id=f.task_id AND ts.kind='company' AND ts.company_id=$3
    )))
  ORDER BY (f.id=$2) DESC, f.id DESC LIMIT 4)
 UNION ALL
 (SELECT 'asset', a.id, left(display.label, 160), a.type
  FROM assets a
  CROSS JOIN LATERAL (SELECT concat_ws(' ',
      NULLIF(left(a.method, 12), ''),
      COALESCE(NULLIF(left(a.app_name, 100), ''),
        CASE WHEN octet_length(a.url)<=4096 THEN
          substring(a.url from '(?i)^https?://([a-z0-9._-]+(?::[0-9]+)?)(?:[/?#]|$)') END,
        NULLIF(left(a.domain, 160), ''), NULLIF(left(a.ip, 64), ''), NULLIF(left(a.bundle_id, 160), '')),
      NULLIF(left(a.service_name, 40), ''), a.port::text
    ) AS label) display
  WHERE ($3=0 OR a.company_id=$3)
    AND (a.id=$2 OR ($1<>'' AND (
      strpos(lower(display.label), $1)>0 OR strpos(lower(left(a.bundle_id, 160)), $1)>0
      OR strpos(lower(left(a.ip, 64)), $1)>0 OR strpos(lower(left(a.domain, 160)), $1)>0
    )))
  ORDER BY (a.id=$2) DESC, a.id DESC LIMIT 4)
 UNION ALL
 (SELECT 'conversation', c.id, left(COALESCE(NULLIF(c.title,''), 'Conversation #'||c.id), 160), ''
  FROM conversations c
  WHERE c.deleted_at IS NULL
    AND (c.id=$2 OR ($1<>'' AND (
      strpos(lower(left(c.title, 160)), $1)>0
      OR strpos(lower(left(c.last_message_preview, 240)), $1)>0
      OR EXISTS (
        SELECT 1 FROM conversation_search s
        WHERE s.conversation_id=c.id
          AND (s.search @@ plainto_tsquery('simple', $1)
               OR strpos(lower(COALESCE(s.summary,'')), $1)>0
               OR strpos(lower(COALESCE(s.detail_text,'')), $1)>0)
      )
    )))
  ORDER BY (c.id=$2) DESC, c.last_activity_at DESC NULLS LAST, c.id DESC LIMIT 4)
) hits ORDER BY (hits.id=$2) DESC, hits.id DESC, kind`

func (s *Server) navigationSearch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	// URL.Query silently drops malformed values, which could broaden the scope.
	values, err := url.ParseQuery(r.URL.RawQuery)
	query := strings.TrimSpace(values.Get("q"))
	n := utf8.RuneCountInString(query)
	if err != nil || len(values["q"]) != 1 || n < 2 || n > 80 || !utf8.ValidString(query) || strings.IndexFunc(query, unicode.IsControl) >= 0 {
		writeErr(w, http.StatusBadRequest, "Invalid search query")
		return
	}
	var company int64
	if values.Has("company") {
		company, err = strconv.ParseInt(values.Get("company"), 10, 64)
		if err != nil || company <= 0 || len(values["company"]) != 1 {
			writeErr(w, http.StatusBadRequest, "Invalid company")
			return
		}
	}
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(query, "#"), 10, 64)
	if err != nil || id <= 0 {
		id = 0
	} else if strings.HasPrefix(query, "#") {
		query = "" // #123 is an exact ID lookup, including single-digit IDs.
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	rows, err := pg.QueryContext(ctx, navigationSQL, strings.ToLower(query), id, company)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "Search unavailable")
		return
	}
	defer rows.Close()
	items := make([]navigationHit, 0, 12)
	for rows.Next() {
		var hit navigationHit
		if err := rows.Scan(&hit.Kind, &hit.ID, &hit.Label, &hit.AssetType); err != nil {
			writeErr(w, http.StatusServiceUnavailable, "Search unavailable")
			return
		}
		items = append(items, hit)
	}
	if rows.Err() != nil {
		writeErr(w, http.StatusServiceUnavailable, "Search unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
