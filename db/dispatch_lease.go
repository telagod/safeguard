package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"sync"
	"time"
)

// A single panel process owns task admission in this database. Use a separate
// two-int advisory-lock namespace from the schema and test-suite locks.
const (
	dispatchClass        = 733774
	dispatchKey          = 81
	dispatchCheckTimeout = 2 * time.Second
)

var (
	ErrDispatchBusy = errors.New("task dispatch is already owned by another process")
	ErrDispatchLost = errors.New("task dispatch ownership could not be verified")
)

// DispatchLease pins one session until shutdown. A connection failure is
// final for this instance. It must never silently reconnect or reacquire.
type DispatchLease struct {
	mu       sync.Mutex
	conn     *sql.Conn
	pid      int
	epoch    int64
	lost     chan struct{}
	checking chan struct{}
}

// OpenForDispatch obtains exclusive ownership before schema changes, seeds
// or startup recovery. Bootstrapping a missing database must happen first.
func OpenForDispatch(ctx context.Context, dsn string) (*DB, *DispatchLease, error) {
	var lease *DispatchLease
	d, err := openGuarded(dsn, migrationsFS(), func(d *DB) (err error) {
		lease, err = d.AcquireDispatchLease(ctx)
		return err
	})
	if err != nil {
		if lease != nil {
			lease.Close()
		}
		return nil, nil, err
	}
	if err := lease.activate(ctx); err != nil {
		lease.Close()
		_ = d.Close()
		return nil, nil, err
	}
	d.dispatch = lease
	return d, lease, nil
}

func (d *DB) AcquireDispatchLease(ctx context.Context) (*DispatchLease, error) {
	ctx, cancel := context.WithTimeout(ctx, dispatchCheckTimeout)
	defer cancel()
	conn, err := d.Conn(ctx)
	if err != nil {
		return nil, err
	}
	lease := &DispatchLease{conn: conn, lost: make(chan struct{})}
	var held bool
	err = conn.QueryRowContext(ctx, `SELECT pg_backend_pid(), pg_try_advisory_lock($1::integer,$2::integer)`, dispatchClass, dispatchKey).Scan(&lease.pid, &held)
	if err != nil {
		// The server may have granted the lock just before cancellation.
		lease.Close()
		return nil, err
	}
	if !held {
		_ = conn.Close()
		return nil, ErrDispatchBusy
	}
	return lease, nil
}

func (l *DispatchLease) closeLocked(orderly bool) {
	if l.conn == nil {
		return
	}
	close(l.lost)
	if orderly && l.pid > 0 {
		// A TCP close can return before PostgreSQL notices EOF. On a
		// deliberate handoff wait for the original session to release its
		// own lock. A broken session must never be replaced to do this.
		ctx, cancel := context.WithTimeout(context.Background(), dispatchCheckTimeout)
		_, _ = l.conn.ExecContext(ctx, `SELECT pg_advisory_unlock($2::integer,$3::integer)
 WHERE pg_backend_pid()=$1 AND `+dispatchLockHeld, l.pid, dispatchClass, dispatchKey)
		cancel()
	}
	// Never put a session carrying an advisory lock back into the pool.
	// Dropping this one physical connection also releases a lock whose
	// acquisition or release response was lost.
	_ = l.conn.Raw(func(any) error { return driver.ErrBadConn })
	_ = l.conn.Close()
	l.conn = nil
}

func (l *DispatchLease) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closeLocked(true)
}

const dispatchLockHeld = `EXISTS (SELECT 1 FROM pg_locks
 WHERE locktype='advisory' AND database=(SELECT oid FROM pg_database WHERE datname=current_database())
 AND pid=$1 AND classid=$2::oid AND objid=$3::oid AND objsubid=2 AND mode='ExclusiveLock' AND granted)`

