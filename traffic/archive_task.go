package traffic

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"strconv"
	"strings"
)

// The v3 traffic section belongs to exactly one task. Keep nullable columns
// and byte slices intact, including binary messages and complete rewrite traces.
type archiveMessage struct {
	Seq         int64   `json:"seq"`
	TS          int64   `json:"ts"`
	Direction   string  `json:"direction"`
	Kind        int     `json:"kind"`
	Event       string  `json:"event"`
	EventID     string  `json:"event_id"`
	Retry       int64   `json:"retry"`
	Size        int64   `json:"size"`
	Payload     []byte  `json:"payload"`
	PayloadBlob *string `json:"payload_blob"`
	Truncated   int     `json:"truncated"`
}

type archiveTrace struct {
	Seq          int64   `json:"seq"`
	Phase        string  `json:"phase"`
	Source       string  `json:"source_kind"`
	RuleID       *int64  `json:"rule_id"`
	HookID       *int64  `json:"hook_id"`
	HookVersion  *int64  `json:"hook_version"`
	RuleSnapshot *string `json:"rule_snapshot"`
	Action       *string `json:"action"`
	Field        *string `json:"field"`
	Outcome      string  `json:"outcome"`
	Reason       string  `json:"reason"`
	BeforeHash   *string `json:"before_hash"`
	AfterHash    *string `json:"after_hash"`
	AfterInline  []byte  `json:"after_inline"`
	AfterBlob    *string `json:"after_blob"`
}

// TaskArchiveReceipt is created only by a successful export. Its immutable
// per-exchange digests bind cleanup to the rows actually copied into the package.
type TaskArchiveReceipt struct {
	store   *Traffic
	owner   string
	digests map[string][sha256.Size]byte
	files   map[string]string
}

func (r *TaskArchiveReceipt) Count() int64 {
	if r == nil {
		return 0
	}
	return int64(len(r.digests))
}

func (r *TaskArchiveReceipt) FileChecksums() map[string]string {
	if r == nil {
		return nil
	}
	return maps.Clone(r.files)
}

