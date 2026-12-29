package ui

import "time"

// SessionKey is the context key of the session of a request.
type SessionKey = sessionKey

// SetVerify replaces the password check.
func SetVerify(a *Auth, verify func(string) bool) { a.verify = verify }

// SetAfter replaces the timer of the waits.
func SetAfter(a *Auth, after func(time.Duration) <-chan time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.after = after
}

// Waiting counts the logins waiting for the hashing slot.
func Waiting(a *Auth) int {
	a.hashing.mu.Lock()
	defer a.hashing.mu.Unlock()

	return len(a.hashing.known) + len(a.hashing.others)
}

// Open counts the open connections that are watched.
func Open(a *Auth) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, c := range a.open {
		n += c
	}

	return n
}
