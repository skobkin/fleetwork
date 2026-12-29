package ui

import (
	"runtime"
	"sync"
	"testing"
	"time"
)

// Waits that give up just as their turn comes must pass the slot on. The
// timeouts are as long as the slot is held, so that the two often meet.
func TestSlotSurvivesGivingUp(t *testing.T) {
	var s slot
	var wg sync.WaitGroup
	for worker := range 8 {
		wg.Go(func() {
			for i := range 500 {
				timeout := time.After(time.Duration((worker+i)%20) * time.Microsecond)
				if s.acquire(worker%2 == 0, timeout, nil) {
					for start := time.Now(); time.Since(start) < time.Duration(i%10)*time.Microsecond; {
						runtime.Gosched()
					}
					s.release()
				}
			}
		})
	}
	wg.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy || len(s.known)+len(s.others) != 0 {
		t.Errorf("busy %v with %d and %d waiting", s.busy, len(s.known), len(s.others))
	}
}
