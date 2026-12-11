package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"
)

const MaxTaskCollectionCount = 20

var (
	ErrTaskCollectionIDsInvalid = errors.New("invalid task collection ids")
	ErrTaskCollectionNotFound   = errors.New("task collection not found")
)

// Collection is a named, explicit-membership set of assets. Unlike a company
// (which groups assets by scope RULE with single global ownership via
// assets.company_id), a collection holds an explicit member list
// (asset_collection_members) and does not alter global company attribution.
// Produced by FOFA / Shodan / ScopeSentry sync or manual curation and usable
// as a task target via task_scope kind='collection'.
type Collection struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	Query       string    `json:"query"`
	Source      string    `json:"source"`
	MemberCount int       `json:"member_count"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// NormalizeTaskCollectionIDs validates IDs and removes duplicates while retaining
// the caller's first-seen order.
func NormalizeTaskCollectionIDs(ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	seen := make(map[int64]struct{}, min(len(ids), MaxTaskCollectionCount))
	normalized := make([]int64, 0, min(len(ids), MaxTaskCollectionCount))
	for _, id := range ids {
		if id <= 0 {
			return nil, fmt.Errorf("%w: collection id must be positive", ErrTaskCollectionIDsInvalid)
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		normalized = append(normalized, id)
		if len(normalized) > MaxTaskCollectionCount {
			return nil, fmt.Errorf("%w: got more than %d unique collections", ErrTaskCollectionIDsInvalid, MaxTaskCollectionCount)
		}
	}
	return normalized, nil
}

// UpsertCollection creates or updates a collection by normalized name (nkey),
// so re-running the same FOFA/Shodan/ScopeSentry query merges into the same collection.
func (d *DB) UpsertCollection(name, query, source string) (int64, error) {
	if source == "" {
		source = "manual"
	}
	nkey := companyNKey(name)
	if nkey == "" {
		return 0, fmt.Errorf("collection name must not be empty")
	}
	var id int64
	err := d.QueryRow(`
INSERT INTO asset_collections(name, nkey, query, source)
VALUES ($1, $2, $3, $4)
ON CONFLICT (nkey) DO UPDATE SET
    name = EXCLUDED.name,
    query = CASE WHEN EXCLUDED.query <> '' THEN EXCLUDED.query ELSE asset_collections.query END,
    source = CASE WHEN EXCLUDED.source <> '' THEN EXCLUDED.source ELSE asset_collections.source END,
    updated_at = now()
RETURNING id`, name, nkey, query, source).Scan(&id)
	return id, err
}

// AddCollectionMembers idempotently links assets to a collection. Non-existent
// asset IDs are skipped via JOIN against assets.
func (d *DB) AddCollectionMembers(collectionID int64, assetIDs []int64) error {
	if collectionID <= 0 || len(assetIDs) == 0 {
		return nil
	}
	_, err := d.Exec(`
INSERT INTO asset_collection_members(collection_id, asset_id)
SELECT $1, req.asset_id
FROM unnest($2::bigint[]) AS req(asset_id)
JOIN assets a ON a.id = req.asset_id
ON CONFLICT (collection_id, asset_id) DO NOTHING`, collectionID, assetIDs)
	if err == nil {
		_, _ = d.Exec(`UPDATE asset_collections SET updated_at = now() WHERE id = $1`, collectionID)
	}
	return err
}

// GetCollection retrieves a collection by ID.
func (d *DB) GetCollection(id int64) (*Collection, error) {
	if d == nil || id <= 0 {
		return nil, nil
	}
	var c Collection
	err := d.QueryRow(`
SELECT c.id, c.name, c.query, c.source,
       (SELECT count(*) FROM asset_collection_members m WHERE m.collection_id = c.id),
       c.created_at, c.updated_at
FROM asset_collections c
WHERE c.id = $1`, id).Scan(&c.ID, &c.Name, &c.Query, &c.Source, &c.MemberCount, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// GetCollectionByName retrieves a collection by normalized name (case/whitespace-insensitive).
func (d *DB) GetCollectionByName(name string) (*Collection, error) {
	if d == nil {
		return nil, nil
	}
	nkey := companyNKey(name)
	if nkey == "" {
		return nil, nil
	}
	var c Collection
	err := d.QueryRow(`
SELECT c.id, c.name, c.query, c.source,
       (SELECT count(*) FROM asset_collection_members m WHERE m.collection_id = c.id),
       c.created_at, c.updated_at
FROM asset_collections c
WHERE c.nkey = $1`, nkey).Scan(&c.ID, &c.Name, &c.Query, &c.Source, &c.MemberCount, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// ResolveCollection looks up a collection by numeric ID or normalized name.
func (d *DB) ResolveCollection(ref string) (*Collection, error) {
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil && id > 0 {
		return d.GetCollection(id)
	}
	return d.GetCollectionByName(ref)
}

// ListCollections returns all collections newest-updated first, with member counts.
func (d *DB) ListCollections() ([]Collection, error) {
	rows, err := d.Query(`
SELECT c.id, c.name, c.query, c.source,
       (SELECT count(*) FROM asset_collection_members m WHERE m.collection_id = c.id),
       c.created_at, c.updated_at
FROM asset_collections c
ORDER BY c.updated_at DESC, c.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Collection{}
	for rows.Next() {
		var c Collection
		if err := rows.Scan(&c.ID, &c.Name, &c.Query, &c.Source, &c.MemberCount, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// CollectionAssetIDs returns all member asset IDs of a collection in insertion order.
func (d *DB) CollectionAssetIDs(collectionID int64) ([]int64, error) {
	if d == nil || collectionID <= 0 {
		return nil, nil
	}
	rows, err := d.Query(`
SELECT asset_id FROM asset_collection_members
WHERE collection_id = $1
ORDER BY added_at ASC, asset_id ASC`, collectionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// DeleteCollection removes a collection; its members and any task_scope/egress rows
// referencing it are cascade-deleted.
func (d *DB) DeleteCollection(id int64) error {
	_, err := d.Exec(`DELETE FROM asset_collections WHERE id=$1`, id)
	return err
}
