package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/intercept"
	"github.com/telagod/safeguard/sandbox"
)

// SandboxClient is the subset of *sandbox.Client used by the panel server & engine.
type SandboxClient interface {
	Health(ctx context.Context) (sandbox.HealthResponse, error)
	Exec(ctx context.Context, taskID string, req sandbox.ExecRequest) (sandbox.ExecResponse, error)
	Kill(ctx context.Context, taskID string) (sandbox.KillResponse, error)
	Delete(ctx context.Context, taskID string) (sandbox.DeleteResponse, error)
}

// pauseCauseCode extracts the persisted pause reason code from an error.
func pauseCauseCode(err error) string {
	if err == nil {
		return ""
	}
	var ac *agent.AbortCause
	if errors.As(err, &ac) {
		return ac.Code
	}
	if errors.Is(err, sandbox.ErrRunnerUnavailable) {
		return agent.AbortSandboxUnavailable.Code
	}
	return ""
}

// pauseTaskForSandboxFailure shares the task-control transition so runtime, UI
// and persisted pause state agree. Deletion/terminal guards still apply.
func (s *Server) pauseTaskForSandboxFailure(taskID string, runnerErr error) {
	task, ok := s.m.Task(taskID)
	if !ok {
		return
	}
	log.Printf("[sandbox] runner unavailable for task %s (%v): pausing task (no local fallback)", taskID, runnerErr)
	if _, err := s.applyTaskControlWithCause(task, "pause", agent.AbortSandboxUnavailable); err != nil {
		log.Printf("[sandbox] task %s pause: %v", taskID, err)
	}
}

// WithSandbox configures the panel's sandbox execution mode ("required" or "off")
// and its safeguard-runner client (CONTRACT.md §6).
func WithSandbox(client SandboxClient, mode string) Option {
	return func(s *Server) {
		s.sandboxClient = client
		s.sandboxMode = mode
	}
}

// LogSandboxOffBanner logs one prominent startup warning when SAFEGUARD_SANDBOX=off
// is explicitly selected (CONTRACT.md §6).
func LogSandboxOffBanner() {
	bar := strings.Repeat("!", 78)
	log.Print("[sandbox] " + bar)
	log.Print("[sandbox] !! WARNING: SANDBOX IS OFF (SAFEGUARD_SANDBOX=off) — EXPLICIT DEGRADED MODE.")
	log.Print("[sandbox] !! Agent commands will execute locally on the panel container instead of")
	log.Print("[sandbox] !! isolated per-task safeguard-worker containers. Do not use with untrusted endpoints.")
	log.Print("[sandbox] " + bar)
}

// checkSandboxReady verifies safeguard-runner is reachable and connected to Docker
// before starting a task in SAFEGUARD_SANDBOX=required mode.
func (s *Server) checkSandboxReady(ctx context.Context) error {
	if s.sandboxMode != sandbox.ModeRequired {
		return nil
	}
	if s.sandboxClient == nil {
		return fmt.Errorf("%w: SAFEGUARD_SANDBOX=required but no runner client is configured (set SAFEGUARD_RUNNER_URL and SAFEGUARD_RUNNER_TOKEN)", sandbox.ErrRunnerUnavailable)
	}
	hctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	h, err := s.sandboxClient.Health(hctx)
	if err != nil {
		return fmt.Errorf("cannot start task: sandbox runner unavailable (%w)", err)
	}
	if !h.OK || !h.Docker {
		return fmt.Errorf("cannot start task: %w (health ok=%v docker=%v)", sandbox.ErrDockerUnavailable, h.OK, h.Docker)
	}
	return nil
}

// workerPublicEgressNoApproval reports whether sandboxed workers are configured
// to access public targets without per-host approval (global/task block rules
// and private/loopback/metadata hard-denies still hold).
func workerPublicEgressNoApproval(pg *db.DB) bool {
	if intercept.WorkerPublicEgressEnvDisabled() || pg == nil {
		return false
	}
	v, ok, err := pg.GetSetting("worker_public_egress_no_approval")
	if err != nil || !ok {
		return false
	}
	return v == "true" || v == "1"
}

