package main

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/telagod/safeguard/sandbox/leasepolicy"
)

func TestBridgeLifetimeRejectsOldEntrypoints(t *testing.T) {
	for _, args := range [][]string{{"--serve", "fixture", "data"}, {"--call", "data"}} {
		if err := runBridge(args, nil, nil, nil); err == nil {
			t.Fatal("old bridge protocol accepted")
		}
	}
}

func TestBridgeLifetimeBoundsAbandonedSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		expired := make(chan struct{})
		stop := errors.New("expired")
		start := time.Now()
		err := runBridge([]string{"--serve-v2", "fixture", "data"}, func(name, encoded string) error {
			<-expired
			return stop
		}, nil, func() { close(expired) })
		if !errors.Is(err, stop) || time.Since(start) != leasepolicy.ContainerLifetime {
			t.Fatalf("stop=%v elapsed=%s", err, time.Since(start))
		}
	})
}

func TestBridgeLifetimeLetsHealthyCallsDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stopped := false
		err := runBridge([]string{"--serve-v2", "fixture", "data"}, func(name, encoded string) error {
			time.Sleep(leasepolicy.RotateAfter + leasepolicy.MaxCallLifetime)
			return nil
		}, nil, func() { stopped = true })
		time.Sleep(leasepolicy.ContainerLifetime)
		if err != nil || stopped {
			t.Fatal("healthy session interrupted or stale timer fired")
		}
	})
}
