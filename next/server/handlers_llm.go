package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/next/llmcfg"
	"github.com/telagod/safeguard/next/models"
)

// handleSaveProfile creates (id absent/0) or updates a model profile.
func (s *Server) handleSaveProfile(w http.ResponseWriter, r *http.Request) {
	var in models.Input
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, 400, "invalid json: "+err.Error())
		return
	}
	in.CustomHeaders = strings.TrimSpace(in.CustomHeaders)
	if in.CustomHeaders != "" {
		if err := llmcfg.ValidateHeaders(in.CustomHeaders); err != nil {
			writeErr(w, 400, "custom_headers: "+err.Error())
			return
		}
	}
	// Validate base URL / proxy with the guard before saving (unless they point
	// to an allow-listed private endpoint).
	if in.BaseURL != "" {
		if u, err := s.Guard.ValidateURL(r.Context(), in.BaseURL); err != nil {
			// Allow the default ollama local endpoint.
			if !(in.Format == models.FormatOllama && (in.BaseURL == models.DefaultOllamaBaseURL || strings.HasPrefix(in.BaseURL, "http://127.0.0.1:11434") || strings.HasPrefix(in.BaseURL, "http://localhost:11434"))) {
				writeErr(w, 400, "base_url: "+err.Error())
				return
			}
			_ = u
		}
	}
	if in.Proxy != "" {
		if _, err := s.Guard.ValidateProxyURL(r.Context(), in.Proxy); err != nil {
			writeErr(w, 400, "proxy: "+err.Error())
			return
		}
	}
	var (
		c   *models.Config
		err error
	)
	if in.ID > 0 {
		c, err = s.Models.Update(r.Context(), in)
	} else {
		c, err = s.Models.Create(r.Context(), in)
	}
	if err != nil {
		code := 400
		if errors.Is(err, models.ErrNotFound) {
			code = 404
		}
		writeErr(w, code, err.Error())
		return
	}
	s.audit(r, "model.save", c.Name, "id="+strconv.FormatInt(c.ID, 10))
	writeJSON(w, 200, map[string]any{"id": c.ID, "profile": c.View()})
}

func (s *Server) handleActivateProfile(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID int64 `json:"id"`
	}
	if err := decodeJSON(r, &body); err != nil || body.ID <= 0 {
		writeErr(w, 400, "id is required")
		return
	}
	if err := s.Models.SetDefault(r.Context(), body.ID); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.audit(r, "model.activate", strconv.FormatInt(body.ID, 10), "")
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// llmTestRequest is the POST /api/llm/test payload (mirrors main).
type llmTestRequest struct {
	Provider        string  `json:"provider"`
	Model           string  `json:"model"`
	BaseURL         string  `json:"base_url"`
	Proxy           string  `json:"proxy"`
	APIKey          string  `json:"api_key"`
	ThinkingType    string  `json:"thinking_type"`
	ReasoningEffort string  `json:"reasoning_effort"`
	ProfileID       *int64  `json:"profile_id"`
	Streaming       *bool   `json:"streaming"`
	UserAgent       string  `json:"user_agent"`
	CustomHeaders   string  `json:"custom_headers"`
	MaxTokensField  *string `json:"max_tokens_field"`
}

// resolveStoredProfile fills empty request fields from a stored profile, and
// resolves an empty API key only when the route matches the stored profile.
func (s *Server) resolveStoredProfile(ctx context.Context, req *llmTestRequest) (*models.Config, error) {
	if req.ProfileID == nil || *req.ProfileID <= 0 {
		return nil, nil
	}
	stored, err := s.Models.Resolve(ctx, *req.ProfileID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Provider) == "" {
		req.Provider = stored.Format
	}
	if strings.TrimSpace(req.Model) == "" {
		req.Model = stored.Model
	}
	if strings.TrimSpace(req.BaseURL) == "" {
		req.BaseURL = stored.BaseURL
	}
	if strings.TrimSpace(req.Proxy) == "" {
		req.Proxy = stored.Proxy
	}
	if strings.TrimSpace(req.ThinkingType) == "" {
		req.ThinkingType = stored.ThinkingType
	}
	if strings.TrimSpace(req.ReasoningEffort) == "" {
		req.ReasoningEffort = stored.ReasoningEffort
	}
	if strings.TrimSpace(req.UserAgent) == "" {
		req.UserAgent = stored.UserAgent
	}
	if req.CustomHeaders == "" && stored.CustomHeaders != "" {
		req.CustomHeaders = stored.CustomHeaders
	}
	// Stored key is only sent over the exact route it was saved for.
	if strings.TrimSpace(req.APIKey) == "" && strings.TrimSpace(stored.APIKey) != "" {
		sameRoute := strings.EqualFold(req.Provider, stored.Format) &&
			strings.TrimRight(strings.TrimSpace(req.BaseURL), "/") == strings.TrimRight(stored.BaseURL, "/") &&
			strings.TrimSpace(req.Proxy) == strings.TrimSpace(stored.Proxy)
		if sameRoute {
			req.APIKey = stored.APIKey
		} else {
			return stored, errors.New("no API key provided: the saved key is only sent over the endpoint, format and proxy it was saved for; enter the key to test a different route")
		}
	}
	return stored, nil
}

