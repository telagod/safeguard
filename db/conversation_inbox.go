package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ConversationFilter drives the server-side conversation inbox query.
type ConversationFilter struct {
	Query      string  `json:"q"`
	AgentKey   string  `json:"agent"`
	View       string  `json:"view"` // active | archived | trash | pinned | unread | needs_attention | running | all
	Outcome    string  `json:"outcome"`
	Tag        string  `json:"tag"`
	Linked     string  `json:"linked"` // finding | task | any
	Sort       string  `json:"sort"`   // recent | created | updated | cost
	Cursor     string  `json:"cursor"`
	Limit      int     `json:"limit"`
	RunningIDs []int64 `json:"-"`
}

// ConversationCounts is the rail's facet summary. Running is filled from the
// server's in-memory busy map (the database does not know about live runs).
type ConversationCounts struct {
	All            int            `json:"all"`
	Active         int            `json:"active"`
	Archived       int            `json:"archived"`
	Trash          int            `json:"trash"`
	Running        int            `json:"running"`
	Unread         int            `json:"unread"`
	NeedsAttention int            `json:"needs_attention"`
	ByAgent        map[string]int `json:"by_agent"`
	Outcomes       map[string]int `json:"outcomes"`
}

type ConversationPage struct {
	Items      []*Conversation    `json:"items"`
	NextCursor string             `json:"next_cursor,omitempty"`
	Total      int                `json:"total"`
	Counts     ConversationCounts `json:"counts"`
}

func conversationSortExpr(sort string) string {
	switch sort {
	case "created":
		return "EXTRACT(EPOCH FROM c.created_at) * 1000000"
	case "updated":
		return "EXTRACT(EPOCH FROM c.updated_at) * 1000000"
	case "cost":
		return "c.cost_micros::double precision"
	default:
		return "EXTRACT(EPOCH FROM COALESCE(c.last_activity_at, c.updated_at)) * 1000000"
	}
}

func conversationViewWhere(view string, runningIDs []int64, args *[]any) string {
	switch view {
	case "archived":
		return "c.deleted_at IS NULL AND c.archived_at IS NOT NULL"
	case "trash":
		return "c.deleted_at IS NOT NULL"
	case "pinned":
		return "c.deleted_at IS NULL AND c.archived_at IS NULL AND c.pinned_at IS NOT NULL"
	case "unread":
		return "c.deleted_at IS NULL AND c.archived_at IS NULL AND c.last_read_activity_id < c.last_activity_id"
	case "needs_attention":
		return "c.deleted_at IS NULL AND c.archived_at IS NULL AND (c.last_activity_kind = 'user' OR c.last_activity_error OR c.last_run_status IN ('failed','stopped','interrupted'))"
	case "running":
		if len(runningIDs) == 0 {
			return "FALSE"
		}
		*args = append(*args, runningIDs)
		return fmt.Sprintf("c.deleted_at IS NULL AND c.archived_at IS NULL AND c.id = ANY($%d::bigint[])", len(*args))
	case "all":
		return "c.deleted_at IS NULL"
	default: // active
		return "c.deleted_at IS NULL AND c.archived_at IS NULL"
	}
}

