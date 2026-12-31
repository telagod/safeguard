package manager

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
)

func TestClaimBridgeRequestNeverDeliversTwice(t *testing.T) {
	dir := t.TempDir()
	name := "abc123deadbeef.json"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(`{"op":"http"}`), 0o666); err != nil {
		t.Fatal(err)
	}
	var wins int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, ok := claimBridgeRequest(dir, name)
			if ok {
				atomic.AddInt32(&wins, 1)
				b, rerr := os.ReadFile(p)
				if rerr != nil || string(b) != `{"op":"http"}` {
					t.Errorf("winner failed to read claimed file: %s %v", b, rerr)
				}
				os.Remove(p)
			}
		}()
	}
	wg.Wait()
	if atomic.LoadInt32(&wins) != 1 {
		t.Fatalf("expected exactly 1 winner claim, got %d", wins)
	}
}