func (s *Server) handleLLMTest(w http.ResponseWriter, r *http.Request) {
	var req llmTestRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid json: "+err.Error())
		return
	}
	_, serr := s.resolveStoredProfile(r.Context(), &req)
	if serr != nil && !strings.HasPrefix(serr.Error(), "no API key") {
		writeErr(w, 404, serr.Error())
		return
	}
	req.Provider = strings.ToLower(strings.TrimSpace(req.Provider))
	if req.Provider == "" {
		req.Provider = models.FormatOpenAI
	}
	if !models.ValidFormat(req.Provider) {
		writeErr(w, 400, "unsupported provider "+req.Provider)
		return
	}
	if strings.TrimSpace(req.Model) == "" {
		writeErr(w, 400, "model is required")
		return
	}
	if req.Provider == models.FormatOllama {
		s.Guard.AllowEndpoint("127.0.0.1:11434")
		s.Guard.AllowEndpoint("localhost:11434")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	if baseURL == "" {
		if req.Provider != models.FormatOpenAI && req.Provider != models.FormatOpenAIResponses {
			writeErr(w, 400, "base_url is required for this provider")
			return
		}
	}
	if baseURL != "" {
		if _, err := s.Guard.ValidateURL(r.Context(), baseURL); err != nil {
			if !(req.Provider == models.FormatOllama && (strings.Contains(baseURL, "127.0.0.1:11434") || strings.Contains(baseURL, "localhost:11434"))) {
				writeJSON(w, 200, map[string]any{"ok": false, "error": "base_url: " + err.Error()})
				return
			}
		}
	}
	proxy := strings.TrimSpace(req.Proxy)
	if proxy != "" {
		if _, err := s.Guard.ValidateProxyURL(r.Context(), proxy); err != nil {
			writeJSON(w, 200, map[string]any{"ok": false, "error": "proxy: " + err.Error()})
			return
		}
	}
	needsKey := req.Provider != models.FormatOllama
	if req.APIKey == "" && needsKey {
		msg := "no API key provided"
		if serr != nil {
			msg = serr.Error()
		}
		writeJSON(w, 200, map[string]any{"ok": false, "error": msg})
		return
	}
	if req.CustomHeaders != "" {
		if err := llmcfg.ValidateHeaders(req.CustomHeaders); err != nil {
			writeJSON(w, 200, map[string]any{"ok": false, "error": "custom_headers: " + err.Error()})
			return
		}
	}
	cfg := &models.Config{
		Format: req.Provider, BaseURL: baseURL, Model: req.Model, APIKey: req.APIKey,
		Proxy: proxy, CustomHeaders: req.CustomHeaders, ThinkingType: req.ThinkingType,
		ReasoningEffort: req.ReasoningEffort, UserAgent: req.UserAgent, Streaming: true,
	}
	if req.MaxTokensField != nil {
		v := strings.ToLower(strings.TrimSpace(*req.MaxTokensField))
		if req.Provider == models.FormatOpenAI && (v == "max_completion_tokens" || v == "max_tokens") {
			if v == "max_tokens" {
				v = ""
			}
			cfg.MaxTokensField = v
		}
	}
	prov, err := llmcfg.BuildProvider(s.Guard, cfg)
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	cctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	start := time.Now()
	var reply string
	var stopReason llm.StopReason
	var lastErr error
	for ev, err := range prov.Stream(cctx, llm.Request{
		Model: cfg.Model, Messages: []llm.Message{llm.NewTextMessage(llm.RoleUser, "Reply with the single word: pong")},
		MaxTokens: 32, ReasoningEffort: cfg.ReasoningEffort, ThinkingType: cfg.ThinkingType,
		MaxTokensField: cfg.MaxTokensField,
	}) {
		if err != nil {
			lastErr = err
			break
		}
		if ev.Kind == llm.EventTextDelta {
			reply += ev.Text
		}
		if ev.Kind == llm.EventStop {
			stopReason = ev.StopReason
			if reply == "" {
				reply = ev.Message.Text()
			}
		}
	}
	lat := time.Since(start).Milliseconds()
	if lastErr != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "error": lastErr.Error(), "latency_ms": lat})
		return
	}
	if rr := []rune(strings.TrimSpace(reply)); len(rr) > 120 {
		reply = string(rr[:120]) + "…"
	}
	writeJSON(w, 200, map[string]any{"ok": true, "latency_ms": lat, "model": cfg.Model, "reply": strings.TrimSpace(reply), "stop_reason": string(stopReason)})
}

