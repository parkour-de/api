package server

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestTriggerDeployUnknownTarget(t *testing.T) {
	svc := NewServiceWithRestartFn(func(serviceName string) error {
		t.Fatalf("unexpected restart for %s", serviceName)
		return nil
	})

	if _, _, err := svc.TriggerDeploy("unknown-app"); err == nil {
		t.Fatal("expected error for unknown deploy target")
	}
}

func TestTriggerDeployCoalescesConcurrentTriggers(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var calls atomic.Int32

	svc := NewServiceWithRestartFn(func(serviceName string) error {
		if serviceName != "docker-welldone.service" {
			t.Fatalf("unexpected serviceName: %s", serviceName)
		}
		n := calls.Add(1)
		if n == 1 {
			started <- struct{}{}
			<-release
		}
		return nil
	})

	unit, queued, err := svc.TriggerDeploy("welldone")
	if err != nil {
		t.Fatalf("TriggerDeploy failed: %v", err)
	}
	if unit != "docker-welldone.service" || queued {
		t.Fatalf("unexpected first trigger result: unit=%q queued=%v", unit, queued)
	}

	<-started

	// Multiple overlapping triggers while the first deploy is running must coalesce into one rerun.
	for i := 0; i < 3; i++ {
		_, queued, err = svc.TriggerDeploy("welldone")
		if err != nil {
			t.Fatalf("overlapping TriggerDeploy failed: %v", err)
		}
		if !queued {
			t.Fatalf("expected queued=true on overlapping trigger %d", i)
		}
	}

	close(release)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if calls.Load() == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("expected 2 coalesced restarts, got %d", got)
	}
}