// ExportTaskArchive intentionally does not consult hosts. Shared-proxy data
// without explicit ownership stays in the global traffic store.
func (t *Traffic) ExportTaskArchive(taskID int64, dir string) (_ *TaskArchiveReceipt, err error) {
	if taskID <= 0 || t == nil {
		return nil, errors.New("task traffic export requires a task and a traffic store")
	}
	w, err := newArchiveWriter(dir, archiveVersionV3)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, w.abort()) }()
	t.wmu.Lock()
	defer t.wmu.Unlock()
	tx, err := t.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	owner := strconv.FormatInt(taskID, 10)
	receipt := &TaskArchiveReceipt{store: t, owner: owner, digests: make(map[string][sha256.Size]byte), files: make(map[string]string)}
	rows, err := tx.Query(archiveExchangeSelect+`WHERE e.task_id=? ORDER BY e.ts,e.id`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var encoder exchangeEncoder
	for rows.Next() {
		item, err := scanArchiveExchange(rows)
		if err != nil {
			return nil, fmt.Errorf("snapshot traffic exchange: %w", err)
		}
		if _, seen := receipt.digests[item.ID]; seen || item.TaskID != owner {
			return nil, errors.New("task traffic archive has a duplicate id or conflicting owner")
		}
		if t.activeStreams[item.ID] > 0 {
			return nil, fmt.Errorf("traffic stream %s is active, retry archive after completion", item.ID)
		}
		if err := w.next(); err != nil {
			return nil, err
		}
		digest, err := encoder.write(tx, item, w.out)
		if err != nil {
			return nil, fmt.Errorf("encode task traffic: %w", err)
		}
		receipt.digests[item.ID] = digest
		for hash := range encoder.blobs {
			if err := w.reference(hash); err != nil {
				return nil, err
			}
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if err := w.finish(t, receipt); err != nil {
		return nil, err
	}
	return receipt, nil
}

// StageDeleteTaskArchive holds the writer lock through the PostgreSQL commit.
// There are no legacy host-tree moves to recover: an interrupted SQLite
// transaction leaves only extra hot copies, which import handles idempotently.
func (t *Traffic) StageDeleteTaskArchive(taskID int64, receipt *TaskArchiveReceipt) (*HostDeleteStage, error) {
	if t == nil || taskID <= 0 || receipt == nil || receipt.store != t || receipt.owner != strconv.FormatInt(taskID, 10) {
		return nil, errors.New("traffic archive receipt does not match the task")
	}
	t.wmu.Lock()
	tx, err := t.db.Begin()
	if err != nil {
		t.wmu.Unlock()
		return nil, err
	}
	stage := &HostDeleteStage{traffic: t, tx: tx, archiveBlobs: make(map[string]struct{})}
	check := archiveCleanup{stage: stage, receipt: receipt}
	ids := make([]string, 0, archiveCleanupBatch)
	for id := range receipt.digests {
		if t.activeStreams[id] > 0 {
			continue
		}
		ids = append(ids, id)
		if len(ids) == cap(ids) {
			if err := check.batch(ids); err != nil {
				return nil, errors.Join(err, stage.rollbackLocked())
			}
			ids = ids[:0]
		}
	}
	if err := check.batch(ids); err != nil {
		return nil, errors.Join(err, stage.rollbackLocked())
	}
	return stage, nil
}

// Bound SQL parameter counts and keep an indexed lookup for each ID.
// All batches remain in one transaction, including the final partial batch.
const archiveCleanupBatch = 128

type archiveCleanup struct {
	stage   *HostDeleteStage
	receipt *TaskArchiveReceipt
	encoder exchangeEncoder
	bodies  archiveBlobs
}

func (c *archiveCleanup) batch(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	args := make([]any, 1, len(ids)+1)
	args[0] = c.receipt.owner
	for _, id := range ids {
		args = append(args, id)
	}
	marks := "?" + strings.Repeat(",?", len(ids)-1)
	rows, err := c.stage.tx.Query(archiveExchangeSelect+`WHERE e.task_id=? AND e.id IN (`+marks+`)`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	matched := make([]any, 1, len(args))
	matched[0] = c.receipt.owner
	read := 0
	for rows.Next() {
		item, err := scanArchiveExchange(rows)
		if err != nil {
			return err
		}
		read++
		expected, known := c.receipt.digests[item.ID]
		if !known || item.TaskID != c.receipt.owner {
			return errors.New("task traffic ownership changed during packaging")
		}
		digest, err := c.encoder.write(c.stage.tx, item, nil)
		if err != nil {
			return err
		}
		if digest != expected {
			continue
		}
		for hash := range c.encoder.blobs {
			if _, checked := c.stage.archiveBlobs[hash]; checked {
				continue
			}
			path, err := c.stage.traffic.blobPath(hash)
			if err != nil {
				return err
			}
			if err := c.bodies.copyChecked(path, hash, nil); err != nil {
				return fmt.Errorf("traffic blob changed during packaging: %w", err)
			}
			c.stage.archiveBlobs[hash] = struct{}{}
		}
		matched = append(matched, item.ID)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	if read != len(ids) {
		return errors.New("traffic exchange disappeared or changed owner, retry archive")
	}
	if len(matched) == 1 {
		return nil
	}
	marks = "?" + strings.Repeat(",?", len(matched)-2)
	n, err := c.stage.traffic.deleteWhere(c.stage.tx, `task_id=? AND id IN (`+marks+`)`, matched...)
	if err != nil {
		return err
	}
	if n != int64(len(matched)-1) {
		return errors.New("traffic changed during archive cleanup")
	}
	c.stage.deleted += n
	return nil
}

// ImportTaskArchive accepts only a v3 traffic section associated with the
// outer task manifest. Legacy host exports never acquire task attribution.
func (t *Traffic) ImportTaskArchive(dir string, taskID, expected int64) (int64, error) {
	if taskID <= 0 || expected < 0 {
		return 0, errors.New("invalid traffic archive task or count")
	}
	return t.importArchive(dir, strconv.FormatInt(taskID, 10), expected, true)
}

// Compare the fields present in the original legacy format. More detailed
// local provenance is retained when the archived subset is identical.
func verifyLegacyExchange(tx *sql.Tx, item ArchiveExchange, version int) error {
	row, err := scanArchiveExchange(tx.QueryRow(archiveExchangeSelect+`WHERE e.id=? AND e.task_id=''`, item.ID))
	if err != nil {
		return fmt.Errorf("legacy traffic exchange %s cannot be verified against the live record", item.ID)
	}
	live := row.ArchiveExchange
	if version == archiveVersionV2 {
		rows, err := tx.Query(`SELECT DISTINCT rule_id FROM exchange_rewrites WHERE exchange_id=? AND outcome='applied'`, item.ID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var ruleID sql.NullInt64
			if err := rows.Scan(&ruleID); err != nil {
				rows.Close()
				return err
			}
			live.Rewritten = true
			if ruleID.Valid {
				live.RewriteRuleIDs = append(live.RewriteRuleIDs, ruleID.Int64)
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		live.RewriteRuleIDs = normalizeArchiveRuleIDs(live.RewriteRuleIDs)
		item.RewriteRuleIDs = normalizeArchiveRuleIDs(item.RewriteRuleIDs)
	}
	if !reflect.DeepEqual(live, item) {
		return fmt.Errorf("legacy traffic exchange %s conflicts with the live record, retain the archive", item.ID)
	}
	return nil
}
