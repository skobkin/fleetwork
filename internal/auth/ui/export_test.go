package ui

import "time"

// SetVerify replaces the password check.
func SetVerify(a *Auth, verify func(string) bool) { a.verify = verify }

// SetAfter replaces the timer of the waits.
func SetAfter(a *Auth, after func(time.Duration) <-chan time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.after = after
}
