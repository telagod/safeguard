package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

// ConvTokenSummary is one conversation's token total (sum of its kind='result'
// rows) with its profile + created_at, used to merge conversation usage into the
// dashboard's per-profile / daily token stats (which otherwise cover only tasks).
type ConvTokenSummary struct {
	LLMProfileID     *int64 `json:"llm_profile_id"`
	CreatedAt        string `json:"created_at"`
	InputTokens      int    `json:"input_tokens"`
	OutputTokens     int    `json:"output_tokens"`
	CacheReadTokens  int    `json:"cache_read_tokens"`
	CacheWriteTokens int    `json:"cache_write_tokens"`
}

// ConversationTokenSummaries returns one row per conversation with its summed
// result-row token usage (0 for conversations with no completed run yet).
func (d *DB) ConversationTokenSummaries() ([]ConvTokenSummary, error) {
	rows, err := d.Query(`
SELECT c.llm_profile_id, c.created_at::text,
       COALESCE(sum(ca.input_tokens),0), COALESCE(sum(ca.output_tokens),0),
       COALESCE(sum(ca.cache_read_tokens),0), COALESCE(sum(ca.cache_write_tokens),0)
FROM conversations c
LEFT JOIN conversation_activities ca ON ca.conversation_id = c.id AND ca.kind = 'result'
GROUP BY c.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ConvTokenSummary{}
	for rows.Next() {
		var s ConvTokenSummary
		var pid sql.NullInt64
		if err := rows.Scan(&pid, &s.CreatedAt, &s.InputTokens, &s.OutputTokens, &s.CacheReadTokens, &s.CacheWriteTokens); err != nil {
			return nil, err
		}
		if pid.Valid {
			v := pid.Int64
			s.LLMProfileID = &v
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Conversation is one ChatGPT-style chat thread bound to an agent key. It lives
// independent of the assessment exploration graph — see schema.sql §I.
type Conversation struct {
	ID           int64      `json:"id"`
	AgentKey     string     `json:"agent_key"`
	Title        string     `json:"title"`
	LLMProfileID *int64     `json:"llm_profile_id,omitempty"`
	Pinned       bool       `json:"pinned"`
	PinnedAt     *time.Time `json:"pinned_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
	// TargetGate is the per-conversation opt-in of the approval gate for asset
	// endpoints (a chat has no task). false (default) = no gate.
	TargetGate        bool   `json:"target_gate"`
	FindingID         *int64 `json:"finding_id,omitempty"`
	FindingContextKey string `json:"finding_context_key,omitempty"`

	// Inbox / lifecycle / triage fields (migration 0066).
	LastActivityAt        *time.Time `json:"last_activity_at,omitempty"`
	LastActivityID        int64      `json:"last_activity_id,omitempty"`
	LastActivityKind      string     `json:"last_activity_kind,omitempty"`
	LastActivityError     bool       `json:"last_activity_error,omitempty"`
	LastMessagePreview    string     `json:"last_message_preview,omitempty"`
	LastReadActivityID    int64      `json:"last_read_activity_id,omitempty"`
	TurnCount             int        `json:"turn_count"`
	ErrorCount            int        `json:"error_count"`
	TotalInputTokens      int64      `json:"total_input_tokens"`
	TotalOutputTokens     int64      `json:"total_output_tokens"`
	TotalCacheReadTokens  int64      `json:"total_cache_read_tokens"`
	TotalCacheWriteTokens int64      `json:"total_cache_write_tokens"`
	CostMicros            int64      `json:"cost_micros"`
	Outcome               string     `json:"outcome,omitempty"`
	OutcomeSummary        string     `json:"outcome_summary,omitempty"`
	OutcomeNextSteps      string     `json:"outcome_next_steps,omitempty"`
	OutcomeTags           []string   `json:"outcome_tags,omitempty"`
	OutcomeAnalyzedAt     *time.Time `json:"outcome_analyzed_at,omitempty"`
	OutcomeCursor         int64      `json:"outcome_cursor,omitempty"`
	ArchivedAt            *time.Time `json:"archived_at,omitempty"`
	DeletedAt             *time.Time `json:"deleted_at,omitempty"`
	DeletedBy             string     `json:"deleted_by,omitempty"`
	PurgeAfter            *time.Time `json:"purge_after,omitempty"`
	SnoozedUntil          *time.Time `json:"snoozed_until,omitempty"`
	ParentConversationID  *int64     `json:"parent_conversation_id,omitempty"`
	BranchFromActivityID  *int64     `json:"branch_from_activity_id,omitempty"`
	BranchLabel           string     `json:"branch_label,omitempty"`
	BranchRootID          *int64     `json:"branch_root_id,omitempty"`
	TaskID                *int64     `json:"task_id,omitempty"`
	MergedIntoID          *int64     `json:"merged_into_id,omitempty"`
	TitleSource           string     `json:"title_source,omitempty"`
	LastRunStatus         string     `json:"last_run_status,omitempty"`
	LastRunError          string     `json:"last_run_error,omitempty"`

	// Running is filled by the server from the in-memory chatBusy map.
	Running bool `json:"running,omitempty"`
}

// ConversationPatch updates only the fields whose pointers are non-nil.
type ConversationPatch struct {
	Title            *string
	Pinned           *bool
	TargetGate       *bool
	Archived         *bool
	Tags             *[]string
	Outcome          *string
	OutcomeSummary   *string
	OutcomeNextSteps *string
	BranchLabel      *string
	SnoozedUntil     *time.Time
	TitleSource      *string
	TaskID           *int64
}

const convCols = `id, agent_key, title, llm_profile_id, pinned_at, created_at, updated_at, target_gate, finding_id, COALESCE(finding_context_key, ''),
last_activity_at, last_activity_id, COALESCE(last_activity_kind,''), last_activity_error, COALESCE(last_message_preview,''), last_read_activity_id, turn_count, error_count,
total_input_tokens, total_output_tokens, total_cache_read_tokens, total_cache_write_tokens, cost_micros,
COALESCE(outcome,''), COALESCE(outcome_summary,''), COALESCE(outcome_next_steps,''), COALESCE(array_to_json(outcome_tags)::text,'[]'), outcome_analyzed_at, outcome_cursor,
archived_at, deleted_at, COALESCE(deleted_by,''), purge_after, snoozed_until,
parent_conversation_id, branch_from_activity_id, COALESCE(branch_label,''), branch_root_id, task_id, merged_into_id,
COALESCE(title_source,''), COALESCE(last_run_status,''), COALESCE(last_run_error,'')`

func scanConv(row interface{ Scan(...any) error }) (Conversation, error) {
	var c Conversation
	var pinnedAt, lastActivityAt, outcomeAnalyzedAt, archivedAt, deletedAt, purgeAfter, snoozedUntil sql.NullTime
	var findingID, parentID, branchFromID, branchRootID, taskID, mergedIntoID sql.NullInt64
	var tagsRaw string
	err := row.Scan(&c.ID, &c.AgentKey, &c.Title, &c.LLMProfileID, &pinnedAt, &c.CreatedAt, &c.UpdatedAt, &c.TargetGate, &findingID, &c.FindingContextKey,
		&lastActivityAt, &c.LastActivityID, &c.LastActivityKind, &c.LastActivityError, &c.LastMessagePreview, &c.LastReadActivityID, &c.TurnCount, &c.ErrorCount,
		&c.TotalInputTokens, &c.TotalOutputTokens, &c.TotalCacheReadTokens, &c.TotalCacheWriteTokens, &c.CostMicros,
		&c.Outcome, &c.OutcomeSummary, &c.OutcomeNextSteps, &tagsRaw, &outcomeAnalyzedAt, &c.OutcomeCursor,
		&archivedAt, &deletedAt, &c.DeletedBy, &purgeAfter, &snoozedUntil,
		&parentID, &branchFromID, &c.BranchLabel, &branchRootID, &taskID, &mergedIntoID,
		&c.TitleSource, &c.LastRunStatus, &c.LastRunError)
	if err != nil {
		return c, err
	}
	if pinnedAt.Valid {
		c.Pinned = true
		c.PinnedAt = &pinnedAt.Time
	}
	if findingID.Valid {
		v := findingID.Int64
		c.FindingID = &v
	}
	if lastActivityAt.Valid {
		c.LastActivityAt = &lastActivityAt.Time
	}
	if outcomeAnalyzedAt.Valid {
		c.OutcomeAnalyzedAt = &outcomeAnalyzedAt.Time
	}
	if archivedAt.Valid {
		c.ArchivedAt = &archivedAt.Time
	}
	if deletedAt.Valid {
		c.DeletedAt = &deletedAt.Time
	}
	if purgeAfter.Valid {
		c.PurgeAfter = &purgeAfter.Time
	}
	if snoozedUntil.Valid {
		c.SnoozedUntil = &snoozedUntil.Time
	}
	if parentID.Valid {
		v := parentID.Int64
		c.ParentConversationID = &v
	}
	if branchFromID.Valid {
		v := branchFromID.Int64
		c.BranchFromActivityID = &v
	}
	if branchRootID.Valid {
		v := branchRootID.Int64
		c.BranchRootID = &v
	}
	if taskID.Valid {
		v := taskID.Int64
		c.TaskID = &v
	}
	if mergedIntoID.Valid {
		v := mergedIntoID.Int64
		c.MergedIntoID = &v
	}
	if tagsRaw != "" {
		_ = json.Unmarshal([]byte(tagsRaw), &c.OutcomeTags)
	}
	return c, nil
}

// CreateConversation opens a new chat thread for agentKey with an initial title.
// llmProfileID may be nil to use the globally active profile.
func (d *DB) CreateConversation(agentKey, title string, llmProfileID *int64) (*Conversation, error) {
	return d.CreateConversationGated(agentKey, title, llmProfileID, false)
}

// CreateConversationGated is CreateConversation with the target-gate opt-in set
// at creation.
func (d *DB) CreateConversationGated(agentKey, title string, llmProfileID *int64, targetGate bool) (*Conversation, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// Insert the child without a profile first. The new row is exclusively owned
	// by this transaction before it takes a profile lock, matching DeleteProfile's
	// child-row -> profile-row protocol.
	c, err := scanConv(tx.QueryRow(`
INSERT INTO conversations(agent_key, title, llm_profile_id, target_gate) VALUES ($1, $2, NULL, $3)
RETURNING `+convCols, agentKey, title, targetGate))
	if err != nil {
		return nil, err
	}
	if err := lockLLMProfileForReference(tx, llmProfileID); err != nil {
		return nil, err
	}
	if llmProfileID != nil {
		c, err = scanConv(tx.QueryRow(`UPDATE conversations SET llm_profile_id=$2
WHERE id=$1 RETURNING `+convCols, c.ID, llmProfileID))
		if err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &c, nil
}

// UpdateConversationProfile sets (or clears) the LLM profile override for a conversation.
func (d *DB) UpdateConversationProfile(id int64, llmProfileID *int64) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var lockedID int64
	if err := tx.QueryRow(`SELECT id FROM conversations WHERE id=$1 FOR UPDATE`, id).Scan(&lockedID); err != nil {
		if err == sql.ErrNoRows {
			// Preserve the previous UPDATE semantics: an unknown id is a no-op.
			return tx.Commit()
		}
		return err
	}
	if err := lockLLMProfileForReference(tx, llmProfileID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE conversations SET llm_profile_id=$2 WHERE id=$1`, id, llmProfileID); err != nil {
		return err
	}
	return tx.Commit()
}

// ListConversations returns all threads, most-recently-updated first.
func (d *DB) ListConversations() ([]*Conversation, error) {
	rows, err := d.Query(`SELECT ` + convCols + ` FROM conversations
ORDER BY (pinned_at IS NOT NULL) DESC, pinned_at DESC NULLS LAST, updated_at DESC, id DESC`)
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

// GetConversation returns one thread (nil, nil if absent).
func (d *DB) GetConversation(id int64) (*Conversation, error) {
	c, err := scanConv(d.QueryRow(`SELECT `+convCols+` FROM conversations WHERE id=$1`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// UpdateConversation applies a partial mutation and returns the updated row.
// Pinning an already-pinned conversation preserves its original pin order.
func (d *DB) UpdateConversation(id int64, patch ConversationPatch) (*Conversation, error) {
	var tags any
	if patch.Tags != nil {
		tags = *patch.Tags
	}
	c, err := scanConv(d.QueryRow(`UPDATE conversations SET
	title = CASE WHEN $2::boolean THEN $3 ELSE title END,
	pinned_at = CASE
		WHEN $4::boolean IS NULL THEN pinned_at
		WHEN $4::boolean THEN COALESCE(pinned_at, now())
		ELSE NULL
	END,
	target_gate = CASE WHEN $5::boolean THEN $6 ELSE target_gate END,
	archived_at = CASE
		WHEN $7::boolean IS NULL THEN archived_at
		WHEN $7::boolean THEN COALESCE(archived_at, now())
		ELSE NULL
	END,
	outcome_tags = CASE WHEN $8::boolean THEN $9::text[] ELSE outcome_tags END,
	outcome = CASE WHEN $10::boolean THEN $11 ELSE outcome END,
	outcome_summary = CASE WHEN $12::boolean THEN $13 ELSE outcome_summary END,
	outcome_next_steps = CASE WHEN $14::boolean THEN $15 ELSE outcome_next_steps END,
	branch_label = CASE WHEN $16::boolean THEN $17 ELSE branch_label END,
	snoozed_until = CASE WHEN $18::boolean THEN $19::timestamptz ELSE snoozed_until END,
	title_source = CASE WHEN $20::boolean THEN $21 ELSE title_source END,
	task_id = CASE WHEN $22::boolean THEN $23::bigint ELSE task_id END
WHERE id=$1
RETURNING `+convCols, id,
		patch.Title != nil, patch.Title,
		patch.Pinned, patch.TargetGate != nil, patch.TargetGate,
		patch.Archived, patch.Tags != nil, tags,
		patch.Outcome != nil, patch.Outcome,
		patch.OutcomeSummary != nil, patch.OutcomeSummary,
		patch.OutcomeNextSteps != nil, patch.OutcomeNextSteps,
		patch.BranchLabel != nil, patch.BranchLabel,
		patch.SnoozedUntil != nil, patch.SnoozedUntil,
		patch.TitleSource != nil, patch.TitleSource,
		patch.TaskID != nil, patch.TaskID,
	))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// RenameConversation sets a thread's title. Kept for automatic first-message
// titles and compatibility with existing callers.
func (d *DB) RenameConversation(id int64, title string) error {
	_, err := d.UpdateConversation(id, ConversationPatch{Title: &title})
	return err
}

// TouchConversation bumps updated_at so the thread floats to the top of the list.
func (d *DB) TouchConversation(id int64) error {
	_, err := d.Exec(`UPDATE conversations SET updated_at=now() WHERE id=$1`, id)
	return err
}

// DeleteConversation removes a thread; its activities cascade via FK. Its
// destination pins are not rows of the thread: they are revoked in the same
// transaction and stay as history.
func (d *DB) DeleteConversation(id int64) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := revokeConversationPins(tx, []int64{id}); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM conversations WHERE id=$1`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteConversations removes existing threads in one statement and returns the
// ids that were actually present. Child activities and trigger runs cascade. The
// destination pins of the removed threads are revoked in the same transaction.
func (d *DB) DeleteConversations(ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return []int64{}, nil
	}
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`DELETE FROM conversations WHERE id=ANY($1::bigint[]) RETURNING id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	deleted := make([]int64, 0, len(ids))
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		deleted = append(deleted, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if err := revokeConversationPins(tx, deleted); err != nil {
		return nil, err
	}
	return deleted, tx.Commit()
}

// AppendConvActivity records one step of a conversation (human message or an agent
// execution step) and returns its id. Mirrors ExplorationStore.AppendActivity but
// keyed by conversation_id. Reuses the Activity struct (NodeID is ignored here).
func (d *DB) AppendConvActivity(convID int64, a Activity) (int64, error) {
	return appendConvActivity(d, convID, a)
}

func appendConvActivity(q queryRower, convID int64, a Activity) (int64, error) {
	var id int64
	err := q.QueryRow(`
INSERT INTO conversation_activities(conversation_id, worker, kind, tool, tool_use_id, is_error, summary, detail, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens)
VALUES ($1,NULLIF($2,''),NULLIF($3,''),NULLIF($4,''),NULLIF($5,''),$6,NULLIF($7,''),NULLIF($8,''),$9,$10,$11,$12)
RETURNING id`, convID, utf8Clean(a.Worker), utf8Clean(a.Kind), utf8Clean(a.Tool), utf8Clean(a.ToolUseID), a.IsError,
		utf8Clean(a.Summary), utf8Clean(a.Detail), a.InputTokens, a.OutputTokens, a.CacheReadTokens, a.CacheWriteTokens).Scan(&id)
	return id, err
}

const inlineConvDetailMaxBytes = 65536

var convActivityListCols = `id, COALESCE(worker,''), COALESCE(kind,''), COALESCE(tool,''), COALESCE(tool_use_id,''), is_error, COALESCE(summary,''),
CASE WHEN kind IN ('user', 'intent', 'text', 'result') AND octet_length(detail) <= ` + strconv.Itoa(inlineConvDetailMaxBytes) + ` THEN COALESCE(detail, '') ELSE '' END,
created_at, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens`

// ConvActivityList returns a conversation's steps after sinceID (exclusive) with
// summary columns plus inline detail for display-always kinds (user, intent,
// text, result up to 64 KiB; larger details and tool/thinking steps lazy-load
// via ConvActivityDetail).
func (d *DB) ConvActivityList(convID, sinceID int64, limit int) ([]Activity, int64, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := d.Query(`SELECT `+convActivityListCols+`
FROM conversation_activities WHERE conversation_id=$1 AND id>$2 ORDER BY id LIMIT $3`, convID, sinceID, limit)
	if err != nil {
		return nil, sinceID, err
	}
	defer rows.Close()
	out := []Activity{}
	cursor := sinceID
	for rows.Next() {
		var a Activity
		if err := rows.Scan(&a.ID, &a.Worker, &a.Kind, &a.Tool, &a.ToolUseID, &a.IsError, &a.Summary, &a.Detail, &a.CreatedAt,
			&a.InputTokens, &a.OutputTokens, &a.CacheReadTokens, &a.CacheWriteTokens); err != nil {
			return nil, sinceID, err
		}
		if a.ID > cursor {
			cursor = a.ID
		}
		out = append(out, a)
	}
	return out, cursor, rows.Err()
}

// ConvActivityPage returns one page for reverse (newest-first) pagination: up to
// `limit` steps ending before id `before` (exclusive; before<=0 = the latest
// page), returned in ASCENDING id order. hasMore reports whether still-older steps
// exist before the returned window, so the client can stop loading earlier history
// on scroll-up. Display-always kinds (user, intent, text, result) inline detail
// up to 64 KiB so the initial page renders without N+1 detail requests; larger
// details and tool/thinking steps lazy-load via ConvActivityDetail.
func (d *DB) ConvActivityPage(convID, before int64, limit int) ([]Activity, bool, error) {
	if limit <= 0 {
		limit = 200
	}
	// fetch one extra row to detect whether older history remains before this window.
	rows, err := d.Query(`SELECT `+convActivityListCols+`
FROM conversation_activities
WHERE conversation_id=$1 AND ($2 <= 0 OR id < $2)
ORDER BY id DESC LIMIT $3`, convID, before, limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	desc := []Activity{}
	for rows.Next() {
		var a Activity
		if err := rows.Scan(&a.ID, &a.Worker, &a.Kind, &a.Tool, &a.ToolUseID, &a.IsError, &a.Summary, &a.Detail, &a.CreatedAt,
			&a.InputTokens, &a.OutputTokens, &a.CacheReadTokens, &a.CacheWriteTokens); err != nil {
			return nil, false, err
		}
		desc = append(desc, a)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	hasMore := len(desc) > limit
	if hasMore {
		desc = desc[:limit]
	}
	// reverse the newest-first window into ascending id order for display.
	out := make([]Activity, len(desc))
	for i, a := range desc {
		out[len(desc)-1-i] = a
	}
	return out, hasMore, nil
}

// ConvActivityDetail lazily returns the full detail blob for one step.
func (d *DB) ConvActivityDetail(convID, id int64) (string, error) {
	var s sql.NullString
	err := d.QueryRow(`SELECT detail FROM conversation_activities WHERE id=$1 AND conversation_id=$2`, id, convID).Scan(&s)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return s.String, err
}

// RollbackConversationAfter removes all conversation activities after keepUpToActivityID
// (or all activities when keepUpToActivityID == 0), returning deleted row count and
// remaining user turn count.
func (d *DB) RollbackConversationAfter(convID, keepUpToActivityID int64) (deleted int64, remainingUserTurns int, err error) {
	tx, err := d.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()

	if keepUpToActivityID > 0 {
		var ok bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM conversation_activities WHERE id=$1 AND conversation_id=$2)`, keepUpToActivityID, convID).Scan(&ok); err != nil {
			return 0, 0, err
		}
		if !ok {
			return 0, 0, errors.New("message does not belong to this conversation")
		}
	}
	res, err := tx.Exec(`DELETE FROM conversation_activities WHERE conversation_id=$1 AND id > $2`, convID, keepUpToActivityID)
	if err != nil {
		return 0, 0, err
	}
	deleted, _ = res.RowsAffected()
	if err := tx.QueryRow(`SELECT COUNT(*) FROM conversation_activities WHERE conversation_id=$1 AND kind='user'`, convID).Scan(&remainingUserTurns); err != nil {
		return 0, 0, err
	}
	if _, err := tx.Exec(`UPDATE conversations SET updated_at=now() WHERE id=$1`, convID); err != nil {
		return 0, 0, err
	}
	return deleted, remainingUserTurns, tx.Commit()
}

