package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// Failed reads must obey the same policy as successful ones so a refresh
// following reauthentication or recovery always gets a fresh observation.
func TestAdminAPINoStoreBeforeAuthentication(t *testing.T) {
	s := &Server{m: &Manager{}, jwtKey: []byte("0123456789abcdef0123456789abcdef")}
	h := s.Handler()
	for _, tc := range []struct {
		path string
		want int
	}{
		{"/api/health", http.StatusOK},
		{"/api/settings", http.StatusUnauthorized},
		{"/api/settings?dispatch=1", http.StatusUnauthorized},
		{"/api/agents/main?trigger_policy=1", http.StatusUnauthorized},
		{"/api/notify/meta", http.StatusUnauthorized},
		{"/api/notify/deliveries?pending_review=true", http.StatusUnauthorized},
	} {
		t.Run(tc.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if rec.Code != tc.want || rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("status=%d policy=%q, want %d and no-store", rec.Code, rec.Header().Get("Cache-Control"), tc.want)
			}
		})
	}
}