// attachSourceTaskRefresh wires live RefreshScope, RefreshEgress, and
// ResolveScope callbacks reading srcTaskID while keeping info.TaskID unchanged.
func attachSourceTaskRefresh(info *agent.SandboxRunInfo, pg *db.DB, dataDir, srcTaskID string) {
	if info == nil || pg == nil || strings.TrimSpace(srcTaskID) == "" {
		return
	}
	info.DispatchRevision = func(ctx context.Context, consumer string) (int64, error) {
		taskID, err := strconv.ParseInt(srcTaskID, 10, 64)
		if err != nil || taskID <= 0 {
			return 0, db.ErrSandboxRevocationPending
		}
		return pg.SandboxDispatchRevision(ctx, taskID, consumer)
	}
	info.ResolveScope = func() ([]string, []string) {
		fresh, _ := taskSandboxRunInfoChecked(pg, dataDir, srcTaskID)
		return fresh.ScopeDomains, fresh.ScopeCIDRs
	}
	info.RefreshScope = func(ctx context.Context) ([]string, []string, error) {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		fresh, err := taskSandboxRunInfoChecked(pg, dataDir, srcTaskID)
		if err != nil {
			return nil, nil, err
		}
		return fresh.ScopeDomains, fresh.ScopeCIDRs, nil
	}
	info.RefreshEgress = func(ctx context.Context) ([]string, []string, bool, []sandbox.EgressDenyRule, error) {
		if err := ctx.Err(); err != nil {
			return nil, nil, false, nil, err
		}
		fresh, err := taskSandboxRunInfoChecked(pg, dataDir, srcTaskID)
		if err != nil {
			return nil, nil, false, nil, err
		}
		return fresh.ScopeDomains, fresh.ScopeCIDRs, fresh.AllowPublicEgress, fresh.DenyRules, nil
	}
}

// taskSandboxRunInfo builds the per-task sandbox metadata (including scope
// domains and CIDRs for the per-task egress proxy) from PostgreSQL.
func taskSandboxRunInfo(pg *db.DB, dataDir, taskID string) agent.SandboxRunInfo {
	// A read error leaves the scope narrower, which the deny-by-default proxy
	// turns into a denial, so the error is not needed here.
	info, _ := taskSandboxRunInfoChecked(pg, dataDir, taskID)
	attachSourceTaskRefresh(&info, pg, dataDir, taskID)
	info.NetworkAccessRules = func(ctx context.Context) ([]db.AssetInterceptRule, error) {
		if pg == nil {
			return nil, errors.New("no database")
		}
		tid, err := strconv.ParseInt(taskID, 10, 64)
		if err != nil || tid <= 0 {
			return nil, fmt.Errorf("invalid task id %q", taskID)
		}
		var enabled bool
		if err := pg.QueryRowContext(ctx, `SELECT target_gate FROM tasks WHERE id=$1`, tid).Scan(&enabled); err != nil {
			return nil, err
		}
		// Declarations must not ask an operator to approve an explicitly blocked
		// destination even when runtime target-gate enforcement is disabled.
		rules, err := pg.ListAssetInterceptRules()
		if err != nil {
			return nil, err
		}
		block, _, err := pg.Assets().TaskInterceptRulesSplit(tid)
		if err != nil {
			return nil, err
		}
		return append(rules, block...), nil
	}
	return info
}

