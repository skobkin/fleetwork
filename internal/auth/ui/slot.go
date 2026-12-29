package ui

import (
	"slices"
	"sync"
	"time"
)

// slot lets one login hash at a time: a hash uses much memory. Known devices
// are served before the others, so that a flood cannot keep the owner out.
type slot struct {
	mu            sync.Mutex
	busy          bool
	known, others []chan struct{} // waiting, the oldest first
}

// acquire waits for the slot until timeout or done. A caller that gets it must
// release it.
func (s *slot) acquire(known bool, timeout <-chan time.Time, done <-chan struct{}) bool {
	s.mu.Lock()
	if !s.busy {
		s.busy = true
		s.mu.Unlock()

		return true
	}
	turn := make(chan struct{})
	queue := &s.others
	if known {
		queue = &s.known
	}
	*queue = append(*queue, turn)
	s.mu.Unlock()

	select {
	case <-turn:
		return true
	case <-timeout:
	case <-done:
	}
	s.mu.Lock()
	i := slices.Index(*queue, turn)
	if i >= 0 {
		*queue = slices.Delete(*queue, i, i+1)
	}
	s.mu.Unlock()
	if i < 0 { // the turn came while giving up
		s.release()
	}

	return false
}

// release hands the slot to the next in line.
func (s *slot) release() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, queue := range []*[]chan struct{}{&s.known, &s.others} {
		if len(*queue) > 0 {
			close((*queue)[0])
			*queue = (*queue)[1:]

			return
		}
	}
	s.busy = false
}
