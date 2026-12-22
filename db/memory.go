package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// TaskMemory is one reusable, scope-aware note stored across tasks. CompanyID
// nil means a generic memory visible to every task; a non-nil CompanyID limits
// it to tasks approved for that company.
type TaskMemory struct {
	ID                   int64     `json:"id"`
	CompanyID            *int64    `json:"company_id,omitempty"`
	Category             string    `json:"category"`
	Title                string    `json:"title"`
	Content              string    `json:"content"`
	SourceTaskID         *int64    `json:"source_task_id,omitempty"`
	SourceFindingID      *int64    `json:"source_finding_id,omitempty"`
	SourceConversationID *int64    `json:"source_conversation_id,omitempty"`
	EvidenceRefs         []string  `json:"evidence_refs"`
	Confidence           string    `json:"confidence"`
	Status               string    `json:"status"`
	CreatedBy            string    `json:"created_by,omitempty"`
	CreatedAt            time.Time `json:"created_at"`
	UpdatedAt            time.Time `json:"updated_at"`
}

// TaskMemoryInput is the write shape for UpsertTaskMemory.
type TaskMemoryInput struct {
	CompanyID            *int64
	Category             string
	Title                string
	Content              string
	SourceTaskID         *int64
	SourceFindingID      *int64
	SourceConversationID *int64
	EvidenceRefs         []string
	Confidence           string
	CreatedBy            string
}

var validTaskMemoryCategories = map[string]bool{
	"technique": true, "target": true, "payload": true, "lesson": true, "tool": true, "other": true,
}

func normalizeTaskMemoryCategory(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if validTaskMemoryCategories[v] {
		return v
	}
	return "technique"
}

func normalizeTaskMemoryConfidence(v string) string {
	if strings.ToLower(strings.TrimSpace(v)) == "inferred" {
		return "inferred"
	}
	return "observed"
}

const taskMemoryCols = `id, company_id, category, title, content, source_task_id, source_finding_id, source_conversation_id, evidence_refs, confidence, status, created_by, created_at, updated_at`

func scanTaskMemory(sc interface{ Scan(...any) error }) (*TaskMemory, error) {
	var m TaskMemory
	var refsRaw string
	if err := sc.Scan(
		&m.ID, &m.CompanyID, &m.Category, &m.Title, &m.Content,
		&m.SourceTaskID, &m.SourceFindingID, &m.SourceConversationID, &refsRaw, &m.Confidence,
		&m.Status, &m.CreatedBy, &m.CreatedAt, &m.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if refsRaw != "" {
		_ = json.Unmarshal([]byte(refsRaw), &m.EvidenceRefs)
	}
	if m.EvidenceRefs == nil {
		m.EvidenceRefs = []string{}
	}
	return &m, nil
}

// UpsertTaskMemory inserts or updates one memory keyed by (company_id, title).
// The title is scoped to the company (or global when CompanyID is nil).
func (d *DB) UpsertTaskMemory(in TaskMemoryInput) (*TaskMemory, error) {
	if d == nil || d.DB == nil {
		return nil, errors.New("database unavailable")
	}
	title := strings.TrimSpace(in.Title)
	content := strings.TrimSpace(in.Content)
	if title == "" {
		return nil, errors.New("title is required")
	}
	if content == "" {
		return nil, errors.New("content is required")
	}
	if len(title) > 1000 {
		return nil, errors.New("title is too long (max 1000 bytes)")
	}
	if len(content) > 16000 {
		return nil, errors.New("content is too long (max 16000 bytes)")
	}
	category := normalizeTaskMemoryCategory(in.Category)
	confidence := normalizeTaskMemoryConfidence(in.Confidence)
	refs := cleanEvidenceRefs(in.EvidenceRefs)
	if len(refs) > 50 {
		refs = refs[:50]
	}
	refsJSON, _ := json.Marshal(refs)
	createdBy := strings.TrimSpace(in.CreatedBy)
	if createdBy == "" {
		createdBy = "agent"
	}
	row := d.QueryRow(`
INSERT INTO task_memories
  (company_id, category, title, content, source_task_id, source_finding_id, source_conversation_id,
   evidence_refs, confidence, status, created_by)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8::jsonb,$9,'active',$10)
ON CONFLICT (company_id, title) DO UPDATE SET
  category = EXCLUDED.category,
  content = EXCLUDED.content,
  source_task_id = COALESCE(EXCLUDED.source_task_id, task_memories.source_task_id),
  source_finding_id = COALESCE(EXCLUDED.source_finding_id, task_memories.source_finding_id),
  source_conversation_id = COALESCE(EXCLUDED.source_conversation_id, task_memories.source_conversation_id),
  evidence_refs = EXCLUDED.evidence_refs,
  confidence = EXCLUDED.confidence,
  status = 'active',
  created_by = EXCLUDED.created_by,
  updated_at = now()
RETURNING `+taskMemoryCols,
		in.CompanyID, category, title, content, in.SourceTaskID, in.SourceFindingID, in.SourceConversationID,
		string(refsJSON), confidence, createdBy)
	return scanTaskMemory(row)
}

// SearchTaskMemories returns active memories visible to the given companies
// (plus generic memories with company_id IS NULL). An empty query returns the
// most recently updated memories.
func (d *DB) SearchTaskMemories(companyIDs []int64, query string, limit int) ([]*TaskMemory, error) {
	if d == nil || d.DB == nil {
		return nil, errors.New("database unavailable")
	}
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	if companyIDs == nil {
		companyIDs = []int64{}
	}
	q := strings.TrimSpace(query)
	if q == "" {
		rows, err := d.Query(`SELECT `+taskMemoryCols+`
FROM task_memories
WHERE status='active' AND (company_id IS NULL OR company_id = ANY($1::bigint[]))
ORDER BY updated_at DESC, id DESC LIMIT $2`, companyIDs, limit)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		return scanTaskMemories(rows)
	}
	rows, err := d.Query(`SELECT `+taskMemoryCols+`
FROM task_memories
WHERE status='active'
  AND (company_id IS NULL OR company_id = ANY($1::bigint[]))
  AND (search @@ plainto_tsquery('simple', $2)
       OR title ILIKE '%' || $2 || '%'
       OR content ILIKE '%' || $2 || '%')
ORDER BY ts_rank(search, plainto_tsquery('simple', $2)) DESC, updated_at DESC, id DESC
LIMIT $3`, companyIDs, q, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanTaskMemories(rows)
}

func scanTaskMemories(rows *sql.Rows) ([]*TaskMemory, error) {
	out := make([]*TaskMemory, 0)
	for rows.Next() {
		m, err := scanTaskMemory(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ListTaskMemories returns the most recent active memories for the given scope.
func (d *DB) ListTaskMemories(companyIDs []int64, limit int) ([]*TaskMemory, error) {
	return d.SearchTaskMemories(companyIDs, "", limit)
}

// RetireTaskMemory marks one memory retired so it stops appearing in searches.
func (d *DB) RetireTaskMemory(id int64) error {
	if d == nil || d.DB == nil {
		return errors.New("database unavailable")
	}
	if id <= 0 {
		return fmt.Errorf("invalid memory id")
	}
	_, err := d.Exec(`UPDATE task_memories SET status='retired', updated_at=now() WHERE id=$1`, id)
	return err
}