// PopLastConversationTurnForRetry removes the most recent user message and any
// subsequent assistant/tool steps from convID, returning that user prompt text and
// how many prior user turns remain.
func (d *DB) PopLastConversationTurnForRetry(convID int64) (userMsg string, remainingUserTurnsBefore int, err error) {
	tx, err := d.Begin()
	if err != nil {
		return "", 0, err
	}
	defer tx.Rollback()

	var lastID int64
	err = tx.QueryRow(`
SELECT id, COALESCE(NULLIF(detail,''), summary, '')
FROM conversation_activities
WHERE conversation_id=$1 AND kind='user'
ORDER BY id DESC LIMIT 1`, convID).Scan(&lastID, &userMsg)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, errors.New("conversation has no user turn to retry")
	}
	if err != nil {
		return "", 0, err
	}
	if _, err := tx.Exec(`DELETE FROM conversation_activities WHERE conversation_id=$1 AND id >= $2`, convID, lastID); err != nil {
		return "", 0, err
	}
	if err := tx.QueryRow(`SELECT COUNT(*) FROM conversation_activities WHERE conversation_id=$1 AND kind='user'`, convID).Scan(&remainingUserTurnsBefore); err != nil {
		return "", 0, err
	}
	return userMsg, remainingUserTurnsBefore, tx.Commit()
}