// handleLLMListModels lists models from the provider's /models endpoint
// (OpenAI-compatible only; Ollama keyless; others return an explanatory error).
func (s *Server) handleLLMListModels(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Provider  string `json:"provider"`
		BaseURL   string `json:"base_url"`
		APIKey    string `json:"api_key"`
		Proxy     string `json:"proxy"`
		ProfileID *int64 `json:"profile_id"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid json: "+err.Error())
		return
	}
	req.Provider = strings.ToLower(strings.TrimSpace(req.Provider))
	var stored *models.Config
	if req.ProfileID != nil && *req.ProfileID > 0 {
		if c, err := s.Models.Resolve(r.Context(), *req.ProfileID); err == nil {
			stored = c
		}
	}
	if req.BaseURL == "" && stored != nil {
		req.BaseURL = stored.BaseURL
	}
	if req.Proxy == "" && stored != nil {
		req.Proxy = stored.Proxy
	}
	if strings.TrimSpace(req.APIKey) == "" && stored != nil && strings.TrimRight(req.BaseURL, "/") == strings.TrimRight(stored.BaseURL, "/") && strings.EqualFold(req.Provider, stored.Format) && strings.TrimSpace(req.Proxy) == strings.TrimSpace(stored.Proxy) {
		req.APIKey = stored.APIKey
	}
	base := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	if strings.HasSuffix(base, "/chat/completions") {
		base = strings.TrimSuffix(base, "/chat/completions")
	}
	if base == "" && req.Provider == models.FormatOllama {
		base = "http://127.0.0.1:11434/v1"
	}
	if base == "" {
		writeJSON(w, 200, map[string]any{"ok": false, "error": "base_url is required"})
		return
	}
	if req.ProfileID == nil || stored == nil || stored.ID != *req.ProfileID {
		if _, err := s.Guard.ValidateURL(r.Context(), base); err != nil {
			if !(req.Provider == models.FormatOllama && (strings.Contains(base, "127.0.0.1:11434") || strings.Contains(base, "localhost:11434"))) {
				writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
				return
			}
		}
	}
	if req.Provider != models.FormatOllama && req.APIKey == "" {
		writeJSON(w, 200, map[string]any{"ok": false, "error": "no API key provided"})
		return
	}
	if req.Proxy != "" {
		if _, err := s.Guard.ValidateProxyURL(r.Context(), req.Proxy); err != nil {
			writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
			return
		}
	}
	// Candidate endpoints: OpenAI-compatible /models; Anthropic has /v1/models.
	cands := []string{}
	switch req.Provider {
	case models.FormatAnthropic:
		root := strings.TrimSuffix(base, "/v1")
		cands = append(cands, root+"/v1/models")
	default:
		cands = append(cands, base+"/models")
	}
	client, cerr := llmcfg.HTTPClientFor(s.Guard, &models.Config{Proxy: req.Proxy})
	if cerr != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "error": cerr.Error()})
		return
	}
	cctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	var lastErr error
	for _, u := range cands {
		hreq, err := http.NewRequestWithContext(cctx, http.MethodGet, u, nil)
		if err != nil {
			lastErr = err
			continue
		}
		if req.Provider == models.FormatAnthropic {
			hreq.Header.Set("x-api-key", req.APIKey)
			hreq.Header.Set("anthropic-version", "2023-06-01")
		} else if req.APIKey != "" {
			hreq.Header.Set("Authorization", "Bearer "+req.APIKey)
		}
		resp, err := client.Do(hreq)
		if err != nil {
			lastErr = err
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if resp.StatusCode != 200 {
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			continue
		}
		var payload struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			lastErr = err
			continue
		}
		modelsList := make([]string, 0, len(payload.Data))
		for _, m := range payload.Data {
			if m.ID != "" {
				modelsList = append(modelsList, m.ID)
			}
		}
		writeJSON(w, 200, map[string]any{"ok": true, "models": modelsList})
		return
	}
	if lastErr == nil {
		lastErr = errors.New("no models returned")
	}
	writeJSON(w, 200, map[string]any{"ok": false, "error": lastErr.Error()})
}

func (s *Server) handleLLMPool(w http.ResponseWriter, r *http.Request) {
	st, err := s.Manager.PoolStatus(r.Context())
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, st)
}

func (s *Server) handleLLMPoolReset(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID int64 `json:"id"`
	}
	_ = decodeJSON(r, &body)
	s.Manager.ResetPool(body.ID)
	st, _ := s.Manager.PoolStatus(r.Context())
	writeJSON(w, 200, st)
}

func (s *Server) handleGetRetryPolicy(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.Manager.RetryPolicy())
}

func (s *Server) handleSaveRetryPolicy(w http.ResponseWriter, r *http.Request) {
	var p models.RetryPolicy
	if err := decodeJSON(r, &p); err != nil {
		writeErr(w, 400, "invalid json: "+err.Error())
		return
	}
	if err := s.Manager.SaveRetryPolicy(r.Context(), p); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, p)
}

// --- helpers used by settings test ---

func httpPostJSON(ctx context.Context, client *http.Client, u string, body []byte, headers map[string]string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return b, resp.StatusCode, nil
}

var _ = url.Parse