// activate is called on the original session after migrations, before exposing
// the pool. An interrupted prior process may still own a pooled transaction.
// Wait for that transaction, then fence every subsequent old-epoch write.
func (l *DispatchLease) activate(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	err := l.conn.QueryRowContext(ctx, `INSERT INTO dispatch_owner(singleton,epoch,backend_pid,acquired_at)
 SELECT TRUE,1,pg_backend_pid(),clock_timestamp()
 WHERE pg_backend_pid()=$1 AND `+dispatchLockHeld+`
 ON CONFLICT(singleton) DO UPDATE SET epoch=dispatch_owner.epoch+1,
 backend_pid=pg_backend_pid(),acquired_at=clock_timestamp() RETURNING epoch`,
		l.pid, dispatchClass, dispatchKey).Scan(&l.epoch)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDispatchLost
	}
	return err
}

// beginDispatchTx couples the ownership check to the protected transaction.
// A successor's activate cannot commit until this shared lock is released.
// Never acquire this lock after a job, receipt or task lock.
func (d *DB) beginDispatchTx(ctx context.Context) (*sql.Tx, error) {
	l := d.dispatch
	if l == nil {
		return d.BeginTx(ctx, nil)
	}
	select {
	case <-l.lost:
		return nil, ErrDispatchLost
	default:
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	check, cancel := context.WithTimeout(ctx, dispatchCheckTimeout)
	defer cancel()
	var epoch int64
	err = tx.QueryRowContext(check, `SELECT epoch FROM dispatch_owner
 WHERE singleton AND epoch=$4 AND backend_pid=$1 AND `+dispatchLockHeld+` FOR SHARE`,
		l.pid, dispatchClass, dispatchKey, l.epoch).Scan(&epoch)
	if err != nil {
		_ = tx.Rollback()
		if errors.Is(err, sql.ErrNoRows) {
			l.Close()
			return nil, ErrDispatchLost
		}
		return nil, err
	}
	return tx, nil
}

// Concurrent admission checks may share a live query. No success is cached
// between checks, and the database round trip is outside the state mutex.
func (l *DispatchLease) Check() error {
	l.mu.Lock()
	if l.conn == nil {
		l.mu.Unlock()
		return ErrDispatchLost
	}
	if inflight := l.checking; inflight != nil {
		l.mu.Unlock()
		select {
		case <-l.lost:
			return ErrDispatchLost
		case <-inflight:
			select {
			case <-l.lost:
				return ErrDispatchLost
			default:
				return nil
			}
		}
	}
	l.checking = make(chan struct{})
	conn := l.conn
	l.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), dispatchCheckTimeout)
	defer cancel()
	var held bool
	err := conn.QueryRowContext(ctx, `SELECT pg_backend_pid()=$1 AND `+dispatchLockHeld,
		l.pid, dispatchClass, dispatchKey).Scan(&held)
	l.mu.Lock()
	defer l.mu.Unlock()
	defer close(l.checking)
	l.checking = nil
	if err != nil || !held || l.conn == nil {
		l.closeLocked(false)
		return ErrDispatchLost
	}
	return nil
}

// Watch also detects loss while idle. Admission itself uses Check so it
// cannot rely on a successful check from a prior polling interval.
func (l *DispatchLease) Watch(ctx context.Context) error {
	tick := time.NewTicker(dispatchCheckTimeout)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-l.lost:
			if ctx.Err() != nil {
				return nil
			}
			return ErrDispatchLost
		case <-tick.C:
			if err := l.Check(); err != nil {
				return err
			}
		}
	}
}

// execDispatch is the single-statement form of beginDispatchTx. In particular
// a late progress or failure callback cannot modify a newly recovered job.
func (d *DB) execDispatch(query string, args ...any) (sql.Result, error) {
	if d.dispatch == nil {
		return d.Exec(query, args...)
	}
	tx, err := d.beginDispatchTx(context.Background())
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(query, args...)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return res, nil
}

// CommitTaskTransition holds the original dispatch epoch through commit.
// The callback performs only database writes and RETURNING reads on tx.
// Publish any in-memory lifecycle changes only after this method succeeds.
// Settling a previously admitted usage charge has its own revision fence.
func (d *DB) CommitTaskTransition(ctx context.Context, write func(*sql.Tx) error) error {
	tx, err := d.beginDispatchTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := write(tx); err != nil {
		return err
	}
	return tx.Commit()
}
