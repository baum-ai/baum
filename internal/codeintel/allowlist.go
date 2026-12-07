package codeintel

import (
	"sync"
	"time"
)

const (
	// allowFor is how long a path a query returned may be read.
	allowFor = time.Hour
	// maxAllowed bounds the paths kept; the oldest go first.
	maxAllowed = 4096
)

// allowlist keeps the paths outside the repository that queries returned,
// which External alone may read.
type allowlist struct {
	mu    sync.Mutex
	until map[string]time.Time
}

func newAllowlist() *allowlist { return &allowlist{until: map[string]time.Time{}} }

func (a *allowlist) add(p string, now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.until[p]; !ok && len(a.until) >= maxAllowed {
		var oldest string
		var at time.Time
		for path, until := range a.until {
			if oldest == "" || until.Before(at) {
				oldest, at = path, until
			}
		}
		delete(a.until, oldest)
	}
	a.until[p] = now.Add(allowFor)
}

func (a *allowlist) allowed(p string, now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	until, ok := a.until[p]
	if ok && !now.Before(until) {
		delete(a.until, p)
		return false
	}
	return ok
}
