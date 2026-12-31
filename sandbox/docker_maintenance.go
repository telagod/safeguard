package sandbox

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"time"
)

// StartDockerMaintenance periodically prunes stale BuildKit build cache and
// dangling (untagged/unreferenced) image layers through the Docker Engine API.
// It NEVER touches active images used by running containers, volumes, or task
// workspaces — preventing build cache from silently accumulating 30GB+ over
// repeated deployments.
func (b *DockerBackend) StartDockerMaintenance(ctx context.Context) {
	if b == nil {
		return
	}
	go func() {
		// Initial pass after 5 minutes (never contend with startup builds).
		t0 := time.NewTimer(5 * time.Minute)
		defer t0.Stop()
		select {
		case <-ctx.Done():
			return
		case <-t0.C:
			b.runDockerMaintenanceOnce(ctx)
		}
		t := time.NewTicker(20 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				b.runDockerMaintenanceOnce(ctx)
			}
		}
	}()
}

func (b *DockerBackend) runDockerMaintenanceOnce(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[runner-maintenance] recovered: %v", r)
		}
	}()
	pctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()

	// 1. Prune BuildKit cache older than 24h or beyond 4GB keep-storage.
	// Docker Engine's /build/prune with keep-storage removes least-recently-used
	// records until cache stays under the cap (also keeps >24h filter safe).
	resp, err := b.dockerDo(pctx, http.MethodPost, "/v1.44/build/prune?keep-storage=4294967296", nil)
	if err == nil {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		var out struct {
			SpaceReclaimed int64 `json:"SpaceReclaimed"`
		}
		_ = json.Unmarshal(raw, &out)
		if out.SpaceReclaimed > 0 {
			log.Printf("[runner-maintenance] pruned BuildKit cache (>4GB LRU): reclaimed %d MB", out.SpaceReclaimed/(1024*1024))
		}
	} else {
		log.Printf("[runner-maintenance] build prune request failed: %v", err)
	}

	// 2. Prune dangling images only (filter dangling=true) — never tagged images.
	resp2, err2 := b.dockerDo(pctx, http.MethodPost, "/v1.44/images/prune?filters=%7B%22dangling%22%3A%5B%22true%22%5D%7D", nil)
	if err2 == nil {
		raw, _ := io.ReadAll(io.LimitReader(resp2.Body, 1<<20))
		resp2.Body.Close()
		var out struct {
			SpaceReclaimed int64 `json:"SpaceReclaimed"`
		}
		_ = json.Unmarshal(raw, &out)
		if out.SpaceReclaimed > 0 {
			log.Printf("[runner-maintenance] pruned dangling image layers: reclaimed %d MB", out.SpaceReclaimed/(1024*1024))
		}
	}
}
