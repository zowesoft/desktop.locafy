package downloads

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestStartRefreshRunsTheCheckUntilStopped(t *testing.T) {
	var runs atomic.Int32
	stop := StartRefresh(10*time.Millisecond, func() error {
		runs.Add(1)
		return nil
	})

	deadline := time.Now().Add(2 * time.Second)
	for runs.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := runs.Load(); got < 2 {
		stop()
		t.Fatalf("check ran %d times, want at least two", got)
	}

	stop()
	stopped := runs.Load()
	time.Sleep(50 * time.Millisecond)
	if got := runs.Load(); got != stopped {
		t.Fatalf("check ran %d more times after stop", got-stopped)
	}
}

func TestStartRefreshWithoutAnIntervalDoesNothing(t *testing.T) {
	stop := StartRefresh(0, func() error { return nil })
	if stop == nil {
		t.Fatal("stop is nil")
	}
	stop()
}
