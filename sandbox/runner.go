package sandbox

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Backend is the container lifecycle backend used by RunnerServer (DockerBackend in production,
// fake backend in unit tests).
type Backend interface {
	Ping(ctx context.Context) error
	Recover(ctx context.Context) (int, error)
	WorkerCount() int
	Exec(ctx context.Context, taskID string, req ExecRequest) (ExecResponse, error)
	Kill(ctx context.Context, taskID string) error
	Delete(ctx context.Context, taskID string) error
}

// RunnerServer implements the pinned HTTP API from CONTRACT.md §3.
type RunnerServer struct {
	owner     *ActiveRunner // coordinates HTTP and delayed cleanup with lock release
	isolation string
	fences    sync.Map // sandbox ID -> *policyFence
	fenceDir  string   // durable revision state, initialized before serving
	token     string
	version   string
	backend   Backend
	mux       *http.ServeMux
}

// NewRunnerServer builds an authenticated RunnerServer. Empty token is refused.
func NewRunnerServer(token, version string, backend Backend) (*RunnerServer, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, errors.New("SAFEGUARD_RUNNER_TOKEN is required")
	}
	if version == "" {
		version = "dev"
	}
	rs := &RunnerServer{
		token:   token,
		version: version,
		backend: backend,
		mux:     http.NewServeMux(),
	}
	if _, managed := backend.(managedLeaseBackend); managed {
		if err := rs.RequireExecutionLeases(); err != nil {
			return nil, err
		}
	}
	rs.mux.HandleFunc("POST /v1/tasks/{id}/mcp", rs.withAuth(rs.handleMCP))
	rs.mux.HandleFunc("PUT /v1/upstream-proxy", rs.withAuth(rs.handleSetUpstreamProxy))
	rs.mux.HandleFunc("GET /v1/health", rs.withAuth(rs.handleHealth))
	rs.mux.HandleFunc("GET /v1/metrics", rs.withAuth(rs.handleMetrics))
	rs.mux.HandleFunc("POST /v1/tasks/{id}/exec", rs.withAuth(rs.handleExec))
	rs.mux.HandleFunc("POST /v2/tasks/{id}/lease", rs.withAuth(rs.handleLease))
	rs.mux.HandleFunc("POST /v2/tasks/{id}/exec", rs.withAuth(rs.handleExec))
	rs.mux.HandleFunc("POST /v2/tasks/{id}/mcp", rs.withAuth(rs.handleMCP))
	rs.mux.HandleFunc("POST /v1/tasks/{id}/revoke", rs.withAuth(rs.handleRevoke))
	rs.mux.HandleFunc("POST /v1/tasks/{id}/kill", rs.withAuth(rs.handleKill))
	rs.mux.HandleFunc("DELETE /v1/tasks/{id}", rs.withAuth(rs.handleDelete))
	return rs, nil
}

// Handler returns the HTTP handler for safeguard-runner.
func (rs *RunnerServer) Handler() http.Handler { return rs.mux }

func (rs *RunnerServer) withAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "Bearer ") {
			writeRunnerErr(w, http.StatusUnauthorized, "missing bearer token")
			return
		}
		got := strings.TrimPrefix(auth, "Bearer ")
		if subtle.ConstantTimeCompare([]byte(got), []byte(rs.token)) != 1 {
			writeRunnerErr(w, http.StatusUnauthorized, "invalid bearer token")
			return
		}
		next(w, r)
	}
}

func (rs *RunnerServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	dockerOK := rs.backend != nil && rs.backend.Ping(r.Context()) == nil
	workers := 0
	if rs.backend != nil {
		workers = rs.backend.WorkerCount()
	}
	resp := HealthResponse{
		RunIsolation: rs.isolation,
		OK:           dockerOK,
		Docker:       dockerOK,
		Workers:      workers,
		Version:      rs.version,
	}
	if rs.isolation != "" {
		resp.LeaseProtocol = protocolForIsolation(rs.isolation)
	}
	if !dockerOK {
		writeRunnerJSON(w, http.StatusConflict, resp)
		return
	}
	writeRunnerJSON(w, http.StatusOK, resp)
}

// Read the complete bounded document before admission. A valid prefix of a
// larger request must never stand in for a policy. Do not echo the body or
// parser errors because requests may contain credentials.
func readRunnerJSON[T any](w http.ResponseWriter, r *http.Request, limit int64, out *T) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil || !utf8.Valid(raw) {
		return false
	}
	var value T
	if json.Unmarshal(raw, &value) != nil {
		return false
	}
	if !validRunnerFields(raw, reflect.TypeFor[T]()) {
		return false
	}
	*out = value
	return true
}

