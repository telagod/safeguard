package server

import (
	"context"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/telagod/safeguard/db"
)

const (
	defaultDBRetentionDays    = 7
	dbMaintenanceInitialDelay = 2 * time.Minute
	dbMaintenanceInterval     = 6 * time.Hour
	secretRestoreInterval     = time.Hour
)

func resolveDBRetentionDuration() time.Duration {
	raw := strings.TrimSpace(os.Getenv("SAFEGUARD_DB_RETENTION_DAYS"))
	if raw == "" {
		return time.Duration(defaultDBRetentionDays) * 24 * time.Hour
	}
	days, err := strconv.Atoi(raw)
	if err != nil || days < 0 {
		return time.Duration(defaultDBRetentionDays) * 24 * time.Hour
	}
	if days == 0 {
		return 0
	}
	return time.Duration(days) * 24 * time.Hour
}

// pruneSettledInterceptPending removes historical non-pending intercept rows
// older than retention while preserving pending approvals and chat-bridge FK rows.
func pruneSettledInterceptPending(ctx context.Context, pg *db.DB, retention time.Duration) (int64, error) {
	if pg == nil || retention <= 0 {
		return 0, nil
	}
	secs := int64(retention.Seconds())
	if secs <= 0 {
		return 0, nil
	}
	res, err := pg.ExecContext(ctx, `
DELETE FROM intercept_pending
 WHERE status <> 'pending'
   AND COALESCE(decided_at, created_at) < now() - ($1 * interval '1 second')
   AND NOT EXISTS (
       SELECT 1 FROM chat_bridge_approvals a WHERE a.pending_id = intercept_pending.id
   )`, secs)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Server) startCustomDBMaintenance() {
	if s == nil || s.m == nil || s.m.pg == nil {
		return
	}
	retention := resolveDBRetentionDuration()
	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	pg := s.m.pg

	pruneOnce := func() {
		qctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		n, err := pruneSettledInterceptPending(qctx, pg, retention)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("[db-maint] prune intercept_pending failed: %v", err)
			}
			return
		}
		if n > 0 {
			log.Printf("[db-maint] pruned %d settled intercept_pending rows (retention=%v)", n, retention)
		}
	}
	// New findings keep arriving with abbreviated keys in agent prose; restore
	// them periodically so the display tables stay plaintext.
	restoreOnce := func() {
		if _, err := pg.RestoreMaskedSecrets(); err != nil && ctx.Err() == nil {
			log.Printf("[db-maint] restore masked secrets failed: %v", err)
		}
	}

	go func() {
		restoreTimer := time.NewTimer(dbMaintenanceInitialDelay)
		defer restoreTimer.Stop()
		var pruneTimer *time.Timer
		var pruneC <-chan time.Time
		if retention > 0 {
			pruneTimer = time.NewTimer(dbMaintenanceInitialDelay)
			defer pruneTimer.Stop()
			pruneC = pruneTimer.C
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-restoreTimer.C:
				restoreOnce()
				restoreTimer.Reset(secretRestoreInterval)
			case <-pruneC:
				pruneOnce()
				pruneTimer.Reset(dbMaintenanceInterval)
			}
		}
	}()
}
