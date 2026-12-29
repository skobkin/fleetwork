package app_test

import (
	"sync/atomic"
	"time"
)

// brokenClock panics on demand, which makes whatever reads it panic.
type brokenClock struct {
	clock  *fakeClock
	broken atomic.Bool
}

func (b *brokenClock) set(broken bool) { b.broken.Store(broken) }

func (b *brokenClock) Now() time.Time {
	if b.broken.Load() {
		panic("broken clock")
	}

	return b.clock.Now()
}