// CreateFindingConversation opens a new chat thread linked to findingID (and an
// optional per-key context discriminator contextKey) following the same
// profile-locking transaction protocol as CreateConversationGated.
func (d *DB) CreateFindingConversation(agentKey, title string, llmProfileID *int64, targetGate bool, findingID int64, contextKey string) (*Conversation, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	c, err := insertConversation(tx, agentKey, title, targetGate, findingID, contextKey)
	if err != nil {
		return nil, err
	}
	if err := lockLLMProfileForReference(tx, llmProfileID); err != nil {
		return nil, err
	}
	if llmProfileID != nil {
		c, err = scanConv(tx.QueryRow(`UPDATE conversations SET llm_profile_id=$2
WHERE id=$1 RETURNING `+convCols, c.ID, llmProfileID))
		if err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &c, nil
}

// LinkConversationFinding attaches an already-created conversation to a finding
// (and an optional per-key context discriminator). Used by automated threads
// (e.g. loot_verifier jobs) that are created before the finding link is known,
// so they surface in the finding's chat list like retest conversations do.
func (d *DB) LinkConversationFinding(id, findingID int64, contextKey string) error {
	if id <= 0 || findingID <= 0 {
		return errors.New("link requires conversation and finding ids")
	}
	_, err := d.Exec(`UPDATE conversations SET finding_id=$2, finding_context_key=$3 WHERE id=$1`,
		id, findingID, strings.TrimSpace(contextKey))
	return err
}

// ReporterAgentKey identifies the automated weakness report writer agent.
const ReporterAgentKey = "reporter"

// FindLatestFindingConversation returns the most recently updated conversation
// linked to findingID and contextKey. When agentKey is empty, automated
// verification/reporting threads (retester, loot_verifier, reporter) are excluded.
func (d *DB) FindLatestFindingConversation(findingID int64, contextKey, agentKey string) (*Conversation, error) {
	if findingID <= 0 {
		return nil, nil
	}
	contextKey = strings.TrimSpace(contextKey)
	agentKey = strings.TrimSpace(agentKey)

	var row *sql.Row
	if agentKey != "" {
		row = d.QueryRow(`SELECT `+convCols+` FROM conversations
WHERE finding_id=$1 AND COALESCE(finding_context_key,'')=$2 AND agent_key=$3
ORDER BY updated_at DESC, id DESC LIMIT 1`, findingID, contextKey, agentKey)
	} else {
		row = d.QueryRow(`SELECT `+convCols+` FROM conversations
WHERE finding_id=$1 AND COALESCE(finding_context_key,'')=$2 AND agent_key NOT IN ($3, $4, $5)
ORDER BY updated_at DESC, id DESC LIMIT 1`, findingID, contextKey, FindingRetestAgentKey, LootVerifierAgentKey, ReporterAgentKey)
	}
	c, err := scanConv(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// ListFindingConversations returns recent conversations linked to findingID.
func (d *DB) ListFindingConversations(findingID int64, limit int) ([]*Conversation, error) {
	if findingID <= 0 {
		return []*Conversation{}, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := d.Query(`SELECT `+convCols+` FROM conversations
WHERE finding_id=$1
ORDER BY updated_at DESC, id DESC LIMIT $2`, findingID, limit)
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
