package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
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
	BotID          string     `json:"bot_id,omitempty"`
	ClosedAt       *time.Time `json:"closed_at,omitempty"`
	LastActivityAt time.Time  `json:"last_activity_at"`
	CreatedAt      time.Time  `json:"created_at"`
}

// ChatMessage is one persisted chat transcript entry for UI pagination.
type ChatMessage struct {
	ID        int64           `json:"id"`
	ChatID    string          `json:"chat_id"`
	TurnID    string          `json:"turn_id,omitempty"`
	BotID     string          `json:"bot_id,omitempty"`
	Role      string          `json:"role"`   // user | assistant
	Author    string          `json:"author"` // operator | bot | chat | supervisor (legacy)
	Text      string          `json:"text"`
	ToolCalls json.RawMessage `json:"tool_calls"`
	Refs      json.RawMessage `json:"refs"`
	CreatedAt time.Time       `json:"created_at"`
}

const chatCols = `id, kind, title, parent_id, bot_id, closed_at, last_activity_at, created_at`

func scanChat(row pgx.Row) (*Chat, error) {
	var c Chat
	if err := row.Scan(&c.ID, &c.Kind, &c.Title, &c.ParentID, &c.BotID, &c.ClosedAt, &c.LastActivityAt, &c.CreatedAt); err != nil {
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
	_, err := s.pool.Exec(ctx, `INSERT INTO v2_chats (id, kind, title, parent_id, bot_id, created_at, last_activity_at)
        VALUES ($1,$2,$3,$4,$5,$6,$7)`, c.ID, c.Kind, c.Title, c.ParentID, c.BotID, c.CreatedAt, c.LastActivityAt)
	return err
}

func (s *Store) GetChat(ctx context.Context, id string) (*Chat, error) {
	return scanChat(s.pool.QueryRow(ctx, `SELECT `+chatCols+` FROM v2_chats WHERE id=$1`, id))
}

// EnsureHomeChatForBot returns a bot's home chat (botID="" returns the legacy/unassigned home chat).
func (s *Store) EnsureHomeChatForBot(ctx context.Context, botID string) (*Chat, error) {
	c, err := scanChat(s.pool.QueryRow(ctx, `SELECT `+chatCols+` FROM v2_chats WHERE kind='home' AND bot_id=$1 AND closed_at IS NULL ORDER BY created_at LIMIT 1`, botID))
	if err == nil {
		return c, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	c = &Chat{ID: "home-" + newHexID()[:12], Kind: "home", BotID: botID, Title: "Home Chat"}
	if botID != "" {
		if b, berr := s.GetBot(ctx, botID); berr == nil {
			c.Title = b.Title + " 的对话"
		}
	}
	if err := s.CreateChat(ctx, c); err != nil {
		if c2, e2 := scanChat(s.pool.QueryRow(ctx, `SELECT `+chatCols+` FROM v2_chats WHERE kind='home' AND bot_id=$1 AND closed_at IS NULL ORDER BY created_at LIMIT 1`, botID)); e2 == nil {
			return c2, nil
		}
		return nil, err
	}
	return c, nil
}

// EnsureHomeChat returns the default home chat, creating it on first use.
func (s *Store) EnsureHomeChat(ctx context.Context) (*Chat, error) {
	c, err := scanChat(s.pool.QueryRow(ctx, `SELECT `+chatCols+` FROM v2_chats WHERE kind='home' AND bot_id='' AND closed_at IS NULL ORDER BY created_at LIMIT 1`))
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
	return scanChats(rows)
}

// ListChatsByBot lists non-closed chats belonging to a bot.
func (s *Store) ListChatsByBot(ctx context.Context, botID string) ([]*Chat, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+chatCols+` FROM v2_chats WHERE closed_at IS NULL AND bot_id=$1 ORDER BY CASE WHEN kind='home' THEN 0 ELSE 1 END, last_activity_at DESC LIMIT 50`, botID)
	if err != nil {
		return nil, err
	}
	return scanChats(rows)
}

func scanChats(rows pgx.Rows) ([]*Chat, error) {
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
	if m.Author == "chat" || m.Author == "supervisor" {
		m.Author = "bot"
	}
	err := s.pool.QueryRow(ctx, `INSERT INTO v2_chat_messages (chat_id, turn_id, bot_id, role, author, text, tool_calls, refs, created_at)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id, created_at`,
		m.ChatID, m.TurnID, m.BotID, m.Role, m.Author, m.Text, m.ToolCalls, m.Refs, m.CreatedAt).Scan(&m.ID, &m.CreatedAt)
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
		if err := rows.Scan(&m.ID, &m.ChatID, &m.TurnID, &m.BotID, &m.Role, &m.Author, &m.Text, &m.ToolCalls, &m.Refs, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, &m)
	}
	return out, rows.Err()
}

