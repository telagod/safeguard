package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/telagod/safeguard/next/egressctl"
	"github.com/telagod/safeguard/next/settings"
	"github.com/telagod/safeguard/next/store"
)

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{
		"settings": s.Manager.Settings().Public(r.Context()),
		"egress":   s.Manager.Egress().Status(),
		"retry":    s.Manager.RetryPolicy(),
		"notify":   s.notifyMeta(r),
	}
	writeJSON(w, 200, out)
}

func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	var raw json.RawMessage
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&raw); err != nil {
		writeErr(w, 400, "invalid json: "+err.Error())
		return
	}
	// Normalize "__keep__"/"__clear__"/"" sentinels for secret fields.
	cur := s.Manager.Settings().Current(r.Context())
	fixed := settings.ApplySecretSentinels(cur, raw)
	// Validate proxies before accepting.
	var probe struct {
		Egress struct {
			GlobalProxy  string `json:"global_proxy"`
			PrivateProxy string `json:"private_proxy"`
		} `json:"egress"`
		Intel struct {
			WebSearch struct {
				Proxy string `json:"proxy"`
			} `json:"web_search"`
			Shodan struct {
				Proxy string `json:"proxy"`
			} `json:"shodan"`
			Fofa struct {
				Proxy string `json:"proxy"`
			} `json:"fofa"`
		} `json:"intel"`
	}
	_ = json.Unmarshal(fixed, &probe)
	for name, p := range map[string]string{
		"egress.global_proxy": probe.Egress.GlobalProxy, "egress.private_proxy": probe.Egress.PrivateProxy,
		"intel.web_search.proxy": probe.Intel.WebSearch.Proxy, "intel.shodan.proxy": probe.Intel.Shodan.Proxy, "intel.fofa.proxy": probe.Intel.Fofa.Proxy,
	} {
		if strings.TrimSpace(p) != "" {
			if _, err := s.Guard.ValidateProxyURL(r.Context(), p); err != nil {
				writeErr(w, 400, name+": "+err.Error())
				return
			}
		}
	}
	updated, err := s.Manager.Settings().Update(r.Context(), fixed)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.Manager.ApplySettingsChanged(r.Context())
	s.audit(r, "settings.update", "", summarizePatch(fixed))
	writeJSON(w, 200, map[string]any{"settings": s.Manager.Settings().Public(r.Context()), "updated": updated.Autoscale})
}

func summarizePatch(raw json.RawMessage) string {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return strings.Join(keys, ",")
}

