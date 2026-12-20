package sandbox

import (
	"context"
	"errors"
	"log"
	"math"
	"time"
)

const (
	taskVerifyTTL        = 30 * time.Second
	idleReapScanInterval = 60 * time.Second
)

var errExecContainerStale = errors.New("worker container not running")

func cpusToNano(cpus, def float64) int64 {
	if math.IsNaN(cpus) || math.IsInf(cpus, 0) || cpus <= 0 {
		cpus = def
	}
	return int64(math.Round(cpus * 1e9))
}

func (b *DockerBackend) workerNanoCPUs() int64 {
	if b == nil {
		return cpusToNano(DefaultWorkerCPUs, DefaultWorkerCPUs)
	}
	return cpusToNano(b.cfg.WorkerCPUs, DefaultWorkerCPUs)
}

func (b *DockerBackend) proxyNanoCPUs() int64 {
	if b == nil {
		return cpusToNano(DefaultProxyCPUs, DefaultProxyCPUs)
	}
	return cpusToNano(b.cfg.ProxyCPUs, DefaultProxyCPUs)
}

// StartIdleReaper periodically removes idle worker containers (preserving
// /workspace on disk) after WorkerIdleTimeout has elapsed with no active execs.
func (b *DockerBackend) StartIdleReaper(ctx context.Context) {
	b.startIdleReaper(ctx, nil)
}

func (b *DockerBackend) startIdleReaper(ctx context.Context, owner *ActiveRunner) {
	if b == nil || b.cfg.WorkerIdleTimeout <= 0 {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		ticker := time.NewTicker(idleReapScanInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				if owner != nil && !owner.beginWork() {
					return
				}
				b.reapIdleWorkersOnce(ctx, now)
				if owner != nil {
					owner.work.RUnlock()
				}
			}
		}
	}()
}

func (b *DockerBackend) reapIdleWorkersOnce(ctx context.Context, now time.Time) int {
	if b == nil || b.cfg.WorkerIdleTimeout <= 0 {
		return 0
	}
	b.mu.Lock()
	snapshot := make([]*taskContainers, 0, len(b.tasks))
	for _, tc := range b.tasks {
		if tc != nil {
			snapshot = append(snapshot, tc)
		}
	}
	b.mu.Unlock()

	reaped := 0
	for _, tc := range snapshot {
		if ctx.Err() != nil {
			break
		}
		if tc.activeExecs.Load() > 0 {
			continue
		}
		last := tc.lastExecAt.Load()
		if last == 0 || now.Sub(time.Unix(0, last)) < b.cfg.WorkerIdleTimeout {
			continue
		}
		if !tc.cleanupMu.TryLock() {
			continue
		}
		wid := tc.workerID
		if wid != "" && tc.activeExecs.Load() == 0 && len(tc.mcps) == 0 {
			last2 := tc.lastExecAt.Load()
			if last2 != 0 && now.Sub(time.Unix(0, last2)) >= b.cfg.WorkerIdleTimeout {
				cctx, cancel := cleanupContext(ctx)
				err := b.removeContainer(cctx, wid)
				cancel()
				if err != nil {
					log.Printf("[runner] idle reap task %s worker failed: %v", tc.taskID, err)
				} else {
					b.clearWorkerID(tc, wid)
					tc.verifiedAt = time.Time{}
					reaped++
					log.Printf("[runner] reaped idle worker container for task %s", tc.taskID)
				}
			}
		}
		tc.cleanupMu.Unlock()
	}
	return reaped
}
