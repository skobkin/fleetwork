package ui

import (
	"net/netip"
	"slices"
	"sync"
	"time"
)

// Failed logins allowed within limitWindow.
const (
	limitWindow = 15 * time.Minute
	limitOwn    = 5   // per device, or per address without a known device
	limitAll    = 300 // of all unknown devices together: a brake on guessing
)

// origin is what a login is counted against: a known device, or else the
// client's address.
type origin struct {
	device  [32]byte // zero for an unknown device
	address netip.Prefix
}

func (o origin) known() bool { return o.device != [32]byte{} }

type attempt struct {
	from    origin
	at      time.Time
	cleared bool // a later success reset it: counts only overall
}

// limiter counts failed logins. An attempt counts from the moment it is
// admitted, so parallel requests cannot all get past the check. Only admitted
// attempts are kept, which bounds the list.
type limiter struct {
	mu       sync.Mutex
	attempts []*attempt
}

// addressKey groups IPv6 addresses by /64, which one subscriber usually owns.
func addressKey(a netip.Addr) netip.Prefix {
	bits := a.BitLen()
	if a.Is6() {
		bits = 64
	}
	// The zero Addr yields the zero Prefix, which unknown addresses share.
	p, _ := a.Prefix(bits)

	return p
}

// admit records an attempt, or returns how long the client has to wait.
func (l *limiter) admit(from origin, now time.Time) (*attempt, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.attempts = slices.DeleteFunc(l.attempts, func(a *attempt) bool { return now.Sub(a.at) >= limitWindow })

	var own, all []time.Time
	for _, a := range l.attempts {
		if !from.known() && !a.from.known() {
			all = append(all, a.at)
		}
		if a.from == from && !a.cleared {
			own = append(own, a.at)
		}
	}
	var wait time.Duration
	for _, c := range []struct {
		times []time.Time
		limit int
	}{{own, limitOwn}, {all, limitAll}} {
		if len(c.times) >= c.limit {
			oldest := slices.MinFunc(c.times, time.Time.Compare)
			wait = max(wait, oldest.Add(limitWindow).Sub(now))
		}
	}
	if wait > 0 {
		return nil, wait
	}
	a := &attempt{from: from, at: now}
	l.attempts = append(l.attempts, a)

	return a, 0
}

// forget removes an attempt that turned out not to be a failure.
func (l *limiter) forget(a *attempt) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.attempts = slices.DeleteFunc(l.attempts, func(x *attempt) bool { return x == a })
}

// succeed removes a successful attempt and resets where it came from.
func (l *limiter) succeed(a *attempt) {
	l.forget(a)
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, x := range l.attempts {
		if x.from == a.from {
			x.cleared = true
		}
	}
}
