package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"weak"
)

const (
	metricsMaxContainers    = 64
	metricsStatsConcurrency = 8
	metricsPerContainerWait = 3 * time.Second
	metricsHostInfoWait     = 2 * time.Second
	metricsHostInfoTTL      = 10 * time.Minute
)

// ContainerMetric holds live resource usage for one runner-managed container.
type ContainerMetric struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	TaskID     string  `json:"task_id,omitempty"`
	Component  string  `json:"component,omitempty"`
	State      string  `json:"state"`
	CPUPercent float64 `json:"cpu_percent"`
	MemBytes   uint64  `json:"mem_bytes"`
	MemLimit   uint64  `json:"mem_limit"`
	MemPercent float64 `json:"mem_percent"`
	PIDs       uint64  `json:"pids"`
}

// RunnerMetrics summarizes host docker capacity and live managed container metrics.
type RunnerMetrics struct {
	OK                bool              `json:"ok"`
	Docker            bool              `json:"docker"`
	Version           string            `json:"version,omitempty"`
	TimestampUnix     int64             `json:"timestamp_unix"`
	HostCPUCores      int               `json:"host_cpu_cores,omitempty"`
	HostMemTotalBytes uint64            `json:"host_mem_total_bytes,omitempty"`
	WorkerMemoryMB    int64             `json:"worker_memory_mb,omitempty"`
	ManagedContainers int               `json:"managed_containers"`
	RunningWorkers    int               `json:"running_workers"`
	RunningProxies    int               `json:"running_proxies"`
	TotalCPUPercent   float64           `json:"total_cpu_percent"`
	TotalMemBytes     uint64            `json:"total_mem_bytes"`
	Containers        []ContainerMetric `json:"containers"`
}

// MetricsBackend is optionally implemented by Backends that support live container telemetry.
type MetricsBackend interface {
	Metrics(ctx context.Context) (RunnerMetrics, error)
}

type dockerCPUSample struct {
	total  uint64
	system uint64
}

type dockerCPUHistory struct {
	mu      sync.Mutex
	samples map[string]dockerCPUSample
	info    dockerInfoPayload
	infoAt  time.Time
}

var (
	dockerCPUHistoryMu sync.Mutex
	dockerCPUHistories = map[weak.Pointer[DockerBackend]]*dockerCPUHistory{}
)

func cpuHistoryForBackend(b *DockerBackend) *dockerCPUHistory {
	wp := weak.Make(b)
	dockerCPUHistoryMu.Lock()
	defer dockerCPUHistoryMu.Unlock()
	if h := dockerCPUHistories[wp]; h != nil {
		return h
	}
	h := &dockerCPUHistory{samples: map[string]dockerCPUSample{}}
	dockerCPUHistories[wp] = h
	runtime.AddCleanup(b, func(key weak.Pointer[DockerBackend]) {
		dockerCPUHistoryMu.Lock()
		delete(dockerCPUHistories, key)
		dockerCPUHistoryMu.Unlock()
	}, wp)
	return h
}

func (h *dockerCPUHistory) get(id string) (dockerCPUSample, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.samples[id]
	return s, ok
}

func (h *dockerCPUHistory) updateAndPrune(updates map[string]dockerCPUSample, activeIDs map[string]struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id := range h.samples {
		if _, ok := activeIDs[id]; !ok {
			delete(h.samples, id)
		}
	}
	for id, s := range updates {
		h.samples[id] = s
	}
}

type dockerInfoPayload struct {
	NCPU     int    `json:"NCPU"`
	MemTotal uint64 `json:"MemTotal"`
}

type dockerContainerListItem struct {
	ID     string            `json:"Id"`
	Names  []string          `json:"Names"`
	Labels map[string]string `json:"Labels"`
	State  string            `json:"State"`
}

