package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/telagod/safeguard/selfupdate"
)

func TestSystemUpdateEndpointsContainerAndBareMetal(t *testing.T) {
	skipWithoutDSN(t)
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })

	origVer := BuildVersion
	BuildVersion = "v1.0.0"
	t.Cleanup(func() { BuildVersion = origVer })

	// 1. Container runtime -> apply & rollback must return 409 Conflict with Docker Compose guidance.
	containerUpdater := &selfupdate.Updater{
		ExePath: "/app/safeguard",
		DataDir: m.dir,
		Detector: selfupdate.ContainerDetector{
			Stat: func(p string) (os.FileInfo, error) {
				if p == "/.dockerenv" {
					return nil, nil
				}
				return nil, os.ErrNotExist
			},
			Getenv: func(string) string { return "" },
		},
	}
	sContainer := New(t.Context(), m, t.TempDir(), t.TempDir(), t.TempDir(), WithSelfUpdater(containerUpdater))
	tokC, _ := signJWT(sContainer.jwtKey)
	call := func(s *Server, tok, method, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader("{}"))
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}

	wSt := call(sContainer, tokC, http.MethodGet, "/api/system/update/status")
	var stBody selfupdate.Status
	_ = json.Unmarshal(wSt.Body.Bytes(), &stBody)
	if wSt.Code != 200 || !stBody.ContainerManaged || stBody.DockerUpgradeCommand != selfupdate.DockerUpgradeCommand {
		t.Fatalf("status in container failed: %d %s", wSt.Code, wSt.Body.String())
	}
	if wAp := call(sContainer, tokC, http.MethodPost, "/api/system/update/apply"); wAp.Code != 409 || !strings.Contains(wAp.Body.String(), "docker compose pull") {
		t.Fatalf("expected 409 on container apply, got %d %s", wAp.Code, wAp.Body.String())
	}
	if wRb := call(sContainer, tokC, http.MethodPost, "/api/system/update/rollback"); wRb.Code != 409 {
		t.Fatalf("expected 409 on container rollback, got %d %s", wRb.Code, wRb.Body.String())
	}

	// 2. Bare metal -> check + apply succeeds & triggers restart flag.
	if runtime.GOOS == "windows" {
		return
	}
	binDir := t.TempDir()
	exe := filepath.Join(binDir, "safeguard")
	_ = os.WriteFile(exe, []byte("#!/bin/sh\necho old\n"), 0o755)
	newBin := []byte("#!/bin/sh\necho v2.1.0\n")
	sum := sha256.Sum256(newBin)
	sumHex := hex.EncodeToString(sum[:])
	asset := fmt.Sprintf("safeguard_%s_%s", runtime.GOOS, runtime.GOARCH)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(selfupdate.ReleaseInfo{
				TagName: "v2.1.0",
				HTMLURL: srv.URL,
				Assets: []selfupdate.ReleaseAsset{
					{Name: asset, BrowserDownloadURL: srv.URL + "/" + asset, Size: int64(len(newBin))},
					{Name: "checksums.txt", BrowserDownloadURL: srv.URL + "/checksums.txt", Size: 64},
				},
			})
		case "/" + asset:
			_, _ = w.Write(newBin)
		case "/checksums.txt":
			_, _ = fmt.Fprintf(w, "%s  %s\n", sumHex, asset)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var restarted atomic.Bool
	bareUpdater := &selfupdate.Updater{
		ExePath:    exe,
		DataDir:    m.dir,
		APIBaseURL: srv.URL + "/latest",
		Detector: selfupdate.ContainerDetector{
			Stat:   func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
			Getenv: func(string) string { return "" },
		},
	}
	sBare := New(t.Context(), m, t.TempDir(), t.TempDir(), t.TempDir(),
		WithSelfUpdater(bareUpdater),
		WithShutdownFunc(func(error) { restarted.Store(true) }),
	)
	tokB, _ := signJWT(sBare.jwtKey)
	if wChk := call(sBare, tokB, http.MethodPost, "/api/system/update/check"); wChk.Code != 200 || !strings.Contains(wChk.Body.String(), `"update_available":true`) {
		t.Fatalf("check failed: %d %s", wChk.Code, wChk.Body.String())
	}
	if wAp := call(sBare, tokB, http.MethodPost, "/api/system/update/apply"); wAp.Code != 202 || !sBare.UpdateRestartRequested() {
		t.Fatalf("bare apply failed: %d %s restart=%v", wAp.Code, wAp.Body.String(), sBare.UpdateRestartRequested())
	}
	_ = restarted.Load()
}