func conversationFilterWhere(f ConversationFilter, args *[]any) string {
	conds := []string{conversationViewWhere(f.View, f.RunningIDs, args)}
	if q := strings.TrimSpace(f.Query); q != "" {
		*args = append(*args, "%"+escapeLike(q)+"%")
		ph := fmt.Sprintf("$%d", len(*args))
		conds = append(conds, fmt.Sprintf(`(c.title ILIKE %s ESCAPE '\' OR c.last_message_preview ILIKE %s ESCAPE '\' OR c.agent_key ILIKE %s ESCAPE '\' OR c.id::text = $%d)`, ph, ph, ph, len(*args)+1))
		*args = append(*args, strings.TrimPrefix(q, "#"))
	}
	if f.AgentKey != "" {
		*args = append(*args, f.AgentKey)
		conds = append(conds, fmt.Sprintf("c.agent_key = $%d", len(*args)))
	}
	if f.Outcome != "" {
		*args = append(*args, f.Outcome)
		conds = append(conds, fmt.Sprintf("c.outcome = $%d", len(*args)))
	}
	if f.Tag != "" {
		*args = append(*args, f.Tag)
		conds = append(conds, fmt.Sprintf("$%d = ANY(c.outcome_tags)", len(*args)))
	}
	switch f.Linked {
	case "finding":
		conds = append(conds, "c.finding_id IS NOT NULL")
	case "task":
		conds = append(conds, "c.task_id IS NOT NULL")
	case "any":
		conds = append(conds, "(c.finding_id IS NOT NULL OR c.task_id IS NOT NULL)")
	}
	return strings.Join(conds, " AND ")
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func parseConversationCursor(raw string) (pinned bool, value float64, id int64, ok bool) {
	if raw == "" {
		return false, 0, 0, false
	}
	parts := strings.Split(raw, ":")
	if len(parts) != 3 {
		return false, 0, 0, false
	}
	v, err := strconv.ParseFloat(parts[1], 64)
	if err != nil {
		return false, 0, 0, false
	}
	i, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return false, 0, 0, false
	}
	return parts[0] == "1", v, i, true
}

func formatConversationCursor(pinned bool, value float64, id int64) string {
	p := "0"
	if pinned {
		p = "1"
	}
	return p + ":" + strconv.FormatFloat(value, 'f', 0, 64) + ":" + strconv.FormatInt(id, 10)
}