func (s *Store) ListChatMessages(ctx context.Context, chatID string, afterID int64, limit int) ([]*ChatMessage, error) {
	msgs, _, err := s.ListChatMessagesPage(ctx, chatID, 0, afterID, limit)
	return msgs, err
}

// ListChatMessagesPage pages chat history newest-first (returned in chronological order).
// - beforeID > 0: returns messages with id < beforeID (older page for "load earlier").
// - afterID > 0: returns messages with id > afterID (incremental sync).
// - both 0: returns the LATEST `limit` messages so entering a chat lands on newest messages.
func (s *Store) ListChatMessagesPage(ctx context.Context, chatID string, beforeID, afterID int64, limit int) ([]*ChatMessage, bool, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var rows pgx.Rows
	var err error
	if beforeID > 0 {
		rows, err = s.pool.Query(ctx, `SELECT id, chat_id, turn_id, bot_id, role, author, text, tool_calls, refs, created_at FROM (
            SELECT id, chat_id, turn_id, bot_id, role, author, text, tool_calls, refs, created_at
            FROM v2_chat_messages WHERE chat_id=$1 AND id<$2 ORDER BY id DESC LIMIT $3) sub ORDER BY id ASC`, chatID, beforeID, limit)
	} else if afterID > 0 {
		rows, err = s.pool.Query(ctx, `SELECT id, chat_id, turn_id, bot_id, role, author, text, tool_calls, refs, created_at
            FROM v2_chat_messages WHERE chat_id=$1 AND id>$2 ORDER BY id ASC LIMIT $3`, chatID, afterID, limit)
	} else {
		rows, err = s.pool.Query(ctx, `SELECT id, chat_id, turn_id, bot_id, role, author, text, tool_calls, refs, created_at FROM (
            SELECT id, chat_id, turn_id, bot_id, role, author, text, tool_calls, refs, created_at
            FROM v2_chat_messages WHERE chat_id=$1 ORDER BY id DESC LIMIT $2) sub ORDER BY id ASC`, chatID, limit)
	}
	if err != nil {
		return nil, false, err
	}
	msgs, err := scanChatMessages(rows)
	if err != nil {
		return nil, false, err
	}
	hasMore := false
	if beforeID > 0 || (beforeID == 0 && afterID == 0) {
		// Peek existence of one older message before the oldest returned id.
		var oldest int64
		if len(msgs) > 0 {
			oldest = msgs[0].ID
		}
		if oldest > 0 {
			var one int
			_ = s.pool.QueryRow(ctx, `SELECT 1 FROM v2_chat_messages WHERE chat_id=$1 AND id<$2 LIMIT 1`, chatID, oldest).Scan(&one)
			hasMore = one == 1
		}
	}
	return msgs, hasMore, nil
}