// taskSandboxRunInfoChecked is taskSandboxRunInfo plus the read errors it met.
// The returned scope is the same either way; a caller that persists the scope
// (the egress-guard export) uses the error to refuse a partial result.
func taskSandboxRunInfoChecked(pg *db.DB, dataDir, taskID string) (agent.SandboxRunInfo, error) {
	info := agent.SandboxRunInfo{
		TaskID:  taskID,
		RunDir:  "main",
		TaskDir: filepath.Join(dataDir, "tasks", taskID),
	}
	if pg == nil {
		return info, errors.New("no database")
	}
	tid, err := strconv.ParseInt(taskID, 10, 64)
	if err != nil || tid <= 0 {
		return info, fmt.Errorf("invalid task id %q", taskID)
	}
	var errs []error
	seenDom := map[string]bool{}
	seenCIDR := map[string]bool{}
	addDom := func(d string) {
		d = strings.ToLower(strings.TrimSpace(d))
		d = strings.TrimPrefix(d, "*.")
		d = strings.TrimPrefix(d, ".")
		if d != "" && !seenDom[d] {
			seenDom[d] = true
			info.ScopeDomains = append(info.ScopeDomains, d)
		}
	}
	addCIDR := func(c string) {
		c = strings.TrimSpace(c)
		if c != "" && !seenCIDR[c] {
			seenCIDR[c] = true
			info.ScopeCIDRs = append(info.ScopeCIDRs, c)
		}
	}
	var companyIDs, collectionIDs []int64
	seenComp := map[int64]bool{}
	seenCol := map[int64]bool{}
	if rows, err := pg.Query(`SELECT kind, COALESCE(domain,''), COALESCE(net::text,''), COALESCE(value,''), COALESCE(company_id,0), COALESCE(collection_id,0) FROM task_scope WHERE task_id=$1 AND approved_by_operator=true AND COALESCE(expanded,false)=false`, tid); err == nil {
		defer rows.Close()
		for rows.Next() {
			var kind, dom, netStr, val string
			var compID, colID int64
			if err := rows.Scan(&kind, &dom, &netStr, &val, &compID, &colID); err != nil {
				errs = append(errs, fmt.Errorf("task_scope: %w", err))
			} else {
				switch kind {
				case "company":
					if compID > 0 && !seenComp[compID] {
						seenComp[compID] = true
						companyIDs = append(companyIDs, compID)
					}
				case "collection":
					if colID > 0 && !seenCol[colID] {
						seenCol[colID] = true
						collectionIDs = append(collectionIDs, colID)
					}
				case "domain", "root_domain", "subdomain":
					if dom != "" {
						addDom(dom)
					} else {
						addDom(val)
					}
				case "cidr", "ip", "ip_range":
					if netStr != "" {
						addCIDR(netStr)
					} else {
						addCIDR(val)
					}
				}
			}
		}
		if err := rows.Err(); err != nil {
			errs = append(errs, fmt.Errorf("task_scope: %w", err))
		}
	} else {
		errs = append(errs, fmt.Errorf("task_scope: %w", err))
	}
	// Company grants are frozen at operator-approval time in task_scope_egress.
	// Reading live company_scope/assets here let the planner's add_company_scope
	// widen an approved task's egress without a new operator decision.
	for _, cid := range companyIDs {
		entries, err := pg.CompanyEgressForTask(tid, cid)
		if err != nil {
			errs = append(errs, fmt.Errorf("task_scope_egress: %w", err))
			continue
		}
		for _, e := range entries {
			switch e.Kind {
			case "domain":
				addDom(e.Value)
			case "cidr":
				addCIDR(e.Value)
			}
		}
	}
	for _, colID := range collectionIDs {
		entries, err := pg.CollectionEgressForTask(tid, colID)
		if err != nil {
			errs = append(errs, fmt.Errorf("task_scope_egress: %w", err))
			continue
		}
		for _, e := range entries {
			switch e.Kind {
			case "domain":
				addDom(e.Value)
			case "cidr":
				addCIDR(e.Value)
			}
		}
	}
	if rows, err := pg.Query(`SELECT kind, pattern FROM task_intercept_rules WHERE task_id=$1 AND enabled=true AND action='allow'`, tid); err == nil {
		defer rows.Close()
		for rows.Next() {
			var kind, pat string
			if err := rows.Scan(&kind, &pat); err != nil {
				errs = append(errs, fmt.Errorf("task_intercept_rules: %w", err))
			} else {
				switch kind {
				case "exact_domain":
					if host := db.CanonicalInterceptDomain(pat); host != "" {
						addDom(sandbox.ExactDomainPrefix + host)
					}
				case "domain_suffix":
					addDom(pat)
				// The single-address kind is exact_ip (asset_intercept_match.go);
				// NewEgressPolicy reads a bare address as a host prefix.
				case "cidr", "exact_ip":
					addCIDR(pat)
				}
			}
		}
		if err := rows.Err(); err != nil {
			errs = append(errs, fmt.Errorf("task_intercept_rules: %w", err))
		}
	} else {
		errs = append(errs, fmt.Errorf("task_intercept_rules: %w", err))
	}
	// Blocks apply to explicit grants too. A failed deny-list read must
	// never turn a partial policy into a broader allow-list.
	{
		var rawDeny []sandbox.EgressDenyRule
		denyFailed := false
		if globalRules, err := pg.ListAssetInterceptRules(); err != nil {
			denyFailed = true
			errs = append(errs, fmt.Errorf("asset_intercept_rules: %w", err))
		} else {
			for _, r := range globalRules {
				if !r.Enabled {
					continue
				}
				switch r.Kind {
				case "exact_domain", "domain_suffix", "fuzzy_domain", "exact_ip", "cidr", "fuzzy_ip":
					rawDeny = append(rawDeny, sandbox.EgressDenyRule{Kind: r.Kind, Pattern: r.Pattern})
				}
			}
		}
		if taskBlocks, _, err := pg.Assets().TaskInterceptRulesSplit(tid); err != nil {
			denyFailed = true
			errs = append(errs, fmt.Errorf("task_intercept_rules(block): %w", err))
		} else {
			for _, r := range taskBlocks {
				if !r.Enabled {
					continue
				}
				switch r.Kind {
				case "exact_domain", "domain_suffix", "fuzzy_domain", "exact_ip", "cidr", "fuzzy_ip":
					rawDeny = append(rawDeny, sandbox.EgressDenyRule{Kind: r.Kind, Pattern: r.Pattern})
				}
			}
		}
		if !denyFailed {
			if canonDeny, err := sandbox.ValidateDenyRules(rawDeny); err != nil {
				errs = append(errs, fmt.Errorf("deny_rules: %w", err))
			} else {
				info.AllowPublicEgress = workerPublicEgressNoApproval(pg)
				info.DenyRules = canonDeny
			}
		}
	}
	if len(errs) > 0 {
		info.ScopeDomains, info.ScopeCIDRs = nil, nil
		info.AllowPublicEgress = false
	}
	return info, errors.Join(errs...)
}

