package sandbox

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRunnerRevocationCancelsStaleConsumersAndRejectsLateCalls(t *testing.T) {
	backend := newFakeBackend()
	backend.workers["7"] = true
	rs := &RunnerServer{backend: backend}
	active, finish, err := rs.policyCall(t.Context(), "7", 10)
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { result <- rs.revokePolicy(t.Context(), "7", 11) }()
	select {
	case <-active.Done():
	case <-time.After(time.Second):
		t.Fatal("call was not cancelled")
	}
	if backend.WorkerCount() != 1 {
		t.Fatal("old proxy deleted before its handler drained")
	}
	if _, _, err := rs.policyCall(t.Context(), "7", 11); err == nil {
		t.Fatal("new command admitted during drain")
	}
	finish()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if backend.WorkerCount() != 0 {
		t.Fatal("old worker survived")
	}
	if _, _, err := rs.policyCall(t.Context(), "7", 10); err == nil {
		t.Fatal("delayed request was admitted")
	}
	if _, _, err := rs.policyCall(t.Context(), "7", 0); err == nil {
		t.Fatal("legacy request bypassed revocation")
	}
	_, finish, err = rs.policyCall(t.Context(), "7", 11)
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	backend.workers["7"] = true
	if err := rs.revokePolicy(t.Context(), "7", 11); err != nil {
		t.Fatal(err)
	}
	if err := rs.revokePolicy(t.Context(), "7", 10); err == nil {
		t.Fatal("accepted stale receipt")
	}
	if backend.WorkerCount() != 1 || len(backend.deleted) != 1 {
		t.Fatal("duplicate revocation touched the new worker")
	}
}

func TestRunnerRevocationSurvivesRestart(t *testing.T) {
	root := t.TempDir()
	backend := newFakeBackend()
	backend.workers["task-7"] = true
	restart := func() *RunnerServer {
		t.Helper()
		rs := &RunnerServer{backend: backend}
		if err := rs.RestorePolicyFences(root); err != nil {
			t.Fatal(err)
		}
		return rs
	}
	rs := restart()
	_, finish, err := rs.policyCall(t.Context(), "task-7", 10)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := rs.revokePolicy(ctx, "task-7", 11); !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupt: %v", err)
	}
	finish()
	rs = restart()
	if _, _, err := rs.policyCall(t.Context(), "task-7", 11); err == nil {
		t.Fatal("pending revocation lost on restart")
	}
	if err := rs.drainConsumer(t.Context(), "task-7", 0, backend.Kill); err == nil {
		t.Fatal("plain kill settled versioned stop")
	}
	if err := rs.revokePolicy(t.Context(), "task-7", 11); err != nil {
		t.Fatal(err)
	}
	backend.workers["task-7"] = true
	rs = restart()
	if _, _, err := rs.policyCall(t.Context(), "task-7", 10); err == nil {
		t.Fatal("restart admitted stale dispatch")
	}
	_, finish, err = rs.policyCall(t.Context(), "task-7", 11)
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	if err := rs.revokePolicy(t.Context(), "task-7", 11); err != nil {
		t.Fatal(err)
	}
	if len(backend.deleted) != 1 || backend.WorkerCount() != 1 {
		t.Fatal("duplicate receipt after restart deleted a replacement")
	}
}