type dockerStatsPayload struct {
	PIDsStats struct {
		Current uint64 `json:"current"`
	} `json:"pids_stats"`
	CPUStats struct {
		CPUUsage struct {
			TotalUsage  uint64   `json:"total_usage"`
			PercpuUsage []uint64 `json:"percpu_usage"`
		} `json:"cpu_usage"`
		SystemCPUUsage uint64 `json:"system_cpu_usage"`
		OnlineCPUs     uint32 `json:"online_cpus"`
	} `json:"cpu_stats"`
	PreCPUStats struct {
		CPUUsage struct {
			TotalUsage uint64 `json:"total_usage"`
		} `json:"cpu_usage"`
		SystemCPUUsage uint64 `json:"system_cpu_usage"`
	} `json:"precpu_stats"`
	MemoryStats struct {
		Usage uint64 `json:"usage"`
		Limit uint64 `json:"limit"`
		Stats struct {
			InactiveFile *uint64 `json:"inactive_file"`
			Cache        *uint64 `json:"cache"`
		} `json:"stats"`
	} `json:"memory_stats"`
}

func roundMetric2(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	return math.Round(v*100) / 100
}

func computeDockerMemoryUsage(stats dockerStatsPayload) (memBytes uint64, memLimit uint64, memPct float64) {
	usage := stats.MemoryStats.Usage
	memLimit = stats.MemoryStats.Limit
	var reclaimable uint64
	switch {
	case stats.MemoryStats.Stats.InactiveFile != nil:
		reclaimable = *stats.MemoryStats.Stats.InactiveFile
	case stats.MemoryStats.Stats.Cache != nil:
		reclaimable = *stats.MemoryStats.Stats.Cache
	}
	if usage > reclaimable {
		memBytes = usage - reclaimable
	}
	if memLimit > 0 {
		memPct = roundMetric2((float64(memBytes) / float64(memLimit)) * 100.0)
	}
	return memBytes, memLimit, memPct
}

func computeDockerCPUPercent(stats dockerStatsPayload, prev *dockerCPUSample, fallbackCPUs int) float64 {
	curTotal := stats.CPUStats.CPUUsage.TotalUsage
	curSys := stats.CPUStats.SystemCPUUsage
	if curSys == 0 {
		return 0
	}
	var prevTotal, prevSys uint64
	hasPrev := false
	if stats.PreCPUStats.SystemCPUUsage > 0 &&
		curSys > stats.PreCPUStats.SystemCPUUsage &&
		curTotal >= stats.PreCPUStats.CPUUsage.TotalUsage {
		prevTotal = stats.PreCPUStats.CPUUsage.TotalUsage
		prevSys = stats.PreCPUStats.SystemCPUUsage
		hasPrev = true
	} else if prev != nil && prev.system > 0 && curSys > prev.system && curTotal >= prev.total {
		prevTotal = prev.total
		prevSys = prev.system
		hasPrev = true
	}
	if !hasPrev {
		return 0
	}
	deltaCPU := float64(curTotal - prevTotal)
	deltaSys := float64(curSys - prevSys)
	if deltaSys <= 0 || deltaCPU <= 0 {
		return 0
	}
	onlineCPUs := int(stats.CPUStats.OnlineCPUs)
	if onlineCPUs <= 0 {
		onlineCPUs = len(stats.CPUStats.CPUUsage.PercpuUsage)
	}
	if onlineCPUs <= 0 {
		onlineCPUs = fallbackCPUs
	}
	if onlineCPUs <= 0 {
		onlineCPUs = 1
	}
	return roundMetric2((deltaCPU / deltaSys) * float64(onlineCPUs) * 100.0)
}