// emptyEgressScopeWarning describes the chat-spawn scope trap (#830): the task
// carries task_scope rows, but none of them widen the sandbox egress
// allowlist (agent-stamped rows are coverage-only until an operator approves
// them), so the per-task proxy starts empty and denies every connection. ""
// when there is nothing to warn about.
func emptyEgressScopeWarning(pg *db.DB, tid int64, info agent.SandboxRunInfo) string {
	if pg == nil || tid <= 0 || info.AllowPublicEgress || len(info.ScopeDomains) > 0 || len(info.ScopeCIDRs) > 0 {
		return ""
	}
	var n int
	if err := pg.QueryRow(`SELECT count(*) FROM task_scope WHERE task_id=$1`, tid).Scan(&n); err != nil || n == 0 {
		return ""
	}
	return fmt.Sprintf("sandbox egress empty: this task has %d scope row(s), but none currently grant egress, so every connection from the sandbox will be denied. Agent-added scope is coverage-only until an operator approves it; once the scope is approved, the egress proxy is recreated with the new allowlist without restarting the task.", n)
}

// autoResumeInterruptedTasks resumes tasks paused by a platform outage (sandbox
// runner or proxy pool) once the platform is healthy again. Operator pauses
// carry a different pause_cause and are never touched.
func (s *Server) autoResumeInterruptedTasks() {
	s.autoResumeInterruptedTasksThrottled(nil)
}

// autoResumeInterruptedTasksThrottled is the runtime watcher variant. A task
// that fails to resume (for example while cleanup is still unconfirmed) is not
// retried more than once every two minutes.
func (s *Server) autoResumeInterruptedTasksThrottled(lastAttempt map[int64]time.Time) {
	if s == nil || s.m == nil || s.m.pg == nil {
		return
	}
	for _, cause := range []string{agent.AbortSandboxUnavailable.Code, agent.AbortProxyUnavailable.Code} {
		ids, err := s.m.pg.ListPausedTaskIDsByCause(cause)
		if err != nil {
			log.Printf("[engine] list paused tasks for %s auto-resume: %v", cause, err)
			continue
		}
		for _, id := range ids {
			if lastAttempt != nil {
				if last, ok := lastAttempt[id]; ok && time.Since(last) < 2*time.Minute {
					continue
				}
				lastAttempt[id] = time.Now()
			}
			task, ok := s.m.Task(strconv.FormatInt(id, 10))
			if !ok {
				continue
			}
			if s.engine.StopUnconfirmed(task.ID) || s.engine.IsDeleting(task.ID) {
				continue
			}
			if _, err := s.applyTaskControlWithCause(task, "resume", nil); err != nil {
				log.Printf("[engine] auto-resume task %d after %s recovery failed: %v", id, cause, err)
				continue
			}
			log.Printf("[engine] auto-resumed task %d after %s recovery", id, cause)
		}
	}
}

// watchSandboxRecovery periodically resumes outage-paused tasks once the
// runner reports a healthy Docker backend. Startup recovery alone left tasks
// paused forever after a transient runner restart or retirement race.
func (s *Server) watchSandboxRecovery() {
	if s == nil || s.m == nil || s.m.pg == nil || s.ctx == nil {
		return
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	lastAttempt := map[int64]time.Time{}
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			if s.ctx.Err() != nil || !s.ownsDispatch() || s.sandboxMode != sandbox.ModeRequired || s.sandboxClient == nil {
				continue
			}
			hctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
			h, err := s.sandboxClient.Health(hctx)
			cancel()
			if err != nil || !h.OK || !h.Docker {
				continue
			}
			s.autoResumeInterruptedTasksThrottled(lastAttempt)
		}
	}
}
