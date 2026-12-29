package ws

import "time"

// SetTicker replaces the ping timer of connections made from now on.
func SetTicker(h *Hub, ticker func(time.Duration) (<-chan time.Time, func())) { h.ticker = ticker }

// SetTimeout replaces the limit of a write and of a pong.
func SetTimeout(h *Hub, d time.Duration) { h.timeout = d }

// Clients counts the subscribed connections.
func Clients(h *Hub) int {
	h.mu.Lock()
	defer h.mu.Unlock()

	return len(h.clients)
}

// Queued counts the messages not yet taken for writing.
func Queued(h *Hub) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for c := range h.clients {
		n += len(c.send)
	}

	return n
}

// Joining counts the connections waiting for their snapshot.
func Joining(h *Hub) int { return int(h.joining.Load()) }