func shortContainerID(id string) string {
	id = strings.TrimSpace(id)
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func containerDisplayName(c dockerContainerListItem) string {
	for _, n := range c.Names {
		trimmed := strings.TrimPrefix(strings.TrimSpace(n), "/")
		if trimmed != "" {
			return trimmed
		}
	}
	return shortContainerID(c.ID)
}

func (b *DockerBackend) fetchDockerInfoCached(ctx context.Context) dockerInfoPayload {
	hist := cpuHistoryForBackend(b)
	hist.mu.Lock()
	if !hist.infoAt.IsZero() && time.Since(hist.infoAt) < metricsHostInfoTTL && (hist.info.NCPU > 0 || hist.info.MemTotal > 0) {
		info := hist.info
		hist.mu.Unlock()
		return info
	}
	hist.mu.Unlock()

	info := b.fetchDockerInfo(ctx)
	if info.NCPU > 0 || info.MemTotal > 0 {
		hist.mu.Lock()
		hist.info = info
		hist.infoAt = time.Now()
		hist.mu.Unlock()
	}
	return info
}

func (b *DockerBackend) fetchDockerInfo(ctx context.Context) dockerInfoPayload {
	ictx, cancel := context.WithTimeout(ctx, metricsHostInfoWait)
	defer cancel()
	resp, err := b.dockerDo(ictx, http.MethodGet, "/info", nil)
	if err != nil {
		return dockerInfoPayload{}
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return dockerInfoPayload{}
	}
	var info dockerInfoPayload
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&info)
	return info
}

