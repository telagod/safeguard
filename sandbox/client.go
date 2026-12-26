package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"
)

// Client is the panel-side HTTP client for safeguard-runner.
type Client struct {
	isolation string
	current   func(context.Context, string, int64) error
	baseURL   string
	token     string
	http      *http.Client
}

// NewClient constructs a runner client. Ambient HTTP_PROXY is explicitly disabled
// (Proxy: nil) so panel->runner calls on runner-net are never proxied.
func NewClient(baseURL, token string) *Client {
	tr := &http.Transport{
		Proxy:                 nil,
		MaxIdleConns:          16,
		IdleConnTimeout:       60 * time.Second,
		ResponseHeaderTimeout: 0, // exec calls can run up to MaxTimeoutMS
	}
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		token:   strings.TrimSpace(token),
		http:    &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

func (c *Client) doJSON(ctx context.Context, method, path string, reqBody, out any) error {
	if c == nil || c.baseURL == "" {
		return fmt.Errorf("%w: runner URL is empty", ErrRunnerUnavailable)
	}
	var body io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return err
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if ticket, ok := ctx.Value(executionTicketKey{}).(string); ok {
		req.Header.Set(ticketHeader, ticket)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("runner request canceled: %w", ctx.Err())
		}
		return fmt.Errorf("%w: %v", ErrRunnerUnavailable, err)
	}
	defer resp.Body.Close()

	// Observe one byte beyond the limit so a valid prefix plus an
	// oversized tail can never be mistaken for a complete receipt.
	limit := runnerResponseLimit(out)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		limit = 16 << 10
	}
	if resp.ContentLength > limit {
		return fmt.Errorf("%w: oversized runner response", ErrRunnerUnavailable)
	}
	respRaw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("runner response canceled: %w", ctx.Err())
		}
		return fmt.Errorf("%w: read response: %v", ErrRunnerUnavailable, err)
	}
	if int64(len(respRaw)) > limit {
		return fmt.Errorf("%w: oversized runner response", ErrRunnerUnavailable)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Never include arbitrary gateway error pages or reflected request
		// bodies in errors that may reach logs or the operator's console.
		msg := http.StatusText(resp.StatusCode)
		if code := runnerErrorCode(respRaw); code != "" {
			switch code {
			case "worker_retiring":
				return errWorkerRetiring
			case "policy_fenced":
				return fmt.Errorf("%w: %s", ErrPolicyFenced, code)
			case "lease_invalid", "admission_rejected", "bad_request":
				return fmt.Errorf("%w: %s", ErrBadRequest, code)
			case "untrusted_run":
				// A run directory that fails isolation is persistent, not a
				// request defect: Exec surfaces it as unavailable so the task pauses.
				if _, exec := reqBody.(ExecRequest); exec {
					return errRunDirRejected
				}
				return fmt.Errorf("%w: %s", ErrBadRequest, code)
			case "docker_unavailable":
				return fmt.Errorf("%w: %s", ErrDockerUnavailable, code)
			case "proxy_blocked":
				return fmt.Errorf("%w: %s", ErrProxyBlocked, code)
			case "backend_error":
				return fmt.Errorf("%w: HTTP %d: %s", ErrRunnerUnavailable, resp.StatusCode, code)
			}
		}
		switch resp.StatusCode {
		case http.StatusGone:
			grant, renewal := reqBody.(leaseGrant)
			var receipt leaseCompletion
			if renewal && grant.Ticket != "" && grant.Sequence != 0 &&
				decodeRunnerResponse(respRaw, &receipt) && receipt.Completed == grant {
				return errLeaseCompleted
			}
			return fmt.Errorf("%w: unexpected completion receipt", ErrRunnerUnavailable)
		case http.StatusTooEarly:
			return errWorkerRetiring
		case http.StatusBadRequest:
			return fmt.Errorf("%w: %s", ErrBadRequest, msg)
		case http.StatusUnauthorized:
			return fmt.Errorf("%w: %s", ErrUnauthorized, msg)
		case http.StatusNotFound:
			return fmt.Errorf("%w: %s", ErrNotFound, msg)
		case http.StatusConflict:
			var failure struct {
				Error string `json:"error"`
			}
			if _, exec := reqBody.(ExecRequest); exec && decodeRunnerResponse(respRaw, &failure) && failure.Error == errUntrustedRun.Error() {
				return errRunDirRejected
			}
			return fmt.Errorf("%w: %s", ErrDockerUnavailable, msg)
		case http.StatusBadGateway:
			return fmt.Errorf("%w: %s", ErrProxyBlocked, msg)
		default:
			return fmt.Errorf("%w: HTTP %d: %s", ErrRunnerUnavailable, resp.StatusCode, msg)
		}
	}
	if out != nil {
		if resp.StatusCode != http.StatusOK || !decodeRunnerResponse(respRaw, out) {
			return fmt.Errorf("%w: invalid or incomplete runner response", ErrRunnerUnavailable)
		}
	}
	return nil
}

