package agent

import (
	"context"
	"sync/atomic"
)

// ProxyIsolationGuard enforces fail-closed IP isolation whenever a global proxy
// or proxy pool is configured so tools refuse to fall back to direct egress.
type ProxyIsolationGuard struct {
	IsConfigured  func() bool
	Check         func(ctx context.Context) error
	OnUnavailable func(taskID string, err error)
}

var activeProxyIsolationGuard atomic.Pointer[ProxyIsolationGuard]

// SetProxyIsolationGuard installs (or clears when nil) the process-wide proxy isolation guard.
func SetProxyIsolationGuard(g *ProxyIsolationGuard) {
	activeProxyIsolationGuard.Store(g)
}

// CurrentProxyIsolationGuard returns the active proxy isolation guard, if any.
func CurrentProxyIsolationGuard() *ProxyIsolationGuard {
	return activeProxyIsolationGuard.Load()
}

// ProxyIsolationRequired reports whether a global egress proxy or proxy pool is currently configured.
func ProxyIsolationRequired() bool {
	g := activeProxyIsolationGuard.Load()
	return g != nil && g.IsConfigured != nil && g.IsConfigured()
}

// CheckProxyIsolation verifies proxy availability before outbound tool calls.
// On non-canceled failure for a task context, OnUnavailable pauses the task.
func CheckProxyIsolation(ctx context.Context) error {
	g := activeProxyIsolationGuard.Load()
	if g == nil || g.Check == nil {
		return nil
	}
	if err := g.Check(ctx); err != nil {
		if ctx == nil || ctx.Err() == nil {
			if info, ok := SandboxRunInfoFromContext(ctx); ok && info.TaskID != "" && g.OnUnavailable != nil {
				g.OnUnavailable(info.TaskID, err)
			}
		}
		return err
	}
	return nil
}
