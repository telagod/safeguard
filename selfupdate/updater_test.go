package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestContainerDetectionAndGuard(t *testing.T) {
	bare := ContainerDetector{
		Stat:   func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
		Getenv: func(string) string { return "" },
	}
	if bare.IsContainerRuntime() {
		t.Fatal("expected bare metal when no marker files or env vars present")
	}

	dockerEnv := ContainerDetector{
		Stat: func(p string) (os.FileInfo, error) {
			if p == "/.dockerenv" {
				return nil, nil
			}
			return nil, os.ErrNotExist
		},
		Getenv: func(string) string { return "" },
	}
	if !dockerEnv.IsContainerRuntime() {
		t.Fatal("expected container detection on /.dockerenv")
	}

	sandboxEnv := ContainerDetector{
		Stat: func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
		Getenv: func(k string) string {
			if k == "SAFEGUARD_SANDBOX" {
				return "required"
			}
			return ""
		},
	}
	if !sandboxEnv.IsContainerRuntime() {
		t.Fatal("expected container detection on SAFEGUARD_SANDBOX=required")
	}

	u := &Updater{ExePath: "/tmp/safeguard", Detector: sandboxEnv}
	if _, err := u.Apply(context.Background(), nil, &ReleaseInfo{TagName: "v9.9.9"}, "v1.0.0", ""); !errors.Is(err, ErrContainerManaged) {
		t.Fatalf("expected ErrContainerManaged on Apply, got %v", err)
	}
	if err := u.Rollback(); !errors.Is(err, ErrContainerManaged) {
		t.Fatalf("expected ErrContainerManaged on Rollback, got %v", err)
	}
}

func TestBareMetalCheckApplyRollbackAndCrashGuard(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell smoke test script requires Unix")
	}
	tmp := t.TempDir()
	exePath := filepath.Join(tmp, "safeguard")
	dataDir := filepath.Join(tmp, "data")

	oldScript := []byte("#!/bin/sh\necho old-v1.0.0\n")
	if err := os.WriteFile(exePath, oldScript, 0o755); err != nil {
		t.Fatal(err)
	}
	newScript := []byte("#!/bin/sh\necho new-v2.0.0\n")
	h := sha256.Sum256(newScript)
	wantHex := hex.EncodeToString(h[:])
	assetName := fmt.Sprintf("safeguard_%s_%s", runtime.GOOS, runtime.GOARCH)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(ReleaseInfo{
				TagName: "v2.0.0",
				HTMLURL: srv.URL + "/releases/v2.0.0",
				Body:    "Release notes v2",
				Assets: []ReleaseAsset{
					{Name: assetName, BrowserDownloadURL: srv.URL + "/dl/" + assetName, Size: int64(len(newScript))},
					{Name: "checksums.txt", BrowserDownloadURL: srv.URL + "/dl/checksums.txt", Size: 64},
				},
			})
		case "/dl/" + assetName:
			_, _ = w.Write(newScript)
		case "/dl/checksums.txt":
			_, _ = fmt.Fprintf(w, "%s  %s\n", wantHex, assetName)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	u := &Updater{
		ExePath:    exePath,
		DataDir:    dataDir,
		APIBaseURL: srv.URL + "/latest",
		Detector: ContainerDetector{
			Stat:   func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
			Getenv: func(string) string { return "" },
		},
	}

	st, rel, err := u.CheckLatest(context.Background(), srv.Client(), "v1.0.0", "")
	if err != nil {
		t.Fatal(err)
	}
	if !st.UpdateAvailable || st.LatestVersion != "v2.0.0" {
		t.Fatalf("expected UpdateAvailable=true v2.0.0, got %+v", st)
	}

	stAfter, err := u.Apply(context.Background(), srv.Client(), rel, "v1.0.0", "")
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if !stAfter.RollbackAvailable || !stAfter.PendingRestart {
		t.Fatalf("expected RollbackAvailable and PendingRestart, got %+v", stAfter)
	}
	curBytes, _ := os.ReadFile(exePath)
	if string(curBytes) != string(newScript) {
		t.Fatalf("expected new binary installed, got %q", string(curBytes))
	}

	// Simulate 3 failed startups -> auto-rollback to oldScript
	for i := 1; i <= 2; i++ {
		rolled, err := RecordBootAndCheckRollback(dataDir, exePath)
		if err != nil || rolled {
			t.Fatalf("attempt %d: rolled=%v err=%v", i, rolled, err)
		}
	}
	rolled, err := RecordBootAndCheckRollback(dataDir, exePath)
	if err != nil || !rolled {
		t.Fatalf("attempt 3 expected auto-rollback, got rolled=%v err=%v", rolled, err)
	}
	restored, _ := os.ReadFile(exePath)
	if string(restored) != string(oldScript) {
		t.Fatalf("expected old binary restored, got %q", string(restored))
	}
}