// runnerErrorCode extracts a stable error code from this runner's bounded JSON
// error envelope. Arbitrary gateway pages or unknown codes are ignored so the
// caller falls back to status-only classification.
func runnerErrorCode(raw []byte) string {
	if len(raw) == 0 || len(raw) > 16<<10 || !utf8.Valid(raw) {
		return ""
	}
	var envelope struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &envelope) != nil || strings.TrimSpace(envelope.Error) == "" {
		return ""
	}
	switch envelope.Code {
	case "worker_retiring", "policy_fenced", "lease_invalid", "admission_rejected",
		"untrusted_run", "bad_request", "docker_unavailable", "proxy_blocked", "backend_error":
		return envelope.Code
	default:
		return ""
	}
}

type proxyUpdateReceipt struct {
	OK bool `json:"ok"`
}

func runnerResponseLimit(out any) int64 {
	switch out.(type) {
	case *ExecResponse:
		// Two streams. One input byte can become a six-byte JSON escape.
		return 2*6*MaxOutputBytes + 4096
	case *MCPResponse:
		return 6*MCPMaxBytes + 4096
	case *RunnerMetrics:
		return 4 << 20
	default:
		return 64 << 10
	}
}

func decodeRunnerResponse(raw []byte, out any) bool {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' || !utf8.Valid(raw) {
		return false
	}
	// Do not return a partially decoded receipt to a caller on failure.
	target := reflect.ValueOf(out)
	if target.Kind() != reflect.Pointer || target.IsNil() {
		return false
	}
	typ := target.Elem().Type()
	value := reflect.New(typ)
	if err := json.Unmarshal(raw, value.Interface()); err != nil {
		return false
	}
	switch out.(type) {
	case *RunnerMetrics, *MCPResponse:
		// Metrics and MCP schemas include provider-defined JSON.
	default:
		if !validRunnerFields(raw, typ) {
			return false
		}
	}
	target.Elem().Set(value.Elem())
	return true
}

// Health calls GET /v1/health.
func (c *Client) Health(ctx context.Context) (HealthResponse, error) {
	var out HealthResponse
	err := c.doJSON(ctx, http.MethodGet, "/v1/health", nil, &out)
	if err == nil && c.isolation != "" && (out.RunIsolation != c.isolation || out.LeaseProtocol != protocolForIsolation(c.isolation)) {
		err = fmt.Errorf("%w: incompatible runner lease protocol or run isolation", ErrRunnerUnavailable)
	}
	return out, err
}

// Exec calls POST /v1/tasks/{id}/exec.
func (c *Client) Exec(ctx context.Context, taskID string, req ExecRequest) (ExecResponse, error) {
	if err := ValidateTaskID(taskID); err != nil {
		return ExecResponse{}, err
	}
	var out ExecResponse
	err := c.executionRequest(ctx, taskID, "exec", req.PolicyRevision, req, &out)
	return out, err
}

// Kill calls POST /v1/tasks/{id}/kill.
func (c *Client) Kill(ctx context.Context, taskID string) (KillResponse, error) {
	if err := ValidateTaskID(taskID); err != nil {
		return KillResponse{}, err
	}
	var out KillResponse
	err := c.doJSON(ctx, http.MethodPost, "/v1/tasks/"+url.PathEscape(taskID)+"/kill", nil, &out)
	if err == nil && (!out.Killed || c.isolation != "" && out.Consumer != taskID) {
		err = fmt.Errorf("%w: kill was not confirmed", ErrRunnerUnavailable)
	}
	return out, err
}

// Delete calls DELETE /v1/tasks/{id}.
func (c *Client) Delete(ctx context.Context, taskID string) (DeleteResponse, error) {
	if err := ValidateTaskID(taskID); err != nil {
		return DeleteResponse{}, err
	}
	var out DeleteResponse
	err := c.doJSON(ctx, http.MethodDelete, "/v1/tasks/"+url.PathEscape(taskID), nil, &out)
	if err == nil && (!out.Deleted || c.isolation != "" && out.Consumer != taskID) {
		err = fmt.Errorf("%w: deletion was not confirmed", ErrRunnerUnavailable)
	}
	return out, err
}

// SetUpstreamProxy pushes the current upstream egress proxy configuration to safeguard-runner.
func (c *Client) SetUpstreamProxy(ctx context.Context, cfg UpstreamProxyConfig) error {
	var out proxyUpdateReceipt
	if err := c.doJSON(ctx, http.MethodPut, "/v1/upstream-proxy", cfg, &out); err != nil {
		return err
	}
	if !out.OK {
		return fmt.Errorf("%w: upstream proxy update was not confirmed", ErrRunnerUnavailable)
	}
	return nil
}