func (s *Server) handleIntelTest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Provider string          `json:"provider"`
		Settings json.RawMessage `json:"settings"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	cand := s.Manager.Settings().Current(r.Context())
	if len(body.Settings) > 0 {
		fixed := settings.ApplySecretSentinels(cand, body.Settings)
		merged := cand
		b, _ := json.Marshal(cand)
		_ = json.Unmarshal(b, &merged)
		// Merge caller-supplied fields over the current settings.
		var sec map[string]json.RawMessage
		if json.Unmarshal(fixed, &sec) == nil {
			applySectionsForTest(&merged, sec)
		}
		cand = merged
	}
	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancel()
	msg, err := s.Manager.Intel().TestProvider(ctx, body.Provider, cand)
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "message": msg})
}

func applySectionsForTest(dst *settings.Settings, sec map[string]json.RawMessage) {
	for k, raw := range sec {
		switch k {
		case "intel":
			_ = json.Unmarshal(raw, &dst.Intel)
		case "egress":
			_ = json.Unmarshal(raw, &dst.Egress)
		case "autoscale":
			_ = json.Unmarshal(raw, &dst.Autoscale)
		case "notify":
			_ = json.Unmarshal(raw, &dst.Notify)
		case "llm_pool":
			_ = json.Unmarshal(raw, &dst.LLMPool)
		case "defaults":
			_ = json.Unmarshal(raw, &dst.Defaults)
		case "agents":
			_ = json.Unmarshal(raw, &dst.Agents)
		}
	}
}

func (s *Server) handleProxyTest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Proxy string `json:"proxy"`
	}
	if err := decodeJSON(r, &body); err != nil || strings.TrimSpace(body.Proxy) == "" {
		writeErr(w, 400, "proxy is required")
		return
	}
	if _, err := s.Guard.ValidateProxyURL(r.Context(), body.Proxy); err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	// Reuse the pool check logic via a temporary entry.
	res := s.checkProxyAddress(r.Context(), body.Proxy)
	writeJSON(w, 200, res)
}

func (s *Server) checkProxyAddress(ctx context.Context, proxy string) map[string]any {
	pu, err := s.Guard.ValidateProxyURL(ctx, proxy)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	client := s.Guard.HTTPClientViaProxy(15*time.Second, pu)
	start := time.Now()
	for _, ep := range []string{"https://api.ipify.org?format=json", "https://ifconfig.me/ip"} {
		req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, ep, nil)
		if rerr != nil {
			continue
		}
		resp, derr := client.Do(req)
		if derr != nil {
			continue
		}
		b := make([]byte, 4096)
		n, _ := resp.Body.Read(b)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			continue
		}
		ip := strings.TrimSpace(string(b[:n]))
		var js struct {
			IP string `json:"ip"`
		}
		if json.Unmarshal(b[:n], &js) == nil && js.IP != "" {
			ip = js.IP
		}
		return map[string]any{"ok": true, "latency_ms": time.Since(start).Milliseconds(), "egress_ip": ip}
	}
	return map[string]any{"ok": false, "error": "proxy test failed (could not reach the egress IP echo endpoint through the proxy)"}
}

// --- proxy pool ---

func (s *Server) handleProxyPoolList(w http.ResponseWriter, r *http.Request) {
	entries, err := s.Store.ListProxyEntries(r.Context())
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if entries == nil {
		entries = []*store.ProxyEntry{}
	}
	writeJSON(w, 200, map[string]any{"items": entries, "status": s.Manager.Egress().Status()})
}

func (s *Server) handleProxyPoolCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Label   string `json:"label"`
		Address string `json:"address"`
		Enabled *bool  `json:"enabled"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	en := true
	if body.Enabled != nil {
		en = *body.Enabled
	}
	e, err := s.Manager.Egress().Add(r.Context(), body.Label, body.Address, en)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.audit(r, "proxy.add", e.Label, e.AddressHint)
	writeJSON(w, 201, e)
}

