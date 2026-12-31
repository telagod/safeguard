package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

func newGroupHexID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// migrateGroupChats creates tables for multi-Bot group chats and cleans up
// redundant non-home side conversations of a bot that only exist from legacy
// reset/seed flows (leaving one default home conversation per bot plus group chats).
func (s *Store) migrateGroupChats(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS v2_chat_members (
			chat_id TEXT NOT NULL REFERENCES v2_chats(id) ON DELETE CASCADE,
			bot_id TEXT NOT NULL,
			joined_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			PRIMARY KEY (chat_id, bot_id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_chat_members_bot ON v2_chat_members(bot_id)`,
		`ALTER TABLE v2_runs ADD COLUMN IF NOT EXISTS origin_chat_id TEXT NOT NULL DEFAULT ''`,
	}
	for _, q := range stmts {
		if _, err := s.pool.Exec(ctx, q); err != nil {
			return fmt.Errorf("migrate group chats: %w", err)
		}
	}
	// Remove duplicate home chats for the same bot that are not its current home_chat_id:
	// close them so ListChatsByBot (closed_at IS NULL) only ever returns one default home chat.
	_, _ = s.pool.Exec(ctx, `
		UPDATE v2_chats c SET closed_at = now()
		WHERE c.kind = 'home' AND c.closed_at IS NULL
		  AND EXISTS (
			SELECT 1 FROM v2_chats c2
			JOIN v2_bots b ON b.home_chat_id = c2.id
			WHERE c.bot_id = b.id AND c2.id <> c.id
		  )`)
	_, _ = s.pool.Exec(ctx, `
		UPDATE v2_chats c SET bot_id = (SELECT b.id FROM v2_bots b WHERE b.home_chat_id = c.id)
		WHERE c.kind = 'home' AND (c.bot_id IS NULL OR c.bot_id = '')`)
	_, _ = s.pool.Exec(ctx, `
		UPDATE v2_chats c SET closed_at = now()
		WHERE c.kind = 'home' AND c.closed_at IS NULL AND EXISTS (
			SELECT 1 FROM v2_chats other
			WHERE other.kind = 'home' AND other.bot_id = c.bot_id AND other.closed_at IS NULL
			  AND other.created_at > c.created_at
		)`)
	// Close legacy non-home topic chats so each Bot has only one default conversation.
	_, _ = s.pool.Exec(ctx, `UPDATE v2_chats SET closed_at = now() WHERE kind = 'chat' AND closed_at IS NULL`)
	// Bind open Items that belong to Bots which are in exactly one group back to that group
	// when their chat_id currently points to a private home chat or is empty (created before group routing fix).
	_, _ = s.pool.Exec(ctx, `
		UPDATE v2_items i SET chat_id = sub.gid
		FROM (
			SELECT m.bot_id, MIN(c.id) AS gid
			FROM v2_chat_members m JOIN v2_chats c ON c.id = m.chat_id AND c.kind='group' AND c.closed_at IS NULL
			GROUP BY m.bot_id HAVING COUNT(*) = 1
		) sub
		WHERE i.bot_id = sub.bot_id AND i.closed_at IS NULL AND i.status IN ('planned','in_progress','waiting')
		  AND (i.chat_id = '' OR EXISTS (SELECT 1 FROM v2_chats pc WHERE pc.id = i.chat_id AND pc.kind <> 'group'))`)
	_, _ = s.pool.Exec(ctx, `
		UPDATE v2_runs r SET origin_chat_id = i.chat_id
		FROM v2_items i
		WHERE r.item_id = i.id AND i.chat_id IN (SELECT id FROM v2_chats WHERE kind='group' AND closed_at IS NULL)
		  AND r.origin_chat_id = '' AND r.status IN ('queued','running')`)

	// Upgrade unmodified legacy template souls to autonomy-enabled templates.
	s.refreshLegacyTemplateSouls(ctx)
	// Orphan home chat without any bot (legacy EnsureHomeChat placeholder): close it so it never appears as a separate conversation.
	_, _ = s.pool.Exec(ctx, `UPDATE v2_chats SET closed_at = now() WHERE kind = 'home' AND bot_id = '' AND closed_at IS NULL`)
	return nil
}

// CreateGroupChat creates a group chat with the given member bot IDs.
func (s *Store) CreateGroupChat(ctx context.Context, title string, botIDs []string) (*Chat, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		title = "Bot 群聊"
	}
	if len([]rune(title)) > 80 {
		title = string([]rune(title)[:80])
	}
	c := &Chat{
		ID:    "grp-" + newGroupHexID(),
		Kind:  "group",
		Title: title,
	}
	if err := s.CreateChat(ctx, c); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, bid := range botIDs {
		bid = strings.TrimSpace(bid)
		if bid == "" || seen[bid] {
			continue
		}
		seen[bid] = true
		if err := s.AddGroupMember(ctx, c.ID, bid); err != nil {
			return nil, err
		}
	}
	return c, nil
}

func (s *Store) AddGroupMember(ctx context.Context, chatID, botID string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO v2_chat_members (chat_id, bot_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, chatID, botID)
	return err
}

func (s *Store) RemoveGroupMember(ctx context.Context, chatID, botID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM v2_chat_members WHERE chat_id=$1 AND bot_id=$2`, chatID, botID)
	return err
}

func (s *Store) GroupMemberIDs(ctx context.Context, chatID string) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT bot_id FROM v2_chat_members WHERE chat_id=$1 ORDER BY joined_at ASC`, chatID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ListMyGroupChats returns group chats containing botID (or all open group chats when botID == "").
func (s *Store) ListGroupChats(ctx context.Context, botID string) ([]*Chat, error) {
	q := `SELECT ` + chatCols + ` FROM v2_chats WHERE kind='group' AND closed_at IS NULL`
	args := []any{}
	if botID != "" {
		q += ` AND id IN (SELECT chat_id FROM v2_chat_members WHERE bot_id=$1)`
		args = append(args, botID)
	}
	q += ` ORDER BY last_activity_at DESC LIMIT 100`
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return scanChats(rows)
}

// ListGroupChatsWithMembers returns open group chats and their member bot IDs in two queries (no N+1).
func (s *Store) ListGroupChatsWithMembers(ctx context.Context) ([]*Chat, map[string][]string, error) {
	chats, err := s.ListGroupChats(ctx, "")
	if err != nil {
		return nil, nil, err
	}
	members := map[string][]string{}
	rows, err := s.pool.Query(ctx, `SELECT cm.chat_id, cm.bot_id FROM v2_chat_members cm JOIN v2_chats c ON c.id=cm.chat_id WHERE c.kind='group' AND c.closed_at IS NULL ORDER BY cm.joined_at ASC`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid, bid string
		if err := rows.Scan(&cid, &bid); err != nil {
			return nil, nil, err
		}
		members[cid] = append(members[cid], bid)
	}
	return chats, members, rows.Err()
}

// AppendChatMessageRefs inserts a chat message with custom refs metadata (attachments, mentions, run refs).
func (s *Store) AppendChatMessageRefs(ctx context.Context, chatID, turnID, botID, role, author, text string, refs any) (*ChatMessage, error) {
	m := &ChatMessage{ChatID: chatID, TurnID: turnID, BotID: botID, Role: role, Author: author, Text: text}
	if refs != nil {
		b, err := marshalJSONB(refs)
		if err != nil {
			return nil, err
		}
		m.Refs = b
	}
	if err := s.AppendChatMessage(ctx, m); err != nil {
		return nil, err
	}
	return m, nil
}

func marshalJSONB(v any) ([]byte, error) {
	if b, ok := v.([]byte); ok {
		return b, nil
	}
	if rm, ok := v.(json.RawMessage); ok {
		return []byte(rm), nil
	}
	return json.Marshal(v)
}

var errChatNotGroup = errors.New("chat is not a group chat")

func (s *Store) IsGroupChat(ctx context.Context, chatID string) (*Chat, error) {
	c, err := s.GetChat(ctx, chatID)
	if err != nil {
		return nil, err
	}
	if c.Kind != "group" {
		return c, errChatNotGroup
	}
	return c, nil
}

var _ = pgx.ErrNoRows

// refreshLegacyTemplateSouls updates Bot soul prompts that still carry known legacy
// template marker phrases (leaving operator-customized souls untouched).
func (s *Store) refreshLegacyTemplateSouls(ctx context.Context) {
	// Prefix markers uniquely identifying official role template prompts (never touch custom/blank souls).
	legacyMarkers := map[string][]string{
		"chief":  {"你是【总管 Bot】", "你是【主对话 Bot】", "你是主对话 Agent", "理解主人意图：能直接回答的问题"},
		"recon":  {"你是【侦察 Bot】", "收到 Item 或 handoff 后，规划侦察任务"},
		"vuln":   {"你是【漏洞验证 Bot】", "收到 handoff 或 Item 后，用 launch_run"},
		"intel":  {"你是【情报与凭据 Bot】", "你是【情报 Bot】", "除非主人明确在对话里确认"},
		"report": {"你是【报告与复盘 Bot】", "汇总已确认战果与证据，生成结构化中文报告"},
	}
	rows, err := s.pool.Query(ctx, `SELECT id, role_template, soul FROM v2_bots`)
	if err != nil {
		return
	}
	type item struct{ id, role, soul string }
	var list []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.role, &it.soul); err == nil {
			list = append(list, it)
		}
	}
	rows.Close()
	for _, it := range list {
		t, ok := BotTemplateByName(it.role)
		if !ok {
			continue
		}
		markers, has := legacyMarkers[it.role]
		if !has {
			continue
		}
		matched := false
		for _, m := range markers {
			if strings.HasPrefix(strings.TrimSpace(it.soul), m) {
				matched = true
				break
			}
		}
		if matched && it.soul != t.Soul {
			_, _ = s.pool.Exec(ctx, `UPDATE v2_bots SET soul=$1, updated_at=now() WHERE id=$2`, t.Soul, it.id)
		}
	}
}

// LastTextsByChatBatch returns the 140-rune truncated last message text per chat
// in a single DISTINCT ON query (avoids per-group ListRecentChatMessages N+1).
func (s *Store) LastTextsByChatBatch(ctx context.Context, chatIDs []string) (map[string]string, error) {
	out := map[string]string{}
	if len(chatIDs) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT ON (chat_id) chat_id, left(text, 140) FROM v2_chat_messages WHERE chat_id = ANY($1) ORDER BY chat_id, id DESC`, chatIDs)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid, txt string
		if rows.Scan(&cid, &txt) == nil {
			out[cid] = txt
		}
	}
	return out, rows.Err()
}