func (b *DockerBackend) fetchContainerStats(ctx context.Context, id string) (dockerStatsPayload, error) {
	sctx, cancel := context.WithTimeout(ctx, metricsPerContainerWait)
	defer cancel()
	resp, err := b.dockerDo(sctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/stats?stream=false&one-shot=true", nil)
	if err != nil {
		return dockerStatsPayload{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return dockerStatsPayload{}, fmt.Errorf("stats HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var payload dockerStatsPayload
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return dockerStatsPayload{}, err
	}
	return payload, nil
}

// Metrics inspects Docker host capacity and live stats for running runner-managed containers.
func (b *DockerBackend) Metrics(ctx context.Context) (RunnerMetrics, error) {
	filters, _ := json.Marshal(map[string][]string{
		"label": {LabelManagedBy + "=" + ManagedByRunner, LabelDeployment + "=" + b.cfg.DeploymentID},
	})
	resp, err := b.dockerDo(ctx, http.MethodGet, "/containers/json?filters="+url.QueryEscape(string(filters)), nil)
	if err != nil {
		return RunnerMetrics{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return RunnerMetrics{}, fmt.Errorf("%w: list containers HTTP %d: %s", ErrDockerUnavailable, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var rawList []dockerContainerListItem
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rawList); err != nil {
		return RunnerMetrics{}, err
	}

	filtered := make([]dockerContainerListItem, 0, len(rawList))
	for _, c := range rawList {
		if !b.owns(c.Labels) {
			continue
		}
		filtered = append(filtered, c)
	}
	slices.SortFunc(filtered, func(a, b dockerContainerListItem) int {
		if cmp := strings.Compare(a.Labels[LabelTask], b.Labels[LabelTask]); cmp != 0 {
			return cmp
		}
		if cmp := strings.Compare(a.Labels[LabelComponent], b.Labels[LabelComponent]); cmp != 0 {
			return cmp
		}
		return strings.Compare(containerDisplayName(a), containerDisplayName(b))
	})

	info := b.fetchDockerInfoCached(ctx)
	out := RunnerMetrics{
		OK:                true,
		Docker:            true,
		TimestampUnix:     time.Now().Unix(),
		HostCPUCores:      info.NCPU,
		HostMemTotalBytes: info.MemTotal,
		WorkerMemoryMB:    b.workerMemoryBytes() >> 20,
		ManagedContainers: len(filtered),
		Containers:        make([]ContainerMetric, 0, min(len(filtered), metricsMaxContainers)),
	}

	activeIDs := make(map[string]struct{}, len(filtered))
	for _, c := range filtered {
		activeIDs[c.ID] = struct{}{}
		switch c.Labels[LabelComponent] {
		case ComponentWorker:
			out.RunningWorkers++
		case ComponentProxy:
			out.RunningProxies++
		}
	}

	if len(filtered) > metricsMaxContainers {
		filtered = filtered[:metricsMaxContainers]
	}

	hist := cpuHistoryForBackend(b)
	results := make([]ContainerMetric, len(filtered))
	sampleUpdates := make([]*dockerCPUSample, len(filtered))

	sem := make(chan struct{}, metricsStatsConcurrency)
	var wg sync.WaitGroup
	for i, c := range filtered {
		item := ContainerMetric{
			ID:        shortContainerID(c.ID),
			Name:      containerDisplayName(c),
			TaskID:    c.Labels[LabelTask],
			Component: c.Labels[LabelComponent],
			State:     strings.ToLower(strings.TrimSpace(c.State)),
		}
		if item.State == "" {
			item.State = "running"
		}
		results[i] = item
		wg.Add(1)
		go func(idx int, ctr dockerContainerListItem) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()

			st, err := b.fetchContainerStats(ctx, ctr.ID)
			if err != nil {
				return
			}
			var prevPtr *dockerCPUSample
			if prev, ok := hist.get(ctr.ID); ok {
				prevPtr = &prev
			}
			memBytes, memLimit, memPct := computeDockerMemoryUsage(st)
			cpuPct := computeDockerCPUPercent(st, prevPtr, info.NCPU)
			results[idx].CPUPercent = cpuPct
			results[idx].MemBytes = memBytes
			results[idx].MemLimit = memLimit
			results[idx].MemPercent = memPct
			results[idx].PIDs = st.PIDsStats.Current
			if st.CPUStats.SystemCPUUsage > 0 {
				sampleUpdates[idx] = &dockerCPUSample{
					total:  st.CPUStats.CPUUsage.TotalUsage,
					system: st.CPUStats.SystemCPUUsage,
				}
			}
		}(i, c)
	}
	wg.Wait()

	updatesMap := make(map[string]dockerCPUSample, len(filtered))
	var totalCPU float64
	var totalMem uint64
	for i, c := range filtered {
		if sampleUpdates[i] != nil {
			updatesMap[c.ID] = *sampleUpdates[i]
		}
		totalCPU += results[i].CPUPercent
		totalMem += results[i].MemBytes
	}
	hist.updateAndPrune(updatesMap, activeIDs)

	out.Containers = results
	out.TotalCPUPercent = roundMetric2(totalCPU)
	out.TotalMemBytes = totalMem
	return out, nil
}

func (rs *RunnerServer) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if rs.backend == nil {
		writeRunnerJSON(w, http.StatusConflict, RunnerMetrics{
			OK:            false,
			Docker:        false,
			Version:       rs.version,
			TimestampUnix: time.Now().Unix(),
			Containers:    []ContainerMetric{},
		})
		return
	}
	if mb, ok := rs.backend.(MetricsBackend); ok {
		m, err := mb.Metrics(r.Context())
		if err != nil {
			if errors.Is(err, ErrDockerUnavailable) {
				writeRunnerJSON(w, http.StatusConflict, RunnerMetrics{
					OK:            false,
					Docker:        false,
					Version:       rs.version,
					TimestampUnix: time.Now().Unix(),
					Containers:    []ContainerMetric{},
				})
				return
			}
			rs.writeBackendErr(w, "", err)
			return
		}
		m.Version = rs.version
		if m.Containers == nil {
			m.Containers = []ContainerMetric{}
		}
		writeRunnerJSON(w, http.StatusOK, m)
		return
	}
	dockerOK := rs.backend.Ping(r.Context()) == nil
	resp := RunnerMetrics{
		OK:             dockerOK,
		Docker:         dockerOK,
		Version:        rs.version,
		TimestampUnix:  time.Now().Unix(),
		RunningWorkers: rs.backend.WorkerCount(),
		Containers:     []ContainerMetric{},
	}
	if !dockerOK {
		writeRunnerJSON(w, http.StatusConflict, resp)
		return
	}
	writeRunnerJSON(w, http.StatusOK, resp)
}

// Metrics calls GET /v1/metrics.
func (c *Client) Metrics(ctx context.Context) (RunnerMetrics, error) {
	var out RunnerMetrics
	err := c.doJSON(ctx, http.MethodGet, "/v1/metrics", nil, &out)
	return out, err
}
