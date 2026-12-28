package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

func newHexID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return hex.EncodeToString(b[:])
}

// --- Chats ---

// Chat is a persistent conversation with the main (concierge) agent.
type Chat struct {
	ID             string     `json:"id"`
	Kind           string     `json:"kind"` // home | chat
	Title          string     `json:"title"`
	ParentID       string     `json:"parent_id,omitempty"`
	ClosedAt       *time.Time `json:"closed_at,omitempty"`
	LastActivityAt time.Time  `json:"last_activity_at"`
	CreatedAt      time.Time  `json:"created_at"`
}

// ChatMessage is one persisted chat transcript entry for UI pagination.
type ChatMessage struct {
	ID        int64           `json:"id"`
	ChatID    string          `json:"chat_id"`
	TurnID    string          `json:"turn_id,omitempty"`
	Role      string          `json:"role"`   // user | assistant
	Author    string          `json:"author"` // operator | chat | supervisor
	Text      string          `json:"text"`
	ToolCalls json.RawMessage `json:"tool_calls"`
	Refs      json.RawMessage `json:"refs"`
	CreatedAt time.Time       `json:"created_at"`
}

const chatCols = `id, kind, title, parent_id, closed_at, last_activity_at, created_at`

func scanChat(row pgx.Row) (*Chat, error) {
	var c Chat
	if err := row.Scan(&c.ID, &c.Kind, &c.Title, &c.ParentID, &c.ClosedAt, &c.LastActivityAt, &c.CreatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &c, nil
}

func (s *Store) CreateChat(ctx context.Context, c *Chat) error {
	if c.Kind == "" {
		c.Kind = "chat"
	}
	if c.ID == "" {
		c.ID = newHexID()
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = time.Now().UTC()
	}
	c.LastActivityAt = c.CreatedAt
	_, err := s.pool.Exec(ctx, `INSERT INTO v2_chats (id, kind, title, parent_id, created_at, last_activity_at)
        VALUES ($1,$2,$3,$4,$5,$6)`, c.ID, c.Kind, c.Title, c.ParentID, c.CreatedAt, c.LastActivityAt)
	return err
}

func (s *Store) GetChat(ctx context.Context, id string) (*Chat, error) {
	return scanChat(s.pool.QueryRow(ctx, `SELECT `+chatCols+` FROM v2_chats WHERE id=$1`, id))
}

// EnsureHomeChat returns the default home chat, creating it on first use.
func (s *Store) EnsureHomeChat(ctx context.Context) (*Chat, error) {
	c, err := scanChat(s.pool.QueryRow(ctx, `SELECT `+chatCols+` FROM v2_chats WHERE kind='home' AND closed_at IS NULL ORDER BY created_at LIMIT 1`))
	if err == nil {
		return c, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	c = &Chat{ID: "home-" + newHexID()[:12], Kind: "home", Title: "Home Chat"}
	if err := s.CreateChat(ctx, c); err != nil {
		if c2, e2 := scanChat(s.pool.QueryRow(ctx, `SELECT `+chatCols+` FROM v2_chats WHERE kind='home' AND closed_at IS NULL ORDER BY created_at LIMIT 1`)); e2 == nil {
			return c2, nil
		}
		return nil, err
	}
	return c, nil
}

func (s *Store) ListChats(ctx context.Context, limit int) ([]*Chat, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `SELECT `+chatCols+` FROM v2_chats WHERE closed_at IS NULL ORDER BY last_activity_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Chat{}
	for rows.Next() {
		c, err := scanChat(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) TouchChat(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `UPDATE v2_chats SET last_activity_at=now() WHERE id=$1`, id)
	return err
}

func (s *Store) CloseChat(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `UPDATE v2_chats SET closed_at=now() WHERE id=$1 AND closed_at IS NULL`, id)
	return err
}

func (s *Store) AppendChatMessage(ctx context.Context, m *ChatMessage) error {
	if m.ToolCalls == nil || len(m.ToolCalls) == 0 {
		m.ToolCalls = json.RawMessage("[]")
	}
	if m.Refs == nil || len(m.Refs) == 0 {
		m.Refs = json.RawMessage("[]")
	}
	if m.Role == "" {
		m.Role = "assistant"
	}
	if m.Author == "" {
		m.Author = "chat"
	}
	if m.CreatedAt.IsZero() {
		m.CreatedAt = time.Now().UTC()
	}
	err := s.pool.QueryRow(ctx, `INSERT INTO v2_chat_messages (chat_id, turn_id, role, author, text, tool_calls, refs, created_at)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id, created_at`,
		m.ChatID, m.TurnID, m.Role, m.Author, m.Text, m.ToolCalls, m.Refs, m.CreatedAt).Scan(&m.ID, &m.CreatedAt)
	if err != nil {
		return err
	}
	_, _ = s.pool.Exec(ctx, `UPDATE v2_chats SET last_activity_at=now() WHERE id=$1`, m.ChatID)
	return nil
}

func scanChatMessages(rows pgx.Rows) ([]*ChatMessage, error) {
	defer rows.Close()
	out := []*ChatMessage{}
	for rows.Next() {
		var m ChatMessage
		if err := rows.Scan(&m.ID, &m.ChatID, &m.TurnID, &m.Role, &m.Author, &m.Text, &m.ToolCalls, &m.Refs, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, &m)
	}
	return out, rows.Err()
}

func (s *Store) ListChatMessages(ctx context.Context, chatID string, afterID int64, limit int) ([]*ChatMessage, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.pool.Query(ctx, `SELECT id, chat_id, turn_id, role, author, text, tool_calls, refs, created_at
        FROM v2_chat_messages WHERE chat_id=$1 AND id>$2 ORDER BY id ASC LIMIT $3`, chatID, afterID, limit)
	if err != nil {
		return nil, err
	}
	return scanChatMessages(rows)
}

// ListRecentChatMessages returns up to limit most recent messages in chronological order.
func (s *Store) ListRecentChatMessages(ctx context.Context, chatID string, limit int) ([]*ChatMessage, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `SELECT id, chat_id, turn_id, role, author, text, tool_calls, refs, created_at FROM (
        SELECT id, chat_id, turn_id, role, author, text, tool_calls, refs, created_at
        FROM v2_chat_messages WHERE chat_id=$1 ORDER BY id DESC LIMIT $2) sub ORDER BY id ASC`, chatID, limit)
	if err != nil {
		return nil, err
	}
	return scanChatMessages(rows)
}

// --- Items ---

const (
	ItemStatusPlanned    = "planned"
	ItemStatusInProgress = "in_progress"
	ItemStatusWaiting    = "waiting"
	ItemStatusNeedsYou   = "needs_you"
	ItemStatusDone       = "done"
	ItemStatusCanceled   = "canceled"
)

type ItemQuestion struct {
	Text          string          `json:"text"`
	Options       []string        `json:"options,omitempty"`
	Recommended   int             `json:"recommended,omitempty"` // 1-based option index
	Answer        string          `json:"answer,omitempty"`
	AnsweredBy    string          `json:"answered_by,omitempty"`
	Action        string          `json:"action,omitempty"`         // e.g. "launch_run" (executed by Supervisor on approval)
	ActionPayload json.RawMessage `json:"action_payload,omitempty"` // parameters for Action
}

type Item struct {
	ID             string       `json:"id"`
	Number         int64        `json:"number"`
	ChatID         string       `json:"chat_id,omitempty"`
	Title          string       `json:"title"`
	DoneMeans      string       `json:"done_means,omitempty"`
	Status         string       `json:"status"`
	Kind           string       `json:"kind"` // goal | decision
	Question       ItemQuestion `json:"question"`
	Links          []string     `json:"links"`
	Origin         string       `json:"origin"`
	Note           string       `json:"note,omitempty"`
	Version        int          `json:"version"`
	LastActivityAt time.Time    `json:"last_activity_at"`
	CreatedAt      time.Time    `json:"created_at"`
	ClosedAt       *time.Time   `json:"closed_at,omitempty"`
}

type ItemEvent struct {
	ID        int64     `json:"id"`
	ItemID    string    `json:"item_id"`
	Kind      string    `json:"kind"`
	Actor     string    `json:"actor"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

const itemCols = `id, number, chat_id, title, done_means, status, kind, question, links, origin, note, version, last_activity_at, created_at, closed_at`

func scanItem(row pgx.Row) (*Item, error) {
	var it Item
	var qJSON, linksJSON []byte
	err := row.Scan(&it.ID, &it.Number, &it.ChatID, &it.Title, &it.DoneMeans, &it.Status, &it.Kind, &qJSON, &linksJSON, &it.Origin, &it.Note, &it.Version, &it.LastActivityAt, &it.CreatedAt, &it.ClosedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	_ = json.Unmarshal(qJSON, &it.Question)
	_ = json.Unmarshal(linksJSON, &it.Links)
	if it.Links == nil {
		it.Links = []string{}
	}
	return &it, nil
}

func validItemStatus(s string) bool {
	switch s {
	case ItemStatusPlanned, ItemStatusInProgress, ItemStatusWaiting, ItemStatusNeedsYou, ItemStatusDone, ItemStatusCanceled:
		return true
	}
	return false
}

func (s *Store) CreateItem(ctx context.Context, it *Item) error {
	if it.ID == "" {
		it.ID = newHexID()
	}
	if it.Kind == "" {
		it.Kind = "goal"
	}
	if it.Status == "" {
		if it.Kind == "decision" {
			it.Status = ItemStatusNeedsYou
		} else {
			it.Status = ItemStatusPlanned
		}
	}
	if !validItemStatus(it.Status) {
		return fmt.Errorf("invalid item status %q", it.Status)
	}
	if it.Origin == "" {
		it.Origin = "operator"
	}
	if it.Version <= 0 {
		it.Version = 1
	}
	qJSON, _ := json.Marshal(it.Question)
	links := it.Links
	if links == nil {
		links = []string{}
	}
	linksJSON, _ := json.Marshal(links)
	_, err := s.pool.Exec(ctx, `INSERT INTO v2_item_events (item_id, kind, actor, body)
        SELECT $1, 'made', $2, $3 FROM (SELECT 1) t`, "pending", "", "")
	_ = err // written after INSERT below with real item id
	return s.pool.QueryRow(ctx, `INSERT INTO v2_items
        (id, chat_id, title, done_means, status, kind, question, links, origin, note, version)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING number, created_at, last_activity_at`,
		it.ID, it.ChatID, it.Title, it.DoneMeans, it.Status, it.Kind, qJSON, linksJSON, it.Origin, it.Note, it.Version).Scan(&it.Number, &it.CreatedAt, &it.LastActivityAt)
}

// GetItem accepts an internal ID or numeric item number ("12" or "#12").
func (s *Store) GetItem(ctx context.Context, ref string) (*Item, error) {
	n, err := strconv.ParseInt(trimHash(ref), 10, 64)
	if err == nil && n > 0 {
		return scanItem(s.pool.QueryRow(ctx, `SELECT `+itemCols+` FROM v2_items WHERE number=$1`, n))
	}
	return scanItem(s.pool.QueryRow(ctx, `SELECT `+itemCols+` FROM v2_items WHERE id=$1`, ref))
}

func trimHash(s string) string {
	if len(s) > 1 && s[0] == '#' {
		return s[1:]
	}
	return s
}

func (s *Store) ListItems(ctx context.Context, status string, limit int) ([]*Item, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	base := `SELECT ` + itemCols + ` FROM v2_items `
	var (
		rows pgx.Rows
		err  error
	)
	switch {
	case status == "open":
		rows, err = s.pool.Query(ctx, base+`WHERE status IN ('planned','in_progress','waiting','needs_you') ORDER BY CASE status WHEN 'needs_you' THEN 0 ELSE 1 END, last_activity_at DESC LIMIT $1`, limit)
	case status != "":
		rows, err = s.pool.Query(ctx, base+`WHERE status=$1 ORDER BY last_activity_at DESC LIMIT $2`, status, limit)
	default:
		rows, err = s.pool.Query(ctx, base+`ORDER BY last_activity_at DESC LIMIT $1`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Item{}
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// UpdateItem applies status/question/note/links changes and bumps version.
func (s *Store) UpdateItem(ctx context.Context, id, status string, question *ItemQuestion, note string, addLinks []string, actor string) (*Item, error) {
	cur, err := s.GetItem(ctx, id)
	if err != nil {
		return nil, err
	}
	if status != "" && !validItemStatus(status) {
		return nil, fmt.Errorf("invalid item status %q", status)
	}
	if status != "" {
		cur.Status = status
	}
	if question != nil {
		cur.Question = *question
	}
	if note != "" {
		cur.Note = note
	}
	for _, l := range addLinks {
		found := false
		for _, ex := range cur.Links {
			if ex == l {
				found = true
				break
			}
		}
		if !found {
			cur.Links = append(cur.Links, l)
		}
	}
	var closedAt *time.Time
	if cur.Status == ItemStatusDone || cur.Status == ItemStatusCanceled {
		now := time.Now().UTC()
		if cur.ClosedAt != nil {
			now = *cur.ClosedAt
		}
		closedAt = &now
	}
	qJSON, _ := json.Marshal(cur.Question)
	linksJSON, _ := json.Marshal(cur.Links)
	if actor == "" {
		actor = "operator"
	}
	_, err = s.pool.Exec(ctx, `UPDATE v2_items SET status=$2, question=$3, note=$4, links=$5, version=version+1, last_activity_at=now(), closed_at=$6 WHERE id=$1`,
		cur.ID, cur.Status, qJSON, cur.Note, linksJSON, closedAt)
	if err != nil {
		return nil, err
	}
	body := cur.Status
	if cur.Question.Answer != "" {
		body = cur.Question.Answer
	}
	_, _ = s.pool.Exec(ctx, `INSERT INTO v2_item_events (item_id, kind, actor, body) VALUES ($1,'status',$2,$3)`, cur.ID, actor, body)
	return s.GetItem(ctx, cur.ID)
}

func (s *Store) ListItemEvents(ctx context.Context, itemID string, limit int) ([]ItemEvent, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `SELECT id, item_id, kind, actor, body, created_at FROM v2_item_events WHERE item_id=$1 ORDER BY id DESC LIMIT $2`, itemID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ItemEvent{}
	for rows.Next() {
		var e ItemEvent
		if err := rows.Scan(&e.ID, &e.ItemID, &e.Kind, &e.Actor, &e.Body, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// --- Agent memory ---

type AgentMemory struct {
	ID        int64     `json:"id"`
	Agent     string    `json:"agent"`
	Fact      string    `json:"fact"`
	Source    string    `json:"source"`
	CreatedAt time.Time `json:"created_at"`
}

func (s *Store) AddMemory(ctx context.Context, agent, fact, source string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO v2_agent_memory (agent, fact, source) VALUES ($1,$2,$3)`, agent, fact, source)
	return err
}

func (s *Store) ListMemories(ctx context.Context, agent string, limit int) ([]AgentMemory, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `SELECT id, agent, fact, source, created_at FROM v2_agent_memory WHERE agent=$1 ORDER BY id DESC LIMIT $2`, agent, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AgentMemory{}
	for rows.Next() {
		var m AgentMemory
		if err := rows.Scan(&m.ID, &m.Agent, &m.Fact, &m.Source, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// --- Wakeups ---

const (
	WakeStatusPending = "pending"
	WakeStatusClaimed = "claimed"
	WakeStatusDone    = "done"
	WakeStatusFailed  = "failed"
)

type Wakeup struct {
	ID        int64           `json:"id"`
	Agent     string          `json:"agent"`
	Kind      string          `json:"kind"`
	DedupeKey string          `json:"dedupe_key,omitempty"`
	Payload   json.RawMessage `json:"payload"`
	Status    string          `json:"status"`
	RunAt     time.Time       `json:"run_at"`
	ClaimedAt *time.Time      `json:"claimed_at,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
	DoneAt    *time.Time      `json:"done_at,omitempty"`
}

func (s *Store) EnqueueWakeup(ctx context.Context, w *Wakeup) error {
	if w.Agent == "" {
		w.Agent = "supervisor"
	}
	if w.Status == "" {
		w.Status = WakeStatusPending
	}
	if len(w.Payload) == 0 {
		w.Payload = json.RawMessage("{}")
	}
	return s.pool.QueryRow(ctx, `INSERT INTO v2_wakeups (agent, kind, dedupe_key, payload, status, run_at)
        VALUES ($1,$2,$3,$4,$5,COALESCE($6::timestamptz, now())) RETURNING id, run_at, created_at`,
		w.Agent, w.Kind, w.DedupeKey, w.Payload, w.Status, w.RunAt).Scan(&w.ID, &w.RunAt, &w.CreatedAt)
}

// ClaimDueWakeups atomically claims up to limit pending rows whose run_at <= now.
func (s *Store) ClaimDueWakeups(ctx context.Context, agent string, limit int) ([]Wakeup, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.pool.Query(ctx, `UPDATE v2_wakeups SET status='claimed', claimed_at=now()
        WHERE id IN (SELECT id FROM v2_wakeups WHERE agent=$1 AND status='pending' AND run_at <= now() ORDER BY run_at, id LIMIT $2 FOR UPDATE SKIP LOCKED)
        RETURNING id, agent, kind, dedupe_key, payload, status, run_at, claimed_at, created_at, done_at`, agent, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Wakeup{}
	for rows.Next() {
		var w Wakeup
		if err := rows.Scan(&w.ID, &w.Agent, &w.Kind, &w.DedupeKey, &w.Payload, &w.Status, &w.RunAt, &w.ClaimedAt, &w.CreatedAt, &w.DoneAt); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) CompleteWakeup(ctx context.Context, id int64, failed bool) error {
	st := WakeStatusDone
	if failed {
		st = WakeStatusFailed
	}
	_, err := s.pool.Exec(ctx, `UPDATE v2_wakeups SET status=$2, done_at=now() WHERE id=$1`, id, st)
	return err
}

// RequeueStaleWakeups returns rows claimed for longer than maxAge back to pending (crash recovery).
func (s *Store) RequeueStaleWakeups(ctx context.Context, maxAge time.Duration) (int64, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE v2_wakeups SET status='pending', claimed_at=NULL WHERE status='claimed' AND claimed_at < now() - ($1::bigint * interval '1 second')`, int64(maxAge.Seconds()))
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s *Store) CountPendingWakeups(ctx context.Context, agent string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM v2_wakeups WHERE agent=$1 AND status IN ('pending','claimed')`, agent).Scan(&n)
	return n, err
}

func (s *Store) ListRecentWakeups(ctx context.Context, limit int) ([]Wakeup, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.pool.Query(ctx, `SELECT id, agent, kind, dedupe_key, payload, status, run_at, claimed_at, created_at, done_at FROM v2_wakeups ORDER BY id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Wakeup{}
	for rows.Next() {
		var w Wakeup
		if err := rows.Scan(&w.ID, &w.Agent, &w.Kind, &w.DedupeKey, &w.Payload, &w.Status, &w.RunAt, &w.ClaimedAt, &w.CreatedAt, &w.DoneAt); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}
