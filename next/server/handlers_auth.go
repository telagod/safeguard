package server

import (
	"errors"
	"net/http"
	"time"

	"github.com/telagod/safeguard/next/auth"
)

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"auth_enabled": s.Auth != nil, "initialized": true}
	if s.Auth == nil {
		writeJSON(w, 200, out)
		return
	}
	init, err := s.Auth.Initialized(r.Context())
	if err != nil {
		writeErr(w, 503, "auth store unavailable: "+err.Error())
		return
	}
	out["initialized"] = init
	if n, err := s.Auth.ActiveSessions(r.Context()); err == nil {
		out["active_sessions"] = n
	}
	writeJSON(w, 200, out)
}

func (s *Server) handleAuthInit(w http.ResponseWriter, r *http.Request) {
	if s.Auth == nil {
		writeErr(w, 400, "auth is disabled")
		return
	}
	var body struct {
		Password   string `json:"password"`
		SetupToken string `json:"setup_token"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	if err := s.Auth.Init(r.Context(), body.Password, body.SetupToken); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.audit(r, "auth.init", "", "")
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if s.Auth == nil {
		writeJSON(w, 200, map[string]any{"token": "auth-disabled", "expires_at": time.Now().Add(24 * time.Hour)})
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	tok, exp, err := s.Auth.Login(r.Context(), auth.LoginInput{
		Username: body.Username, Password: body.Password, UserAgent: r.UserAgent(), IP: clientIP(r),
	})
	if err != nil {
		status := 401
		if errors.Is(err, nil) {
			status = 400
		}
		writeErr(w, status, err.Error())
		return
	}
	s.audit(r, "auth.login", body.Username, "")
	writeJSON(w, 200, map[string]any{"token": tok, "expires_at": exp.UTC().Format(time.RFC3339), "username": "admin"})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if s.Auth != nil {
		if h := r.Header.Get("Authorization"); len(h) > 7 {
			if claims, err := s.Auth.Verify(r.Context(), h[7:]); err == nil {
				_ = s.Auth.Logout(r.Context(), claims.ID)
			}
		}
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleAuthChangePassword(w http.ResponseWriter, r *http.Request) {
	if s.Auth == nil {
		writeErr(w, 400, "auth is disabled")
		return
	}
	var body struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	tok, exp, err := s.Auth.ChangePassword(r.Context(), body.OldPassword, body.NewPassword, r.UserAgent(), clientIP(r))
	if err != nil {
		status := 400
		if errors.Is(err, nil) {
			status = 400
		}
		if err.Error() == "current password is incorrect" {
			status = 403
		}
		writeErr(w, status, err.Error())
		return
	}
	s.audit(r, "auth.change_password", "", "")
	writeJSON(w, 200, map[string]any{"token": tok, "expires_at": exp.UTC().Format(time.RFC3339)})
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"username": "admin", "role": "admin", "auth_enabled": s.Auth != nil}
	if s.Auth != nil {
		if v := r.Context().Value(claimsKey{}); v != nil {
			if c, ok := v.(*auth.Claims); ok {
				out["session_id"] = c.ID
				if c.ExpiresAt != nil {
					out["expires_at"] = c.ExpiresAt.UTC().Format(time.RFC3339)
				}
			}
		}
	}
	writeJSON(w, 200, out)
}
