package bearer

import (
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// Limiter holds one token bucket per ID that has authenticated.
type Limiter struct {
	rate  rate.Limit
	burst int

	mu   sync.Mutex
	byID map[int64]*rate.Limiter
}

// NewLimiter allows each ID perSecond requests a second, burst at once.
func NewLimiter(perSecond float64, burst int) *Limiter {
	return &Limiter{rate: rate.Limit(perSecond), burst: burst, byID: map[int64]*rate.Limiter{}}
}

// Allow reports whether the ID may make a request now.
func (l *Limiter) Allow(id int64, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	limiter := l.byID[id]
	if limiter == nil {
		limiter = rate.NewLimiter(l.rate, l.burst)
		l.byID[id] = limiter
	}

	return limiter.AllowN(now, 1)
}