// ListRecentChatMessages returns up to limit most recent messages in chronological order.
func (s *Store) ListRecentChatMessages(ctx context.Context, chatID string, limit int) ([]*ChatMessage, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `SELECT id, chat_id, turn_id, bot_id, role, author, text, tool_calls, refs, created_at FROM (
        SELECT id, chat_id, turn_id, bot_id, role, author, text, tool_calls, refs, created_at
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
	BotID          string       `json:"bot_id,omitempty"`     // owning bot responsible for this item
	OriginBot      string       `json:"origin_bot,omitempty"` // bot that proposed/handed off this item
	HandoffCount   int          `json:"handoff_count"`        // anti-loop handoff counter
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

const itemCols = `id, number, chat_id, title, done_means, status, kind, question, links, origin, bot_id, origin_bot, handoff_count, note, version, last_activity_at, created_at, closed_at`

func scanItem(row pgx.Row) (*Item, error) {
	var it Item
	var qJSON, linksJSON []byte
	err := row.Scan(&it.ID, &it.Number, &it.ChatID, &it.Title, &it.DoneMeans, &it.Status, &it.Kind, &qJSON, &linksJSON, &it.Origin, &it.BotID, &it.OriginBot, &it.HandoffCount, &it.Note, &it.Version, &it.LastActivityAt, &it.CreatedAt, &it.ClosedAt)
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
	if err := s.pool.QueryRow(ctx, `INSERT INTO v2_items
        (id, chat_id, title, done_means, status, kind, question, links, origin, bot_id, origin_bot, note, version)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) RETURNING number, created_at, last_activity_at`,
		it.ID, it.ChatID, it.Title, it.DoneMeans, it.Status, it.Kind, qJSON, linksJSON, it.Origin, it.BotID, it.OriginBot, it.Note, it.Version).Scan(&it.Number, &it.CreatedAt, &it.LastActivityAt); err != nil {
		return err
	}
	_, _ = s.pool.Exec(ctx, `INSERT INTO v2_item_events (item_id, kind, actor, body) VALUES ($1,'made',$2,'created')`, it.ID, it.Origin)
	return nil
}

// IncrementItemHandoff bumps handoff_count and returns the new value.
func (s *Store) IncrementItemHandoff(ctx context.Context, id string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `UPDATE v2_items SET handoff_count=handoff_count+1, last_activity_at=now() WHERE id=$1 RETURNING handoff_count`, id).Scan(&n)
	return n, err
}

// ResetItemHandoffCount clears the handoff counter after the breaker converges.
func (s *Store) ResetItemHandoffCount(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `UPDATE v2_items SET handoff_count=0, last_activity_at=now() WHERE id=$1`, id)
	return err
}

// SetItemBot updates the owning bot of an item.
func (s *Store) SetItemBot(ctx context.Context, id, botID string) error {
	_, err := s.pool.Exec(ctx, `UPDATE v2_items SET bot_id=$2, last_activity_at=now() WHERE id=$1`, id, botID)
	return err
}

// ListItemsByBot lists items owned by a bot.
func (s *Store) ListItemsByBot(ctx context.Context, botID string, limit int) ([]*Item, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `SELECT `+itemCols+` FROM v2_items WHERE bot_id=$1 ORDER BY last_activity_at DESC LIMIT $2`, botID, limit)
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
	return s.ListItemsFiltered(ctx, status, "", limit)
}

// ListItemsFiltered lists items by status ("open" for non-terminal) and optional botID.
func (s *Store) ListItemsFiltered(ctx context.Context, status, botID string, limit int) ([]*Item, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	cond := ""
	args := []any{}
	argIdx := 1
	if botID != "" {
		cond += fmt.Sprintf("bot_id=$%d AND ", argIdx)
		args = append(args, botID)
		argIdx++
	}
	var q string
	switch {
	case status == "open":
		q = fmt.Sprintf("SELECT %s FROM v2_items WHERE %s status IN ('planned','in_progress','waiting','needs_you') ORDER BY CASE status WHEN 'needs_you' THEN 0 ELSE 1 END, last_activity_at DESC LIMIT $%d", itemCols, cond, argIdx)
	case status != "":
		args = append(args, status)
		q = fmt.Sprintf("SELECT %s FROM v2_items WHERE %s status=$%d ORDER BY last_activity_at DESC LIMIT $%d", itemCols, cond, argIdx, argIdx+1)
	default:
		q = fmt.Sprintf("SELECT %s FROM v2_items WHERE %s true ORDER BY last_activity_at DESC LIMIT $%d", itemCols, cond, argIdx)
	}
	args = append(args, limit)
	rows, err := s.pool.Query(ctx, q, args...)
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

// SearchMemories finds long-term memory facts across ALL agents whose text matches
// any whitespace-separated keyword (simple ILIKE matching, no external index).
// This backs the cross-bot knowledge retrieval tool.
func (s *Store) SearchMemories(ctx context.Context, keywords []string, limit int) ([]AgentMemory, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	args := []any{}
	cond := ""
	for _, k := range keywords {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		if strings.ContainsAny(k, "%_") {
			// keep wildcards literal so a keyword can never broaden the match
			k = strings.NewReplacer("%", "\\%", "_", "\\_").Replace(k)
		}
		if cond != "" {
			cond += " OR "
		}
		cond += fmt.Sprintf("fact ILIKE $%d", len(args)+1)
		args = append(args, "%"+k+"%")
	}
	if cond == "" {
		return []AgentMemory{}, nil
	}
	args = append(args, limit)
	rows, err := s.pool.Query(ctx, fmt.Sprintf(
		`SELECT id, agent, fact, source, created_at FROM v2_agent_memory WHERE (%s) ORDER BY id DESC LIMIT $%d`, cond, len(args)), args...)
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

// StaleOpenItem is an open goal item that has not changed for at least staleFor.
type StaleOpenItem struct {
	*Item
	IdleMinutes int
}

// ListStaleOpenItems returns non-terminal goal items whose last activity is older
// than staleFor. needs_you items are included only when the owner has not answered
// (they are waiting on the human, so the patrol must not nag the bot about them
// forever — callers filter or treat them differently).
func (s *Store) ListStaleOpenItems(ctx context.Context, staleFor time.Duration, limit int) ([]StaleOpenItem, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `SELECT `+itemCols+`,
            GREATEST(0, FLOOR(EXTRACT(EPOCH FROM (now() - last_activity_at)) / 60))::int
        FROM v2_items
        WHERE status IN ('planned','in_progress','waiting')
          AND last_activity_at < now() - ($1::bigint * interval '1 second')
        ORDER BY last_activity_at ASC LIMIT $2`, int64(staleFor.Seconds()), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StaleOpenItem{}
	for rows.Next() {
		it := &Item{}
		var qJSON, linksJSON []byte
		var idle int
		if err := rows.Scan(&it.ID, &it.Number, &it.ChatID, &it.Title, &it.DoneMeans, &it.Status, &it.Kind,
			&qJSON, &linksJSON, &it.Origin, &it.BotID, &it.OriginBot, &it.HandoffCount, &it.Note, &it.Version,
			&it.LastActivityAt, &it.CreatedAt, &it.ClosedAt, &idle); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(qJSON, &it.Question)
		_ = json.Unmarshal(linksJSON, &it.Links)
		if it.Links == nil {
			it.Links = []string{}
		}
		out = append(out, StaleOpenItem{Item: it, IdleMinutes: idle})
	}
	return out, rows.Err()
}

// ProfilePerf is one model profile's historical performance for a given purpose prefix.
type ProfilePerf struct {
	ProfileID  int64
	Calls      int64
	OKCalls    int64
	AvgLatency float64 // ms, successful calls only
}

// ProfilePerfSince aggregates v2_llm_usage per profile for calls whose purpose
// starts with purposePrefix (e.g. "bot:" or a specific bot id), over the last days.
func (s *Store) ProfilePerfSince(ctx context.Context, purposePrefix string, days int) ([]ProfilePerf, error) {
	if days <= 0 {
		days = 7
	}
	rows, err := s.pool.Query(ctx, `SELECT profile_id,
            COUNT(*) AS calls,
            COUNT(*) FILTER (WHERE status = 'ok') AS ok_calls,
            COALESCE(AVG(latency_ms) FILTER (WHERE status = 'ok'), 0) AS avg_latency
        FROM v2_llm_usage
        WHERE profile_id > 0 AND purpose LIKE $1 AND created_at >= now() - make_interval(days => $2)
        GROUP BY profile_id`, purposePrefix+"%", days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProfilePerf{}
	for rows.Next() {
		var p ProfilePerf
		if err := rows.Scan(&p.ProfileID, &p.Calls, &p.OKCalls, &p.AvgLatency); err != nil {
			return nil, err
		}
		out = append(out, p)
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
	Attempts  int             `json:"attempts"`
}

// EnqueueWakeup inserts a wakeup. When DedupeKey is non-empty, the partial unique
// index (agent, dedupe_key) guarantees at-most-one wakeup per key across concurrent
// producers and restarts: if the key already exists (pending, claimed, done or
// failed), no duplicate row is created and created=false is returned. An existing
// still-pending row additionally merges payload without resetting run_at.
func (s *Store) EnqueueWakeup(ctx context.Context, w *Wakeup) (bool, error) {
	if w.Agent == "" {
		w.Agent = "supervisor"
	}
	if w.Status == "" {
		w.Status = WakeStatusPending
	}
	if len(w.Payload) == 0 {
		w.Payload = json.RawMessage("{}")
	}
	if w.RunAt.IsZero() {
		w.RunAt = time.Now().UTC()
	}
	if w.DedupeKey == "" {
		err := s.pool.QueryRow(ctx, `INSERT INTO v2_wakeups (agent, kind, dedupe_key, payload, status, run_at)
            VALUES ($1,$2,$3,$4,$5,COALESCE($6::timestamptz, now())) RETURNING id, run_at, created_at`,
			w.Agent, w.Kind, w.DedupeKey, w.Payload, w.Status, w.RunAt).Scan(&w.ID, &w.RunAt, &w.CreatedAt)
		return err == nil, err
	}
	// Pure DO NOTHING in a CTE: never updates existing rows (so claimed/done rows
	// are never disturbed), and falls back to selecting the winning existing row
	// so RETURNING semantics are preserved without xid binary scanning.
	var created bool
	err := s.pool.QueryRow(ctx, `WITH ins AS (
            INSERT INTO v2_wakeups (agent, kind, dedupe_key, payload, status, run_at)
            VALUES ($1,$2,$3,$4,$5,COALESCE($6::timestamptz, now()))
            ON CONFLICT (agent, dedupe_key) WHERE dedupe_key <> '' DO NOTHING
            RETURNING id, run_at, created_at
        )
        SELECT id, run_at, created_at, true FROM ins
        UNION ALL
        SELECT id, run_at, created_at, false FROM v2_wakeups WHERE agent=$1 AND dedupe_key=$3
        LIMIT 1`,
		w.Agent, w.Kind, w.DedupeKey, w.Payload, w.Status, w.RunAt).Scan(&w.ID, &w.RunAt, &w.CreatedAt, &created)
	if err != nil && errors.Is(err, pgx.ErrNoRows) {
		// Under READ COMMITTED the statement snapshot cannot see a row a concurrent
		// producer inserted milliseconds ago (ON CONFLICT DO NOTHING skipped ours),
		// so re-read the winning row in a fresh statement.
		err = s.pool.QueryRow(ctx, `SELECT id, run_at, created_at FROM v2_wakeups WHERE agent=$1 AND dedupe_key=$2 LIMIT 1`,
			w.Agent, w.DedupeKey).Scan(&w.ID, &w.RunAt, &w.CreatedAt)
		return false, err
	}
	return err == nil && created, err
}

// ClaimDueWakeups atomically claims up to limit pending rows whose run_at <= now.
func (s *Store) ClaimDueWakeups(ctx context.Context, agent string, limit int) ([]Wakeup, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.pool.Query(ctx, `UPDATE v2_wakeups SET status='claimed', claimed_at=now()
        WHERE id IN (SELECT id FROM v2_wakeups WHERE agent=$1 AND status='pending' AND run_at <= now() ORDER BY run_at, id LIMIT $2 FOR UPDATE SKIP LOCKED)
        RETURNING id, agent, kind, dedupe_key, payload, status, run_at, claimed_at, created_at, done_at, attempts`, agent, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Wakeup{}
	for rows.Next() {
		var w Wakeup
		if err := rows.Scan(&w.ID, &w.Agent, &w.Kind, &w.DedupeKey, &w.Payload, &w.Status, &w.RunAt, &w.ClaimedAt, &w.CreatedAt, &w.DoneAt, &w.Attempts); err != nil {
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

// RequeueWakeupIDs immediately releases specific claimed rows back to pending
// (e.g. bot disabled mid-drain) without waiting for stale-claim timeout.
func (s *Store) RequeueWakeupIDs(ctx context.Context, ids []int64) (int64, error) {
	return s.RequeueWakeupIDsAfter(ctx, ids, 0)
}

// RequeueWakeupIDsAfter releases specific claimed rows back to pending scheduled
// at now()+delay, without incrementing attempts (used for budget pauses where
// deferred events must survive until the user raises budget or UTC day rolls over).
func (s *Store) RequeueWakeupIDsAfter(ctx context.Context, ids []int64, delay time.Duration) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	tag, err := s.pool.Exec(ctx, `UPDATE v2_wakeups SET status='pending', claimed_at=NULL,
        run_at = now() + ($2::bigint * interval '1 second')
        WHERE status='claimed' AND id = ANY($1::bigint[])`, ids, int64(delay.Seconds()))
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// RetryWakeupIDs requeues claimed wakeup rows after a transient error with
// exponential-free fixed backoff (run_at = now()+delay) and increments attempts.
// Rows that have already reached maxAttempts are marked failed and returned as
// exhaustedIDs so callers can record bot.last_error and audit trail.
func (s *Store) RetryWakeupIDs(ctx context.Context, ids []int64, delay time.Duration, maxAttempts int) (exhaustedIDs []int64, err error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if maxAttempts <= 0 {
		maxAttempts = 3
	}
	rows, err := s.pool.Query(ctx, `SELECT id FROM v2_wakeups WHERE status='claimed' AND id = ANY($1::bigint[]) AND attempts >= $2 FOR UPDATE`, ids, maxAttempts)
	if err != nil {
		return nil, err
	}
	exhaustedIDs = []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		exhaustedIDs = append(exhaustedIDs, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(exhaustedIDs) > 0 {
		if _, err := s.pool.Exec(ctx, `UPDATE v2_wakeups SET status='failed', done_at=now(), claimed_at=NULL WHERE id = ANY($1::bigint[])`, exhaustedIDs); err != nil {
			return nil, err
		}
	}
	if _, err := s.pool.Exec(ctx, `UPDATE v2_wakeups SET status='pending', claimed_at=NULL, attempts=attempts+1,
        run_at = now() + ($2::bigint * interval '1 second')
        WHERE status='claimed' AND id = ANY($1::bigint[])`, ids, int64(delay.Seconds())); err != nil {
		return nil, err
	}
	return exhaustedIDs, nil
}

// LatestPatrolWakeup returns the newest patrol wakeup timestamp for one item.
func (s *Store) LatestPatrolWakeup(ctx context.Context, agentKey, itemID string) (time.Time, int, bool, error) {
	var ts time.Time
	var attempts int
	err := s.pool.QueryRow(ctx, `SELECT created_at, attempts FROM v2_wakeups
        WHERE agent=$1 AND kind='patrol_tick' AND dedupe_key LIKE $2
        ORDER BY id DESC LIMIT 1`, agentKey, "patrol:"+itemID+":%").Scan(&ts, &attempts)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return time.Time{}, 0, false, nil
		}
		return time.Time{}, 0, false, err
	}
	return ts, attempts, true, nil
}

// CountPatrolWakesSince counts patrol wakeups enqueued for one item since the
// given time (normally the item's last_activity_at). The patrol uses it to ramp
// a per-item backoff so a stuck item is not re-woken on every tick.
func (s *Store) CountPatrolWakesSince(ctx context.Context, agentKey, itemID string, since time.Time) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM v2_wakeups
        WHERE agent=$1 AND kind='patrol_tick' AND dedupe_key LIKE $2 AND created_at >= $3`,
		agentKey, "patrol:"+itemID+":%", since).Scan(&n)
	return n, err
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
	rows, err := s.pool.Query(ctx, `SELECT id, agent, kind, dedupe_key, payload, status, run_at, claimed_at, created_at, done_at, attempts FROM v2_wakeups ORDER BY id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Wakeup{}
	for rows.Next() {
		var w Wakeup
		if err := rows.Scan(&w.ID, &w.Agent, &w.Kind, &w.DedupeKey, &w.Payload, &w.Status, &w.RunAt, &w.ClaimedAt, &w.CreatedAt, &w.DoneAt, &w.Attempts); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// ListItemsByNumbers batch-fetches items by their numeric Item number (used by
// /api/items?ids=1,2,3 so the UI never downloads the whole items list for badges).
func (s *Store) ListItemsByNumbers(ctx context.Context, nums []int64) ([]*Item, error) {
	if len(nums) == 0 {
		return []*Item{}, nil
	}
	if len(nums) > 200 {
		nums = nums[:200]
	}
	rows, err := s.pool.Query(ctx, `SELECT `+itemCols+` FROM v2_items WHERE number = ANY($1) ORDER BY number DESC`, nums)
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

// ProfilePerfRecent aggregates v2_llm_usage for the recent window (e.g. last 6h
// or 1h) so auto model selection and health-aware chain ordering react to
// outage spikes instead of averaging over 14 days.
func (s *Store) ProfilePerfRecent(ctx context.Context, purposePrefix string, window time.Duration) ([]ProfilePerf, error) {
	if window <= 0 {
		window = 6 * time.Hour
	}
	rows, err := s.pool.Query(ctx, `SELECT profile_id,
            COUNT(*) AS calls,
            COUNT(*) FILTER (WHERE status = 'ok') AS ok_calls,
            COALESCE(AVG(latency_ms) FILTER (WHERE status = 'ok'), 0) AS avg_latency
        FROM v2_llm_usage
        WHERE profile_id > 0 AND purpose LIKE $1 AND created_at >= now() - $2::interval
        GROUP BY profile_id`, purposePrefix+"%", fmt.Sprintf("%d seconds", int(window.Seconds())))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProfilePerf{}
	for rows.Next() {
		var p ProfilePerf
		if err := rows.Scan(&p.ProfileID, &p.Calls, &p.OKCalls, &p.AvgLatency); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ListFailedWakeupsSince returns permanently-failed wakeups for an agent since ts
// so the bot can surface lost lifecycle/message events instead of silently losing them.
func (s *Store) ListFailedWakeupsSince(ctx context.Context, agent string, since time.Time) ([]Wakeup, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, agent, kind, dedupe_key, payload, status, run_at, claimed_at, created_at, done_at, attempts
        FROM v2_wakeups WHERE agent=$1 AND status='failed' AND created_at >= $2 ORDER BY id DESC LIMIT 20`, agent, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Wakeup{}
	for rows.Next() {
		var w Wakeup
		if err := rows.Scan(&w.ID, &w.Agent, &w.Kind, &w.DedupeKey, &w.Payload, &w.Status, &w.RunAt, &w.ClaimedAt, &w.CreatedAt, &w.DoneAt, &w.Attempts); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// LastEventTimesByRuns returns the most recent v2_events timestamp per run for
// the given run ids (drives the "stagnant" hint on list cards and bot context).
func (s *Store) LastEventTimesByRuns(ctx context.Context, ids []string) (map[string]time.Time, error) {
	out := map[string]time.Time{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT run_id, max(created_at) FROM v2_events WHERE run_id = ANY($1) AND kind IN ('loot','verify','hypothesis','hypothesis_new','hypothesis_closed','hypothesis_done','deep_cycle','claim') GROUP BY run_id`, ids)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var ts time.Time
		if rows.Scan(&id, &ts) == nil {
			out[id] = ts
		}
	}
	return out, rows.Err()
}

// RequeueStaleWakeupsExcept releases stale claimed wakeups except those belonging
// to agents currently executing in-process turns (so long turns are not re-run).
func (s *Store) RequeueStaleWakeupsExcept(ctx context.Context, maxAge time.Duration, excludeAgents []string) (int64, error) {
	if len(excludeAgents) > 0 {
		tag, err := s.pool.Exec(ctx, `UPDATE v2_wakeups SET status='pending', claimed_at=NULL WHERE status='claimed' AND claimed_at < now() - ($1::bigint * interval '1 second') AND NOT (agent = ANY($2))`, int64(maxAge.Seconds()), excludeAgents)
		if err != nil {
			return 0, err
		}
		return tag.RowsAffected(), nil
	}
	return s.RequeueStaleWakeups(ctx, maxAge)
}