func (s *Server) handleProxyPoolUpdate(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var body struct {
		Label   *string `json:"label"`
		Address *string `json:"address"`
		Enabled *bool   `json:"enabled"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	e, err := s.Manager.Egress().Update(r.Context(), id, body.Label, body.Address, body.Enabled)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, e)
}

func (s *Server) handleProxyPoolDelete(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.Manager.Egress().Delete(r.Context(), id); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleProxyPoolCheck(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	res := s.Manager.Egress().Check(r.Context(), id)
	writeJSON(w, 200, res)
}

func (s *Server) handleProxyPoolCheckAll(w http.ResponseWriter, r *http.Request) {
	entries, err := s.Store.ListProxyEntries(r.Context())
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	results := make([]egressctl.CheckResult, 0, len(entries))
	okN, failN := 0, 0
	for _, e := range entries {
		if !e.Enabled {
			continue
		}
		res := s.Manager.Egress().Check(r.Context(), e.ID)
		results = append(results, res)
		if res.OK {
			okN++
		} else {
			failN++
		}
	}
	writeJSON(w, 200, map[string]any{"results": results, "checked": len(results), "ok_count": okN, "failed_count": failN})
}

func (s *Server) handleProxyPoolRotate(w http.ResponseWriter, r *http.Request) {
	// Keep the healthiest enabled node: mark it checked-ok and others? The runner
	// picks candidates by its own rotation; here the operator can force a fresh
	// health check round and keep only healthy entries (skip_unhealthy default).
	entries, err := s.Store.ListProxyEntries(r.Context())
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	var picked *store.ProxyEntry
	for _, e := range entries {
		if e.Enabled && (e.LastCheckOK == nil || *e.LastCheckOK) {
			picked = e
			break
		}
	}
	if picked == nil {
		writeJSON(w, 200, map[string]any{"ok": false, "error": "no enabled healthy proxy node; run check-all first"})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "entry": picked})
}

// --- notifications ---

func (s *Server) notifyMeta(r *http.Request) map[string]any {
	m := s.Manager.Settings().Current(r.Context()).Notify
	return map[string]any{"enabled": m.Enabled, "digest_interval_min": m.DigestIntervalMin, "summary_max_runes": m.SummaryMaxRunes, "public_base_url": m.PublicBaseURL}
}

func (s *Server) handleNotifyMeta(w http.ResponseWriter, r *http.Request) {
	meta := map[string]any{"kinds": s.NotifyMetaKinds(), "stats": s.notifyStats(r), "global": s.notifyMeta(r)}
	writeJSON(w, 200, meta)
}

// NotifyMetaKinds returns channel kind metadata.
func (s *Server) NotifyMetaKinds() []notifyKindMeta {
	return notifyKindMetaList()
}

func (s *Server) notifyStats(r *http.Request) store.NotifyStats {
	st, _ := s.Manager.Notify().Stats(r.Context())
	return st
}

func (s *Server) handleNotifyList(w http.ResponseWriter, r *http.Request) {
	list, err := s.Manager.Notify().List(r.Context())
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if list == nil {
		list = []notifyView{}
	}
	writeJSON(w, 200, map[string]any{"channels": list})
}

func (s *Server) handleNotifyCreate(w http.ResponseWriter, r *http.Request) {
	in, err := decodeNotifyInput(r)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	v, err := s.Manager.Notify().Create(r.Context(), in)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.audit(r, "notify.create", v.Name, v.Kind)
	writeJSON(w, 201, map[string]any{"id": v.ID, "channel": v})
}

func (s *Server) handleNotifyUpdate(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	in, err := decodeNotifyInput(r)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	v, err := s.Manager.Notify().Update(r.Context(), id, in)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.audit(r, "notify.update", v.Name, v.Kind)
	writeJSON(w, 200, map[string]any{"id": v.ID, "channel": v})
}

func (s *Server) handleNotifyDelete(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.Manager.Notify().Delete(r.Context(), id); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleNotifyTest(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	lat, err := s.Manager.Notify().SendTest(r.Context(), id)
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error(), "latency_ms": lat})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "latency_ms": lat})
}

func (s *Server) handleNotifyDeliveries(w http.ResponseWriter, r *http.Request) {
	cid, _ := strconv.ParseInt(r.URL.Query().Get("channel"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := s.Manager.Notify().Deliveries(r.Context(), cid, limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if list == nil {
		list = []store.NotifyDelivery{}
	}
	writeJSON(w, 200, map[string]any{"items": list})
}

// --- system / audit ---

func (s *Server) handleSystemMetrics(w http.ResponseWriter, r *http.Request) {
	snap := s.Manager.Monitor().Snapshot()
	writeJSON(w, 200, snap)
}

func (s *Server) handleSystemSandbox(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	out := map[string]any{"configured": s.Manager.RunnerClient() != nil}
	if h, err := s.Manager.RunnerHealth(ctx); err == nil {
		out["health"] = h
	} else {
		out["error"] = err.Error()
	}
	out["egress"] = s.Manager.Egress().Status()
	writeJSON(w, 200, out)
}

func (s *Server) handleSystemQueue(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.Manager.SchedulerInfo())
}

func (s *Server) handleAuditLog(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := s.Store.ListAudit(r.Context(), limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if list == nil {
		list = []store.AuditLog{}
	}
	writeJSON(w, 200, map[string]any{"items": list})
}

func (s *Server) handleEgressPurge(w http.ResponseWriter, r *http.Request) {
	n, err := s.Store.DeleteAllEgressEvents(r.Context())
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.audit(r, "egress.purge", "", strconv.FormatInt(n, 10))
	writeJSON(w, 200, map[string]any{"deleted": n})
}