// ListConversationsPage returns one keyset-paginated page of conversations plus
// the rail facet counts. Pinned threads stay in a block above the rest.
func (d *DB) ListConversationsPage(f ConversationFilter) (*ConversationPage, error) {
	if f.Limit <= 0 {
		f.Limit = 50
	}
	if f.Limit > 200 {
		f.Limit = 200
	}
	sortExpr := conversationSortExpr(f.Sort)
	args := []any{}
	where := conversationFilterWhere(f, &args)

	totalArgs := append([]any{}, args...)
	var total int
	if err := d.QueryRow(`SELECT count(*) FROM conversations c WHERE `+where, totalArgs...).Scan(&total); err != nil {
		return nil, err
	}

	pageArgs := append([]any{}, args...)
	pageWhere := where
	if pinned, value, id, ok := parseConversationCursor(f.Cursor); ok {
		pageArgs = append(pageArgs, value, id)
		vph := fmt.Sprintf("$%d", len(pageArgs)-1)
		iph := fmt.Sprintf("$%d", len(pageArgs))
		if pinned {
			pageWhere += fmt.Sprintf(` AND ((c.pinned_at IS NOT NULL AND (%s < %s OR (%s = %s AND c.id < %s))) OR c.pinned_at IS NULL)`, sortExpr, vph, sortExpr, vph, iph)
		} else {
			pageWhere += fmt.Sprintf(` AND (c.pinned_at IS NULL AND (%s < %s OR (%s = %s AND c.id < %s)))`, sortExpr, vph, sortExpr, vph, iph)
		}
	}
	pageArgs = append(pageArgs, f.Limit)
	limitPh := fmt.Sprintf("$%d", len(pageArgs))
	q := `SELECT ` + convCols + ` FROM conversations c WHERE ` + pageWhere +
		` ORDER BY (c.pinned_at IS NOT NULL) DESC, ` + sortExpr + ` DESC, c.id DESC LIMIT ` + limitPh
	rows, err := d.Query(q, pageArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]*Conversation, 0, f.Limit)
	for rows.Next() {
		c, err := scanConv(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, &c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	next := ""
	if len(items) == f.Limit {
		last := items[len(items)-1]
		var val float64
		switch f.Sort {
		case "created":
			val = float64(last.CreatedAt.UnixMicro())
		case "updated":
			val = float64(last.UpdatedAt.UnixMicro())
		case "cost":
			val = float64(last.CostMicros)
		default:
			at := last.UpdatedAt
			if last.LastActivityAt != nil {
				at = *last.LastActivityAt
			}
			val = float64(at.UnixMicro())
		}
		next = formatConversationCursor(last.PinnedAt != nil, val, last.ID)
	}
	counts, err := d.ConversationCounts()
	if err != nil {
		return nil, err
	}
	return &ConversationPage{Items: items, NextCursor: next, Total: total, Counts: counts}, nil
}

// ConversationCounts returns the rail facet counts across all conversations.
func (d *DB) ConversationCounts() (ConversationCounts, error) {
	out := ConversationCounts{ByAgent: map[string]int{}, Outcomes: map[string]int{}}
	err := d.QueryRow(`
SELECT
  count(*),
  count(*) FILTER (WHERE deleted_at IS NULL AND archived_at IS NULL),
  count(*) FILTER (WHERE deleted_at IS NULL AND archived_at IS NOT NULL),
  count(*) FILTER (WHERE deleted_at IS NOT NULL),
  count(*) FILTER (WHERE deleted_at IS NULL AND archived_at IS NULL AND last_read_activity_id < last_activity_id),
  count(*) FILTER (WHERE deleted_at IS NULL AND archived_at IS NULL AND (last_activity_kind = 'user' OR last_activity_error OR last_run_status IN ('failed','stopped','interrupted')))
FROM conversations`).Scan(&out.All, &out.Active, &out.Archived, &out.Trash, &out.Unread, &out.NeedsAttention)
	if err != nil {
		return out, err
	}
	rows, err := d.Query(`SELECT agent_key, count(*) FROM conversations WHERE deleted_at IS NULL AND archived_at IS NULL GROUP BY agent_key`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var n int
		if err := rows.Scan(&key, &n); err != nil {
			return out, err
		}
		out.ByAgent[key] = n
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	rows.Close()
	orows, err := d.Query(`SELECT outcome, count(*) FROM conversations WHERE deleted_at IS NULL AND archived_at IS NULL AND outcome <> '' GROUP BY outcome`)
	if err != nil {
		return out, err
	}
	defer orows.Close()
	for orows.Next() {
		var key string
		var n int
		if err := orows.Scan(&key, &n); err != nil {
			return out, err
		}
		out.Outcomes[key] = n
	}
	return out, orows.Err()
}

// ConversationChanges returns rows whose updated_at moved after since, including
// soft-deleted/archived rows so the client can reconcile its list incrementally.
func (d *DB) ConversationChanges(since time.Time, limit int) ([]*Conversation, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := d.Query(`SELECT `+convCols+` FROM conversations
WHERE updated_at > $1 ORDER BY updated_at ASC, id ASC LIMIT $2`, since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Conversation{}
	for rows.Next() {
		c, err := scanConv(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, &c)
	}
	return out, rows.Err()
}

// MarkConversationRead advances the read cursor for one thread.
func (d *DB) MarkConversationRead(id, activityID int64) error {
	if activityID <= 0 {
		_, err := d.Exec(`UPDATE conversations SET last_read_activity_id = GREATEST(last_read_activity_id, last_activity_id) WHERE id=$1`, id)
		return err
	}
	_, err := d.Exec(`UPDATE conversations SET last_read_activity_id = GREATEST(last_read_activity_id, $2) WHERE id=$1`, id, activityID)
	return err
}

// ArchiveConversations archives or unarchives live conversations.
func (d *DB) ArchiveConversations(ids []int64, archived bool) ([]int64, error) {
	if len(ids) == 0 {
		return []int64{}, nil
	}
	var rows *sql.Rows
	var err error
	if archived {
		rows, err = d.Query(`UPDATE conversations SET archived_at = COALESCE(archived_at, now())
WHERE id = ANY($1::bigint[]) AND deleted_at IS NULL RETURNING id`, ids)
	} else {
		rows, err = d.Query(`UPDATE conversations SET archived_at = NULL
WHERE id = ANY($1::bigint[]) AND deleted_at IS NULL RETURNING id`, ids)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// PinConversations pins or unpins conversations.
func (d *DB) PinConversations(ids []int64, pinned bool) ([]int64, error) {
	if len(ids) == 0 {
		return []int64{}, nil
	}
	var rows *sql.Rows
	var err error
	if pinned {
		rows, err = d.Query(`UPDATE conversations SET pinned_at = COALESCE(pinned_at, now())
WHERE id = ANY($1::bigint[]) AND deleted_at IS NULL RETURNING id`, ids)
	} else {
		rows, err = d.Query(`UPDATE conversations SET pinned_at = NULL
WHERE id = ANY($1::bigint[]) AND deleted_at IS NULL RETURNING id`, ids)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// SetConversationTags replaces the outcome tags of one conversation.
func (d *DB) SetConversationTags(id int64, tags []string) error {
	if tags == nil {
		tags = []string{}
	}
	_, err := d.Exec(`UPDATE conversations SET outcome_tags=$2::text[] WHERE id=$1`, id, tags)
	return err
}

// SoftDeleteConversations moves live conversations to Trash. Activities and
// finding links stay intact so restore is lossless; purge is separate.
func (d *DB) SoftDeleteConversations(ids []int64, actor string, purgeAfter time.Time) ([]int64, error) {
	if len(ids) == 0 {
		return []int64{}, nil
	}
	rows, err := d.Query(`UPDATE conversations
SET deleted_at = COALESCE(deleted_at, now()), deleted_by = $2, purge_after = COALESCE(purge_after, $3)
WHERE id = ANY($1::bigint[]) AND deleted_at IS NULL RETURNING id`, ids, actor, purgeAfter)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// RestoreConversations restores soft-deleted conversations from Trash.
func (d *DB) RestoreConversations(ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return []int64{}, nil
	}
	rows, err := d.Query(`UPDATE conversations
SET deleted_at = NULL, deleted_by = '', purge_after = NULL
WHERE id = ANY($1::bigint[]) AND deleted_at IS NOT NULL RETURNING id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// PurgeConversations permanently removes trashed conversations and their
// destination pins. Activities cascade via FK.
func (d *DB) PurgeConversations(ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return []int64{}, nil
	}
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`DELETE FROM conversations WHERE id = ANY($1::bigint[]) AND deleted_at IS NOT NULL RETURNING id`, ids)
	if err != nil {
		return nil, err
	}
	deleted := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		deleted = append(deleted, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if err := revokeConversationPins(tx, deleted); err != nil {
		return nil, err
	}
	return deleted, tx.Commit()
}

// PurgeExpiredConversations returns trashed conversations whose retention
// deadline has passed. The caller purges them and removes their spill dirs.
func (d *DB) PurgeExpiredConversations(now time.Time) ([]int64, error) {
	rows, err := d.Query(`SELECT id FROM conversations WHERE deleted_at IS NOT NULL AND purge_after IS NOT NULL AND purge_after <= $1`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ForkConversation creates a branch at afterActivityID, copying the activity
// prefix into a new conversation. The original thread is untouched.
func (d *DB) ForkConversation(srcID, afterActivityID int64, title, agentKey, branchLabel string, llmProfileID *int64) (*Conversation, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	src, err := scanConv(tx.QueryRow(`SELECT `+convCols+` FROM conversations WHERE id=$1 AND deleted_at IS NULL FOR UPDATE`, srcID))
	if err == sql.ErrNoRows {
		return nil, errors.New("conversation not found")
	}
	if err != nil {
		return nil, err
	}
	if afterActivityID <= 0 {
		afterActivityID = src.LastActivityID
	}
	if afterActivityID > 0 {
		var exists bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM conversation_activities WHERE id=$1 AND conversation_id=$2)`, afterActivityID, srcID).Scan(&exists); err != nil {
			return nil, err
		}
		if !exists {
			return nil, errors.New("branch point does not belong to this conversation")
		}
	}
	if strings.TrimSpace(agentKey) == "" {
		agentKey = src.AgentKey
	}
	if strings.TrimSpace(title) == "" {
		title = src.Title + " (branch)"
	}
	if strings.TrimSpace(branchLabel) == "" {
		branchLabel = "branch"
	}
	rootID := srcID
	if src.BranchRootID != nil && *src.BranchRootID > 0 {
		rootID = *src.BranchRootID
	}
	if llmProfileID == nil {
		llmProfileID = src.LLMProfileID
	}
	var newID int64
	err = tx.QueryRow(`INSERT INTO conversations(agent_key, title, llm_profile_id, target_gate, finding_id, finding_context_key,
parent_conversation_id, branch_from_activity_id, branch_label, branch_root_id, title_source)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,'fork')
RETURNING id`, agentKey, title, llmProfileID, src.TargetGate, src.FindingID, src.FindingContextKey,
		srcID, afterActivityID, branchLabel, rootID).Scan(&newID)
	if err != nil {
		return nil, err
	}
	if afterActivityID > 0 {
		_, err = tx.Exec(`INSERT INTO conversation_activities(conversation_id, worker, kind, tool, tool_use_id, is_error, summary, detail, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, created_at)
SELECT $1, worker, kind, tool, tool_use_id, is_error, summary, detail, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, created_at
FROM conversation_activities WHERE conversation_id=$2 AND id <= $3 ORDER BY id`, newID, srcID, afterActivityID)
		if err != nil {
			return nil, err
		}
	}
	c, err := scanConv(tx.QueryRow(`SELECT `+convCols+` FROM conversations WHERE id=$1`, newID))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &c, nil
}

// ListConversationBranches returns the root and every branch in its tree.
func (d *DB) ListConversationBranches(id int64) ([]*Conversation, error) {
	rootID := id
	cur := id
	for i := 0; i < 64; i++ {
		c, err := d.GetConversation(cur)
		if err != nil || c == nil {
			break
		}
		if c.BranchRootID != nil && *c.BranchRootID > 0 {
			rootID = *c.BranchRootID
			break
		}
		if c.ParentConversationID == nil || *c.ParentConversationID <= 0 {
			rootID = c.ID
			break
		}
		cur = *c.ParentConversationID
	}
	rows, err := d.Query(`SELECT `+convCols+` FROM conversations
WHERE id=$1 OR branch_root_id=$1
ORDER BY created_at ASC, id ASC`, rootID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Conversation{}
	for rows.Next() {
		c, err := scanConv(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, &c)
	}
	return out, rows.Err()
}

// ConversationSearchHit is one message-level search result.
type ConversationSearchHit struct {
	ConversationID int64     `json:"conversation_id"`
	Title          string    `json:"title"`
	AgentKey       string    `json:"agent_key"`
	ActivityID     int64     `json:"activity_id"`
	Kind           string    `json:"kind"`
	Snippet        string    `json:"snippet"`
	CreatedAt      time.Time `json:"created_at"`
}

// SearchConversations searches indexed conversation messages with a CJK-safe
// ILIKE fallback when simple FTS tokenisation yields no match.
func (d *DB) SearchConversations(query, agentKey string, from, to *time.Time, cursor int64, limit int) ([]ConversationSearchHit, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return []ConversationSearchHit{}, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	args := []any{query, "%" + escapeLike(query) + "%"}
	conds := []string{`c.deleted_at IS NULL`, `(s.search @@ plainto_tsquery('simple', $1) OR s.summary ILIKE $2 ESCAPE '\' OR s.detail_text ILIKE $2 ESCAPE '\')`}
	if agentKey != "" {
		args = append(args, agentKey)
		conds = append(conds, fmt.Sprintf("c.agent_key = $%d", len(args)))
	}
	if from != nil {
		args = append(args, *from)
		conds = append(conds, fmt.Sprintf("a.created_at >= $%d", len(args)))
	}
	if to != nil {
		args = append(args, *to)
		conds = append(conds, fmt.Sprintf("a.created_at <= $%d", len(args)))
	}
	if cursor > 0 {
		args = append(args, cursor)
		conds = append(conds, fmt.Sprintf("s.activity_id < $%d", len(args)))
	}
	args = append(args, limit)
	rows, err := d.Query(`SELECT s.conversation_id, c.title, c.agent_key, s.activity_id, s.kind, s.summary, s.detail_text, a.created_at
FROM conversation_search s JOIN conversations c ON c.id = s.conversation_id
JOIN conversation_activities a ON a.id = s.activity_id
WHERE `+strings.Join(conds, " AND ")+`
ORDER BY s.activity_id DESC LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ConversationSearchHit{}
	for rows.Next() {
		var h ConversationSearchHit
		var summary, detail string
		if err := rows.Scan(&h.ConversationID, &h.Title, &h.AgentKey, &h.ActivityID, &h.Kind, &summary, &detail, &h.CreatedAt); err != nil {
			return nil, err
		}
		h.Snippet = searchSnippet(summary, detail, query)
		out = append(out, h)
	}
	return out, rows.Err()
}

func searchSnippet(summary, detail, query string) string {
	text := strings.TrimSpace(summary)
	if text == "" {
		text = strings.TrimSpace(detail)
	}
	if text == "" {
		return ""
	}
	lower := strings.ToLower(text)
	idx := strings.Index(lower, strings.ToLower(query))
	if idx < 0 {
		r := []rune(text)
		if len(r) > 180 {
			return string(r[:180]) + "…"
		}
		return text
	}
	// Work in runes so CJK snippets never split a character.
	runes := []rune(text)
	prefixRunes := len([]rune(text[:idx]))
	start := max(0, prefixRunes-60)
	end := min(len(runes), prefixRunes+len([]rune(query))+120)
	snippet := string(runes[start:end])
	if start > 0 {
		snippet = "…" + snippet
	}
	if end < len(runes) {
		snippet += "…"
	}
	return snippet
}

// ConversationResumeCandidates returns unfinished threads for the Continue view.
func (d *DB) ConversationResumeCandidates(limit int) ([]*Conversation, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := d.Query(`SELECT `+convCols+` FROM conversations c
WHERE c.deleted_at IS NULL AND c.archived_at IS NULL
  AND (c.snoozed_until IS NULL OR c.snoozed_until <= now())
  AND (
    c.last_activity_kind = 'user'
    OR c.last_activity_error
    OR c.last_run_status IN ('failed','stopped','interrupted')
    OR (c.finding_id IS NOT NULL AND EXISTS (
        SELECT 1 FROM findings f WHERE f.id = c.finding_id AND f.deleted_at IS NULL AND f.status IN ('pending','in_progress')
    ))
  )
ORDER BY c.last_activity_at DESC NULLS LAST, c.id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Conversation{}
	for rows.Next() {
		c, err := scanConv(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, &c)
	}
	return out, rows.Err()
}

// ConversationRecap is the cached AI continuation summary for one thread.
type ConversationRecap struct {
	ConversationID  int64     `json:"conversation_id"`
	ActivityCursor  int64     `json:"activity_cursor"`
	Summary         string    `json:"summary"`
	NextStep        string    `json:"next_step"`
	SuggestedPrompt string    `json:"suggested_prompt"`
	OpenQuestions   string    `json:"open_questions"`
	Model           string    `json:"model"`
	CreatedAt       time.Time `json:"created_at"`
}

func (d *DB) GetConversationRecap(id int64) (*ConversationRecap, error) {
	r := &ConversationRecap{}
	err := d.QueryRow(`SELECT conversation_id, activity_cursor, summary, next_step, suggested_prompt, open_questions, model, created_at
FROM conversation_recaps WHERE conversation_id=$1`, id).Scan(&r.ConversationID, &r.ActivityCursor, &r.Summary, &r.NextStep, &r.SuggestedPrompt, &r.OpenQuestions, &r.Model, &r.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return r, nil
}

func (d *DB) UpsertConversationRecap(r *ConversationRecap) error {
	_, err := d.Exec(`INSERT INTO conversation_recaps(conversation_id, activity_cursor, summary, next_step, suggested_prompt, open_questions, model, created_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,now())
ON CONFLICT (conversation_id) DO UPDATE SET
  activity_cursor=EXCLUDED.activity_cursor, summary=EXCLUDED.summary, next_step=EXCLUDED.next_step,
  suggested_prompt=EXCLUDED.suggested_prompt, open_questions=EXCLUDED.open_questions, model=EXCLUDED.model, created_at=now()`,
		r.ConversationID, r.ActivityCursor, r.Summary, r.NextStep, r.SuggestedPrompt, r.OpenQuestions, r.Model)
	return err
}

// ConversationTriageRun / Item persist an AI cleanup proposal batch.
type ConversationTriageRun struct {
	ID           int64           `json:"id"`
	Status       string          `json:"status"`
	Model        string          `json:"model"`
	LLMProfileID *int64          `json:"llm_profile_id,omitempty"`
	Filter       json.RawMessage `json:"filter"`
	Total        int             `json:"total"`
	Processed    int             `json:"processed"`
	Error        string          `json:"error,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
	CompletedAt  *time.Time      `json:"completed_at,omitempty"`
}

type ConversationTriageItem struct {
	ID             int64           `json:"id"`
	RunID          int64           `json:"run_id"`
	ConversationID int64           `json:"conversation_id"`
	Action         string          `json:"action"`
	Payload        json.RawMessage `json:"payload"`
	Reason         string          `json:"reason"`
	Confidence     string          `json:"confidence"`
	Accepted       bool            `json:"accepted"`
	AppliedAt      *time.Time      `json:"applied_at,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
}

func (d *DB) CreateConversationTriageRun(model string, profileID *int64, filter json.RawMessage) (*ConversationTriageRun, error) {
	if len(filter) == 0 {
		filter = json.RawMessage(`{}`)
	}
	r := &ConversationTriageRun{}
	err := d.QueryRow(`INSERT INTO conversation_triage_runs(model, llm_profile_id, filter) VALUES ($1,$2,$3)
RETURNING id, status, model, llm_profile_id, filter, total, processed, error, created_at, completed_at`,
		model, profileID, filter).Scan(&r.ID, &r.Status, &r.Model, &r.LLMProfileID, &r.Filter, &r.Total, &r.Processed, &r.Error, &r.CreatedAt, &r.CompletedAt)
	return r, err
}

func (d *DB) UpdateConversationTriageRun(id int64, status string, total, processed int, errMsg string) error {
	_, err := d.Exec(`UPDATE conversation_triage_runs SET status=$2, total=$3, processed=$4, error=$5,
completed_at = CASE WHEN $2 IN ('completed','failed') THEN now() ELSE completed_at END WHERE id=$1`, id, status, total, processed, errMsg)
	return err
}

func (d *DB) GetConversationTriageRun(id int64) (*ConversationTriageRun, error) {
	r := &ConversationTriageRun{}
	err := d.QueryRow(`SELECT id, status, model, llm_profile_id, filter, total, processed, error, created_at, completed_at
FROM conversation_triage_runs WHERE id=$1`, id).Scan(&r.ID, &r.Status, &r.Model, &r.LLMProfileID, &r.Filter, &r.Total, &r.Processed, &r.Error, &r.CreatedAt, &r.CompletedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return r, err
}

func (d *DB) AddConversationTriageItems(runID int64, items []ConversationTriageItem) error {
	for _, it := range items {
		payload := it.Payload
		if len(payload) == 0 {
			payload = json.RawMessage(`{}`)
		}
		if _, err := d.Exec(`INSERT INTO conversation_triage_items(run_id, conversation_id, action, payload, reason, confidence)
VALUES ($1,$2,$3,$4,$5,$6)`, runID, it.ConversationID, it.Action, payload, it.Reason, it.Confidence); err != nil {
			return err
		}
	}
	return nil
}

func (d *DB) ListConversationTriageItems(runID int64) ([]ConversationTriageItem, error) {
	rows, err := d.Query(`SELECT id, run_id, conversation_id, action, payload, reason, confidence, accepted, applied_at, created_at
FROM conversation_triage_items WHERE run_id=$1 ORDER BY id`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ConversationTriageItem{}
	for rows.Next() {
		var it ConversationTriageItem
		if err := rows.Scan(&it.ID, &it.RunID, &it.ConversationID, &it.Action, &it.Payload, &it.Reason, &it.Confidence, &it.Accepted, &it.AppliedAt, &it.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (d *DB) MarkConversationTriageItemApplied(id int64) error {
	_, err := d.Exec(`UPDATE conversation_triage_items SET applied_at=now() WHERE id=$1`, id)
	return err
}

// LinkConversationTask links a conversation to a task (bidirectional provenance).
func (d *DB) LinkConversationTask(id, taskID int64) error {
	_, err := d.Exec(`UPDATE conversations SET task_id=$2 WHERE id=$1`, id, taskID)
	return err
}

func (d *DB) ListTaskConversations(taskID int64, limit int) ([]*Conversation, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := d.Query(`SELECT `+convCols+` FROM conversations
WHERE task_id=$1 AND deleted_at IS NULL ORDER BY updated_at DESC, id DESC LIMIT $2`, taskID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Conversation{}
	for rows.Next() {
		c, err := scanConv(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, &c)
	}
	return out, rows.Err()
}

// ConversationActivitiesForExport returns up to limit activities in ascending
// order for transcript export (newest page when limit is smaller than history).
func (d *DB) ConversationActivitiesForExport(convID int64, limit int) ([]Activity, error) {
	if limit <= 0 || limit > 5000 {
		limit = 5000
	}
	rows, err := d.Query(`SELECT `+convActivityListCols+` FROM conversation_activities
WHERE conversation_id=$1 ORDER BY id DESC LIMIT $2`, convID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	desc := []Activity{}
	for rows.Next() {
		var a Activity
		if err := rows.Scan(&a.ID, &a.Worker, &a.Kind, &a.Tool, &a.ToolUseID, &a.IsError, &a.Summary, &a.Detail, &a.CreatedAt,
			&a.InputTokens, &a.OutputTokens, &a.CacheReadTokens, &a.CacheWriteTokens); err != nil {
			return nil, err
		}
		desc = append(desc, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]Activity, len(desc))
	for i, a := range desc {
		out[len(desc)-1-i] = a
	}
	return out, nil
}

// ListConversationIDs resolves a filter to conversation ids for batch
// operations (bounded by cap so a broad filter cannot exhaust memory).
func (d *DB) ListConversationIDs(f ConversationFilter, capN int) ([]int64, error) {
	if capN <= 0 || capN > 20000 {
		capN = 10000
	}
	args := []any{}
	where := conversationFilterWhere(f, &args)
	args = append(args, capN)
	rows, err := d.Query(`SELECT c.id FROM conversations c WHERE `+where+` ORDER BY c.id DESC LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// GetConversationsByIDs returns conversations for the given ids (including
// trashed rows so restore/purge operations can resolve them).
func (d *DB) GetConversationsByIDs(ids []int64) ([]*Conversation, error) {
	if len(ids) == 0 {
		return []*Conversation{}, nil
	}
	rows, err := d.Query(`SELECT `+convCols+` FROM conversations WHERE id = ANY($1::bigint[]) ORDER BY id DESC`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Conversation{}
	for rows.Next() {
		c, err := scanConv(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, &c)
	}
	return out, rows.Err()
}
