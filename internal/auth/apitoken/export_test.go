package apitoken

import "time"

// SetAfter replaces the timer of the rechecks.
func SetAfter(a *Auth, after func(time.Duration) <-chan time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.after = after
}

// Watching counts the connections that are watched.
func Watching(a *Auth) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, watches := range a.watches {
		n += len(watches)
	}

	return n
}