// Call after unmarshalling a complete document to check field identities
// on both requests and control receipts.
func validRunnerFields(raw []byte, typ reflect.Type) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // opaque MCP input may contain numbers outside float64
	return checkRunnerJSONFields(dec, typ)
}

// Unmarshal checks syntax, types, nesting depth and EOF, but accepts repeated
// keys and case-insensitive aliases. Match the exact JSON tags of runner
// structs. Environment keys and opaque MCP arguments are case-sensitive data.
// Only the opaque arguments may contain JSON null.
func checkRunnerJSONFields(d *json.Decoder, typ reflect.Type) bool {
	if typ == reflect.TypeFor[json.RawMessage]() {
		typ = nil
	}
	token, err := d.Token()
	if err != nil {
		return false
	}
	switch token {
	case nil:
		return typ == nil
	case json.Delim('['):
		var elem reflect.Type
		if typ != nil {
			if typ.Kind() != reflect.Slice {
				return false
			}
			elem = typ.Elem()
		}
		for d.More() {
			if !checkRunnerJSONFields(d, elem) {
				return false
			}
		}
	case json.Delim('{'):
		seen := make(map[string]bool)
		for d.More() {
			k, err := d.Token()
			name, ok := k.(string)
			if err != nil || !ok || seen[name] {
				return false
			}
			seen[name] = true
			var field reflect.Type
			switch {
			case typ == nil:
			case typ.Kind() == reflect.Map:
				field = typ.Elem()
			case typ.Kind() == reflect.Struct:
				for i := 0; i < typ.NumField(); i++ {
					f := typ.Field(i)
					key, _, _ := strings.Cut(f.Tag.Get("json"), ",")
					if f.IsExported() && key != "" && key != "-" && key == name {
						field = f.Type
						break
					}
				}
				if field == nil {
					return false
				}
			default:
				return false
			}
			if !checkRunnerJSONFields(d, field) {
				return false
			}
		}
		// A missing exit status must never imply a successful command.
		if typ == reflect.TypeFor[ExecResponse]() && !seen["exit_code"] {
			return false
		}
	default:
		return true
	}
	_, err = d.Token() // closing delimiter
	return err == nil
}

// An accepted result remains admitted until it is sent. A stalled reader
// must not prevent revocation from draining that call. Start the write budget
// only after execution, never during backend setup or a long command.
const runnerReplyTimeout = 15 * time.Second

func boundRunnerReply(ctx context.Context, w http.ResponseWriter) func() {
	ctl := http.NewResponseController(w)
	if err := ctl.SetWriteDeadline(time.Now().Add(runnerReplyTimeout)); err != nil {
		// In-memory response recorders have no underlying connection.
		return func() {}
	}
	var stop func() bool
	var interrupted chan struct{}
	if ctx.Err() == nil {
		interrupted = make(chan struct{})
		stop = context.AfterFunc(ctx, func() {
			defer close(interrupted)
			_ = ctl.SetWriteDeadline(time.Now())
		})
	}
	return func() {
		// Flush while the deadline is still in force, then stop the callback
		// before releasing admission or reusing the connection. A call
		// already cancelled before writing can still send its 409 response.
		err := ctl.Flush()
		if stop != nil && !stop() {
			<-interrupted
		}
		if err == nil || errors.Is(err, http.ErrNotSupported) {
			_ = ctl.SetWriteDeadline(time.Time{})
		}
	}
}

