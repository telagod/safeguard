package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxConcurrencyLimit         = 1<<31 - 1
	dispatchSettingsTimeout     = 3 * time.Second
	dispatchSettingsUnavailable = "dispatch_settings_unavailable"
)

var (
	errDispatchSettingsUnavailable = errors.New("dispatch settings unavailable or incomplete")
	errDispatchSettingsChanged     = errors.New("dispatch settings changed, reload before saving")
	errDispatchSettingsInvalid     = errors.New("invalid dispatch settings")
)

type dispatchSettings struct {
	WorkerScaleConfig
	Workers            int    `json:"workers"`
	ConcurrencyEnabled bool   `json:"task_concurrency_enabled"`
	ConcurrencyLimit   int    `json:"task_concurrency_limit"`
	generation         uint64 // local admission fence, excluded from the wire revision
}

func (cfg dispatchSettings) revision() string {
	data, _ := json.Marshal(cfg) // Fixed fields, no maps or user-provided arbitrary data.
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

type dispatchSettingsPatch struct {
	DispatchRevision   json.RawMessage `json:"dispatch_revision"`
	Workers            *int            `json:"workers"`
	WorkerScaleMode    *string         `json:"worker_scale_mode"`
	WorkerAutoMin      *int            `json:"worker_auto_min"`
	WorkerAutoMax      *int            `json:"worker_auto_max"`
	WorkerAutoCPUHigh  *int            `json:"worker_auto_cpu_high"`
	WorkerAutoMemHigh  *int            `json:"worker_auto_mem_high"`
	ConcurrencyEnabled *bool           `json:"task_concurrency_enabled"`
	ConcurrencyLimit   *int            `json:"task_concurrency_limit"`
}

// Before the format marker existed, these were three independent settings
// groups. Only a wholly absent group has a known default. Never turn a
// partially lost or malformed cap into an unlimited policy.
func fillLegacyDispatchDefaults(v map[string]string) {
	_, enabled := v[settingConcurrencyOn]
	_, limit := v[settingConcurrencyLimit]
	if !enabled && !limit {
		v[settingConcurrencyOn] = "false"
		v[settingConcurrencyLimit] = strconv.Itoa(defaultConcurrencyLimit)
	}
	if _, exists := v[settingWorkers]; !exists {
		v[settingWorkers] = strconv.Itoa(defaultWorkers)
	}
	for _, key := range []string{settingWorkerScaleMode, settingWorkerAutoMin, settingWorkerAutoMax, settingWorkerAutoCPUHigh, settingWorkerAutoMemHigh} {
		if _, exists := v[key]; exists {
			return
		}
	}
	v[settingWorkerScaleMode] = workerScaleModeAuto
	v[settingWorkerAutoMin] = strconv.Itoa(defaultWorkerAutoMin)
	v[settingWorkerAutoMax] = strconv.Itoa(defaultWorkerAutoMax)
	v[settingWorkerAutoCPUHigh] = strconv.Itoa(defaultWorkerAutoCPUHigh)
	v[settingWorkerAutoMemHigh] = strconv.Itoa(defaultWorkerAutoMemHigh)
}

func parseDispatchSettings(v map[string]string) (dispatchSettings, error) {
	cfg, _, err := inspectDispatchSettings(v)
	if err != nil {
		return dispatchSettings{}, err
	}
	return cfg, nil
}

// Admission and repair use exactly the same validation. On failure only
// diagnostics may consume the partial result, with every invalid key masked.
func inspectDispatchSettings(v map[string]string) (cfg dispatchSettings, invalid []string, first error) {
	reject := func(key string, err error) {
		if first == nil {
			first = fmt.Errorf("%w: %v", errDispatchSettingsInvalid, err)
		}
		if !slices.Contains(invalid, key) {
			invalid = append(invalid, key)
		}
	}
	switch strings.TrimSpace(v[settingConcurrencyOn]) {
	case "true":
		cfg.ConcurrencyEnabled = true
	case "false":
	default:
		reject(settingConcurrencyOn, fmt.Errorf("%s must be true or false", settingConcurrencyOn))
	}
	boundsKnown := true
	for _, field := range []struct {
		key      string
		value    *int
		min, max int
	}{
		{settingConcurrencyLimit, &cfg.ConcurrencyLimit, 1, maxConcurrencyLimit},
		{settingWorkers, &cfg.Workers, 1, maxWorkerLimitCap},
		{settingWorkerAutoMin, &cfg.MinWorkers, 1, maxWorkerLimitCap},
		{settingWorkerAutoMax, &cfg.MaxWorkers, 1, maxWorkerLimitCap},
		{settingWorkerAutoCPUHigh, &cfg.CPUHighPercent, 40, 98},
		{settingWorkerAutoMemHigh, &cfg.MemHighPercent, 40, 98},
	} {
		n, err := strconv.Atoi(strings.TrimSpace(v[field.key]))
		if err == nil {
			*field.value = n
		} else if field.key == settingWorkerAutoMin || field.key == settingWorkerAutoMax {
			boundsKnown = false
		}
		if err != nil || n < field.min || n > field.max {
			reject(field.key, fmt.Errorf("%s must be between %d and %d", field.key, field.min, field.max))
		}
	}
	cfg.Mode = strings.ToLower(strings.TrimSpace(v[settingWorkerScaleMode]))
	if cfg.Mode != workerScaleModeAuto && cfg.Mode != workerScaleModeFixed {
		reject(settingWorkerScaleMode, errors.New("worker_scale_mode must be auto or fixed"))
	}
	// A contradictory numeric pair always needs a joint review. Do not
	// infer a contradiction from a missing or unparseable bound.
	if boundsKnown && cfg.MinWorkers > cfg.MaxWorkers {
		err := errors.New("worker_auto_min cannot exceed worker_auto_max")
		reject(settingWorkerAutoMin, err)
		reject(settingWorkerAutoMax, err)
	}
	return cfg, invalid, first
}

// Simultaneous admission checks can share a live query. Never reuse the
// result for a subsequent check or across a possibly committed edit.
type dispatchSettingsReader struct {
	mu         sync.Mutex
	inflight   *dispatchRead
	generation atomic.Uint64
}

type dispatchRead struct {
	done chan struct{}
	cfg  dispatchSettings
	err  error
}

func (m *Manager) dispatchSettings(ctx context.Context) (dispatchSettings, error) {
	if m == nil || m.pg == nil {
		return dispatchSettings{}, errDispatchSettingsUnavailable
	}
	// Keep request cancellation isolated from concurrent admissions.
	if ctx.Done() != nil {
		return m.readDispatchSettings(ctx)
	}
	reader := &m.dispatchReader
	reader.mu.Lock()
	if pending := reader.inflight; pending != nil {
		reader.mu.Unlock()
		<-pending.done
		return pending.cfg, pending.err
	}
	pending := &dispatchRead{done: make(chan struct{})}
	reader.inflight = pending
	reader.mu.Unlock()
	pending.cfg, pending.err = m.readDispatchSettings(ctx)
	reader.mu.Lock()
	if pending == reader.inflight {
		reader.inflight = nil
	} else {
		pending.cfg, pending.err = dispatchSettings{}, errDispatchSettingsUnavailable
	}
	close(pending.done)
	reader.mu.Unlock()
	return pending.cfg, pending.err
}

func (m *Manager) readDispatchSettings(ctx context.Context) (dispatchSettings, error) {
	gen := m.dispatchReader.generation.Load()
	readCtx, cancel := context.WithTimeout(ctx, dispatchSettingsTimeout)
	defer cancel()
	values, legacy, err := m.pg.DispatchSettings(readCtx)
	if err != nil {
		return dispatchSettings{}, errDispatchSettingsUnavailable
	}
	if legacy {
		fillLegacyDispatchDefaults(values)
	}
	cfg, err := parseDispatchSettings(values)
	if err != nil {
		return dispatchSettings{}, errDispatchSettingsUnavailable
	}
	cfg.generation = gen
	return cfg, nil
}

type dispatchEdit func(map[string]string, bool) error

func (patch dispatchSettingsPatch) merge(v map[string]string, legacy bool) error {
	if legacy {
		fillLegacyDispatchDefaults(v)
	}
	if patch.DispatchRevision != nil {
		var expected string
		if json.Unmarshal(patch.DispatchRevision, &expected) != nil || expected == "" {
			return errDispatchSettingsChanged
		}
		current, err := parseDispatchSettings(v)
		if err != nil {
			return errDispatchSettingsUnavailable
		}
		if expected != current.revision() {
			return errDispatchSettingsChanged
		}
	}
	if patch.ConcurrencyEnabled != nil {
		v[settingConcurrencyOn] = strconv.FormatBool(*patch.ConcurrencyEnabled)
	}
	if patch.WorkerScaleMode != nil {
		v[settingWorkerScaleMode] = strings.ToLower(strings.TrimSpace(*patch.WorkerScaleMode))
	}
	for key, n := range map[string]*int{
		settingWorkers: patch.Workers, settingConcurrencyLimit: patch.ConcurrencyLimit,
		settingWorkerAutoMin: patch.WorkerAutoMin, settingWorkerAutoMax: patch.WorkerAutoMax,
		settingWorkerAutoCPUHigh: patch.WorkerAutoCPUHigh, settingWorkerAutoMemHigh: patch.WorkerAutoMemHigh,
	} {
		if n != nil {
			v[key] = strconv.Itoa(*n)
		}
	}
	return nil
}

func (m *Manager) updateDispatchSettings(ctx context.Context, patch dispatchSettingsPatch) error {
	_, err := m.commitDispatchSettings(ctx, patch.merge)
	return err
}

func (m *Manager) commitDispatchSettings(ctx context.Context, edit dispatchEdit) (dispatchSettings, error) {
	if m == nil || m.pg == nil {
		return dispatchSettings{}, errDispatchSettingsUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, dispatchSettingsTimeout)
	defer cancel()
	var validated bool
	var next dispatchSettings
	err := m.pg.UpdateDispatchSettings(ctx, func(v map[string]string, legacy bool) error {
		if err := edit(v, legacy); err != nil {
			return err
		}
		var err error
		next, err = parseDispatchSettings(v)
		validated = err == nil
		return err
	})
	if validated {
		// A write can have committed even if the response was lost. Fence
		// checks already waiting on the autoscaler mutex as well as SQL.
		m.dispatchReader.mu.Lock()
		m.dispatchReader.generation.Add(1)
		m.dispatchReader.inflight = nil
		m.dispatchReader.mu.Unlock()
	}
	if err != nil {
		return dispatchSettings{}, err
	}
	return next, nil
}

func (s *Server) applyDispatchSettings(w http.ResponseWriter, r *http.Request, patch dispatchSettingsPatch) bool {
	workersChanged := patch.Workers != nil || patch.WorkerScaleMode != nil || patch.WorkerAutoMin != nil ||
		patch.WorkerAutoMax != nil || patch.WorkerAutoCPUHigh != nil || patch.WorkerAutoMemHigh != nil
	tasksChanged := patch.ConcurrencyEnabled != nil || patch.ConcurrencyLimit != nil
	if !workersChanged && !tasksChanged {
		return true
	}
	_, ok := s.saveDispatchSettings(w, r, patch.merge, workersChanged, tasksChanged)
	return ok
}

func (s *Server) saveDispatchSettings(w http.ResponseWriter, r *http.Request, edit dispatchEdit, workersChanged, tasksChanged bool) (dispatchSettings, bool) {
	// Serialize the complete update with FIFO promotion and task admission.
	s.concMu.Lock()
	cfg, err := s.m.commitDispatchSettings(r.Context(), edit)
	s.concMu.Unlock()
	switch {
	case errors.Is(err, errDispatchSettingsChanged):
		writeErr(w, http.StatusPreconditionFailed, err.Error())
	case errors.Is(err, errDispatchSettingsInvalid):
		writeErr(w, http.StatusBadRequest, err.Error())
	case err != nil:
		writeErr(w, http.StatusServiceUnavailable, errDispatchSettingsUnavailable.Error())
	default:
		if workersChanged {
			s.notifyWorkerAutoscaler()
		}
		if tasksChanged {
			go s.reconcileConcurrency()
		}
		return cfg, true
	}
	return dispatchSettings{}, false
}

func (s *Server) getDispatchSettings(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.m.dispatchSettings(r.Context())
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeDispatchSettings(w, cfg)
}

func writeDispatchSettings(w http.ResponseWriter, cfg dispatchSettings) {
	writeJSON(w, 200, struct {
		dispatchSettings
		Revision string `json:"dispatch_revision"`
	}{cfg, cfg.revision()})
}
