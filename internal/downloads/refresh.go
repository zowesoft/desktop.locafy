package downloads

import (
	"sync"
	"time"
)

// RefreshInterval is how often the engine re-checks the vendors on its own, so
// the update cards are already warm on a screen visit and a vendor that was
// unreachable at startup is retried without one.
const RefreshInterval = 6 * time.Hour

// StartRefresh runs check every interval until the returned stop function is
// called. check is a seam: the engine passes a vendor check, a test passes a
// counter. A failure is the caller's to report; the loop keeps its rhythm.
func StartRefresh(interval time.Duration, check func() error) (stop func()) {
	if interval <= 0 || check == nil {
		return func() {}
	}

	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				_ = check()
			}
		}
	}()

	var once sync.Once
	return func() { once.Do(func() { close(done) }) }
}
