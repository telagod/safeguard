package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
)

// An invalid or repeated selector must not fall back to the legacy handler.
// In particular that handler permits partial updates without a review.
func dispatchSettingsView(w http.ResponseWriter, r *http.Request) (string, bool) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err == nil {
		switch v := q["dispatch"]; len(v) {
		case 0:
			if r.Method != http.MethodPut || len(r.Header.Values("If-Match")) == 0 {
				return "", true
			}
		case 1:
			if v[0] == "repair" || (r.Method == http.MethodGet && v[0] == "1") {
				return v[0], true
			}
		}
	}
	writeErr(w, http.StatusBadRequest, "invalid settings view or review header")
	return "", false
}

// A diagnostic binds to the stored representation before defaults or
// masking. Two different invalid values must not share a repair revision.
func dispatchRepairRevision(raw map[string]string, legacy bool) string {
	data, _ := json.Marshal(struct {
		Domain string
		Legacy bool
		Raw    map[string]string
	}{"dispatch-settings-repair/v1", legacy, raw})
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

type dispatchRepairView struct {
	Revision string         `json:"repair_revision"`
	Fields   map[string]any `json:"fields"`
	Invalid  []string       `json:"invalid"`
}

func (cfg dispatchSettings) fields() map[string]any {
	return map[string]any{
		settingConcurrencyOn: cfg.ConcurrencyEnabled, settingConcurrencyLimit: cfg.ConcurrencyLimit,
		settingWorkers: cfg.Workers, settingWorkerScaleMode: cfg.Mode,
		settingWorkerAutoMin: cfg.MinWorkers, settingWorkerAutoMax: cfg.MaxWorkers,
		settingWorkerAutoCPUHigh: cfg.CPUHighPercent, settingWorkerAutoMemHigh: cfg.MemHighPercent,
	}
}

// raw is the private map from the single read or the locked edit callback.
// Legacy defaults become persistent only if the entire repair commits.
func inspectDispatchRepair(raw map[string]string, legacy bool) dispatchRepairView {
	revision := dispatchRepairRevision(raw, legacy)
	if legacy {
		fillLegacyDispatchDefaults(raw)
	}
	cfg, invalid, _ := inspectDispatchSettings(raw)
	fields := cfg.fields()
	for _, key := range invalid {
		fields[key] = nil
	}
	return dispatchRepairView{Revision: revision, Fields: fields, Invalid: invalid}
}

func (s *Server) getDispatchRepair(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.pg == nil {
		writeErr(w, http.StatusServiceUnavailable, errDispatchSettingsUnavailable.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), dispatchSettingsTimeout)
	defer cancel()
	raw, legacy, err := s.m.pg.DispatchSettings(ctx)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, errDispatchSettingsUnavailable.Error())
		return
	}
	view := inspectDispatchRepair(raw, legacy)
	if len(view.Invalid) == 0 {
		writeErr(w, http.StatusConflict, "dispatch settings are already valid")
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// Require one exact object of primitive fields. The ordinary settings
// decoder intentionally accepts partial legacy requests and cannot enforce
// duplicate rejection, exact key spelling or a complete review.
func decodeDispatchRepair(body io.Reader) (map[string]string, bool) {
	dec := json.NewDecoder(body)
	dec.UseNumber()
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return nil, false
	}
	expected := (dispatchSettings{}).fields()
	values := make(map[string]string, len(expected))
	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		if err != nil || !ok {
			return nil, false
		}
		if _, duplicate := values[key]; duplicate {
			return nil, false
		}
		value, err := dec.Token()
		if err != nil {
			return nil, false
		}
		switch expected[key].(type) {
		case bool:
			if _, ok := value.(bool); !ok {
				return nil, false
			}
		case int:
			if _, ok := value.(json.Number); !ok {
				return nil, false
			}
		case string:
			if value != workerScaleModeAuto && value != workerScaleModeFixed {
				return nil, false
			}
		default:
			return nil, false
		}
		values[key] = fmt.Sprint(value)
	}
	if token, err := dec.Token(); err != nil || token != json.Delim('}') {
		return nil, false
	}
	if _, err := dec.Token(); err != io.EOF || len(values) != len(expected) {
		return nil, false
	}
	return values, true
}

func (s *Server) putDispatchRepair(w http.ResponseWriter, r *http.Request) {
	tags := r.Header.Values("If-Match")
	if len(tags) == 0 {
		writeErr(w, http.StatusPreconditionRequired, "repair requires If-Match")
		return
	}
	if len(tags) != 1 || len(tags[0]) != 66 || tags[0][0] != '"' || tags[0][65] != '"' {
		writeErr(w, http.StatusPreconditionFailed, errDispatchSettingsChanged.Error())
		return
	}
	values, ok := decodeDispatchRepair(http.MaxBytesReader(w, r.Body, decodeMaxBytes))
	if !ok {
		writeErr(w, http.StatusBadRequest, "repair requires exactly the eight dispatch fields")
		return
	}
	cfg, ok := s.saveDispatchSettings(w, r, func(raw map[string]string, legacy bool) error {
		view := inspectDispatchRepair(raw, legacy)
		if len(view.Invalid) == 0 || tags[0] != strconv.Quote(view.Revision) {
			return errDispatchSettingsChanged
		}
		for key, current := range view.Fields {
			if current == nil {
				raw[key] = values[key]
			} else if fmt.Sprint(current) != values[key] {
				// Preserve even the original storage spelling of valid rows.
				return fmt.Errorf("%w: repair cannot change %s", errDispatchSettingsInvalid, key)
			}
		}
		return nil
	}, true, true)
	if ok {
		// Return exactly the committed policy, even if another settings
		// window saved a new version before the response was serialized.
		writeDispatchSettings(w, cfg)
	}
}