func TestRunnerRevocationStorageFailureIsUnconfirmed(t *testing.T) {
	root := t.TempDir()
	backend := newFakeBackend()
	backend.workers["7"] = true
	rs := &RunnerServer{backend: backend}
	if err := rs.RestorePolicyFences(root); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(rs.fenceDir); err != nil {
		t.Fatal(err)
	}
	if err := rs.revokePolicy(t.Context(), "7", 2); err == nil || backend.WorkerCount() != 1 {
		t.Fatalf("unrecorded deletion acknowledged: %v", err)
	}
	if _, _, err := rs.policyCall(t.Context(), "7", 2); err == nil {
		t.Fatal("storage failure opened admissions")
	}
	if err := os.Mkdir(rs.fenceDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := rs.revokePolicy(t.Context(), "7", 2); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rs.fenceDir, "7"), []byte(`{"consumer":"7","revision":2}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := (&RunnerServer{}).RestorePolicyFences(root); err == nil {
		t.Fatal("missing pending flag was treated as a completed receipt")
	}
}

func TestRunnerLegacyStopDrainsAdmittedHandlers(t *testing.T) {
	for _, method := range []string{"kill", "delete"} {
		t.Run(method, func(t *testing.T) {
			backend := newFakeBackend()
			backend.workers["7"] = true
			rs := &RunnerServer{backend: backend}
			active, finish, err := rs.policyCall(t.Context(), "7", 0)
			if err != nil {
				t.Fatal(err)
			}
			served := make(chan int, 1)
			go func() {
				req := httptest.NewRequestWithContext(t.Context(), "POST", "/", nil)
				req.SetPathValue("id", "7")
				out := httptest.NewRecorder()
				if method == "kill" {
					rs.handleKill(out, req)
				} else {
					rs.handleDelete(out, req)
				}
				served <- out.Code
			}()
			select {
			case <-active.Done():
			case <-time.After(time.Second):
				t.Fatal("stop did not cancel an admitted handler")
			}
			select {
			case code := <-served:
				t.Fatalf("returned %d before draining", code)
			default:
			}
			if _, _, err := rs.policyCall(t.Context(), "7", 0); err == nil {
				t.Fatal("accepted call during stop")
			}
			finish()
			if code := <-served; code != 200 {
				t.Fatalf("stop failed: %d", code)
			}
		})
	}
}

func TestRunnerRevocationInterruptedAfterBackendRemoval(t *testing.T) {
	root := t.TempDir()
	rs := &RunnerServer{}
	if err := rs.RestorePolicyFences(root); err != nil {
		t.Fatal(err)
	}
	// The backend completed, but the record of its acknowledgement could
	// not be published. The last durable state must still be pending.
	previous := filepath.Join(root, "offline")
	err := rs.drainConsumer(t.Context(), "7", 12, func(context.Context, string) error {
		return os.Rename(rs.fenceDir, previous)
	})
	if err == nil {
		t.Fatal("acknowledged a stop before publishing the completed record")
	}
	if err := os.Rename(previous, rs.fenceDir); err != nil {
		t.Fatal(err)
	}
	rs = &RunnerServer{}
	if err := rs.RestorePolicyFences(root); err != nil {
		t.Fatal(err)
	}
	if _, _, err := rs.policyCall(t.Context(), "7", 12); err == nil {
		t.Fatal("interrupted publication released admissions")
	}
	verified := false
	if err := rs.drainConsumer(t.Context(), "7", 12, func(context.Context, string) error {
		verified = true
		return nil
	}); err != nil || !verified {
		t.Fatalf("retry did not verify backend inventory: %t %v", verified, err)
	}
}

func TestRunnerRevocationWaitFailureKeepsBarrier(t *testing.T) {
	backend := newFakeBackend()
	backend.workers["7"] = true
	rs := &RunnerServer{backend: backend}
	_, finish, err := rs.policyCall(t.Context(), "7", 1)
	if err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := rs.revokePolicy(cancelled, "7", 2); !errors.Is(err, context.Canceled) {
		t.Fatalf("timeout: %v", err)
	}
	finish()
	if _, _, err := rs.policyCall(t.Context(), "7", 2); err == nil {
		t.Fatal("timeout silently cleared the barrier")
	}
	if err := rs.revokePolicy(t.Context(), "7", 2); err != nil {
		t.Fatal(err)
	}
	if backend.WorkerCount() != 0 {
		t.Fatal("retry skipped cleanup")
	}
}

func TestRunnerRevocationRequiresMatchedReceipt(t *testing.T) {
	backend := newFakeBackend()
	backend.workers["7"] = true
	// This is a synthetic loopback-only client.
	rs, err := NewRunnerServer(t.Name(), "test", backend)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(rs.Handler())
	defer server.Close()
	client := NewClient(server.URL, t.Name())
	r, err := client.Revoke(t.Context(), "7", 10)
	if err != nil || !r.Deleted || r.Revision != 10 {
		t.Fatalf("receipt: %+v %v", r, err)
	}
	if _, err := client.Revoke(t.Context(), "7", 9); err == nil {
		t.Fatal("stale receipt")
	}
}

func TestRunnerRevocationRefusesUntrustedStorage(t *testing.T) {
	root := t.TempDir()
	link := filepath.Join(t.TempDir(), "audit")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0775); err != nil {
		t.Fatal(err)
	}
	if err := (&RunnerServer{}).RestorePolicyFences(root); err == nil {
		t.Fatal("accepted group-writable audit root")
	}
	if err := os.Chmod(root, 0750); err != nil {
		t.Fatal(err)
	}
	if err := (&RunnerServer{}).RestorePolicyFences(link); err == nil {
		t.Fatal("accepted linked audit root")
	}
	rs := &RunnerServer{}
	if err := rs.RestorePolicyFences(root); err != nil {
		t.Fatal(err)
	}
	if err := rs.persistFence("42", 123, true); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(rs.fenceDir, "42"), 0666); err != nil {
		t.Fatal(err)
	}
	if err := (&RunnerServer{}).RestorePolicyFences(root); err == nil {
		t.Fatal("accepted externally writable revocation record")
	}
}