func (rs *RunnerServer) handleExec(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	if err := ValidateTaskID(taskID); err != nil {
		writeRunnerErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var req ExecRequest
	if !readRunnerJSON(w, r, 1<<20, &req) {
		writeRunnerErr(w, http.StatusBadRequest, "invalid exec request")
		return
	}
	var digest string
	if rs.isolation == ModeRequired {
		digest = executionDigest(req)
	}
	if err := ValidateExecRequest(&req); err != nil {
		writeRunnerErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.droppedScope > 0 {
		log.Printf("[runner] task %s: dropped %d invalid scope entries", taskID, req.droppedScope)
	}
	ctx, release, err := rs.admit(r, taskID, req.PolicyRevision, digest)
	if err != nil {
		switch {
		case errors.Is(err, errWorkerRetiring):
			writeRunnerErrCode(w, http.StatusTooEarly, "worker_retiring", err.Error())
		case errors.Is(err, errPolicyFenced):
			writeRunnerErrCode(w, http.StatusConflict, "policy_fenced", err.Error())
		default:
			writeRunnerErrCode(w, http.StatusConflict, "admission_rejected", "execution admission rejected")
		}
		return
	}
	defer release()
	req.leased = rs.isolation != ""
	if rs.isolation == ModeRequired {
		if err := req.applyRunPolicy(true); err != nil {
			release()
			defer boundRunnerReply(ctx, w)()
			rs.writeBackendErr(w, taskID, err)
			return
		}
		// The backend verifies the directory under its lifecycle lock after
		// queued calls reach the head and before it binds or reuses a worker.
	}
	res, err := rs.backend.Exec(ctx, taskID, req)
	defer boundRunnerReply(ctx, w)()
	if !rs.resultAllowed(ctx, r, taskID) {
		release()
		writeRunnerErrCode(w, http.StatusConflict, "policy_fenced", "execution lease expired or revoked")
		return
	}
	if err != nil {
		rs.writeBackendErr(w, taskID, err)
		return
	}
	if rs.isolation == ModeRequired && res.ExitCode == 125 && strings.HasPrefix(res.Stderr, "run isolation unavailable:") {
		writeRunnerErrCode(w, http.StatusConflict, "untrusted_run", "worker could not enforce run isolation")
		return
	}
	writeRunnerJSON(w, http.StatusOK, res)
}

func (rs *RunnerServer) handleKill(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	if err := ValidateTaskID(taskID); err != nil {
		writeRunnerErr(w, http.StatusBadRequest, err.Error())
		return
	}
	stop := rs.backend.Kill
	if rs.isolation != "" {
		stop = rs.verifiedDelete
	}
	if err := rs.drainConsumer(r.Context(), taskID, 0, stop); err != nil {
		rs.writeBackendErr(w, taskID, err)
		return
	}
	writeRunnerJSON(w, http.StatusOK, KillResponse{Killed: true, Consumer: taskID})
}

func (rs *RunnerServer) handleDelete(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	if err := ValidateTaskID(taskID); err != nil {
		writeRunnerErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := rs.drainConsumer(r.Context(), taskID, 0, rs.verifiedDelete); err != nil {
		rs.writeBackendErr(w, taskID, err)
		return
	}
	writeRunnerJSON(w, http.StatusOK, DeleteResponse{Deleted: true, Consumer: taskID})
}

func (rs *RunnerServer) writeBackendErr(w http.ResponseWriter, taskID string, err error) {
	switch {
	case errors.Is(err, errUntrustedRun):
		if taskID != "" {
			log.Printf("[runner] task %s: run directory verification failed", taskID)
		} else {
			log.Print("[runner] run directory verification failed")
		}
		writeRunnerErrCode(w, http.StatusConflict, "untrusted_run", errUntrustedRun.Error())
	case errors.Is(err, ErrBadRequest):
		writeRunnerErrCode(w, http.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, ErrNotFound):
		writeRunnerErrCode(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, ErrDockerUnavailable):
		writeRunnerErrCode(w, http.StatusConflict, "docker_unavailable", err.Error())
	case errors.Is(err, ErrProxyBlocked):
		writeRunnerErrCode(w, http.StatusBadGateway, "proxy_blocked", err.Error())
	default:
		// A runtime or filesystem error can contain request data, paths
		// or credentials. Keep the error category, never its raw body.
		log.Printf("[runner] backend operation failed (%T)", err)
		writeRunnerErrCode(w, http.StatusInternalServerError, "backend_error", "runner backend operation failed")
	}
}

type upstreamProxyBackend interface {
	SetUpstreamProxy(ctx context.Context, cfg UpstreamProxyConfig) error
}

func (rs *RunnerServer) handleSetUpstreamProxy(w http.ResponseWriter, r *http.Request) {
	var cfg UpstreamProxyConfig
	if !readRunnerJSON(w, r, 1<<20, &cfg) || strings.TrimSpace(cfg.Mode) == "" {
		writeRunnerErr(w, http.StatusBadRequest, "invalid upstream proxy request")
		return
	}
	if err := ValidateUpstreamProxyConfig(cfg); err != nil {
		writeRunnerErr(w, http.StatusBadRequest, err.Error())
		return
	}
	ub, ok := rs.backend.(upstreamProxyBackend)
	if !ok {
		writeRunnerErr(w, http.StatusNotImplemented, "upstream proxy backend unsupported")
		return
	}
	if err := ub.SetUpstreamProxy(r.Context(), cfg); err != nil {
		rs.writeBackendErr(w, "", err)
		return
	}
	writeRunnerJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func writeRunnerJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeRunnerErr(w http.ResponseWriter, code int, msg string) {
	writeRunnerErrCode(w, code, "", msg)
}

// writeRunnerErrCode adds a stable machine-readable category to the bounded
// JSON error envelope. The panel uses it to distinguish a retiring worker or a
// policy fence from a real Docker outage without trusting arbitrary bodies.
func writeRunnerErrCode(w http.ResponseWriter, code int, errCode, msg string) {
	payload := map[string]string{"error": msg}
	if errCode != "" {
		payload["code"] = errCode
	}
	writeRunnerJSON(w, code, payload)
}
