package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/selfupdate"
)

// WithSelfUpdater overrides the Updater used by /api/system/update/* (intended for tests).
func WithSelfUpdater(u *selfupdate.Updater) Option {
	return func(s *Server) {
		s.selfUpdater = u
	}
}

// WithShutdownFunc registers a callback triggered when a bare-metal update requires a process restart.
func WithShutdownFunc(fn func(error)) Option {
	return func(s *Server) {
		s.shutdownCause = fn
	}
}

// UpdateRestartRequested reports whether shutdown was initiated for a self-update restart (exit 75).
func (s *Server) UpdateRestartRequested() bool {
	return s != nil && s.updateRestart.Load()
}

func (s *Server) updater() *selfupdate.Updater {
	if s != nil && s.selfUpdater != nil {
		return s.selfUpdater
	}
	dataDir := ""
	if s != nil && s.m != nil {
		dataDir = s.m.dir
	}
	s.selfUpdater = selfupdate.NewUpdater(dataDir)
	return s.selfUpdater
}

func (s *Server) updateTokenAndClient(timeout time.Duration) (string, *http.Client, error) {
	token := ""
	if s != nil && s.m != nil && s.m.pg != nil {
		if v, ok, err := s.m.pg.GetSetting("update_github_token"); err == nil && ok {
			token = v
		}
	}
	client, err := s.outboundHTTPClient("", nil, timeout)
	return token, client, err
}

func (s *Server) systemUpdateStatusHandler(w http.ResponseWriter, r *http.Request) {
	u := s.updater()
	writeJSON(w, 200, u.StatusSnapshot(BuildVersion))
}

func (s *Server) systemUpdateCheckHandler(w http.ResponseWriter, r *http.Request) {
	u := s.updater()
	token, client, err := s.updateTokenAndClient(20 * time.Second)
	if err != nil {
		writeErr(w, 503, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	st, _, err := u.CheckLatest(ctx, client, BuildVersion, token)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, st)
}

func (s *Server) triggerRestartIfHooked() {
	s.updateRestart.Store(true)
	if s.shutdownCause != nil {
		go func() {
			time.Sleep(150 * time.Millisecond)
			s.shutdownCause(agent.AbortShutdown)
		}()
	}
}

func (s *Server) systemUpdateApplyHandler(w http.ResponseWriter, r *http.Request) {
	u := s.updater()
	if u.IsContainerManaged() {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":             selfupdate.ErrContainerManaged.Error(),
			"container_managed": true,
			"upgrade_command":   selfupdate.DockerUpgradeCommand,
		})
		return
	}
	token, client, err := s.updateTokenAndClient(90 * time.Second)
	if err != nil {
		writeErr(w, 503, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	st, err := u.Apply(ctx, client, nil, BuildVersion, token)
	if err != nil {
		if errors.Is(err, selfupdate.ErrContainerManaged) {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":             err.Error(),
				"container_managed": true,
				"upgrade_command":   selfupdate.DockerUpgradeCommand,
			})
			return
		}
		writeErr(w, 500, err.Error())
		return
	}
	s.triggerRestartIfHooked()
	writeJSON(w, 202, st)
}

func (s *Server) systemUpdateRollbackHandler(w http.ResponseWriter, r *http.Request) {
	u := s.updater()
	if u.IsContainerManaged() {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":             selfupdate.ErrContainerManaged.Error(),
			"container_managed": true,
			"upgrade_command":   selfupdate.DockerUpgradeCommand,
		})
		return
	}
	if err := u.Rollback(); err != nil {
		if errors.Is(err, selfupdate.ErrContainerManaged) {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":             err.Error(),
				"container_managed": true,
				"upgrade_command":   selfupdate.DockerUpgradeCommand,
			})
			return
		}
		writeErr(w, 400, err.Error())
		return
	}
	s.triggerRestartIfHooked()
	writeJSON(w, 202, u.StatusSnapshot(BuildVersion))
}
